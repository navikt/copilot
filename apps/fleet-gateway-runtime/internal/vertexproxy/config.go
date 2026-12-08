// Package vertexproxy is the ADR-0002 model proxy for Vertex: a library with no main, manifest or prod config.
// The sandbox never holds a Google token; this package builds the outbound call itself.
package vertexproxy

import (
	"errors"
	"fmt"
	"time"
)

// Fixed by ADR-0002 and the #3369 design. None of these is configurable.
const (
	EnvSwitch  = "FLEET_VERTEX_PROXY"
	Host       = "aiplatform.eu.rep.googleapis.com"
	Location   = "eu"
	DevProject = "copilot-dev-e17a"
	// ModelNeon is the only Vertex model allowed. Carbon stays out until price, EU entitlement and abuse terms are pinned.
	ModelNeon = "Gemini 4 Neon"
	// NeonAlias is the name the agent uses in the path.
	NeonAlias = "gemini-4-neon"
	// NeonVertexID is the pinned Vertex model ID, matched by equality. Unverified: confirm on the Vertex model page before the first dev call.
	NeonVertexID = "gemini-4-neon"

	// MaxCallDeadline allows HIGH thinking, which can take minutes before the first token (no streaming here).
	// A shared ledger's sweep age must stay above it, or a live call's hold could be swept.
	MaxCallDeadline = 15 * time.Minute

	DefaultCapMicroUSD      int64 = 50_000_000  // 50 USD per team and month
	PlatformCeilingMicroUSD int64 = 150_000_000 // above this needs platform approval; refused here
)

// ParseSwitch reads FLEET_VERTEX_PROXY. Unset or empty is off, "on" is on, anything else fails startup.
func ParseSwitch(v string) (bool, error) {
	switch v {
	case "":
		return false, nil
	case "on":
		return true, nil
	}
	return false, fmt.Errorf("%s must be unset or \"on\"", EnvSwitch)
}

// Price is in micro-USD per million tokens. Prices are unverified, so they come from config, never from code.
type Price struct{ InputPerMTok, OutputPerMTok int64 }

// Config is validated by New. The zero value is invalid.
type Config struct {
	Enabled bool
	Project string // must be DevProject
	Price   Price
	// Actor JWT checks: exact issuer (pinned, also used for discovery) and the proxy's own audience as the only aud.
	Issuer, Audience string

	MaxBodyBytes     int64
	MaxResponseBytes int64
	MaxOutputTokens  int64
	CallDeadline     time.Duration // at most MaxCallDeadline, and below the ledger sweep age; dispatch also stops at token expiry
	RevalidateEvery  time.Duration
	Now              func() time.Time // test seam
}

// RunBudgetCapMicroUSD mirrors the Production run cap in fleet-control's purposeLimits (separate Go module); keep them equal.
const RunBudgetCapMicroUSD int64 = 5_000_000

// ErrDisabled is returned by New when the switch is off.
var ErrDisabled = errors.New("vertex proxy is off")

func (c Config) validate() error {
	switch {
	case !c.Enabled:
		return ErrDisabled
	case c.Project != DevProject:
		return errors.New("project must be the dev project; prod is not configured")
	case c.Price.InputPerMTok <= 0 || c.Price.OutputPerMTok <= 0 || c.Price.InputPerMTok > 1e9 || c.Price.OutputPerMTok > 1e9:
		return errors.New("price missing or out of range")
	case c.Issuer == "" || c.Audience == "":
		return errors.New("issuer and audience are required")
	case c.MaxBodyBytes <= 0 || c.MaxBodyBytes > 1<<20:
		return errors.New("MaxBodyBytes out of range")
	case c.MaxResponseBytes <= 0 || c.MaxResponseBytes > 16<<20:
		return errors.New("MaxResponseBytes out of range")
	case c.MaxOutputTokens <= 0 || c.MaxOutputTokens > 65_536:
		return errors.New("MaxOutputTokens out of range")
	case c.CallDeadline <= 0 || c.CallDeadline > MaxCallDeadline:
		return errors.New("CallDeadline must be in (0, 15m]")
	case c.RevalidateEvery <= 0 || c.RevalidateEvery > 10*time.Second:
		return errors.New("RevalidateEvery must be in (0, 10s]")
	case cost(c.MaxBodyBytes+outboundSlack, c.Price.InputPerMTok)+cost(c.MaxOutputTokens, c.Price.OutputPerMTok) >= RunBudgetCapMicroUSD:
		return errors.New("the largest hold must stay under the run budget cap")
	}
	return nil
}
