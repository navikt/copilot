package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const bindingKind = "RepositoryBinding"

// RepositoryBindingSpec locks a GitHub repository, by id, to a namespace.
// The ids never change after create; a new binding replaces an old one.
type RepositoryBindingSpec struct {
	RepositoryID      int64  `json:"repositoryID"`
	RepositoryOwnerID int64  `json:"repositoryOwnerID"`
	WorkflowPath      string `json:"workflowPath"`
	Namespace         string `json:"namespace"`
}

// RepositoryBinding is the v1alpha1 object; oids are never in it.
type RepositoryBinding struct {
	APIVersion string                `json:"apiVersion"`
	Kind       string                `json:"kind"`
	Metadata   ObjectMeta            `json:"metadata"`
	Spec       RepositoryBindingSpec `json:"spec"`
	Status     struct {
		Conditions []Condition `json:"conditions"`
		// DeclarationVerifiedAt is set once the repo's default branch is seen
		// to declare the namespace (#3597). Apply refuses a binding without it.
		DeclarationVerifiedAt *time.Time `json:"declarationVerifiedAt"`
		RevokedAt             *time.Time `json:"revokedAt,omitempty"`
	} `json:"status"`
}

var workflowPathRe = regexp.MustCompile(`^\.github/workflows/[A-Za-z0-9._-]+\.ya?ml$`)

// bindingGuard is the binding routes' extra rule: a person through
// my-copilot only. A delegated app's caller never reaches these routes
// (apis, not apisFor), and this keeps it so if the mount changes.
func bindingGuard(c caller, ns string) error {
	if c.ClientID != "" || c.Kind != "" {
		return stErr(http.StatusForbidden, ReasonPersonTokenRequired, "repository bindings take a person's token from my-copilot")
	}
	return memberOf(c, ns)
}

func (s *server) createBinding(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns := r.PathValue("namespace")
	if err := bindingGuard(c, ns); err != nil {
		return err
	}
	in, err := decodeResource[RepositoryBindingSpec](w, r, bindingKind, ns, "")
	if err != nil {
		return err
	}
	if s.githubOrgID == 0 {
		return stErr(http.StatusServiceUnavailable, ReasonServiceUnavailable, "the GitHub organisation id is not configured")
	}
	sp := in.Spec
	// 400, not invalid's 422: the contract (5-api-flater) answers a wrong id with 400.
	badSpec := func(field, format string, a ...any) error {
		se := invalid(field, format, a...)
		se.code = http.StatusBadRequest
		return se
	}
	switch {
	case sp.Namespace != ns:
		return badSpec("spec.namespace", "must be %s, as metadata.namespace", ns)
	case sp.RepositoryID <= 0:
		return badSpec("spec.repositoryID", "must be a GitHub repository id")
	case sp.RepositoryOwnerID != s.githubOrgID:
		return badSpec("spec.repositoryOwnerID", "must be the navikt organisation id %d", s.githubOrgID)
	case !workflowPathRe.MatchString(sp.WorkflowPath):
		return badSpec("spec.workflowPath", "must be .github/workflows/<file>.yml")
	}
	if err := db.proposeBinding(r.Context(), c, in.Metadata, sp); err != nil {
		return err
	}
	return writeBinding(r.Context(), w, db, ns, in.Metadata.Name, http.StatusCreated)
}

func listBindings(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns := r.PathValue("namespace")
	if err := bindingGuard(c, ns); err != nil {
		return err
	}
	rows, err := db.pool.Query(r.Context(), `SELECT `+bindingCols+` FROM repository_bindings WHERE namespace = $1 ORDER BY name`, ns)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (RepositoryBinding, error) { return scanBinding(row) })
	if err != nil {
		return err
	}
	writeObject(w, http.StatusOK, map[string]any{"apiVersion": apiGroupVersion, "kind": "RepositoryBindingList", "items": emptyIfNil(items)})
	return nil
}

func getBinding(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if err := bindingGuard(c, ns); err != nil {
		return err
	}
	return writeBinding(r.Context(), w, db, ns, name, http.StatusOK)
}

func (s *server) approveBinding(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if err := bindingGuard(c, ns); err != nil {
		return err
	}
	var body struct {
		Generation int64 `json:"generation"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		return err
	}
	b, err := db.approveBinding(r.Context(), c, ns, name, body.Generation)
	if err != nil {
		return err
	}
	if s.notifier != nil {
		s.notifier.notify(fmt.Sprintf("RepositoryBinding godkjent: %s/%s, repo-ID %d, workflow %s, team %s",
			slackEscaper.Replace(ns), slackEscaper.Replace(name), b.Spec.RepositoryID, slackEscaper.Replace(b.Spec.WorkflowPath), slackEscaper.Replace(ns)))
	}
	writeObject(w, http.StatusOK, b)
	return nil
}

func revokeBinding(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if err := bindingGuard(c, ns); err != nil {
		return err
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		return err
	}
	reason, err := reasonText(body.Reason)
	if err != nil {
		return err
	}
	if err := db.revokeBinding(r.Context(), c, ns, name, reason); err != nil {
		return err
	}
	return writeBinding(r.Context(), w, db, ns, name, http.StatusOK)
}

const bindingCols = `namespace, name, uid::text, generation, resource_version, created_at, repository_id, repository_owner_id, workflow_path,
	proposed_by_oid::text, approved_by_oid::text, approved_generation, approved_at, declaration_verified_at, revoked_at`

// bindingRow is a binding plus what the API never returns (the oids).
type bindingRow struct {
	RepositoryBinding
	proposerOid string
	approverOid *string
}

func scanBindingRow(row pgx.Row) (bindingRow, error) {
	var b bindingRow
	var created time.Time
	var approvedGen *int64
	var approvedAt *time.Time
	var rv int64
	m := &b.Metadata
	if err := row.Scan(&m.Namespace, &m.Name, &m.UID, &m.Generation, &rv, &created, &b.Spec.RepositoryID, &b.Spec.RepositoryOwnerID,
		&b.Spec.WorkflowPath, &b.proposerOid, &b.approverOid, &approvedGen, &approvedAt, &b.Status.DeclarationVerifiedAt, &b.Status.RevokedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return b, errV1NotFound
		}
		return b, err
	}
	b.APIVersion, b.Kind = apiGroupVersion, bindingKind
	m.CreationTimestamp = &created
	m.ResourceVersion = strconv.FormatInt(rv, 10)
	b.Spec.Namespace = m.Namespace
	switch {
	case b.Status.RevokedAt != nil:
		b.Status.Conditions = []Condition{cond("Approved", false, "Revoked", m.Generation, *b.Status.RevokedAt)}
	case approvedGen != nil && *approvedGen == m.Generation:
		b.Status.Conditions = []Condition{cond("Approved", true, "Approved", m.Generation, *approvedAt)}
	default:
		b.Status.Conditions = []Condition{cond("Approved", false, "AwaitingApproval", m.Generation, created)}
	}
	return b, nil
}

func scanBinding(row pgx.Row) (RepositoryBinding, error) {
	b, err := scanBindingRow(row)
	return b.RepositoryBinding, err
}

func writeBinding(ctx context.Context, w http.ResponseWriter, db *DB, ns, name string, code int) error {
	b, err := scanBinding(db.pool.QueryRow(ctx, `SELECT `+bindingCols+` FROM repository_bindings WHERE namespace = $1 AND name = $2`, ns, name))
	if err != nil {
		return err
	}
	writeObject(w, code, b)
	return nil
}

func (d *DB) proposeBinding(ctx context.Context, c caller, m ObjectMeta, sp RepositoryBindingSpec) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO repository_bindings (namespace, name, repository_id, repository_owner_id, workflow_path, proposed_by, proposed_by_oid)
			VALUES ($1, $2, $3, $4, $5, $6, $7::uuid)`, m.Namespace, m.Name, sp.RepositoryID, sp.RepositoryOwnerID, sp.WorkflowPath, c.Ident, c.Oid)
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
			if pgErr.ConstraintName == "repository_bindings_one_active" {
				return conflict("spec.repositoryID", ReasonRepositoryAlreadyBound, "repository %d already has a binding that is not revoked", sp.RepositoryID)
			}
			return stErr(http.StatusConflict, ReasonAlreadyExists, "repositorybindings %q already exists", m.Name)
		}
		if err != nil {
			return err
		}
		gen := 1
		return auditV1(ctx, tx, c, "repository_binding_proposed", bindingKind, m.Namespace, m.Name, &gen,
			map[string]any{"repositoryID": sp.RepositoryID, "repositoryOwnerID": sp.RepositoryOwnerID, "workflowPath": sp.WorkflowPath})
	})
}

// approveBinding locks the row, so a concurrent change or revocation either
// lands first (and the generation or state check refuses) or waits.
func (d *DB) approveBinding(ctx context.Context, c caller, ns, name string, gen int64) (RepositoryBinding, error) {
	var out RepositoryBinding
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		b, err := scanBindingRow(tx.QueryRow(ctx, `SELECT `+bindingCols+` FROM repository_bindings WHERE namespace = $1 AND name = $2 FOR UPDATE`, ns, name))
		if err != nil {
			return err
		}
		switch {
		case b.Status.RevokedAt != nil:
			return conflict("", ReasonGenerationRevoked, "the binding is revoked")
		case gen != b.Metadata.Generation:
			return conflict("generation", ReasonGenerationNotPending, "generation %d is not the current generation %d", gen, b.Metadata.Generation)
		case b.proposerOid == c.Oid:
			return stErr(http.StatusForbidden, ReasonSelfApproval, "another person in the team must approve the binding")
		case b.approverOid != nil:
			return conflict("", ReasonAlreadyGranted, "the binding is already approved")
		}
		if _, err = tx.Exec(ctx, `UPDATE repository_bindings SET approved_by = $3, approved_by_oid = $4::uuid, approved_generation = generation,
			approved_at = clock_timestamp(), resource_version = resource_version + 1 WHERE namespace = $1 AND name = $2`, ns, name, c.Ident, c.Oid); err != nil {
			return err
		}
		g := int(gen)
		if err = auditV1(ctx, tx, c, "repository_binding_approved", bindingKind, ns, name, &g,
			map[string]any{"repositoryID": b.Spec.RepositoryID, "workflowPath": b.Spec.WorkflowPath}); err != nil {
			return err
		}
		out, err = scanBinding(tx.QueryRow(ctx, `SELECT `+bindingCols+` FROM repository_bindings WHERE namespace = $1 AND name = $2`, ns, name))
		return err
	})
	return out, err
}

func (d *DB) revokeBinding(ctx context.Context, c caller, ns, name, reason string) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		b, err := scanBindingRow(tx.QueryRow(ctx, `SELECT `+bindingCols+` FROM repository_bindings WHERE namespace = $1 AND name = $2 FOR UPDATE`, ns, name))
		if err != nil {
			return err
		}
		if b.Status.RevokedAt != nil {
			return conflict("", ReasonGenerationRevoked, "the binding is already revoked")
		}
		if _, err := tx.Exec(ctx, `UPDATE repository_bindings SET revoked_at = clock_timestamp(), revoked_by = $3, revoked_reason = $4,
			resource_version = resource_version + 1 WHERE namespace = $1 AND name = $2`, ns, name, c.Ident, reason); err != nil {
			return err
		}
		g := int(b.Metadata.Generation)
		return auditV1(ctx, tx, c, "repository_binding_revoked", bindingKind, ns, name, &g,
			map[string]any{"reason": reason, "repositoryID": b.Spec.RepositoryID, "by": "owner"})
	})
}
