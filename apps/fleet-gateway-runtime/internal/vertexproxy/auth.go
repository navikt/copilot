package vertexproxy

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
)

// Claims are the signature-verified claims of a Substrate actor JWT.
// Signature and key handling belong to the Verifier; this package checks what the token is for.
type Claims struct {
	Issuer    string
	Subject   string
	Audience  []string
	NotBefore time.Time
	Expires   time.Time
}

// Actor is the job attempt named by a verified token's sub: actor/fleet-<team>/j-<job>-<attempt> (design ch. 1).
type Actor struct {
	Team    string
	JobID   string
	Attempt string
}

var (
	// ErrInvalidToken from a Verifier means a bad token (401). Any other Verifier error is an outage (503).
	ErrInvalidToken = errors.New("invalid token")
	// ErrNoAccess: no live lease for this attempt, or no access to this model (403).
	ErrNoAccess = errors.New("no access")
)

// Verifier checks the bearer token's signature and returns its claims.
type Verifier interface {
	Verify(ctx context.Context, bearer string) (Claims, error)
}

// Grant is what Authz returns for an allowed call. Team is the only value used for labels and the ledger.
// Workload is the client ID of the app that ordered the job, from fleet-control's lease answer, never from
// the token; empty for a person's job from my-copilot.
// Lease is the generation the call was admitted on; the call runs only while it is live. A grant without one
// is refused.
type Grant struct {
	Team, JobID, Attempt, LeaseID, Workload string
	Lease                                   *Lease
}

// Authz resolves the actor's attempt to its live lease and keeps checking it during a call.
// Authorize must reject a stale or unknown attempt, cancel, kill switch, revoked grants and expired leases;
// Revalidate repeats that for the same attempt. model is the alias the caller asked for.
// Authorize and Revalidate publish every lease verdict through Leases, the only writer of a lease end.
type Authz interface {
	Authorize(ctx context.Context, a Actor, model string) (Grant, error)
	Revalidate(ctx context.Context, g Grant) error
}

// clockSkew is the tolerance on exp and nbf.
const clockSkew = 60 * time.Second

// subRe: atespace fleet-<team> is a namespace name (DNS-1123 label, at most 63), job and attempt are canonical
// positive integers. worker-for-actor/ tokens and every other shape fail.
var subRe = regexp.MustCompile(`^actor/(fleet-[a-z0-9](?:[-a-z0-9]{0,55}[a-z0-9])?)/j-([1-9][0-9]{0,17})-([1-9][0-9]{0,8})$`)

// actor checks the claims and returns the attempt they name. ok is false for any claim that does not fit.
func (c Config) actor(cl Claims, now time.Time) (Actor, bool) {
	if cl.Issuer != c.Issuer || len(cl.Audience) != 1 || cl.Audience[0] != c.Audience ||
		cl.Expires.IsZero() || !now.Before(cl.Expires.Add(clockSkew)) ||
		cl.NotBefore.IsZero() || now.Before(cl.NotBefore.Add(-clockSkew)) {
		return Actor{}, false
	}
	m := subRe.FindStringSubmatch(cl.Subject)
	if m == nil {
		return Actor{}, false
	}
	return Actor{Team: strings.TrimPrefix(m[1], "fleet-"), JobID: m[2], Attempt: m[3]}, true
}
