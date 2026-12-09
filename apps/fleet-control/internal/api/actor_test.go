package api

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// getRoutes is every GET pattern under apisPrefix: the apis.go loops, read from source like
// checkAPIsPatterns does, and the operator rows of routeTable.
func getRoutes(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile("apis.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range regexp.MustCompile(`"GET " \+ (apisPrefix|ns) \+ "([^"]*)"`).FindAllStringSubmatch(string(src), -1) {
		if m[1] == "ns" {
			m[2] = "/namespaces/{namespace}/" + m[2]
		}
		out = append(out, apisPrefix+m[2])
	}
	for p := range routeTable {
		if path, ok := strings.CutPrefix(p, "GET "); ok && strings.HasPrefix(path, apisPrefix) {
			out = append(out, path)
		}
	}
	return out
}

// identInAnswer is identInDetail, but not inside a longer token: a random uid or hash such as
// "e537872e-..." holds a letter and six digits followed by a letter, and failed ~1 in 8 runs.
// The production filter stays the wider identInDetail, which fails closed.
var identInAnswer = regexp.MustCompile(`(?:^|[^A-Za-z0-9])[A-Za-z][0-9]{6}(?:$|[^A-Za-z0-9])`)

// checkActors fails on anything in body that looks like a NAVident or a person's oid, and on a User
// Actor with a name or with neither displayName nor team.
func checkActors(t *testing.T, where, body string) {
	t.Helper()
	for _, re := range []*regexp.Regexp{identLike, identInAnswer} {
		if m := re.FindString(body); m != "" {
			t.Errorf("%s: answer holds an ident or oid (%q): %s", where, m, body)
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if x["kind"] == "User" {
				if _, ok := x["name"]; ok {
					t.Errorf("%s: User Actor has a name: %v", where, x)
				}
				if x["displayName"] == nil && x["team"] == nil {
					t.Errorf("%s: User Actor has neither displayName nor team: %v", where, x)
				}
			}
			for _, y := range x {
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	var v any
	_ = json.Unmarshal([]byte(body), &v)
	walk(v)
}

// #3717 point 4: no list or get answer carries a NAVident or oid. Every GET route must answer 200
// at least once, so a new route is covered or the test fails.
func TestRealPostgresNoIdentInAnyAnswer(t *testing.T) {
	e := newWBEnv(t)
	e.publishBinding("b1", studioWL)
	m := decodeServer(t, e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), serverJSON("team-a", "svc", "", "t")))
	e.want(200, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
	e.exec(`INSERT INTO runtime_bindings (name, client_id, teams, state, proposed_by, decided_by, decided_at, approved_at)
		VALUES ('rb', 'rb', '{team-a}', 'approved', 'P999999', 'C222222', now(), now())`)
	e.awaitOperator("auto")
	e.exec(`INSERT INTO agent_profile_operator_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid)
		VALUES ('aksel-studio', 'assistant', 1, 'v1:x', 'O777777', '` + testOid("O777777") + `')`)
	// Kind unknown (before 005) and an ident nested in detail: the Actor is left out and the value dropped.
	e.exec(`INSERT INTO audit_events (actor, action, namespace, name, resource_kind, detail)
		VALUES ('A111111', 'metadata_updated', 'aksel-studio', 'b1', 'WorkloadBinding', '{"annotations":{"owner":"kari A222222"},"list":["x_A333333"]}')`)
	// A stored name that is itself an ident is free text that must not pass through.
	e.exec(`INSERT INTO runtime_kill_switches (scope, reason, set_by, set_by_operator) VALUES ('team:team-a', 'test', 'P999999', true)`)
	e.exec(`INSERT INTO person_names (ident, name) VALUES ('A555555', 'Kari_A555555')`)
	// An Autonomous agentøkt of team-a with one event and one input request, so its content routes answer 200.
	if _, err := e.db.pool.Exec(t.Context(), `WITH s AS (INSERT INTO agent_sessions (namespace, name, profile_namespace, profile_name, profile_generation, message, created_by, orderer, person_oid,
			trace_id, idle_expires_at, expires_at, runs, last_event_id, created_by_azp, visibility)
		VALUES ('team-a', 'svc', 'team-a', 'p', 1, '{"text":"hei"}', $1::jsonb, $1::jsonb, $2::text, md5('svc'), now() + interval '7 days', now() + interval '30 days', 1, 1, $3, 'Team') RETURNING uid),
		r AS (INSERT INTO agent_runs (session_uid, n, trigger, profile_generation, deadline, state) SELECT uid, 1, 'Create', 1, now(), 'Succeeded' FROM s RETURNING uid, session_uid),
		ev AS (INSERT INTO agent_session_events (session_uid, id, type, source, data) SELECT uid, 1, 'message.completed', 'Fleet', '{"role":"user","text":"hei"}' FROM s)
		INSERT INTO agent_input_requests (id, session_uid, run_uid, profile_generation, arguments_hash, approver_policy, server, route, tool, arguments, state, decided_by)
		SELECT 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', session_uid, uid, 1, repeat('a', 64), 'ProfileTeam', 'copilot/dolly', 'https://dolly.example/mcp', 'opprett', '{}', 'Approved', $1::jsonb FROM r`,
		`{"kind":"User","team":"team-a","oid":"`+testOid("A111111")+`"}`, nil, adminID); err != nil {
		t.Fatal(err)
	}
	e.submitBinding(201, "b2", "", "assistant", "dev-gcp:aksel-studio:twin-api")
	e.srv.githubOrgID = testOrgID
	e.want(201, "POST", nsBase+"team-a/repositorybindings", person("A111111"), bindingJSON("team-a", "svc", 101, testOrgID))

	// whoami is the caller's own identity by design.
	skip := map[string]string{apisPrefix + "/whoami": "own identity"}
	// Still scanned, but need not answer 200: their types hold no Actor.
	no200 := map[string]bool{
		apisPrefix + "/namespaces/{namespace}/apps": true,
	}
	query := map[string][]string{apisPrefix + "/agentprofiles": {"?awaitingOperatorApproval=true", "?awaitingApprovalBy=me"}}
	values := map[string][]string{"{namespace}": {"team-a", "aksel-studio"}, "{name}": {"svc", "assistant", "auto", "b1", "b2", "rb"}, "{n}": {"1"}, "{id}": {"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}, "{run}": {"svc-r1"}}
	toks := []string{person("A111111"), person("A555555"), appOpTok}
	if out := e.want(200, "GET", wbBase+"/b1/history", person("A111111"), ""); !strings.Contains(out, `"action":"metadata_updated","detail":{"annotations":{},"list":[]}`) || strings.Contains(out, `"actor":{"kind":""`) {
		t.Errorf("unknown kind or nested ident: %s", out)
	}
	if out := e.want(200, "GET", nsBase+"aksel-studio/agentprofiles/assistant", person("A555555"), ""); !strings.Contains(out, `"operatorApprovedBy":{"kind":"User","team":"platform"}`) {
		t.Errorf("operator approval: %s", out)
	}
	for _, route := range getRoutes(t) {
		if skip[route] != "" {
			continue
		}
		paths := []string{route}
		for k, vs := range values {
			var next []string
			for _, p := range paths {
				if !strings.Contains(p, k) {
					next = append(next, p)
					continue
				}
				for _, v := range vs {
					next = append(next, strings.ReplaceAll(p, k, v))
				}
			}
			paths = next
		}
		ok := false
		for _, p := range paths {
			for _, q := range append([]string{""}, query[route]...) {
				for _, tok := range toks {
					code, body := e.do("GET", strings.TrimSuffix(p, "{$}")+q, tok, "")
					ok = ok || code == 200
					checkActors(t, fmt.Sprintf("GET %s%s", p, q), body)
				}
			}
		}
		if !ok && !no200[route] {
			t.Errorf("GET %s never answered 200: seed it here", route)
		}
	}
}

func TestCheckActorsCatches(t *testing.T) {
	for _, body := range []string{
		`{"actor":{"kind":"User","name":"A123456"}}`,
		`{"actor":{"kind":"User","name":"kari"}}`,
		`{"actor":{"kind":"User"}}`,
		`{"detail":{"submittedBy":"A123456"}}`,
		`{"displayName":"Kari_a123456"}`,
		`{"detail":{"list":[{"by":"x.a123456"}]}}`,
	} {
		ft := &testing.T{}
		checkActors(ft, "x", body)
		if !ft.Failed() {
			t.Errorf("%s passed", body)
		}
	}
	// Random hex in a uid or hash is not an ident.
	for _, body := range []string{
		`{"uid":"e537872e-0463-40ce-aacc-d14bf0ed0b14"}`,
		`{"contentHash":"v1:sha256:a123456b3803301c"}`,
	} {
		ft := &testing.T{}
		checkActors(ft, "x", body)
		if ft.Failed() {
			t.Errorf("%s failed", body)
		}
	}
}

// A grant in history is credited to the server's team, not the profile's.
func TestRealPostgresGrantHistoryTeam(t *testing.T) {
	e := newWBEnv(t)
	e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name, resource_kind, detail)
		VALUES ('A222222', 'User', 'agent_profile_access_granted', 'aksel-studio', 'assistant', 'AgentProfile', '{"server":"copilot/dolly"}')`)
	if out := e.want(200, "GET", nsBase+"aksel-studio/agentprofiles/assistant/history", person("A111111"), ""); !strings.Contains(out, `"actor":{"kind":"User","team":"copilot"},"action":"agent_profile_access_granted"`) {
		t.Fatalf("grant history: %s", out)
	}
}

// Without the operator team fleet-control does not start: operator Actors would have nothing to show.
func TestNewNeedsOperatorTeam(t *testing.T) {
	if _, err := New(Config{Authz: testAuthz(t), Teams: apisTeams}); err == nil || !strings.Contains(err.Error(), "FLEET_CONTROL_OPERATOR_TEAM") {
		t.Fatalf("err = %v", err)
	}
}

// The submitter sees self and the team on their own Actor; another member does not see self.
func TestRealPostgresActorSelfAndTeam(t *testing.T) {
	e := newWBEnv(t)
	e.submitBinding(201, "b2", "", "assistant", "dev-gcp:aksel-studio:twin-api")
	// self follows the oid: a changed NAVident on the stored row does not change who it is.
	e.exec(`UPDATE workload_binding_generations SET submitted_by = 'X000000'`)
	for tok, self := range map[string]bool{person("A111111"): true, person("A555555"): false} {
		b := decodeWB(t, e.want(200, "GET", wbBase+"/b2", tok, ""))
		sb := b.Status.SubmittedBy
		if b.Status.Pending != nil {
			sb = b.Status.Pending.SubmittedBy
		}
		if sb == nil || sb.Self != self || sb.Team != "aksel-studio" {
			t.Fatalf("submitter, self=%v: %+v", self, sb)
		}
	}
	e.exec(`INSERT INTO runtime_kill_switches (scope, reason, set_by, set_by_operator) VALUES ('global', 'test', 'O777777', true)`)
	if out := e.want(200, "GET", apisPrefix+"/killswitches", appOpTok, ""); !strings.Contains(out, `"setBy":{"kind":"User","team":"platform"}`) {
		t.Fatalf("kill switch setBy: %s", out)
	}
}
