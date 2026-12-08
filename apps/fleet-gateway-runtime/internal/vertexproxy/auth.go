package vertexproxy

import (
	"context"
	"errors"
	"time"

	"github.com/navikt/copilot/lib/actorjwt"
)

// Claims, Actor and ErrInvalidToken come from the shared verifier module.
type (
	Claims = actorjwt.Claims
	Actor  = actorjwt.Actor
)

// ErrInvalidToken from a Verifier means a bad token (401). Any other Verifier error is an outage (503).
var ErrInvalidToken = actorjwt.ErrInvalidToken

// ErrNoAccess: no live lease for this attempt, or no access to this model (403).
var ErrNoAccess = errors.New("no access")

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
const clockSkew = actorjwt.ClockSkew

// actor checks the claims and returns the attempt they name. ok is false for any claim that does not fit.
func (c Config) actor(cl Claims, now time.Time) (Actor, bool) {
	return actorjwt.Parse(cl, c.Issuer, c.Audience, now)
}
