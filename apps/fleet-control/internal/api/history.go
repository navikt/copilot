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
// history reads newest first, the events before id beforeID when it is set.
func (d *DB) history(ctx context.Context, kind, ns, name string, legacy []string, beforeID int64, limit int) ([]AuditEvent, bool, error) {
	table := "servers"
	switch kind {
	case "AgentProfile":
		table = "agent_profile_resources"
	case "WorkloadBinding":
		table = "workload_binding_resources"
	case bindingKind:
		table = "repository_bindings"
	}
	var found bool
	if err := d.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE namespace = $1 AND name = $2)`, ns, name).Scan(&found); err != nil || !found {
		return nil, found, err
	}
	rows, err := d.pool.Query(ctx, `SELECT id, at, actor, COALESCE((SELECT n.name FROM person_names n WHERE n.ident = actor), ''), COALESCE(actor_kind, ''), COALESCE(actor_client_id, ''), COALESCE(actor_oid::text, ''), action, COALESCE(generation, version), COALESCE(detail, 'null'::jsonb)::text
		FROM audit_events WHERE namespace = $1 AND name = $2 AND (resource_kind = $3 OR (resource_kind IS NULL AND action = ANY($4)))
		AND ($6 = 0 OR id < $6) ORDER BY id DESC LIMIT $5`, ns, name, kind, legacy, limit, beforeID)
	if err != nil {
		return nil, true, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (AuditEvent, error) {
		var e AuditEvent
		var detail, by, display, kind, client, oid string
		scanErr := row.Scan(&e.id, &e.At, &by, &display, &kind, &client, &oid, &e.Action, &e.Generation, &detail)
		var d map[string]any
		_ = json.Unmarshal([]byte(detail), &d)
		team := ns
		switch server, _ := d["server"].(string); {
		case operatorActions[e.Action] || d["by"] == "platform":
			team = operatorTeamOf(ctx)
		case strings.HasPrefix(e.Action, "agent_profile_access_") && strings.Contains(server, "/"):
			team, _, _ = strings.Cut(server, "/") // granted by the server's team
		}
		if e.Actor = newActor(ctx, kind, by, oid, display, team); e.Actor != nil && kind == "Application" {
			e.Actor.ClientID = client
		}
		if detail != "null" {
			e.Detail = withoutIdents(json.RawMessage(detail))
		}
		return e, scanErr
	})
	return emptyIfNil(out), true, err
}

// withoutIdents drops every detail value, at any depth, that holds a NAVident: submittedBy on an approval,
// an annotation, an array item. A detail that is not JSON is left out.
func withoutIdents(detail json.RawMessage) json.RawMessage {
	var v any
	if json.Unmarshal(detail, &v) != nil {
		return nil
	}
	v, _ = scrubIdents(v)
	out, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return out
}

// scrubIdents returns v without the values that hold a NAVident; keep is false when v itself holds one.
func scrubIdents(v any) (any, bool) {
	switch x := v.(type) {
	case string:
		return x, !identInDetail.MatchString(x)
	case map[string]any:
		for k, y := range x {
			if clean, keep := scrubIdents(y); keep {
				x[k] = clean
			} else {
				delete(x, k)
			}
		}
	case []any:
		out := x[:0]
		for _, y := range x {
			if clean, keep := scrubIdents(y); keep {
				out = append(out, clean)
			}
		}
		return out, true
	}
	return v, true
}

// operatorActions are made in the operator team, whatever the resource's namespace.
var operatorActions = map[string]bool{"approved_published": true, "agent_profile_operator_approved": true, "workload_binding_operator_approved": true}
