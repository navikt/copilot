package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

// applySetMaxBody is the core's own cap on an ApplySet body (contract §1).
const applySetMaxBody = 256 << 10

// declaration is spec.declaration: the repo's .nais/fleet/repositorybinding.yaml as the pinned workflow read it
// at the token's sha. It only picks one of the bindings the token's repository already has (#3597).
type declaration struct {
	Source     *source `json:"source,omitempty"`
	APIVersion string  `json:"apiVersion"`
	Kind       string  `json:"kind"`
	Metadata   struct {
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	} `json:"metadata"`
}

// applySets is POST applysets: fleet-ci forwards the platform workflow's ApplySet with the team's GitHub token.
// Identity, sha, ref and event come only from the token; the body is trusted as far as the pinned workflow is.
func (s *server) applySets(w http.ResponseWriter, r *http.Request) {
	claims := CIClaimsOf(r.Context())
	tc := callerOf(r.Context())
	db := s.db()
	if claims == nil || tc == nil {
		writeCIStatus(w, r, auth.Deny("caller", auth.ErrGitHubForbidden))
		return
	}
	if db == nil {
		writeCIStatus(w, r, errDBUnavailable)
		return
	}
	// First: with the switch on, the jti reservation in ciRoute is the only write.
	if err := db.ciKillSwitch(r.Context()); err != nil {
		writeCIStatus(w, r, err)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, applySetMaxBody))
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		writeCIStatus(w, r, stErr(http.StatusRequestEntityTooLarge, ReasonRequestTooLarge, "request body exceeds 256 KiB"))
		return
	}
	if err != nil || !json.Valid(raw) {
		writeCIStatus(w, r, stErr(http.StatusBadRequest, ReasonBadRequest, "the body is not valid JSON"))
		return
	}
	in, objs, err := parseApplySet(raw, claims)
	if err != nil {
		writeCIStatus(w, r, err)
		return
	}
	b, err := db.resolveBinding(r.Context(), claims, in.Spec.Declaration)
	if err != nil {
		writeCIStatus(w, r, err)
		return
	}
	for i := range objs {
		if verr := s.validateApplyObject(b, &objs[i]); verr != nil {
			writeCIStatus(w, r, verr)
			return
		}
	}
	preview := claims.EventName == "pull_request"
	// Unlocked pre-check so only an apply from the protected default branch spends the apply quota (M1);
	// lockBindingForApply repeats it on the locked row.
	if !preview && (claims.Ref != "refs/heads/"+b.Spec.DefaultBranch || !claims.RefProtected) {
		writeCIStatus(w, r, auth.Deny("ref_protected", stErr(http.StatusForbidden, ReasonBranchNotProtected,
			"apply runs only from the binding's default branch %q, and that branch must be protected", b.Spec.DefaultBranch)))
		return
	}
	if left, rerr := db.ciRate(r.Context(), b.Metadata.UID, preview); rerr != nil {
		if left > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(left.Seconds())+1))
		}
		writeCIStatus(w, r, rerr)
		return
	}
	c := caller{Kind: "Application", Ident: "fleet-ci", Azp: tc.azp, CI: true, BindingUID: b.Metadata.UID, CIActorID: claims.ActorID}
	c.CIAudit = map[string]any{"origin": originCI, "sha": claims.SHA, "run_id": claims.RunID, "run_attempt": claims.RunAttempt,
		"ci_actor_id": claims.ActorID, "repository_id": claims.RepositoryID, "binding_uid": b.Metadata.UID, "request_id": requestID(r)}
	if preview {
		// Before the first verified apply the binding may not be this repo's yet: validation only, nothing live.
		if b.Status.DeclarationVerifiedAt == nil {
			writeObject(w, http.StatusOK, previewOut{APIVersion: apiGroupVersion, Kind: "ApplySet", Status: previewStatus{Causes: []previewCause{}}})
			return
		}
		out, perr := db.previewApply(r.Context(), c, s.operatorTeam, claims, b.Metadata.UID, objs)
		if perr != nil {
			// The preview locks rows like an apply (#3818): busy behind one is a retry, never a partial answer.
			if se, ok := errors.AsType[*statusError](perr); ok && se.code == http.StatusServiceUnavailable {
				w.Header().Set("Retry-After", "5")
			}
			writeCIStatus(w, r, perr)
			return
		}
		writeObject(w, http.StatusOK, out)
		return
	}
	sum := sha256.Sum256(raw)
	out, err := db.applyObjects(r.Context(), c, s.operatorTeam, claims, b.Metadata.UID, hex.EncodeToString(sum[:]), in.Spec.Declaration, objs, requestID(r),
		func() bool { return s.ci.WorkflowAllowed(claims.JobWorkflowSHA) })
	if err != nil {
		writeCIStatus(w, r, err)
		return
	}
	writeObject(w, out.code, json.RawMessage(out.body))
	// Only after commit, never on replay; a client that hangs up does not cancel them.
	nctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	for _, p := range out.published {
		s.notifyServer(nctx, db, "auto", p.ns, p.name, "owner", p.changed...)
	}
}

// requestID is fleet-ci's X-Request-Id for the audit row, dropped unless short and plain.
func requestID(r *http.Request) string {
	if id := r.Header.Get("X-Request-Id"); requestIDRe.MatchString(id) {
		return id
	}
	return ""
}

var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// db is the store as *DB, or nil when it is down or not a database.
func (s *server) db() *DB {
	if box := s.store.Load(); box != nil {
		d, _ := box.snapshotStore.(*DB)
		return d
	}
	return nil
}

// resolveBinding is design A4: the token's repository and owner ids pick the candidates, the declaration only
// chooses among them. None: 404. Only revoked: 403. No declaration: 403 DeclarationMissing. No approved,
// live binding with the declared namespace/name: 403 DeclarationMismatch.
func (d *DB) resolveBinding(ctx context.Context, gh *auth.GitHubClaims, decl *declaration) (bindingRow, error) {
	rows, err := d.pool.Query(ctx, `SELECT `+repoBindingCols+` FROM repository_bindings
		WHERE repository_id = $1 AND repository_owner_id = $2 ORDER BY namespace, name`, gh.RepositoryID, gh.RepositoryOwnerID)
	if err != nil {
		return bindingRow{}, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (bindingRow, error) { return scanBindingRow(row) })
	if err != nil {
		return bindingRow{}, err
	}
	live := 0
	for _, b := range all {
		if b.Status.RevokedAt == nil {
			live++
		}
	}
	switch {
	case len(all) == 0:
		return bindingRow{}, stErr(http.StatusNotFound, ReasonNotFound, "no repository binding for this repository")
	case live == 0:
		return bindingRow{}, auth.Deny("revoked", stErr(http.StatusForbidden, ReasonForbidden, "the repository binding is revoked"))
	case decl == nil:
		return bindingRow{}, auth.Deny("declaration_missing", stErr(http.StatusForbidden, ReasonDeclarationMissing,
			"the repository has no .nais/fleet/repositorybinding.yaml on this commit"))
	case decl.APIVersion != apiGroupVersion || decl.Kind != bindingKind || decl.Metadata.Namespace == "" || decl.Metadata.Name == "":
		return bindingRow{}, invalid("spec.declaration", "must be apiVersion %s, kind %s, with metadata.namespace and metadata.name",
			apiGroupVersion, bindingKind)
	}
	for _, b := range all {
		if b.Metadata.Namespace == decl.Metadata.Namespace && b.Metadata.Name == decl.Metadata.Name && bindingLive(b) {
			return b, nil
		}
	}
	return bindingRow{}, auth.Deny("declaration_mismatch", stErr(http.StatusForbidden, ReasonDeclarationMismatch,
		"the declaration does not name an approved repository binding for this repository"))
}

func bindingLive(b bindingRow) bool {
	// scanBindingRow sets Ready=True only when approved_generation = generation and not revoked.
	return b.Status.RevokedAt == nil && slices.ContainsFunc(b.Status.Conditions, func(c Condition) bool { return c.Type == "Ready" && c.Status == "True" })
}

// startApplyTx is the first statement of an apply transaction: every lock after it (advisory, FOR UPDATE)
// waits at most 5 s, then lockBindingForApply answers 503.
func startApplyTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`)
	return err
}

// lockBindingForApply is design B2: the binding row FOR UPDATE, re-authorised against the token, and the
// token's ref must be the locked row's default branch, protected. The caller ran startApplyTx first.
func lockBindingForApply(ctx context.Context, tx pgx.Tx, gh *auth.GitHubClaims, uid string) (bindingRow, error) {
	b, err := scanBindingRow(tx.QueryRow(ctx, `SELECT `+repoBindingCols+` FROM repository_bindings WHERE uid = $1::uuid FOR UPDATE`, uid))
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "55P03" {
		return b, stErr(http.StatusServiceUnavailable, ReasonServiceUnavailable, "the repository binding is busy; retry with a fresh token")
	}
	if errors.Is(err, errV1NotFound) || err == nil && (b.Spec.RepositoryID != gh.RepositoryID ||
		b.Spec.RepositoryOwnerID != gh.RepositoryOwnerID || !bindingLive(b)) {
		return b, auth.Deny("repository_binding", stErr(http.StatusForbidden, ReasonForbidden, "the repository binding is no longer approved"))
	}
	if err != nil {
		return b, err
	}
	// Checked on the locked row: a branch read before the lock may be stale.
	if gh.Ref != "refs/heads/"+b.Spec.DefaultBranch || !gh.RefProtected {
		return b, auth.Deny("ref_protected", stErr(http.StatusForbidden, ReasonBranchNotProtected,
			"apply runs only from the binding's default branch %q, and that branch must be protected", b.Spec.DefaultBranch))
	}
	return b, nil
}

// verifyDeclaration is design B4 on the row lockBindingForApply locked: the first verification sets
// declaration_verified_at; the partial unique index gives one verified binding per repository, and the loser
// gets 409 RepositoryAlreadyBound. Already verified: nothing to do.
func verifyDeclaration(ctx context.Context, tx pgx.Tx, c caller, gh *auth.GitHubClaims, b bindingRow, requestID string) error {
	if b.Status.DeclarationVerifiedAt != nil {
		return nil
	}
	tag, err := tx.Exec(ctx, `UPDATE repository_bindings SET declaration_verified_at = clock_timestamp(), resource_version = resource_version + 1
		WHERE uid = $1::uuid AND declaration_verified_at IS NULL AND revoked_at IS NULL AND approved_generation = generation`, b.Metadata.UID)
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" && pgErr.ConstraintName == "repository_bindings_one_verified" {
		return conflict("spec.declaration", ReasonRepositoryAlreadyBound, "another team's binding already holds this repository")
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("verify binding %s: %d rows updated, want 1", b.Metadata.UID, tag.RowsAffected())
	}
	g := int(b.Metadata.Generation)
	return auditV1(ctx, tx, c, "binding_declaration_verified", bindingKind, b.Metadata.Namespace, b.Metadata.Name, &g,
		map[string]any{"origin": originCI, "sha": gh.SHA, "run_id": gh.RunID, "run_attempt": gh.RunAttempt, "ci_actor_id": gh.ActorID,
			"repository_id": gh.RepositoryID, "binding_uid": b.Metadata.UID, "request_id": requestID})
}
