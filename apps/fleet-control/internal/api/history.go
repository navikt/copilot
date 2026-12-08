package api

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"
)

// rememberName records the display name from the caller's own token.
func (d *DB) rememberName(ctx context.Context, ident, name string) error {
	_, err := d.pool.Exec(ctx, `INSERT INTO person_names (ident, name) VALUES ($1, $2)
		ON CONFLICT (ident) DO UPDATE SET name = EXCLUDED.name, updated_at = now() WHERE person_names.name <> EXCLUDED.name`, ident, name)
	return err
}

// history returns the newest events for one resource, and whether it exists.
func (d *DB) history(ctx context.Context, kind, ns, name string, legacy []string, limit int) ([]AuditEvent, bool, error) {
	table := "servers"
	switch kind {
	case "AgentProfile":
		table = "agent_profile_resources"
	case "WorkloadBinding":
		table = "workload_binding_resources"
	}
	var found bool
	if err := d.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE namespace = $1 AND name = $2)`, ns, name).Scan(&found); err != nil || !found {
		return nil, found, err
	}
	rows, err := d.pool.Query(ctx, `SELECT at, actor, COALESCE((SELECT n.name FROM person_names n WHERE n.ident = actor), ''), COALESCE(actor_kind, ''), COALESCE(actor_client_id, ''), action, COALESCE(generation, version), COALESCE(detail, 'null'::jsonb)::text
		FROM audit_events WHERE namespace = $1 AND name = $2 AND (resource_kind = $3 OR (resource_kind IS NULL AND action = ANY($4)))
		ORDER BY id DESC LIMIT $5`, ns, name, kind, legacy, limit)
	if err != nil {
		return nil, true, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (AuditEvent, error) {
		var e AuditEvent
		var detail, by, display, kind, client string
		scanErr := row.Scan(&e.At, &by, &display, &kind, &client, &e.Action, &e.Generation, &detail)
		team := ns
		if operatorActions[e.Action] || strings.Contains(detail, `"by": "platform"`) {
			team = operatorTeamOf(ctx)
		}
		if e.Actor = newActor(ctx, kind, by, display, team); e.Actor != nil && kind == "Application" {
			e.Actor.ClientID = client
		}
		if detail != "null" {
			e.Detail = withoutIdents(json.RawMessage(detail))
		}
		return e, scanErr
	})
	return emptyIfNil(out), true, err
}

// withoutIdents drops top-level detail fields holding a NAVident, such as submittedBy on an approval.
func withoutIdents(detail json.RawMessage) json.RawMessage {
	var m map[string]any
	if json.Unmarshal(detail, &m) != nil {
		return detail
	}
	for k, v := range m {
		if s, ok := v.(string); ok && navIdentRe.MatchString(s) {
			delete(m, k)
		}
	}
	out, err := json.Marshal(m)
	if err != nil {
		return detail
	}
	return out
}

// operatorActions are made in the operator team, whatever the resource's namespace.
var operatorActions = map[string]bool{"approved_published": true, "agent_profile_operator_approved": true, "workload_binding_operator_approved": true}
