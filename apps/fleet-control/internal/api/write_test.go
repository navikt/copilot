package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/model"
)

const adminID = "44444444-4444-4444-4444-444444444444"

var testTeams = staticTeams{"team-a": {"A111111", "A222222"}, "team-b": {"B111111"}}

func userTok(ident string) string { return "user:" + adminID + ":" + ident }

func do(t *testing.T, h http.Handler, method, path, tok, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const routeDraft = `{"route":{"target":"dev-gcp:team-a:svc","upstream_url":"http://svc.team-a/mcp","tools":["search"]}}`

// draftBody is the test shorthand for a server: a gateway route and a registry entry.
type draftBody struct {
	Registry json.RawMessage `json:"registry"`
	Route    *model.Route    `json:"route"`
}

func validateBody(t *testing.T, body string) error {
	t.Helper()
	var d draftBody
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	_, err := validateServer("dev-gcp", "team-a", "svc", d.Route, d.Registry)
	return err
}

func TestValidateServerRejectsHostileInput(t *testing.T) {
	gw := `{"name":"io.github.navikt/svc","description":"d","version":"1","remotes":[{"type":"streamable-http","url":"https://fleet-gateway.{{domain_internal}}/mcp/team-a/svc"}]}`
	ok := map[string]string{
		"route":            routeDraft,
		"registry only":    `{"registry":{"name":"io.github.navikt/svc","description":"d","version":"1"}}`,
		"registry tags":    `{"registry":{"name":"io.github.navikt/svc","description":"d","version":"1","title":"T","tags":["a-b","c"],"remotes":[{"url":"https://fleet-gateway.{{domain_internal}}/mcp/team-a/svc"}]},` + routeDraft[1:],
		"route + registry": `{"registry":` + gw + `,` + routeDraft[1:],
	}
	for name, body := range ok {
		if err := validateBody(t, body); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := map[string]string{
		"empty":                   `{}`,
		"target in other ns":      `{"route":{"target":"dev-gcp:team-b:svc","upstream_url":"http://svc.team-a/mcp","tools":["search"]}}`,
		"upstream in other ns":    `{"route":{"target":"dev-gcp:team-a:svc","upstream_url":"http://svc.team-b/mcp","tools":["search"]}}`,
		"upstream external":       `{"route":{"target":"dev-gcp:team-a:svc","upstream_url":"https://evil.example.com/mcp","tools":["search"]}}`,
		"upstream ip":             `{"route":{"target":"dev-gcp:team-a:svc","upstream_url":"http://169.254.169.254/","tools":["search"]}}`,
		"target other cluster":    `{"route":{"target":"prod-gcp:team-a:svc","upstream_url":"http://svc.team-a/mcp","tools":["search"]}}`,
		"registry no desc":        `{"registry":{"name":"io.github.navikt/svc","version":"1"}}`,
		"registry no version":     `{"registry":{"name":"io.github.navikt/svc","description":"d"}}`,
		"registry num version":    `{"registry":{"name":"io.github.navikt/svc","description":"d","version":1}}`,
		"registry long desc":      `{"registry":{"name":"io.github.navikt/svc","version":"1","description":"` + strings.Repeat("x", 101) + `"}}`,
		"upstream ingress":        `{"route":{"target":"dev-gcp:team-a:svc","upstream_url":"https://collector.intern.dev.nav.no/mcp","tools":["search"]}}`,
		"upstream other app":      `{"route":{"target":"dev-gcp:team-a:svc","upstream_url":"http://other.team-a/mcp","tools":["search"]}}`,
		"upstream query":          `{"route":{"target":"dev-gcp:team-a:svc","upstream_url":"http://svc.team-a/mcp?x=1","tools":["search"]}}`,
		"upstream fragment":       `{"route":{"target":"dev-gcp:team-a:svc","upstream_url":"http://svc.team-a/mcp#x","tools":["search"]}}`,
		"bad tool":                `{"route":{"target":"dev-gcp:team-a:svc","upstream_url":"http://svc.team-a/mcp","tools":["a b"]}}`,
		"no tools":                `{"route":{"target":"dev-gcp:team-a:svc","upstream_url":"http://svc.team-a/mcp","tools":[]}}`,
		"registry elsewhere":      `{"registry":{"name":"io.github.navikt/svc","description":"d","version":"1","remotes":[{"url":"https://fleet-gateway.{{domain_internal}}/mcp/team-b/svc"}]},` + routeDraft[1:],
		"gateway without route":   `{"registry":` + gw + `}`,
		"route without gateway":   `{"registry":{"name":"io.github.navikt/svc","description":"d","version":"1"},` + routeDraft[1:],
		"registry bad tag":        `{"registry":{"name":"io.github.navikt/svc","description":"d","version":"1","tags":["Bad Tag"],"remotes":[{"url":"https://fleet-gateway.{{domain_internal}}/mcp/team-a/svc"}]},` + routeDraft[1:],
		"registry dup tag":        `{"registry":{"name":"io.github.navikt/svc","description":"d","version":"1","tags":["a","a"],"remotes":[{"url":"https://fleet-gateway.{{domain_internal}}/mcp/team-a/svc"}]},` + routeDraft[1:],
		"registry long title":     `{"registry":{"name":"io.github.navikt/svc","description":"d","version":"1","title":"` + strings.Repeat("x", 101) + `","remotes":[{"url":"https://fleet-gateway.{{domain_internal}}/mcp/team-a/svc"}]},` + routeDraft[1:],
		"registry repo no source": `{"registry":{"name":"io.github.navikt/svc","description":"d","version":"1","repository":{"url":"https://github.com/a/b"},"remotes":[{"url":"https://fleet-gateway.{{domain_internal}}/mcp/team-a/svc"}]},` + routeDraft[1:],
		"registry bad url":        `{"registry":{"name":"io.github.navikt/svc","description":"d","version":"1","websiteUrl":"http://x.example.com"},` + routeDraft[1:],
	}
	for name, body := range bad {
		if err := validateBody(t, body); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestValidateServerRegistryURLs(t *testing.T) {
	cases := []struct {
		name, field, url, wantErr string
	}{
		{"internal remote", "remotes", "https://c.intern.nav.no/mcp", "is internal"},
		{"http remote", "remotes", "http://c.example.com/mcp", "must be https"},
		{"userinfo", "remotes", "https://u:p@c.example.com/mcp", "userinfo is not allowed"},
		{"other port", "remotes", "https://c.example.com:8443/mcp", "must be https on port 443"},
		{"punycode", "websiteUrl", "https://xn--nv-fia.no", "must be an ASCII DNS name"},
		{"ip literal", "remotes", "https://10.0.0.1/mcp", "must be an ASCII DNS name"},
		{"other template", "remotes", "https://c.{{domain_external}}/mcp", "without templates"},
		{"bad gateway path", "remotes", "https://fleet-gateway.{{domain_internal}}/mcp/x", "gateway remote"},
		{"trailing dot", "remotes", "https://c.intern.nav.no./mcp", "is internal"},
		{"uppercase intern", "remotes", "https://C.INTERN.NAV.NO/mcp", "is internal"},
		{"short ip", "remotes", "https://127.1/mcp", "must be an ASCII DNS name"},
		{"hex ip", "remotes", "https://0x7f.1/mcp", "must be an ASCII DNS name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value := `"` + tc.url + `"`
			if tc.field == "remotes" {
				value = `[{"type":"streamable-http","url":` + value + `}]`
			}
			if err := validateBody(t, `{"registry":{"name":"io.github.navikt/svc","description":"d","version":"1","`+tc.field+`":`+value+`}}`); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("want error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

type failingTeams struct{}

func (failingTeams) Teams(context.Context, string) ([]string, error) {
	return nil, errors.New("teams API down")
}

func (failingTeams) IsMember(context.Context, string, string) (bool, error) {
	return false, errors.New("teams API down")
}

func TestHTTPServerBoundsBodyReads(t *testing.T) {
	if s := newHTTPServer("0", http.NotFoundHandler()); s.ReadTimeout <= 0 || s.ReadHeaderTimeout <= 0 {
		t.Errorf("read timeouts must be set: %v %v", s.ReadTimeout, s.ReadHeaderTimeout)
	}
}

// The size check runs inside approval and rollback, and the routes snapshot
// lock stops two approvals of different servers that each fit alone from
// passing the limit together (#2687).
func TestRealPostgresRoutesSizeLimit(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	publishRoutes(t, e.db, "dolly", "onboarding")
	srv := e.srv
	a, b := person("A111111"), person("P999999")
	base := nsBase + "team-a/mcpservers/"
	// draft submits name and returns the approval body for its pending generation.
	draft := func(name string, tools ...string) string {
		code, out := e.do("GET", base+name, a, "")
		var m MCPServer
		if code == 404 {
			m = decodeServer(t, e.want(201, "POST", nsBase+"team-a/mcpservers", a, serverJSON("team-a", name, "", tools...)))
		} else {
			cur := decodeServer(t, out)
			m = decodeServer(t, e.want(200, "PUT", base+name, a, serverJSON("team-a", name, cur.Metadata.ResourceVersion, tools...)))
		}
		return approval(int(m.Metadata.Generation), m.Status.Pending.ContentHash)
	}
	approve := func(name, body string) int {
		code, _ := e.do("POST", base+name+"/approval", b, body)
		return code
	}
	audits := func() (n int) {
		_ = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events`).Scan(&n)
		return n
	}
	snap, err := srv.resolve(ctx, "routes")
	if err != nil {
		t.Fatal(err)
	}
	old := maxRoutesSnapshotBytes
	t.Cleanup(func() { maxRoutesSnapshotBytes = old })

	// Too big alone: refused, nothing published or audited.
	maxRoutesSnapshotBytes = len(snap.Items)
	big := draft("big", "search")
	before := audits()
	if code := approve("big", big); code != 409 {
		t.Errorf("oversized approve: %d, want 409", code)
	}
	if got := audits(); got != before {
		t.Errorf("refused approve wrote %d audit events", got-before)
	}
	if s, _ := srv.resolve(ctx, "routes"); strings.Contains(string(s.Items), "team-a") {
		t.Error("refused approve must not publish")
	}

	// Room for one more route, not two: exactly one concurrent approval wins.
	maxRoutesSnapshotBytes = len(snap.Items) + 250
	bodies := map[string]string{"s1": draft("s1", "search"), "s2": draft("s2", "search")}
	routesFitPause = func() { time.Sleep(100 * time.Millisecond) }
	t.Cleanup(func() { routesFitPause = nil })
	codes := make(chan int, 2)
	for name, body := range bodies {
		go func() { codes <- approve(name, body) }()
	}
	if c1, c2 := <-codes, <-codes; c1+c2 != 200+409 {
		t.Errorf("concurrent approvals: %d and %d, want one 200 and one 409", c1, c2)
	}

	routesFitPause = nil

	// Rollback runs the same check.
	winner := "s1"
	if s, _ := srv.resolve(ctx, "routes"); !strings.Contains(string(s.Items), "/mcp/team-a/s1") {
		winner = "s2"
	}
	maxRoutesSnapshotBytes = old
	if code := approve(winner, draft(winner, "search", "two")); code != 200 {
		t.Fatalf("second generation: %d", code)
	}
	// Rolling back to a smaller snapshot while over budget is a repair: allowed.
	maxRoutesSnapshotBytes = len(snap.Items)
	before = audits()
	if code, out := e.do("POST", base+winner+"/rollback", a, `{"fromGeneration":2,"reason":"x"}`); code != 200 {
		t.Errorf("shrinking rollback: %d %s, want 200", code, out)
	}
	if got := audits(); got != before+1 {
		t.Errorf("shrinking rollback wrote %d audit events, want 1", got-before)
	}

	// Rolling back to a larger snapshot over the limit is refused, with no audit row.
	maxRoutesSnapshotBytes = old
	if code := approve(winner, draft(winner, "a")); code != 200 {
		t.Fatalf("third generation: %d", code)
	}
	cur, err := srv.resolve(ctx, "routes")
	if err != nil {
		t.Fatal(err)
	}
	maxRoutesSnapshotBytes = len(cur.Items)
	before = audits()
	if code, out := e.do("POST", base+winner+"/rollback", a, `{"fromGeneration":3,"toGeneration":2,"reason":"x"}`); code != 409 {
		t.Errorf("growing rollback: %d %s, want 409", code, out)
	}
	if got := audits(); got != before {
		t.Errorf("refused rollback wrote %d audit events", got-before)
	}
	// Compare ETag and generation, not Items: a repeat resolve reads jsonb back from Postgres, so bytes differ in key order and whitespace.
	if s, err := srv.resolve(ctx, "routes"); err != nil || s.ETag != cur.ETag || s.Generation != cur.Generation {
		t.Errorf("refused rollback changed the published snapshot: err=%v", err)
	}
}

// Every /admin/v1 route is gone (#2895, #3640); writes are under /apis.
func TestLegacyRoutesAreRemoved(t *testing.T) {
	h := newServer().routes(testAuthz(t), adminID, testTeams, nil)
	for _, c := range []struct{ method, path, tok string }{
		{http.MethodPut, "/admin/v1/servers/team-a/svc/draft", userTok("A111111")},
		{http.MethodPost, "/admin/v1/servers/team-a/svc/approve", userTok("A111111")},
		{http.MethodPost, "/admin/v1/servers/team-a/svc/revoke", userTok("A111111")},
		{http.MethodPost, "/admin/v1/servers/team-a/svc/rollback", userTok("A111111")},
		{http.MethodGet, "/admin/v1/servers/team-a/svc", userTok("A111111")},
		{http.MethodGet, "/admin/v1/servers", userTok("A111111")},
		{http.MethodGet, "/admin/v1/servers/team-a/svc/audit", userTok("A111111")},
		{http.MethodGet, "/admin/v1/me", userTok("A111111")},
		{http.MethodPost, "/admin/v1/jobs/team-a", userTok("A111111")},
		{http.MethodPost, "/admin/v1/jobs/team-a/1/cancel", userTok("A111111")},
		{http.MethodPost, "/admin/v1/jobs/team-a/1/kill", userTok("A111111")},
		{http.MethodPost, "/admin/v1/agents", userTok("A111111")},
		{http.MethodGet, "/admin/v1/agents/a/b", userTok("A111111")},
		{http.MethodGet, "/admin/v1/agents/pending-approval", userTok("A111111")},
		{http.MethodPut, "/admin/v1/jobs/team-a/kill-switch", userTok("A111111")},
		{http.MethodPut, "/admin/v1/jobs/team-b/kill-switch", groupTok(adminID, "B111111", operatorGroupID)},
		{http.MethodGet, "/internal/v1/servers", registryID},
		{http.MethodGet, "/internal/v1/routes", gatewayID},
		{http.MethodGet, "/internal/v1/agents", gatewayID},
	} {
		if rec := do(t, h, c.method, c.path, c.tok, "{}"); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: got %d, want 404 or 405", c.method, c.path, rec.Code)
		}
	}
}
