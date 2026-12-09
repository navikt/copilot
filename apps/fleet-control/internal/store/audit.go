// Package store holds fleet-control's Postgres access: migrations, server and
// snapshot queries, the audit_events writer and audit maintenance.
package store

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// AuditRow is one audit_events row. Nil pointers and empty actor or
// resource kind, oid and client id are stored as NULL.
type AuditRow struct {
	Actor, ActorKind, ActorOid, ActorClientID string
	Action, ResourceKind, Namespace, Name     string
	Version, Generation                       *int
	Detail                                    any
	// SessionUID, RunUID and TraceID tie a row to an agentøkt and kjøring (#3812, part 14.12).
	SessionUID, RunUID, TraceID string
}

// InsertAudit and InsertAudits are the only writers of audit_events. The
// `audit fleet-control` line is logged by AuditTracer once the transaction
// commits, so Loki holds the trail after the database prunes it (#2762).
func InsertAudit(ctx context.Context, tx pgx.Tx, r AuditRow) error {
	var detail *string
	if r.Detail != nil {
		raw, err := json.Marshal(r.Detail)
		if err != nil {
			return err
		}
		s := string(raw)
		detail = &s
	}
	// Only columns with a value are named, so a writer that sets none of the
	// 005 columns still works against a pre-005 schema (TestRealPostgresMigration005).
	cols := []string{"actor", "action", "namespace", "name", "version", "detail"}
	vals := []string{"$1", "$2", "$3", "$4", "$5", "$6::jsonb"}
	args := []any{r.Actor, r.Action, r.Namespace, r.Name, r.Version, detail}
	for _, c := range []struct {
		col, cast string
		v         any
		set       bool
	}{
		{"actor_kind", "", r.ActorKind, r.ActorKind != ""},
		{"actor_oid", "::uuid", r.ActorOid, r.ActorOid != ""},
		{"actor_client_id", "", r.ActorClientID, r.ActorClientID != ""},
		{"resource_kind", "", r.ResourceKind, r.ResourceKind != ""},
		{"generation", "", r.Generation, r.Generation != nil},
		{"session_uid", "::uuid", r.SessionUID, r.SessionUID != ""},
		{"run_uid", "::uuid", r.RunUID, r.RunUID != ""},
		{"trace_id", "", r.TraceID, r.TraceID != ""},
	} {
		if c.set {
			args = append(args, c.v)
			cols = append(cols, c.col)
			vals = append(vals, fmt.Sprintf("$%d%s", len(args), c.cast))
		}
	}
	var at time.Time
	err := tx.QueryRow(ctx, "INSERT INTO audit_events ("+strings.Join(cols, ", ")+") VALUES ("+strings.Join(vals, ", ")+") RETURNING at", args...).Scan(&at)
	if err != nil {
		return err
	}
	PendingAudit.add(tx.Conn(), loggedAudit{at, r})
	return nil
}

type auditWireRow struct {
	Actor         string          `json:"actor"`
	Action        string          `json:"action"`
	Namespace     string          `json:"namespace"`
	Name          string          `json:"name"`
	Version       *int            `json:"version,omitempty"`
	Detail        json.RawMessage `json:"detail,omitempty"`
	ActorKind     string          `json:"actor_kind,omitempty"`
	ActorOid      string          `json:"actor_oid,omitempty"`
	ActorClientID string          `json:"actor_client_id,omitempty"`
	ResourceKind  string          `json:"resource_kind,omitempty"`
	Generation    *int            `json:"generation,omitempty"`
	SessionUID    string          `json:"session_uid,omitempty"`
	RunUID        string          `json:"run_uid,omitempty"`
	TraceID       string          `json:"trace_id,omitempty"`
}

// InsertAudits inserts rows into audit_events in a single statement and queues
// each row with PendingAudit for post-commit logging.
func InsertAudits(ctx context.Context, tx pgx.Tx, rows []AuditRow) error {
	switch len(rows) {
	case 0:
		return nil
	case 1:
		return InsertAudit(ctx, tx, rows[0])
	}
	wire := make([]auditWireRow, len(rows))
	var hasKind, hasOid, hasClient, hasResKind, hasGen, hasSession bool
	for i, r := range rows {
		var detail json.RawMessage
		if r.Detail != nil {
			raw, err := json.Marshal(r.Detail)
			if err != nil {
				return err
			}
			detail = raw
		}
		wire[i] = auditWireRow{
			Actor:         r.Actor,
			Action:        r.Action,
			Namespace:     r.Namespace,
			Name:          r.Name,
			Version:       r.Version,
			Detail:        detail,
			ActorKind:     r.ActorKind,
			ActorOid:      r.ActorOid,
			ActorClientID: r.ActorClientID,
			ResourceKind:  r.ResourceKind,
			Generation:    r.Generation,
			SessionUID:    r.SessionUID,
			RunUID:        r.RunUID,
			TraceID:       r.TraceID,
		}
		hasKind = hasKind || r.ActorKind != ""
		hasOid = hasOid || r.ActorOid != ""
		hasClient = hasClient || r.ActorClientID != ""
		hasResKind = hasResKind || r.ResourceKind != ""
		hasGen = hasGen || r.Generation != nil
		hasSession = hasSession || r.SessionUID != "" || r.RunUID != "" || r.TraceID != ""
	}
	payload, err := json.Marshal(wire)
	if err != nil {
		return err
	}
	cols := []string{"actor", "action", "namespace", "name", "version", "detail"}
	defs := []string{"actor text", "action text", "namespace text", "name text", "version int", "detail jsonb"}
	for _, c := range []struct {
		col, typ string
		set      bool
	}{
		{"actor_kind", "text", hasKind},
		{"actor_oid", "uuid", hasOid},
		{"actor_client_id", "text", hasClient},
		{"resource_kind", "text", hasResKind},
		{"generation", "int", hasGen},
		{"session_uid", "uuid", hasSession},
		{"run_uid", "uuid", hasSession},
		{"trace_id", "text", hasSession},
	} {
		if c.set {
			cols = append(cols, c.col)
			defs = append(defs, c.col+" "+c.typ)
		}
	}
	colList := strings.Join(cols, ", ")
	dbRows, err := tx.Query(ctx, "INSERT INTO audit_events ("+colList+") SELECT "+colList+" FROM jsonb_to_recordset($1::jsonb) AS t("+strings.Join(defs, ", ")+") RETURNING at", string(payload))
	if err != nil {
		return err
	}
	defer dbRows.Close()
	logged := make([]loggedAudit, 0, len(rows))
	for dbRows.Next() {
		var at time.Time
		if err := dbRows.Scan(&at); err != nil {
			return err
		}
		if len(logged) < len(rows) {
			logged = append(logged, loggedAudit{at, rows[len(logged)]})
		} else {
			return fmt.Errorf("audit batch returned more rows than inserted (%d)", len(rows))
		}
	}
	if err := dbRows.Err(); err != nil {
		return err
	}
	if len(logged) != len(rows) {
		return fmt.Errorf("audit batch returned %d timestamps for %d rows", len(logged), len(rows))
	}
	PendingAudit.add(tx.Conn(), logged...)
	return nil
}

type loggedAudit struct {
	at time.Time
	r  AuditRow
}

// AuditTracer holds inserted rows per connection until the transaction ends:
// a COMMIT logs them, anything else that ends the transaction drops them.
// Audited writes mark the pending rows before a savepoint and truncate them on rollback to it.
type AuditTracer struct {
	mu      sync.Mutex
	pending map[*pgx.Conn][]loggedAudit
}

// PendingAudit is the tracer OpenDB installs on every pool connection.
var PendingAudit = &AuditTracer{pending: map[*pgx.Conn][]loggedAudit{}}

// Mark records the number of pending rows before a savepoint.
func (t *AuditTracer) Mark(c *pgx.Conn) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.pending[c])
}

// Truncate discards rows from a rolled-back savepoint before commit can log them.
func (t *AuditTracer) Truncate(c *pgx.Conn, n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rows := t.pending[c]
	clear(rows[n:])
	if n == 0 {
		delete(t.pending, c)
		return
	}
	t.pending[c] = rows[:n]
}

// Forget frees rows held on a connection the pool destroys mid-transaction.
func (t *AuditTracer) Forget(c *pgx.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.pending, c)
}

func (t *AuditTracer) add(c *pgx.Conn, entries ...loggedAudit) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pending[c] = append(t.pending[c], entries...)
}

type traceSQL struct{}

// TraceQueryStart marks transaction-ending statements for TraceQueryEnd.
func (t *AuditTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	// pgx ends and starts transactions with exactly these lowercase statements.
	if d.SQL == "commit" || d.SQL == "rollback" || strings.HasPrefix(d.SQL, "begin") {
		return context.WithValue(ctx, traceSQL{}, d.SQL)
	}
	return ctx
}

// TraceQueryEnd logs or drops the rows held on c once its transaction ends.
func (t *AuditTracer) TraceQueryEnd(ctx context.Context, c *pgx.Conn, d pgx.TraceQueryEndData) {
	sql, _ := ctx.Value(traceSQL{}).(string)
	if sql == "" {
		return
	}
	t.mu.Lock()
	rows := t.pending[c]
	delete(t.pending, c)
	t.mu.Unlock()
	// A commit of a failed transaction returns tag ROLLBACK without an error.
	if sql != "commit" || d.Err != nil || d.CommandTag.String() != "COMMIT" {
		return
	}
	for _, e := range rows {
		logAudit(e)
	}
}

// logAudit writes the row's fields in the fleet-gateway audit shape
// (AuthZEN subject/action/resource). detail is not logged: it can hold free
// text, and Loki needs only who did what to which resource. grant_lapsed is
// the exception: its server and contentHash are fixed values, and without
// them the archive cannot tell two lapsed grants on one generation apart.
func logAudit(e loggedAudit) {
	r := e.r
	kind := r.ActorKind
	if kind == "" {
		kind = "User"
	}
	gen := r.Generation
	if gen == nil {
		gen = r.Version
	}
	var g any
	if gen != nil {
		g = *gen
	}
	var props []any
	if r.Action == "grant_lapsed" {
		if d, ok := r.Detail.(map[string]any); ok {
			props = append(props, "server", d["server"], "content_hash", d["contentHash"])
		}
	}
	slog.Info("audit fleet-control",
		"at", e.at.UTC(),
		slog.Group("subject",
			"type", strings.ToLower(kind),
			"id", r.Actor,
			slog.Group("properties", "oid", r.ActorOid, "client_id", r.ActorClientID),
		),
		slog.Group("action", "name", r.Action),
		slog.Group("context", "outcome", "committed"),
		slog.Group("resource",
			"type", r.ResourceKind,
			"id", strings.Trim(r.Namespace+"/"+r.Name, "/"),
			slog.Group("properties", append([]any{"namespace", r.Namespace, "name", r.Name, "generation", g}, props...)...),
		),
	)
}
