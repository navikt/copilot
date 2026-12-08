package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/navikt/copilot/lib/actorjwt"
)

// The person's token for an agent job (#3745, mcp-pilot-design parts 2, 3 and 6).
const (
	personTokenFloor    = 2 * time.Minute  // never used with less left
	personTokenCacheTTL = 60 * time.Second // and never cached longer
	personTokenCacheMax = 10000
	// Longer than any fetch, so a counter outlives the fetch it guards.
	personTokenEvictTTL = 5 * time.Minute
)

// errNoPersonToken: fleet-control has no token for this lease, or it is too close to expiry. 403 McpUnavailable.
var errNoPersonToken = errors.New("no person token for this lease")

type personToken struct {
	leaseID  string
	token    string //nolint:gosec // the person's token; never logged
	navIdent string
	exp      time.Time
}

// personTokenKey is team, job and attempt from the verified actor JWT; the entry also holds the lease id.
func personTokenKey(a actorjwt.Actor) string {
	return strconv.Quote(a.Team) + " " + strconv.Quote(a.JobID) + " " + strconv.Quote(a.Attempt)
}

// forgetPersonToken drops the cached token of this attempt, whatever lease it was fetched under.
// It also bumps the attempt's eviction counter, so a fetch already in flight never caches its answer.
func (a *agentIngress) forgetPersonToken(act actorjwt.Actor) {
	key := personTokenKey(act)
	a.evictMu.Lock()
	defer a.evictMu.Unlock()
	n, _ := a.evictions.Get(key)
	a.evictions.Set(key, n+1, personTokenEvictTTL)
	a.tokens.Pop(key)
}

// personToken returns the person's token for exactly this attempt and lease, from the cache or fleet-control.
func (a *agentIngress) personToken(ctx context.Context, act actorjwt.Actor, l *agentLease) (personToken, error) {
	key := personTokenKey(act)
	if pt, ok := a.tokens.Get(key); ok {
		// The 2-minute floor is checked right before the OBO, cached or not.
		if pt.leaseID == l.LeaseID {
			return pt, nil
		}
		// Another lease: never served again.
		a.tokens.Pop(key)
	}
	a.evictMu.Lock()
	gen, _ := a.evictions.Get(key)
	a.evictMu.Unlock()
	pt, err := a.fetchPersonToken(ctx, act, l.LeaseID)
	if err != nil {
		return personToken{}, err
	}
	now := a.now()
	// A fetch that ends after the lease is not cached, so it cannot undo an eviction for that lease.
	if !now.Before(l.validUntil) {
		return personToken{}, errNoAgentLease
	}
	// Valid until the floor, and at most a minute: a later lease lookup decides again either way.
	// An eviction during the fetch wins: this call goes on under its own lease check, but nothing is cached.
	a.evictMu.Lock()
	defer a.evictMu.Unlock()
	if cur, _ := a.evictions.Get(key); cur == gen {
		a.tokens.Set(key, pt, min(pt.exp.Sub(a.now()), personTokenCacheTTL))
	}
	return pt, nil
}

// fetchPersonToken asks fleet-control with the gateway's own app token. Only no-store answers are verdicts.
func (a *agentIngress) fetchPersonToken(ctx context.Context, act actorjwt.Actor, leaseID string) (personToken, error) {
	ctx, cancel := context.WithTimeout(ctx, agentLookupTimeout)
	defer cancel()
	tok, err := a.fleetControl.m2mToken(ctx)
	if err != nil {
		return personToken{}, err
	}
	q := url.Values{"job_id": {act.JobID}, "team": {act.Team}, "attempt": {act.Attempt}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.fleetControl.cfg.FleetControlURL+"/internal/v1/runtime/orderertokens?"+q.Encode(), nil)
	if err != nil {
		return personToken{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := a.client.Do(req) //nolint:gosec // endpoint validated at startup
	if err != nil {
		return personToken{}, errors.New("person token fetch failed")
	}
	defer func() { _ = resp.Body.Close() }()
	verdict := resp.Header.Get("Cache-Control") == "no-store"
	switch {
	case resp.StatusCode == http.StatusOK && verdict:
	case (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone) && verdict:
		return personToken{}, errNoPersonToken
	default:
		return personToken{}, fmt.Errorf("person token fetch: status %d", resp.StatusCode)
	}
	var out struct {
		Token      string    `json:"token"`
		ExpiresAt  time.Time `json:"expires_at"`
		OrdererOid string    `json:"orderer_oid"`
		LeaseID    string    `json:"lease_id"`
	}
	if err := decodeWhole(resp.Body, &out); err != nil {
		return personToken{}, errors.New("person token fetch: invalid answer")
	}
	// The lease was replaced between the lookup and the fetch: this token belongs to another lease.
	if out.LeaseID != leaseID {
		return personToken{}, errNoPersonToken
	}
	c, ok := tokenClaims(out.Token)
	if !ok || out.OrdererOid == "" || out.ExpiresAt.IsZero() || c.NAVIdent == "" || c.Exp <= 0 {
		return personToken{}, errors.New("person token fetch: incomplete answer")
	}
	if c.Oid != out.OrdererOid {
		slog.Warn("agent ingress: person token oid does not match the job's orderer", "job", act.JobID, "attempt", act.Attempt)
		return personToken{}, errNoPersonToken
	}
	exp := time.Unix(c.Exp, 0)
	if out.ExpiresAt.Before(exp) {
		exp = out.ExpiresAt
	}
	return personToken{leaseID: leaseID, token: out.Token, navIdent: c.NAVIdent, exp: exp}, nil
}

type personClaims struct {
	Oid      string `json:"oid"`
	NAVIdent string `json:"NAVident"`
	Exp      int64  `json:"exp"`
}

// tokenClaims reads the payload without checking the signature: the token comes from fleet-control over TLS,
// on the gateway's authenticated call, and Texas checks it again in the OBO exchange.
func tokenClaims(tok string) (personClaims, bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return personClaims{}, false
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	var c personClaims
	if err != nil || json.Unmarshal(b, &c) != nil {
		return personClaims{}, false
	}
	return c, true
}
