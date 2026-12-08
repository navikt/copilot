package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const bindingKind = "RepositoryBinding"

// branchName is the migration's check on default_branch.
var branchName = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)

// RepositoryBindingSpec locks a GitHub repository, by id, to a namespace.
// The ids never change after create; a new binding replaces an old one.
type RepositoryBindingSpec struct {
	RepositoryID      int64  `json:"repositoryID"`
	RepositoryOwnerID int64  `json:"repositoryOwnerID"`
	Namespace         string `json:"namespace"`
	// DefaultBranch is the only branch apply accepts (#3597), "main" when not given.
	DefaultBranch string `json:"defaultBranch"`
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

// bindingGuard is the binding routes' extra rule: a person through
// my-copilot only. A delegated app's caller never reaches these routes
// (apis, not apisFor), and this keeps it so if the mount changes.
func bindingGuard(c caller, ns string) error {
	if c.ClientID != "" || c.Kind != "" {
		return stErr(http.StatusUnauthorized, ReasonPersonTokenRequired, "repository bindings take a person's token from my-copilot")
	}
	return memberOf(c, ns)
}

func (s *server) createBinding(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns := r.PathValue("namespace")
	if err := bindingGuard(c, ns); err != nil {
		return err
	}
	var in resourceIn[RepositoryBindingSpec]
	if err := decodeBindingBody(w, r, &in); err != nil {
		return err
	}
	switch {
	case in.APIVersion != apiGroupVersion || in.Kind != bindingKind:
		return invalid("kind", "apiVersion must be %s and kind %s", apiGroupVersion, bindingKind)
	case in.Metadata.Namespace != ns:
		return invalid("metadata.namespace", "must be %s, as in the path", ns)
	case !dnsLabelRegex.MatchString(in.Metadata.Name):
		return invalid("metadata.name", "must be a lowercase DNS label")
	}
	if err := validateMeta(in.Metadata); err != nil {
		return err
	}
	if len(in.Metadata.Labels) > 0 || len(in.Metadata.Annotations) > 0 {
		return invalid("metadata", "labels and annotations are not supported on RepositoryBinding")
	}
	if s.githubOrgID <= 0 {
		return stErr(http.StatusServiceUnavailable, ReasonServiceUnavailable, "the GitHub organisation id is not configured")
	}
	sp := in.Spec
	switch {
	case sp.Namespace != ns:
		return invalid("spec.namespace", "must be %s, as metadata.namespace", ns)
	case sp.RepositoryID <= 0:
		return invalid("spec.repositoryID", "must be a GitHub repository id")
	case sp.RepositoryOwnerID != s.githubOrgID:
		return invalid("spec.repositoryOwnerID", "must be the navikt organisation id %d", s.githubOrgID)
	}
	if sp.DefaultBranch == "" {
		sp.DefaultBranch = "main"
	}
	if !branchName.MatchString(sp.DefaultBranch) || len(sp.DefaultBranch) > 255 || strings.Contains(sp.DefaultBranch, "..") {
		return invalid("spec.defaultBranch", "must be a branch name such as main")
	}
	if err := db.proposeBinding(r.Context(), c, in.Metadata, sp); err != nil {
		return err
	}
	if err := setDecision(r.Context(), w, db, "repositorybindings", ns, in.Metadata.Name); err != nil {
		return err
	}
	return writeBinding(r.Context(), w, db, ns, in.Metadata.Name, http.StatusCreated)
}

// bindingNotAllowed answers PUT and DELETE, after the same guard as reads.
func bindingNotAllowed(_ http.ResponseWriter, r *http.Request, c caller, _ *DB) error {
	if err := bindingGuard(c, r.PathValue("namespace")); err != nil {
		return err
	}
	return stErr(http.StatusMethodNotAllowed, ReasonMethodNotAllowed, "a binding is not changed or deleted; revoke it and propose a new one")
}

func listRepoBindings(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns := r.PathValue("namespace")
	if err := bindingGuard(c, ns); err != nil {
		return err
	}
	rows, err := db.pool.Query(r.Context(), `SELECT `+repoBindingCols+` FROM repository_bindings WHERE namespace = $1 ORDER BY name`, ns)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (RepositoryBinding, error) { return scanRepoBinding(row) })
	if err != nil {
		return err
	}
	writeObject(w, http.StatusOK, map[string]any{"apiVersion": apiGroupVersion, "kind": "RepositoryBindingList", "items": emptyIfNil(items)})
	return nil
}

func getRepoBinding(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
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
		Generation *int64 `json:"generation"`
	}
	if err := decodeBindingBody(w, r, &body); err != nil {
		return err
	}
	if body.Generation == nil || *body.Generation <= 0 {
		return invalid("generation", "must be a positive generation")
	}
	if s.githubOrgID <= 0 {
		return stErr(http.StatusServiceUnavailable, ReasonServiceUnavailable, "the GitHub organisation id is not configured")
	}
	b, err := db.approveBinding(r.Context(), c, ns, name, *body.Generation, s.githubOrgID)
	if err != nil {
		return err
	}
	if s.notifier != nil {
		s.notifier.notify(fmt.Sprintf("RepositoryBinding godkjent: %s/%s, repo-ID %d, team %s",
			slackEscaper.Replace(ns), slackEscaper.Replace(name), b.Spec.RepositoryID, slackEscaper.Replace(ns)))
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
	if err := decodeBindingBody(w, r, &body); err != nil {
		return err
	}
	reason, err := reasonText(body.Reason)
	if err != nil {
		return invalid("reason", "must be 1 to 500 characters")
	}
	if err := db.revokeBinding(r.Context(), c, ns, name, reason); err != nil {
		return err
	}
	return writeBinding(r.Context(), w, db, ns, name, http.StatusOK)
}

const repoBindingCols = `namespace, name, uid::text, generation, resource_version, created_at, repository_id, repository_owner_id,
	proposed_by_oid::text, approved_by_oid::text, approved_generation, approved_at, declaration_verified_at, revoked_at, default_branch`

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
		&b.proposerOid, &b.approverOid, &approvedGen, &approvedAt, &b.Status.DeclarationVerifiedAt, &b.Status.RevokedAt, &b.Spec.DefaultBranch); err != nil {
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

func scanRepoBinding(row pgx.Row) (RepositoryBinding, error) {
	b, err := scanBindingRow(row)
	return b.RepositoryBinding, err
}

func writeBinding(ctx context.Context, w http.ResponseWriter, db *DB, ns, name string, code int) error {
	b, err := scanRepoBinding(db.pool.QueryRow(ctx, `SELECT `+repoBindingCols+` FROM repository_bindings WHERE namespace = $1 AND name = $2`, ns, name))
	if err != nil {
		return err
	}
	writeObject(w, code, b)
	return nil
}

func (d *DB) proposeBinding(ctx context.Context, c caller, m ObjectMeta, sp RepositoryBindingSpec) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO repository_bindings (namespace, name, repository_id, repository_owner_id, proposed_by, proposed_by_oid, default_branch)
			VALUES ($1, $2, $3, $4, $5, $6::uuid, $7)`, m.Namespace, m.Name, sp.RepositoryID, sp.RepositoryOwnerID, c.Ident, c.Oid, sp.DefaultBranch)
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
			if pgErr.ConstraintName == "repository_bindings_one_active_per_ns" {
				return conflict("spec.repositoryID", ReasonRepositoryAlreadyBound, "repository %d already has a binding in this namespace that is not revoked", sp.RepositoryID)
			}
			return stErr(http.StatusConflict, ReasonAlreadyExists, "repositorybindings %q already exists", m.Name)
		}
		if err != nil {
			return err
		}
		gen := 1
		return auditV1(ctx, tx, c, "repository_binding_proposed", bindingKind, m.Namespace, m.Name, &gen,
			map[string]any{"repositoryID": sp.RepositoryID, "repositoryOwnerID": sp.RepositoryOwnerID, "defaultBranch": sp.DefaultBranch})
	})
}

// approveBinding locks the row, so a concurrent change or revocation either
// lands first (and the generation or state check refuses) or waits.
func (d *DB) approveBinding(ctx context.Context, c caller, ns, name string, gen, orgID int64) (RepositoryBinding, error) {
	var out RepositoryBinding
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		b, err := scanBindingRow(tx.QueryRow(ctx, `SELECT `+repoBindingCols+` FROM repository_bindings WHERE namespace = $1 AND name = $2 FOR UPDATE`, ns, name))
		if err != nil {
			return err
		}
		switch {
		case b.Status.RevokedAt != nil:
			return conflict("", ReasonGenerationRevoked, "the binding is revoked")
		case b.Spec.RepositoryOwnerID != orgID:
			return invalid("spec.repositoryOwnerID", "is not the navikt organisation id %d", orgID)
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
			map[string]any{"repositoryID": b.Spec.RepositoryID}); err != nil {
			return err
		}
		out, err = scanRepoBinding(tx.QueryRow(ctx, `SELECT `+repoBindingCols+` FROM repository_bindings WHERE namespace = $1 AND name = $2`, ns, name))
		return err
	})
	return out, err
}

func (d *DB) revokeBinding(ctx context.Context, c caller, ns, name, reason string) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		b, err := scanBindingRow(tx.QueryRow(ctx, `SELECT `+repoBindingCols+` FROM repository_bindings WHERE namespace = $1 AND name = $2 FOR UPDATE`, ns, name))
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

// decodeBindingBody is decodeBody, except that valid JSON the binding cannot
// take (unknown field, wrong type) is 422 Invalid; 400 is malformed JSON only.
func decodeBindingBody(w http.ResponseWriter, r *http.Request, v any) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return stErr(http.StatusRequestEntityTooLarge, ReasonRequestTooLarge, "request body exceeds 1 MiB")
	}
	if err != nil || !json.Valid(body) {
		return stErr(http.StatusBadRequest, ReasonBadRequest, "the body is not valid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return invalid("", "%v", err)
	}
	return nil
}
