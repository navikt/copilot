package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

// ciTokenHeader carries the workflow's GitHub OIDC token from fleet-ci (contract §3).
const ciTokenHeader = "X-Fleet-Github-Token" //nolint:gosec // a header name, not a credential

const applySetsPath = apisPrefix + "/applysets"

// jtiRetention keeps a used jti well past the token's own window (exp + 60 s skew), so a replica whose clock lags
// the database's cannot see a pruned row and accept the token again.
const jtiRetention = 5 * time.Minute

// jtiStore reserves a GitHub token's jti once across all replicas.
type jtiStore interface {
	ReserveJTI(ctx context.Context, jti string, until time.Time) (bool, error)
}

type ciClaimsKey struct{}

// CIClaimsOf returns the GitHub claims ciRoute verified, or nil outside it (#3599 reads them).
func CIClaimsOf(ctx context.Context) *auth.GitHubClaims {
	c, _ := ctx.Value(ciClaimsKey{}).(*auth.GitHubClaims)
	return c
}

// writeCIStatus answers fleet-ci in metav1.Status without saying which check failed: 401 and 403 have an empty
// message and no details.
func writeCIStatus(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrUnauthorized):
		writeStatus(w, r, "", stErr(http.StatusUnauthorized, ReasonUnauthorized, ""))
	case errors.Is(err, auth.ErrGitHubForbidden):
		writeStatus(w, r, "", stErr(http.StatusForbidden, ReasonForbidden, ""))
	default:
		writeStatus(w, r, "", err)
	}
}

// ciHeaderGuard refuses the GitHub token header on every route but POST applysets, before any token check.
// On applysets, authorizeFleetCI refuses every caller but fleet-ci.
func ciHeaderGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Header[ciTokenHeader]; ok && (r.Method != http.MethodPost || r.URL.Path != applySetsPath) {
			writeCIStatus(w, r, auth.ErrGitHubForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ciRoute runs after authorizeFleetCI: exactly one GitHub token, verified, its jti not seen before. Then h gets
// the claims through CIClaimsOf.
func (s *server) ciRoute(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c := callerOf(r.Context()); c == nil || c.typ != callerFleetCI || s.ci == nil {
			writeCIStatus(w, r, auth.ErrGitHubForbidden)
			return
		}
		vals := r.Header.Values(ciTokenHeader)
		if len(vals) != 1 || vals[0] == "" {
			writeCIStatus(w, r, auth.ErrUnauthorized)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		claims, err := s.ci.Verify(ctx, vals[0])
		if err != nil {
			writeCIStatus(w, r, err)
			return
		}
		var js jtiStore
		if box := s.store.Load(); box != nil {
			js, _ = box.snapshotStore.(jtiStore)
		}
		if js == nil {
			writeCIStatus(w, r, errDBUnavailable)
			return
		}
		fresh, err := js.ReserveJTI(ctx, claims.JTI, claims.Expiry.Add(auth.GitHubSkew+jtiRetention))
		if err != nil {
			writeCIStatus(w, r, err)
			return
		}
		if !fresh {
			writeCIStatus(w, r, auth.ErrUnauthorized)
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ciClaimsKey{}, claims)))
	}
}

// applySetsPending stands in until #3599 builds applysets: the token is verified and its jti spent, nothing is applied.
func applySetsPending(w http.ResponseWriter, r *http.Request) {
	writeStatus(w, r, "", stErr(http.StatusNotFound, ReasonNotFound, "applysets is not available yet"))
}

// ReserveJTI inserts jti once; false means it was used before. Expired rows are pruned on the way.
func (d *DB) ReserveJTI(ctx context.Context, jti string, until time.Time) (bool, error) {
	if _, err := d.pool.Exec(ctx, `DELETE FROM ci_token_jti WHERE expires_at < now()`); err != nil {
		return false, err
	}
	tag, err := d.pool.Exec(ctx, `INSERT INTO ci_token_jti (jti, expires_at) VALUES ($1, $2) ON CONFLICT (jti) DO NOTHING`, jti, until)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
