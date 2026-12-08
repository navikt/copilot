package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// Threats from the principal design (#3776): one test per guard, each red
// when its guard is reverted.

const apBase = nsBase + "aksel-studio/agentprofiles"

// autonomousJSON is an Autonomous profile: no grants (no MCP).
func autonomousJSON(name, rv string) string {
	return strings.Replace(profileJSON("aksel-studio", name, rv), `"Delegated"`, `"Autonomous"`, 1)
}

// publishAutonomous creates name as Autonomous and publishes it with team copilot.
func (e *apisEnv) publishAutonomous(name string) AgentProfileV1 {
	e.t.Helper()
	p := decodeProfile(e.t, e.want(201, "POST", apBase, person("A111111"), autonomousJSON(name, "")))
	p = decodeProfile(e.t, e.want(200, "POST", apBase+"/"+name+"/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash)))
	if p.Status.PublishedGeneration == 0 {
		e.t.Fatalf("%s not published: %+v", name, p.Status)
	}
	return p
}

// putAutonomous submits name again as Autonomous.
func (e *apisEnv) putAutonomous(name string) AgentProfileV1 {
	e.t.Helper()
	cur := decodeProfile(e.t, e.want(200, "GET", apBase+"/"+name, person("A111111"), ""))
	return decodeProfile(e.t, e.want(200, "PUT", apBase+"/"+name, person("A111111"), autonomousJSON(name, cur.Metadata.ResourceVersion)))
}

func (e *apisEnv) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// Threat 12: principal is required and has two values; spec.mode is gone (F146).
func TestProfile_PrincipalRequired_422(t *testing.T) {
	e := newApisEnv(t)
	body := profileJSON("aksel-studio", "a", "", "copilot/dolly=hent")
	for name, b := range map[string]string{
		"missing": strings.Replace(body, `"principal":"Delegated",`, ``, 1),
		"other":   strings.Replace(body, `"Delegated"`, `"Application"`, 1),
		"case":    strings.Replace(body, `"Delegated"`, `"delegated"`, 1),
	} {
		if code, out := e.do("POST", apBase, person("A111111"), b); code != 422 || !strings.Contains(out, "spec.principal") {
			t.Errorf("%s: want 422 on spec.principal, got %d %s", name, code, out)
		}
	}
}

func TestProfile_ModeFieldRejected_400(t *testing.T) {
	e := newApisEnv(t)
	body := profileJSON("aksel-studio", "a", "", "copilot/dolly=hent")
	e.want(400, "POST", apBase, person("A111111"), strings.Replace(body, `"principal":"Delegated"`, `"principal":"Delegated","mode":"Delegated"`, 1))
}

// Threat 4: an Autonomous profile grants no MCP tools.
func TestProfile_AutonomousWithGrants_422(t *testing.T) {
	e := newApisEnv(t)
	body := strings.Replace(profileJSON("aksel-studio", "a", "", "copilot/dolly=hent"), `"Delegated"`, `"Autonomous"`, 1)
	e.wantReason(422, ReasonAutonomousNoMCP, "POST", apBase, person("A111111"), body)
	e.want(201, "POST", apBase, person("A111111"), autonomousJSON("a", ""))
}

// F155: the defaults table is what validation and the order path read.
func TestPrincipalDefaults_AutonomousReadOnly(t *testing.T) {
	a := principalDefaults[PrincipalAutonomous]
	if a.MaxMode != "read" || a.AllowPR || a.AllowMCP || a.MaxAttempts != 1 || riskRank[strings.ToLower(a.MaxRisk)] > riskRank[strings.ToLower(principalDefaults[PrincipalDelegated].MaxRisk)] {
		t.Fatalf("Autonomous defaults: %+v", a)
	}
	if _, err := canonJobSpec(AgentJobSpec{Type: "review", MaxAttempts: 2}, &boundProfile{Principal: PrincipalAutonomous}); err == nil {
		t.Fatal("an Autonomous job took two attempts")
	}
	if s, err := canonJobSpec(AgentJobSpec{Type: "review"}, &boundProfile{Principal: PrincipalAutonomous}); err != nil || s.MaxAttempts != 1 {
		t.Fatalf("Autonomous default attempts: %d %v", s.MaxAttempts, err)
	}
}

// Threat 5: the first Autonomous generation needs team copilot.
func TestProfile_AutonomousFirstTime_NeedsOperator(t *testing.T) {
	e := newApisEnv(t)
	p := decodeProfile(t, e.want(201, "POST", apBase, person("A111111"), autonomousJSON("a", "")))
	if p.Status.PublishedGeneration != 0 || !p.Status.AwaitingOperatorApproval {
		t.Fatalf("published without team copilot: %+v", p.Status)
	}
	e.want(200, "GET", apBase+"/a/operatorapproval", appOpTok, "")
	e.wantReason(403, ReasonNotOperatorTeam, "POST", apBase+"/a/operatorapproval", person("A555555"), teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	p = decodeProfile(t, e.want(200, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash)))
	if p.Status.PublishedGeneration != 1 || p.Status.OperatorApprovedBy == nil {
		t.Fatalf("not published after team copilot: %+v", p.Status)
	}
}

// Threat 5 and 15: the database refuses the publish without team copilot, as from an older replica.
func TestProfile_Trigger_AutonomousWithoutOperator(t *testing.T) {
	e := newApisEnv(t)
	e.want(201, "POST", apBase, person("A111111"), autonomousJSON("a", ""))
	_, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_resources SET published_generation = 1, pending_generation = NULL WHERE name = 'a'`)
	if err == nil || !strings.Contains(err.Error(), "no operator approval") {
		t.Fatalf("trigger let it through: %v", err)
	}
}

// G3 in the database: an operator row by the submitter does not count, as from an older replica.
func TestProfile_Trigger_OperatorNotSubmitter(t *testing.T) {
	e := newApisEnv(t)
	p := decodeProfile(t, e.want(201, "POST", apBase, person("A111111"), autonomousJSON("a", "")))
	// Such a row is refused on insert now; the publish trigger is the second line for one that got in before.
	e.exec(`ALTER TABLE agent_profile_operator_approvals DISABLE TRIGGER agent_profile_operator_approvals_not_submitter`)
	e.exec(`INSERT INTO agent_profile_operator_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid)
		VALUES ('aksel-studio', 'a', 1, '` + p.Status.Pending.ContentHash + `', 'A111111', '` + testOid("A111111") + `')`)
	_, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_resources SET published_generation = 1, pending_generation = NULL WHERE name = 'a'`)
	if err == nil || !strings.Contains(err.Error(), "no operator approval") {
		t.Fatalf("the submitter's own operator row published: %v", err)
	}
}

// Threat 6: a type change is a widening in both directions; only to Autonomous needs team copilot.
func TestProfile_Classify_PrincipalChangeWidens(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "aksel-studio", "a", "", "Read")
	p := e.putAutonomous("a")
	if p.Status.PublishedGeneration != 1 {
		t.Fatalf("type change published at once: %+v", p.Status)
	}
	if p.Status.PublishedGeneration != 1 || !p.Status.AwaitingOperatorApproval {
		t.Fatalf("to Autonomous without team copilot: %+v", p.Status)
	}
	e.want(200, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	// Back to Delegated: the server's owner team grants, team copilot is not asked (F180).
	cur := decodeProfile(t, e.want(200, "GET", apBase+"/a", person("A111111"), ""))
	p = decodeProfile(t, e.want(200, "PUT", apBase+"/a", person("A111111"), profileJSON("aksel-studio", "a", cur.Metadata.ResourceVersion, "copilot/dolly=hent")))
	if p.Status.Pending == nil || p.Status.PublishedGeneration != 2 || p.Status.AwaitingOperatorApproval {
		t.Fatalf("to Delegated: %+v", p.Status)
	}
	e.wantReason(409, ReasonOperatorApprovalNotNeeded, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
}

// Threat 7: revoke and re-create an Autonomous profile; team copilot again.
func TestProfile_AutonomousRecreated_NeedsOperator(t *testing.T) {
	e := newApisEnv(t)
	e.publishAutonomous("a")
	e.want(200, "POST", apBase+"/a/revocation", person("A555555"), `{"reason":"test"}`)
	cur := decodeProfile(t, e.want(200, "GET", apBase+"/a", person("A111111"), ""))
	body := strings.Replace(autonomousJSON("a", cur.Metadata.ResourceVersion), `"PVK"`, `"PVK-2"`, 1)
	p := decodeProfile(t, e.want(200, "PUT", apBase+"/a", person("A111111"), body))
	if !p.Status.AwaitingOperatorApproval {
		t.Fatalf("re-created Autonomous profile skips team copilot: %+v", p.Status)
	}
}

// Threat 2: a person never orders with an Autonomous profile, from my-copilot or through an app.
func TestOrder_PersonOnAutonomous_403PrincipalMismatch(t *testing.T) {
	e := newApisEnv(t)
	liveBinding(t, e.db, "aksel-studio", "auto-b", "auto", "studio-api", appClientID)
	e.publishAutonomous("auto")
	e.wantReason(403, ReasonPrincipalMismatch, "POST", nsBase+"aksel-studio/agentjobs", person("A111111"), jobJSON("aksel-studio", "x", `,"agentProfile":{"namespace":"aksel-studio","name":"auto"}`))
	// An app bound only for «På vegne av team»: a person's token through it is 403, not 401.
	e.exec(`UPDATE workload_binding_workloads SET principal = 'Autonomous'`)
	e.wantReason(403, ReasonPrincipalMismatch, "POST", nsBase+"aksel-studio/agentjobs", delegated("A111111"), jobJSON("aksel-studio", "y", ""))
	if n := e.count(`SELECT count(*) FROM runtime_jobs`); n != 0 {
		t.Fatalf("%d jobs", n)
	}
}

// Threats 3 and 8: the profile changes type between the checks and the insert; no job on the old type.
func TestOrder_RaceWithPrincipalPublish_NoOldJob(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "aksel-studio", "a", "", "Read")
	p := e.putAutonomous("a")
	orderHook = func() {
		e.want(200, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	}
	t.Cleanup(func() { orderHook = func() {} })
	e.wantReason(403, ReasonPrincipalMismatch, "POST", nsBase+"aksel-studio/agentjobs", person("A111111"), jobJSON("aksel-studio", "x", `,"agentProfile":{"namespace":"aksel-studio","name":"a"}`))
	if n := e.count(`SELECT count(*) FROM runtime_jobs`); n != 0 {
		t.Fatalf("%d jobs on the old type", n)
	}
}

// Threat 8: publishing a type change cancels the profile's queued and leased jobs.
func TestPublish_PrincipalChange_CancelsNonFinal(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "aksel-studio", "a", "", "Read")
	e.want(201, "POST", nsBase+"aksel-studio/agentjobs", person("A111111"), jobJSON("aksel-studio", "x", `,"agentProfile":{"namespace":"aksel-studio","name":"a"}`))
	p := e.putAutonomous("a")
	e.want(200, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	if n := e.count(`SELECT count(*) FROM runtime_jobs WHERE state = 'cancelled' AND command = 'cancel'`); n != 1 {
		t.Fatalf("job not cancelled: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action = 'job_cancel' AND detail->>'reason' = $1`, ReasonProfilePrincipalChanged); n != 1 {
		t.Fatalf("cancel audit rows: %d", n)
	}
	var id int64
	_ = e.db.pool.QueryRow(context.Background(), `SELECT id FROM runtime_jobs`).Scan(&id)
	wantStopped(t, e.db, id, "Failed", ReasonProfilePrincipalChanged, "System", "")
}

// Threat 8: a lease whose job principal is not the profile's is not live.
func TestLease_PrincipalMismatch_404(t *testing.T) {
	for name, change := range map[string]string{
		"profile": `UPDATE runtime_jobs SET principal = 'Autonomous'; UPDATE workload_binding_generations SET principal = 'Autonomous'`,
		"binding": `UPDATE workload_binding_generations SET principal = 'Autonomous'`,
	} {
		if _, code := appLease(t, change); code != 404 {
			t.Errorf("%s: lease with another principal: %d", name, code)
		}
	}
}

// Threat 8: a binding stops serving when its profile changes type, and the same spec again is a widening.
func TestPublish_PrincipalChange_BindingsPend(t *testing.T) {
	e := newWBEnv(t)
	e.publishBinding("b", studioWL)
	p := e.putAutonomous("assistant")
	e.want(200, "POST", apBase+"/assistant/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	b := decodeWB(t, e.want(200, "GET", wbBase+"/b", person("A111111"), ""))
	if c := condOfV1(b.Status.Conditions, "Ready"); c.Status != "False" || c.Reason != ReasonProfilePrincipalChanged {
		t.Fatalf("binding still Ready after a type change: %+v", c)
	}
	// F181 decision: a switch to Autonomous needs team copilot, in the API and in the database.
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "assistant", studioWL)
	if b.Status.Pending == nil || b.Status.PublishedGeneration != 1 || condOfV1(b.Status.Conditions, "PendingApproval").Reason != "AwaitingOperatorApproval" {
		t.Fatalf("the same spec under a new principal published without team copilot: %+v", b.Status)
	}
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE workload_binding_resources SET published_generation = 2 WHERE name = 'b'`); err == nil || !strings.Contains(err.Error(), "needs operator approval") {
		t.Fatalf("the database published a switch to Autonomous without team copilot: %v", err)
	}
	b = decodeWB(t, e.want(200, "POST", wbBase+"/b/operatorapproval", appOpTok, teamBody(b.Status.Pending.Generation, b.Status.Pending.ContentHash)))
	if b.Status.PublishedGeneration != 2 {
		t.Fatalf("team copilot's approval must publish the switch: %+v", b.Status)
	}
}

// Threat 8, backstop: the database refuses a binding generation whose principal is not the profile's now.
func TestWB_Trigger_PrincipalCurrent(t *testing.T) {
	e := newWBEnv(t)
	b := e.submitBinding(201, "b", "", "assistant", studioWL)
	e.exec(`UPDATE workload_binding_generations SET principal = 'Autonomous'`)
	e.wantReason(409, ReasonProfilePrincipalChanged, "POST", wbBase+"/b/operatorapproval", appOpTok, teamBody(b.Status.Pending.Generation, b.Status.Pending.ContentHash))
}

// Threat 13: one live binding per (workload, principal): another principal may bind the same workload,
// and a type change that collides is 409.
func TestProfile_PrincipalChangeCollides_409(t *testing.T) {
	e := newWBEnv(t)
	e.publishBinding("b", studioWL)
	e.publishAutonomous("auto")
	// A workload known through a Delegated binding still needs team copilot under Autonomous.
	a := e.submitBinding(201, "a", "", "auto", studioWL)
	if a.Status.Pending == nil || a.Status.PublishedGeneration != 0 {
		t.Fatalf("a new Autonomous binding of a known workload published without team copilot: %+v", a.Status)
	}
	e.want(200, "POST", wbBase+"/a/operatorapproval", appOpTok, teamBody(a.Status.Pending.Generation, a.Status.Pending.ContentHash))
	if n := e.count(`SELECT count(*) FROM workload_binding_workloads WHERE live`); n != 2 {
		t.Fatalf("live rows for one workload under two principals: %d", n)
	}
	p := e.putAutonomous("assistant")
	e.want(200, "POST", apBase+"/assistant/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	b := decodeWB(t, e.want(200, "GET", wbBase+"/b", person("A111111"), ""))
	e.wantReason(409, ReasonWorkloadInUse, "PUT", wbBase+"/b", person("A111111"), wbJSON("b", b.Metadata.ResourceVersion, "assistant", studioWL))
}

// Threat 11, Delegated half: a person's job is audited as User, never Application.
func TestAudit_DelegatedIsUser(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.want(201, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "x", ""))
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action = 'job_created' AND actor_kind = 'User' AND actor = 'A333333'`); n != 1 {
		t.Fatalf("job_created audited as User: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM runtime_jobs WHERE principal = 'Delegated' AND created_by_kind = 'User'`); n != 1 {
		t.Fatalf("job row: %d", n)
	}
}

// autonomousStudio turns team-a/studio and its workload binding Autonomous, as published, so app jobs on it are live.
func (e *jobEnv) autonomousStudio() {
	e.t.Helper()
	e.exec(`UPDATE agent_profile_generations SET spec = jsonb_set(spec, '{principal}', '"Autonomous"') WHERE namespace = 'team-a' AND name = 'studio'`)
	e.exec(`UPDATE workload_binding_generations SET principal = 'Autonomous' WHERE namespace = 'team-a' AND name = 'studio'`)
	e.exec(`UPDATE workload_binding_workloads SET principal = 'Autonomous' WHERE namespace = 'team-a' AND name = 'studio'`)
}

// appJob makes job id an Autonomous job ordered through team-a/studio's workload, live by ActiveLease's predicate.
func (e *jobEnv) appJob(id int64) {
	e.t.Helper()
	e.exec(`UPDATE runtime_jobs j SET principal = 'Autonomous', workload_client_id = w.client_id, workload_binding_uid = r.uid, workload_binding_generation = 1
		FROM workload_binding_resources r JOIN workload_binding_workloads w ON w.namespace = r.namespace AND w.name = r.name AND w.generation = 1
		WHERE r.namespace = 'team-a' AND r.name = 'studio' AND j.id = $1`, id)
}

// leasedApp is leased for an app job on team-a/studio (appJob), made one before the claim.
func (e *jobEnv) leasedApp() (int64, string) {
	e.t.Helper()
	job := e.createJob(`{"kind":"review","max_attempts":1}`)
	e.appJob(job)
	c, l := e.claim(tok(int(job)))
	if c != http.StatusOK {
		e.t.Fatalf("claim: %d", c)
	}
	return job, l.LeaseID
}

// F155: an Autonomous app spends at most 25 USD over 24 hours across its jobs; a person's job is not counted.
func TestBudget_AutonomousAppDailyCap(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	person, personLease := e.leased() // Delegated on its own profile: not the app's daily cap
	liveProfile(t, e.db, "team-a", "own", "", "Read")
	e.exec(`UPDATE runtime_jobs SET submitted_spec = '{"agentProfile":{"namespace":"team-a","name":"own"}}' WHERE id = $1`, person)
	e.autonomousStudio()
	var jobs []int64
	var leases []string
	for range 6 {
		j, l := e.leasedApp()
		jobs, leases = append(jobs, j), append(leases, l)
	}
	for i := range 5 {
		e.reserve(jobs[i], leases[i], JobBudgetCapMicroUSD)
	}
	if _, err := e.db.Reserve(ctx, person, personLease, resID(), usd); err != nil {
		t.Fatalf("person job: %v", err)
	}
	if _, err := e.db.Reserve(ctx, jobs[5], leases[5], resID(), 1); !errors.Is(err, ErrJobBudgetExceeded) {
		t.Fatalf("over the app's daily cap: %v", err)
	}
	if e.jobCommand(jobs[5]) != "kill" {
		t.Fatal("job over the app's daily cap not killed")
	}
}

// Threat 5: team copilot's approver is not the submitter, by NAVident or by oid (G6, F181).
func TestProfile_OperatorNotSubmitter(t *testing.T) {
	e := newApisEnv(t)
	p := decodeProfile(t, e.want(201, "POST", apBase, person("A111111"), autonomousJSON("a", "")))
	body := teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash)
	e.wantReason(403, ReasonSelfApproval, "POST", apBase+"/a/operatorapproval", groupTok(adminID, "A111111", operatorGroupID), body)
	e.wantReason(403, ReasonSelfApproval, "POST", apBase+"/a/operatorapproval", claimsTok(map[string]any{"oid": testOid("A111111")}, adminID, "O777777", operatorGroupID), body)
	e.want(200, "POST", apBase+"/a/operatorapproval", appOpTok, body)
}

// Threat 8, round trip: a binding approved before the profile's last type change never serves again,
// even when the type changes back; the same spec again needs the team.
func TestWB_ApprovedBeforeTypeChange_Stale(t *testing.T) {
	e := newWBEnv(t)
	b := e.publishBinding("b", studioWL)
	via := "user:" + b.Status.Workloads[0].ClientID + ":A111111"
	e.want(201, "POST", nsBase+"aksel-studio/agentjobs", via, jobJSON("aksel-studio", "before", ""))
	e.exec(`UPDATE agent_profile_resources SET principal_changed_at = clock_timestamp() WHERE name = 'assistant'`)
	b = decodeWB(t, e.want(200, "GET", wbBase+"/b", person("A111111"), ""))
	if c := condOfV1(b.Status.Conditions, "Ready"); c.Status != "False" || c.Reason != ReasonProfilePrincipalChanged {
		t.Fatalf("stale binding Ready: %+v", c)
	}
	e.wantReason(401, ReasonUnknownClient, "POST", nsBase+"aksel-studio/agentjobs", via, jobJSON("aksel-studio", "x", ""))
	// Still Delegated: the team publishes it again alone (F180).
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "assistant", studioWL)
	if b.Status.Pending != nil || b.Status.PublishedGeneration != 2 || condOfV1(b.Status.Conditions, "Ready").Status != "True" {
		t.Fatalf("the same spec after a type change: %+v", b.Status)
	}
}

func TestLease_BindingApprovedBeforeTypeChange_404(t *testing.T) {
	if _, code := appLease(t, `UPDATE agent_profile_resources SET principal_changed_at = clock_timestamp()`); code != 404 {
		t.Fatalf("lease on a stale binding: %d", code)
	}
}

// The hash covers maxRisk as written: only the exact spelling is valid.
func TestProfile_MaxRiskExactSpelling_422(t *testing.T) {
	e := newApisEnv(t)
	body := strings.Replace(profileJSON("aksel-studio", "a", "", "copilot/dolly=hent"), `"Read"`, `"read"`, 1)
	if code, out := e.do("POST", apBase, person("A111111"), body); code != 422 || !strings.Contains(out, "spec.grants.maxRisk") {
		t.Fatalf("lowercase maxRisk: %d %s", code, out)
	}
}

// A type change never turns a kill into a cancel.
func TestPublish_PrincipalChange_KeepsKill(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "aksel-studio", "a", "", "Read")
	e.want(201, "POST", nsBase+"aksel-studio/agentjobs", person("A111111"), jobJSON("aksel-studio", "x", `,"agentProfile":{"namespace":"aksel-studio","name":"a"}`))
	e.exec(`UPDATE runtime_jobs SET state = 'leased', command = 'kill'`)
	p := e.putAutonomous("a")
	e.want(200, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	if n := e.count(`SELECT count(*) FROM runtime_jobs WHERE command = 'kill'`); n != 1 {
		t.Fatal("kill downgraded to cancel")
	}
}

// Team copilot never approves an expired generation or one from before a revoke.
func TestProfile_OperatorOrderAndRevoke(t *testing.T) {
	e := newApisEnv(t)
	p := decodeProfile(t, e.want(201, "POST", apBase, person("A111111"), autonomousJSON("a", "")))
	e.exec(`UPDATE agent_profile_generations SET created_at = now() - interval '400 days'`)
	e.want(404, "GET", apBase+"/a/operatorapproval", appOpTok, "")
	e.exec(`UPDATE agent_profile_generations SET created_at = now()`)
	e.want(200, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	// A pending generation from before the revoke, left by an older replica.
	q := e.putAutonomous("a")
	q = decodeProfile(t, e.want(200, "PUT", apBase+"/a", person("A111111"), strings.Replace(autonomousJSON("a", q.Metadata.ResourceVersion), `"PVK"`, `"PVK-3"`, 1)))
	e.want(200, "POST", apBase+"/a/revocation", person("A555555"), `{"reason":"test"}`)
	e.exec(`UPDATE agent_profile_resources SET pending_generation = (SELECT max(generation) FROM agent_profile_generations WHERE name = 'a')`)
	e.wantReason(409, ReasonProfileRevoked, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(int(q.Metadata.Generation), q.Status.PublishedContentHash))
}

// Threat 12 and 15: the database refuses to publish a generation without a known principal.
func TestProfile_Trigger_UnknownPrincipal(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "aksel-studio", "a", "", "Read")
	e.exec(`INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, submitted_by, submitted_by_kind, grant_hashes) SELECT namespace, name, 2, spec - 'principal', 'v1:y', 'A111111', 'User', grant_hashes FROM agent_profile_generations WHERE name = 'a'`)
	e.exec(`INSERT INTO agent_profile_team_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid) VALUES ('aksel-studio', 'a', 2, 'v1:y', 'A555555', '` + testOid("A555555") + `')`)
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_resources SET published_generation = 2 WHERE name = 'a'`); err == nil || !strings.Contains(err.Error(), "no known principal") {
		t.Fatalf("published without a principal: %v", err)
	}
}

// Every publish path stamps a type change, an older replica's included: the trigger sets principal_changed_at.
func TestProfile_Trigger_StampsPrincipalChange(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "aksel-studio", "a", "", "Read")
	p := e.putAutonomous("a")
	e.exec(`INSERT INTO agent_profile_operator_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid)
		VALUES ('aksel-studio', 'a', 2, '` + p.Status.Pending.ContentHash + `', 'O777777', '` + testOid("O777777") + `')`)
	e.exec(`UPDATE agent_profile_resources SET published_generation = 2, pending_generation = NULL WHERE name = 'a'`)
	if n := e.count(`SELECT count(*) FROM agent_profile_resources WHERE name = 'a' AND principal_changed_at IS NOT NULL`); n != 1 {
		t.Fatal("a type change published outside Go left no stamp")
	}
}

// A binding generation submitted before the profile's type change never publishes: its approvals were for the old type.
func TestWB_PendingBeforeTypeChange_409(t *testing.T) {
	e := newWBEnv(t)
	b := e.submitBinding(201, "b", "", "assistant", studioWL)
	e.exec(`UPDATE agent_profile_resources SET principal_changed_at = clock_timestamp() WHERE name = 'assistant'`)
	e.wantReason(409, ReasonProfilePrincipalChanged, "POST", wbBase+"/b/operatorapproval", appOpTok, teamBody(b.Status.Pending.Generation, b.Status.Pending.ContentHash))
}

// A stale published generation does not discard a matching pending one: applying it again keeps its approvals.
func TestWB_StalePublished_KeepsPendingMatch(t *testing.T) {
	e := newWBEnv(t)
	b := e.publishBinding("b", studioWL)
	e.exec(`UPDATE agent_profile_resources SET principal_changed_at = clock_timestamp() WHERE name = 'assistant'`)
	e.apps.set(studioWL, otherClientID, nil) // a new client id waits for team copilot
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "assistant", studioWL)
	gen := b.Status.Pending.Generation
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "assistant", studioWL)
	if b.Status.Pending == nil || b.Status.Pending.Generation != gen {
		t.Fatalf("re-applying the pending spec replaced it: %+v", b.Status.Pending)
	}
}

// W2 (#3760): whoever granted access in a generation is not also its operator approver, matched on oid or
// NAVident. Autonomous has no grants today, so the grant row is written directly, as an older replica could.
func TestProfile_GrantorIsNotOperator(t *testing.T) {
	for name, grant := range map[string]string{
		"oid":      `INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by, granted_by_oid) VALUES ('aksel-studio', 'a', 1, 'copilot/x', 'h', 'X000000', $1::uuid)`,
		"NAVident": `INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by) VALUES ('aksel-studio', 'a', 1, 'copilot/x', 'h', 'O777777') RETURNING $1::text`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newApisEnv(t)
			p := decodeProfile(t, e.want(201, "POST", apBase, person("A111111"), autonomousJSON("a", "")))
			if _, err := e.db.pool.Exec(context.Background(), grant, testOid("O777777")); err != nil {
				t.Fatal(err)
			}
			e.wantReason(403, ReasonSelfApproval, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
			// The trigger refuses the same publish when the approval row is written directly.
			ctx := context.Background()
			if _, err := e.db.pool.Exec(ctx, `INSERT INTO agent_profile_operator_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid)
				SELECT namespace, name, generation, spec_hash, 'O777777', $1::uuid FROM agent_profile_generations WHERE name = 'a' AND generation = 1`, testOid("O777777")); err != nil {
				t.Fatal(err)
			}
			_, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_resources SET published_generation = 1, pending_generation = NULL WHERE name = 'a'`)
			if err == nil || !strings.Contains(err.Error(), "no operator approval") {
				t.Fatalf("trigger let the grantor approve: %v", err)
			}
		})
	}
}

// W2 (#3760): the grant table refuses a grant from the generation's operator approver, by oid or NAVident, whatever writes it.
func TestProfile_GrantTrigger_OperatorCannotGrant(t *testing.T) {
	for name, grant := range map[string]string{
		"oid":      `INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by, granted_by_oid) VALUES ('team-a', 'studio', 1, 'copilot/x', 'h', 'X000000', $1::uuid)`,
		"NAVident": `INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by) VALUES ('team-a', 'studio', 1, 'copilot/x', 'h', 'O777777') RETURNING $1::text`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newApisEnv(t)
			liveProfile(t, e.db, "team-a", "studio", "", "Read")
			ctx := context.Background()
			if _, err := e.db.pool.Exec(ctx, `INSERT INTO agent_profile_operator_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid) VALUES ('team-a', 'studio', 1, 'v1:x', 'O777777', $1::uuid)`, testOid("O777777")); err != nil {
				t.Fatal(err)
			}
			if _, err := e.db.pool.Exec(ctx, grant, testOid("O777777")); err == nil || !strings.Contains(err.Error(), "cannot also grant") {
				t.Fatalf("trigger let the operator approver grant: %v", err)
			}
		})
	}
}
