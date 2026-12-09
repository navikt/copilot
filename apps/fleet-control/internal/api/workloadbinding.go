package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/auth"
	"github.com/navikt/copilot/fleet-control/internal/canon"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

// WorkloadBinding (#3756): which Nais workloads may start agentøkter with an
// AgentProfile in the same namespace. The profile says what, the binding
// says who. The team names workloads; fleet-control resolves each client id
// from accessPolicy.inbound and shows it only in status.

// WorkloadRef is one Nais workload, as in accessPolicy.
type WorkloadRef struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	App       string `json:"app"`
}

// pendingFreshSQL: a pending generation submitted before its profile's last type change is void;
// the same spec afterwards is a new generation (F180).
const pendingFreshSQL = `NOT EXISTS (SELECT 1 FROM agent_profile_resources spr WHERE spr.namespace = g.namespace
	AND spr.name = g.spec->'profileRef'->>'name' AND spr.principal_changed_at IS NOT NULL AND g.created_at <= spr.principal_changed_at)`

func (w WorkloadRef) key() string { return w.Cluster + ":" + w.Namespace + ":" + w.App }

// LocalProfileRef names an AgentProfile. Namespace, if set, must be the binding's.
type LocalProfileRef struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

// WorkloadBindingSpec is what the team writes.
type WorkloadBindingSpec struct {
	ProfileRef LocalProfileRef `json:"profileRef"`
	Workloads  []WorkloadRef   `json:"workloads"`
}

// BoundWorkload is a workload with the client id fleet-control resolved for it.
type BoundWorkload struct {
	WorkloadRef
	ClientID   string     `json:"clientID"`
	VerifiedAt *time.Time `json:"verifiedAt,omitempty"`
}

// WorkloadBindingStatus is set by fleet-control only.
type WorkloadBindingStatus struct {
	ObservedGeneration   int64                         `json:"observedGeneration,omitempty"`
	PublishedGeneration  int                           `json:"publishedGeneration,omitempty"`
	PublishedContentHash string                        `json:"publishedContentHash,omitempty"`
	SubmittedBy          *Actor                        `json:"submittedBy,omitempty"`
	Pending              *Pending[WorkloadBindingSpec] `json:"pending,omitempty"`
	// PendingWorkloads are the client ids the pending contentHash covers.
	PendingWorkloads   []BoundWorkload `json:"pendingWorkloads,omitempty"`
	OperatorApprovedBy *Actor          `json:"operatorApprovedBy,omitempty"`
	Workloads          []BoundWorkload `json:"workloads,omitempty"`
	Conditions         []Condition     `json:"conditions,omitempty"`
}

// WorkloadBindingV1 is the WorkloadBinding resource.
type WorkloadBindingV1 struct {
	APIVersion string                `json:"apiVersion"`
	Kind       string                `json:"kind"`
	Metadata   ObjectMeta            `json:"metadata"`
	Spec       WorkloadBindingSpec   `json:"spec"`
	Status     WorkloadBindingStatus `json:"status"`
}

// validateBindingSpec checks spec on its own and returns it with workloads sorted.
func validateBindingSpec(ns string, spec WorkloadBindingSpec) (WorkloadBindingSpec, error) {
	switch {
	case !dnsLabelRegex.MatchString(spec.ProfileRef.Name):
		return spec, invalid("spec.profileRef.name", "must be a lowercase DNS label")
	case spec.ProfileRef.Namespace != "" && spec.ProfileRef.Namespace != ns:
		return spec, invalid("spec.profileRef.namespace", "the agent profile must be in %s, the binding's namespace", ns)
	case len(spec.Workloads) == 0 || len(spec.Workloads) > 20:
		return spec, invalid("spec.workloads", "must list 1 to 20 workloads")
	}
	spec.ProfileRef.Namespace = ""
	seen := map[string]bool{}
	for _, w := range spec.Workloads {
		switch {
		case !dnsLabelRegex.MatchString(w.Cluster) || !dnsLabelRegex.MatchString(w.App):
			return spec, invalid("spec.workloads", "cluster and app must be lowercase DNS labels")
		case w.Namespace != ns:
			return spec, invalid("spec.workloads.namespace", "workload %s is not in %s; a team binds only its own workloads", w.key(), ns)
		case seen[w.key()]:
			return spec, invalid("spec.workloads", "workload %s is listed twice", w.key())
		}
		seen[w.key()] = true
	}
	spec.Workloads = slices.Clone(spec.Workloads)
	slices.SortFunc(spec.Workloads, func(a, b WorkloadRef) int { return strings.Compare(a.key(), b.key()) })
	return spec, nil
}

// bindingHash covers the spec and the resolved client ids, so an approval is
// for the exact client ids.
func bindingHash(spec WorkloadBindingSpec, principal string, resolved []BoundWorkload) (string, error) {
	type pair struct {
		Workload string `json:"workload"`
		ClientID string `json:"clientID"`
	}
	pairs := make([]pair, 0, len(resolved))
	for _, w := range resolved {
		pairs = append(pairs, pair{w.key(), w.ClientID})
	}
	return canon.Hash(struct {
		Spec      WorkloadBindingSpec `json:"spec"`
		Principal string              `json:"principal"`
		Resolved  []pair              `json:"resolved"`
	}{spec, principal, pairs})
}

// widens is true unless next only narrows prev: every (workload, client id)
// was already published and the profile is the same. No published generation is widening; so is anything unknown.
func widens(prev *WorkloadBindingSpec, prevResolved []BoundWorkload, next WorkloadBindingSpec, nextResolved []BoundWorkload) bool {
	if prev == nil || prev.ProfileRef.Name != next.ProfileRef.Name {
		return true
	}
	for _, w := range nextResolved {
		if !slices.ContainsFunc(prevResolved, func(p BoundWorkload) bool { return p.key() == w.key() && p.ClientID == w.ClientID }) {
			return true
		}
	}
	return false
}

// resolveWorkloads looks up every workload's client id. One failure fails all.
func (s *server) resolveWorkloads(spec WorkloadBindingSpec) ([]BoundWorkload, error) {
	out := make([]BoundWorkload, 0, len(spec.Workloads))
	for _, w := range spec.Workloads {
		id, err := s.appClientID(w.Cluster, w.Namespace, w.App)
		if err != nil {
			return nil, err
		}
		out = append(out, BoundWorkload{WorkloadRef: w, ClientID: id})
	}
	return out, nil
}

// --- storage ---

type wbRow struct {
	NS, Name, UID      string
	RV                 int64
	Labels, Annots     string
	Created            time.Time
	Published, Pending *int
	Revoked            bool
	Latest             int
	Now                time.Time
}

const bindingRowCols = `r.namespace, r.name, r.uid::text, r.resource_version, r.labels::text, r.annotations::text, r.created_at,
	r.published_generation, r.pending_generation, r.revoked,
	(SELECT COALESCE(max(generation), 0) FROM workload_binding_generations g WHERE g.namespace = r.namespace AND g.name = r.name), now()`

func scanWBRow(row pgx.Row) (wbRow, error) {
	var b wbRow
	err := row.Scan(&b.NS, &b.Name, &b.UID, &b.RV, &b.Labels, &b.Annots, &b.Created, &b.Published, &b.Pending, &b.Revoked, &b.Latest, &b.Now)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, errV1NotFound
	}
	return b, err
}

func lockWorkloadBinding(ctx context.Context, tx pgx.Tx, ns, name string) (wbRow, error) {
	return scanWBRow(tx.QueryRow(ctx, `SELECT `+bindingRowCols+` FROM workload_binding_resources r WHERE r.namespace = $1 AND r.name = $2 FOR UPDATE`, ns, name))
}

type bindingGen struct {
	NS                 string
	Gen                int
	Spec               WorkloadBindingSpec
	Hash               string
	Widening           bool
	Principal          string
	SubName, SubKind   string
	SubOid, SubDisplay *string
	CreatedAt          time.Time
	ApprovedAt         *time.Time
	Workloads          []BoundWorkload
	operator           *Actor
}

func (g bindingGen) submitter(ctx context.Context) *Actor {
	return newActor(ctx, g.SubKind, g.SubName, deref(g.SubOid), deref(g.SubDisplay), g.NS)
}

func (g bindingGen) pendingExpiresAt() time.Time { return g.CreatedAt.Add(pendingValidity) }

func loadBindingGen(ctx context.Context, q store.Querier, ns, name string, gen int) (bindingGen, error) {
	g := bindingGen{NS: ns, Gen: gen}
	var spec string
	err := q.QueryRow(ctx, `SELECT spec::text, spec_hash, widening, principal, submitted_by, submitted_by_kind, submitted_by_oid::text, created_at, approved_at,
		(SELECT n.name FROM person_names n WHERE n.ident = submitted_by)
		FROM workload_binding_generations WHERE namespace = $1 AND name = $2 AND generation = $3`, ns, name, gen).
		Scan(&spec, &g.Hash, &g.Widening, &g.Principal, &g.SubName, &g.SubKind, &g.SubOid, &g.CreatedAt, &g.ApprovedAt, &g.SubDisplay)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, errV1NotFound
	}
	if err != nil {
		return g, err
	}
	if err = json.Unmarshal([]byte(spec), &g.Spec); err != nil {
		return g, err
	}
	rows, err := q.Query(ctx, `SELECT cluster, workload_namespace, app, client_id::text, verified_at FROM workload_binding_workloads
		WHERE namespace = $1 AND name = $2 AND generation = $3 ORDER BY cluster, workload_namespace, app`, ns, name, gen)
	if err != nil {
		return g, err
	}
	g.Workloads, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (BoundWorkload, error) {
		var w BoundWorkload
		var at time.Time
		scanErr := row.Scan(&w.Cluster, &w.Namespace, &w.App, &w.ClientID, &at)
		at = at.UTC()
		w.VerifiedAt = &at
		return w, scanErr
	})
	if err != nil {
		return g, err
	}
	// Only the operator role exists since F180 (migration 20261209T1400).
	rows, err = q.Query(ctx, `SELECT approved_by, approved_by_oid::text, (SELECT n.name FROM person_names n WHERE n.ident = approved_by) FROM workload_binding_approvals
		WHERE namespace = $1 AND name = $2 AND generation = $3 AND content_hash = $4 AND role = 'operator'`, ns, name, gen, g.Hash)
	if err != nil {
		return g, err
	}
	_, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (struct{}, error) {
		var by, oid string
		var display *string
		scanErr := row.Scan(&by, &oid, &display)
		g.operator = newActor(ctx, "User", by, oid, deref(display), operatorTeamOf(ctx))
		return struct{}{}, scanErr
	})
	return g, err
}

// needsOperator is true when gen needs team copilot: a workload or client id
// not live in any binding, or a switch to Autonomous (F181). The publish
// trigger asks the same function. It locks each workload in sorted order, so
// overlapping applies cannot deadlock.
func needsOperator(ctx context.Context, q store.Querier, ns, name string, gen int) (bool, error) {
	var needs bool
	err := q.QueryRow(ctx, `SELECT workload_binding_needs_operator($1, $2, $3)`, ns, name, gen).Scan(&needs)
	return needs, err
}

// liveConflict is 409 when a workload or client id is live in another binding.
func liveConflict(ctx context.Context, tx pgx.Tx, ns, name, principal string, resolved []BoundWorkload) error {
	for _, w := range resolved {
		var keyTaken, idTaken bool
		if err := tx.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM workload_binding_workloads WHERE live AND principal = $7 AND cluster = $1 AND workload_namespace = $2 AND app = $3 AND NOT (namespace = $5 AND name = $6)),
			EXISTS (SELECT 1 FROM workload_binding_workloads WHERE live AND principal = $7 AND client_id = $4::uuid AND NOT (namespace = $5 AND name = $6))`,
			w.Cluster, w.Namespace, w.App, w.ClientID, ns, name, principal).Scan(&keyTaken, &idTaken); err != nil {
			return err
		}
		switch {
		case keyTaken:
			return conflict("spec.workloads", ReasonWorkloadInUse, "workload %s is already in another workload binding", w.key())
		case idTaken:
			return conflict("spec.workloads", ReasonClientIDInUse, "the client id of %s is already bound to another workload", w.key())
		}
	}
	return nil
}

// submitBinding stores a new generation and publishes it at once, unless it
// needs team copilot (needsOperator). The team decides alone (F180).
func (d *DB) submitBinding(ctx context.Context, c caller, m ObjectMeta, spec WorkloadBindingSpec, resolved []BoundWorkload, create bool) error {
	ns, name := m.Namespace, m.Name
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if create {
			tag, err := tx.Exec(ctx, `INSERT INTO workload_binding_resources (namespace, name, labels, annotations) VALUES ($1, $2, $3::jsonb, $4::jsonb) ON CONFLICT DO NOTHING`,
				ns, name, jsonText(m.Labels), jsonText(m.Annotations))
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return stErr(http.StatusConflict, ReasonAlreadyExists, "workloadbindings %q already exists", name)
			}
		}
		row, err := lockWorkloadBinding(ctx, tx, ns, name)
		if err != nil {
			return err
		}
		// The profile's principal now, in the hash: approvers see it, and a type change makes the same spec new (F154).
		// FOR SHARE: a profile publish waits, so the principal cannot change under this submit.
		var principal string
		err = tx.QueryRow(ctx, `SELECT g.spec->>'principal' FROM agent_profile_resources r
			JOIN agent_profile_generations g ON g.namespace = r.namespace AND g.name = r.name
			WHERE r.namespace = $1 AND r.name = $2 ORDER BY (g.generation = r.published_generation AND NOT r.revoked) DESC, g.generation DESC LIMIT 1 FOR SHARE OF r`,
			ns, spec.ProfileRef.Name).Scan(&principal)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("spec.profileRef.name", "there is no agent profile %s in %s", spec.ProfileRef.Name, ns)
		}
		if err != nil {
			return err
		}
		hash, err := bindingHash(spec, principal, resolved)
		if err != nil {
			return err
		}
		if !create {
			if err := requireResourceVersion(m.ResourceVersion, row.RV); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE workload_binding_resources SET labels = $3::jsonb, annotations = $4::jsonb WHERE namespace = $1 AND name = $2`,
				ns, name, jsonText(m.Labels), jsonText(m.Annotations)); err != nil {
				return err
			}
			var same bool
			// A published generation approved before the profile's type change does not count: the spec goes for approval again.
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workload_binding_generations g WHERE g.namespace = $1 AND g.name = $2 AND g.spec_hash = $5
				AND ((g.generation = $4 AND NOT `+bindingStaleSQL+`) OR (g.generation = $3 AND g.created_at > now() - $6::interval AND `+pendingFreshSQL+`)))`,
				ns, name, row.Pending, row.Published, hash, pendingValidity).Scan(&same); err != nil {
				return err
			}
			if same && !row.Revoked {
				var pendSame bool
				if row.Pending != nil {
					if err := tx.QueryRow(ctx, `SELECT g.spec_hash = $4 AND g.created_at > now() - $5::interval AND `+pendingFreshSQL+` FROM workload_binding_generations g WHERE g.namespace = $1 AND g.name = $2 AND g.generation = $3`,
						ns, name, *row.Pending, hash, pendingValidity).Scan(&pendSame); err != nil {
						return err
					}
				}
				if pendSame {
					// The same spec again: publish if team copilot is no longer needed (the app became known meanwhile).
					if err := lockWorkloads(ctx, tx, ns, name, *row.Pending); err != nil {
						return err
					}
					op, err := needsOperator(ctx, tx, ns, name, *row.Pending)
					if err != nil {
						return err
					}
					if !op {
						if err := publishBinding(ctx, tx, c, ns, name, *row.Pending, "team-self"); err != nil {
							return err
						}
					}
				} else if row.Pending != nil {
					// Re-applying the published spec withdraws a different pending generation.
					tag, err := tx.Exec(ctx, `UPDATE workload_binding_resources r SET pending_generation = NULL WHERE namespace = $1 AND name = $2
						AND pending_generation IS NOT NULL AND NOT EXISTS (SELECT 1 FROM workload_binding_generations g
						WHERE g.namespace = r.namespace AND g.name = r.name AND g.generation = r.pending_generation AND g.spec_hash = $3)`, ns, name, hash)
					if err != nil {
						return err
					}
					if tag.RowsAffected() == 1 {
						if err := auditV1(ctx, tx, c, "workload_binding_withdrawn", "WorkloadBinding", ns, name, row.Pending, nil); err != nil {
							return err
						}
					}
				}
				return auditV1(ctx, tx, c, "metadata_updated", "WorkloadBinding", ns, name, nil, map[string]any{"labels": m.Labels, "annotations": m.Annotations})
			}
		}
		var profileExists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_profile_resources WHERE namespace = $1 AND name = $2)`, ns, spec.ProfileRef.Name).Scan(&profileExists); err != nil {
			return err
		}
		if !profileExists {
			return invalid("spec.profileRef.name", "there is no agent profile %s in %s", spec.ProfileRef.Name, ns)
		}
		if err := liveConflict(ctx, tx, ns, name, principal, resolved); err != nil {
			return err
		}
		var prev *WorkloadBindingSpec
		var prevResolved []BoundWorkload
		prevPrincipal := principal
		if row.Published != nil && !row.Revoked {
			pg, err := loadBindingGen(ctx, tx, ns, name, *row.Published)
			if err != nil {
				return err
			}
			prev, prevResolved, prevPrincipal = &pg.Spec, pg.Workloads, pg.Principal
			var stale bool
			if err := tx.QueryRow(ctx, `SELECT `+bindingStaleSQL+` FROM workload_binding_generations g WHERE g.namespace = $1 AND g.name = $2 AND g.generation = $3`,
				ns, name, pg.Gen).Scan(&stale); err != nil {
				return err
			}
			if stale {
				prevPrincipal = "" // approved before the profile's type change: anything now is a widening
			}
		}
		widening := widens(prev, prevResolved, spec, resolved) || prevPrincipal != principal
		gen := row.Latest + 1
		specJSON, _ := json.Marshal(spec)
		var oid *string
		if c.Oid != "" {
			oid = &c.Oid
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind, submitted_by_oid, principal)
			VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7, $8, $9::uuid, $10)`, ns, name, gen, string(specJSON), hash, widening, c.Ident, c.actor().Kind, oid, principal); err != nil {
			return err
		}
		for _, w := range resolved {
			if _, err := tx.Exec(ctx, `INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at, principal)
				VALUES ($1, $2, $3, $4, $5, $6, $7::uuid, clock_timestamp(), $8)`, ns, name, gen, w.Cluster, w.Namespace, w.App, w.ClientID, principal); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE workload_binding_resources SET pending_generation = $3 WHERE namespace = $1 AND name = $2`, ns, name, gen); err != nil {
			return err
		}
		if err := auditV1(ctx, tx, c, "workload_binding_submitted", "WorkloadBinding", ns, name, &gen, map[string]any{"contentHash": hash, "widening": widening}); err != nil {
			return err
		}
		if err := lockWorkloads(ctx, tx, ns, name, gen); err != nil {
			return err
		}
		op, oerr := needsOperator(ctx, tx, ns, name, gen)
		if oerr != nil || op {
			return oerr
		}
		return publishBinding(ctx, tx, c, ns, name, gen, "team-self")
	})
}

// publishBinding makes gen the published generation. role is who decided it
// (team-self or operator). The publish trigger refuses it without the
// approvals gen needs; the live indexes refuse a workload or client id that
// another binding published meanwhile. A widening queues the team's notice.
func publishBinding(ctx context.Context, tx pgx.Tx, c caller, ns, name string, gen int, role string) error {
	mapErr := func(err error) error {
		pgErr, ok := errors.AsType[*pgconn.PgError](err)
		switch {
		case ok && pgErr.ConstraintName == "workload_binding_workloads_live_key":
			return conflict("spec.workloads", ReasonWorkloadInUse, "a workload is already in another workload binding")
		case ok && pgErr.ConstraintName == "workload_binding_workloads_live_client":
			return conflict("spec.workloads", ReasonClientIDInUse, "a client id is already bound to another workload")
		case ok && pgErr.ConstraintName == "workload_binding_principal_current":
			return conflict("spec.profileRef", ReasonProfilePrincipalChanged, "the agent profile changed type after the workload binding was submitted; submit it again")
		}
		return err
	}
	// Profile before any agentøkt row, as a profile publish does: a type change waits for this publish, or this one sees it.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_profile_resources r JOIN workload_binding_generations g ON r.namespace = g.namespace AND r.name = g.spec->'profileRef'->>'name'
		WHERE g.namespace = $1 AND g.name = $2 AND g.generation = $3 FOR SHARE OF r`, ns, name, gen); err != nil {
		return err
	}
	if err := lockWorkloads(ctx, tx, ns, name, gen); err != nil {
		return err
	}
	if err := cancelBindingJobs(ctx, tx, c, ns, name, &gen, ReasonBindingNarrowed); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE workload_binding_resources SET published_generation = $3, pending_generation = NULL, revoked = false
		WHERE namespace = $1 AND name = $2`, ns, name, gen); err != nil {
		return mapErr(err)
	}
	// Two statements: the old rows free their index entries before the new rows claim them.
	if _, err := tx.Exec(ctx, `UPDATE workload_binding_workloads SET live = false WHERE namespace = $1 AND name = $2 AND live`, ns, name); err != nil {
		return mapErr(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE workload_binding_workloads SET live = true WHERE namespace = $1 AND name = $2 AND generation = $3`, ns, name, gen); err != nil {
		return mapErr(err)
	}
	var widening bool
	if err := tx.QueryRow(ctx, `UPDATE workload_binding_generations SET approved_at = clock_timestamp() WHERE namespace = $1 AND name = $2 AND generation = $3 RETURNING widening`,
		ns, name, gen).Scan(&widening); err != nil {
		return err
	}
	if err := auditV1(ctx, tx, c, "workload_binding_published", "WorkloadBinding", ns, name, &gen, map[string]any{"role": role}); err != nil {
		return err
	}
	if !widening {
		return nil
	}
	return queueNotice(ctx, tx, "WorkloadBinding", ns, name, gen, "widened", role)
}

// approveWB is team copilot's approval of the pending generation, which
// publishes it. current holds each workload's client id as resolved now: a
// change since submit leaves it pending.
func (d *DB) approveWB(ctx context.Context, c caller, ns, name string, gen int, hash string, current []BoundWorkload) error {
	if c.Oid == "" {
		return stErr(http.StatusForbidden, ReasonApproverNoOid, "your token has no oid; the four-eyes check needs one")
	}
	expired := false
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		row, err := lockWorkloadBinding(ctx, tx, ns, name)
		if err != nil {
			return err
		}
		if row.Pending == nil || *row.Pending != gen {
			return conflict("generation", ReasonGenerationNotPending, "generation %d is not the one awaiting approval", gen)
		}
		g, err := loadBindingGen(ctx, tx, ns, name, gen)
		if err != nil {
			return err
		}
		if g.SubKind != "User" || g.SubOid == nil {
			return stErr(http.StatusForbidden, ReasonSubmitterNotPerson, "the pending generation has no person as submitter; a person must submit it again")
		}
		now, err := txNow(ctx, tx)
		if err != nil {
			return err
		}
		if !now.Before(g.pendingExpiresAt()) {
			expired = true
			return auditV1(ctx, tx, c, "approval_expired", "WorkloadBinding", ns, name, &gen, map[string]any{"outcome": "expired", "role": "operator", "contentHash": g.Hash})
		}
		switch {
		case hash != g.Hash || !strings.HasPrefix(hash, canon.Prefix):
			return conflict("contentHash", ReasonContentHashMismatch, "contentHash does not match the pending generation")
		case *g.SubOid == c.Oid || g.SubName == c.Ident:
			return stErr(http.StatusForbidden, ReasonSelfApproval, "the person who submitted the workload binding cannot approve it")
		}
		if err = lockWorkloads(ctx, tx, ns, name, gen); err != nil {
			return err
		}
		op, err := needsOperator(ctx, tx, ns, name, gen)
		if err != nil {
			return err
		}
		if !op {
			return conflict("spec.workloads", ReasonAppAlreadyKnown, "team copilot is not needed for generation %d; apply the same spec again and team %s publishes it", gen, ns)
		}
		_, err = tx.Exec(ctx, `INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid)
			VALUES ($1, $2, $3, 'operator', $4, $5, $6::uuid)`, ns, name, gen, hash, c.Ident, c.Oid)
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
			return conflict("generation", ReasonAlreadyGranted, "generation %d already has this approval", gen)
		}
		if err != nil {
			return err
		}
		if err := auditV1(ctx, tx, c, "workload_binding_operator_approved", "WorkloadBinding", ns, name, &gen, map[string]any{"contentHash": hash}); err != nil {
			return err
		}
		// The approvals cover the client ids resolved at submit; publish only if they still hold.
		for _, w := range g.Workloads {
			if !slices.ContainsFunc(current, func(cw BoundWorkload) bool { return cw.key() == w.key() && cw.ClientID == w.ClientID }) {
				return conflict("spec.workloads", ReasonClientIDChanged, "the client id of %s changed after the workload binding was submitted; submit it again", w.key())
			}
		}
		return publishBinding(ctx, tx, c, ns, name, gen, "operator")
	})
	if err == nil && expired {
		return errPendingExpired(gen)
	}
	return err
}

// lockWorkloads takes the workload locks of the binding's live rows and of
// generation gen together, in one sorted pass, in the order
// workload_binding_known uses. Every writer takes them before any other
// workload lock, so two bindings that swap workloads cannot deadlock, and a
// publish elsewhere that counts one of them as known waits for the change.
func lockWorkloads(ctx context.Context, tx pgx.Tx, ns, name string, gen int) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('fleet-workload:' || cluster || ':' || workload_namespace || ':' || app, 0))
		FROM (SELECT DISTINCT cluster, workload_namespace, app FROM workload_binding_workloads WHERE namespace = $1 AND name = $2 AND (live OR generation = $3)
		ORDER BY cluster, workload_namespace, app) w`, ns, name, gen)
	return err
}

// cancelBindingJobs stops the kjøringer of agentøkter an app started through binding ns/name when the binding
// narrows (gen set) or is revoked (gen nil). A revoked binding also closes those agentøkter: the app that
// owns them can no longer reach them.
func cancelBindingJobs(ctx context.Context, tx pgx.Tx, c caller, ns, name string, gen *int, reason string) error {
	// A narrowing (gen set) stops only the apps that are no longer live in generation gen.
	rows, err := tx.Query(ctx, `SELECT r.uid::text FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid
		WHERE s.binding_namespace = $1 AND s.binding_name = $2 AND r.state IN ('Queued', 'Running')
		  AND ($3::int IS NULL OR NOT EXISTS (SELECT 1 FROM workload_binding_workloads w WHERE w.namespace = $1 AND w.name = $2
		      AND w.generation = $3 AND w.client_id::text = s.created_by_azp
		      AND EXISTS (SELECT 1 FROM workload_binding_generations g WHERE g.namespace = $1 AND g.name = $2 AND g.generation = $3
		          AND g.spec->'profileRef'->>'name' = s.profile_name)))
		ORDER BY r.uid FOR UPDATE OF r`, ns, name, gen)
	if err != nil {
		return err
	}
	uids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, uid := range uids {
		if _, err = endRun(ctx, tx, c, uid, RunKilled, reason, "", map[string]any{"workloadBinding": ns + "/" + name}); err != nil {
			return err
		}
	}
	if gen != nil {
		return nil
	}
	// Lock in uid order, like every other bulk session lock, so two revocations cannot deadlock.
	rows, err = tx.Query(ctx, `WITH l AS (SELECT uid FROM agent_sessions WHERE binding_namespace = $1 AND binding_name = $2 AND closed_at IS NULL ORDER BY uid FOR UPDATE)
		UPDATE agent_sessions s SET closed_at = now(), closed_reason = 'Killed', stopped_by = $3::jsonb FROM l WHERE s.uid = l.uid RETURNING s.uid::text`, ns, name, mustJSON(map[string]string{"kind": "System", "name": "fleet-control", "reason": reason}))
	if err != nil {
		return err
	}
	closed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, uid := range closed {
		if err = closeSessionExtras(ctx, tx, c, uid, "Killed"); err != nil {
			return err
		}
	}
	return nil
}

// revokeWB stops the binding at once: its workloads are no longer live,
// and binding the same workload again needs the operator group.
func (d *DB) revokeWB(ctx context.Context, c caller, by, ns, name, reason string) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		row, err := lockWorkloadBinding(ctx, tx, ns, name)
		if err != nil {
			return err
		}
		if row.Published == nil || row.Revoked {
			return conflict("", ReasonNotPublished, "workload binding is not published")
		}
		if err := lockWorkloads(ctx, tx, ns, name, *row.Published); err != nil {
			return err
		}
		if err := cancelBindingJobs(ctx, tx, c, ns, name, nil, ReasonBindingRevoked); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE workload_binding_resources SET revoked = true, pending_generation = NULL WHERE namespace = $1 AND name = $2`, ns, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE workload_binding_workloads SET live = false WHERE namespace = $1 AND name = $2 AND live`, ns, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE workload_binding_generations SET revoked_at = clock_timestamp() WHERE namespace = $1 AND name = $2 AND generation = $3`, ns, name, *row.Published); err != nil {
			return err
		}
		if err := auditV1(ctx, tx, c, "workload_binding_revoked", "WorkloadBinding", ns, name, row.Published, map[string]any{"reason": reason, "by": by}); err != nil {
			return err
		}
		return queueNotice(ctx, tx, "WorkloadBinding", ns, name, *row.Published, "revoked", revokeRole(by))
	})
}

func (d *DB) bindingObject(ctx context.Context, ns, name string) (WorkloadBindingV1, error) {
	row, err := scanWBRow(d.pool.QueryRow(ctx, `SELECT `+bindingRowCols+` FROM workload_binding_resources r WHERE r.namespace = $1 AND r.name = $2`, ns, name))
	if err != nil {
		return WorkloadBindingV1{}, err
	}
	return d.buildBinding(ctx, row)
}

// bindingObjects lists a namespace's bindings, or with ns "" those waiting for the operator group.
func (d *DB) bindingObjects(ctx context.Context, ns string) ([]WorkloadBindingV1, error) {
	where := `r.namespace = $1`
	if ns == "" {
		where = `r.pending_generation IS NOT NULL AND $1 = ''`
	}
	rows, err := d.pool.Query(ctx, `SELECT `+bindingRowCols+` FROM workload_binding_resources r WHERE `+where+` ORDER BY r.namespace, r.name`, ns)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (wbRow, error) { return scanWBRow(row) })
	if err != nil {
		return nil, err
	}
	out := make([]WorkloadBindingV1, 0, len(list))
	for _, row := range list {
		obj, err := d.buildBinding(ctx, row)
		if err != nil {
			return nil, err
		}
		if ns == "" && condOfV1(obj.Status.Conditions, "PendingApproval").Reason != "AwaitingOperatorApproval" {
			continue
		}
		out = append(out, obj)
	}
	return out, nil
}

func condOfV1(conds []Condition, typ string) Condition {
	for _, c := range conds {
		if c.Type == typ {
			return c
		}
	}
	return Condition{}
}

// profileReady is the join Ready depends on: the profile is published, live
// and, for a Delegated profile, every grant is active. It is computed on read, never stored.
func profileReady(ctx context.Context, q store.Querier, ns, name string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (`+orderableProfileSQL+profileLiveForPrincipal+` AND r.namespace = $1 AND r.name = $2)`, ns, name).Scan(&ok)
	return ok, err
}

func (d *DB) buildBinding(ctx context.Context, row wbRow) (WorkloadBindingV1, error) {
	gen := int64(row.Latest)
	obj := WorkloadBindingV1{APIVersion: apiGroupVersion, Kind: "WorkloadBinding", Metadata: meta(row.NS, row.Name, row.UID, row.RV, row.Latest, row.Created, row.Labels, row.Annots)}
	st := &obj.Status
	st.ObservedGeneration = gen
	var pub, pend *bindingGen
	if row.Published != nil {
		g, err := loadBindingGen(ctx, d.pool, row.NS, row.Name, *row.Published)
		if err != nil {
			return obj, err
		}
		pub = &g
		obj.Spec = g.Spec
		st.PublishedGeneration, st.PublishedContentHash, st.SubmittedBy = g.Gen, g.Hash, g.submitter(ctx)
		if !row.Revoked {
			st.Workloads = g.Workloads
		}
	}
	needsOp := false
	if row.Pending != nil {
		g, err := loadBindingGen(ctx, d.pool, row.NS, row.Name, *row.Pending)
		if err != nil {
			return obj, err
		}
		pend = &g
		spec, exp := g.Spec, g.pendingExpiresAt()
		st.Pending = &Pending[WorkloadBindingSpec]{Generation: g.Gen, ContentHash: g.Hash, SubmittedBy: g.submitter(ctx), ExpiresAt: &exp, Spec: &spec}
		st.PendingWorkloads = g.Workloads
		st.OperatorApprovedBy = g.operator
		if pub == nil {
			obj.Spec = g.Spec
		}
		// Read-only use of the advisory locks: a plain read transaction, released at once.
		if err = pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
			var opErr error
			needsOp, opErr = needsOperator(ctx, tx, row.NS, row.Name, g.Gen)
			return opErr
		}); err != nil {
			return obj, err
		}
	}
	published := pub != nil && !row.Revoked
	ready := false
	readyReason := "PendingApproval"
	switch {
	case row.Revoked:
		readyReason = "Revoked"
	case published:
		ok, err := profileReady(ctx, d.pool, row.NS, pub.Spec.ProfileRef.Name)
		if err != nil {
			return obj, err
		}
		ready, readyReason = ok, "Serving"
		if !ok {
			readyReason = "AgentProfileNotReady"
		}
		{
			var current string
			var stale bool
			if err := d.pool.QueryRow(ctx, `SELECT COALESCE((SELECT pg.spec->>'principal' FROM agent_profile_resources r JOIN agent_profile_generations pg
				ON pg.namespace = r.namespace AND pg.name = r.name AND pg.generation = r.published_generation WHERE r.namespace = $1 AND r.name = $2), ''),
				(SELECT `+bindingStaleSQL+` FROM workload_binding_generations g WHERE g.namespace = $1 AND g.name = $3 AND g.generation = $4)`,
				row.NS, pub.Spec.ProfileRef.Name, row.Name, pub.Gen).Scan(&current, &stale); err != nil {
				return obj, err
			}
			if stale || (current != "" && current != pub.Principal) {
				ready, readyReason = false, ReasonProfilePrincipalChanged
			}
		}
	}
	pendReason := "NothingPending"
	switch {
	case pend != nil && needsOp && pend.operator == nil:
		pendReason = "AwaitingOperatorApproval"
	case pend != nil:
		pendReason = "AwaitingPublish"
	}
	ev, err := lastEvents(ctx, d.pool, "WorkloadBinding", row.NS, row.Name)
	if err != nil {
		return obj, err
	}
	at := func(actions ...string) time.Time { return latest(ev, row.Created, actions...) }
	pubAt := at("workload_binding_published", "workload_binding_revoked")
	apprReason, revReason := "NeverApproved", "NotRevoked"
	switch {
	case row.Revoked:
		apprReason, revReason = "Revoked", "RevokedByOwner"
	case published:
		apprReason = "Approved"
	}
	st.Conditions = []Condition{
		cond("Approved", published, apprReason, gen, pubAt),
		cond("PendingApproval", pend != nil, pendReason, gen, at("workload_binding_submitted", "workload_binding_published")),
		cond("IdentityVerified", published, map[bool]string{true: "ClientIDsResolved", false: "NotPublished"}[published], gen, pubAt),
		cond("Revoked", row.Revoked, revReason, gen, at("workload_binding_revoked", "workload_binding_published")),
		cond("Ready", ready, readyReason, gen, pubAt),
	}
	return obj, nil
}

// --- HTTP ---

func (s *server) listBindingsNS(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns := r.PathValue("namespace")
	if err := s.teamReader(c, ns); err != nil {
		return err
	}
	items, err := db.bindingObjects(r.Context(), ns)
	if err != nil {
		return err
	}
	return writePage(w, r, "WorkloadBindingList", items, func(b WorkloadBindingV1) serverCursor { return metaKey(b.Metadata) })
}

func (s *server) getBinding(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if err := s.teamReader(c, ns); err != nil {
		return err
	}
	return writeWB(r.Context(), w, db, ns, name, http.StatusOK)
}

func writeWB(ctx context.Context, w http.ResponseWriter, db *DB, ns, name string, code int) error {
	obj, err := db.bindingObject(ctx, ns, name)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", `"`+obj.Metadata.ResourceVersion+`"`)
	writeObject(w, code, obj)
	return nil
}

func (s *server) createWB(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	return s.submitBindingHTTP(w, r, c, db, true)
}

func (s *server) putBinding(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	return s.submitBindingHTTP(w, r, c, db, false)
}

// submitBindingHTTP: the team names workloads; fleet-control resolves every
// client id now, and a value for status in the body is refused.
func (s *server) submitBindingHTTP(w http.ResponseWriter, r *http.Request, c caller, db *DB, create bool) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if err := memberOf(c, ns); err != nil {
		return err
	}
	in, err := decodeResource[WorkloadBindingSpec](w, r, "WorkloadBinding", ns, name)
	if err != nil {
		return err
	}
	if len(in.Status) > 0 && string(in.Status) != "null" && string(in.Status) != "{}" {
		return stErr(http.StatusBadRequest, ReasonBadRequest, "status is set by fleet-control; send metadata and spec only")
	}
	spec, err := validateBindingSpec(ns, in.Spec)
	if err != nil {
		return err
	}
	resolved, err := s.resolveWorkloads(spec)
	if err != nil {
		return err
	}
	if err = db.submitBinding(r.Context(), c, in.Metadata, spec, resolved, create); err != nil {
		return err
	}
	if err = setDecision(r.Context(), w, db, "workloadbindings", ns, in.Metadata.Name); err != nil {
		return err
	}
	code := http.StatusOK
	if create {
		code = http.StatusCreated
	}
	return writeWB(r.Context(), w, db, ns, in.Metadata.Name, code)
}

type bindingApproval struct {
	Generation  int    `json:"generation"`
	ContentHash string `json:"contentHash"`
}

// approveBindingOperator resolves the pending workloads again before the
// approval, so a client id that changed since submit is never published.
func (s *server) approveBindingOperator() apisHandler {
	return func(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
		ns, name := r.PathValue("namespace"), r.PathValue("name")
		var body bindingApproval
		if err := decodeBody(w, r, &body); err != nil {
			return err
		}
		g, err := loadBindingGen(r.Context(), db.pool, ns, name, body.Generation)
		if errors.Is(err, errV1NotFound) {
			return conflict("generation", ReasonGenerationNotPending, "generation %d is not the one awaiting approval", body.Generation)
		}
		if err != nil {
			return err
		}
		current, err := s.resolveWorkloads(g.Spec)
		if err != nil {
			return err
		}
		if err := db.approveWB(r.Context(), c, ns, name, body.Generation, body.ContentHash, current); err != nil {
			return err
		}
		return writeWB(r.Context(), w, db, ns, name, http.StatusOK)
	}
}

func (s *server) revokeBindingHTTP(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	by, err := s.operatorOr(c, ns)
	if err != nil {
		return err
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if err = decodeBody(w, r, &body); err != nil {
		return err
	}
	reason, err := reasonText(body.Reason)
	if err != nil {
		return err
	}
	if err := db.revokeWB(r.Context(), c, by, ns, name, reason); err != nil {
		return err
	}
	return writeWB(r.Context(), w, db, ns, name, http.StatusOK)
}

// listAwaitingOperator is the operator group's queue: bindings whose pending
// generation has a workload or client id that is not live anywhere.
func listAwaitingOperator(w http.ResponseWriter, r *http.Request, _ caller, db *DB) error {
	items, err := db.bindingObjects(r.Context(), "")
	if err != nil {
		return err
	}
	return writePage(w, r, "WorkloadBindingList", items, func(b WorkloadBindingV1) serverCursor { return metaKey(b.Metadata) })
}

// getBindingForOperator shows the operator group the whole binding; it is in no team.
// Only while it waits for the operator group: otherwise 404, as for a binding that does not exist.
func getBindingForOperator(w http.ResponseWriter, r *http.Request, _ caller, db *DB) error {
	obj, err := db.bindingObject(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		return err
	}
	p := obj.Status.Pending
	if condOfV1(obj.Status.Conditions, "PendingApproval").Reason != "AwaitingOperatorApproval" || p == nil || p.ExpiresAt == nil || !time.Now().Before(*p.ExpiresAt) {
		return errV1NotFound // the same answer as a missing binding
	}
	w.Header().Set("ETag", `"`+obj.Metadata.ResourceVersion+`"`)
	writeObject(w, http.StatusOK, obj)
	return nil
}

// bindingOperatorRoutes mounts the operator group's routes for new workloads.
func (s *server) bindingOperatorRoutes(g gate) {
	g.handle("GET "+apisPrefix+"/workloadbindings", s.operatorKind("workloadbindings", listAwaitingOperator))
	base := apisPrefix + "/namespaces/{namespace}/workloadbindings/{name}/operatorapproval"
	g.handle("GET "+base, s.operatorKind("workloadbindings", getBindingForOperator))
	g.handle("POST "+base, s.operatorKind("workloadbindings", s.approveBindingOperator()))
}

// bindingStaleSQL: the binding generation g was approved before its profile last changed type (F154).
const bindingStaleSQL = `EXISTS (SELECT 1 FROM agent_profile_resources spr WHERE spr.namespace = g.namespace
	AND spr.name = g.spec->'profileRef'->>'name' AND spr.principal_changed_at IS NOT NULL AND (g.approved_at IS NULL OR g.approved_at <= spr.principal_changed_at))`

// appClientID resolves an agent app's client id on every call (00 del 9 S6).
// No entry is 403 AppNotPreAuthorized; any other failure is 503.
func (s *server) appClientID(cluster, ns, app string) (string, error) {
	id, err := s.resolveClientID(cluster, ns, app)
	switch {
	case errors.Is(err, auth.ErrNotPreAuthorized):
		return "", stErr(http.StatusForbidden, ReasonAppNotPreAuthorized, "%s:%s:%s is not pre-authorized: add it to fleet-control's accessPolicy.inbound", cluster, ns, app)
	case err != nil:
		// The names come from the request; strip line breaks before logging.
		slog.Warn("agent identity lookup failed", "err", strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\n", ""), "\r", ""))
		return "", stErr(http.StatusServiceUnavailable, ReasonIdentityLookupFailed, "the app's client id cannot be looked up")
	}
	return id, nil
}
