package api

import (
	"context"
	"strings"
	"testing"
)

// A profile publishes only when every grant is given and another member of its
// own team has approved the whole generation, never the submitter (#3583).
func TestRealPostgresProfileTeamApproval(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base := nsBase + "aksel-studio/agentprofiles/assistant"
	p := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "assistant", "", "team-b/kodeverk=lookup")))
	whole, grant := p.Status.Pending.ContentHash, p.Status.Grants[0].ContentHash

	// Every grant given is not enough.
	e.want(200, "POST", base+"/approval", person("B444444"), grantBody(1, "team-b/kodeverk", grant))
	got := decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	if got.Status.PublishedGeneration != 0 || got.Status.Pending == nil {
		t.Fatalf("a profile without the team's approval must not publish: %+v", got.Status)
	}
	if r := condOf(got.Status.Conditions, "PendingApproval").Reason; r != "AwaitingTeamApproval" {
		t.Fatalf("PendingApproval reason: %q", r)
	}

	// The operator group's approval of the new app (#3674) leaves only the team's missing.
	e.appApprove(base, 1, whole)
	// The database refuses the same publish from a replica on the previous version.
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_resources SET published_generation = 1, pending_generation = NULL
		WHERE namespace = 'aksel-studio' AND name = 'assistant'`); err == nil || !strings.Contains(err.Error(), "no team approval") {
		t.Fatalf("publishing without team approval must fail in the database: %v", err)
	}

	// Only the profile's team: the route owner and the platform team get 404.
	e.want(404, "POST", base+"/approval", person("B555555"), teamBody(1, whole))
	e.want(404, "POST", base+"/approval", person("P999999"), teamBody(1, whole))
	// Never the submitter: by oid under another NAVident, or by NAVident with another oid.
	e.wantReason(403, ReasonSelfApproval, "POST", base+"/approval", person("A111111"), teamBody(1, whole))
	e.wantReason(403, ReasonSelfApproval, "POST", base+"/approval", person("A555555")+":A555555:"+testOid("A111111"), teamBody(1, whole))
	e.wantReason(403, ReasonSelfApproval, "POST", base+"/approval", person("A111111")+":A111111:"+testOid("A555555"), teamBody(1, whole))
	// The whole generation's hash, not a grant's; the pending generation only.
	e.wantReason(409, ReasonContentHashMismatch, "POST", base+"/approval", person("A555555"), teamBody(1, grant))
	e.wantReason(409, ReasonGenerationNotPending, "POST", base+"/approval", person("A555555"), teamBody(2, whole))

	// Team approval last publishes.
	e.want(200, "POST", base+"/approval", person("A555555"), teamBody(1, whole))
	got = decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	if got.Status.PublishedGeneration != 1 || got.Status.TeamApprovedBy == nil || got.Status.TeamApprovedBy.Name != "A555555" {
		t.Fatalf("team approval after every grant must publish: %+v", got.Status)
	}
	if ex := e.want(200, "GET", base, person("B444444"), ""); strings.Contains(ex, "teamApproved") || strings.Contains(ex, "A555555") {
		t.Fatalf("excerpt shows who approved for the team: %s", ex)
	}
	if h := e.want(200, "GET", base+"/history", person("A555555"), ""); !strings.Contains(h, "agent_profile_team_approved") {
		t.Fatalf("history lacks the team approval: %s", h)
	}

	// Team approval first: once only, and the last grant publishes.
	// Revoking the first profile frees the app's client id.
	e.want(200, "POST", base+"/revocation", person("P999999"), `{"reason":"x"}`)
	sbase := nsBase + "aksel-studio/agentprofiles/second"
	q := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "second", "", "team-b/kodeverk=lookup")))
	e.teamApprove(sbase, 1, q.Status.Pending.ContentHash)
	e.wantReason(409, ReasonAlreadyGranted, "POST", sbase+"/approval", person("A555555"), teamBody(1, q.Status.Pending.ContentHash))
	if got = decodeProfile(t, e.want(200, "GET", sbase, person("A555555"), "")); got.Status.PublishedGeneration != 0 {
		t.Fatalf("team approval alone must not publish: %+v", got.Status)
	}
	e.want(200, "POST", sbase+"/approval", person("B444444"), grantBody(1, "team-b/kodeverk", q.Status.Grants[0].ContentHash))
	if got = decodeProfile(t, e.want(200, "GET", sbase, person("A555555"), "")); got.Status.PublishedGeneration != 1 {
		t.Fatalf("the last grant after team approval must publish: %+v", got.Status)
	}
}
