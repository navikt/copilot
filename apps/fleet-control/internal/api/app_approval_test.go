package api

import (
	"context"
	"strings"
	"testing"
)

// The first profile for an app also needs the operator group, never the
// submitter; later profiles for the same app need only the team (#3674).
func TestRealPostgresProfileAppApproval(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base := nsBase + "aksel-studio/agentprofiles/assistant"
	p := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "assistant", "", "team-b/kodeverk=lookup")))
	whole := p.Status.Pending.ContentHash
	e.want(200, "POST", base+"/approval", person("B444444"), grantBody(1, "team-b/kodeverk", p.Status.Grants[0].ContentHash))
	e.want(200, "POST", base+"/approval", person("A555555"), teamBody(1, whole))

	// Every grant and the team are not enough for a new app.
	got := decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	if got.Status.PublishedGeneration != 0 {
		t.Fatalf("a new app must not publish without the operator group: %+v", got.Status)
	}
	if r := condOf(got.Status.Conditions, "PendingApproval").Reason; r != "AwaitingAppApproval" {
		t.Fatalf("PendingApproval reason: %q", r)
	}
	// The database refuses the same publish from a replica on the previous version.
	// An approval row by the submitter, or for other content, does not satisfy the database either.
	for _, ins := range []string{
		`INSERT INTO agent_profile_app_approvals SELECT namespace, name, generation, spec_hash, submitted_by, '` + testOid("O777777") + `' FROM agent_profile_generations WHERE name = 'assistant'`,
		`UPDATE agent_profile_app_approvals SET approved_by = 'O777777', approved_by_oid = submitted_by_oid FROM agent_profile_generations g WHERE g.name = 'assistant' AND agent_profile_app_approvals.name = 'assistant'`,
		`UPDATE agent_profile_app_approvals SET approved_by_oid = '` + testOid("O777777") + `', content_hash = 'v1:sha256:00' WHERE name = 'assistant'`,
	} {
		if _, err := e.db.pool.Exec(context.Background(), ins); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_resources SET published_generation = 1, pending_generation = NULL
			WHERE namespace = 'aksel-studio' AND name = 'assistant'`); err == nil {
			t.Fatalf("a bad approval row let the database publish after %q", ins)
		}
	}
	if _, err := e.db.pool.Exec(context.Background(), `DELETE FROM agent_profile_app_approvals`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_resources SET published_generation = 1, pending_generation = NULL
		WHERE namespace = 'aksel-studio' AND name = 'assistant'`); err == nil || !strings.Contains(err.Error(), "without operator approval") {
		t.Fatalf("publishing a new app without operator approval must fail in the database: %v", err)
	}

	app := base + "/appapproval"
	// Only the operator group: a team member or a person outside the group is refused.
	e.wantReason(403, ReasonNotOperatorTeam, "POST", app, person("A555555"), teamBody(1, whole))
	e.wantReason(403, ReasonNotOperatorTeam, "POST", app, groupTok(adminID, "O777777"), teamBody(1, whole))
	// Never the submitter: by oid under another NAVident, or by NAVident with another oid.
	e.wantReason(403, ReasonSelfApproval, "POST", app, claimsTok(map[string]any{"oid": testOid("A111111")}, adminID, "O777777", operatorGroupID), teamBody(1, whole))
	e.wantReason(403, ReasonSelfApproval, "POST", app, claimsTok(map[string]any{"oid": testOid("O777777")}, adminID, "A111111", operatorGroupID), teamBody(1, whole))
	e.wantReason(409, ReasonContentHashMismatch, "POST", app, appOpTok, teamBody(1, "v1:sha256:00"))
	e.wantReason(409, ReasonGenerationNotPending, "POST", app, appOpTok, teamBody(2, whole))

	// The operator group sees the whole profile it approves, and its approval publishes.
	if g := decodeProfile(t, e.want(200, "GET", app, appOpTok, "")); g.Status.Pending == nil || g.Status.Pending.ContentHash != whole {
		t.Fatalf("operator view lacks the pending hash: %+v", g.Status)
	}
	if got = decodeProfile(t, e.want(200, "POST", app, appOpTok, teamBody(1, whole))); got.Status.PublishedGeneration != 1 {
		t.Fatalf("operator approval last must publish: %+v", got.Status)
	}
	if h := e.want(200, "GET", base+"/history", person("A555555"), ""); !strings.Contains(h, "agent_profile_app_approved") {
		t.Fatalf("history lacks the app approval: %s", h)
	}

	// The app is known now: a later profile for it publishes on grants and the team alone.
	e.want(200, "POST", base+"/revocation", person("P999999"), `{"reason":"x"}`)
	sbase := nsBase + "aksel-studio/agentprofiles/second"
	q := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "second", "", "team-b/kodeverk=lookup")))
	e.want(404, "GET", sbase+"/appapproval", appOpTok, "")
	// An operator approval on a known app records nothing and does not publish early.
	if g := decodeProfile(t, e.want(200, "POST", sbase+"/appapproval", appOpTok, teamBody(1, q.Status.Pending.ContentHash))); g.Status.PublishedGeneration != 0 {
		t.Fatalf("approval on a known app published without grants: %+v", g.Status)
	}
	e.want(200, "POST", sbase+"/approval", person("B444444"), grantBody(1, "team-b/kodeverk", q.Status.Grants[0].ContentHash))
	e.want(200, "POST", sbase+"/approval", person("A555555"), teamBody(1, q.Status.Pending.ContentHash))
	if got = decodeProfile(t, e.want(200, "GET", sbase, person("A555555"), "")); got.Status.PublishedGeneration != 1 {
		t.Fatalf("a known app must publish without the operator group: %+v", got.Status)
	}
	var rows int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM agent_profile_app_approvals WHERE name = 'second'`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("a known app records no operator approval: %d %v", rows, err)
	}

	// Another app in the same namespace is new again.
	third := strings.Replace(profileJSON("aksel-studio", "third", "", "team-b/kodeverk=lookup"), `"studio-api"`, `"other-api"`, 1)
	e.want(200, "POST", sbase+"/revocation", person("P999999"), `{"reason":"x"}`)
	r := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), third))
	tbase := nsBase + "aksel-studio/agentprofiles/third"
	e.want(200, "POST", tbase+"/approval", person("B444444"), grantBody(1, "team-b/kodeverk", r.Status.Grants[0].ContentHash))
	e.want(200, "POST", tbase+"/approval", person("A555555"), teamBody(1, r.Status.Pending.ContentHash))
	if got = decodeProfile(t, e.want(200, "GET", tbase, person("A555555"), "")); got.Status.PublishedGeneration != 0 {
		t.Fatalf("a new app in a known namespace must wait for the operator group: %+v", got.Status)
	}
}
