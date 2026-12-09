package api

import (
	"context"
	"strings"
	"testing"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

// The route is written and read through spec alone.
func TestRealPostgresRouteFromSpecOnly(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-a", "svc", "A111111", "search")
	servers, err := e.db.Servers(context.Background())
	if err != nil || len(servers) != 1 || servers[0].Route == nil {
		t.Fatalf("servers: %+v %v", servers, err)
	}
	r := servers[0].Route
	if r.Path != "/mcp/team-a/svc" || r.Target != "dev-gcp:team-a:svc" || r.UpstreamURL != "http://svc.team-a/mcp" || !r.Enabled || len(r.Tools) != 1 || r.Tools[0] != "search" {
		t.Fatalf("route from spec: %+v", r)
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

// After the column drop, a published registry-only version (spec without upstream) is
// listed and served, and the route snapshot skips it instead of failing.
func TestRealPostgresRegistryOnlyPublishedAfterDrop(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-a", "svc", "A111111", "search")
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), roJSON("ro", "no.nav.team-a/ro", ros, "https://a.example/mcp")))
	e.want(200, "POST", base+"/ro/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
	var noUpstream int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM server_versions v JOIN servers s USING (namespace, name)
		WHERE s.status = 'published' AND v.name = 'ro' AND v.spec->'upstream' IS NULL`).Scan(&noUpstream); err != nil || noUpstream == 0 {
		t.Fatalf("want a published version without spec.upstream: %d %v", noUpstream, err)
	}
	servers, err := e.db.Servers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range servers {
		if s.Name == "ro" {
			found = true
			if s.Route != nil {
				t.Fatalf("registry-only server got a route: %+v", s.Route)
			}
		}
	}
	if !found {
		t.Fatalf("registry-only server missing from Servers(): %+v", servers)
	}
	e.want(200, "GET", base, person("A111111"), "")
	e.want(200, "GET", base+"/ro", person("A111111"), "")
	routes, err := e.srv.resolve(context.Background(), "routes")
	if err != nil || !strings.Contains(string(routes.Items), "/mcp/team-a/svc") || strings.Contains(string(routes.Items), "team-a/ro") {
		t.Fatalf("routes snapshot must hold svc and skip ro: %v %s", err, routes.Items)
	}
	if reg, err := e.srv.resolve(context.Background(), "registry"); err != nil || !strings.Contains(string(reg.Items), "no.nav.team-a/ro") {
		t.Fatalf("registry snapshot must hold ro: %v %s", err, reg.Items)
	}
}
