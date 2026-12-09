package api

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

// Legacy PR 2: the route is written and read through spec alone.
func TestRealPostgresRouteFromSpecOnly(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-a", "svc", "A111111", "search")
	var legacy *string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT route_path FROM server_versions WHERE namespace = 'team-a' AND name = 'svc'`).Scan(&legacy); err != nil || legacy != nil {
		t.Fatalf("a new version must leave route_path NULL: %v %v", legacy, err)
	}
	servers, err := e.db.Servers(context.Background())
	if err != nil || len(servers) != 1 || servers[0].Route == nil {
		t.Fatalf("servers: %+v %v", servers, err)
	}
	r := servers[0].Route
	if r.Path != "/mcp/team-a/svc" || r.Target != "dev-gcp:team-a:svc" || r.UpstreamURL != "http://svc.team-a/mcp" || !r.Enabled || len(r.Tools) != 1 || r.Tools[0] != "search" {
		t.Fatalf("route from spec: %+v", r)
	}

	// A published version without spec fails the read, never drops the route silently.
	e.exec(`INSERT INTO servers (namespace, name, published_version, status) VALUES ('team-a', 'old', 1, 'published')`)
	e.exec(`INSERT INTO server_versions (namespace, name, version, registry, submitted_by, published_at) VALUES ('team-a', 'old', 1, '{}', 'seed', now())`)
	if _, err := e.db.Servers(context.Background()); err == nil || !strings.Contains(err.Error(), "has no spec") {
		t.Fatalf("want a clear error for a version without spec, got %v", err)
	}
}

func TestStoreServersNeedsCluster(t *testing.T) {
	if _, err := (&store.Store{}).Servers(context.Background()); err == nil || !strings.Contains(err.Error(), "NAIS_CLUSTER_NAME") {
		t.Fatalf("want refusal without a cluster, got %v", err)
	}
}

func TestRealPostgresVersionNeedsRegistryOrUpstream(t *testing.T) {
	e := newApisEnv(t)
	e.exec(`INSERT INTO servers (namespace, name, status) VALUES ('team-a', 'none', 'draft')`)
	for i, c := range [][2]string{{`NULL`, `'{"allowedTools":[]}'`}, {`NULL`, `NULL`}, {`NULL`, `'{"upstream":null}'`}, {`'null'`, `'{}'`}} {
		if _, err := e.db.pool.Exec(context.Background(), `INSERT INTO server_versions (namespace, name, version, registry, spec, submitted_by) VALUES ('team-a', 'none', $1, `+c[0]+`, `+c[1]+`, 'x')`, i+1); err == nil {
			t.Fatalf("registry %s with spec %s must be refused", c[0], c[1])
		}
	}
}

func TestRealPostgresSpecOnlyMigrationRevokesDisabledRoute(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-a", "svc", "A111111", "search")
	e.exec(`UPDATE server_versions SET enabled = false WHERE namespace = 'team-a' AND name = 'svc'`)
	e.exec(`ALTER TABLE server_versions DROP CONSTRAINT server_versions_registry_or_upstream`)
	sql, err := os.ReadFile("../store/migrations/20261209T1800_spec_only_routes.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(context.Background(), string(sql)); err != nil {
		t.Fatalf("the migration must go through: %v", err)
	}
	var revoked, blocked bool
	var audits int
	var status string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT revoked_at IS NOT NULL, blocked, (SELECT status FROM servers WHERE namespace = 'team-a' AND name = 'svc'),
		(SELECT count(*) FROM audit_events WHERE namespace = 'team-a' AND name = 'svc' AND action = 'revoked' AND detail->>'reason' = 'LegacyDisabledRevoked')
		FROM server_versions WHERE namespace = 'team-a' AND name = 'svc'`).Scan(&revoked, &blocked, &status, &audits); err != nil {
		t.Fatal(err)
	}
	if !revoked || !blocked || status != "revoked" || audits != 1 {
		t.Fatalf("want revoked, blocked, server revoked and one audit row: %v %v %s %d", revoked, blocked, status, audits)
	}
}

func TestRealPostgresUpstreamURLCause(t *testing.T) {
	e := newApisEnv(t)
	body := strings.Replace(serverJSON("team-a", "svc", "", "search"), "http://svc.team-a/mcp", "http://other.team-a/mcp", 1)
	out := e.want(422, "POST", nsBase+"team-a/mcpservers", person("A111111"), body)
	if !strings.Contains(out, `"field":"spec.upstream.url"`) || strings.Contains(out, "route.upstream_url") {
		t.Fatalf("want cause spec.upstream.url, got %s", out)
	}
}

func TestRealPostgresHistoryIgnoresUnkindedRows(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-a", "svc", "A111111", "search")
	get := func() MCPServer {
		return decodeServer(t, e.want(200, "GET", nsBase+"team-a/mcpservers/svc", person("A111111"), ""))
	}
	before := condOfV1(get().Status.Conditions, "Published").LastTransitionTime
	e.exec(`INSERT INTO audit_events (at, actor, action, namespace, name) VALUES (now(), 'seed', 'revoked', 'team-a', 'svc')`)
	out := e.want(200, "GET", nsBase+"team-a/mcpservers/svc/history", person("A111111"), "")
	if strings.Contains(out, `"revoked"`) {
		t.Fatalf("an audit row without resource_kind must not show: %s", out)
	}
	if after := condOfV1(get().Status.Conditions, "Published").LastTransitionTime; !after.Equal(before) {
		t.Fatalf("an audit row without resource_kind must not move the status: %v -> %v", before, after)
	}
}

func TestLockRoutesNeedsCluster(t *testing.T) {
	if _, err := lockRoutes(context.Background(), nil, ""); err == nil || !strings.Contains(err.Error(), "NAIS_CLUSTER_NAME") {
		t.Fatalf("want refusal without a cluster, got %v", err)
	}
}
