package vertexproxy

import (
	"context"
	"errors"
	"slices"
	"time"
)

// Claims are the already signature-verified claims of an Entra app token.
// Signature and key handling belong to the Verifier; this package checks what the token is for.
type Claims struct {
	Issuer          string
	Audience        []string
	AuthorizedParty string // azp: the only source of the caller's profile
	IDType          string // idtyp
	Roles           []string
	NotBefore       time.Time
	Expires         time.Time
}

var (
	// ErrInvalidToken from a Verifier means a bad token (401). Any other Verifier error is an outage (503).
	ErrInvalidToken = errors.New("invalid token")
	// ErrUnknownProfile: the profile is unknown, unverified or revoked (401).
	ErrUnknownProfile = errors.New("unknown profile")
	// ErrNoAccess: a verified profile without access to this job or model (403).
	ErrNoAccess = errors.New("no access")
)

// Verifier checks the bearer token's signature and returns its claims.
type Verifier interface {
	Verify(ctx context.Context, bearer string) (Claims, error)
}

// Grant is what Authz returns for an allowed call. Team is the only value used for labels and the ledger.
type Grant struct{ Team, JobID, LeaseID, Profile string }

// Authz resolves the profile to a job grant and keeps checking it during a call.
// leaseID is the caller's claim of the attempt; it must equal the active lease or the call is ErrNoAccess.
// model is the alias the caller asked for; an unknown profile is ErrUnknownProfile before any model verdict.
// Authorize must reject cancel, kill switch, revoked grants and expired leases; Revalidate repeats that for the same profile: Grant.Profile must be the verified azp.
// LeaseExpirer is optional for an Authz that knows when the lease ends locally. Dispatch then cancels the
// open call at that time unless a revalidation has moved it, since the revalidation ticker alone can miss it.
type LeaseExpirer interface {
	LeaseValidUntil(g Grant) (time.Time, bool)
}

type Authz interface {
	Authorize(ctx context.Context, azp, jobID, leaseID, model string) (Grant, error)
	Revalidate(ctx context.Context, g Grant) error
}

func (c Config) claimsOK(cl Claims, now time.Time) bool {
	return cl.Issuer == c.Issuer &&
		len(cl.Audience) == 1 && cl.Audience[0] == c.Audience &&
		cl.IDType == "app" &&
		cl.AuthorizedParty != "" &&
		slices.Contains(cl.Roles, c.Role) &&
		!cl.Expires.IsZero() && now.Before(cl.Expires) &&
		(cl.NotBefore.IsZero() || !now.Before(cl.NotBefore))
}
