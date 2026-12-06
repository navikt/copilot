// Package vertexproxy is the ADR-0002 model proxy for Vertex: a library with no main, manifest or prod config.
// The sandbox never holds a Google token; this package builds the outbound call itself.
package vertexproxy

import (
	"errors"
	"fmt"
	"regexp"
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
	// NeonModelID is the exact Vertex model ID for ModelNeon, matched with ==.
	NeonModelID string
	Price       Price
	// Token checks: exact issuer, exact audience, app-role.
	Issuer, Audience, Role string

	MaxBodyBytes     int64
	MaxResponseBytes int64
	MaxOutputTokens  int64
	CallDeadline     time.Duration // below the ledger sweep age
	RevalidateEvery  time.Duration
	Now              func() time.Time // test seam
}

// Only a Neon ID is accepted, so a Carbon ID cannot be billed and audited as Neon.
var modelIDRe = regexp.MustCompile(`^gemini-4-neon[a-z0-9.-]{0,40}$`)

// ErrDisabled is returned by New when the switch is off.
var ErrDisabled = errors.New("vertex proxy is off")

func (c Config) validate() error {
	switch {
	case !c.Enabled:
		return ErrDisabled
	case c.Project != DevProject:
		return errors.New("project must be the dev project; prod is not configured")
	case !modelIDRe.MatchString(c.NeonModelID):
		return errors.New("NeonModelID must be a gemini-4-neon model ID")
	case c.Price.InputPerMTok <= 0 || c.Price.OutputPerMTok <= 0 || c.Price.InputPerMTok > 1e9 || c.Price.OutputPerMTok > 1e9:
		return errors.New("price missing or out of range")
	case c.Issuer == "" || c.Audience == "" || c.Role == "":
		return errors.New("issuer, audience and role are required")
	case c.MaxBodyBytes <= 0 || c.MaxBodyBytes > 8<<20:
		return errors.New("MaxBodyBytes out of range")
	case c.MaxResponseBytes <= 0 || c.MaxResponseBytes > 16<<20:
		return errors.New("MaxResponseBytes out of range")
	case c.MaxOutputTokens <= 0 || c.MaxOutputTokens > 65_536:
		return errors.New("MaxOutputTokens out of range")
	case c.CallDeadline <= 0 || c.CallDeadline > 150*time.Second:
		return errors.New("CallDeadline must be in (0, 150s]")
	case c.RevalidateEvery <= 0 || c.RevalidateEvery > 10*time.Second:
		return errors.New("RevalidateEvery must be in (0, 10s]")
	}
	return nil
}
