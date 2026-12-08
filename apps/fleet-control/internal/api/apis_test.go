package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/navikt/copilot/fleet-control/internal/auth"
	"github.com/navikt/copilot/fleet-control/internal/canon"
	"github.com/navikt/copilot/fleet-control/internal/model"
)

const nsBase = apisPrefix + "/namespaces/"

// Every person below has an oid from testOid. A111111 is in two teams, so
// it can be both submitter and server owner.
var apisTeams = staticTeams{
	"team-a":       {"A111111", "A222222", "A333333"},
	"copilot":      {"A111111", "C222222"},
	"aksel-studio": {"A111111", "A555555", "A666666"},
	"team-b":       {"B444444", "B555555"},
	"platform":     {"P999999"},
}

func person(ident string) string { return "user:" + adminID + ":" + ident }

type apisEnv struct {
	t   *testing.T
	db  *DB
	srv *server
	url string
	// apps stands in for AZURE_APP_PRE_AUTHORIZED_APPS.
	apps *preAuthApps
	// bodies collects every answer, so a test can check that no oid leaks.
	bodies []string
	mu     sync.Mutex
}

func newApisEnv(t *testing.T) *apisEnv {
	t.Helper()
	db := openTestDB(t)
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := newServer()
	s.cluster = "dev-gcp"
	s.operatorTeam = "platform"
	s.operatorGroup = operatorGroupID
	apps := newPreAuthApps()
	s.resolveClientID = apps.resolve
	s.store.Store(&storeBox{db})
	ts := httptest.NewServer(s.routes(testAuthz(t), adminID, apisTeams, nil))
	t.Cleanup(ts.Close)
	return &apisEnv{t: t, db: db, srv: s, url: ts.URL, apps: apps}
}

func (e *apisEnv) exec(sql string) {
	e.t.Helper()
	if _, err := e.db.pool.Exec(context.Background(), sql); err != nil {
		e.t.Fatal(err)
	}
}

func (e *apisEnv) do(method, path, tok, body string) (int, string) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.url+path, strings.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // httptest server URL
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	e.mu.Lock()
	e.bodies = append(e.bodies, string(raw))
	if resp.StatusCode >= 400 && resp.Header.Get("Content-Type") == "application/json" {
		var st struct{ Kind, Reason string }
		if json.Unmarshal(raw, &st) == nil && st.Kind == "Status" && !slices.Contains(pinnedReasons(e.t), st.Reason) {
			e.t.Errorf("%s %s: reason %q is not in reasons.json: %s", method, path, st.Reason, raw)
		}
	}
	e.mu.Unlock()
	return resp.StatusCode, string(raw)
}

func (e *apisEnv) want(code int, method, path, tok, body string) string {
	e.t.Helper()
	got, out := e.do(method, path, tok, body)
	if got != code {
		e.t.Fatalf("%s %s: want %d, got %d %s", method, path, code, got, out)
	}
	return out
}

// wantReason is want for a refusal that must carry reason.
func (e *apisEnv) wantReason(code int, reason, method, path, tok, body string) {
	e.t.Helper()
	if out := e.want(code, method, path, tok, body); !strings.Contains(out, `"reason":"`+reason+`"`) {
		e.t.Fatalf("%s %s: want reason %s, got %s", method, path, reason, out)
	}
}

// noOidLeak fails when any answer except whoami holds an oid.
func (e *apisEnv) noOidLeak() {
	e.t.Helper()
	for _, b := range e.bodies {
		if strings.Contains(b, "00000000-0000-4000-8000-") && !strings.Contains(b, `"teams"`) {
			e.t.Fatalf("an answer holds an oid: %s", b)
		}
	}
}

func serverJSON(ns, name, rv string, tools ...string) string {
	meta := map[string]any{"name": name, "namespace": ns}
	if rv != "" {
		meta["resourceVersion"] = rv
	}
	raw, _ := json.Marshal(map[string]any{
		"apiVersion": apiGroupVersion, "kind": "MCPServer", "metadata": meta,
		"spec": map[string]any{"dataCategory": "Intern", "upstream": map[string]any{"app": "svc", "url": "http://svc." + ns + "/mcp"}, "allowedTools": tools},
	})
	return string(raw)
}

func decodeServer(t *testing.T, body string) MCPServer {
	t.Helper()
	var m MCPServer
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return m
}

func approval(gen int, hash string) string {
	return fmt.Sprintf(`{"generation":%d,"contentHash":%q}`, gen, hash)
}

// publish creates ns/name with tools and has the platform team approve it.
func (e *apisEnv) publish(ns, name, submitter string, tools ...string) MCPServer {
	e.t.Helper()
	m := decodeServer(e.t, e.want(201, "POST", nsBase+ns+"/mcpservers", person(submitter), serverJSON(ns, name, "", tools...)))
	return decodeServer(e.t, e.want(200, "POST", nsBase+ns+"/mcpservers/"+name+"/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)))
}

func TestApisGuardsFailClosed(t *testing.T) {
	s := newServer()
	h := s.routes(testAuthz(t), adminID, failingTeams{}, nil)
	ok := newServer()
	hNoDB := ok.routes(testAuthz(t), adminID, apisTeams, nil)
	path := nsBase + "team-a/mcpservers"
	for _, tc := range []struct {
		name string
		h    http.Handler
		tok  string
		want int
	}{
		{"no token", hNoDB, "", 401},
		{"app token", hNoDB, "app-with-ident", 401},
		{"person without oid", hNoDB, person("A111111") + ":A111111:", 401},
		{"person with a malformed oid", hNoDB, person("A111111") + ":A111111:not-a-uuid", 401},
		{"token from another client", hNoDB, "user:" + gatewayID + ":A111111", 401},
		{"Texas down", hNoDB, "texas-500", 503},
		{"team lookup down", h, person("A111111"), 503},
		{"database down", hNoDB, person("A111111"), 503},
	} {
		rec := do(t, tc.h, "GET", path, tc.tok, "")
		if rec.Code != tc.want {
			t.Errorf("%s: want %d, got %d %s", tc.name, tc.want, rec.Code, rec.Body)
		}
		var st map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || st["kind"] != "Status" {
			t.Errorf("%s: answer is not metav1.Status: %s", tc.name, rec.Body)
		}
	}
	// No admin client (prod): /apis is not mounted.
	if rec := do(t, newServer().routes(testAuthz(t), "", apisTeams, nil), "GET", path, person("A111111"), ""); rec.Code != 404 {
		t.Errorf("without the admin client /apis must not exist: %d", rec.Code)
	}
}

func TestExtraAdminUsesTeamChecks(t *testing.T) {
	const extraID = "55555555-5555-5555-5555-555555555555"
	const unknownID = "66666666-6666-6666-6666-666666666666"
	a := testAuthz(t)
	if err := a.WithAdmins(extraID); err != nil {
		t.Fatal(err)
	}
	s := newServer()
	// Let agentjobs reach jobScope, where the team check must refuse before any query.
	s.store.Store(&storeBox{&DB{}})
	h := s.routes(a, adminID, apisTeams, nil)
	for _, tc := range []struct {
		name, method, path, azp string
		want                    int
	}{
		{"agentjobs forbids extra client", http.MethodGet, nsBase + "team-b/agentjobs", extraID, http.StatusForbidden},
		{"apis refuses unknown client", http.MethodGet, nsBase + "team-b/mcpservers", unknownID, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := do(t, h, tc.method, tc.path, "user:"+tc.azp+":A111111", ""); rec.Code != tc.want {
				t.Errorf("got %d, want %d (%s)", rec.Code, tc.want, rec.Body)
			}
		})
	}
}

func TestExtraAdminRestrictedToWhoami(t *testing.T) {
	const extraID = "55555555-5555-5555-5555-555555555555"
	a := testAuthz(t)
	// Include primary in WithAdmins, matching main.go, so IsExtraAdmin must distinguish primary from extra.
	if err := a.WithAdmins(extraID, adminID); err != nil {
		t.Fatal(err)
	}
	s := newServer()
	s.store.Store(&storeBox{&DB{}})
	h := s.routes(a, adminID, apisTeams, nil)

	t.Run("extra GET whoami", func(t *testing.T) {
		rec := do(t, h, http.MethodGet, apisPrefix+"/whoami", "user:"+extraID+":A111111", "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"A111111"`) {
			t.Fatalf("got %d (%s), want 200 with A111111", rec.Code, rec.Body)
		}
	})
	t.Run("extra HEAD whoami", func(t *testing.T) {
		if rec := do(t, h, http.MethodHead, apisPrefix+"/whoami", "user:"+extraID+":A111111", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("got %d, want 403", rec.Code)
		}
	})
	t.Run("extra POST mcpservers", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, nsBase+"team-a/mcpservers", "user:"+extraID+":A111111", "")
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"reason":"`+ReasonUnknownClient+`"`) {
			t.Fatalf("got %d (%s), want 403 %s", rec.Code, rec.Body, ReasonUnknownClient)
		}
	})
	t.Run("extra PUT mcpservers", func(t *testing.T) {
		if rec := do(t, h, http.MethodPut, nsBase+"team-a/mcpservers/svc", "user:"+extraID+":A111111", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("got %d (%s), want 403", rec.Code, rec.Body)
		}
	})
	t.Run("extra GET mcpservers list", func(t *testing.T) {
		for _, path := range []string{apisPrefix + "/mcpservers", nsBase + "team-b/mcpservers"} {
			if rec := do(t, h, http.MethodGet, path, "user:"+extraID+":A111111", ""); rec.Code != http.StatusForbidden {
				t.Errorf("%s: got %d (%s), want 403", path, rec.Code, rec.Body)
			}
		}
	})
	t.Run("extra GET discovery", func(t *testing.T) {
		if rec := do(t, h, http.MethodGet, apisPrefix+"/", "user:"+extraID+":A111111", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("got %d (%s), want 403", rec.Code, rec.Body)
		}
	})
	t.Run("extra GET whoami trailing variants", func(t *testing.T) {
		for _, path := range []string{apisPrefix + "/whoami/", apisPrefix + "/whoami/extra"} {
			if rec := do(t, h, http.MethodGet, path, "user:"+extraID+":A111111", ""); rec.Code == http.StatusOK {
				t.Errorf("%s: got 200, want non-200", path)
			}
		}
	})
	t.Run("extra agentjobs", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			if rec := do(t, h, method, nsBase+"team-b/agentjobs", "user:"+extraID+":A111111", ""); rec.Code != http.StatusForbidden {
				t.Errorf("%s agentjobs: got %d (%s), want 403", method, rec.Code, rec.Body)
			}
		}
	})
	t.Run("primary unaffected", func(t *testing.T) {
		for _, tc := range []struct {
			method, path string
			want         int
		}{
			{http.MethodGet, apisPrefix + "/whoami", http.StatusOK},
			{http.MethodGet, apisPrefix + "/", http.StatusOK},
			{http.MethodPost, nsBase + "team-a/mcpservers", http.StatusBadRequest},
			{http.MethodPut, nsBase + "team-a/mcpservers/svc", http.StatusBadRequest},
			{http.MethodGet, nsBase + "team-b/mcpservers", http.StatusNotFound},
			{http.MethodGet, nsBase + "team-b/agentjobs", http.StatusNotFound},
		} {
			if rec := do(t, h, tc.method, tc.path, "user:"+adminID+":A111111", ""); rec.Code != tc.want {
				t.Errorf("%s %s: got %d (%s), want %d", tc.method, tc.path, rec.Code, rec.Body, tc.want)
			}
		}
	})
}

// With a database present, a failed team lookup is still 503, never an answer.
func TestRealPostgresApisTeamLookupDown(t *testing.T) {
	db := openTestDB(t)
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := newServer()
	s.store.Store(&storeBox{db})
	h := s.routes(testAuthz(t), adminID, failingTeams{}, nil)
	for _, path := range []string{apisPrefix + "/mcpservercatalogentries", apisPrefix + "/whoami", nsBase + "team-a/mcpservers"} {
		if rec := do(t, h, "GET", path, person("A111111"), ""); rec.Code != 503 {
			t.Errorf("%s: want 503, got %d %s", path, rec.Code, rec.Body)
		}
	}
}

func TestRealPostgresMCPServerLifecycle(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	// Non-members get 404 whether or not the server exists.
	e.want(404, "POST", base, person("B444444"), serverJSON("team-a", "svc", "", "search"))
	e.want(404, "GET", base+"/svc", person("B444444"), "")
	e.want(400, "POST", base, person("A111111"), serverJSON("team-b", "svc", "", "search"))
	e.want(400, "POST", base, person("A111111"), strings.Replace(serverJSON("team-a", "svc", "", "search"), `"spec"`, `"bogus":1,"spec"`, 1))
	e.want(400, "POST", base, person("A111111"), strings.Replace(serverJSON("team-a", "svc", "", "search"), `"dataCategory"`, `"authorization":{"action":"Allow"},"dataCategory"`, 1))
	for name, body := range map[string]string{
		"strengt fortrolig": strings.Replace(serverJSON("team-a", "svc", "", "search"), "Intern", "StrengtFortrolig", 1),
		"no dataCategory":   strings.Replace(serverJSON("team-a", "svc", "", "search"), `"dataCategory":"Intern",`, "", 1),
		"wildcard tool":     serverJSON("team-a", "svc", "", "*"),
		"foreign host":      strings.Replace(serverJSON("team-a", "svc", "", "search"), "svc.team-a", "svc.team-b", 1),
	} {
		if code, out := e.do("POST", base, person("A111111"), body); code != 422 || !strings.Contains(out, `"reason":"Invalid"`) {
			t.Errorf("%s: want 422 Invalid, got %d %s", name, code, out)
		}
	}
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), serverJSON("team-a", "svc", "", "search", "fetch")))
	if m.Metadata.Generation != 1 || m.Status.Pending == nil || condOfV1(m.Status.Conditions, "PendingApproval").Status != "True" || condOfV1(m.Status.Conditions, "Ready").Reason != "PendingApproval" {
		t.Fatalf("created: %+v", m)
	}
	if !slices.Equal(m.Spec.AllowedTools, []string{"fetch", "search"}) || !strings.HasPrefix(m.Status.Pending.ContentHash, "v1:sha256:") {
		t.Fatalf("spec must be normalised and hashed: %+v", m.Spec)
	}
	e.wantReason(409, ReasonAlreadyExists, "POST", base, person("A222222"), serverJSON("team-a", "svc", "", "search"))
	hash := m.Status.Pending.ContentHash
	// Owner-team members do not approve, submitter or not (#2634); outsiders get 404.
	e.wantReason(403, ReasonNotPlatformTeam, "POST", base+"/svc/approval", person("A111111"), approval(1, hash))
	e.wantReason(403, ReasonNotPlatformTeam, "POST", base+"/svc/approval", person("A222222"), approval(1, hash))
	e.want(404, "POST", base+"/svc/approval", person("B444444"), approval(1, hash))
	e.wantReason(409, ReasonContentHashMismatch, "POST", base+"/svc/approval", person("P999999"), approval(1, "v1:sha256:00"))
	e.wantReason(409, ReasonGenerationNotPending, "POST", base+"/svc/approval", person("P999999"), approval(2, hash))
	m = decodeServer(t, e.want(200, "POST", base+"/svc/approval", person("P999999"), approval(1, hash)))
	if m.Status.PublishedGeneration != 1 || m.Status.Pending != nil || condOfV1(m.Status.Conditions, "Ready").Status != "True" || m.Status.Route.Path != "/mcp/team-a/svc" {
		t.Fatalf("approved: %+v", m.Status)
	}
	if !m.Status.ApprovedBy.Self || m.Status.ApprovedBy.Team != "platform" || m.Status.SubmittedBy.Kind != "User" || m.Status.SubmittedBy.Team != "team-a" {
		t.Fatalf("actors: %+v %+v", m.Status.SubmittedBy, m.Status.ApprovedBy)
	}
	servers, _ := e.db.Servers(context.Background())
	if i := slices.IndexFunc(servers, func(s model.Server) bool { return s.Key() == "team-a/svc" }); i < 0 || servers[i].Route.Target != "dev-gcp:team-a:svc" || servers[i].DataClass != "Intern" {
		t.Fatalf("snapshot columns: %+v", servers)
	}

	// PUT: resourceVersion is required and must be fresh.
	rv := m.Metadata.ResourceVersion
	e.wantReason(409, ReasonStaleResourceVersion, "PUT", base+"/svc", person("A111111"), serverJSON("team-a", "svc", "", "search"))
	e.wantReason(409, ReasonStaleResourceVersion, "PUT", base+"/svc", person("A111111"), serverJSON("team-a", "svc", "1", "search"))
	e.want(400, "PUT", base+"/svc", person("A111111"), serverJSON("team-a", "other", rv, "search"))
	// A new tool adds access, so it waits for the platform team.
	m = decodeServer(t, e.want(200, "PUT", base+"/svc", person("A111111"), serverJSON("team-a", "svc", rv, "search", "more")))
	if m.Metadata.Generation != 2 || m.Status.Pending.Generation != 2 || m.Status.PublishedGeneration != 1 || len(m.Spec.AllowedTools) != 2 {
		t.Fatalf("new generation: spec must stay the published one, pending 2: %+v", m)
	}
	// A label change with the pending spec sent back keeps the colleague's proposal.
	labelled := strings.Replace(serverJSON("team-a", "svc", m.Metadata.ResourceVersion, "search", "more"), `"name":"svc"`, `"name":"svc","labels":{"owner":"a"}`, 1)
	m2 := decodeServer(t, e.want(200, "PUT", base+"/svc", person("A222222"), labelled))
	if m2.Metadata.Generation != 2 || m2.Status.Pending == nil || m2.Status.Pending.ContentHash != m.Status.Pending.ContentHash || m2.Metadata.Labels["owner"] != "a" {
		t.Fatalf("label change must not touch the pending generation: %+v", m2)
	}
	if m2.Metadata.ResourceVersion == m.Metadata.ResourceVersion {
		t.Fatal("resourceVersion must move on every write")
	}
	e.want(422, "PUT", base+"/svc", person("A222222"), strings.Replace(labelled, `"owner":"a"`, `"fleet.nav.no/x":"a"`, 1))
	// Two writers with the same resourceVersion: exactly one wins.
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i, tools := range [][]string{{"a1"}, {"b1"}} {
		wg.Go(func() {
			codes[i], _ = e.do("PUT", base+"/svc", person("A111111"), serverJSON("team-a", "svc", m2.Metadata.ResourceVersion, tools...))
		})
	}
	wg.Wait()
	slices.Sort(codes)
	if codes[0] != 200 || codes[1] != 409 {
		t.Fatalf("concurrent PUT with one resourceVersion: %v", codes)
	}
	e.want(405, "DELETE", base+"/svc", person("A111111"), "")
	if code, out := e.do("GET", base+"/svc/history", person("A111111"), ""); code != 200 || !strings.Contains(out, "approved_published") {
		t.Fatalf("history: %d %s", code, out)
	}
	e.want(404, "GET", base+"/svc/history", person("B444444"), "")
	e.want(404, "GET", base+"/nope/history", person("A111111"), "")
	// History pages newest first with limit and continue; the cursor is the event id, so pages never overlap.
	var events []string
	for path, seen := base+"/svc/history?limit=1", map[string]bool{}; len(events) < 50; {
		var page struct {
			Metadata struct{ Continue string }
			Items    []AuditEvent
		}
		if err := json.Unmarshal([]byte(e.want(200, "GET", path, person("A111111"), "")), &page); err != nil || len(page.Items) != 1 {
			t.Fatalf("history page: %v %+v", err, page)
		}
		events = append(events, page.Items[0].Action)
		if page.Metadata.Continue == "" {
			break
		}
		if seen[page.Metadata.Continue] {
			t.Fatalf("history repeats cursor %s", page.Metadata.Continue)
		}
		seen[page.Metadata.Continue] = true
		path = base + "/svc/history?limit=1&continue=" + page.Metadata.Continue
	}
	var whole struct{ Items []AuditEvent }
	_ = json.Unmarshal([]byte(e.want(200, "GET", base+"/svc/history", person("A111111"), "")), &whole)
	var all []string
	for _, ev := range whole.Items {
		all = append(all, ev.Action)
	}
	if len(events) < 2 || !slices.Equal(events, all) {
		t.Fatalf("paged history %v, whole %v", events, all)
	}
	e.wantReason(400, ReasonBadRequest, "GET", base+"/svc/history?limit=500", person("A111111"), "")
	// The platform team approves, so it reads the history the server page shows.
	e.want(200, "GET", base+"/svc/history", person("P999999"), "")
	g := decodeServer(t, e.want(200, "GET", base+"/svc/generations/1", person("A111111"), ""))
	if g.Status.ContentHash != hash || len(g.Spec.AllowedTools) != 2 {
		t.Fatalf("generation 1: %+v", g)
	}
	e.want(404, "GET", base+"/svc/generations/1", person("B444444"), "")
	who := e.want(200, "GET", apisPrefix+"/whoami", person("A111111"), "")
	if !strings.Contains(who, testOid("A111111")) {
		t.Fatalf("whoami must show the caller's own oid: %s", who)
	}
	e.noOidLeak()
}

// revokeWithPending publishes svc, leaves generation 2 pending and revokes it.
func revokeWithPending(e *apisEnv) (base, hash string) {
	e.t.Helper()
	base = nsBase + "team-a/mcpservers/svc"
	e.publish("team-a", "svc", "A111111", "one")
	cur := decodeServer(e.t, e.want(200, "GET", base, person("A111111"), ""))
	m := decodeServer(e.t, e.want(200, "PUT", base, person("A111111"), serverJSON("team-a", "svc", cur.Metadata.ResourceVersion, "two")))
	e.want(200, "POST", base+"/revocation", person("P999999"), `{"reason":"incident"}`)
	return base, m.Status.Pending.ContentHash
}

// Revoking clears the pending generation (#3112).
func TestRealPostgresRevokeClearsPending(t *testing.T) {
	e := newApisEnv(t)
	revokeWithPending(e)
	var pending *int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT pending_version FROM servers WHERE namespace = 'team-a' AND name = 'svc'`).Scan(&pending); err != nil || pending != nil {
		t.Fatalf("pending_version after revoke: %v %v", pending, err)
	}
}

// A revoked server is never approved, also when an older version left
// pending_version set on revoke (#3112).
func TestRealPostgresApproveRevokedRefused(t *testing.T) {
	e := newApisEnv(t)
	base, hash := revokeWithPending(e)
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE servers SET pending_version = 2 WHERE namespace = 'team-a' AND name = 'svc'`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(409, ReasonServerRevoked, "POST", base+"/approval", person("P999999"), approval(2, hash))
}

func TestRealPostgresServerFortroligToolRisk(t *testing.T) {
	for _, tc := range []struct {
		name, cluster, category string
		defaultRisk, rosRef     string
		toolRisk                map[string]string
		want                    int
	}{
		{name: "explicit-write-before-ros", cluster: "prod-gcp", category: "Fortrolig", toolRisk: map[string]string{"a": "read", "b": "write"}, want: 422},
		{name: "missing-risk", cluster: "prod-gcp", category: "Fortrolig", want: 422},
		{name: "write-override", cluster: "prod-gcp", category: "Fortrolig", defaultRisk: "propose", toolRisk: map[string]string{"b": "write"}, want: 422},
		{name: "read-and-propose", cluster: "prod-gcp", category: "Fortrolig", defaultRisk: "read", toolRisk: map[string]string{"b": "propose"}, want: 201},
		{name: "intern-write", cluster: "dev-gcp", category: "Intern", defaultRisk: "write", want: 201},
		{name: "dev-no-waiver", cluster: "dev-gcp", category: "Fortrolig", defaultRisk: "write", want: 422},
		{name: "ros-no-waiver", cluster: "prod-gcp", category: "Fortrolig", defaultRisk: "write", rosRef: "https://ros.example/1", want: 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newApisEnv(t)
			e.srv.cluster = tc.cluster
			e.srv.devPublish = auth.DevCluster(tc.cluster)
			m := decodeServer(t, serverJSON("team-a", "svc", "", "a", "b"))
			m.Spec.DataCategory, m.Spec.DefaultRisk, m.Spec.RosRef = tc.category, tc.defaultRisk, tc.rosRef
			m.Spec.ToolRisk = tc.toolRisk
			body, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			out := e.want(tc.want, "POST", nsBase+"team-a/mcpservers", person("A111111"), string(body))
			if tc.want == 422 {
				assertInvalidToolRisk(t, out)
			}
		})
	}
}

func assertInvalidToolRisk(t *testing.T, body string) {
	t.Helper()
	var status struct {
		Reason  string
		Details struct{ Causes []Cause }
	}
	if err := json.Unmarshal([]byte(body), &status); err != nil {
		t.Fatal(err)
	}
	if status.Reason != ReasonInvalid || len(status.Details.Causes) != 1 || status.Details.Causes[0].Field != "spec.toolRisk" {
		t.Fatalf("want Invalid with cause spec.toolRisk, got %s", body)
	}
}

func TestRealPostgresServerFortroligStoredGeneration(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers/svc"
	e.publish("team-a", "svc", "A111111", "one")
	submit := func(tool string) MCPServer {
		current := decodeServer(t, e.want(200, "GET", base, person("A111111"), ""))
		return decodeServer(t, e.want(200, "PUT", base, person("A111111"), serverJSON("team-a", "svc", current.Metadata.ResourceVersion, tool)))
	}
	second := submit("two")
	e.want(200, "POST", base+"/approval", person("P999999"), approval(2, second.Status.Pending.ContentHash))
	submit("three")

	// Recreate specs stored before the new validation, with their matching hashes.
	markFortrolig := func(generation int, defaultRisk string) string {
		t.Helper()
		v, err := loadVersion(t.Context(), e.db.pool, "team-a", "svc", generation)
		if err != nil {
			t.Fatal(err)
		}
		v.Spec.DataCategory, v.Spec.DefaultRisk = "Fortrolig", defaultRisk
		raw, err := json.Marshal(v.Spec)
		if err != nil {
			t.Fatal(err)
		}
		hash, err := canon.Hash(v.Spec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.pool.Exec(t.Context(), `UPDATE server_versions SET spec = $2::jsonb, spec_hash = $3 WHERE namespace = 'team-a' AND name = 'svc' AND version = $1`, generation, string(raw), hash); err != nil {
			t.Fatal(err)
		}
		return hash
	}
	markFortrolig(1, "")
	thirdHash := markFortrolig(3, "")
	t.Run("rollback", func(t *testing.T) {
		code, body := e.do("POST", base+"/rollback", person("A111111"), `{"fromGeneration":2,"toGeneration":1,"reason":"bad deploy"}`)
		if code != 422 {
			t.Fatalf("want 422, got %d: %s", code, body)
		}
		assertInvalidToolRisk(t, body)
	})
	t.Run("approval", func(t *testing.T) {
		code, body := e.do("POST", base+"/approval", person("P999999"), approval(3, thirdHash))
		if code != 422 {
			t.Fatalf("want 422, got %d: %s", code, body)
		}
		assertInvalidToolRisk(t, body)
	})
	if m := decodeServer(t, e.want(200, "GET", base, person("A111111"), "")); m.Status.PublishedGeneration != 2 {
		t.Fatalf("published generation changed to %d", m.Status.PublishedGeneration)
	}
	markFortrolig(1, "read")
	e.want(200, "POST", base+"/rollback", person("A111111"), `{"fromGeneration":2,"toGeneration":1,"reason":"bad deploy"}`)
	thirdHash = markFortrolig(3, "read")
	e.want(200, "POST", base+"/approval", person("P999999"), approval(3, thirdHash))
}

func TestRealPostgresMCPServerRevokeRollbackBlock(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers/svc"
	e.publish("team-a", "svc", "A111111", "one")
	submit := func(tools ...string) MCPServer {
		cur := decodeServer(t, e.want(200, "GET", base, person("A111111"), ""))
		m := decodeServer(t, e.want(200, "PUT", base, person("A111111"), serverJSON("team-a", "svc", cur.Metadata.ResourceVersion, tools...)))
		return decodeServer(t, e.want(200, "POST", base+"/approval", person("P999999"), approval(int(m.Metadata.Generation), m.Status.Pending.ContentHash)))
	}
	submit("two")   // gen 2
	submit("three") // gen 3
	revoke := func(who, body string) (int, string) { return e.do("POST", base+"/revocation", person(who), body) }
	rollback := func(body string) (int, string) { return e.do("POST", base+"/rollback", person("A111111"), body) }

	if code, _ := rollback(`{"fromGeneration":2,"reason":"x"}`); code != 409 {
		t.Fatal("fromGeneration must be the published generation")
	}
	if code, _ := rollback(`{"fromGeneration":3,"toGeneration":4,"reason":"x"}`); code != 409 {
		t.Fatal("rollback never goes forward")
	}
	if code, _ := rollback(`{"fromGeneration":3,"reason":""}`); code != 400 {
		t.Fatal("reason is required")
	}
	if code, out := rollback(`{"fromGeneration":3,"reason":"bad deploy"}`); code != 200 || decodeServer(t, out).Status.PublishedGeneration != 2 {
		t.Fatalf("rollback to 2: %d %s", code, out)
	}
	if code, out := rollback(`{"fromGeneration":2,"toGeneration":3,"reason":"x"}`); code != 409 || !strings.Contains(out, `"reason":"RollbackTargetNotEligible"`) {
		t.Fatalf("rollback never goes forward to a newer generation: %d %s", code, out)
	}
	submit("three") // gen 4: same content as gen 3
	if code, _ := revoke("B444444", `{"reason":"x"}`); code != 404 {
		t.Fatal("another team cannot revoke, and gets 404")
	}
	// The platform team may stop it, and its answer holds no owner-only parts.
	code, out := revoke("P999999", `{"reason":"incident","block":true}`)
	if m := decodeServer(t, out); code != 200 || condOfV1(m.Status.Conditions, "Revoked").Reason != "Blocked" || m.Spec.Upstream != nil || m.Status.SubmittedBy != nil {
		t.Fatalf("platform revoke: %d %s", code, out)
	}
	// A revocation older than 90 days survives retention (#2762).
	revokedAt := condOfV1(decodeServer(t, e.want(200, "GET", base, person("A111111"), "")).Status.Conditions, "Revoked").LastTransitionTime
	// A second server revoked by the platform without block shows by_role.
	e.publish("team-a", "svc2", "A111111", "one")
	e.want(200, "POST", nsBase+"team-a/mcpservers/svc2/revocation", person("P999999"), `{"reason":"incident"}`)
	ageAudit(t, e.db)
	if m := decodeServer(t, e.want(200, "GET", nsBase+"team-a/mcpservers/svc2", person("A111111"), "")); condOfV1(m.Status.Conditions, "Revoked").Reason != "RevokedByPlatform" {
		t.Fatalf("svc2 after prune: %+v", m.Status.Conditions)
	}
	if m := decodeServer(t, e.want(200, "GET", base, person("A111111"), "")); condOfV1(m.Status.Conditions, "Revoked").Reason != "Blocked" || condOfV1(m.Status.Conditions, "Revoked").Status != "True" ||
		!condOfV1(m.Status.Conditions, "Revoked").LastTransitionTime.Equal(revokedAt) {
		t.Fatalf("after prune: %+v", m.Status.Conditions)
	}
	if code, out := rollback(`{"fromGeneration":4,"reason":"x"}`); code != 409 || !strings.Contains(out, `"reason":"RollbackRevoked"`) {
		t.Fatalf("rollback must never lift a revocation: %d %s", code, out)
	}
	cur := decodeServer(t, e.want(200, "GET", base, person("A111111"), ""))
	// Blocked content can never come back.
	if code, out := e.do("PUT", base, person("A111111"), serverJSON("team-a", "svc", cur.Metadata.ResourceVersion, "three")); code != 422 {
		t.Fatalf("blocked content resubmitted: %d %s", code, out)
	}
	// Restart: the same spec as a non-blocked generation gives a new one on a revoked server.
	m := decodeServer(t, e.want(200, "PUT", base, person("A111111"), serverJSON("team-a", "svc", cur.Metadata.ResourceVersion, "two")))
	if m.Metadata.Generation != 5 {
		t.Fatalf("restart must give a new generation: %+v", m.Metadata)
	}
	m = decodeServer(t, e.want(200, "POST", base+"/approval", person("P999999"), approval(5, m.Status.Pending.ContentHash)))
	if condOfV1(m.Status.Conditions, "Revoked").Status != "False" || m.Status.PublishedGeneration != 5 {
		t.Fatalf("a new approved generation lifts Revoked: %+v", m.Status)
	}
	// Generation 4 was revoked, generation 3 has its content: both refused, no skip to 2.
	if code, out := rollback(`{"fromGeneration":5,"toGeneration":4,"reason":"x"}`); code != 409 || !strings.Contains(out, "GenerationBlocked") {
		t.Fatalf("rollback to a blocked generation: %d %s", code, out)
	}
	if code, out := rollback(`{"fromGeneration":5,"toGeneration":3,"reason":"x"}`); code != 409 || !strings.Contains(out, "ContentRefused") {
		t.Fatalf("rollback to blocked content: %d %s", code, out)
	}
	if code, out := rollback(`{"fromGeneration":5,"reason":"x"}`); code != 409 || !strings.Contains(out, "GenerationBlocked") {
		t.Fatalf("default rollback target is refused, never skipped: %d %s", code, out)
	}
	// Revoke without block, then restart and try to roll back to the revoked generation.
	if code, _ := revoke("A111111", `{"reason":"pause"}`); code != 200 {
		t.Fatal("owner revoke")
	}
	cur = decodeServer(t, e.want(200, "GET", base, person("A111111"), ""))
	m = decodeServer(t, e.want(200, "PUT", base, person("A111111"), serverJSON("team-a", "svc", cur.Metadata.ResourceVersion, "six")))
	e.want(200, "POST", base+"/approval", person("P999999"), approval(6, m.Status.Pending.ContentHash))
	if code, out := rollback(`{"fromGeneration":6,"reason":"x"}`); code != 409 || !strings.Contains(out, "GenerationRevoked") {
		t.Fatalf("rollback to a revoked generation: %d %s", code, out)
	}
	if code, out := rollback(`{"fromGeneration":6,"toGeneration":1,"reason":"x"}`); code != 200 || decodeServer(t, out).Status.PublishedGeneration != 1 {
		t.Fatalf("explicit rollback to an allowed older generation: %d %s", code, out)
	}
	e.noOidLeak()
}

func TestRealPostgresCatalogShowsOnlyPublished(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-a", "live", "A111111", "search")
	e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), serverJSON("team-a", "draft", "", "search"))
	e.publish("team-a", "gone", "A111111", "search")
	e.want(200, "POST", nsBase+"team-a/mcpservers/gone/revocation", person("A111111"), `{"reason":"x"}`)
	// Any signed-in person, member or not.
	out := e.want(200, "GET", apisPrefix+"/mcpservercatalogentries", person("B444444"), "")
	var list struct{ Items []map[string]any }
	_ = json.Unmarshal([]byte(out), &list)
	if len(list.Items) != 1 || list.Items[0]["metadata"].(map[string]any)["name"] != "live" {
		t.Fatalf("catalog must hold only the published, unrevoked server: %s", out)
	}
	keys := func(m map[string]any) []string {
		return slices.Sorted(func(yield func(string) bool) {
			for k := range m {
				yield(k)
			}
		})
	}
	item := list.Items[0]
	for path, want := range map[string][]string{
		"":         {"apiVersion", "kind", "metadata", "spec", "status"},
		"metadata": {"name", "namespace"},
		"spec":     {"allowedTools", "dataCategory"},
		"status":   {"approvedAt", "publishedGeneration", "route"},
	} {
		m := item
		if path != "" {
			m = item[path].(map[string]any)
		}
		if got := keys(m); !slices.Equal(got, want) {
			t.Errorf("catalog %s fields: %v, want %v", path, got, want)
		}
	}
	e.want(200, "GET", nsBase+"team-a/mcpservercatalogentries/live", person("B444444"), "")
	e.want(404, "GET", nsBase+"team-a/mcpservercatalogentries/draft", person("B444444"), "")
	e.want(404, "GET", nsBase+"team-a/mcpservercatalogentries/gone", person("B444444"), "")
	// Tool descriptions reach other teams through the catalog; upstream and readme do not.
	doc := `{"apiVersion":"` + apiGroupVersion + `","kind":"MCPServer","metadata":{"name":"doc","namespace":"team-a"},"spec":{"dataCategory":"Intern","upstream":{"app":"svc","url":"http://svc.team-a/mcp"},"allowedTools":["search"],"readme":"secret","tools":[{"name":"search","description":"Finds things."}]}}`
	m := decodeServer(t, e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), doc))
	e.want(200, "POST", nsBase+"team-a/mcpservers/doc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
	got := e.want(200, "GET", nsBase+"team-a/mcpservercatalogentries/doc", person("B444444"), "")
	if !strings.Contains(got, `"tools":[{"name":"search","description":"Finds things."}]`) || strings.Contains(got, "secret") || strings.Contains(got, "upstream") {
		t.Fatalf("catalog entry tools: %s", got)
	}
	e.noOidLeak()
}

func profileJSON(ns, name, rv string, grants ...string) string {
	gs := []map[string]any{}
	for _, g := range grants {
		ref, tools, _ := strings.Cut(g, "=")
		sns, sname, _ := strings.Cut(ref, "/")
		gs = append(gs, map[string]any{"serverRef": map[string]any{"group": apiGroup, "kind": "MCPServer", "namespace": sns, "name": sname},
			"allowedTools": strings.Split(tools, ","), "maxRisk": "Read"})
	}
	meta := map[string]any{"name": name, "namespace": ns}
	if rv != "" {
		meta["resourceVersion"] = rv
	}
	raw, _ := json.Marshal(map[string]any{"apiVersion": apiGroupVersion, "kind": "AgentProfile", "metadata": meta, "spec": map[string]any{
		"principal": "Delegated", "grants": gs,
		"quota": map[string]any{"maxInFlight": 4, "requestsPerMinute": 30, "dailyCallsPerUser": 200, "dailyCalls": 2000},
		"dpia":  map[string]any{"owner": ns, "reference": "PVK"},
	}})
	return string(raw)
}

func decodeProfile(t *testing.T, body string) AgentProfileV1 {
	t.Helper()
	var p AgentProfileV1
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return p
}

func grantBody(gen int, ref, hash string) string {
	ns, name, _ := strings.Cut(ref, "/")
	return fmt.Sprintf(`{"generation":%d,"serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":%q,"name":%q},"contentHash":%q}`, gen, ns, name, hash)
}

// teamBody is the profile team's own approval of the whole generation (#3583).
func teamBody(gen int, hash string) string {
	return fmt.Sprintf(`{"generation":%d,"contentHash":%q}`, gen, hash)
}

// teamApprove approves as A555555, a member of aksel-studio who never submits.
func (e *apisEnv) teamApprove(profile string, gen int, hash string) {
	e.t.Helper()
	e.want(200, "POST", profile+"/approval", person("A555555"), teamBody(gen, hash))
}

// appOpTok is a person in the operator group, in no team.
var appOpTok = groupTok(adminID, "O777777", operatorGroupID)

func TestRealPostgresAgentProfileV1(t *testing.T) {
	e := newApisEnv(t)
	e.publish("copilot", "dolly", "C222222", "hent", "opprett")
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base := nsBase + "aksel-studio/agentprofiles"
	body := profileJSON("aksel-studio", "assistant", "", "copilot/dolly=hent", "team-b/kodeverk=lookup")
	e.want(404, "POST", base, person("C222222"), body)
	for name, b := range map[string]string{
		"tool not on server": profileJSON("aksel-studio", "assistant", "", "copilot/dolly=slett"),
		"unpublished server": profileJSON("aksel-studio", "assistant", "", "copilot/nope=hent"),
		"write risk":         strings.Replace(body, `"Read"`, `"Write"`, 1),
		"agent principal":    strings.Replace(body, `"Delegated"`, `"Autonomous"`, 1),
		"wildcard":           profileJSON("aksel-studio", "assistant", "", "copilot/dolly=*"),
	} {
		if code, out := e.do("POST", base, person("A111111"), b); code != 422 {
			t.Errorf("%s: want 422, got %d %s", name, code, out)
		}
	}
	// The identity moved to WorkloadBinding (#3756): a profile with one is refused.
	e.want(400, "POST", base, person("A111111"), strings.Replace(body, `"principal"`, `"identity":{"app":"studio-api","cluster":"dev-gcp"},"principal"`, 1))
	// spec.sandbox is reserved (#3717 point 10): only preset standard, which is the default.
	sandbox := func(v string) string { return strings.Replace(body, `"principal"`, `"sandbox":`+v+`,"principal"`, 1) }
	for _, v := range []string{`{"preset":"custom"}`, `{"preset":""}`, `{"toolchain":{"go":"1.26"}}`, `{"image":"ghcr.io/x/y"}`, `{"preset":"standard","image":"ghcr.io/x/y"}`} {
		e.wantReason(400, ReasonSandboxNotSupported, "POST", base, person("A111111"), sandbox(v))
	}
	// spec.harness is reserved (F179): only the F178 presets; {} is no field.
	harness := func(v string) string { return strings.Replace(body, `"principal"`, `"harness":`+v+`,"principal"`, 1) }
	for _, v := range []string{`{"preset":"standard"}`, `{"preset":"custom"}`, `{"preset":""}`, `{"image":"ghcr.io/x/y"}`, `{"preset":"opencode","image":"ghcr.io/x/y"}`} {
		e.wantReason(400, ReasonHarnessNotSupported, "POST", base, person("A111111"), harness(v))
	}
	for _, v := range []string{"opencode", "openai-agents"} {
		h := decodeProfile(t, e.want(201, "POST", base, person("A111111"), strings.Replace(harness(`{"preset":"`+v+`"}`), `"assistant"`, `"harness-`+v+`"`, 1)))
		if h.Spec.Harness == nil || h.Spec.Harness.Preset == nil || *h.Spec.Harness.Preset != v {
			t.Fatalf("preset %s not stored: %+v", v, h.Spec.Harness)
		}
	}
	if h := decodeProfile(t, e.want(201, "POST", base, person("A111111"), strings.Replace(harness(`{}`), `"assistant"`, `"empty-harness"`, 1))); h.Spec.Harness != nil {
		t.Fatalf("{} is the default and is not stored: %+v", h.Spec.Harness)
	}
	p := decodeProfile(t, e.want(201, "POST", base, person("A111111"), sandbox(`{"preset":"standard"}`)))
	if empty := decodeProfile(t, e.want(201, "POST", base, person("A111111"), strings.Replace(sandbox(`{}`), `"assistant"`, `"empty-sandbox"`, 1))); p.Spec.Sandbox != nil || empty.Spec.Sandbox != nil {
		t.Fatalf("preset standard and {} are the default and are not stored: %+v %+v", p.Spec.Sandbox, empty.Spec.Sandbox)
	}
	if p.Status.Pending == nil || len(p.Status.Grants) != 2 || condOfV1(p.Status.Conditions, "PendingApproval").Reason != "AwaitingGrant" || condOfV1(p.Status.Conditions, "IdentityVerified").Type != "" {
		t.Fatalf("created: %+v", p.Status)
	}
	hashFor := map[string]string{}
	for _, g := range p.Status.Grants {
		hashFor[g.ServerRef.key()] = g.ContentHash
	}
	// The server's owner team sees an excerpt: only its own grant, no actors.
	ex := e.want(200, "GET", base+"/assistant", person("B444444"), "")
	if strings.Contains(ex, "copilot") || strings.Contains(ex, "submittedBy") || strings.Contains(ex, "dpia") || strings.Contains(ex, "A111111") {
		t.Fatalf("excerpt leaks another team's grant or actors: %s", ex)
	}
	// The platform team approves, so it reads the whole profile, its generations,
	// history and the team's list. A team with no grant on it still gets 404.
	if full := e.want(200, "GET", base+"/assistant", person("P999999"), ""); !strings.Contains(full, "submittedBy") || !strings.Contains(full, "copilot") {
		t.Fatalf("platform team must read the whole profile: %s", full)
	}
	e.want(200, "GET", base+"/assistant/generations/1", person("P999999"), "")
	e.want(200, "GET", base+"/assistant/history", person("P999999"), "")
	if l := e.want(200, "GET", base, person("P999999"), ""); !strings.Contains(l, "assistant") {
		t.Fatalf("platform team list: %s", l)
	}
	for _, path := range []string{"/assistant", "/assistant/generations/1", "/assistant/history", ""} {
		e.want(404, "GET", base+path, person("A222222"), "")
	}
	e.want(404, "GET", base+"/assistant/history", person("B444444"), "")
	e.want(404, "GET", base+"/assistant/generations/1", person("B444444"), "")
	inbox := e.want(200, "GET", apisPrefix+"/agentprofiles?awaitingApprovalBy=me", person("B444444"), "")
	if !strings.Contains(inbox, "kodeverk") || strings.Contains(inbox, "dolly") {
		t.Fatalf("inbox: %s", inbox)
	}
	// Only the server's owner team may grant; the profile team gets 403, others 404.
	e.wantReason(403, ReasonNotServerOwnerTeam, "POST", base+"/assistant/approval", person("A555555"), grantBody(1, "team-b/kodeverk", hashFor["team-b/kodeverk"]))
	e.want(404, "POST", base+"/assistant/approval", person("P999999"), grantBody(1, "team-b/kodeverk", hashFor["team-b/kodeverk"]))
	// A hash over another team's grant, or the whole spec, does not grant.
	e.wantReason(409, ReasonContentHashMismatch, "POST", base+"/assistant/approval", person("B444444"), grantBody(1, "team-b/kodeverk", hashFor["copilot/dolly"]))
	e.wantReason(409, ReasonContentHashMismatch, "POST", base+"/assistant/approval", person("B444444"), grantBody(1, "team-b/kodeverk", p.Status.Pending.ContentHash))
	// The submitter is also in copilot and cannot grant their own profile.
	e.wantReason(403, ReasonSelfApproval, "POST", base+"/assistant/approval", person("A111111"), grantBody(1, "copilot/dolly", hashFor["copilot/dolly"]))
	// Two-person rule on stable identity (#2634): the submitter's oid under another
	// NAVident, and the submitter's NAVident with another oid, are both refused.
	e.wantReason(403, ReasonSelfApproval, "POST", base+"/assistant/approval", person("C222222")+":C222222:"+testOid("A111111"), grantBody(1, "copilot/dolly", hashFor["copilot/dolly"]))
	e.wantReason(403, ReasonSelfApproval, "POST", base+"/assistant/approval", person("A111111")+":A111111:"+testOid("C222222"), grantBody(1, "copilot/dolly", hashFor["copilot/dolly"]))
	e.want(200, "POST", base+"/assistant/approval", person("B444444"), grantBody(1, "team-b/kodeverk", hashFor["team-b/kodeverk"]))
	e.wantReason(409, ReasonAlreadyGranted, "POST", base+"/assistant/approval", person("B555555"), grantBody(1, "team-b/kodeverk", hashFor["team-b/kodeverk"]))
	if ex2 := e.want(200, "GET", base+"/assistant", person("B555555"), ""); strings.Contains(ex2, "grantedBy") || strings.Contains(ex2, "B444444") {
		t.Fatalf("excerpt shows who granted: %s", ex2)
	}
	e.teamApprove(base+"/assistant", 1, p.Status.Pending.ContentHash)
	ex = e.want(200, "POST", base+"/assistant/approval", person("C222222"), grantBody(1, "copilot/dolly", hashFor["copilot/dolly"]))
	if strings.Contains(ex, "kodeverk") {
		t.Fatalf("the granting team's answer must be an excerpt: %s", ex)
	}
	p = decodeProfile(t, e.want(200, "GET", base+"/assistant", person("A555555"), ""))
	if p.Status.PublishedGeneration != 1 || condOfV1(p.Status.Conditions, "Ready").Status != "True" || p.Status.ExpiresAt == nil {
		t.Fatalf("all grants given must publish: %+v", p.Status)
	}
	// Every signed-in person sees which agent profiles use a server, by name only (#2981).
	if c := e.want(200, "GET", nsBase+"team-b/mcpservercatalogentries/kodeverk", person("P999999"), ""); !strings.Contains(c, `"consumers":[{"namespace":"aksel-studio","name":"assistant"}]`) || strings.Contains(c, seedClientID) {
		t.Fatalf("catalog consumers: %s", c)
	}
	// A server owner sees when the profile expires (#2696).
	if ex := decodeProfile(t, e.want(200, "GET", base+"/assistant", person("B444444"), "")); ex.Status.ExpiresAt == nil {
		t.Fatalf("excerpt must show expiresAt: %+v", ex.Status)
	}
	// A hidden profile costs a non-member the same one query as a missing one
	// (#2696): with audit_events gone, building the profile would fail with 500.
	hideTable(t, e.db, "audit_events", func() {
		e.want(404, "GET", base+"/assistant", person("A222222"), "")
		e.want(404, "GET", base+"/missing", person("A222222"), "")
	})
	// Profiles carry no app since #3756: a second profile with the same content is fine.
	e.want(201, "POST", base, person("A111111"), profileJSON("aksel-studio", "copy", "", "copilot/dolly=hent"))
	// A label change keeps the generation.
	full := decodeProfile(t, e.want(200, "GET", base+"/assistant", person("A555555"), ""))
	same := strings.Replace(profileJSON("aksel-studio", "assistant", full.Metadata.ResourceVersion, "team-b/kodeverk=lookup", "copilot/dolly=hent"), `"name":"assistant"`, `"name":"assistant","labels":{"x":"y"}`, 1)
	if q := decodeProfile(t, e.want(200, "PUT", base+"/assistant", person("A555555"), same)); q.Metadata.Generation != 1 || q.Status.Pending != nil {
		t.Fatalf("same spec must not make a generation: %+v", q.Metadata)
	}
	e.wantReason(409, ReasonStaleResourceVersion, "PUT", base+"/assistant", person("A555555"), same)
	// A server owner revokes only its own grant.
	e.want(200, "POST", base+"/assistant/revocation", person("B444444"), `{"reason":"x","serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"team-b","name":"kodeverk"}}`)
	e.want(404, "POST", base+"/assistant/revocation", person("B444444"), `{"reason":"x"}`)
	if c := e.want(200, "GET", nsBase+"team-b/mcpservercatalogentries/kodeverk", person("P999999"), ""); strings.Contains(c, "consumers") {
		t.Fatalf("a revoked grant is not a consumer: %s", c)
	}
	p = decodeProfile(t, e.want(200, "POST", base+"/assistant/revocation", person("P999999"), `{"reason":"incident"}`))
	if condOfV1(p.Status.Conditions, "Revoked").Reason != "RevokedByPlatform" {
		t.Fatalf("platform revoke: %+v", p.Status.Conditions)
	}
	ageAudit(t, e.db)
	if p = decodeProfile(t, e.want(200, "GET", base+"/assistant", person("A555555"), "")); condOfV1(p.Status.Conditions, "Revoked").Reason != "RevokedByPlatform" {
		t.Fatalf("platform revoke after prune: %+v", p.Status.Conditions)
	}
	e.noOidLeak()
}

// publishProfileWithPending publishes assistant gen 1 (copilot/dolly=hent)
// and leaves gen 2 (adding team-b/kodeverk=lookup) pending.
func publishProfileWithPending(e *apisEnv) (base string, gen1, gen2 AgentProfileV1) {
	e.t.Helper()
	e.publish("copilot", "dolly", "C222222", "hent")
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base = nsBase + "aksel-studio/agentprofiles/assistant"
	p := decodeProfile(e.t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "assistant", "", "copilot/dolly=hent")))
	e.teamApprove(base, 1, p.Status.Pending.ContentHash)
	e.want(200, "POST", base+"/approval", person("C222222"), grantBody(1, "copilot/dolly", p.Status.Grants[0].ContentHash))
	gen1 = decodeProfile(e.t, e.want(200, "GET", base, person("A555555"), ""))
	gen2 = decodeProfile(e.t, e.want(200, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", gen1.Metadata.ResourceVersion, "copilot/dolly=hent", "team-b/kodeverk=lookup")))
	return base, gen1, gen2
}

// Every full profile revoke blocks the generation and clears pending_generation
// with no opt-in flag; single-grant revoke does neither (#3151).
func TestRealPostgresRevokeProfileBlocksAndClearsPending(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	base, _, _ := publishProfileWithPending(e)

	// No opt-in block flag exists on profile revocation.
	e.wantReason(400, ReasonBadRequest, "POST", base+"/revocation", person("P999999"), `{"reason":"incident","block":true}`)
	e.wantReason(400, ReasonBadRequest, "POST", base+"/revocation", person("P999999"), `{"reason":"incident","block":false}`)

	// Single-grant revoke leaves the profile generation unblocked and pending intact.
	e.want(200, "POST", base+"/revocation", person("C222222"), `{"reason":"pause grant","serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"copilot","name":"dolly"}}`)
	var blocked bool
	var pending *int
	if err := e.db.pool.QueryRow(ctx, `SELECT g.blocked, r.pending_generation
		FROM agent_profile_resources r
		JOIN agent_profile_generations g ON g.namespace = r.namespace AND g.name = r.name AND g.generation = 1
		WHERE r.namespace = 'aksel-studio' AND r.name = 'assistant'`).Scan(&blocked, &pending); err != nil {
		t.Fatal(err)
	}
	if blocked || pending == nil || *pending != 2 {
		t.Fatalf("single-grant revoke changed block/pending: blocked=%v pending=%v", blocked, pending)
	}

	// Full profile revoke sets blocked=true and clears pending_generation.
	e.want(200, "POST", base+"/revocation", person("P999999"), `{"reason":"incident"}`)
	if err := e.db.pool.QueryRow(ctx, `SELECT g.blocked, r.pending_generation
		FROM agent_profile_resources r
		JOIN agent_profile_generations g ON g.namespace = r.namespace AND g.name = r.name AND g.generation = 1
		WHERE r.namespace = 'aksel-studio' AND r.name = 'assistant'`).Scan(&blocked, &pending); err != nil {
		t.Fatal(err)
	}
	if !blocked || pending != nil {
		t.Fatalf("full revoke must block gen 1 and clear pending: blocked=%v pending=%v", blocked, pending)
	}
	var auditBlocked bool
	if err := e.db.pool.QueryRow(ctx, `SELECT (detail->>'blocked')::boolean FROM audit_events
		WHERE action = 'agent_profile_revoked' AND namespace = 'aksel-studio' AND name = 'assistant'
		ORDER BY id DESC LIMIT 1`).Scan(&auditBlocked); err != nil || !auditBlocked {
		t.Fatalf("agent_profile_revoked audit must record blocked=true: %v %v", auditBlocked, err)
	}

	// Resubmitting the revoked content is refused with ContentBlocked.
	cur := decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	e.wantReason(422, ReasonContentBlocked, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", cur.Metadata.ResourceVersion, "copilot/dolly=hent"))

	// Restarting with different content succeeds and lifts Revoked.
	gen3 := decodeProfile(t, e.want(200, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", cur.Metadata.ResourceVersion, "team-b/kodeverk=lookup")))
	e.teamApprove(base, int(gen3.Metadata.Generation), gen3.Status.Pending.ContentHash)
	e.want(200, "POST", base+"/approval", person("B444444"), grantBody(int(gen3.Metadata.Generation), "team-b/kodeverk", gen3.Status.Grants[0].ContentHash))
	pub := decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	if pub.Status.PublishedGeneration != int(gen3.Metadata.Generation) || condOfV1(pub.Status.Conditions, "Revoked").Status != "False" {
		t.Fatalf("restart with new content must publish: %+v", pub.Status)
	}

	// Owner-team full revoke also blocks the published generation and clears pending.
	e.want(200, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", pub.Metadata.ResourceVersion, "copilot/dolly=hent", "team-b/kodeverk=lookup"))
	e.want(200, "POST", base+"/revocation", person("A555555"), `{"reason":"owner stop"}`)
	if err := e.db.pool.QueryRow(ctx, `SELECT g.blocked, r.pending_generation
		FROM agent_profile_resources r
		JOIN agent_profile_generations g ON g.namespace = r.namespace AND g.name = r.name AND g.generation = $1
		WHERE r.namespace = 'aksel-studio' AND r.name = 'assistant'`, int(gen3.Metadata.Generation)).Scan(&blocked, &pending); err != nil {
		t.Fatal(err)
	}
	if !blocked || pending != nil {
		t.Fatalf("owner full revoke must block gen %d and clear pending: blocked=%v pending=%v", gen3.Metadata.Generation, blocked, pending)
	}
}

// Rows revoked by older versions (blocked=false, revoked_at NULL, or empty
// spec_hash) fail closed on resubmit (#3151).
func TestRealPostgresRevokeProfileLegacyRowBlocked(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	base, _, _ := publishProfileWithPending(e)
	e.want(200, "POST", base+"/revocation", person("P999999"), `{"reason":"incident"}`)
	cur := decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))

	// Older version set revoked_at without blocked=true; stays blocked even after restart lifts r.revoked.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET blocked = false WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 1`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonContentBlocked, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", cur.Metadata.ResourceVersion, "copilot/dolly=hent"))
	gen3 := decodeProfile(t, e.want(200, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", cur.Metadata.ResourceVersion, "team-b/kodeverk=lookup")))
	e.teamApprove(base, int(gen3.Metadata.Generation), gen3.Status.Pending.ContentHash)
	e.want(200, "POST", base+"/approval", person("B444444"), grantBody(int(gen3.Metadata.Generation), "team-b/kodeverk", gen3.Status.Grants[0].ContentHash))
	pub := decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	if pub.Status.PublishedGeneration != int(gen3.Metadata.Generation) {
		t.Fatalf("restart must publish before the block check: %+v", pub.Status)
	}
	e.wantReason(422, ReasonContentBlocked, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", pub.Metadata.ResourceVersion, "copilot/dolly=hent"))

	// Restore revoked state on gen 1 to test remaining legacy/corrupt row shapes.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_resources SET published_generation = 1, pending_generation = NULL, revoked = true WHERE namespace = 'aksel-studio' AND name = 'assistant'`); err != nil {
		t.Fatal(err)
	}
	cur = decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))

	// Older/broken row has r.revoked=true with neither blocked nor revoked_at set.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET revoked_at = NULL WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 1`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonContentBlocked, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", cur.Metadata.ResourceVersion, "copilot/dolly=hent"))

	// Empty spec_hash on a blocked/revoked generation fails closed even for different content.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET spec_hash = '' WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 1`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonContentBlocked, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", cur.Metadata.ResourceVersion, "team-b/kodeverk=lookup"))

	// A hash outside the canon prefix on a revoked generation blocks any content.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET spec_hash = 'x:sha256:other' WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 1`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonContentBlocked, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", cur.Metadata.ResourceVersion, "team-b/kodeverk=lookup"))

	// A malformed hash with the current prefix blocks any content.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET spec_hash = 'v1:sha256:' WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 1`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonContentBlocked, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", cur.Metadata.ResourceVersion, "team-b/kodeverk=lookup"))

	// A spec that does not decode fails closed even for different content.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET spec_hash = 'v1:sha256:`+strings.Repeat("0", 64)+`', spec = '{"grants":"bad"}'::jsonb WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 1`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonContentBlocked, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", cur.Metadata.ResourceVersion, "team-b/kodeverk=lookup"))
}

// grantProfile refuses blocked content even if a pending generation exists
// after revocation (for example written by an older pod during rollout) (#3151).
func TestRealPostgresGrantProfileRefusesBlockedContent(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	base, _, _ := publishProfileWithPending(e)
	e.want(200, "POST", base+"/revocation", person("P999999"), `{"reason":"incident"}`)

	// Insert a post-revoke pending generation (gen 3) copying gen 1's blocked content.
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash,
		submitted_by, submitted_by_kind, submitted_by_oid, grant_hashes, created_at)
		SELECT namespace, name, 3, spec, spec_hash, submitted_by, submitted_by_kind, submitted_by_oid,
		grant_hashes, clock_timestamp() + interval '1 second'
		FROM agent_profile_generations WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_resources SET pending_generation = 3 WHERE namespace = 'aksel-studio' AND name = 'assistant'`); err != nil {
		t.Fatal(err)
	}
	cur := decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	grantHash := cur.Status.Grants[0].ContentHash
	e.wantReason(422, ReasonContentBlocked, "POST", base+"/approval", person("C222222"), grantBody(3, "copilot/dolly", grantHash))

	// Also refused when the revoked generation came from an older version (blocked=false, revoked_at set).
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET blocked = false WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 1`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonContentBlocked, "POST", base+"/approval", person("C222222"), grantBody(3, "copilot/dolly", grantHash))

	// A pending generation with an empty spec_hash fails closed.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET spec_hash = '' WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 3`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(409, ReasonContentHashMismatch, "POST", base+"/approval", person("C222222"), grantBody(3, "copilot/dolly", grantHash))
}

// grantProfile refuses a pending generation created at or before the latest
// revoke, including legacy rows where pending_generation stayed set or
// revoked_at is NULL (#3151).
func TestRealPostgresGrantProfileRefusesPreRevokePending(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	base, _, gen2 := publishProfileWithPending(e)
	e.want(200, "POST", base+"/revocation", person("P999999"), `{"reason":"incident"}`)

	hashFor := map[string]string{}
	for _, g := range gen2.Status.Grants {
		hashFor[g.ServerRef.key()] = g.ContentHash
	}

	// Simulate an older version that left pending_generation=2 set on revoke.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_resources SET pending_generation = 2 WHERE namespace = 'aksel-studio' AND name = 'assistant'`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(409, ReasonProfileRevoked, "POST", base+"/approval", person("B444444"), grantBody(2, "team-b/kodeverk", hashFor["team-b/kodeverk"]))

	// Exact tie: created_at == max(revoked_at) is also refused.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations g SET created_at = r.revoked_at
		FROM agent_profile_generations r
		WHERE g.namespace = 'aksel-studio' AND g.name = 'assistant' AND g.generation = 2
		  AND r.namespace = g.namespace AND r.name = g.name AND r.generation = 1`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(409, ReasonProfileRevoked, "POST", base+"/approval", person("B444444"), grantBody(2, "team-b/kodeverk", hashFor["team-b/kodeverk"]))

	// Even if resource.revoked is false, a pending generation at or before max(revoked_at) is refused.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_resources SET revoked = false WHERE namespace = 'aksel-studio' AND name = 'assistant'`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(409, ReasonProfileRevoked, "POST", base+"/approval", person("B444444"), grantBody(2, "team-b/kodeverk", hashFor["team-b/kodeverk"]))

	// Legacy/corrupt row: revoked=true with NULL revoked_at fails closed even if created_at is in the future.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_resources SET revoked = true WHERE namespace = 'aksel-studio' AND name = 'assistant'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET revoked_at = NULL WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET created_at = now() + interval '1 hour' WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 2`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(409, ReasonProfileRevoked, "POST", base+"/approval", person("B444444"), grantBody(2, "team-b/kodeverk", hashFor["team-b/kodeverk"]))

	// Multi-revoke legacy/corrupt row: gen 1 has an old revoked_at, gen 2 is published
	// and revoked=true without revoked_at on gen 2, and gen 3 (different content) was
	// created after gen 1's revoke.
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET revoked_at = now() - interval '1 hour' WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 1`); err != nil {
		t.Fatal(err)
	}
	cur := decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	gen3 := decodeProfile(t, e.want(200, "PUT", base, person("A111111"), profileJSON("aksel-studio", "assistant", cur.Metadata.ResourceVersion, "team-b/kodeverk=lookup")))
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO agent_profile_team_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid)
		SELECT namespace, name, generation, spec_hash, 'A555555', $1::uuid FROM agent_profile_generations
		WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 2 ON CONFLICT DO NOTHING`, testOid("A555555")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_resources SET published_generation = 2, pending_generation = $1, revoked = true WHERE namespace = 'aksel-studio' AND name = 'assistant'`, int(gen3.Metadata.Generation)); err != nil {
		t.Fatal(err)
	}
	e.wantReason(409, ReasonProfileRevoked, "POST", base+"/approval", person("B444444"), grantBody(int(gen3.Metadata.Generation), "team-b/kodeverk", gen3.Status.Grants[0].ContentHash))
}

func TestRealPostgresSeededProfileNeedsPerson(t *testing.T) {
	e := newApisEnv(t)
	e.publish("copilot", "dolly", "C222222", "hent")
	var p AgentProfile
	if err := json.Unmarshal([]byte(fixture(t)), &p); err != nil {
		t.Fatal(err)
	}
	p.Grants[0].Tools = []string{"hent"}
	if err := e.db.seedProfileV1(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if err := e.db.seedProfileV1(context.Background(), p); err != nil {
		t.Fatalf("seeding twice must be a no-op: %v", err)
	}
	got := decodeProfile(t, e.want(200, "GET", nsBase+"aksel-studio/agentprofiles/studio-assistant", person("A555555"), ""))
	if got.Status.Pending.SubmittedBy.Kind != "System" || !resubmitRequired(got) {
		t.Fatalf("seeded submitter: %+v", got.Status.Pending.SubmittedBy)
	}
	// The granting team sees the flag too, on GET and in its inbox.
	if ex := decodeProfile(t, e.want(200, "GET", nsBase+"aksel-studio/agentprofiles/studio-assistant", person("C222222"), "")); !resubmitRequired(ex) || len(ex.Status.Conditions) != 1 {
		t.Fatalf("excerpt drops ResubmitRequired or shows more: %+v", ex.Status)
	}
	if inbox := e.want(200, "GET", apisPrefix+"/agentprofiles?awaitingApprovalBy=me", person("C222222"), ""); !strings.Contains(inbox, `{"type":"ResubmitRequired","status":"True","reason":"SubmitterNotPerson"`) {
		t.Fatalf("inbox drops ResubmitRequired: %s", inbox)
	}
	e.wantReason(403, ReasonSubmitterNotPerson, "POST", nsBase+"aksel-studio/agentprofiles/studio-assistant/approval", person("C222222"), grantBody(1, "copilot/dolly", got.Status.Grants[0].ContentHash))
	// The real reason comes before a hash conflict, so the granter knows what to do.
	e.wantReason(403, ReasonSubmitterNotPerson, "POST", nsBase+"aksel-studio/agentprofiles/studio-assistant/approval", person("C222222"), grantBody(1, "copilot/dolly", "v1:sha256:00"))
	// Even with an oid, kind System never counts as a person.
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_generations SET submitted_by_oid = $1::uuid`, testOid("A555555")); err != nil {
		t.Fatal(err)
	}
	e.wantReason(403, ReasonSubmitterNotPerson, "POST", nsBase+"aksel-studio/agentprofiles/studio-assistant/approval", person("C222222"), grantBody(1, "copilot/dolly", got.Status.Grants[0].ContentHash))
}

// readme and tool descriptions come back byte for byte, and a person's
// pending profile does not need resubmitting.
func TestRealPostgresServerReadmeRoundTrip(t *testing.T) {
	e := newApisEnv(t)
	readme := "# Dolly\n\n<script>alert(1)</script> [x](javascript:alert(1))\n"
	body := strings.Replace(serverJSON("team-a", "svc", "", "a", "b"), `"allowedTools"`, `"readme":`+strconv.Quote(readme)+`,"tools":[{"name":"b","description":"Henter <b>b</b>"}],"allowedTools"`, 1)
	e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), body)
	m := decodeServer(t, e.want(200, "GET", nsBase+"team-a/mcpservers/svc", person("A222222"), ""))
	if p := m.Status.Pending; p == nil || p.Spec.Readme != readme || len(p.Spec.Tools) != 1 || p.Spec.Tools[0].Description != "Henter <b>b</b>" {
		t.Fatalf("round trip: %+v", m.Status.Pending)
	}
	e.want(422, "POST", nsBase+"team-a/mcpservers", person("A111111"), strings.Replace(serverJSON("team-a", "big", "", "a"), `"allowedTools"`, `"readme":"`+strings.Repeat("x", maxReadmeBytes+1)+`","allowedTools"`, 1))
	e.publish("copilot", "dolly", "C222222", "hent")
	e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A555555"), profileJSON("aksel-studio", "p", "", "copilot/dolly=hent"))
	if got := decodeProfile(t, e.want(200, "GET", nsBase+"aksel-studio/agentprofiles/p", person("A555555"), "")); got.Status.Pending == nil || resubmitRequired(got) {
		t.Fatalf("a person's draft needs no resubmit: %+v", got.Status)
	}
}

// A server team that is not granted anything on a profile gets the same 404
// as for a profile that does not exist, before any state shows.
func TestRealPostgresGrantActionsDoNotLeakProfiles(t *testing.T) {
	e := newApisEnv(t)
	e.publish("copilot", "dolly", "C222222", "hent")
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base := nsBase + "aksel-studio/agentprofiles/"
	e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "assistant", "", "copilot/dolly=hent"))
	ref := `{"group":"fleet.nav.no","kind":"MCPServer","namespace":"team-b","name":"kodeverk"}`
	for _, name := range []string{"assistant", "missing"} {
		for path, body := range map[string]string{
			"/approval":   grantBody(9, "team-b/kodeverk", "v1:sha256:00"),
			"/revocation": `{"reason":"x","serverRef":` + ref + `}`,
		} {
			code, out := e.do("POST", base+name+path, person("B444444"), body)
			if code != 404 || !strings.Contains(out, `"reason":"NotFound"`) {
				t.Errorf("%s%s: want 404, got %d %s", name, path, code, out)
			}
		}
	}
}

// Publishing re-checks every grant: one whose server was revoked after it
// was given stops the profile.
func TestRealPostgresPublishRechecksEveryGrant(t *testing.T) {
	e := newApisEnv(t)
	e.publish("copilot", "dolly", "C222222", "hent")
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base := nsBase + "aksel-studio/agentprofiles"
	p := decodeProfile(t, e.want(201, "POST", base, person("A111111"), profileJSON("aksel-studio", "assistant", "", "copilot/dolly=hent", "team-b/kodeverk=lookup")))
	h := map[string]string{}
	for _, g := range p.Status.Grants {
		h[g.ServerRef.key()] = g.ContentHash
	}
	e.want(200, "POST", base+"/assistant/approval", person("B444444"), grantBody(1, "team-b/kodeverk", h["team-b/kodeverk"]))
	after := decodeProfile(t, e.want(200, "GET", base+"/assistant", person("A555555"), ""))
	if after.Metadata.ResourceVersion == p.Metadata.ResourceVersion {
		t.Fatal("a grant must move resourceVersion")
	}
	e.want(200, "POST", nsBase+"team-b/mcpservers/kodeverk/revocation", person("B444444"), `{"reason":"x"}`)
	// Republishing the server does not bring the old grant back.
	srv := decodeServer(t, e.want(200, "GET", nsBase+"team-b/mcpservers/kodeverk", person("B444444"), ""))
	srv = decodeServer(t, e.want(200, "PUT", nsBase+"team-b/mcpservers/kodeverk", person("B444444"), serverJSON("team-b", "kodeverk", srv.Metadata.ResourceVersion, "lookup")))
	e.want(200, "POST", nsBase+"team-b/mcpservers/kodeverk/approval", person("P999999"), approval(int(srv.Metadata.Generation), srv.Status.Pending.ContentHash))
	e.teamApprove(base+"/assistant", 1, p.Status.Pending.ContentHash)
	if code, out := e.do("POST", base+"/assistant/approval", person("C222222"), grantBody(1, "copilot/dolly", h["copilot/dolly"])); code == 200 {
		t.Fatalf("published with a grant on a revoked server: %s", out)
	}
}

// hideTable renames table while f runs, so a test can prove a path never reads it.
func hideTable(t *testing.T, db *DB, table string, f func()) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.pool.Exec(ctx, `ALTER TABLE `+table+` RENAME TO hidden_`+table); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.pool.Exec(ctx, `ALTER TABLE hidden_`+table+` RENAME TO `+table); err != nil {
			t.Fatal(err)
		}
	}()
	f()
}

// A pending update that drops a team's grant hides the profile from that team
// at the precheck, as excerpt does, without building it first (#2696).
func TestRealPostgresProfilePrecheckFollowsPending(t *testing.T) {
	e := newApisEnv(t)
	e.publish("copilot", "dolly", "C222222", "hent")
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base := nsBase + "aksel-studio/agentprofiles"
	p := decodeProfile(t, e.want(201, "POST", base, person("A111111"), profileJSON("aksel-studio", "assistant", "", "copilot/dolly=hent", "team-b/kodeverk=lookup")))
	e.teamApprove(base+"/assistant", 1, p.Status.Pending.ContentHash)
	for _, g := range p.Status.Grants {
		owner := map[string]string{"copilot/dolly": "C222222", "team-b/kodeverk": "B444444"}[g.ServerRef.key()]
		e.want(200, "POST", base+"/assistant/approval", person(owner), grantBody(1, g.ServerRef.key(), g.ContentHash))
	}
	full := decodeProfile(t, e.want(200, "GET", base+"/assistant", person("A555555"), ""))
	if full.Status.PublishedGeneration != 1 {
		t.Fatalf("fixture must be published: %+v", full.Status)
	}
	e.want(200, "PUT", base+"/assistant", person("A555555"), profileJSON("aksel-studio", "assistant", full.Metadata.ResourceVersion, "copilot/dolly=hent"))
	hideTable(t, e.db, "audit_events", func() {
		e.want(404, "GET", base+"/assistant", person("B444444"), "")
	})
}

// An approver without an oid is refused before the two-person rule compares
// oids, not left to the uuid cast in the UPDATE (#2879).
func TestRealPostgresApproveNeedsApproverOid(t *testing.T) {
	e := newApisEnv(t)
	m := decodeServer(t, e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), serverJSON("team-a", "svc", "", "t")))
	err := e.db.approveServer(context.Background(), caller{Ident: "A222222"}, "platform", "team-a", "svc", 1, m.Status.Pending.ContentHash)
	if se, ok := errors.AsType[*statusError](err); !ok || se.code != http.StatusForbidden {
		t.Fatalf("approver without oid: %v", err)
	}
}

// spec.toolRisk survives the Postgres round trip into the routes snapshot. A
// legacy version without it has no tool_risk (every tool counts as write), and
// a malformed stored value fails the build and keeps the previous snapshot.
func TestRealPostgresToolRiskSnapshot(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	body := strings.Replace(serverJSON("team-a", "svc", "", "a", "b"), `"allowedTools"`, `"toolRisk":{"a":"read"},"allowedTools"`, 1)
	m := decodeServer(t, e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), body))
	e.want(200, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
	e.publish("team-a", "legacy", "A111111", "c")
	body = strings.Replace(serverJSON("team-a", "dflt", "", "a", "b"), `"allowedTools"`, `"defaultRisk":"propose","toolRisk":{"a":"write"},"allowedTools"`, 1)
	m = decodeServer(t, e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), body))
	e.want(200, "POST", nsBase+"team-a/mcpservers/dflt/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
	if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET spec = spec - 'toolRisk' WHERE name = 'legacy'`); err != nil {
		t.Fatal(err)
	}
	snap, err := e.srv.resolve(ctx, "routes")
	if err != nil {
		t.Fatal(err)
	}
	var items []struct {
		Path     string            `json:"path"`
		ToolRisk map[string]string `json:"tool_risk"`
	}
	if err = json.Unmarshal(snap.Items, &items); err != nil {
		t.Fatalf("%v: %s", err, snap.Items)
	}
	got := map[string]map[string]string{}
	for _, it := range items {
		got[it.Path] = it.ToolRisk
	}
	if r, ok := got["/mcp/team-a/svc"]; !ok || len(r) != 1 || r["a"] != "read" {
		t.Errorf("svc toolRisk lost: %s", snap.Items)
	}
	if r := got["/mcp/team-a/dflt"]; len(r) != 2 || r["a"] != "write" || r["b"] != "propose" {
		t.Errorf("dflt must carry resolved risk per tool: %s", snap.Items)
	}
	if r, ok := got["/mcp/team-a/legacy"]; !ok || r != nil {
		t.Errorf("legacy row must have no tool_risk: %s", snap.Items)
	}

	if _, err = e.db.pool.Exec(ctx, `UPDATE server_versions SET spec = jsonb_set(spec, '{toolRisk}', '"read"') WHERE name = 'svc'`); err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.Publish(ctx, "routes", buildSnapshot); err == nil || !strings.Contains(err.Error(), "spec.toolRisk") {
		t.Errorf("malformed toolRisk must fail the build: %v", err)
	}
	kept, err := e.srv.resolve(ctx, "routes")
	if err != nil || kept.Generation != snap.Generation || kept.ETag != snap.ETag {
		t.Errorf("previous snapshot must be kept: %v %+v", err, kept)
	}
}

// fakeApps is a team directory that can also list Nais applications.
type fakeApps struct {
	staticTeams
	apps []auth.TeamApp
	err  error
}

func (f fakeApps) Apps(context.Context, string) ([]auth.TeamApp, error) { return f.apps, f.err }

func TestListTeamApps(t *testing.T) {
	ct := fakeApps{apps: []auth.TeamApp{{Name: "a-mcp", Environment: "dev-gcp"}}}
	call := func(teams auth.TeamDirectory, c caller) (int, string, error) {
		r := httptest.NewRequest("GET", nsBase+"team-a/apps", nil)
		r.SetPathValue("namespace", "team-a")
		w := httptest.NewRecorder()
		err := listTeamApps(teams)(w, r, c, nil)
		return w.Code, w.Body.String(), err
	}
	code, body, err := call(ct, caller{Teams: []string{"team-a"}})
	if err != nil || code != 200 || !strings.Contains(body, `"a-mcp"`) || !strings.Contains(body, `"TeamAppList"`) {
		t.Fatalf("member: %d %s %v", code, body, err)
	}
	if _, _, err = call(ct, caller{Teams: []string{"team-b"}}); err != errV1NotFound {
		t.Fatalf("non-member must get 404, got %v", err)
	}
	_, _, err = call(staticTeams{"team-a": {"x@nav.no"}}, caller{Teams: []string{"team-a"}})
	if se, ok := err.(*statusError); !ok || se.code != http.StatusServiceUnavailable {
		t.Fatalf("no Console must be 503, got %v", err)
	}
}

// A Console failure is logged, never answered: the 503 body holds only the generic message.
func TestListTeamAppsHidesConsoleError(t *testing.T) {
	const secret = "kari.nordmann@nav.no is not allowed"
	r := httptest.NewRequest("GET", nsBase+"team-a/apps", nil)
	r.SetPathValue("namespace", "team-a")
	w := httptest.NewRecorder()
	err := listTeamApps(fakeApps{err: errors.New("nais console: " + secret)})(w, r, caller{Teams: []string{"team-a"}}, nil)
	if err == nil {
		t.Fatal("want error")
	}
	writeStatus(w, r, "", err)
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "kari") || strings.Contains(w.Body.String(), "allowed") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

// staticTeams is a test team directory: team -> member ids.
type staticTeams map[string][]string

func (s staticTeams) IsMember(_ context.Context, team, id string) (bool, error) {
	return has(s[team], id), nil
}

func (s staticTeams) Teams(_ context.Context, id string) ([]string, error) {
	out := []string{}
	for team, members := range s {
		if has(members, id) {
			out = append(out, team)
		}
	}
	slices.Sort(out)
	return out, nil
}

func has(members []string, id string) bool {
	return slices.ContainsFunc(members, func(m string) bool { return strings.EqualFold(m, id) })
}

// The name claim of the caller's own token is stored on a write and returned
// with the team; a person with no stored name has only the team. The NAVident is never sent.
func TestRealPostgresActorDisplayName(t *testing.T) {
	e := newApisEnv(t)
	named := `claims:{"azp":"` + adminID + `","NAVident":"A111111","preferred_username":"A111111","tid":"` + testTenant + `","oid":"` + testOid("A111111") + `","name":"Kari-Testesen"}`
	m := decodeServer(t, e.want(201, "POST", nsBase+"team-a/mcpservers", named, serverJSON("team-a", "svc", "", "t")))
	if got := m.Status.Pending.SubmittedBy; got.Name != "" || got.DisplayName != "Kari-Testesen" || got.Team != "team-a" {
		t.Fatalf("submitter: %+v", got)
	}
	m = decodeServer(t, e.want(200, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)))
	if got := m.Status.ApprovedBy; got.Name != "" || got.DisplayName != "" || got.Team != "platform" {
		t.Fatalf("approver without a name claim has only the team: %+v", got)
	}
	out := e.want(200, "GET", nsBase+"team-a/mcpservers/svc/history", person("A111111"), "")
	if !strings.Contains(out, `"displayName":"Kari-Testesen","team":"team-a"`) {
		t.Fatalf("history: %s", out)
	}
}

func resubmitRequired(p AgentProfileV1) bool {
	return slices.ContainsFunc(p.Status.Conditions, func(c Condition) bool { return c.Type == "ResubmitRequired" && c.Status == "True" })
}
