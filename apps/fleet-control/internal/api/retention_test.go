package api

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const oidA = "00000000-0000-4000-8000-00000000000a"

// TestRunAuditWritesOid: a run action stores the oid next to the NAVident (#2763).
func TestRunAuditWritesOid(t *testing.T) {
	e := newRunEnv(t)
	ctx := context.Background()
	_, run := e.queueRun("team-a", "okt-oid", time.Hour)
	err := pgx.BeginFunc(ctx, e.db.pool, func(tx pgx.Tx) error {
		return runAudit(ctx, tx, caller{Ident: "A111111", Kind: "User", Oid: oidA, ClientID: "app"}, "run_test", run, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	var a, o, k, c string
	if err := e.db.pool.QueryRow(ctx, `SELECT actor, actor_oid::text, actor_kind, actor_client_id FROM audit_events WHERE action = 'run_test'`).Scan(&a, &o, &k, &c); err != nil {
		t.Fatal(err)
	}
	if a != "A111111" || o != oidA || k != "User" || c != "app" {
		t.Fatalf("got %s %s %s %s", a, o, k, c)
	}
}

// ageAudit moves every audit row past the retention limit, as the owner.
func ageAudit(t *testing.T, db *DB) {
	t.Helper()
	ctx := context.Background()
	for _, q := range []string{
		`ALTER TABLE audit_events DISABLE TRIGGER audit_events_no_change`,
		`UPDATE audit_events SET at = at - interval '91 days'`,
		`ALTER TABLE audit_events ENABLE TRIGGER audit_events_no_change`,
	} {
		if _, err := db.pool.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	if _, err := db.PruneAudit(ctx); err != nil {
		t.Fatal(err)
	}
}
