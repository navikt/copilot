package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

// applySetMaxBody is the core's own cap on an ApplySet body (contract §1).
const applySetMaxBody = 256 << 10

// declaration is spec.declaration: the repo's .nais/fleet/repositorybinding.yaml as the pinned workflow read it
// at the token's sha. It only picks one of the bindings the token's repository already has (#3597).
type declaration struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	} `json:"metadata"`
}

// errApplyPending ends the apply transaction until #3599 adds the objects: everything rolls back, so the slot
// is never kept by an apply that stored nothing.
var errApplyPending = stErr(http.StatusNotFound, ReasonNotFound, "applysets is not available yet")

// applySets runs the #3597 checks: binding from the token, declaration, default branch, first verification.
// #3599 adds the objects; until then nothing commits and the answer is 404.
func (s *server) applySets(w http.ResponseWriter, r *http.Request) {
	claims := CIClaimsOf(r.Context())
	tc := callerOf(r.Context())
	db := s.db()
	if claims == nil || tc == nil {
		writeCIStatus(w, r, auth.ErrGitHubForbidden)
		return
	}
	if db == nil {
		writeCIStatus(w, r, errDBUnavailable)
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
	// shortcut: only spec.declaration is read; #3599 decodes the whole ApplySet strictly.
	var in struct {
		Spec struct {
			Declaration *declaration `json:"declaration"`
		} `json:"spec"`
	}
	if json.Unmarshal(raw, &in) != nil {
		writeCIStatus(w, r, invalid("spec.declaration", "is not a RepositoryBinding declaration"))
		return
	}
	b, err := db.resolveBinding(r.Context(), claims, in.Spec.Declaration)
	if err != nil {
		writeCIStatus(w, r, err)
		return
	}
	if claims.EventName == "pull_request" {
		writeCIStatus(w, r, errApplyPending)
		return
	}
	c := caller{Kind: "Application", Ident: "fleet-ci", Azp: tc.azp, CI: true}
	writeCIStatus(w, r, db.applyBinding(r.Context(), c, claims, b.Metadata.UID, func(context.Context, pgx.Tx, bindingRow) error {
		return errApplyPending
	}))
}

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
		return bindingRow{}, stErr(http.StatusForbidden, ReasonForbidden, "the repository binding is revoked")
	case decl == nil || decl.Metadata.Namespace == "" || decl.Metadata.Name == "":
		return bindingRow{}, stErr(http.StatusForbidden, ReasonDeclarationMissing,
			"the repository has no .nais/fleet/repositorybinding.yaml on this commit")
	case decl.APIVersion != apiGroupVersion || decl.Kind != bindingKind:
		return bindingRow{}, invalid("spec.declaration", "apiVersion must be %s and kind %s", apiGroupVersion, bindingKind)
	}
	for _, b := range all {
		if b.Metadata.Namespace == decl.Metadata.Namespace && b.Metadata.Name == decl.Metadata.Name && bindingLive(b) {
			return b, nil
		}
	}
	return bindingRow{}, stErr(http.StatusForbidden, ReasonDeclarationMismatch,
		"the declaration does not name an approved repository binding for this repository")
}

func bindingLive(b bindingRow) bool {
	// scanBindingRow sets Approved=True only when approved_generation = generation and not revoked.
	return b.Status.RevokedAt == nil && len(b.Status.Conditions) == 1 && b.Status.Conditions[0].Status == "True"
}

// applyBinding is design B2 and B4 in one transaction: lock the binding, re-authorise it against the token,
// require its default branch, protected, and on first use take the repository's global slot. effects runs in
// the same transaction; its error rolls everything back, the slot included.
func (d *DB) applyBinding(ctx context.Context, c caller, gh *auth.GitHubClaims, uid string,
	effects func(context.Context, pgx.Tx, bindingRow) error) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		b, err := scanBindingRow(tx.QueryRow(ctx, `SELECT `+repoBindingCols+` FROM repository_bindings WHERE uid = $1::uuid FOR UPDATE`, uid))
		if errors.Is(err, errV1NotFound) || err == nil && (b.Spec.RepositoryID != gh.RepositoryID ||
			b.Spec.RepositoryOwnerID != gh.RepositoryOwnerID || !bindingLive(b)) {
			return stErr(http.StatusForbidden, ReasonForbidden, "the repository binding is no longer approved")
		}
		if err != nil {
			return err
		}
		// Checked on the locked row: a branch read before the lock may be stale.
		if gh.Ref != "refs/heads/"+b.Spec.DefaultBranch || !gh.RefProtected {
			return stErr(http.StatusForbidden, ReasonBranchNotProtected,
				"apply runs only from the binding's default branch %q, and that branch must be protected", b.Spec.DefaultBranch)
		}
		if b.Status.DeclarationVerifiedAt == nil {
			if err := verifyDeclaration(ctx, tx, c, gh, b); err != nil {
				return err
			}
		}
		return effects(ctx, tx, b)
	})
}

// verifyDeclaration sets declaration_verified_at; the partial unique index gives one verified binding per
// repository, and the loser gets 409 RepositoryAlreadyBound.
func verifyDeclaration(ctx context.Context, tx pgx.Tx, c caller, gh *auth.GitHubClaims, b bindingRow) error {
	_, err := tx.Exec(ctx, `UPDATE repository_bindings SET declaration_verified_at = clock_timestamp(), resource_version = resource_version + 1
		WHERE uid = $1::uuid AND declaration_verified_at IS NULL AND revoked_at IS NULL AND approved_generation = generation`, b.Metadata.UID)
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" && pgErr.ConstraintName == "repository_bindings_one_verified" {
		return conflict("spec.declaration", ReasonRepositoryAlreadyBound, "another team's binding already holds this repository")
	}
	if err != nil {
		return err
	}
	g := int(b.Metadata.Generation)
	return auditV1(ctx, tx, c, "binding_declaration_verified", bindingKind, b.Metadata.Namespace, b.Metadata.Name, &g,
		map[string]any{"origin": originCI, "sha": gh.SHA, "run_id": gh.RunID, "ci_actor_id": gh.ActorID, "repository_id": gh.RepositoryID})
}
