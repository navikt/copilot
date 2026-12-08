package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// outbox lists the notice_outbox rows as "kind ns/name gen change role", oldest first.
func (e *apisEnv) outbox() []string {
	e.t.Helper()
	rows, err := e.db.pool.Query(context.Background(), `SELECT kind || ' ' || namespace || '/' || name || ' ' || generation || ' ' || change || ' ' || role FROM notice_outbox ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// F180: the team publishes a profile alone, and access to its own MCP servers
// is given by submitting. Another team's server still needs that team.
func TestRealPostgresProfilePublishesWithoutTeamApproval(t *testing.T) {
	e := newApisEnv(t)
	e.publish("aksel-studio", "egen", "A555555", "les")
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base := nsBase + "aksel-studio/agentprofiles/"

	p := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "own", "", "aksel-studio/egen=les")))
	if p.Status.PublishedGeneration != 1 || p.Status.Pending != nil {
		t.Fatalf("a profile on the team's own server must publish at submit: %+v", p.Status)
	}
	if got := e.outbox(); len(got) != 1 || got[0] != "AgentProfile aksel-studio/own 1 published team-self" {
		t.Fatalf("outbox after the team's own publish: %q", got)
	}
	// The team's own approval of a whole generation is gone.
	e.wantReason(422, ReasonInvalid, "POST", base+"own/approval", person("A555555"), approval(1, p.Status.PublishedContentHash))

	q := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"),
		profileJSON("aksel-studio", "mixed", "", "aksel-studio/egen=les", "team-b/kodeverk=lookup")))
	if q.Status.PublishedGeneration != 0 || condOfV1(q.Status.Conditions, "PendingApproval").Reason != "AwaitingGrant" {
		t.Fatalf("another team's server needs that team: %+v", q.Status)
	}
	var cross string
	for _, g := range q.Status.Grants {
		if g.ServerRef.Namespace == "team-b" {
			cross = g.ContentHash
		} else if !g.Granted {
			t.Fatalf("the team's own server must be granted at submit: %+v", g)
		}
	}
	// G5: the submitter never grants another team's server, also when in that team.
	apisTeams["team-b"] = append(apisTeams["team-b"], "A111111")
	t.Cleanup(func() { apisTeams["team-b"] = apisTeams["team-b"][:len(apisTeams["team-b"])-1] })
	e.wantReason(403, ReasonSelfApproval, "POST", base+"mixed/approval", person("A111111"), grantBody(1, "team-b/kodeverk", cross))
	e.want(200, "POST", base+"mixed/approval", person("B444444"), grantBody(1, "team-b/kodeverk", cross))
	if got := e.outbox(); len(got) != 2 || got[1] != "AgentProfile aksel-studio/mixed 1 published grant" {
		t.Fatalf("outbox after the owner team's grant: %q", got)
	}
	// The owner team sees its grant in its own server's history.
	if h := e.want(200, "GET", nsBase+"team-b/mcpservers/kodeverk/history", person("B444444"), ""); !strings.Contains(h, `"agent_profile_access_granted"`) || !strings.Contains(h, "aksel-studio/mixed") {
		t.Fatalf("server history lacks the grant: %s", h)
	}
}

// A seeded draft has no person as author: nothing is granted, and it stays pending.
func TestRealPostgresSeededProfileStaysPending(t *testing.T) {
	e := newApisEnv(t)
	e.publish("aksel-studio", "egen", "A555555", "les")
	var p AgentProfile
	if err := json.Unmarshal([]byte(fixture(t)), &p); err != nil {
		t.Fatal(err)
	}
	p.Name, p.Grants = "seeded", []AgentGrant{{Route: "aksel-studio/egen", Tools: []string{"les"}}}
	if err := e.db.seedProfileV1(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	var grants int
	var pending, published *int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM agent_profile_grants), pending_generation, published_generation
		FROM agent_profile_resources WHERE name = 'seeded'`).Scan(&grants, &pending, &published); err != nil {
		t.Fatal(err)
	}
	if grants != 0 || pending == nil || published != nil {
		t.Fatalf("seeded draft: grants=%d pending=%v published=%v", grants, pending, published)
	}
}

// The publish triggers ask for no team approval: a replica writing the
// publish directly succeeds when nothing needs team copilot (mutation g, one
// test per trigger). liveProfile publishes through agent_profile_publish_needs_operator.
func TestRealPostgresTriggersNeedNoTeam(t *testing.T) {
	e := newWBEnv(t)
	ctx := context.Background()
	// workload_binding_publish_guard: another profile, workloads all known.
	e.publishBinding("a", studioWL)
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind, submitted_by_oid)
		SELECT namespace, name, 2, jsonb_set(spec, '{profileRef,name}', '"other"'), 'v1:other', true, submitted_by, submitted_by_kind, submitted_by_oid FROM workload_binding_generations WHERE name = 'a';
		INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at)
		SELECT namespace, name, 2, cluster, workload_namespace, app, client_id, verified_at FROM workload_binding_workloads WHERE name = 'a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE workload_binding_resources SET published_generation = 2 WHERE name = 'a'`); err != nil {
		t.Fatalf("a widening of known workloads needs nobody: %v", err)
	}
	// workload_binding_principal_current: Autonomous back to Delegated is the team alone.
	e.exec(`UPDATE workload_binding_generations SET principal = 'Autonomous' WHERE name = 'a' AND generation = 2`)
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind, submitted_by_oid)
		SELECT namespace, name, 3, spec, 'v1:back', true, submitted_by, submitted_by_kind, submitted_by_oid FROM workload_binding_generations WHERE name = 'a' AND generation = 2;
		INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at)
		SELECT namespace, name, 3, cluster, workload_namespace, app, client_id, verified_at FROM workload_binding_workloads WHERE name = 'a' AND generation = 2`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE workload_binding_resources SET published_generation = 3 WHERE name = 'a'`); err != nil {
		t.Fatalf("a switch to Delegated needs nobody: %v", err)
	}
}

// An app that becomes known while its binding waits for team copilot: the
// same spec applied again publishes, decided under the workload locks.
func TestRealPostgresWBSameSpecPublishesOnceKnown(t *testing.T) {
	e := newWBEnv(t)
	twin := "dev-gcp:aksel-studio:twin-api"
	c := e.submitBinding(201, "c", "", "assistant", twin)
	if c.Status.Pending == nil {
		t.Fatalf("an unknown app published: %+v", c.Status)
	}
	// Still unknown: the same spec again stays pending.
	c = e.submitBinding(200, "c", c.Metadata.ResourceVersion, "assistant", twin)
	if c.Status.Pending == nil {
		t.Fatalf("the same spec published an unknown app: %+v", c.Status)
	}
	// Another binding, Autonomous, makes the app known with the same client id.
	e.publishAutonomous("auto")
	d := decodeWB(t, e.want(201, "POST", wbBase, person("A111111"), wbJSON("d", "", "auto", twin)))
	e.want(200, "POST", wbBase+"/d/operatorapproval", appOpTok, teamBody(d.Status.Pending.Generation, d.Status.Pending.ContentHash))
	e.wantReason(409, ReasonAppAlreadyKnown, "POST", wbBase+"/c/operatorapproval", appOpTok, teamBody(c.Status.Pending.Generation, c.Status.Pending.ContentHash))
	c = e.submitBinding(200, "c", c.Metadata.ResourceVersion, "assistant", twin)
	if c.Status.Pending != nil || c.Status.PublishedGeneration != 1 {
		t.Fatalf("the same spec must publish once the app is known: %+v", c.Status)
	}
}

// The sender delivers each queued notice once, marks it with its own audit
// row, and the Slack line names the team and the change, never a person.
func TestRealPostgresNoticeDelivery(t *testing.T) {
	e := newApisEnv(t)
	e.publish("aksel-studio", "egen", "A555555", "les")
	e.exec(`INSERT INTO person_names (ident, name) VALUES ('A111111', 'Kari Nordmann')`)
	e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "own", "", "aksel-studio/egen=les"))
	var mu sync.Mutex
	var bodies []string
	fail := true
	slack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, string(raw))
		if fail {
			w.WriteHeader(500)
		}
	}))
	t.Cleanup(slack.Close)
	n := newSlackNotifier(slack.URL)
	ctx := context.Background()

	before := testutil.ToFloat64(notifyFailures)
	if sent, err := deliverNotices(ctx, e.db, n); err != nil || sent != 0 {
		t.Fatalf("failed delivery: sent=%d err=%v", sent, err)
	}
	if testutil.ToFloat64(notifyFailures)-before != 1 || e.count(`SELECT count(*) FROM notice_outbox WHERE attempts = 1 AND delivered_at IS NULL AND next_attempt_at > now()`) != 1 {
		t.Fatal("a failed delivery must be counted and retried later")
	}
	if sent, _ := deliverNotices(ctx, e.db, n); sent != 0 || len(bodies) != 1 {
		t.Fatalf("a notice was retried before its backoff: %d", len(bodies))
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	e.exec(`UPDATE notice_outbox SET next_attempt_at = now()`)
	if sent, err := deliverNotices(ctx, e.db, n); err != nil || sent != 1 {
		t.Fatalf("delivery: sent=%d err=%v", sent, err)
	}
	if sent, _ := deliverNotices(ctx, e.db, n); sent != 0 {
		t.Fatal("a delivered notice was sent again")
	}
	last := bodies[len(bodies)-1]
	if !strings.Contains(last, "AgentProfile publisert av teamet: aksel-studio/own, generasjon 1, team aksel-studio") {
		t.Fatalf("Slack line: %s", last)
	}
	for _, person := range []string{"A111111", "Kari", "Nordmann", testOid("A111111")} {
		if strings.Contains(last, person) {
			t.Fatalf("the Slack line names a person (%s): %s", person, last)
		}
	}
	if e.count(`SELECT count(*) FROM audit_events WHERE action = 'notice_delivered' AND resource_kind = 'AgentProfile' AND name = 'own'`) != 1 {
		t.Fatal("delivery left no audit row")
	}
}

// A dry run publishes nothing and queues no notice: the outbox row goes with the rollback.
func TestRealPostgresDryRunQueuesNoNotice(t *testing.T) {
	e := newApisEnv(t)
	e.publish("aksel-studio", "egen", "A555555", "les")
	e.want(201, "POST", nsBase+"aksel-studio/agentprofiles?dryRun=All", person("A111111"), profileJSON("aksel-studio", "own", "", "aksel-studio/egen=les"))
	if got := e.outbox(); len(got) != 0 {
		t.Fatalf("a dry run queued a notice: %q", got)
	}
	if n := e.count(`SELECT count(*) FROM agent_profile_resources`); n != 0 {
		t.Fatalf("a dry run kept %d profiles", n)
	}
}

// F180 in Fleet-Approvals, dry and real alike: never Team; Grant only for another team's server;
// Operator for Autonomous and a workload that is not live.
func TestRealPostgresApprovalsHeaderF180(t *testing.T) {
	e := newWBEnv(t)
	e.publish("aksel-studio", "egen", "A555555", "les")
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	e.apps.set("dev-gcp:aksel-studio:other-api", otherClientID, nil)
	e.publishBinding("b", studioWL, "dev-gcp:aksel-studio:other-api")
	b := decodeWB(t, e.want(200, "GET", wbBase+"/b", person("A111111"), ""))
	for _, c := range []struct {
		name, method, path, body, approval, approvals string
	}{
		{"team-internal profile", "POST", nsBase + "aksel-studio/agentprofiles", profileJSON("aksel-studio", "own", "", "aksel-studio/egen=les"), "false", ""},
		{"cross-team profile", "POST", nsBase + "aksel-studio/agentprofiles", profileJSON("aksel-studio", "mixed", "", "aksel-studio/egen=les", "team-b/kodeverk=lookup"), "true", "Grant:team-b/kodeverk"},
		{"autonomous profile", "POST", nsBase + "aksel-studio/agentprofiles", autonomousJSON("auto", ""), "true", "Operator"},
		{"team-internal binding widening", "PUT", wbBase + "/b", wbJSON("b", b.Metadata.ResourceVersion, "other", studioWL, "dev-gcp:aksel-studio:other-api"), "false", ""},
		{"binding of an unknown app", "POST", wbBase, wbJSON("n", "", "assistant", "dev-gcp:aksel-studio:twin-api"), "true", "Operator"},
	} {
		dry := e.dryDo(c.method, c.path+"?dryRun=All", person("A111111"), c.body)
		wet := e.dryDo(c.method, c.path, person("A111111"), c.body)
		for what, a := range map[string]dryAnswer{"dry": dry, "real": wet} {
			if a.code/100 != 2 || a.approval != c.approval || a.approvals != c.approvals {
				t.Errorf("%s (%s): %d %q %q, want %q %q: %s", c.name, what, a.code, a.approval, a.approvals, c.approval, c.approvals, a.raw)
			}
		}
	}
}

// A revoked Autonomous binding does not count: re-submitting it Autonomous needs team copilot again.
func TestRealPostgresRevokedAutonomousNeedsOperator(t *testing.T) {
	e := newWBEnv(t)
	e.publishAutonomous("auto")
	a := decodeWB(t, e.want(201, "POST", wbBase, person("A111111"), wbJSON("a", "", "auto", studioWL)))
	e.want(200, "POST", wbBase+"/a/operatorapproval", appOpTok, teamBody(a.Status.Pending.Generation, a.Status.Pending.ContentHash))
	e.want(200, "POST", wbBase+"/a/revocation", person("A111111"), `{"reason":"test"}`)
	e.publishBinding("d", studioWL) // the workload stays live through a Delegated binding
	a = decodeWB(t, e.want(200, "GET", wbBase+"/a", person("A111111"), ""))
	a = e.submitBinding(200, "a", a.Metadata.ResourceVersion, "auto", studioWL)
	if a.Status.Pending == nil {
		t.Fatalf("a revoked Autonomous binding came back without team copilot: %+v", a.Status)
	}
}

// A type change voids a pending binding generation: the same spec afterwards is a new generation.
func TestRealPostgresWBPendingVoidAfterTypeChange(t *testing.T) {
	e := newWBEnv(t)
	twin := "dev-gcp:aksel-studio:twin-api"
	c := e.submitBinding(201, "c", "", "assistant", twin)
	if c.Status.Pending == nil || c.Status.Pending.Generation != 1 {
		t.Fatalf("an unknown app published: %+v", c.Status)
	}
	e.exec(`UPDATE agent_profile_resources SET principal_changed_at = clock_timestamp() WHERE name = 'assistant'`)
	c = e.submitBinding(200, "c", c.Metadata.ResourceVersion, "assistant", twin)
	if c.Status.Pending == nil || c.Status.Pending.Generation != 2 {
		t.Fatalf("a pending generation from before the type change was reused: %+v", c.Status.Pending)
	}
}

// F181 in the database: the submitter's own operator row is refused on both tables.
func TestRealPostgresOperatorRowNotSubmitter(t *testing.T) {
	e := newWBEnv(t)
	b := e.submitBinding(201, "b", "", "assistant", "dev-gcp:aksel-studio:twin-api")
	p := decodeProfile(t, e.want(201, "POST", apBase, person("A111111"), autonomousJSON("a", "")))
	for _, q := range []string{
		`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid) VALUES ('aksel-studio', 'b', 1, 'operator', '` + b.Status.Pending.ContentHash + `', 'X000000', '` + testOid("A111111") + `')`,
		`INSERT INTO agent_profile_operator_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid) VALUES ('aksel-studio', 'a', 1, '` + p.Status.Pending.ContentHash + `', 'A111111', '` + testOid("O777777") + `')`,
		`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid) VALUES ('aksel-studio', 'b', 1, 'team', '` + b.Status.Pending.ContentHash + `', 'A555555', '` + testOid("A555555") + `')`,
	} {
		if _, err := e.db.pool.Exec(context.Background(), q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
}
