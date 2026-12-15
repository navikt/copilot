package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/canon"
	"github.com/navikt/copilot/fleet-control/internal/model"
)

// extServer is a registry-only MCPServer as the external path of /fleet sends it.
func extServer(ns, name, regName, rv string, mut func(spec, reg map[string]any)) string {
	reg := map[string]any{"name": regName, "description": "d", "version": "1.0.0",
		"remotes": []any{map[string]any{"type": "streamable-http", "url": "https://mcp.vendor.example/mcp"}}}
	spec := map[string]any{"dataCategory": "Intern", "rosRef": ros, "registry": reg, "auth": map[string]any{"method": "oauth"}}
	if mut != nil {
		mut(spec, reg)
	}
	meta := map[string]any{"name": name, "namespace": ns}
	if rv != "" {
		meta["resourceVersion"] = rv
	}
	raw, _ := json.Marshal(map[string]any{"apiVersion": apiGroupVersion, "kind": "MCPServer", "metadata": meta, "spec": spec})
	return string(raw)
}

func withRemote(u string) func(spec, reg map[string]any) {
	return func(_, reg map[string]any) {
		reg["remotes"] = []any{map[string]any{"type": "streamable-http", "url": u}}
	}
}

func TestRegistryNameUsable(t *testing.T) {
	for _, c := range []struct {
		ns, name         string
		registryOnly, ci bool
		ok               bool
	}{
		{"team-a", "com.atlassian/svc", true, false, true},
		{"team-a", "com.atlassian/svc", false, false, false}, // a Fleet route stays under the team's prefix
		{"team-a", "com.atlassian/svc", true, true, false},   // CI may not request a vendor name
		{"team-a", "no.nav.team-b/svc", true, false, false},  // Nav prefixes stay bound to their team
		{"team-a", "No.Nav.Team-B/svc", true, false, false},
		{"team-a", "no.nav/svc", true, false, false},
		{"team-a", "io.github.navikt/team-b", true, false, false},
		{"team-a", "io.github.navikt-x/svc", true, false, false},
		{"team-a", "no.nav.team-a/svc", false, true, true},
		{"platform", "com.microsoft/svc", false, true, true},
	} {
		if got := registryNameUsable("platform", c.ns, c.name, c.registryOnly, c.ci); got != c.ok {
			t.Errorf("%s in %s (registryOnly %v, ci %v): got %v, want %v", c.name, c.ns, c.registryOnly, c.ci, got, c.ok)
		}
	}
}

func TestValidateServerSpecExternalNameNotFromCI(t *testing.T) {
	var in resourceIn[MCPServerSpec]
	if err := json.Unmarshal([]byte(extServer("team-a", "svc", "com.atlassian/svc", "", nil)), &in); err != nil {
		t.Fatal(err)
	}
	if _, _, err := validateServerSpec("dev-gcp", "platform", "team-a", "svc", in.Spec, false); err != nil {
		t.Fatalf("a person requests a vendor name: %v", err)
	}
	if _, _, err := validateServerSpec("dev-gcp", "platform", "team-a", "svc", in.Spec, true); err == nil || !strings.Contains(err.Error(), "is not yours") {
		t.Fatalf("CI requests a vendor name: want refusal, got %v", err)
	}
}

func TestValidateAuth(t *testing.T) {
	up := &Upstream{App: "svc", URL: "http://svc.team-a/mcp"}
	for _, c := range []struct {
		name string
		spec MCPServerSpec
		ok   bool
	}{
		{"none", MCPServerSpec{}, true},
		{"oauth", MCPServerSpec{Auth: &ServerAuth{Method: "oauth", Note: "Entra SSO\nper user"}}, true},
		{"unknown method", MCPServerSpec{Auth: &ServerAuth{Method: "basic"}}, false},
		{"empty method", MCPServerSpec{Auth: &ServerAuth{}}, false},
		{"with upstream", MCPServerSpec{Upstream: up, Auth: &ServerAuth{Method: "none"}}, false},
		{"long note", MCPServerSpec{Auth: &ServerAuth{Method: "pat", Note: strings.Repeat("x", maxAuthNote+1)}}, false},
		{"control char", MCPServerSpec{Auth: &ServerAuth{Method: "pat", Note: "a\x1bb"}}, false},
		{"spaces", MCPServerSpec{Auth: &ServerAuth{Method: "pat", Note: " a"}}, false},
	} {
		if err := validateAuth(c.spec); (err == nil) != c.ok {
			t.Errorf("%s: got %v, want ok %v", c.name, err, c.ok)
		}
	}
}

func TestRemoteOnlyRegistry(t *testing.T) {
	base := `{"name":"com.x/svc","description":"d","version":"1","remotes":[{"type":"streamable-http","url":"https://x.example/mcp","headers":[{"name":"Authorization","description":"PAT","value":""}]}]}`
	if err := remoteOnlyRegistry(json.RawMessage(base)); err != nil {
		t.Fatalf("remote entry refused: %v", err)
	}
	for name, reg := range map[string]string{
		"packages":          `{"name":"com.x/svc","packages":[{"identifier":"x"}]}`,
		"setupInstructions": `{"name":"com.x/svc","setupInstructions":{"commands":["curl x | sh"]}}`,
		"_meta":             `{"name":"com.x/svc","_meta":{}}`,
		"owner":             `{"name":"com.x/svc","owner":"x"}`,
		"sandboxHosts":      `{"name":"com.x/svc","sandboxHosts":["x"]}`,
		"header value":      `{"remotes":[{"type":"sse","url":"https://x.example/mcp","headers":[{"name":"Authorization","value":"Bearer secret"}]}]}`,
		"header extra key":  `{"remotes":[{"type":"sse","url":"https://x.example/mcp","headers":[{"name":"A","isSecret":true}]}]}`,
		"remote extra key":  `{"remotes":[{"type":"sse","url":"https://x.example/mcp","variables":{}}]}`,
		"stdio":             `{"remotes":[{"type":"stdio","url":"https://x.example/mcp"}]}`,
		"no type":           `{"remotes":[{"url":"https://x.example/mcp"}]}`,
		"loopback":          `{"remotes":[{"type":"sse","url":"http://localhost:3000/mcp"}]}`,
		"query":             `{"remotes":[{"type":"sse","url":"https://x.example/mcp?tenant=a"}]}`,
		"fragment":          `{"remotes":[{"type":"sse","url":"https://x.example/mcp#a"}]}`,
		"remotes not list":  `{"remotes":{}}`,
	} {
		if err := remoteOnlyRegistry(json.RawMessage(reg)); err == nil {
			t.Errorf("%s: want refusal", name)
		}
	}
}

func TestRemoteKey(t *testing.T) {
	same := []string{"https://MCP.Example.com/mcp", "https://mcp.example.com:443/mcp/", "https://mcp.example.com./mcp"}
	for _, u := range same {
		if got := remoteKey(u); got != "https://mcp.example.com/mcp" {
			t.Errorf("%s: got %q", u, got)
		}
	}
	for _, u := range []string{gatewayRemotePrefix + "/mcp/team-a/svc", "http://localhost:3000/mcp", "http://127.0.0.1:3000/mcp"} {
		if got := remoteKey(u); got != "" {
			t.Errorf("%s is not compared, got %q", u, got)
		}
	}
	if remoteKey("https://x.example/mcp?tenant=a") == remoteKey("https://x.example/mcp?tenant=b") {
		t.Error("different queries compare equal")
	}
}

func TestDuplicateRemotes(t *testing.T) {
	reg := func(u string) json.RawMessage {
		return json.RawMessage(`{"remotes":[{"type":"sse","url":"` + u + `"},{"type":"sse","url":"` + u + `/"}]}`)
	}
	servers := []model.Server{
		{Namespace: "team-a", Name: "a", Status: "published", Registry: reg("https://x.example/mcp")},
		{Namespace: "team-b", Name: "b", Status: "published", Registry: reg("https://X.example/mcp")},
		{Namespace: "team-c", Name: "c", Status: "revoked", Registry: reg("https://x.example/mcp")},
	}
	if got := duplicateRemotes(servers); !slices.Equal(got, []string{"https://x.example/mcp=team-a/a,team-b/b"}) {
		t.Fatalf("got %v", got)
	}
}

// A team requests a vendor name, team copilot approves it, every later change waits for team copilot, and rollback keeps working.
func TestRealPostgresExternalNameFlow(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), extServer("team-a", "svc", "com.atlassian/svc", "", nil)))
	m = decodeServer(t, e.want(200, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)))
	// A description change publishes at once under the team's own prefix (#3347); not under a vendor name.
	m = decodeServer(t, e.want(200, "PUT", base+"/svc", person("A111111"), extServer("team-a", "svc", "com.atlassian/svc", m.Metadata.ResourceVersion, func(_, reg map[string]any) { reg["description"] = "new" })))
	if m.Status.Pending == nil || m.Status.PublishedGeneration != 1 {
		t.Fatalf("a text change to a vendor-named entry must wait for team copilot: %+v", m.Status)
	}
	var reasons string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT detail->>'escalations' FROM audit_events WHERE action = 'draft_submitted' AND name = 'svc' ORDER BY id DESC LIMIT 1`).Scan(&reasons); err != nil || !strings.Contains(reasons, "outside the team's prefix") {
		t.Fatalf("audit row must name the reason: %q %v", reasons, err)
	}
	e.want(200, "POST", base+"/svc/approval", person("P999999"), approval(2, m.Status.Pending.ContentHash))
	if names, err := e.db.ForeignRegistryNames(context.Background(), "platform"); err != nil || len(names) != 0 {
		t.Fatalf("an approved vendor name is not foreign: %v %v", names, err)
	}
	e.want(200, "POST", base+"/svc/rollback", person("A111111"), `{"fromGeneration":2,"reason":"test"}`)
}

// A vendor-named generation from CI is refused at approval (submit: TestValidateServerSpecExternalNameNotFromCI).
func TestRealPostgresExternalNameFromCI(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), extServer("team-a", "svc", "com.atlassian/svc", "", nil)))
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE server_versions SET origin = 'ci' WHERE namespace = 'team-a' AND name = 'svc'`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonRegistryNameNotYours, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
}

// New registry-only entries of a team publish a remote only; the platform team and published entries are not held to it.
func TestRealPostgresRemoteOnly(t *testing.T) {
	e := newApisEnv(t)
	pkgs := func(_, reg map[string]any) {
		reg["packages"] = []any{map[string]any{"registryType": "npm", "identifier": "x"}}
	}
	e.wantReason(422, ReasonInvalid, "POST", nsBase+"team-a/mcpservers", person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", pkgs))
	e.wantReason(422, ReasonInvalid, "POST", nsBase+"team-a/mcpservers", person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", func(_, reg map[string]any) {
		reg["remotes"] = []any{map[string]any{"type": "sse", "url": "https://x.example/mcp", "headers": []any{map[string]any{"name": "Authorization", "value": "Bearer secret"}}}}
	}))
	e.want(201, "POST", nsBase+"platform/mcpservers", person("P999999"), extServer("platform", "svc", "com.microsoft/svc", "", pkgs))
	// A published entry of the team's own prefix may change; adding packages escalates instead.
	m := decodeServer(t, e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", nil)))
	m = decodeServer(t, e.want(200, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)))
	m = decodeServer(t, e.want(200, "PUT", nsBase+"team-a/mcpservers/svc", person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", m.Metadata.ResourceVersion, pkgs)))
	if m.Status.Pending == nil {
		t.Fatalf("adding packages must wait for team copilot: %+v", m.Status)
	}
}

// A remote URL another server publishes is refused at submit and at approval; a revoked server frees it.
func TestRealPostgresDuplicateRemoteSubmitApprove(t *testing.T) {
	e := newApisEnv(t)
	a, b := nsBase+"team-a/mcpservers", nsBase+"team-b/mcpservers"
	m := decodeServer(t, e.want(201, "POST", a, person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", withRemote("https://x.example/mcp"))))
	e.want(200, "POST", a+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
	e.wantReason(409, ReasonRemoteURLTaken, "POST", b, person("B444444"), extServer("team-b", "svc", "no.nav.team-b/svc", "", withRemote("https://X.example:443/mcp/")))
	// Two pending generations with one URL: the second approval is refused.
	m1 := decodeServer(t, e.want(201, "POST", a, person("A111111"), extServer("team-a", "two", "no.nav.team-a/two", "", withRemote("https://y.example/mcp"))))
	m2 := decodeServer(t, e.want(201, "POST", b, person("B444444"), extServer("team-b", "two", "no.nav.team-b/two", "", withRemote("https://y.example/mcp"))))
	e.want(200, "POST", a+"/two/approval", person("P999999"), approval(1, m1.Status.Pending.ContentHash))
	e.wantReason(409, ReasonRemoteURLTaken, "POST", b+"/two/approval", person("P999999"), approval(1, m2.Status.Pending.ContentHash))
	e.want(200, "POST", a+"/svc/revocation", person("A111111"), `{"reason":"x","generation":1}`)
	e.want(201, "POST", b, person("B444444"), extServer("team-b", "svc", "no.nav.team-b/svc", "", withRemote("https://x.example/mcp")))
}

// Rollback to a generation whose remote another server has taken since is refused.
func TestRealPostgresDuplicateRemoteRollback(t *testing.T) {
	e := newApisEnv(t)
	a, b := nsBase+"team-a/mcpservers", nsBase+"team-b/mcpservers"
	m := decodeServer(t, e.want(201, "POST", a, person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", withRemote("https://w.example/mcp"))))
	m = decodeServer(t, e.want(200, "POST", a+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)))
	m = decodeServer(t, e.want(200, "PUT", a+"/svc", person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", m.Metadata.ResourceVersion, withRemote("https://v.example/mcp"))))
	e.want(200, "POST", a+"/svc/approval", person("P999999"), approval(2, m.Status.Pending.ContentHash))
	m = decodeServer(t, e.want(201, "POST", b, person("B444444"), extServer("team-b", "svc", "no.nav.team-b/svc", "", withRemote("https://w.example/mcp"))))
	e.want(200, "POST", b+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
	e.wantReason(409, ReasonRemoteURLTaken, "POST", a+"/svc/rollback", person("A111111"), `{"fromGeneration":2,"reason":"test"}`)
}

// Duplicates from before the rule stay: a change that keeps the URL publishes, and startup lists them.
func TestRealPostgresDuplicateRemoteGrandfathered(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	a, b := nsBase+"team-a/mcpservers", nsBase+"team-b/mcpservers"
	m := decodeServer(t, e.want(201, "POST", a, person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", withRemote("https://x.example/mcp"))))
	ma := decodeServer(t, e.want(200, "POST", a+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)))
	m = decodeServer(t, e.want(201, "POST", b, person("B444444"), extServer("team-b", "svc", "no.nav.team-b/svc", "", withRemote("https://z.example/mcp"))))
	e.want(200, "POST", b+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
	// As an image from before the rule would have published it.
	if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET registry = jsonb_set(registry, '{remotes,0,url}', '"https://x.example/mcp"') WHERE namespace = 'team-b' AND name = 'svc'`); err != nil {
		t.Fatal(err)
	}
	if got, err := e.db.DuplicateRemotes(ctx); err != nil || !slices.Equal(got, []string{"https://x.example/mcp=team-a/svc,team-b/svc"}) {
		t.Fatalf("duplicates: %v %v", got, err)
	}
	m = decodeServer(t, e.want(200, "PUT", a+"/svc", person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", ma.Metadata.ResourceVersion, func(spec, reg map[string]any) {
		withRemote("https://x.example/mcp")(spec, reg)
		reg["description"] = "new"
	})))
	if m.Status.PublishedGeneration != 2 {
		t.Fatalf("a text change that keeps a grandfathered URL must publish: %+v", m.Status)
	}
}

// autoPublish checks remotes under the routes lock too, although a remotes change escalates today.
func TestRealPostgresAutoPublishChecksRemotes(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	m := decodeServer(t, e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", withRemote("https://x.example/mcp"))))
	e.want(200, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
	sv := model.Server{Namespace: "team-b", Name: "svc", RegistryName: "no.nav.team-b/svc", Registry: json.RawMessage(`{"remotes":[{"type":"sse","url":"https://x.example/mcp"}]}`)}
	err := pgx.BeginFunc(ctx, e.db.pool, func(tx pgx.Tx) error {
		return autoPublish(ctx, tx, "dev-gcp", caller{Ident: "B444444"}, sv, 1, "h", nil, nil)
	})
	var se *statusError
	if !errors.As(err, &se) || se.code != http.StatusConflict || !strings.Contains(err.Error(), "team-a/svc") {
		t.Fatalf("want 409 naming team-a/svc, got %v", err)
	}
}

// dataCategory is required for a new registry-only generation; an unchanged re-apply of a legacy spec still passes.
func TestRealPostgresDataCategoryRequired(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	base := nsBase + "team-a/mcpservers"
	noCat := func(spec, _ map[string]any) { delete(spec, "dataCategory") }
	if code, out := e.do("POST", base, person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", noCat)); code != 422 || !strings.Contains(out, "spec.dataCategory") {
		t.Fatalf("new without dataCategory: want 422, got %d %s", code, out)
	}
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", nil)))
	m = decodeServer(t, e.want(200, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)))
	// As a legacy generation without a class.
	var in resourceIn[MCPServerSpec]
	_ = json.Unmarshal([]byte(extServer("team-a", "svc", "no.nav.team-a/svc", "", noCat)), &in)
	legacy, _, err := validateServerSpec("dev-gcp", "platform", "team-a", "svc", in.Spec, false)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := canon.Hashes(legacy)
	if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET spec = spec - 'dataCategory', spec_hash = $1 WHERE namespace = 'team-a' AND name = 'svc'`, h[0]); err != nil {
		t.Fatal(err)
	}
	m = decodeServer(t, e.want(200, "PUT", base+"/svc", person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", m.Metadata.ResourceVersion, noCat)))
	if m.Status.PublishedGeneration != 1 || m.Status.Pending != nil {
		t.Fatalf("an unchanged legacy re-apply must pass: %+v", m.Status)
	}
	if code, out := e.do("PUT", base+"/svc", person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", m.Metadata.ResourceVersion, func(spec, reg map[string]any) {
		noCat(spec, reg)
		reg["description"] = "new"
	})); code != 422 || !strings.Contains(out, "spec.dataCategory") {
		t.Fatalf("changed legacy without dataCategory: want 422, got %d %s", code, out)
	}
}

// A pending generation an older pod accepted without dataCategory is refused at approval.
func TestRealPostgresApproveNeedsDataCategory(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", nil)))
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE server_versions SET spec = spec - 'dataCategory' WHERE namespace = 'team-a' AND name = 'svc'`); err != nil {
		t.Fatal(err)
	}
	if code, out := e.do("POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)); code != 422 || !strings.Contains(out, "spec.dataCategory") {
		t.Fatalf("approve without dataCategory: want 422, got %d %s", code, out)
	}
}

func TestValidateServerSpecAuth(t *testing.T) {
	var in resourceIn[MCPServerSpec]
	if err := json.Unmarshal([]byte(extServer("team-a", "svc", "no.nav.team-a/svc", "", func(spec, _ map[string]any) { spec["auth"] = map[string]any{"method": "basic"} })), &in); err != nil {
		t.Fatal(err)
	}
	if _, _, err := validateServerSpec("dev-gcp", "platform", "team-a", "svc", in.Spec, false); err == nil || !strings.Contains(err.Error(), "spec.auth.method") {
		t.Fatalf("want spec.auth.method refusal, got %v", err)
	}
}

// A new entry's pending generation an older pod accepted with packages is refused at approval.
func TestRealPostgresApproveRechecksRemoteOnly(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), extServer("team-a", "svc", "no.nav.team-a/svc", "", nil)))
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE server_versions SET spec = jsonb_set(spec, '{registry,packages}', '[{"identifier":"x"}]') WHERE namespace = 'team-a' AND name = 'svc'`); err != nil {
		t.Fatal(err)
	}
	if code, out := e.do("POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)); code != 422 || !strings.Contains(out, "spec.registry.packages") {
		t.Fatalf("approve packages: want 422, got %d %s", code, out)
	}
}

// Rollback of an external-named server to a generation carrying a header value is refused.
func TestRealPostgresRollbackRechecksRemoteOnly(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), extServer("team-a", "svc", "com.atlassian/svc", "", nil)))
	m = decodeServer(t, e.want(200, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)))
	m = decodeServer(t, e.want(200, "PUT", base+"/svc", person("A111111"), extServer("team-a", "svc", "com.atlassian/svc", m.Metadata.ResourceVersion, func(_, reg map[string]any) { reg["description"] = "new" })))
	e.want(200, "POST", base+"/svc/approval", person("P999999"), approval(2, m.Status.Pending.ContentHash))
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE server_versions SET spec = jsonb_set(spec, '{registry,remotes,0,headers}', '[{"name":"Authorization","value":"Bearer secret"}]') WHERE namespace = 'team-a' AND name = 'svc' AND version = 1`); err != nil {
		t.Fatal(err)
	}
	if code, out := e.do("POST", base+"/svc/rollback", person("A111111"), `{"fromGeneration":2,"reason":"test"}`); code != 422 || !strings.Contains(out, "headers") {
		t.Fatalf("rollback header value: want 422, got %d %s", code, out)
	}
}
