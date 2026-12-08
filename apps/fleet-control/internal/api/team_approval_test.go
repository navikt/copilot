package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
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
