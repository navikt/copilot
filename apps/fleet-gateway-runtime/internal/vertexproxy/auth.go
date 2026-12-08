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

// ErrNoAccess: no live lease for this kjøring, or no access to this model (403).
var ErrNoAccess = errors.New("no access")

// Verifier checks the bearer token's signature and returns its claims.
type Verifier interface {
	Verify(ctx context.Context, bearer string) (Claims, error)
}

// Grant is what Authz returns for an allowed call. Team is the only value used for labels and the ledger.
// SessionUID and LeaseID come from fleet-control's lease answer, never from the token.
// Lease is the generation the call was admitted on; the call runs only while it is live. A grant without one
// is refused.
type Grant struct {
	Team, RunUID, SessionUID, LeaseID string
	Lease                             *Lease
}

// Authz resolves the actor's kjøring to its live lease and keeps checking it during a call.
// Authorize must reject an ended or unknown kjøring, kill switch, revoked grants and expired leases;
// Revalidate repeats that for the same kjøring. model is the alias the caller asked for.
// Authorize and Revalidate publish every lease verdict through Leases, the only writer of a lease end.
type Authz interface {
	Authorize(ctx context.Context, a Actor, model string) (Grant, error)
	Revalidate(ctx context.Context, g Grant) error
}

// clockSkew is the tolerance on exp and nbf.
const clockSkew = actorjwt.ClockSkew

// actor checks the claims and returns the kjøring they name. ok is false for any claim that does not fit.
func (c Config) actor(cl Claims, now time.Time) (Actor, bool) {
	return actorjwt.Parse(cl, c.Issuer, c.Audience, now)
}
