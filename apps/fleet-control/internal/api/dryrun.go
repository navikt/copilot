package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ?dryRun=All (#3717 point 11) runs the real handler in a transaction that is
// always rolled back. Parsing, validation, authz, the widening calculation and
// the 409 rules are the same code as a real write, so the two cannot drift.
// Rows, audit rows, idempotency entries and NOTIFY all go with the rollback;
// the audit log line is only written on COMMIT (store.AuditTracer). Slack
// notices are sent from Go and are skipped with isDryRun.

type dryRunKey struct{}

func isDryRun(ctx context.Context) bool { v, _ := ctx.Value(dryRunKey{}).(bool); return v }

// parseDryRun accepts no dryRun or exactly dryRun=All, and only where dryOK.
// Anywhere else it is 400, so a client never believes a write was dry when it was not.
func parseDryRun(r *http.Request, dryOK bool) (bool, error) {
	v, ok := r.URL.Query()["dryRun"]
	switch {
	case !ok:
		return false, nil
	case len(v) != 1 || v[0] != "All":
		return false, stErr(http.StatusBadRequest, ReasonBadRequest, "dryRun must be All")
	case !dryOK:
		return false, stErr(http.StatusBadRequest, ReasonBadRequest, "dryRun is supported only on create and update of mcpservers, agentprofiles, workloadbindings and repositorybindings")
	}
	return true, nil
}

// dryRun runs h against a DB whose queries go to one transaction, then rolls it back.
// A sequence value (audit_events.id) taken in it is not given back; no answer shows those ids.
func dryRun(ctx context.Context, db *DB, h func(context.Context, *DB) error) error {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	return h(context.WithValue(ctx, dryRunKey{}, true), &DB{pool: tx, maxRuntime: db.maxRuntime})
}

// Decision says whether the resource now waits for approval, and whose.
// Approvals holds Team, Operator, and Grant:<namespace>/<name> for each MCP
// server owner team whose grant an agent profile still needs.
type Decision struct {
	RequiresApproval bool
	Approvals        []string
}

// DecideWrite reads, in q, what the stored resource waits for. The write
// handlers call it right after the write, in the write's own transaction under
// dryRun, so the answer is the outcome of the real write path, not a second
// calculation of it.
func DecideWrite(ctx context.Context, q dbConn, kind, ns, name string) (Decision, error) {
	var d Decision
	switch kind {
	case "mcpservers":
		if err := q.QueryRow(ctx, `SELECT pending_version IS NOT NULL FROM servers WHERE namespace = $1 AND name = $2`, ns, name).Scan(&d.RequiresApproval); err != nil {
			return d, err
		}
		if d.RequiresApproval {
			d.Approvals = []string{"Operator"}
		}
	case "agentprofiles":
		var gen *int
		if err := q.QueryRow(ctx, `SELECT pending_generation FROM agent_profile_resources WHERE namespace = $1 AND name = $2`, ns, name).Scan(&gen); err != nil {
			return d, err
		}
		if gen == nil {
			return d, nil
		}
		var team, op bool
		var grants []string
		if err := q.QueryRow(ctx, `SELECT
			NOT EXISTS (SELECT 1 FROM agent_profile_team_approvals a JOIN agent_profile_generations g USING (namespace, name, generation)
				WHERE a.namespace = $1 AND a.name = $2 AND a.generation = $3 AND a.content_hash = g.spec_hash),
			agent_profile_needs_operator($1, $2, $3) AND NOT EXISTS (SELECT 1 FROM agent_profile_operator_approvals a JOIN agent_profile_generations g USING (namespace, name, generation)
				WHERE a.namespace = $1 AND a.name = $2 AND a.generation = $3 AND a.content_hash = g.spec_hash),
			ARRAY(SELECT k FROM agent_profile_generations g, jsonb_object_keys(g.grant_hashes) k
				WHERE g.namespace = $1 AND g.name = $2 AND g.generation = $3
				AND NOT EXISTS (SELECT 1 FROM agent_profile_grants a WHERE a.namespace = $1 AND a.name = $2 AND a.generation = $3 AND a.server = k) ORDER BY k)`,
			ns, name, *gen).Scan(&team, &op, &grants); err != nil {
			return d, err
		}
		d.Approvals = approvals(team, op)
		for _, g := range grants {
			d.Approvals = append(d.Approvals, "Grant:"+g)
		}
		d.RequiresApproval = true
	case "workloadbindings":
		var gen *int
		if err := q.QueryRow(ctx, `SELECT pending_generation FROM workload_binding_resources WHERE namespace = $1 AND name = $2`, ns, name).Scan(&gen); err != nil {
			return d, err
		}
		if gen == nil {
			return d, nil
		}
		approved := func(role string) (bool, error) {
			var ok bool
			err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workload_binding_approvals a JOIN workload_binding_generations g USING (namespace, name, generation)
				WHERE a.namespace = $1 AND a.name = $2 AND a.generation = $3 AND a.role = $4 AND a.content_hash = g.spec_hash)`, ns, name, *gen, role).Scan(&ok)
			return ok, err
		}
		teamOK, err := approved("team")
		if err != nil {
			return d, err
		}
		opOK, err := approved("operator")
		if err != nil {
			return d, err
		}
		// needsOperator takes advisory locks: inside a transaction, released with it.
		var op bool
		if err = pgx.BeginFunc(ctx, q, func(tx pgx.Tx) error {
			var opErr error
			op, opErr = needsOperator(ctx, tx, ns, name, *gen)
			return opErr
		}); err != nil {
			return d, err
		}
		d.RequiresApproval, d.Approvals = true, approvals(!teamOK, op && !opOK)
	case "repositorybindings":
		if err := q.QueryRow(ctx, `SELECT revoked_at IS NULL AND approved_generation IS DISTINCT FROM generation FROM repository_bindings WHERE namespace = $1 AND name = $2`, ns, name).Scan(&d.RequiresApproval); err != nil {
			return d, err
		}
		if d.RequiresApproval {
			d.Approvals = []string{"Team"}
		}
	}
	return d, nil
}

func approvals(team, op bool) []string {
	var out []string
	if team {
		out = append(out, "Team")
	}
	if op {
		out = append(out, "Operator")
	}
	return out
}

// setDecision puts DecideWrite's answer in headers, so the object stays the
// same as without dryRun.
func setDecision(ctx context.Context, w http.ResponseWriter, db *DB, kind, ns, name string) error {
	d, err := DecideWrite(ctx, db.pool, kind, ns, name)
	if err != nil {
		return err
	}
	w.Header().Set("Fleet-Requires-Approval", strconv.FormatBool(d.RequiresApproval))
	w.Header().Set("Fleet-Approvals", strings.Join(d.Approvals, ","))
	return nil
}
