package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/model"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

const testIssuer = "https://login.microsoftonline.com/test-tenant/v2.0"

func waitForBlockedBackend(t *testing.T, db *DB, blocker uint32, done <-chan struct{}) uint32 {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var pid uint32
		if err := db.pool.QueryRow(ctx, `SELECT COALESCE(min(pid), 0) FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND $1::bigint = ANY(pg_blocking_pids(pid))`, int64(blocker)).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		if pid != 0 {
			return pid
		}
		select {
		case <-done:
			return 0
		case <-ctx.Done():
			t.Fatal("request never reached the expected PostgreSQL lock")
		case <-ticker.C:
		}
	}
}

// openTestDB connects to TEST_DATABASE_URL on a clean schema. Skips when unset.
func openTestDB(t *testing.T) *DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" && os.Getenv("FLEET_CONTROL_REQUIRE_PG") == "1" {
		t.Fatal("FLEET_CONTROL_REQUIRE_PG=1 needs TEST_DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := OpenDB(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	entraIssuer = testIssuer
	if _, err := db.pool.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	return db
}

// publishRoutes inserts route-only copilot servers as published version 1 and returns them sorted by key.
func publishRoutes(t *testing.T, db *DB, names ...string) []model.Server {
	t.Helper()
	slices.Sort(names)
	out := make([]model.Server, 0, len(names))
	for _, n := range names {
		r := model.Route{Path: "/mcp/copilot/" + n, Target: "prod-gcp:copilot:" + n, UpstreamURL: "http://" + n + ".copilot/", Enabled: true, Tools: []string{"t"}}
		if _, err := db.pool.Exec(t.Context(), `INSERT INTO servers (namespace, name, published_version, status) VALUES ('copilot', $1, 1, 'published')`, n); err != nil {
			t.Fatal(err)
		}
		if _, err := db.pool.Exec(t.Context(), `INSERT INTO server_versions (namespace, name, version, route_path, target, upstream_url, enabled, tools, submitted_by, published_at)
			VALUES ('copilot', $1, 1, $2, $3, $4, true, $5, 'test', now())`, n, r.Path, r.Target, r.UpstreamURL, r.Tools); err != nil {
			t.Fatal(err)
		}
		out = append(out, model.Server{Namespace: "copilot", Name: n, Status: "published", Route: &r})
	}
	return out
}

func TestRealPostgresSnapshot(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	for range 2 {
		if err := db.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	servers := publishRoutes(t, db, "dolly", "kodeverk", "onboarding")
	got, err := db.Servers(ctx)
	if err != nil || len(got) != len(servers) {
		t.Fatalf("servers: %d %v", len(got), err)
	}
	for i, s := range got {
		want := servers[i]
		if s.Key() != want.Key() || s.RegistryName != want.RegistryName || (s.Route == nil) != (want.Route == nil) {
			t.Errorf("round trip %s: got %+v", want.Key(), s)
		}
	}

	srv := newServer()
	srv.store.Store(&storeBox{db})
	a, err := srv.resolve(ctx, "routes")
	if err != nil || a.Generation != 1 {
		t.Fatalf("routes: %v %+v", err, a)
	}
	b, err := srv.resolve(ctx, "routes")
	if err != nil || b.Generation != 1 || b.ETag != a.ETag {
		t.Errorf("routes rebuilt from the database must keep their generation: %v %+v", err, b)
	}
	if _, registryErr := srv.resolve(ctx, "registry"); !errors.Is(registryErr, errEmptySnapshot) {
		t.Errorf("routes alone must leave the registry empty: %v", registryErr)
	}

	if _, err = db.pool.Exec(ctx, "UPDATE servers SET status = 'revoked' WHERE name = 'dolly'"); err != nil {
		t.Fatal(err)
	}
	next, err := srv.resolve(ctx, "routes")
	if err != nil || next.Generation != 2 {
		t.Errorf("revoke must publish generation 2: %v %+v", err, next)
	}

	// Concurrent publishes are serialised: each gets its own generation.
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := range 10 {
		wg.Go(func() {
			_, pubErr := db.Publish(ctx, "routes", func(kind string, servers []model.Server, prev *model.Snapshot) (*model.Snapshot, error) {
				next, buildErr := buildSnapshot(kind, servers, prev)
				if buildErr != nil {
					return nil, buildErr
				}
				return &model.Snapshot{Kind: kind, Generation: prev.Generation + 1, ETag: fmt.Sprint(next.ETag, i), Items: next.Items}, nil
			})
			errs <- pubErr
		})
	}
	wg.Wait()
	close(errs)
	for pubErr := range errs {
		if pubErr != nil {
			t.Errorf("concurrent publish: %v", pubErr)
		}
	}
	if latest, _ := db.LatestSnapshot(ctx, "routes"); latest == nil || latest.Generation != 12 {
		t.Errorf("want generation 12 after 10 publishes, got %+v", latest)
	}

	// Row triggers guard audit_events, so the table needs a row.
	if err = pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		return store.InsertAudit(ctx, tx, store.AuditRow{Actor: "test", ActorKind: "System", Action: "test"})
	}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"UPDATE audit_events SET actor = 'x'", "DELETE FROM audit_events", "TRUNCATE audit_events"} {
		if _, err = db.pool.Exec(ctx, stmt); err == nil {
			t.Errorf("audit_events must be append-only: %s succeeded", stmt)
		}
	}
}
