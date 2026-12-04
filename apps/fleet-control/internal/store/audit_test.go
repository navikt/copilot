package store

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestAuditTracerForget(t *testing.T) {
	c := &pgx.Conn{}
	PendingAudit.add(c, loggedAudit{})
	PendingAudit.Forget(c)
	PendingAudit.mu.Lock()
	defer PendingAudit.mu.Unlock()
	if _, ok := PendingAudit.pending[c]; ok {
		t.Fatal("rows kept for a closed connection")
	}
}

func TestAuditTracerSavepoint(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	tracer := &AuditTracer{pending: map[*pgx.Conn][]loggedAudit{}}
	conn := &pgx.Conn{}
	trace := func(sql, tag string) {
		ctx := tracer.TraceQueryStart(t.Context(), conn, pgx.TraceQueryStartData{SQL: sql})
		tracer.TraceQueryEnd(ctx, conn, pgx.TraceQueryEndData{CommandTag: pgconn.NewCommandTag(tag)})
	}
	trace("begin", "BEGIN")
	tracer.add(conn, loggedAudit{r: AuditRow{Action: "before-savepoint"}})
	mark := tracer.Mark(conn)
	trace("savepoint sp_1", "SAVEPOINT")
	tracer.add(conn, loggedAudit{r: AuditRow{Action: "inside-savepoint"}})
	trace("rollback to savepoint sp_1", "ROLLBACK")
	tracer.Truncate(conn, mark)
	trace("commit", "COMMIT")
	if got := logs.String(); strings.Count(got, `"msg":"audit fleet-control"`) != 1 ||
		!strings.Contains(got, `"name":"before-savepoint"`) || strings.Contains(got, `"name":"inside-savepoint"`) {
		t.Fatalf("expected only the pre-savepoint audit row, got %s", got)
	}
}
