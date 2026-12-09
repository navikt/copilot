package store

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	testIssuer  = "https://login.microsoftonline.com/test-tenant/v2.0"
	appClientID = "55555555-5555-4555-8555-555555555555"
	oidA        = "00000000-0000-4000-8000-00000000000a"
	oidB1       = "00000000-0000-4000-8000-0000000000b1"
	oidB2       = "00000000-0000-4000-8000-0000000000b2"
)

// openTestDB connects to TEST_DATABASE_URL on a clean schema. Skips when unset.
func openTestDB(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" && os.Getenv("FLEET_CONTROL_REQUIRE_PG") == "1" {
		t.Fatal("FLEET_CONTROL_REQUIRE_PG=1 needs TEST_DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	return New(pool)
}

func TestMigrationIdempotencyPreservesOldRows(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	if err := db.migrateTo(ctx, "20261203T1200_person_names.sql"); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO servers (namespace, name, status) VALUES ('old-team', 'old-server', 'draft')`,
		`INSERT INTO audit_events (actor, action, resource_kind, namespace, name) VALUES ('A111111', 'draft_submitted', 'MCPServer', 'old-team', 'old-server')`,
	} {
		if _, err := db.pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var servers, audit, keys int
	if err := db.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM servers WHERE namespace = 'old-team' AND name = 'old-server' AND status = 'draft'),
		(SELECT count(*) FROM audit_events WHERE namespace = 'old-team' AND name = 'old-server' AND action = 'draft_submitted'),
		(SELECT count(*) FROM idempotency_keys)`).Scan(&servers, &audit, &keys); err != nil || servers != 1 || audit != 1 || keys != 0 {
		t.Fatalf("after migration: servers=%d audit=%d keys=%d err=%v", servers, audit, keys, err)
	}
}

// TestAuditEventsLockedForRuntimeRole: a runtime role granted everything
// before 006 (as Nais does) loses the rights to change audit_events (#2631).
func TestAuditEventsLockedForRuntimeRole(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.migrateTo(ctx, "005_v1alpha1.sql"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"DROP OWNED BY fleet_rw_test",
		"DROP ROLE IF EXISTS fleet_rw_test",
		"DROP OWNED BY fleet_grp_test",
		"DROP ROLE IF EXISTS fleet_grp_test",
	} {
		_, _ = db.pool.Exec(ctx, q) // DROP OWNED fails when the role does not exist yet
	}
	for _, q := range []string{
		"CREATE ROLE fleet_rw_test",
		"GRANT USAGE ON SCHEMA public TO fleet_rw_test",
		"GRANT ALL ON ALL TABLES IN SCHEMA public TO fleet_rw_test",
		"GRANT ALL ON ALL SEQUENCES IN SCHEMA public TO fleet_rw_test",
		"GRANT ALL ON audit_events TO PUBLIC",
		"GRANT UPDATE (actor) ON audit_events TO fleet_rw_test, PUBLIC",
		// Nais grants through a group role (app_readwrite) the runtime role inherits.
		"CREATE ROLE fleet_grp_test",
		"GRANT ALL ON audit_events, audit_events_id_seq TO fleet_grp_test",
		"GRANT fleet_grp_test TO fleet_rw_test",
	} {
		if _, err := db.pool.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.pool.Exec(ctx, "DROP OWNED BY fleet_rw_test")
		_, _ = db.pool.Exec(ctx, "DROP ROLE fleet_rw_test")
		_, _ = db.pool.Exec(ctx, "DROP OWNED BY fleet_grp_test")
		_, _ = db.pool.Exec(ctx, "DROP ROLE fleet_grp_test")
	})
	asRuntime := func() error {
		return pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL ROLE fleet_rw_test"); err != nil {
				return err
			}
			return checkAuditLocked(ctx, tx)
		})
	}
	if err := asRuntime(); err == nil || !strings.Contains(err.Error(), "refusing to start") {
		t.Fatalf("control: want refusal before 006, got %v", err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := asRuntime(); err != nil {
		t.Fatalf("after 006: %v", err)
	}
	// The real statements fail on privilege, not on the trigger.
	for _, q := range []string{"DELETE FROM audit_events", "UPDATE audit_events SET actor = 'x'", "TRUNCATE audit_events", "ALTER TABLE audit_events DISABLE TRIGGER ALL"} {
		err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL ROLE fleet_rw_test"); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, q)
			return err
		})
		if err == nil || (!strings.Contains(err.Error(), "permission denied") && !strings.Contains(err.Error(), "must be owner")) {
			t.Errorf("%s as runtime role: %v", q, err)
		}
	}
	// INSERT and SELECT still work.
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE fleet_rw_test"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO audit_events (actor, action, namespace, name) VALUES ('t', 't', 'ns', 'n')"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "SELECT count(*) FROM audit_events")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// The owner itself fails the check, so a misconfigured runtime pool stops the app.
	if err := db.CheckAuditLocked(ctx); err == nil {
		t.Fatal("owner role passed the check")
	}
}

// TestAuditCheckRefusesSingleRight: each change right on its own fails the
// startup check, including column-level UPDATE and setval on the id sequence.
func TestAuditCheckRefusesSingleRight(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, grant := range []string{
		"GRANT TRIGGER ON audit_events TO fleet_one_test",
		"GRANT UPDATE (actor) ON audit_events TO fleet_one_test",
		"GRANT UPDATE ON SEQUENCE audit_events_id_seq TO fleet_one_test",
		"GRANT INSERT ON resource_status TO fleet_one_test",
		"GRANT UPDATE ON resource_status TO fleet_one_test",
		"GRANT DELETE ON resource_status TO fleet_one_test",
		"GRANT TRUNCATE ON resource_status TO fleet_one_test",
		"GRANT TRIGGER ON resource_status TO fleet_one_test",
		"GRANT UPDATE (by_role) ON resource_status TO fleet_one_test",
		"GRANT INSERT (by_role) ON resource_status TO fleet_one_test",
	} {
		t.Run(grant, func(t *testing.T) {
			_, _ = db.pool.Exec(ctx, "DROP OWNED BY fleet_one_test")
			_, _ = db.pool.Exec(ctx, "DROP ROLE IF EXISTS fleet_one_test")
			for _, q := range []string{"CREATE ROLE fleet_one_test", "GRANT USAGE ON SCHEMA public TO fleet_one_test", grant} {
				if _, err := db.pool.Exec(ctx, q); err != nil {
					t.Fatal(q, err)
				}
			}
			t.Cleanup(func() {
				_, _ = db.pool.Exec(ctx, "DROP OWNED BY fleet_one_test")
				_, _ = db.pool.Exec(ctx, "DROP ROLE fleet_one_test")
			})
			err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SET LOCAL ROLE fleet_one_test"); err != nil {
					return err
				}
				return checkAuditLocked(ctx, tx)
			})
			if err == nil || !strings.Contains(err.Error(), "refusing to start") {
				t.Fatalf("want refusal, got %v", err)
			}
		})
	}
}

// TestIdentityBackfill: 009 fills actor_oid from a NAVident paired with
// exactly one oid, leaves ambiguous names NULL, and turns the append-only
// trigger back on (#2763).
func TestIdentityBackfill(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.migrateTo(ctx, "008_registry_name_ci.sql"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO audit_events (actor, actor_oid, action) VALUES ('A111111', '` + oidA + `', 'v1')`,
		`INSERT INTO audit_events (actor, action) VALUES ('A111111', 'legacy')`,
		`INSERT INTO audit_events (actor, actor_oid, action) VALUES ('B222222', '` + oidB1 + `', 'v1'), ('B222222', '` + oidB2 + `', 'v1')`,
		`INSERT INTO audit_events (actor, action) VALUES ('B222222', 'legacy'), ('seed', 'seed_published')`,
		`INSERT INTO audit_events (actor, action, resource_kind, namespace, name, detail, at) VALUES ('P1', 'revoked', 'MCPServer', 'ns', 'svc', '{"by":"platform"}', now() - interval '1 day'), ('P1', 'revoked', 'MCPServer', 'ns', 'svc', '{"by":"owner"}', now() - interval '2 days')`,
	} {
		if _, err := db.pool.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	rows, err := db.pool.Query(ctx, `SELECT actor, COALESCE(actor_oid::text, ''), COALESCE(actor_kind, '') FROM audit_events WHERE action IN ('legacy', 'seed_published')`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a, o, k string
		if err := rows.Scan(&a, &o, &k); err != nil {
			t.Fatal(err)
		}
		got[a] = o + "/" + k
	}
	want := map[string]string{"A111111": oidA + "/", "B222222": "/", "seed": "/System"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
	// 009 copies the newest status event per resource, without the NAVident.
	var by string
	if err := db.pool.QueryRow(ctx, `SELECT by_role FROM resource_status WHERE namespace = 'ns' AND name = 'svc' AND action = 'revoked'`).Scan(&by); err != nil || by != "platform" {
		t.Fatalf("resource_status backfill: %q, %v", by, err)
	}
	if _, err := db.pool.Exec(ctx, `UPDATE audit_events SET actor = 'x'`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("trigger must be back on after 009: %v", err)
	}
}

// TestPruneAudit: retention removes only rows past 90 days, and only in a
// session that opted in (#2762).
func TestPruneAudit(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO audit_events (actor, action, at) VALUES ('A1', 'x', now() - interval '92 days'), ('A1', 'x', now() - interval '91 days'), ('A1', 'x', now() - interval '89 days')`); err != nil {
		t.Fatal(err)
	}
	// Without the session setting even the owner cannot delete.
	if _, err := db.pool.Exec(ctx, `DELETE FROM audit_events WHERE at < now() - interval '90 days'`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("delete without retention setting: %v", err)
	}
	// With the setting, a row younger than 90 days is still refused.
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL fleet.audit_retention = 'on'`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM audit_events WHERE at > now() - interval '90 days'`)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("delete of young row: %v", err)
	}
	n, err := db.PruneAudit(ctx)
	if err != nil || n != 2 {
		t.Fatalf("PruneAudit: n=%d err=%v", n, err)
	}
	var left string
	if err := db.pool.QueryRow(ctx, `SELECT count(*)::text FROM audit_events`).Scan(&left); err != nil || left != "1" {
		t.Fatalf("left %q, %v", left, err)
	}
}

// TestResourceStatusTracksNewest: revoke, unrevoke, revoke again leaves the
// newest revocation, and a future at in an audit insert does not pin the
// row, because the trigger stamps now() (009).
func TestResourceStatusTracksNewest(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	ins := func(action, by, offset string) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, `INSERT INTO audit_events (actor, action, resource_kind, namespace, name, detail, at)
			VALUES ('A1', $1, 'MCPServer', 'ns', 'svc', jsonb_build_object('by', $2::text), now() + $3::interval)`, action, by, offset); err != nil {
			t.Fatal(err)
		}
	}
	ins("revoked", "platform", "1 year") // future at
	ins("rolled_back", "owner", "0")
	ins("revoked", "owner", "0")
	var by string
	var future bool
	if err := db.pool.QueryRow(ctx, `SELECT by_role, at > now() FROM resource_status WHERE namespace = 'ns' AND name = 'svc' AND action = 'revoked'`).Scan(&by, &future); err != nil {
		t.Fatal(err)
	}
	if by != "owner" || future {
		t.Fatalf("got %s, future=%t; want owner, not in the future", by, future)
	}
}

// TestMigration009LocksResourceStatus: default privileges that hand a new
// table to the runtime role are revoked by 009 itself, before any startup
// RevokeAuditChange runs.
func TestMigration009LocksResourceStatus(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.migrateTo(ctx, "008_registry_name_ci.sql"); err != nil {
		t.Fatal(err)
	}
	_, _ = db.pool.Exec(ctx, "DROP OWNED BY fleet_def_test")
	_, _ = db.pool.Exec(ctx, "DROP ROLE IF EXISTS fleet_def_test")
	for _, q := range []string{"CREATE ROLE fleet_def_test", "GRANT USAGE ON SCHEMA public TO fleet_def_test", "ALTER DEFAULT PRIVILEGES GRANT ALL ON TABLES TO fleet_def_test"} {
		if _, err := db.pool.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.pool.Exec(ctx, "DROP OWNED BY fleet_def_test")
		_, _ = db.pool.Exec(ctx, "DROP ROLE fleet_def_test")
	})
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var canWrite bool
	if err := db.pool.QueryRow(ctx, `SELECT has_table_privilege('fleet_def_test', 'resource_status', 'INSERT, UPDATE, DELETE, TRUNCATE, TRIGGER')`).Scan(&canWrite); err != nil || canWrite {
		t.Fatalf("runtime role can write resource_status after 009: %t, %v", canWrite, err)
	}
}

func TestRealPostgresMigration008RefusesCaseCollisions(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.migrateTo(ctx, "007_agentjob_orderer.sql"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO servers (namespace, name, registry_name, status) VALUES ('a', 'x', 'no.nav.a/x', 'draft'), ('b', 'x', 'No.Nav.A/x', 'draft')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "no.nav.a/x") {
		t.Fatalf("want a clear refusal naming the name, got %v", err)
	}
}

// AgentJob data is dropped, not migrated (F162): a database with jobs, leases and orderer tokens
// migrates to the agentøkt schema, and the old tables are gone.
func TestMigrationAgentSessionsDropsJobs(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.migrateTo(ctx, "20261209T1000_ci_submitter.sql"); err != nil {
		t.Fatal(err)
	}
	var job int64
	if err := db.pool.QueryRow(ctx, `INSERT INTO runtime_jobs (team, kind, created_by) VALUES ('team-a', 'k', 'A111111') RETURNING id`).Scan(&job); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO runtime_leases (job_id, runtime, claim_token, expires_at) VALUES ($1, 'rt', 'tok-0000000000000', now())`, job); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('runtime_jobs', 'runtime_leases', 'runtime_orderer_tokens', 'runtime_budget_reservations')`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("old tables left: %d %v", left, err)
	}
	if _, err := db.pool.Exec(ctx, `SELECT session_uid, run_uid, trace_id FROM audit_events LIMIT 0`); err != nil {
		t.Fatal(err)
	}
}

func checkMigrationNames(names []string) error {
	seen := make(map[string]string, len(names))
	for _, name := range names {
		prefix, rest, ok := strings.Cut(name, "_")
		if !ok || prefix == "" || rest == "" || rest == ".sql" {
			return fmt.Errorf("migration %q: want <prefix>_<name>.sql", name)
		}
		if prev, dup := seen[prefix]; dup {
			return fmt.Errorf("duplicate migration prefix %q: %s and %s", prefix, prev, name)
		}
		seen[prefix] = name
		if isLegacyMigrationPrefix(prefix) {
			continue
		}
		if len(prefix) != len("20060102T1504") {
			return fmt.Errorf("migration %q: new migrations must use a UTC timestamp prefix (YYYYMMDDTHHMM_<name>.sql)", name)
		}
		ts, err := time.Parse("20060102T1504", prefix)
		if err != nil || ts.Year() < 2000 {
			return fmt.Errorf("migration %q: invalid UTC timestamp prefix %q", name, prefix)
		}
	}
	return nil
}

func isLegacyMigrationPrefix(prefix string) bool {
	if len(prefix) != 3 {
		return false
	}
	for i := range len(prefix) {
		if prefix[i] < '0' || prefix[i] > '9' {
			return false
		}
	}
	return prefix >= "001" && prefix <= "014"
}

func TestMigrationPrefixesUnique(t *testing.T) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no embedded migrations found")
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if err := checkMigrationNames(names); err != nil {
		t.Fatal(err)
	}

	t.Run("accepts timestamp after legacy", func(t *testing.T) {
		if err := checkMigrationNames([]string{"014_platform_approval.sql", "20261126T0752_example.sql"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	t.Run("rejects duplicate legacy prefix", func(t *testing.T) {
		if err := checkMigrationNames([]string{"013_pending_expiry.sql", "013_other.sql"}); err == nil {
			t.Fatal("want error on duplicate prefix")
		}
	})
	t.Run("rejects duplicate timestamp prefix", func(t *testing.T) {
		if err := checkMigrationNames([]string{"20261126T0752_a.sql", "20261126T0752_b.sql"}); err == nil {
			t.Fatal("want error on duplicate timestamp prefix")
		}
	})
	t.Run("rejects new sequential prefix", func(t *testing.T) {
		if err := checkMigrationNames([]string{"015_new_table.sql"}); err == nil {
			t.Fatal("want error on new sequential prefix")
		}
	})
	t.Run("rejects invalid timestamp", func(t *testing.T) {
		if err := checkMigrationNames([]string{"20261399T9999_bad.sql"}); err == nil {
			t.Fatal("want error on invalid timestamp")
		}
	})
}

// A *.notx.sql migration runs outside a transaction, and a retry rebuilds an
// index an earlier failed attempt left INVALID.
func TestRealPostgresNoTxMigrationRebuildsInvalidIndex(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	valid := func() bool {
		t.Helper()
		var ok bool
		if err := db.pool.QueryRow(ctx, `SELECT indisvalid FROM pg_index WHERE indexrelid = 'audit_events_at'::regclass`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if !valid() {
		t.Fatal("index not valid after migrate")
	}
	if _, err := db.pool.Exec(ctx, `UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'audit_events_at'::regclass;
		DELETE FROM schema_migrations WHERE version = '20261207T1201_audit_events_at.notx.sql'`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !valid() {
		t.Fatal("INVALID index not rebuilt")
	}
}

// Guards: the break-glass migration reruns as a no-op (same definitions, same ACL, PUBLIC keeps EXECUTE), and
// the status trigger, a definer, has no public on its path.
func TestMigrationPauseEngage(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// The later file redefines fleet_pause_engage, so a rerun replays both in order.
	names := []string{"20261209T2200_pause_engage.sql", "20261210T0200_pause_engage_session_closed.sql"}
	state := func() string {
		t.Helper()
		var s string
		if err := db.pool.QueryRow(ctx, `SELECT string_agg(pg_get_functiondef(oid) || coalesce(proacl::text, '') || coalesce(array_to_string(proconfig, ';'), ''), '|' ORDER BY proname)
			FROM pg_proc WHERE oid IN ('public.fleet_pause_engage(text, text, text)'::regprocedure, 'public.audit_events_track_status()'::regprocedure, 'public.fleet_break_glass_engage(text, text, text)'::regprocedure)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := state()
	sql, err := migrationFS.ReadFile("migrations/" + names[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		b, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.pool.Exec(ctx, string(b)); err != nil {
			t.Fatalf("rerun %s: %v", name, err)
		}
	}
	if after := state(); after != before {
		t.Errorf("rerun changed the functions:\n%s\n%s", before, after)
	}
	var may bool
	var cfg string
	if err := db.pool.QueryRow(ctx, `SELECT has_function_privilege('public', 'public.fleet_pause_engage(text, text, text)', 'EXECUTE'),
		array_to_string(proconfig, ';') FROM pg_proc WHERE oid = 'public.audit_events_track_status()'::regprocedure`).Scan(&may, &cfg); err != nil {
		t.Fatal(err)
	}
	if !may {
		t.Error("PUBLIC lacks EXECUTE on fleet_pause_engage")
	}
	if cfg != "search_path=pg_catalog, pg_temp" {
		t.Errorf("audit_events_track_status proconfig = %q", cfg)
	}
	// An older release's grant on the old function, and one made on from it, are gone after the migration.
	for _, q := range []string{
		`DO $$ BEGIN CREATE ROLE fleet_old_bg_test; EXCEPTION WHEN duplicate_object THEN NULL; END $$`,
		`DO $$ BEGIN CREATE ROLE fleet_old_bg2_test; EXCEPTION WHEN duplicate_object THEN NULL; END $$`,
		`GRANT USAGE ON SCHEMA public TO fleet_old_bg_test`,
		`GRANT EXECUTE ON FUNCTION public.fleet_break_glass_engage(text, text, text) TO PUBLIC`,
		`GRANT EXECUTE ON FUNCTION public.fleet_break_glass_engage(text, text, text) TO fleet_old_bg_test WITH GRANT OPTION`,
		`BEGIN; SET LOCAL ROLE fleet_old_bg_test; GRANT EXECUTE ON FUNCTION public.fleet_break_glass_engage(text, text, text) TO fleet_old_bg2_test; COMMIT`,
		string(sql),
	} {
		if _, err := db.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []string{"public", "fleet_old_bg_test", "fleet_old_bg2_test"} {
		if err := db.pool.QueryRow(ctx, `SELECT has_function_privilege($1, 'public.fleet_break_glass_engage(text, text, text)', 'EXECUTE')`, role).Scan(&may); err != nil || may {
			t.Errorf("%s keeps EXECUTE on the old function (%v)", role, err)
		}
	}
	// The status trigger acts only for audit_events.
	if _, err := db.pool.Exec(ctx, `CREATE TABLE fake_audit (LIKE audit_events);
		CREATE TRIGGER s AFTER INSERT ON fake_audit FOR EACH ROW EXECUTE FUNCTION audit_events_track_status()`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO fake_audit (id, actor, action, namespace, name, at) VALUES (1, 'x', 'revoked', 'ns', 'n', now())`); err == nil || !strings.Contains(err.Error(), "only on public.audit_events") {
		t.Error("the status trigger ran for another table")
	}
}

func TestMigrationDropRouteColumnsStopsOnVersionWithoutSpec(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.migrateTo(ctx, "20261209T1800_spec_only_routes.sql"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO servers (namespace, name, status) VALUES ('t', 'old', 'draft'), ('t', 'new', 'draft')`,
		`INSERT INTO server_versions (namespace, name, version, registry, route_path, target, upstream_url, tools, submitted_by)
			VALUES ('t', 'old', 1, '{}', '/mcp/t/old', 'dev-gcp:t:old', 'http://old.t', ARRAY['a'], 'x')`,
		`INSERT INTO server_versions (namespace, name, version, spec, submitted_by) VALUES ('t', 'new', 1, '{"upstream":{"app":"new","url":"http://new.t"}}', 'x')`,
	} {
		if _, err := db.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	// A JSON null spec, or a spec without upstream.app beside a legacy route, also stops it.
	for _, spec := range []string{`'null'`, `'{"registry":{}}'`, `'{"upstream":{}}'`} {
		if _, err := db.pool.Exec(ctx, `UPDATE server_versions SET spec = `+spec+` WHERE name = 'old'`); err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "1 row(s) have no spec object") {
			t.Fatalf("spec %s: want the migration to stop, got %v", spec, err)
		}
	}
	// Each legacy column alone needs its spec value: 1800 dropped the CHECK that tied them.
	for _, c := range [][2]string{
		{`'{"registry":{}}'`, "route_path = '/mcp/t/old'"},
		{`'{"registry":{}}'`, "target = 'dev-gcp:t:old'"},
		{`'{"upstream":{"app":"old"}}'`, "upstream_url = 'http://old.t'"},
		{`'{"upstream":{"url":"http://old.t"}}'`, "upstream_url = 'http://old.t'"},
		{`'{"upstream":{"url":"http://old.t"},"allowedTools":["a"]}'`, "tools = ARRAY['a']"},
		{`'{"upstream":{"app":"old","url":"http://old.t"}}'`, "tools = ARRAY['a']"},
		{`'{"upstream":{"app":"old","url":"http://old.t"},"allowedTools":[]}'`, "tools = ARRAY['a']"},
	} {
		col := c[1]
		for _, q := range []string{
			`UPDATE server_versions SET spec = ` + c[0] + `, route_path = NULL, target = NULL, upstream_url = NULL, tools = NULL WHERE name = 'old'`,
			`UPDATE server_versions SET ` + col + ` WHERE name = 'old'`,
		} {
			if _, err := db.pool.Exec(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "1 row(s) have no spec object") {
			t.Fatalf("%s with spec %s: want the migration to stop, got %v", col, c[0], err)
		}
	}
	// A registry-only row (no legacy columns) without a spec object stops it on its own.
	for _, spec := range []string{`NULL`, `'null'`} {
		if _, err := db.pool.Exec(ctx, `UPDATE server_versions SET spec = `+spec+`, route_path = NULL, target = NULL, upstream_url = NULL, tools = NULL WHERE name = 'old'`); err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "1 row(s) have no spec object") {
			t.Fatalf("registry-only spec %s: want the migration to stop, got %v", spec, err)
		}
	}
	if _, err := db.pool.Exec(ctx, `UPDATE server_versions SET spec = NULL, route_path = '/mcp/t/old', target = 'dev-gcp:t:old', upstream_url = 'http://old.t', tools = ARRAY['a'] WHERE name = 'old'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "1 row(s) have no spec object") {
		t.Fatalf("want the migration to stop on a version without spec, got %v", err)
	}
	var path string
	if err := db.pool.QueryRow(ctx, `SELECT route_path FROM server_versions WHERE name = 'old'`).Scan(&path); err != nil || path != "/mcp/t/old" {
		t.Fatalf("the legacy route must survive a stopped migration: %q %v", path, err)
	}
	if _, err := db.pool.Exec(ctx, `DELETE FROM server_versions WHERE name = 'old'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'server_versions'
		AND column_name IN ('route_path', 'target', 'upstream_url', 'enabled', 'tools')`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("legacy columns left: %d %v", left, err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, registry, submitted_by) VALUES ('t', 'new', 2, '{}', 'x')`); err == nil {
		t.Fatal("a version without spec must be refused after the migration")
	}
	again, err := migrationFS.ReadFile("migrations/20261209T2300_drop_legacy_route_columns.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, string(again)); err != nil {
		t.Fatalf("the migration must be rerunnable: %v", err)
	}
}
