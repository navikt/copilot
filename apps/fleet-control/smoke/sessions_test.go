package smoke

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The smoke has no runtime: what the worker and fleet-gateway write (a finished run, an input request) is
// seeded with the SQL the api package's tests use (runEnv.endLiveRun, pendingRequest, liveBinding,
// autonomousProfile). Claim, lease and the gateway's consume are covered by those unit tests.

const smokeArgsHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func dbExec(c client, db *pgx.Conn, q string, args ...any) {
	c.t.Helper()
	if _, err := db.Exec(c.ctx, q, args...); err != nil {
		c.t.Fatalf("%s: %v", q, err)
	}
}

func scalar(c client, db *pgx.Conn, q string, args ...any) string {
	c.t.Helper()
	var s string
	if err := db.QueryRow(c.ctx, q, args...).Scan(&s); err != nil {
		c.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func sessionBody(name, profile, title string) string {
	return `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"AgentSession","metadata":{"name":"` + name + `","namespace":"team-a"},
		"spec":{"agentProfile":{"kind":"AgentProfile","name":"` + profile + `"},"title":"` + title + `","message":{"text":"hei"}}}`
}

// bindTeamApp binds teamApp to team-a/smoke (the Delegated profile the earlier subtest published),
// as an approved and verified WorkloadBinding (fixtures_test.go liveBinding).
func bindTeamApp(c client, db *pgx.Conn) {
	spec := `{"profileRef":{"name":"smoke"},"workloads":[{"cluster":"dev-gcp","namespace":"team-a","app":"smoke-app"}]}`
	for _, q := range []string{
		`INSERT INTO workload_binding_resources (namespace, name) VALUES ('team-a', 'smoke-app')`,
		`INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind, submitted_by_oid)
			VALUES ('team-a', 'smoke-app', 1, '` + spec + `'::jsonb, 'v1:b', true, 'A111111', 'User', 'aaaaaaaa-0000-4000-8000-000000000002')`,
		`INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at)
			VALUES ('team-a', 'smoke-app', 1, 'dev-gcp', 'team-a', 'smoke-app', '` + teamApp + `', now())`,
		`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid)
			VALUES ('team-a', 'smoke-app', 1, 'operator', 'v1:b', 'P999999', 'aaaaaaaa-0000-4000-8000-000000000001')`,
		`UPDATE workload_binding_resources SET published_generation = 1 WHERE namespace = 'team-a' AND name = 'smoke-app'`,
		`UPDATE workload_binding_workloads SET live = true WHERE namespace = 'team-a' AND name = 'smoke-app'`,
	} {
		dbExec(c, db, q)
	}
}

// autonomous publishes team-a/lag, Autonomous with default visibility (Team) and no grants.
func autonomous(c client, db *pgx.Conn) {
	for _, q := range []string{
		`INSERT INTO agent_profile_resources (namespace, name) VALUES ('team-a', 'lag')`,
		`INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, submitted_by, submitted_by_kind, submitted_by_oid, approved_at, expires_at, grant_hashes)
			VALUES ('team-a', 'lag', 1, '{"principal":"Autonomous","quota":{}}'::jsonb, 'v1:x', 'A111111', 'User', 'aaaaaaaa-0000-4000-8000-000000000002', now(), now() + interval '1 day', '{}')`,
		`INSERT INTO agent_profile_team_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid)
			VALUES ('team-a', 'lag', 1, 'v1:x', 'A222222', 'aaaaaaaa-0000-4000-8000-000000000003')`,
		`INSERT INTO agent_profile_operator_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid)
			VALUES ('team-a', 'lag', 1, 'v1:x', 'P999999', 'aaaaaaaa-0000-4000-8000-000000000001')`,
		`UPDATE agent_profile_resources SET published_generation = 1 WHERE namespace = 'team-a' AND name = 'lag'`,
	} {
		dbExec(c, db, q)
	}
}

// pendingRequest ends the agentøkt's live run and stores a pending input request on it, as the worker's
// complete and the gateway's consume would.
func pendingRequest(c client, db *pgx.Conn, session, policy string) string {
	uid := scalar(c, db, `SELECT uid::text FROM agent_sessions WHERE namespace = 'team-a' AND name = $1`, session)
	dbExec(c, db, `UPDATE agent_runs SET state = 'Succeeded', reason = 'AwaitingInput', finished_at = now() WHERE session_uid = $1 AND state IN ('Queued', 'Running')`, uid)
	return scalar(c, db, `INSERT INTO agent_input_requests (session_uid, run_uid, profile_generation, arguments_hash, approver_policy, server, route, tool, arguments)
		SELECT $1, (SELECT uid FROM agent_runs WHERE session_uid = $1 ORDER BY n DESC LIMIT 1), 1, $2, $3, 'team-a/smoke', 'http://svc.team-a/mcp', 'les', '{"tittel":"x"}' RETURNING id::text`,
		uid, smokeArgsHash, policy)
}

func sessions(t *testing.T, c client, db *pgx.Conn, tok map[string]string) {
	const base = "/namespaces/team-a/agentsessions"
	bindTeamApp(c, db)

	// Create: a Delegated person through the team's app.
	var s struct {
		Kind     string
		Metadata struct{ Name string }
		Status   struct {
			Runs       int
			CurrentRun string
			Purpose    string
		}
	}
	c.decode(c.want(201, "POST", base, tok["ownerapp"], sessionBody("okt", "smoke", "smoke")), &s)
	if s.Kind != "AgentSession" || s.Metadata.Name != "okt" || s.Status.Runs != 1 || s.Status.Purpose != "Production" {
		t.Fatalf("created session: %+v", s)
	}
	c.want(200, "GET", base+"/okt", tok["ownerapp"], "")
	var list struct {
		Items []struct{ Metadata struct{ Name string } }
	}
	c.decode(c.want(200, "GET", base, tok["ownerapp"], ""), &list)
	if len(list.Items) != 1 || list.Items[0].Metadata.Name != "okt" {
		t.Errorf("session list: %+v", list)
	}
	runs := c.want(200, "GET", base+"/okt/runs", tok["member"], "")
	if !strings.Contains(runs.body, `"name":"okt-r1"`) {
		t.Errorf("runs: %s", runs.body)
	}
	if r := c.want(200, "GET", base+"/okt/runs/okt-r1", tok["ownerapp"], ""); !strings.Contains(r.body, `"trigger":"Create"`) {
		t.Errorf("run okt-r1: %s", r.body)
	}
	c.want(404, "GET", base+"/okt/runs/okt-r2", tok["ownerapp"], "")
	c.want(404, "GET", base+"/okt", tok["outsider"], "")

	// Input request: the person through the app reads the arguments, a team member via /fleet only
	// the hash, another team nothing.
	id := pendingRequest(c, db, "okt", "SessionPrincipal")
	for _, path := range []string{"/okt/inputrequests", "/okt/inputrequests/" + id} {
		if a := c.want(200, "GET", base+path, tok["ownerapp"], ""); !strings.Contains(a.body, `"tittel"`) || !strings.Contains(a.body, id) {
			t.Errorf("content reader %s: %s", path, a.body)
		}
		a := c.want(200, "GET", base+path, tok["member"], "")
		if !strings.Contains(a.body, `"argumentsHash":"`+smokeArgsHash+`"`) || strings.Contains(a.body, `"arguments"`) || strings.Contains(a.body, `"server"`) {
			t.Errorf("metadata reader %s: %s", path, a.body)
		}
		c.want(404, "GET", base+path, tok["outsider"], "")
	}

	// Decision on an Autonomous agentøkt: never by its starter (F181), by another member through the team's app.
	autonomous(c, db)
	c.want(201, "POST", base, tok["owner"], sessionBody("lagokt", "lag", "lag"))
	id = pendingRequest(c, db, "lagokt", "ProfileTeam")
	decision := `{"decision":"Approve","argumentsHash":"` + smokeArgsHash + `"}`
	c.want(403, "POST", base+"/lagokt/inputrequests/"+id+"/decision", tok["ownerapp"], decision)
	c.want(403, "POST", base+"/lagokt/inputrequests/"+id+"/decision", tok["member"], decision) // /fleet reads only
	var ir struct{ State string }
	c.decode(c.want(200, "GET", base+"/lagokt/inputrequests/"+id, tok["memberapp"], ""), &ir)
	if ir.State != "Pending" {
		t.Fatalf("request after refusals: %s", ir.State)
	}
	c.want(200, "POST", base+"/lagokt/inputrequests/"+id+"/decision", tok["memberapp"], decision)
	c.decode(c.want(200, "GET", base+"/lagokt/inputrequests/"+id, tok["memberapp"], ""), &ir)
	if ir.State != "Approved" {
		t.Errorf("request after the member's decision: %s", ir.State)
	}
}

func idempotency(c client, tok map[string]string) {
	const base = "/namespaces/team-a/agentsessions"
	key := map[string]string{"Idempotency-Key": "smoke-1"}
	body := sessionBody("idem", "smoke", "smoke")
	first := c.wantH(201, "POST", base, tok["ownerapp"], body, key)
	again := c.wantH(201, "POST", base, tok["ownerapp"], body, key)
	c.header(again, "Idempotency-Replayed", "true")
	if again.body != first.body {
		c.t.Errorf("replay body differs:\n%s\n%s", first.body, again.body)
	}
	if a := c.wantH(409, "POST", base, tok["ownerapp"], sessionBody("idem", "smoke", "annen"), key); !strings.Contains(a.body, "idempotency-key") {
		c.t.Errorf("other body: %s", a.body)
	}
	// Another caller with the same key is a new request: the name is taken, never the stored 201.
	other := c.wantH(409, "POST", base, tok["memberapp"], body, key)
	c.header(other, "Idempotency-Replayed", "")
}

func consumerAccess(c client, tok map[string]string) {
	server := func(name, dc, access string, risk map[string]string) string {
		tools := []string{}
		for t := range risk {
			tools = append(tools, t)
		}
		raw, _ := json.Marshal(map[string]any{"apiVersion": "fleet.nav.no/v1alpha1", "kind": "MCPServer",
			"metadata": map[string]any{"name": name, "namespace": "team-b"},
			"spec": map[string]any{"dataCategory": dc, "consumerAccess": access, "toolRisk": risk, "rosRef": "https://ros/1",
				"upstream": map[string]any{"app": "svc", "url": "http://svc.team-b/mcp"}, "allowedTools": tools}})
		return string(raw)
	}
	publish := func(name, access string, risk map[string]string) {
		var m struct {
			Status struct {
				Pending struct {
					Generation  int
					ContentHash string
				}
			}
		}
		c.decode(c.want(201, "POST", "/namespaces/team-b/mcpservers", tok["outsider"], server(name, "Intern", access, risk)), &m)
		c.want(200, "POST", "/namespaces/team-b/mcpservers/"+name+"/approval", tok["operator"],
			`{"generation":`+fmt.Sprint(m.Status.Pending.Generation)+`,"contentHash":"`+m.Status.Pending.ContentHash+`"}`)
	}
	profile := func(name, srv, tool string) (published int, granted bool, basis string) {
		body := `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"AgentProfile","metadata":{"name":"` + name + `","namespace":"team-a"},
			"spec":{"principal":"Delegated","grants":[{"serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"team-b","name":"` + srv + `"},"allowedTools":["` + tool + `"],"maxRisk":"Read"}],
			"quota":{"maxInFlight":4,"requestsPerMinute":30,"dailyCallsPerUser":200,"dailyCalls":2000},"dpia":{"owner":"team-a","reference":"PVK"}}}`
		c.want(201, "POST", "/namespaces/team-a/agentprofiles", tok["owner"], body)
		var p struct {
			Status struct {
				PublishedGeneration int
				Grants              []struct {
					Granted bool
					Basis   string
				}
			}
		}
		c.decode(c.want(200, "GET", "/namespaces/team-a/agentprofiles/"+name, tok["owner"], ""), &p)
		if len(p.Status.Grants) != 1 {
			c.t.Fatalf("profile %s grants: %+v", name, p.Status)
		}
		return p.Status.PublishedGeneration, p.Status.Grants[0].Granted, p.Status.Grants[0].Basis
	}

	// Open below Fortrolig, read tools only: granted by level, live without team-b (no G5).
	publish("apen", "Open", map[string]string{"lookup": "read"})
	if gen, ok, basis := profile("niva", "apen", "lookup"); gen != 1 || !ok || basis != "Level" {
		c.t.Errorf("Open: published %d, granted %v, basis %q; want 1, true, Level", gen, ok, basis)
	}
	// ApproveWrites with a write tool: waits for team-b (G5).
	publish("skriv", "ApproveWrites", map[string]string{"lookup": "read", "write": "write"})
	if gen, ok, basis := profile("venter", "skriv", "write"); gen != 0 || ok || basis != "" {
		c.t.Errorf("ApproveWrites write tool: published %d, granted %v, basis %q; want 0, false, none", gen, ok, basis)
	}
	// Open on Fortrolig is refused.
	if a := c.want(422, "POST", "/namespaces/team-b/mcpservers", tok["outsider"], server("hemmelig", "Fortrolig", "Open", map[string]string{"lookup": "read"})); !strings.Contains(a.body, "spec.consumerAccess") {
		c.t.Errorf("Open on Fortrolig: %s", a.body)
	}
}
