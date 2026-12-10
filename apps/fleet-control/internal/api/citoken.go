package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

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
	se := ciStatus(err)
	if se == nil {
		writeStatus(w, r, "", err)
		return
	}
	if se.code == http.StatusUnauthorized || se.code == http.StatusForbidden {
		logCIDeny(r, se, err)
	} else if se.code >= 400 && se.code < 500 {
		logCIReject(r, se)
	}
	writeStatus(w, r, "", se)
}

// logCIReject logs the reason and spec paths of a refused CI request body; file values never reach the log.
func logCIReject(r *http.Request, se *statusError) {
	fields := make([]string, 0, len(se.causes))
	for _, c := range se.causes {
		fields = append(fields, c.Field)
	}
	slog.Warn("fleet-ci request rejected", "request_id", logClean(requestID(r)), "status", logClean(strconv.Itoa(se.code)),
		"reason", logClean(se.reason), "field", logClean(strings.Join(fields, ",")))
}

func ciStatus(err error) *statusError {
	switch {
	case errors.Is(err, auth.ErrUnauthorized):
		return stErr(http.StatusUnauthorized, ReasonUnauthorized, "")
	case errors.Is(err, auth.ErrGitHubForbidden):
		return stErr(http.StatusForbidden, ReasonForbidden, "")
	case errors.Is(err, auth.ErrWorkflowNotAllowed):
		// Says only what the team's own workflow file must say, so nothing leaks.
		return stErr(http.StatusForbidden, ReasonWorkflowNotAllowed, "bruk navikt/copilot/.github/workflows/fleet-deploy.yaml@v1")
	}
	se, _ := errors.AsType[*statusError](err)
	return se
}

// logCIDeny logs one line per refused CI request: the response says nothing, so this is how a refusal is diagnosed.
// Claim values come from the token: never the token itself, and every string through logClean.
func logCIDeny(r *http.Request, se *statusError, err error) {
	check, repo, ref, event, wfRef, wfSHA := "other", "", "", "", "", ""
	if d, ok := errors.AsType[*auth.DenyError](err); ok {
		check, repo, ref, event, wfRef, wfSHA = d.Check, d.RepositoryID, d.Ref, d.EventName, d.JobWorkflowRef, d.JobWorkflowSHA
	}
	if c := CIClaimsOf(r.Context()); c != nil {
		repo, ref, event, wfRef, wfSHA = strconv.FormatInt(c.RepositoryID, 10), c.Ref, c.EventName, c.JobWorkflowRef, c.JobWorkflowSHA
	}
	slog.Warn("fleet-ci request refused", "request_id", logClean(requestID(r)), "status", logClean(strconv.Itoa(se.code)), "reason", logClean(se.reason), "check", logClean(check),
		"repository_id", logClean(repo), "ref", logClean(ref), "event_name", logClean(event),
		"job_workflow_ref", logClean(wfRef), "job_workflow_sha", logClean(wfSHA))
}

// logClean drops control characters and caps s at 200 bytes (CodeQL go/log-injection).
func logClean(s string) string {
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "")
	}
	return s
}

// ciGuard keeps fleet-ci on POST applysets, and only while that route is mounted: elsewhere the GitHub token
// header, or a bearer token naming fleet-ci's azp, is 403 on every route, probes included. The azp is read
// without verification: it can only refuse, and costs no Texas call. On applysets, authorizeFleetCI refuses
// every caller but fleet-ci.
func ciGuard(a *auth.Authz, mounted bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mounted && r.Method == http.MethodPost && r.URL.Path == applySetsPath {
			next.ServeHTTP(w, r)
			return
		}
		_, hdr := r.Header[ciTokenHeader]
		if hdr || a.IsFleetCI(unverifiedAzp(r)) {
			writeCIStatus(w, r, auth.Deny("ci_guard", auth.ErrGitHubForbidden))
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
			writeCIStatus(w, r, auth.Deny("caller", auth.ErrGitHubForbidden))
			return
		}
		vals := r.Header.Values(ciTokenHeader)
		if len(vals) != 1 || vals[0] == "" {
			writeCIStatus(w, r, auth.Deny("token_missing", auth.ErrUnauthorized))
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
			writeCIStatus(w, r, auth.Deny("jti_replay", auth.ErrUnauthorized))
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ciClaimsKey{}, claims)))
	}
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

// unverifiedAzp is the azp claim of every bearer token on r, joined; only for refusing, never for admitting.
func unverifiedAzp(r *http.Request) []string {
	var azps []string
	for _, h := range r.Header.Values("Authorization") {
		tok, ok := strings.CutPrefix(h, "Bearer ")
		if !ok {
			continue
		}
		parts := strings.Split(tok, ".")
		if len(parts) != 3 {
			continue
		}
		var c struct {
			Azp string `json:"azp"`
		}
		if b, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil && json.Unmarshal(b, &c) == nil {
			azps = append(azps, c.Azp)
		}
	}
	return azps
}
