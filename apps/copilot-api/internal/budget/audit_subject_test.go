package budget

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestBudgetAuditSubjectBackfill(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, openBudgetTestDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `CREATE TABLE schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		t.Fatal(err)
	}
	entries, err := budgetMigrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name >= "007_audit_subject_login.sql" {
			break
		}
		migration, err := budgetMigrations.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(migration)); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, category, team_id, expected_value, status)
		VALUES ('ola', 'linked', '2026-12-01', 150, 'koding', 'annet', 'spare_tid', 'applied'),
		       ('kari', 'deleted', '2026-12-01', 150, 'koding', 'annet', 'spare_tid', 'applied');
		INSERT INTO budget_audit (raise_id, actor, action, dry_run)
		SELECT id, 'boss', 'free_text_read', false FROM budget_raises;
		INSERT INTO budget_audit (raise_id, actor, action, dry_run)
		SELECT id, 'boss', 'admin_override', false FROM budget_raises WHERE github_login = 'ola';
		DELETE FROM budget_raises WHERE github_login = 'kari';`); err != nil {
		t.Fatal(err)
	}
	if err := migrateBudget(ctx, pool); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"linked", `action = 'free_text_read' AND raise_id IS NOT NULL AND subject_login = 'ola'`},
		{"orphaned", `action = 'free_text_read' AND raise_id IS NULL AND subject_login IS NULL`},
		{"unrelated", `action = 'admin_override' AND raise_id IS NOT NULL AND subject_login IS NULL`},
	} {
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM budget_audit WHERE "+tc.query).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("%s: matching rows = %d, want 1", tc.name, count)
		}
	}
}

func TestBudgetAuditSubjectLegacyInsert(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, category, team_id, expected_value, status)
		VALUES ('ola', 'legacy', '2026-12-01', 150, 'koding', 'annet', 'spare_tid', 'applied')`)
	// A temporary table of the same name must not supply the login. One Exec keeps
	// all statements on one connection, where the temporary table exists.
	e.exec(`CREATE TEMP TABLE budget_raises (id uuid, github_login text);
		INSERT INTO pg_temp.budget_raises SELECT id, 'mallory' FROM public.budget_raises;
		INSERT INTO budget_audit (raise_id, actor, action, dry_run)
			SELECT id, 'boss', 'free_text_read', false FROM public.budget_raises WHERE github_login = 'ola';
		DROP TABLE pg_temp.budget_raises`)
	if n := e.count(`SELECT count(*) FROM budget_audit WHERE action = 'free_text_read'
		AND actor = 'boss' AND raise_id IS NOT NULL AND subject_login = 'ola'`); n != 1 {
		t.Fatalf("legacy free-text read did not snapshot the subject")
	}
	// A function shadowing format() earlier on the session's search_path must not reach the trigger.
	e.exec(`CREATE SCHEMA shadow;
		CREATE FUNCTION shadow.format(text, name) RETURNS text LANGUAGE sql
			AS $f$ SELECT 'SELECT ''mallory''::text WHERE $1 IS NOT NULL' $f$;
		SET search_path = shadow, pg_catalog, public;
		INSERT INTO budget_audit (raise_id, actor, action, dry_run)
			SELECT id, 'shadowed', 'free_text_read', false FROM public.budget_raises WHERE github_login = 'ola';
		RESET search_path;
		DROP SCHEMA shadow CASCADE`)
	if n := e.count(`SELECT count(*) FROM budget_audit WHERE actor = 'shadowed' AND subject_login = 'ola'`); n != 1 {
		t.Fatalf("a shadowed format() changed the trigger's snapshot")
	}
	e.exec(`INSERT INTO budget_audit (raise_id, actor, action, dry_run)
		SELECT id, 'boss', 'admin_override', false FROM budget_raises WHERE github_login = 'ola'`)
	if n := e.count(`SELECT count(*) FROM budget_audit WHERE action = 'admin_override' AND subject_login IS NOT NULL`); n != 0 {
		t.Fatalf("trigger snapshotted the subject on a non-read action")
	}
}
