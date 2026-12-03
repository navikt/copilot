package api

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/navikt/copilot/fleet-control/internal/model"
)

const testIssuer = "https://login.microsoftonline.com/test-tenant/v2.0"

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

func TestRealPostgresSeedAndSnapshot(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	for range 2 {
		if err := db.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	routes, allowlist := readSeedFiles(t, "prod")
	servers, err := seedServers("prod-gcp", routes, allowlist)
	if err != nil {
		t.Fatal(err)
	}
	if seeded, seedErr := db.Seed(ctx, servers, "test"); seedErr != nil || !seeded {
		t.Fatalf("first seed: %v %v", seeded, seedErr)
	}
	if seeded, seedErr := db.Seed(ctx, servers[:1], "test"); seedErr != nil || seeded {
		t.Fatalf("second seed must be a no-op: %v %v", seeded, seedErr)
	}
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
	for _, kind := range []string{"routes", "registry"} {
		a, aErr := srv.resolve(ctx, kind)
		if aErr != nil || a.Generation != 1 {
			t.Fatalf("%s: %v %+v", kind, aErr, a)
		}
		b, bErr := srv.resolve(ctx, kind)
		if bErr != nil || b.Generation != 1 || b.ETag != a.ETag {
			t.Errorf("%s rebuilt from the database must keep its generation: %+v", kind, b)
		}
	}

	if _, err = db.pool.Exec(ctx, "UPDATE servers SET status = 'revoked' WHERE name = 'dolly'"); err != nil {
		t.Fatal(err)
	}
	next, err := srv.resolve(ctx, "routes")
	if err != nil || next.Generation != 2 {
		t.Errorf("revoke must publish generation 2: %v %+v", err, next)
	}

	// A running instance does not read the seed files again.
	t.Setenv("SEED_ROUTES_FILE", "/nonexistent/routes.yaml")
	t.Setenv("SEED_ALLOWLIST_FILE", "/nonexistent/allowlist.json")
	if err = seedFromEnv(ctx, db, "prod-gcp"); err != nil {
		t.Errorf("seed with a populated database must not read the files: %v", err)
	}

	// Concurrent publishes are serialised: each gets its own generation.
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := range 10 {
		wg.Go(func() {
			_, pubErr := db.Publish(ctx, "registry", func(kind string, servers []model.Server, prev *model.Snapshot) (*model.Snapshot, error) {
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
	if latest, _ := db.LatestSnapshot(ctx, "registry"); latest == nil || latest.Generation != 11 {
		t.Errorf("want generation 11 after 10 publishes, got %+v", latest)
	}

	for _, stmt := range []string{"UPDATE audit_events SET actor = 'x'", "DELETE FROM audit_events", "TRUNCATE audit_events"} {
		if _, err = db.pool.Exec(ctx, stmt); err == nil {
			t.Errorf("audit_events must be append-only: %s succeeded", stmt)
		}
	}
}

// TestRealPostgresImportMissing covers a database seeded before catalogue
// entries were imported: the missing entries arrive, existing servers stay
// as they are, and a second run changes nothing.
func TestRealPostgresImportMissing(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	routes, allowlist := readSeedFiles(t, "prod")
	servers, err := seedServers("prod-gcp", routes, allowlist)
	if err != nil {
		t.Fatal(err)
	}
	// One routed server stays out of the database: the import must not add it.
	var routed []model.Server
	heldOut := ""
	registryOnly := 0
	for _, s := range servers {
		switch {
		case s.Route == nil:
			registryOnly++
		case heldOut == "" && s.Name != "dolly":
			heldOut = s.Key()
		default:
			routed = append(routed, s)
		}
	}
	if heldOut == "" {
		t.Fatal("prod seed files need a second routed server for this test")
	}
	if seeded, seedErr := db.Seed(ctx, routed, "test"); seedErr != nil || !seeded {
		t.Fatalf("seed: %v %v", seeded, seedErr)
	}
	// A team edit and a revoke must survive the import.
	if _, err = db.pool.Exec(ctx, `UPDATE server_versions SET registry = jsonb_set(registry, '{description}', '"team edit"') WHERE name = 'dolly'`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.pool.Exec(ctx, `INSERT INTO servers (namespace, name, registry_name, published_version, status) VALUES ('copilot', 'figma-mcp', NULL, 1, 'revoked')`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, registry, submitted_by) VALUES ('copilot', 'figma-mcp', 1, '{"name":"com.figma/figma-mcp"}', 'team')`); err != nil {
		t.Fatal(err)
	}

	// A team owns svelte's registry name, in other case, under another key.
	if _, err = db.pool.Exec(ctx, `INSERT INTO servers (namespace, name, registry_name, published_version, status) VALUES ('otherteam', 'svelte', 'DEV.SVELTE/svelte-mcp', 1, 'published')`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, registry, submitted_by) VALUES ('otherteam', 'svelte', 1, '{"name":"DEV.SVELTE/svelte-mcp","description":"team edit"}', 'team')`); err != nil {
		t.Fatal(err)
	}

	imported, err := db.ImportMissing(ctx, servers, "test")
	if err != nil {
		t.Fatal(err)
	}
	if want := registryOnly - 2; len(imported) != want {
		t.Errorf("imported %d entries, want %d: %v", len(imported), want, imported)
	}
	if slices.Contains(imported, "com.figma/figma-mcp") {
		t.Error("a revoked server must not be imported again")
	}
	if again, againErr := db.ImportMissing(ctx, servers, "test"); againErr != nil || len(again) != 0 {
		t.Errorf("second import must be a no-op: %v %v", again, againErr)
	}

	got, err := db.Servers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, s := range got {
		if s.Key() == heldOut {
			t.Errorf("import must never add a routed server: %s", heldOut)
		}
		if s.Key() == "copilot/svelte-mcp" {
			t.Error("import must skip a registry name another server holds in any case")
		}
		if s.Key() == "otherteam/svelte" && !strings.Contains(string(s.Registry), "team edit") {
			t.Error("import must not touch the team's svelte entry")
		}
		names[s.RegistryName] = true
		if s.Name == "dolly" && !strings.Contains(string(s.Registry), "team edit") {
			t.Error("import must not overwrite a team-edited server")
		}
		if s.Name == "figma-mcp" && s.Status != "revoked" {
			t.Error("import must not touch a revoked server")
		}
	}
	for _, s := range servers {
		if s.RegistryName != "" && s.Route == nil && s.Name != "figma-mcp" && s.Name != "svelte-mcp" && !names[s.RegistryName] {
			t.Errorf("%s missing after import", s.RegistryName)
		}
	}
}
