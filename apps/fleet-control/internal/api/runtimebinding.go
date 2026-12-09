package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

// RuntimeBinding (#3603, design part 5): which teams' kjøringer a fleet-runtime
// client may claim. Two gates must both hold: the client id is in the
// manifest (FLEET_RUNTIME_CLIENT_IDS, changed only by a reviewed PR), and an
// approved binding names the team. Creating proposes; another operator
// approves the exact generation, or revokes. No binding: the worker gets 403.

// envBinder is the actor of bindings seeded from FLEET_RUNTIME_CLIENT_IDS.
const envBinder = "FLEET_RUNTIME_CLIENT_IDS"

const maxBindingTeams = 50

type runtimeBindingSpec struct {
	ClientID string   `json:"clientID"`
	Teams    []string `json:"teams"`
}

// runtimeBindingStatus has conditions Approved, Revoked and Ready for the current generation.
type runtimeBindingStatus struct {
	ProposedBy *Actor      `json:"proposedBy"`
	DecidedBy  *Actor      `json:"decidedBy,omitempty"`
	DecidedAt  *time.Time  `json:"decidedAt,omitempty"`
	Conditions []Condition `json:"conditions"`
}

type runtimeBinding struct {
	APIVersion string               `json:"apiVersion"`
	Kind       string               `json:"kind"`
	Metadata   ObjectMeta           `json:"metadata"`
	Spec       runtimeBindingSpec   `json:"spec"`
	Status     runtimeBindingStatus `json:"status"`
}

const bindingCols = `name, client_id, teams, state, generation, proposed_by, decided_by, decided_at, created_at, updated_at, proposed_by_oid, COALESCE(decided_by_oid, ''),
	(SELECT p.name FROM person_names p WHERE p.ident = proposed_by) AS proposed_name, (SELECT p.name FROM person_names p WHERE p.ident = decided_by) AS decided_name,
	approved_at,
	COALESCE((SELECT max(a.at) FROM audit_events a WHERE a.resource_kind = 'RuntimeBinding' AND a.name = runtime_bindings.name
		AND a.action IN ('runtime_binding_proposed', 'runtime_binding_seeded')), created_at) AS proposed_at,
	(SELECT max(a.at) FROM audit_events a WHERE a.resource_kind = 'RuntimeBinding' AND a.name = runtime_bindings.name
		AND a.action = 'runtime_binding_revoked') AS revoked_at`

func scanBinding(ctx context.Context, row pgx.Row) (runtimeBinding, error) {
	var b runtimeBinding
	var proposedBy, proposedOid, decidedOid string
	var decidedBy, proposedName, decidedName *string
	var created, updated, proposedAt time.Time
	var approvedAt, revokedAt *time.Time
	var state string
	err := row.Scan(&b.Metadata.Name, &b.Spec.ClientID, &b.Spec.Teams, &state, &b.Metadata.Generation,
		&proposedBy, &decidedBy, &b.Status.DecidedAt, &created, &updated, &proposedOid, &decidedOid, &proposedName, &decidedName,
		&approvedAt, &proposedAt, &revokedAt)
	b.Status.Conditions = bindingConditions(state, b.Metadata.Generation, proposedAt, approvedAt, revokedAt)
	b.APIVersion, b.Kind = apiGroupVersion, "RuntimeBinding"
	b.Metadata.CreationTimestamp = &created
	b.Status.ProposedBy = bindingActor(ctx, proposedBy, proposedOid, proposedName)
	if decidedBy != nil {
		b.Status.DecidedBy = bindingActor(ctx, *decidedBy, decidedOid, decidedName)
	}
	return b, err
}

// bindingConditions maps the stored state to conditions. at is the last change of the row: the
// proposal, approval or revocation.
// bindingConditions gives each condition the time its status last changed: the current generation's proposal,
// its approval (approved_at, cleared on a new proposal) or the revocation's audit row.
func bindingConditions(state string, gen int64, proposedAt time.Time, approvedAt, revokedAt *time.Time) []Condition {
	approved, revoked := state == "approved", state == "revoked"
	approvedReason, readyReason := "AwaitingApproval", "AwaitingApproval"
	switch {
	case approved:
		approvedReason, readyReason = "Approved", "Serving"
	case revoked:
		approvedReason, readyReason = "Revoked", "Revoked"
	}
	revokedReason := "NotRevoked"
	if revoked {
		revokedReason = "Revoked"
	}
	approvedSince, revokedSince := proposedAt, proposedAt
	if revoked && revokedAt != nil {
		revokedSince = *revokedAt
	}
	switch {
	case approved && approvedAt != nil:
		approvedSince = *approvedAt
	case revoked && approvedAt != nil && !approvedAt.Before(proposedAt):
		approvedSince = revokedSince // approved in this generation, so Approved went false at the revocation
	}
	return []Condition{
		cond("Approved", approved, approvedReason, gen, approvedSince),
		cond("Revoked", revoked, revokedReason, gen, revokedSince),
		cond("Ready", approved, readyReason, gen, approvedSince),
	}
}

// bindingActor is the env seeding (System) or an operator, who acts in the operator team.
func bindingActor(ctx context.Context, by, oid string, display *string) *Actor {
	if by == envBinder {
		return newActor(ctx, "System", by, "", "", "")
	}
	return newActor(ctx, "User", by, oid, deref(display), operatorTeamOf(ctx))
}

func bindingAudit(ctx context.Context, tx pgx.Tx, by caller, action, name string, gen int64, detail map[string]any) error {
	g := int(gen)
	return store.InsertAudit(ctx, tx, store.AuditRow{Actor: by.Ident, ActorKind: by.actor().Kind, ActorOid: by.Oid, ActorClientID: by.Azp,
		Action: action, ResourceKind: "RuntimeBinding", Name: name, Generation: &g, Detail: auditRequestDetail(ctx, detail)})
}

// SeedRuntimeBindings makes an approved binding for each manifest client
// with teams that has no binding row at all. A revoked or proposed row is
// never touched, so the env cannot undo a revocation or skip an approval.
func (d *DB) SeedRuntimeBindings(ctx context.Context, allow map[string][]string) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		for id, teams := range allow {
			if len(teams) == 0 {
				continue
			}
			// The client id is the name; Entra client ids are lowercase UUIDs, which are DNS labels.
			if !dnsLabelRegex.MatchString(id) {
				slog.Error("runtime binding not seeded: client id is not a lowercase DNS label; the worker gets 403")
				continue
			}
			tag, err := tx.Exec(ctx, `INSERT INTO runtime_bindings (name, client_id, teams, state, proposed_by, decided_by, decided_at, approved_at)
				VALUES ($1, $1, $2, 'approved', $3, $3, now(), now()) ON CONFLICT DO NOTHING`, id, teams, envBinder)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				var bound bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_bindings WHERE client_id = $1)`, id).Scan(&bound); err != nil {
					return err
				}
				if !bound {
					slog.Error("runtime binding not seeded: another binding already has this client id as its name; the worker gets 403", "name", id)
				}
			}
			if tag.RowsAffected() == 1 {
				if err := bindingAudit(ctx, tx, caller{Kind: "System", Ident: envBinder}, "runtime_binding_seeded", id, 1, map[string]any{"clientID": id, "teams": teams}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

var errNoBinding = refuse(http.StatusForbidden, ReasonUnknownClient, "no approved RuntimeBinding serves this team")

// lockBinding share-locks runtime's approved binding if it names team; approval and revocation take FOR UPDATE.
func lockBinding(ctx context.Context, tx pgx.Tx, runtime, team string) error {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM runtime_bindings WHERE client_id = $1 AND state = 'approved' AND $2 = ANY(teams) FOR SHARE`, runtime, team).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNoBinding
	}
	return err
}

// RuntimeBound reports whether client has an approved binding.
func (d *DB) RuntimeBound(ctx context.Context, client string) (bool, error) {
	var ok bool
	err := d.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_bindings WHERE client_id = $1 AND state = 'approved')`, client).Scan(&ok)
	return ok, err
}

// bindingRoutes mounts RuntimeBinding for the operator group. manifest is
// the client ids in FLEET_RUNTIME_CLIENT_IDS; nil when the runtime is off.
func (s *server) bindingRoutes(g gate, manifest map[string][]string) {
	const base = apisPrefix + "/runtimebindings"
	for pattern, h := range map[string]func(http.ResponseWriter, *http.Request, caller, *DB) error{
		"GET " + base:                         listBindings,
		"POST " + base:                        createBinding(manifest),
		"GET " + base + "/{name}":             getBinding,
		"POST " + base + "/{name}/approval":   decideBinding(manifest, true),
		"POST " + base + "/{name}/revocation": decideBinding(manifest, false),
	} {
		g.handle(pattern, s.operatorKind("runtimebindings", h))
	}
}

func listBindings(w http.ResponseWriter, r *http.Request, _ caller, db *DB) error {
	rows, err := db.pool.Query(r.Context(), `SELECT `+bindingCols+` FROM runtime_bindings ORDER BY name`)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (runtimeBinding, error) { return scanBinding(r.Context(), row) })
	if err != nil {
		return err
	}
	return writePage(w, r, "RuntimeBindingList", items, func(b runtimeBinding) serverCursor { return metaKey(b.Metadata) })
}

func getBinding(w http.ResponseWriter, r *http.Request, _ caller, db *DB) error {
	b, err := scanBinding(r.Context(), db.pool.QueryRow(r.Context(), `SELECT `+bindingCols+` FROM runtime_bindings WHERE name = $1`, r.PathValue("name")))
	if errors.Is(err, pgx.ErrNoRows) {
		return errV1NotFound
	}
	if err != nil {
		return err
	}
	writeObject(w, http.StatusOK, b)
	return nil
}

// createBinding proposes a binding. A revoked binding of the same name and
// client may be proposed again; its generation goes up.
func createBinding(manifest map[string][]string) func(http.ResponseWriter, *http.Request, caller, *DB) error {
	return func(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
		in, err := decodeResource[runtimeBindingSpec](w, r, "RuntimeBinding", "", "")
		if err != nil {
			return err
		}
		if len(in.Metadata.Labels) > 0 || len(in.Metadata.Annotations) > 0 {
			return invalid("metadata", "labels and annotations are not supported on RuntimeBinding")
		}
		name, spec := in.Metadata.Name, in.Spec
		if _, ok := manifest[spec.ClientID]; !ok {
			return invalid("spec.clientID", "client id is not a fleet-runtime client in the manifest").because(ReasonUnknownClient)
		}
		if len(spec.Teams) == 0 || len(spec.Teams) > maxBindingTeams {
			return invalid("spec.teams", "teams must list 1 to %d teams", maxBindingTeams)
		}
		for _, t := range spec.Teams {
			if !dnsLabelRegex.MatchString(t) {
				return invalid("spec.teams", "team %q is not a lowercase DNS label", t)
			}
		}
		slices.Sort(spec.Teams)
		spec.Teams = slices.Compact(spec.Teams)
		if c.Oid == "" {
			return stErr(http.StatusForbidden, ReasonApproverNoOid, "your token has no oid; a binding needs one for the four-eyes check")
		}
		var out runtimeBinding
		err = pgx.BeginFunc(r.Context(), db.pool, func(tx pgx.Tx) error {
			var gen int64
			err = tx.QueryRow(r.Context(), `INSERT INTO runtime_bindings (name, client_id, teams, state, proposed_by, proposed_by_oid)
				VALUES ($1, $2, $3, 'proposed', $4, $5)
				ON CONFLICT (name) DO UPDATE SET teams = $3, state = 'proposed', generation = runtime_bindings.generation + 1,
					proposed_by = $4, proposed_by_oid = $5, decided_by = NULL, decided_by_oid = NULL, decided_at = NULL, approved_at = NULL, updated_at = now()
					WHERE runtime_bindings.state = 'revoked' AND runtime_bindings.client_id = $2
				RETURNING generation`, name, spec.ClientID, spec.Teams, c.Ident, c.Oid).Scan(&gen)
			if errors.Is(err, pgx.ErrNoRows) {
				return stErr(http.StatusConflict, ReasonAlreadyExists, "binding %s exists; revoke it first to propose a change", name)
			}
			if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
				return stErr(http.StatusConflict, ReasonClientIDInUse, "client id already has a binding")
			}
			if err != nil {
				return err
			}
			if err = bindingAudit(r.Context(), tx, c, "runtime_binding_proposed", name, gen, map[string]any{"clientID": spec.ClientID, "teams": spec.Teams}); err != nil {
				return err
			}
			out, err = scanBinding(r.Context(), tx.QueryRow(r.Context(), `SELECT `+bindingCols+` FROM runtime_bindings WHERE name = $1`, name))
			return err
		})
		if err != nil {
			return err
		}
		writeObject(w, http.StatusCreated, out)
		return nil
	}
}

// decideBinding approves or revokes. Approval needs a person other than the
// proposer (by oid); revocation only narrows access, so any operator may revoke. Approval names the generation it read, so a binding
// proposed again in between is not approved unseen. Revocation takes no
// generation: a stop must not fail on a stale tab.
func decideBinding(manifest map[string][]string, approve bool) func(http.ResponseWriter, *http.Request, caller, *DB) error {
	return func(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
		var body struct {
			Generation int64 `json:"generation"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			return err
		}
		if approve && body.Generation <= 0 {
			return invalid("generation", "generation must be the generation you approve")
		}
		if c.Oid == "" {
			return stErr(http.StatusForbidden, ReasonApproverNoOid, "your token has no oid; the four-eyes check needs one")
		}
		name := r.PathValue("name")
		var out runtimeBinding
		err := pgx.BeginFunc(r.Context(), db.pool, func(tx pgx.Tx) error {
			if !approve {
				// Exclusive, before the binding row. Run transactions that read runtime_bindings hold it shared,
				// so none of them holds a run row while waiting on this binding. cancelBindingJobs locks runs
				// without it, but never waits on runtime_bindings, so it cannot close a cycle with this one.
				if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
					return err
				}
			}
			var state, proposer, proposerOid, client string
			var gen int64
			err := tx.QueryRow(r.Context(), `SELECT state, generation, proposed_by, proposed_by_oid, client_id FROM runtime_bindings WHERE name = $1 FOR UPDATE`, name).Scan(&state, &gen, &proposer, &proposerOid, &client)
			if errors.Is(err, pgx.ErrNoRows) {
				return errV1NotFound
			}
			if err != nil {
				return err
			}
			action, next := "runtime_binding_revoked", "revoked"
			if approve {
				action, next = "runtime_binding_approved", "approved"
				if proposerOid == c.Oid || proposer == c.Ident {
					return stErr(http.StatusForbidden, ReasonSelfApproval, "another operator than the proposer must approve")
				}
				if state != "proposed" || gen != body.Generation {
					return conflict("generation", ReasonGenerationNotPending, "generation %d is not the pending proposal", body.Generation)
				}
				// The manifest may have dropped the client since the proposal; revocation stays open.
				if _, ok := manifest[client]; !ok {
					return invalid("spec.clientID", "client id is no longer a fleet-runtime client in the manifest").because(ReasonUnknownClient)
				}
			} else if state == "revoked" {
				return conflict("status.conditions", ReasonGenerationRevoked, "binding is already revoked")
			}
			if _, err = tx.Exec(r.Context(), `UPDATE runtime_bindings SET state = $2, decided_by = $3, decided_by_oid = $4, decided_at = now(),
				approved_at = CASE WHEN $2 = 'approved' THEN now() ELSE approved_at END, updated_at = now() WHERE name = $1`,
				name, next, c.Ident, c.Oid); err != nil {
				return err
			}
			if err = bindingAudit(r.Context(), tx, c, action, name, gen, map[string]any{"before": state, "after": next}); err != nil {
				return err
			}
			if !approve {
				if err = endRuntimeRuns(r.Context(), tx, c, name, client); err != nil {
					return err
				}
			}
			out, err = scanBinding(r.Context(), tx.QueryRow(r.Context(), `SELECT `+bindingCols+` FROM runtime_bindings WHERE name = $1`, name))
			return err
		})
		if err != nil {
			return err
		}
		writeObject(w, http.StatusOK, out)
		return nil
	}
}

// endRuntimeRuns ends the live runs client holds a lease on, so a later approval for the same client
// cannot revive their leases. The caller holds the kill-switch lock exclusively.
func endRuntimeRuns(ctx context.Context, tx pgx.Tx, c caller, binding, client string) error {
	rows, err := tx.Query(ctx, `SELECT r.uid::text FROM agent_runs r JOIN run_leases l ON l.run_uid = r.uid
		WHERE l.runtime = $1 AND l.ended_at IS NULL AND r.state IN ('Queued', 'Running') ORDER BY r.uid FOR UPDATE OF r`, client)
	if err != nil {
		return err
	}
	uids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, uid := range uids {
		if _, err := endRun(ctx, tx, c, uid, RunFailed, ReasonRunInterrupted, "", map[string]any{"runtimeBinding": binding, "runtime": client}); err != nil {
			return err
		}
	}
	return nil
}
