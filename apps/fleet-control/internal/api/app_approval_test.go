package api

import (
	"context"
	"strings"
	"sync"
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

	// #3715 S1: the app is known by its verified client id while a generation for it is live:
	// a new generation of the same profile publishes on grants and the team alone.
	body := strings.Replace(profileJSON("aksel-studio", "assistant", got.Metadata.ResourceVersion, "team-b/kodeverk=lookup"), `"requestsPerMinute":30`, `"requestsPerMinute":20`, 1)
	q := decodeProfile(t, e.want(200, "PUT", base, person("A111111"), body))
	e.want(404, "GET", app, appOpTok, "")
	// An operator approval on a known app is 409 with no profile in the body.
	if out := e.want(409, "POST", app, appOpTok, teamBody(2, q.Status.Pending.ContentHash)); !strings.Contains(out, ReasonAppAlreadyKnown) || strings.Contains(out, `"kind":"AgentProfile"`) {
		t.Fatalf("known app: %s", out)
	}
	e.do("POST", base+"/approval", person("B444444"), grantBody(2, "team-b/kodeverk", q.Status.Grants[0].ContentHash))
	e.want(200, "POST", base+"/approval", person("A555555"), teamBody(2, q.Status.Pending.ContentHash))
	if got = decodeProfile(t, e.want(200, "GET", base, person("A555555"), "")); got.Status.PublishedGeneration != 2 {
		t.Fatalf("a known app must publish without the operator group: %+v", got.Status)
	}
	var rows int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM agent_profile_app_approvals WHERE generation = 2`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("a known app records no operator approval: %d %v", rows, err)
	}

	// Known needs a live, verified generation with the same client id: not revoked, not expired, and this one verified.
	got = decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	body = strings.Replace(profileJSON("aksel-studio", "assistant", got.Metadata.ResourceVersion, "team-b/kodeverk=lookup"), `"requestsPerMinute":30`, `"requestsPerMinute":10`, 1)
	e.want(200, "PUT", base, person("A111111"), body)
	known := func() bool {
		var k bool
		if err := e.db.pool.QueryRow(context.Background(), `SELECT agent_profile_app_known('aksel-studio', 'dev-gcp', 'studio-api', 'assistant', 3)`).Scan(&k); err != nil {
			t.Fatal(err)
		}
		return k
	}
	if !known() {
		t.Fatal("a live generation with the same verified client id must make the app known")
	}
	for _, sql := range [][2]string{
		{`UPDATE agent_profile_resources SET revoked = true WHERE name = 'assistant'`, `UPDATE agent_profile_resources SET revoked = false WHERE name = 'assistant'`},
		{`UPDATE agent_profile_generations SET expires_at = now() - interval '1 minute' WHERE name = 'assistant' AND generation = 2`, `UPDATE agent_profile_generations SET expires_at = now() + interval '1 day' WHERE name = 'assistant' AND generation = 2`},
		{`UPDATE agent_profile_generations SET identity_verified_at = NULL WHERE name = 'assistant' AND generation = 3`, `UPDATE agent_profile_generations SET identity_verified_at = now() WHERE name = 'assistant' AND generation = 3`},
		{`UPDATE agent_profile_generations SET entra_client_id = '` + otherClientID + `' WHERE name = 'assistant' AND generation = 3`, `UPDATE agent_profile_generations SET entra_client_id = '` + seedClientID + `' WHERE name = 'assistant' AND generation = 3`},
	} {
		if _, err := e.db.pool.Exec(context.Background(), sql[0]); err != nil {
			t.Fatal(err)
		}
		if known() {
			t.Errorf("app known after %q", sql[0])
		}
		if _, err := e.db.pool.Exec(context.Background(), sql[1]); err != nil {
			t.Fatal(err)
		}
	}

	// The approved client id is fixed: a new one is a new app, so the database refuses rebinding it (S1 b).
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_generations SET entra_client_id = '`+otherClientID+`'
		WHERE namespace = 'aksel-studio' AND name = 'assistant' AND generation = 2`); err == nil {
		t.Fatal("the database let a published generation take another client id")
	}
	// A job order that resolves another client id is refused, not a 500.
	tx, err := e.db.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	err = bindIdentity(context.Background(), tx, &boundProfile{BoundProfile: BoundProfile{Namespace: "aksel-studio", Name: "assistant", Generation: 2}}, otherClientID)
	_ = tx.Rollback(context.Background())
	if !hasReason(err, ReasonUnknownClient) {
		t.Fatalf("rebinding a client id at order: %v", err)
	}
	// Submitting the same spec again under the new client id makes a new generation for the operator group.
	e.apps.set("dev-gcp:aksel-studio:studio-api", otherClientID, nil)
	got = decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	body = strings.Replace(profileJSON("aksel-studio", "assistant", got.Metadata.ResourceVersion, "team-b/kodeverk=lookup"), `"requestsPerMinute":30`, `"requestsPerMinute":10`, 1)
	if q = decodeProfile(t, e.want(200, "PUT", base, person("A111111"), body)); q.Status.Pending == nil || q.Status.Pending.Generation != 4 {
		t.Fatalf("same spec under a new client id must be a new generation: %+v", q.Status)
	}
	e.want(200, "GET", app, appOpTok, "")
	// The same client id unverified is not the same generation either.
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_generations SET identity_verified_at = NULL WHERE name = 'assistant' AND generation = 4`); err != nil {
		t.Fatal(err)
	}
	got = decodeProfile(t, e.want(200, "GET", base, person("A555555"), ""))
	body = strings.Replace(profileJSON("aksel-studio", "assistant", got.Metadata.ResourceVersion, "team-b/kodeverk=lookup"), `"requestsPerMinute":30`, `"requestsPerMinute":10`, 1)
	if q = decodeProfile(t, e.want(200, "PUT", base, person("A111111"), body)); q.Status.Pending == nil || q.Status.Pending.Generation != 5 {
		t.Fatalf("a verified submission must not dedup onto an unverified generation: %+v", q.Status)
	}
	e.apps.set("dev-gcp:aksel-studio:studio-api", seedClientID, nil)

	// An approved, unverified generation gets its first client id only with an operator approval (legacy rows).
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_generations SET identity_verified_at = NULL WHERE name = 'assistant' AND generation = 2`); err == nil {
		t.Fatal("the database cleared the verified client id of an approved generation")
	}
	if _, err := e.db.pool.Exec(context.Background(), `ALTER TABLE agent_profile_generations DISABLE TRIGGER agent_profile_client_fixed; UPDATE agent_profile_generations SET identity_verified_at = NULL WHERE name = 'assistant' AND generation = 2; ALTER TABLE agent_profile_generations ENABLE TRIGGER agent_profile_client_fixed`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_generations SET identity_verified_at = now() WHERE name = 'assistant' AND generation = 2`); err == nil {
		t.Fatal("the database verified an approved generation without an operator approval")
	}
	if _, err := e.db.pool.Exec(context.Background(), `ALTER TABLE agent_profile_generations DISABLE TRIGGER agent_profile_client_fixed;
		UPDATE agent_profile_generations SET identity_verified_at = now() WHERE name = 'assistant' AND generation = 2;
		ALTER TABLE agent_profile_generations ENABLE TRIGGER agent_profile_client_fixed`); err != nil {
		t.Fatal(err)
	}

	// The operator approval behind a first client id comes from neither the team approver nor the submitter.
	for _, upd := range []string{
		`UPDATE agent_profile_app_approvals SET approved_by = 'A555555' WHERE name = 'assistant' AND generation = 1`,
		`UPDATE agent_profile_app_approvals SET approved_by_oid = '` + testOid("A111111") + `' WHERE name = 'assistant' AND generation = 1`,
	} {
		// One simple query runs as one transaction, so a refusal rolls the whole fixture back.
		if _, err := e.db.pool.Exec(context.Background(), upd+`; ALTER TABLE agent_profile_generations DISABLE TRIGGER agent_profile_client_fixed; UPDATE agent_profile_generations SET identity_verified_at = NULL WHERE name = 'assistant' AND generation = 1; ALTER TABLE agent_profile_generations ENABLE TRIGGER agent_profile_client_fixed; UPDATE agent_profile_generations SET identity_verified_at = now() WHERE name = 'assistant' AND generation = 1`); err == nil {
			t.Errorf("first client id verified on an operator approval with a role clash: %s", upd)
		}
	}

	// A revoked app is not known: a later profile for it waits for the operator group again (S1 a).
	e.want(200, "POST", base+"/revocation", person("P999999"), `{"reason":"x"}`)
	sbase := nsBase + "aksel-studio/agentprofiles/second"
	r := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "second", "", "team-b/kodeverk=lookup")))
	e.want(200, "POST", sbase+"/approval", person("B444444"), grantBody(1, "team-b/kodeverk", r.Status.Grants[0].ContentHash))
	e.want(200, "POST", sbase+"/approval", person("A555555"), teamBody(1, r.Status.Pending.ContentHash))
	if got = decodeProfile(t, e.want(200, "GET", sbase, person("A555555"), "")); got.Status.PublishedGeneration != 0 {
		t.Fatalf("a revoked app must wait for the operator group: %+v", got.Status)
	}
	if got = decodeProfile(t, e.want(200, "POST", sbase+"/appapproval", appOpTok, teamBody(1, r.Status.Pending.ContentHash))); got.Status.PublishedGeneration != 1 {
		t.Fatalf("operator approval must publish: %+v", got.Status)
	}

	// An expired app is not known either (S1 c).
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_generations SET expires_at = now() - interval '1 minute' WHERE name = 'second'`); err != nil {
		t.Fatal(err)
	}
	got = decodeProfile(t, e.want(200, "GET", sbase, person("A555555"), ""))
	body = strings.Replace(profileJSON("aksel-studio", "second", got.Metadata.ResourceVersion, "team-b/kodeverk=lookup"), `"requestsPerMinute":30`, `"requestsPerMinute":20`, 1)
	q = decodeProfile(t, e.want(200, "PUT", sbase, person("A111111"), body))
	e.want(200, "GET", sbase+"/appapproval", appOpTok, "")
	e.do("POST", sbase+"/approval", person("B444444"), grantBody(2, "team-b/kodeverk", q.Status.Grants[0].ContentHash))
	e.want(200, "POST", sbase+"/approval", person("A555555"), teamBody(2, q.Status.Pending.ContentHash))
	if got = decodeProfile(t, e.want(200, "GET", sbase, person("A555555"), "")); got.Status.PublishedGeneration != 1 {
		t.Fatalf("an app with only expired history must wait for the operator group: %+v", got.Status)
	}

	// Another app in the same namespace is new.
	third := strings.Replace(profileJSON("aksel-studio", "third", "", "team-b/kodeverk=lookup"), `"studio-api"`, `"other-api"`, 1)
	r = decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), third))
	tbase := nsBase + "aksel-studio/agentprofiles/third"
	e.want(200, "POST", tbase+"/approval", person("B444444"), grantBody(1, "team-b/kodeverk", r.Status.Grants[0].ContentHash))
	e.want(200, "POST", tbase+"/approval", person("A555555"), teamBody(1, r.Status.Pending.ContentHash))
	if got = decodeProfile(t, e.want(200, "GET", tbase, person("A555555"), "")); got.Status.PublishedGeneration != 0 {
		t.Fatalf("a new app in a known namespace must wait for the operator group: %+v", got.Status)
	}
}

// #3715 S2: one person fills one approval role per generation: the team or
// the operator group, by oid or NAVident, in either order and in the database.
func TestRealPostgresProfileAppApprovalTwoRoles(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	// A555555 is in aksel-studio and here also in the operator group.
	both := groupTok(adminID, "A555555", operatorGroupID)
	base := nsBase + "aksel-studio/agentprofiles/assistant"
	p := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "assistant", "", "team-b/kodeverk=lookup")))
	whole := p.Status.Pending.ContentHash
	e.want(200, "POST", base+"/approval", person("B444444"), grantBody(1, "team-b/kodeverk", p.Status.Grants[0].ContentHash))

	// Team first, then the operator group: the same oid under another NAVident, and the same NAVident.
	e.want(200, "POST", base+"/approval", both, teamBody(1, whole))
	e.wantReason(403, ReasonSelfApproval, "POST", base+"/appapproval", claimsTok(map[string]any{"oid": testOid("A555555")}, adminID, "Q888888", operatorGroupID), teamBody(1, whole))
	e.wantReason(403, ReasonSelfApproval, "POST", base+"/appapproval", claimsTok(map[string]any{"oid": testOid("Q888888")}, adminID, "A555555", operatorGroupID), teamBody(1, whole))
	ctx := context.Background()
	// The database refuses the same publish from an older replica: same oid, or same NAVident.
	for _, sel := range []string{`'Q888888', approved_by_oid`, `approved_by, '` + testOid("Q888888") + `'::uuid`} {
		if _, err := e.db.pool.Exec(ctx, `INSERT INTO agent_profile_app_approvals SELECT namespace, name, generation, content_hash, `+sel+`
			FROM agent_profile_team_approvals WHERE name = 'assistant'`); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_resources SET published_generation = 1, pending_generation = NULL WHERE name = 'assistant'`); err == nil {
			t.Fatalf("the database published with one person as team and operator approver (%s)", sel)
		}
		if _, err := e.db.pool.Exec(ctx, `DELETE FROM agent_profile_app_approvals`); err != nil {
			t.Fatal(err)
		}
	}

	// Operator group first, then the team, on a new generation.
	got := decodeProfile(t, e.want(200, "GET", base, person("A666666"), ""))
	body := strings.Replace(profileJSON("aksel-studio", "assistant", got.Metadata.ResourceVersion, "team-b/kodeverk=lookup"), `"requestsPerMinute":30`, `"requestsPerMinute":20`, 1)
	q := decodeProfile(t, e.want(200, "PUT", base, person("A111111"), body))
	e.do("POST", base+"/approval", person("B444444"), grantBody(2, "team-b/kodeverk", q.Status.Grants[0].ContentHash))
	e.want(200, "POST", base+"/appapproval", both, teamBody(2, q.Status.Pending.ContentHash))
	e.wantReason(403, ReasonSelfApproval, "POST", base+"/approval", both, teamBody(2, q.Status.Pending.ContentHash))
	if got = decodeProfile(t, e.want(200, "POST", base+"/approval", person("A666666"), teamBody(2, q.Status.Pending.ContentHash))); got.Status.PublishedGeneration != 2 {
		t.Fatalf("two people must publish: %+v", got.Status)
	}
}

// GET shows a profile only if the generation it read is still the pending one for a new app.
func TestRealPostgresProfileAppApprovalViewRace(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base := nsBase + "aksel-studio/agentprofiles/assistant"
	p := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "assistant", "", "team-b/kodeverk=lookup")))
	t.Cleanup(func() { appViewHook = func() {} })
	appViewHook = func() {
		appViewHook = func() {}
		// A new generation replaces the one the first read saw.
		body := strings.Replace(profileJSON("aksel-studio", "assistant", p.Metadata.ResourceVersion, "team-b/kodeverk=lookup"), `"requestsPerMinute":30`, `"requestsPerMinute":20`, 1)
		e.want(200, "PUT", base, person("A111111"), body)
	}
	e.want(404, "GET", base+"/appapproval", appOpTok, "")
}

// Two first profiles for one app at once: without the operator group neither
// publishes; with it, the app lock lets exactly one take the client id.
func TestRealPostgresProfileAppApprovalConcurrent(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	names := []string{"c1", "c2"}
	hashes := map[string]string{}
	for _, n := range names {
		p := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", n, "", "team-b/kodeverk=lookup")))
		hashes[n] = p.Status.Pending.ContentHash
		e.want(200, "POST", nsBase+"aksel-studio/agentprofiles/"+n+"/approval", person("B444444"), grantBody(1, "team-b/kodeverk", p.Status.Grants[0].ContentHash))
	}
	all := func(path, tok string) {
		var wg sync.WaitGroup
		for _, n := range names {
			wg.Go(func() { e.do("POST", nsBase+"aksel-studio/agentprofiles/"+n+path, tok, teamBody(1, hashes[n])) })
		}
		wg.Wait()
	}
	published := func() int {
		var c int
		if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM agent_profile_resources WHERE namespace = 'aksel-studio' AND published_generation IS NOT NULL`).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	all("/approval", person("A555555"))
	if c := published(); c != 0 {
		t.Fatalf("%d first profiles published without the operator group", c)
	}
	all("/appapproval", appOpTok)
	if c := published(); c != 1 {
		t.Fatalf("%d profiles published with the operator group, want 1", c)
	}
}

// #3715 S7: only a person via my-copilot is person origin; an app client or the CI path is CI.
func TestCallerOrigin(t *testing.T) {
	for _, tc := range []struct {
		c    caller
		want string
	}{
		{caller{Ident: "A111111", Oid: testOid("A111111")}, originPerson},
		{caller{Ident: "A111111", Oid: testOid("A111111"), CI: true}, originCI},
		{caller{Ident: "A111111", Oid: testOid("A111111"), ClientID: otherClientID}, originCI},
		{caller{Ident: "A111111"}, originCI},
		{caller{Ident: "seed", Kind: "System"}, originCI},
	} {
		if got := tc.c.origin(); got != tc.want {
			t.Errorf("%+v: origin %q, want %q", tc.c, got, tc.want)
		}
	}
}
