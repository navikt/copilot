// Package smoke runs fleet-control against Postgres and mock-oauth2-server in
// Docker and calls /apis/fleet.nav.no/v1alpha1 with real
// JWTs, the way my-copilot does in dev (copilot-intern dev-smoke-alternativer.md,
// alternative 5). Opt in with FLEET_SMOKE=1; it needs the docker CLI.
// FLEET_SMOKE_UI=<apps/my-copilot dir> also runs the Playwright /fleet suite against it.
package smoke

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/api"
	"github.com/navikt/copilot/fleet-control/internal/auth"
)

const (
	postgresImage = "postgres:18@sha256:2ea8630df176ad090ec92136dee850397c5af8781e4bcf2e4162593691c61bbc"
	mockImage     = "ghcr.io/navikt/mock-oauth2-server:3.0.1@sha256:4f3660e5f3586b81fe2e0d42d0c9fcd3c8c64268db0d3ade261dadd70d27020b"

	fcID      = "11111111-1111-4111-8111-111111111111" // fleet-control's own client id: aud
	myCopID   = "22222222-2222-4222-8222-222222222222"
	gatewayID = "33333333-3333-4333-8333-333333333333"
	regID     = "44444444-4444-4444-8444-444444444444"
	tenantID  = "55555555-5555-4555-8555-555555555555"
	opGroup   = "66666666-6666-4666-8666-666666666666"
	otherApp  = "77777777-7777-4777-8777-777777777777"
	teamApp   = "88888888-8888-4888-8888-888888888888" // team-a's own app, bound to its profile
	smokeID   = "99999999-9999-4999-8999-999999999999" // fleet-smoke, the dev smoke's app

	apis = "/apis/fleet.nav.no/v1alpha1"
)

// Each persona is a client_id at the mock's token endpoint; the claims are those
// fleet-control reads from a my-copilot OBO token (auth.TokenClaims).
var personas = map[string]map[string]any{
	// Platform team (copilot) and operator group.
	"operator": person("P999999", "operator@nav.no", "aaaaaaaa-0000-4000-8000-000000000001", myCopID, opGroup),
	// Owner of team-a, not in the platform team.
	"owner":    person("A111111", "owner@nav.no", "aaaaaaaa-0000-4000-8000-000000000002", myCopID),
	"member":   person("A222222", "member@nav.no", "aaaaaaaa-0000-4000-8000-000000000003", myCopID),
	"outsider": person("B444444", "outsider@nav.no", "aaaaaaaa-0000-4000-8000-000000000004", myCopID),
	// The same people through team-a's app: Delegated tokens.
	"ownerapp":  person("A111111", "owner@nav.no", "aaaaaaaa-0000-4000-8000-000000000002", teamApp),
	"memberapp": person("A222222", "member@nav.no", "aaaaaaaa-0000-4000-8000-000000000003", teamApp),
	// Right person, wrong client: must be refused.
	"wrongazp": person("A111111", "owner@nav.no", "aaaaaaaa-0000-4000-8000-000000000002", otherApp),
	"gateway":  {"idtyp": "app", "azp": gatewayID, "aud": fcID, "tid": tenantID},
	"smoke":    {"idtyp": "app", "azp": smokeID, "aud": fcID, "tid": tenantID, "oid": "aaaaaaaa-0000-4000-8000-0000000000ff"},
}

func person(ident, email, oid, azp string, groups ...string) map[string]any {
	return map[string]any{"idtyp": "user", "NAVident": ident, "preferred_username": email, "oid": oid,
		"azp": azp, "aud": fcID, "tid": tenantID, "name": "Smoke " + ident, "groups": append([]string{}, groups...)}
}

func TestSmoke(t *testing.T) {
	if os.Getenv("FLEET_SMOKE") != "1" {
		t.Skip("FLEET_SMOKE=1 not set")
	}
	// Taken before t.Setenv, without NAIS_* and AZURE_*: any of them turns off my-copilot's local bypass.
	var cleanEnv []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "NAIS_") && !strings.HasPrefix(kv, "AZURE_") && !strings.HasPrefix(kv, "NODE_ENV=") {
			cleanEnv = append(cleanEnv, kv)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	pgURL := "postgres://postgres:test@" + container(ctx, t, "5432", "-e", "POSTGRES_PASSWORD=test", postgresImage) + "/postgres?sslmode=disable"
	var cbs []map[string]any
	for name, claims := range personas {
		cbs = append(cbs, map[string]any{"requestParam": "client_id", "match": name, "claims": claims})
	}
	cfg, _ := json.Marshal(map[string]any{"tokenCallbacks": []any{map[string]any{"issuerId": "entra", "requestMappings": cbs}}})
	mock := "http://" + container(ctx, t, "8080", "-e", "JSON_CONFIG="+string(cfg), mockImage)
	issuer := mock + "/entra"
	waitFor(ctx, t, issuer+"/.well-known/openid-configuration")

	// Texas stand-in. Texas takes JSON and returns every claim; the mock's RFC 7662
	// endpoint takes a form and returns only the standard ones. The mock checks
	// signature and expiry, then the payload of the token it accepted adds the rest.
	texas := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Token string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, issuer+"/introspect", strings.NewReader(url.Values{"token": {in.Token}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth("texas", "x")
		resp, err := http.DefaultClient.Do(req) //nolint:gosec // local test servers only
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		claims := map[string]any{}
		if err := json.NewDecoder(resp.Body).Decode(&claims); err != nil || resp.StatusCode != http.StatusOK {
			http.Error(w, "introspection failed", http.StatusBadGateway)
			return
		}
		if claims["active"] == true {
			parts := strings.Split(in.Token, ".")
			payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
			_ = json.Unmarshal(payload, &claims)
		}
		_ = json.NewEncoder(w).Encode(claims)
	}))
	t.Cleanup(texas.Close)

	fc := startFleetControl(ctx, t, map[string]string{
		"DB_URL":                            pgURL,
		"NAIS_TOKEN_INTROSPECTION_ENDPOINT": texas.URL,
		"AZURE_APP_CLIENT_ID":               fcID,
		"AZURE_OPENID_CONFIG_ISSUER":        issuer,
		"AZURE_APP_TENANT_ID":               tenantID,
		"MY_COPILOT_CLIENT_ID":              myCopID,
		"FLEET_GATEWAY_CLIENT_ID":           gatewayID,
		"MCP_REGISTRY_CLIENT_ID":            regID,
	})
	tok := map[string]string{}
	for name := range personas {
		tok[name] = token(ctx, t, issuer, name)
	}
	waitForAuth(ctx, t, fc+apis+"/namespaces/team-a/mcpservers", tok["owner"])
	root := client{t: t, ctx: ctx, base: fc + apis}

	t.Run("refuses wrong caller", func(t *testing.T) {
		c := root.with(t)
		c.want(401, "GET", "/whoami", "", "")
		c.want(401, "GET", "/whoami", tok["wrongazp"], "")
		c.want(401, "GET", "/whoami", tok["gateway"], "")
	})

	t.Run("discovery and whoami", func(t *testing.T) {
		c := root.with(t)
		var d struct {
			Kind, GroupVersion string
			Resources          []struct{ Name, Kind string }
		}
		c.decode(c.want(200, "GET", "/", tok["owner"], ""), &d)
		if d.Kind != "APIResourceList" || d.GroupVersion != "fleet.nav.no/v1alpha1" || !hasResource(d.Resources, "mcpservers", "MCPServer") || !hasResource(d.Resources, "agentprofiles", "AgentProfile") {
			t.Errorf("discovery: %+v", d)
		}
		var me struct {
			Teams []string `json:"teams"`
		}
		c.decode(c.want(200, "GET", "/whoami", tok["owner"], ""), &me)
		if len(me.Teams) != 1 || me.Teams[0] != "team-a" {
			t.Errorf("whoami teams = %v, want [team-a]", me.Teams)
		}
	})

	t.Run("server waits for the platform team, profile for nobody", func(t *testing.T) {
		c := root.with(t)
		srv := `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"MCPServer","metadata":{"name":"smoke","namespace":"team-a"},
			"spec":{"dataCategory":"Intern","defaultRisk":"read","upstream":{"app":"svc","url":"http://svc.team-a/mcp"},"allowedTools":["les"]}}`
		resp := c.want(201, "POST", "/namespaces/team-a/mcpservers", tok["owner"], srv)
		c.header(resp, "Fleet-Requires-Approval", "true")
		c.header(resp, "Fleet-Approvals", "Operator")
		var m struct {
			Kind     string
			Metadata struct{ Name, Namespace, ResourceVersion string }
			Status   struct {
				Pending *struct {
					Generation  int
					ContentHash string
				}
			}
		}
		c.decode(resp, &m)
		if m.Kind != "MCPServer" || m.Metadata.Name != "smoke" || m.Metadata.ResourceVersion == "" || m.Status.Pending == nil || m.Status.Pending.ContentHash == "" {
			t.Fatalf("created server: %+v", m)
		}
		approval := fmt.Sprintf(`{"generation":%d,"contentHash":%q}`, m.Status.Pending.Generation, m.Status.Pending.ContentHash)
		// Owner team outside the platform team: 403, never its own approval.
		if a := c.want(403, "POST", "/namespaces/team-a/mcpservers/smoke/approval", tok["owner"], approval); !strings.Contains(a.body, "NotPlatformTeam") {
			t.Errorf("owner approval body: %s", a.body)
		}
		c.want(200, "POST", "/namespaces/team-a/mcpservers/smoke/approval", tok["operator"], approval)

		var list struct {
			Kind  string
			Items []struct{ Metadata struct{ Name string } }
		}
		c.decode(c.want(200, "GET", "/namespaces/team-a/mcpservers", tok["owner"], ""), &list)
		if list.Kind != "MCPServerList" || len(list.Items) != 1 || list.Items[0].Metadata.Name != "smoke" {
			t.Errorf("list: %+v", list)
		}
		c.want(200, "GET", "/namespaces/team-a/mcpservers/smoke", tok["owner"], "")

		// F180: a profile on the team's own server publishes at once, no Team approval.
		prof := `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"AgentProfile","metadata":{"name":"smoke","namespace":"team-a"},
			"spec":{"principal":"Delegated","grants":[{"serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"team-a","name":"smoke"},"allowedTools":["les"],"maxRisk":"Read"}],
			"quota":{"maxInFlight":4,"requestsPerMinute":30,"dailyCallsPerUser":200,"dailyCalls":2000},"dpia":{"owner":"team-a","reference":"PVK"}}}`
		resp = c.want(201, "POST", "/namespaces/team-a/agentprofiles", tok["owner"], prof)
		c.header(resp, "Fleet-Requires-Approval", "false")
		c.header(resp, "Fleet-Approvals", "")
	})

	t.Run("platform team never approves its own submission", func(t *testing.T) {
		c := root.with(t)
		srv := `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"MCPServer","metadata":{"name":"egen","namespace":"copilot"},
			"spec":{"dataCategory":"Intern","defaultRisk":"read","upstream":{"app":"svc","url":"http://svc.copilot/mcp"},"allowedTools":["les"]}}`
		var m struct {
			Status struct {
				Pending struct {
					Generation  int
					ContentHash string
				}
			}
		}
		c.decode(c.want(201, "POST", "/namespaces/copilot/mcpservers", tok["operator"], srv), &m)
		body := c.want(403, "POST", "/namespaces/copilot/mcpservers/egen/approval", tok["operator"],
			fmt.Sprintf(`{"generation":%d,"contentHash":%q}`, m.Status.Pending.Generation, m.Status.Pending.ContentHash))
		if !strings.Contains(body.body, "SelfApproval") {
			t.Errorf("self-approval body: %s", body.body)
		}
	})

	t.Run("pause scope ci", func(t *testing.T) {
		c := root.with(t)
		// No operator group: 403.
		c.want(403, "POST", "/killswitches/ci/engage", tok["owner"], `{"reason":"smoke"}`)
		var ks struct {
			Kind   string
			Status struct {
				Engaged bool
				Reason  string
			}
		}
		c.decode(c.want(200, "POST", "/killswitches/ci/engage", tok["operator"], `{"reason":"smoke"}`), &ks)
		if ks.Kind != "KillSwitch" || !ks.Status.Engaged || ks.Status.Reason != "smoke" {
			t.Errorf("engage: %+v", ks)
		}
		var list struct {
			Items []struct{ Metadata struct{ Name string } }
		}
		c.decode(c.want(200, "GET", "/killswitches", tok["operator"], ""), &list)
		if len(list.Items) != 1 || list.Items[0].Metadata.Name != "ci" {
			t.Errorf("engaged switches: %+v", list)
		}
		c.decode(c.want(200, "POST", "/killswitches/ci/release", tok["operator"], `{"reason":"smoke done"}`), &ks)
		if ks.Status.Engaged {
			t.Errorf("release: still engaged")
		}
	})

	db, err := pgx.Connect(ctx, pgURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	t.Run("dev smoke flow", func(t *testing.T) { devFlow(root.with(t), tok["smoke"], "ci") })
	t.Run("agent sessions", func(t *testing.T) { sessions(t, root.with(t), db, tok) })
	t.Run("idempotency", func(t *testing.T) { idempotency(root.with(t), tok) })
	t.Run("consumer access level", func(t *testing.T) { consumerAccess(root.with(t), tok) })

	if dir := os.Getenv("FLEET_SMOKE_UI"); dir != "" {
		t.Run("my-copilot /fleet", func(t *testing.T) { playwright(ctx, t, cleanEnv, dir, fc, tok["operator"]) })
	}
}

// playwright runs my-copilot's /fleet suite with FLEET_CONTROL_URL at a proxy
// that adds the token my-copilot would have exchanged; my-copilot itself runs
// with its existing local-dev bypass (isLocalDev, isMockUser).
func playwright(ctx context.Context, t *testing.T, env []string, dir, fc, tok string) {
	target, _ := url.Parse(fc)
	proxy := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Header.Set("Authorization", "Bearer "+tok)
	}})
	t.Cleanup(proxy.Close)
	cmd := exec.CommandContext(ctx, "pnpm", "exec", "playwright", "test", "-c", "playwright.fleet.config.ts")
	cmd.Dir = dir
	cmd.Env = slices.Concat(env, []string{"FLEET_CONTROL_URL=" + proxy.URL, "FLEET_SMOKE_PORT=" + freePort(t), "DEV_USER_EMAIL=operator@nav.no"})
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	// On timeout, kill next dev and the browser too, not only pnpm.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		t.Fatalf("playwright: %v", err)
	}
}

func hasResource(rs []struct{ Name, Kind string }, name, kind string) bool {
	for _, r := range rs {
		if r.Name == name && r.Kind == kind {
			return true
		}
	}
	return false
}

// container starts image with a random host port for port and returns host:port.
func container(ctx context.Context, t *testing.T, port string, args ...string) string {
	t.Helper()
	runArgs := append([]string{"run", "-d", "--rm", "--label", "fleet-control-smoke", "-p", "127.0.0.1::" + port}, args...)
	// Output, not CombinedOutput: a first pull writes progress to stderr, and stdout is only the id.
	var stderr strings.Builder
	run := exec.CommandContext(ctx, "docker", runArgs...) //nolint:gosec // docker with test-owned arguments
	run.Stderr = &stderr
	out, err := run.Output()
	if err != nil {
		t.Fatalf("docker run: %v: %s", err, stderr.String())
	}
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-fv", id).Run() })  //nolint:gosec // docker with test-owned arguments
	out, err = exec.CommandContext(ctx, "docker", "port", id, port).Output() //nolint:gosec // docker with test-owned arguments
	if err != nil {
		// --rm: a container that exited is gone, logs included.
		t.Fatalf("docker port %s: %v (did the container exit?)", args[len(args)-1], err)
	}
	return strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
}

// teams stands in for Nais Console, which the real binary needs as soon as
// NAIS_CLUSTER_NAME is set (FLEET_CONTROL_STATIC_TEAMS is refused in a cluster).
type teams map[string][]string

func (m teams) IsMember(_ context.Context, team, email string) (bool, error) {
	return slices.Contains(m[team], email), nil
}

func (m teams) Teams(_ context.Context, email string) ([]string, error) {
	var out []string
	for team, members := range m {
		if slices.Contains(members, email) {
			out = append(out, team)
		}
	}
	slices.Sort(out)
	return out, nil
}

// startFleetControl wires fleet-control as main.go does, in-process, with
// api.Config.Cluster dev-gcp: writes need a cluster for route targets, and the
// real binary takes teams only from Console once NAIS_CLUSTER_NAME is set.
// The env var stays unset, so the database runs as one owner role, as locally.
func startFleetControl(ctx context.Context, t *testing.T, env map[string]string) string {
	t.Helper()
	// A developer shell may carry these; api.New and setupDB read them directly.
	for _, k := range []string{"NAIS_CLUSTER_NAME", "READWRITE_PGHOST", "FLEET_LEASE_LOOKUP", "FLEET_RUNTIME_CLIENT_IDS", "FLEET_NODSTOPP", "FLEET_AUDIT_RETENTION_DELETE", "AZURE_APP_PRE_AUTHORIZED_APPS"} {
		t.Setenv(k, "")
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	authz, err := auth.NewAuthzFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if err = authz.WithAdmins(myCopID); err != nil {
		t.Fatal(err)
	}
	a, err := api.New(api.Config{
		Authz:           authz,
		Teams:           teams{"copilot": {"operator@nav.no"}, "team-a": {"owner@nav.no", "member@nav.no"}, "team-b": {"outsider@nav.no"}},
		AdminClientID:   myCopID,
		Cluster:         "dev-gcp",
		OperatorTeam:    "copilot",
		OperatorGroupID: opGroup,
		SmokeClientID:   smokeID,
	})
	if err != nil {
		t.Fatal(err)
	}
	connCtx, stop := context.WithCancel(ctx)
	t.Cleanup(stop)
	go a.Connect(connCtx)
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	return srv.URL
}

var pollClient = &http.Client{Timeout: 5 * time.Second}

func waitFor(ctx context.Context, t *testing.T, u string) { waitForAuth(ctx, t, u, "") }

// waitForAuth polls u until it answers 200; an API read is 503 until fleet-control has its database.
func waitForAuth(ctx context.Context, t *testing.T, u, tok string) {
	t.Helper()
	deadline, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for {
		req, _ := http.NewRequestWithContext(deadline, http.MethodGet, u, nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if resp, err := pollClient.Do(req); err == nil { //nolint:gosec // local test servers only
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		select {
		case <-deadline.Done():
			t.Fatalf("%s not ready: %v", u, deadline.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func token(ctx context.Context, t *testing.T, issuer, persona string) string {
	t.Helper()
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {persona}, "client_secret": {"x"}, "scope": {fcID}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, issuer+"/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // local test servers only
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		AccessToken string `json:"access_token"` //nolint:gosec // mock token, not a secret
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.AccessToken == "" {
		t.Fatalf("token for %s: status %d: %v", persona, resp.StatusCode, err)
	}
	return out.AccessToken
}

type client struct {
	t    *testing.T
	ctx  context.Context
	base string
}

type answer struct {
	h    http.Header
	body string
}

func (c client) with(t *testing.T) client { c.t = t; return c }

func (c client) want(code int, method, path, tok, body string) answer {
	c.t.Helper()
	return c.wantH(code, method, path, tok, body, nil)
}

func (c client) wantH(code int, method, path, tok, body string, hdr map[string]string) answer {
	c.t.Helper()
	req, _ := http.NewRequestWithContext(c.ctx, method, c.base+path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // local test servers only
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != code {
		c.t.Fatalf("%s %s: %d, want %d: %s", method, path, resp.StatusCode, code, raw)
	}
	return answer{resp.Header, string(raw)}
}

func (c client) header(a answer, key, want string) {
	c.t.Helper()
	if got := a.h.Get(key); got != want {
		c.t.Errorf("%s = %q, want %q", key, got, want)
	}
}

func (c client) decode(a answer, v any) {
	c.t.Helper()
	if err := json.Unmarshal([]byte(a.body), v); err != nil {
		c.t.Fatalf("decode %s: %v", a.body, err)
	}
}
