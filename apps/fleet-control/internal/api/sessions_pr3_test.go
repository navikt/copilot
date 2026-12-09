package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/navikt/copilot/fleet-control/internal/canon"
)

const otherAppID = "66666666-6666-4666-8666-666666666666"

// autonomousViaApp creates an Autonomous agentøkt as if appClientID had started it (create through an app
// is refused for Autonomous today, so the row is marked), with another bound app of team-a beside it.
func autonomousViaApp(t *testing.T, e *runEnv, name string) {
	t.Helper()
	autonomousProfile(t, e, "lag", "")
	e.create(userTok("A111111"), name, "lag")
	e.exec(`UPDATE agent_sessions SET created_by_azp = $1 WHERE name = $2`, appClientID, name)
	e.endLiveRun(name)
	liveProfile(t, e.db, "team-a", "andre", "", "Read")
	liveBinding(t, e.db, "team-a", "andre", "andre", "andre-api", otherAppID)
}

// A member of the profile's team decides a ProfileTeam request through the app that started the agentøkt
// (part 5); the new kjøring runs without the app's binding and without a token. Guard: authOnly in
// lockForRun (reverted, the stored-binding check refuses with 403 because the Autonomous agentøkt has none).
func TestRealPostgresDecisionAutonomousViaTeamApp(t *testing.T) {
	e := sessEnv(t)
	autonomousViaApp(t, e, "aut")
	id := e.pendingRequest("aut", "ProfileTeam")
	// The app shows the request before it enables Approve (14.1).
	if rec := do(t, e.h, http.MethodGet, sessBase+"/aut/inputrequests/"+id, delegated("A222222"), ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tittel"`) {
		t.Fatalf("team app GET request = %d %s", rec.Code, rec.Body)
	}
	rec := decide(e, delegated("A222222"), "aut", id, argsHash)
	if rec.Code != http.StatusOK {
		t.Fatalf("member via team app = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := e.scalar(`SELECT state || '/' || (approved_for_run IS NOT NULL)::text FROM agent_input_requests WHERE id = $1`, id); got != "Approved/true" {
		t.Errorf("request = %s", got)
	}
	if got := e.scalar(`SELECT r.trigger || '/' || (SELECT count(*) FROM run_tokens t WHERE t.run_uid = r.uid)::text FROM agent_runs r WHERE r.input_request = $1`, id); got != "Decision/0" {
		t.Errorf("new kjøring = %s, want Decision/0 (no approver token stored)", got)
	}
	if got := e.scalar(`SELECT binding_name FROM agent_sessions WHERE name = 'aut'`); got != "<nil>" {
		t.Errorf("binding stored on the Autonomous agentøkt: %s", got)
	}
}

// The app's binding must still bind the app to the agentøkt's profile, checked on its own: a binding that
// moved to another profile refuses a follow-up even when the stored binding matches. Guard: the b.Profile
// check in lockForRun (reverted, the follow-up locks).
func TestRealPostgresLockForRunBindingProfile(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "bp", "studio")
	e.endLiveRun("bp")
	peek, err := e.db.sessionByName(t.Context(), "team-a", "bp", false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := sessionScope(t.Context(), e.db, caller{ClientID: appClientID, Teams: []string{"team-a"}}, "team-a")
	if err != nil {
		t.Fatal(err)
	}
	b.Profile = "en-annen"
	err = pgx.BeginFunc(t.Context(), e.db.pool, func(tx pgx.Tx) error { _, lockErr := lockForRun(t.Context(), tx, b, peek); return lockErr })
	if err == nil || !strings.Contains(err.Error(), "another agent profile") {
		t.Errorf("lockForRun with the binding on another profile = %v, want 403", err)
	}
}

// A budget closure is a close like any other: pending requests expire and the stream gets session.closed.
// Guard: closeSessionExtras in closeOverBudget (reverted, the request stays Pending and no event is written).
func TestRealPostgresBudgetCloseEndsStream(t *testing.T) {
	e := newRunEnv(t)
	session, run := e.queueRun("team-a", "dyr", time.Hour)
	l := e.claimed(tok(1))
	e.exec(`INSERT INTO run_budget_calls (id, run_uid, lease_id, reserved_micro_usd, charged_micro_usd, outcome, closed_at)
		VALUES (gen_random_uuid(), $1, $2, 25000000, 25000000, 'settled', now())`, run, l.LeaseID)
	e.exec(`INSERT INTO agent_input_requests (session_uid, run_uid, profile_generation, arguments_hash, approver_policy, server, route, tool, arguments)
		VALUES ($1, $2, 1, $3, 'SessionPrincipal', 'copilot/dolly', 'https://dolly.example/mcp', 'opprett', '{}')`, session, run, argsHash)
	if code := e.finish("complete", run, l.LeaseID, "Completed"); code != http.StatusNoContent {
		t.Fatalf("complete = %d", code)
	}
	if got := e.scalar(`SELECT closed_reason FROM agent_sessions WHERE uid = $1`, session); got != "BudgetExceeded" {
		t.Fatalf("closed_reason = %s", got)
	}
	if got := e.scalar(`SELECT state FROM agent_input_requests WHERE session_uid = $1`, session); got != "Expired" {
		t.Errorf("pending request after budget close = %s, want Expired", got)
	}
	if got := e.scalar(`SELECT count(*)::text FROM agent_session_events WHERE session_uid = $1 AND type = 'session.closed' AND data->>'reason' = 'BudgetExceeded'`, session); got != "1" {
		t.Errorf("session.closed events = %s, want 1", got)
	}
	if got := e.scalar(`SELECT count(*)::text FROM audit_events WHERE action = 'session_closed' AND session_uid = $1 AND detail->>'reason' = 'BudgetExceeded'`, session); got != "1" {
		t.Errorf("session_closed audit rows = %s, want 1", got)
	}
}

// Pause (the kill switch) stops the kjøring and leaves the agentøkt open: Idle with reason KillSwitch, a
// pending request stays and keeps InputRequired (14.16), and a message is 503 KillSwitchOn. Guard: the
// Paused case in state() (reverted, the reason is Idle).
func TestRealPostgresPauseLeavesSessionIdle(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "p1", "studio")
	e.create(delegated("A111111"), "p2", "studio")
	e.endLiveRun("p2")
	id := e.pendingRequest("p2", "SessionPrincipal")
	if err := e.db.SetKillSwitch(t.Context(), caller{Kind: "User", Ident: "B111111"}, "team:team-a", true, "øvelse"); err != nil {
		t.Fatal(err)
	}
	cond := func(name string) (string, string) {
		rec := do(t, e.h, http.MethodGet, sessBase+"/"+name, userTok("A222222"), "")
		var s AgentSession
		if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil || len(s.Status.Conditions) != 1 {
			t.Fatalf("get %s = %d %s", name, rec.Code, rec.Body)
		}
		return s.Status.Conditions[0].Type, s.Status.Conditions[0].Reason
	}
	if typ, reason := cond("p1"); typ != SessionIdle || reason != ReasonRunKillSwitch {
		t.Errorf("paused agentøkt = %s/%s, want Idle/KillSwitch", typ, reason)
	}
	if typ, _ := cond("p2"); typ != SessionInputRequired {
		t.Errorf("paused agentøkt with a pending request = %s, want InputRequired", typ)
	}
	if got := e.scalar(`SELECT state FROM agent_input_requests WHERE id = $1`, id); got != "Pending" {
		t.Errorf("request under Pause = %s, want Pending", got)
	}
	if got := e.scalar(`SELECT count(*)::text FROM agent_sessions WHERE closed_at IS NOT NULL`); got != "0" {
		t.Errorf("Pause closed %s agentøkter", got)
	}
	if rec := do(t, e.h, http.MethodPost, sessBase+"/p1/messages", delegated("A111111"), `{"text":"hei"}`); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), ReasonKillSwitchOn) {
		t.Errorf("message under Pause = %d %s, want 503 KillSwitchOn", rec.Code, rec.Body)
	}
}

// GET inputrequests/{id} returns exactly that request, under the list's visibility. Guard: the id filter
// (reverted, the first request of the agentøkt answers).
func TestRealPostgresGetInputRequest(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "g1", "studio")
	e.endLiveRun("g1")
	first := e.pendingRequest("g1", "SessionPrincipal")
	e.exec(`UPDATE agent_input_requests SET state = 'Rejected' WHERE id = $1`, first)
	second := e.pendingRequestOnNewRun("g1", "SessionPrincipal")
	rec := do(t, e.h, http.MethodGet, sessBase+"/g1/inputrequests/"+second, delegated("A111111"), "")
	var got InputRequest
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.ID != second {
		t.Errorf("GET second = %d %s", rec.Code, rec.Body)
	}
	if len(got.Arguments) == 0 || got.Server == "" {
		t.Errorf("content reader got no arguments or target: %s", rec.Body)
	}
	// Metadata readers via /fleet get the request without arguments or target (part 14.9, 14.11).
	for who, tok := range map[string]string{"/fleet person": userTok("A111111"), "team member": userTok("A222222")} {
		rec := do(t, e.h, http.MethodGet, sessBase+"/g1/inputrequests/"+second, tok, "")
		var m map[string]any
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &m) != nil || m["id"] != second || m["argumentsHash"] == "" || m["argumentsHash"] == nil {
			t.Errorf("%s = %d %s, want metadata", who, rec.Code, rec.Body)
		}
		for _, k := range []string{"arguments", "server", "route"} {
			if _, ok := m[k]; ok {
				t.Errorf("%s sees %s: %s", who, k, rec.Body)
			}
		}
	}
	if rec := do(t, e.h, http.MethodGet, sessBase+"/g1/inputrequests/"+second, userTok("C333333"), ""); rec.Code != http.StatusNotFound {
		t.Errorf("outsider = %d, want 404", rec.Code)
	}
	// A Delegated agentøkt started via /fleet: its person is a content reader there, yet /fleet never shows
	// arguments (part 14.11). Guard: the /fleet clause in content (reverted, the arguments show).
	e.create(userTok("A111111"), "g2", "studio")
	e.endLiveRun("g2")
	e.pendingRequest("g2", "SessionPrincipal")
	if rec := do(t, e.h, http.MethodGet, sessBase+"/g2/inputrequests", userTok("A111111"), ""); rec.Code != http.StatusOK ||
		strings.Contains(rec.Body.String(), `"arguments"`) || !strings.Contains(rec.Body.String(), `"argumentsHash"`) {
		t.Errorf("/fleet starter = %d %s, want metadata", rec.Code, rec.Body)
	}
	for _, id := range []string{otherUUID, "not-a-uuid"} {
		if rec := do(t, e.h, http.MethodGet, sessBase+"/g1/inputrequests/"+id, delegated("A111111"), ""); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", id, rec.Code)
		}
	}
}

// The run routes list an agentøkt's kjøringer for every metadata reader, without the worker's message.
func TestRealPostgresSessionRuns(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "r1", "studio")
	e.exec(`UPDATE agent_runs SET state = 'Failed', reason = 'HarnessError', message = 'hemmelig feil', finished_at = now() WHERE session_uid = $1`, e.sessionUID("r1"))
	rec := do(t, e.h, http.MethodGet, sessBase+"/r1/runs", userTok("A222222"), "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"r1-r1"`) || !strings.Contains(rec.Body.String(), `"outcome":"HarnessError"`) {
		t.Fatalf("runs = %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "hemmelig") {
		t.Error("the run list carries the worker's message")
	}
	if rec := do(t, e.h, http.MethodGet, sessBase+"/r1/runs/r1-r1", delegated("A111111"), ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"trigger":"Create"`) {
		t.Errorf("run get = %d %s", rec.Code, rec.Body)
	}
	// Only the canonical name, read by (session_uid, n). Guard: the name parse in sessionRuns.
	for _, name := range []string{"r1-r2", "r1-r01", "r1-r0", "x-r1", "r1-1", "r1-r9999999999", "r1-r-1"} {
		if rec := do(t, e.h, http.MethodGet, sessBase+"/r1/runs/"+name, delegated("A111111"), ""); rec.Code != http.StatusNotFound {
			t.Errorf("run %s = %d, want 404", name, rec.Code)
		}
	}
	if rec := do(t, e.h, http.MethodGet, sessBase+"/r1/runs", userTok("C333333"), ""); rec.Code != http.StatusNotFound {
		t.Errorf("other team = %d, want 404", rec.Code)
	}
}

// followUp queues a kjøring of trigger on a new agentøkt in team-a, with what PR2's routes store with it.
func (e *runEnv) followUp(name, trigger, decision string) string {
	e.t.Helper()
	session, first := e.queueRun("team-a", name, time.Hour)
	e.exec(`UPDATE agent_runs SET state = 'Succeeded', finished_at = now() WHERE uid = $1`, first)
	run := e.scalar(`INSERT INTO agent_runs (session_uid, n, trigger, profile_generation, deadline) VALUES ($1, 2, $2, 1, now() + interval '1 hour') RETURNING uid::text`, session, trigger)
	switch trigger {
	case TriggerMessage:
		e.exec(`INSERT INTO agent_session_events (session_uid, id, run_uid, type, source, data) VALUES ($1, 1, $2, 'message.completed', 'Harness', '{"role":"user","text":"fra sandkassen"}'),
			($1, 2, $2, 'message.completed', 'Fleet', '{"role":"user","text":"neste"}')`, session, run)
	case TriggerDecision:
		id := e.scalar(`INSERT INTO agent_input_requests (session_uid, run_uid, profile_generation, arguments_hash, approver_policy, server, route, tool, arguments, state, decision, decision_reason, approved_for_run)
			VALUES ($1, $2, 1, $3, 'SessionPrincipal', 'copilot/dolly', 'https://dolly.example/mcp', 'opprett', '{"tittel":"x","tom":null}', 'Pending', $4, 'fordi', $5) RETURNING id::text`,
			session, first, argsHash, map[string]string{"Approve": "Approve", "Reject": "Reject"}[decision], run)
		e.exec(`UPDATE agent_input_requests SET state = $2 WHERE id = $1`, id, map[string]string{"Approve": "Approved", "Reject": "Rejected"}[decision])
		e.exec(`UPDATE agent_runs SET input_request = $2 WHERE uid = $1`, run, id)
	}
	return run
}

// The worker gets what a follow-up kjøring answers: the user's message (never a harness event), or the
// decision with the stored call, exactly as approved, on Approve only (14.14). Guards: e.source = 'Fleet'
// (the harness event comes first), the stored arguments sent as they are (the null in the arguments survives).
func TestRealPostgresClaimFollowUpPayload(t *testing.T) {
	for _, tc := range []struct{ trigger, decision, message, resume string }{
		{TriggerMessage, "", `{"text":"neste"}`, ""},
		{TriggerDecision, "Approve", "", `"toolCall":{"server":"copilot/dolly","route":"https://dolly.example/mcp","tool":"opprett","arguments":{"tittel":"x","tom":null}}`},
		{TriggerDecision, "Reject", "", `"decision":"Reject"`},
	} {
		t.Run(tc.trigger+tc.decision, func(t *testing.T) {
			e := newRunEnv(t)
			run := e.followUp("f", tc.trigger, tc.decision)
			l := e.claimed(tok(1))
			if l.RunUID != run || l.Trigger != tc.trigger {
				t.Fatalf("lease = %+v", l)
			}
			if tc.message != "" && string(l.Message) != tc.message {
				t.Errorf("message = %s, want %s", l.Message, tc.message)
			}
			if tc.resume != "" && (!strings.Contains(string(l.Resume), tc.resume) || !strings.Contains(string(l.Resume), `"reason":"fordi"`)) {
				t.Errorf("resume = %s, want %s", l.Resume, tc.resume)
			}
			if tc.trigger == TriggerDecision && string(l.Message) != "null" && l.Message != nil {
				t.Errorf("Decision run carries a message: %s", l.Message)
			}
			if tc.decision == "Reject" && strings.Contains(string(l.Resume), "toolCall") {
				t.Errorf("Reject carries a toolCall: %s", l.Resume)
			}
		})
	}
}

// 14.7: grants that need approval reach only a caller that sent Fleet-Capabilities: approval=v1, and every
// answer says policyVersion 1. Guard: the filter in activeLease (reverted, an old gateway gets the write grant).
func TestRealPostgresLeaseLookupApprovalCapability(t *testing.T) {
	e, run, lease := tokenEnv(t)
	e.exec(`UPDATE agent_profile_generations SET spec = jsonb_set(spec, '{grants,0,maxRisk}', '"Write"') WHERE namespace = 'team-a' AND name = 'studio'`)
	lookup := func(caps string) ActiveLease {
		req := httptest.NewRequest(http.MethodGet, leaseLookupPath+"?run_uid="+run+"&lease_id="+lease, nil)
		req.Header.Set("Authorization", "Bearer "+gatewayID)
		if caps != "" {
			req.Header.Set("Fleet-Capabilities", caps)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		var l ActiveLease
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &l) != nil {
			t.Fatalf("lookup = %d %s", rec.Code, rec.Body)
		}
		return l
	}
	old := lookup("")
	if old.PolicyVersion != 1 || len(old.Grants) != 0 {
		t.Errorf("without the capability = %+v, want no grants", old)
	}
	cur := lookup("tracing=v2, approval=v1")
	if cur.PolicyVersion != 1 || len(cur.Grants) != 1 || cur.Grants[0].Approval != ApprovalRequired || cur.Grants[0].Route != "copilot/dolly" {
		t.Errorf("with the capability = %+v, want the write grant as Required", cur.Grants)
	}
}

// An app reads the team's Autonomous agentøkt and carries decisions, but neither continues nor stops it.
// Guards: the app check in postMessage and in stopSession (reverted, 403 or 200).
func TestRealPostgresAppNeverContinuesAutonomous(t *testing.T) {
	e := sessEnv(t)
	autonomousViaApp(t, e, "aut")
	for path, body := range map[string]string{"messages": `{"text":"hei"}`, "interruption": `{}`, "termination": `{"mode":"Kill"}`} {
		if rec := do(t, e.h, http.MethodPost, sessBase+"/aut/"+path, delegated("A222222"), body); rec.Code != http.StatusNotFound {
			t.Errorf("app %s = %d %s, want 404", path, rec.Code, rec.Body)
		}
	}
	if got := e.scalar(`SELECT (closed_at IS NULL)::text FROM agent_sessions WHERE name = 'aut'`); got != "true" {
		t.Error("an app closed the team's agentøkt")
	}
}

// ?state filters the request list for content readers too (14.1). Guard: the state predicate.
func TestRealPostgresInputRequestStateFilter(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "sf", "studio")
	e.endLiveRun("sf")
	first := e.pendingRequest("sf", "SessionPrincipal")
	e.exec(`UPDATE agent_input_requests SET state = 'Rejected' WHERE id = $1`, first)
	pending := e.pendingRequestOnNewRun("sf", "SessionPrincipal")
	rec := do(t, e.h, http.MethodGet, sessBase+"/sf/inputrequests?state=Pending", delegated("A111111"), "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), first) || !strings.Contains(rec.Body.String(), pending) {
		t.Errorf("state=Pending = %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, e.h, http.MethodGet, sessBase+"/sf/inputrequests?state=Nope", delegated("A111111"), ""); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("unknown state = %d, want 422", rec.Code)
	}
}

// A charge closed after the kjøring ended can take the agentøkt to its cap: it closes like settleRun's.
// Guard: the closeOverBudget call for an ended run in CloseCall (reverted, the agentøkt stays open).
func TestRealPostgresLateChargeClosesSession(t *testing.T) {
	e := newRunEnv(t)
	session, run := e.queueRun("team-a", "sen", time.Hour)
	l := e.claimed(tok(1))
	call := newUUID()
	if _, _, err := e.db.Reserve(t.Context(), run, l.LeaseID, call, 1_000_000); err != nil {
		t.Fatal(err)
	}
	if code := e.finish("complete", run, l.LeaseID, "Completed"); code != http.StatusNoContent {
		t.Fatalf("complete = %d", code)
	}
	e.exec(`INSERT INTO agent_input_requests (session_uid, run_uid, profile_generation, arguments_hash, approver_policy, server, route, tool, arguments)
		VALUES ($1, $2, 1, $3, 'SessionPrincipal', 'copilot/dolly', 'https://dolly.example/mcp', 'opprett', '{}')`, session, run, argsHash)
	if _, _, err := e.db.CloseCall(t.Context(), run, l.LeaseID, call, BudgetSettle, 25_000_000); err != nil {
		t.Fatal(err)
	}
	if got := e.scalar(`SELECT COALESCE(closed_reason, 'open') FROM agent_sessions WHERE uid = $1`, session); got != "BudgetExceeded" {
		t.Errorf("after a late charge over the cap = %s, want BudgetExceeded", got)
	}
	if got := e.scalar(`SELECT state FROM agent_input_requests WHERE session_uid = $1`, session); got != "Expired" {
		t.Errorf("request = %s, want Expired", got)
	}
}

// Policy until the owner decides: the person who started an Autonomous agentøkt does not approve its
// requests (F181). Guard: the creator check in mayDecide (reverted, 200).
func TestRealPostgresNoSelfApprovalAutonomous(t *testing.T) {
	e := sessEnv(t)
	autonomousViaApp(t, e, "selv")
	id := e.pendingRequest("selv", "ProfileTeam")
	if rec := decide(e, delegated("A111111"), "selv", id, argsHash); rec.Code != http.StatusForbidden {
		t.Errorf("creator approves own = %d %s, want 403", rec.Code, rec.Body)
	}
	if got := e.scalar(`SELECT state FROM agent_input_requests WHERE id = $1`, id); got != "Pending" {
		t.Errorf("request = %s, want Pending", got)
	}
}

// Team default (owner 8.12, F177): any of the team's apps shows an Autonomous agentøkt's content to a member,
// who may also decide there. Guards: dropping the starting-app check (restored, other app gets 404) and
// c.in(s.NS) in contentFor/metadataFor (reverted, a non-member through the team's app reads it).
func TestRealPostgresTeamAppsReadAutonomous(t *testing.T) {
	e := sessEnv(t)
	autonomousViaApp(t, e, "egen")
	id := e.pendingRequest("egen", "ProfileTeam")
	other, outsider := "user:"+otherAppID+":A222222", "user:"+otherAppID+":C333333"
	reads, _ := strconv.Atoi(e.contentReads())
	for _, path := range []string{"", "/events", "/inputrequests", "/inputrequests/" + id, "/runs"} {
		if rec := do(t, e.h, http.MethodGet, sessBase+"/egen"+path, other, ""); rec.Code != http.StatusOK {
			t.Errorf("team app GET %q = %d %s, want 200", path, rec.Code, rec.Body)
		}
		if rec := do(t, e.h, http.MethodGet, sessBase+"/egen"+path, outsider, ""); rec.Code != http.StatusNotFound {
			t.Errorf("non-member through the team's app GET %q = %d %s, want 404", path, rec.Code, rec.Body)
		}
	}
	if n, _ := strconv.Atoi(e.contentReads()); n < reads+4 {
		t.Error("content reads through the team's app were not audited")
	}
	if rec := do(t, e.h, http.MethodGet, sessBase, other, ""); !strings.Contains(rec.Body.String(), `"egen"`) {
		t.Errorf("team app list = %d %s, want the Autonomous agentøkt", rec.Code, rec.Body)
	}
	if rec := decide(e, outsider, "egen", id, argsHash); rec.Code != http.StatusNotFound {
		t.Errorf("non-member decides = %d %s, want 404", rec.Code, rec.Body)
	}
	if rec := decide(e, other, "egen", id, argsHash); rec.Code != http.StatusOK {
		t.Errorf("member through another team app decides = %d %s, want 200", rec.Code, rec.Body)
	}
}

// A row an older version wrote without visibility shows metadata only, never content (fail closed).
// Guard: COALESCE(s.visibility, ”) with the == Team check (reverted to 'Team', the member reads content).
func TestRealPostgresAutonomousWithoutVisibilityFailsClosed(t *testing.T) {
	e := sessEnv(t)
	autonomousProfile(t, e, "lag", "")
	e.create(userTok("A111111"), "gammel", "lag")
	e.exec(`UPDATE agent_sessions SET visibility = NULL WHERE name = 'gammel'`)
	if rec := do(t, e.h, http.MethodGet, sessBase+"/gammel", userTok("A222222"), ""); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "hemmelig") {
		t.Errorf("member = %d %s, want metadata only", rec.Code, rec.Body)
	}
	if rec := do(t, e.h, http.MethodGet, sessBase+"/gammel/events", userTok("A222222"), ""); rec.Code != http.StatusNotFound {
		t.Errorf("events = %d, want 404", rec.Code)
	}
}

// Nor is a request in such a row decided. Guard: the stored-visibility check in mayDecide (reverted, 200).
func TestRealPostgresDecisionWithoutVisibilityFailsClosed(t *testing.T) {
	e := sessEnv(t)
	autonomousViaApp(t, e, "gml")
	e.exec(`UPDATE agent_sessions SET visibility = NULL WHERE name = 'gml'`)
	id := e.pendingRequest("gml", "ProfileTeam")
	if rec := decide(e, delegated("A222222"), "gml", id, argsHash); rec.Code != http.StatusNotFound {
		t.Errorf("decision = %d %s, want 404", rec.Code, rec.Body)
	}
	// Via /fleet too: 404, not the /fleet 403, so the answer says nothing about the request on a metadata-only row.
	// Guard: the visibility check before the ClientID check in mayDecide (moved after it, 403).
	if rec := decide(e, userTok("A222222"), "gml", id, argsHash); rec.Code != http.StatusNotFound {
		t.Errorf("decision via /fleet = %d %s, want 404", rec.Code, rec.Body)
	}
}

// An app's list filters hidden Autonomous agentøkter in SQL, before LIMIT: a non-member still pages to their own.
// Guard: the membership parameter in listSessions (reverted, the first page is empty with no continue).
func TestRealPostgresAppListPagesPastHiddenAutonomous(t *testing.T) {
	e := sessEnv(t)
	autonomousViaApp(t, e, "aaa")
	e.create(userTok("A111111"), "aab", "lag")
	e.create(delegated("C333333"), "zzz", "studio")
	if rec := do(t, e.h, http.MethodGet, sessBase+"?limit=1", delegated("C333333"), ""); !strings.Contains(rec.Body.String(), `"zzz"`) {
		t.Errorf("non-member list = %d %s, want their own agentøkt", rec.Code, rec.Body)
	}
}

// Profile revocation takes the kill-switch lock before the profile row, the order session starts use; else a
// queued engage deadlocks a revoke against a start. Guard: lockSwitchShared at the top of revokeProfileV1
// (reverted, the revoke holds the profile row while it waits).
func TestRealPostgresRevokeTakesSwitchLockBeforeProfile(t *testing.T) {
	e := newRunEnv(t)
	tx, err := e.db.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(t.Context(), `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- e.db.revokeProfileV1(context.Background(), caller{Ident: "A111111", Oid: testOid("A111111"), Teams: []string{"team-a"}}, "A111111", "team-a", "studio", "test", nil)
	}()
	waitForLockWait(t, e.db)
	if _, err = tx.Exec(t.Context(), `SELECT 1 FROM agent_profile_resources WHERE namespace = 'team-a' AND name = 'studio' FOR UPDATE NOWAIT`); err != nil {
		t.Errorf("the revoke holds the profile row while it waits for the kill-switch lock: %v", err)
	}
	_ = tx.Rollback(t.Context())
	<-done
}

// The OBO exception (part 6.1, 14.13): the app decides who its users are, so a person outside the team starts
// a Delegated agentøkt through it, and reads only their own. Guard: no membership check in sessionScope
// (restored, 403).
func TestRealPostgresDelegatedAppNeedsNoMembership(t *testing.T) {
	e := sessEnv(t)
	if rec := do(t, e.h, http.MethodPost, sessBase, delegated("C333333"), sessionJSON("ute", "studio", "")); rec.Code != http.StatusCreated {
		t.Fatalf("non-member through the app = %d %s, want 201", rec.Code, rec.Body)
	}
	if rec := do(t, e.h, http.MethodGet, sessBase+"/ute/events", delegated("A111111"), ""); rec.Code != http.StatusNotFound {
		t.Errorf("another person through the app = %d, want 404", rec.Code)
	}
	// The outsider sees nothing else of the team: not a member's Delegated agentøkt, not an Autonomous one.
	// Guard: c.in(s.NS) in metadataFor and the membership parameter in listSessions.
	e.create(delegated("A111111"), "inne", "studio")
	autonomousProfile(t, e, "lag", "")
	e.create(userTok("A111111"), "lagokt", "lag")
	for _, name := range []string{"inne", "lagokt"} {
		if rec := do(t, e.h, http.MethodGet, sessBase+"/"+name, delegated("C333333"), ""); rec.Code != http.StatusNotFound {
			t.Errorf("outsider GET %s = %d, want 404", name, rec.Code)
		}
	}
	rec := do(t, e.h, http.MethodGet, sessBase, delegated("C333333"), "")
	if body := rec.Body.String(); !strings.Contains(body, `"ute"`) || strings.Contains(body, `"inne"`) || strings.Contains(body, `"lagokt"`) {
		t.Errorf("outsider list = %d %s, want only their own", rec.Code, body)
	}
}

// 14.18: fleet-innsikt is team copilot as operator, which may interrupt and terminate an agentøkt in another
// team's namespace. Guard: the operatorTeam branch in metadataFor (reverted, 404).
func TestRealPostgresOperatorStopsOtherTeamsSession(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "innsikt", "studio")
	if rec := do(t, e.h, http.MethodPost, sessBase+"/innsikt/interruption", userTok("B111111"), `{}`); rec.Code != http.StatusOK {
		t.Errorf("operator interrupts = %d %s, want 200", rec.Code, rec.Body)
	}
	if rec := do(t, e.h, http.MethodPost, sessBase+"/innsikt/termination", userTok("B111111"), `{"mode":"Kill","reason":"innsikt"}`); rec.Code != http.StatusOK {
		t.Errorf("operator terminates = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := e.scalar(`SELECT COALESCE(closed_reason, 'open') FROM agent_sessions WHERE name = 'innsikt'`); got != "Killed" {
		t.Errorf("closed_reason = %s, want Killed", got)
	}
}

// spec.runDeadline sets each kjøring's deadline, read from the generation the agentøkt is locked to; without it
// the platform default. Guard: runDeadline/sessionRunDeadline (reverted to maxRuntimeOrDefault, both are 1 h).
func TestRealPostgresRunDeadlineFromProfile(t *testing.T) {
	e := sessEnv(t)
	runFor := func(name string) time.Duration {
		t.Helper()
		v := e.scalar(`SELECT extract(epoch FROM r.deadline - r.created_at)::bigint::text FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid
			WHERE s.name = $1 ORDER BY r.n DESC LIMIT 1`, name)
		n, _ := strconv.Atoi(v)
		return time.Duration(n) * time.Second
	}
	e.create(delegated("A111111"), "std", "studio")
	if d := runFor("std"); d < 59*time.Minute || d > 61*time.Minute {
		t.Errorf("default deadline = %s, want the platform default 1h", d)
	}
	e.exec(`UPDATE agent_profile_generations SET spec = spec || '{"runDeadline":"15m"}' WHERE namespace = 'team-a' AND name = 'studio'`)
	e.create(delegated("A111111"), "kort", "studio")
	if d := runFor("kort"); d < 14*time.Minute || d > 16*time.Minute {
		t.Errorf("create deadline = %s, want 15m", d)
	}
	e.endLiveRun("kort")
	if rec := do(t, e.h, http.MethodPost, sessBase+"/kort/messages", delegated("A111111"), `{"text":"igjen"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("message = %d %s", rec.Code, rec.Body)
	}
	if d := runFor("kort"); d < 14*time.Minute || d > 16*time.Minute {
		t.Errorf("message deadline = %s, want 15m", d)
	}
}

// lateChargeEnv: a kjøring with an open call of 1 USD in an agentøkt whose earlier kjøring spent spentMicro.
func lateChargeEnv(t *testing.T, spentMicro int64) (e *runEnv, session, run, lease, call string) {
	t.Helper()
	e = newRunEnv(t)
	session, run = e.queueRun("team-a", "sen", time.Hour)
	l := e.claimed(tok(1))
	call = newUUID()
	if _, _, err := e.db.Reserve(t.Context(), run, l.LeaseID, call, 1_000_000); err != nil {
		t.Fatal(err)
	}
	old := e.scalar(`INSERT INTO agent_runs (session_uid, n, trigger, profile_generation, deadline, state, finished_at) VALUES ($1, 50, 'Message', 1, now(), 'Succeeded', now()) RETURNING uid::text`, session)
	e.exec(`INSERT INTO run_budget_reservations (run_uid, session_uid, lease_id, reserved_micro_usd, settled_micro_usd, closed_at) VALUES ($1, $2, gen_random_uuid(), $3, $3, now())`, old, session, spentMicro)
	return e, session, run, l.LeaseID, call
}

// A late charge never closes an agentøkt while a follow-up kjøring is queued: that kjøring settles it.
// Guard: the live-run check in closeOverBudget (reverted, the agentøkt closes and the queued run is stranded).
func TestRealPostgresLateChargeWaitsForFollowUp(t *testing.T) {
	e, session, run, lease, call := lateChargeEnv(t, 23_000_000)
	if code := e.finish("complete", run, lease, "Completed"); code != http.StatusNoContent {
		t.Fatalf("complete = %d", code)
	}
	e.exec(`INSERT INTO agent_runs (session_uid, n, trigger, profile_generation, deadline) VALUES ($1, 60, 'Message', 1, now() + interval '1 hour')`, session)
	if _, _, err := e.db.CloseCall(t.Context(), run, lease, call, BudgetSettle, 2_000_000); err != nil {
		t.Fatal(err)
	}
	if got := e.scalar(`SELECT COALESCE(closed_reason, 'open') FROM agent_sessions WHERE uid = $1`, session); got != "open" {
		t.Errorf("agentøkt with a queued follow-up = %s, want open", got)
	}
}

// Two late settlements of one agentøkt read its spend in turn. The test holds the other settlement open (its
// charge written, the session row locked, as closeOverBudget does) while CloseCall runs: CloseCall must wait,
// then see both charges and close at the cap. Guard: FOR UPDATE in closeOverBudget (reverted, CloseCall reads
// only its own charge, finds 24 USD, and the agentøkt stays open after the other commits).
func TestRealPostgresLateChargeLocksSession(t *testing.T) {
	e, session, run, lease, call := lateChargeEnv(t, 22_000_000)
	if code := e.finish("complete", run, lease, "Completed"); code != http.StatusNoContent {
		t.Fatalf("complete = %d", code)
	}
	tx, err := e.db.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(t.Context(), `UPDATE run_budget_reservations SET settled_micro_usd = 24000000 WHERE session_uid = $1 AND run_uid <> $2`, session, run); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(t.Context(), `SELECT 1 FROM agent_sessions WHERE uid = $1 FOR UPDATE`, session); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, cerr := e.db.CloseCall(context.Background(), run, lease, call, BudgetSettle, 2_000_000)
		done <- cerr
	}()
	early := false
	select {
	case cerr := <-done:
		early = true
		t.Errorf("CloseCall finished while another settlement held the agentøkt: %v", cerr)
	case <-time.After(500 * time.Millisecond):
	}
	if err = tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !early {
		if err = <-done; err != nil {
			t.Fatal(err)
		}
	}
	if got := e.scalar(`SELECT COALESCE(closed_reason, 'open') FROM agent_sessions WHERE uid = $1`, session); got != "BudgetExceeded" {
		t.Errorf("after both settlements = %s, want BudgetExceeded", got)
	}
}

// A lease that is no longer live is not a finished kjøring: releasing a call of a Running kjøring whose lease
// expired (not yet swept) closes nothing. Guard: the ended check in CloseCall (reverted, !live closes it).
func TestRealPostgresExpiredLeaseIsNotEnded(t *testing.T) {
	e, session, run, lease, call := lateChargeEnv(t, 23_000_000)
	e.exec(`UPDATE run_leases SET expires_at = now() - interval '1 second' WHERE run_uid = $1`, run)
	if _, _, err := e.db.CloseCall(t.Context(), run, lease, call, BudgetRelease, 0); err != nil {
		t.Fatal(err)
	}
	if got := e.scalar(`SELECT COALESCE(closed_reason, 'open') FROM agent_sessions WHERE uid = $1`, session); got != "open" {
		t.Errorf("after release on an expired lease = %s, want open", got)
	}
}

// Budget code locks the session row before any reservation row (lock order in runs.go), on both the
// endRun path (settleRun) and the late path (CloseCall): while another transaction holds the session row,
// neither has touched the reservation yet. Guard: lockRunSession first in settleRun and CloseCall
// (reverted, the reservation is locked before the session and NOWAIT fails, the AB-BA half of a deadlock).
func TestRealPostgresBudgetLocksSessionBeforeReservation(t *testing.T) {
	for _, path := range []string{"finish", "late"} {
		t.Run(path, func(t *testing.T) {
			e, session, run, lease, call := lateChargeEnv(t, 1_000_000)
			if path == "late" {
				if code := e.finish("complete", run, lease, "Completed"); code != http.StatusNoContent {
					t.Fatalf("complete = %d", code)
				}
			}
			tx, err := e.db.pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			if _, err = tx.Exec(t.Context(), `SELECT 1 FROM agent_sessions WHERE uid = $1 FOR UPDATE`, session); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if path == "finish" {
					e.finish("complete", run, lease, "Completed")
					return
				}
				_, _, _ = e.db.CloseCall(context.Background(), run, lease, call, BudgetSettle, 1_000_000)
			}()
			waitForLockWait(t, e.db)
			if _, err = tx.Exec(t.Context(), `SAVEPOINT p`); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(t.Context(), `SELECT 1 FROM run_budget_reservations WHERE run_uid = $1 FOR UPDATE NOWAIT`, run); err != nil {
				t.Errorf("%s locked the reservation before the session: %v", path, err)
			}
			_ = tx.Rollback(t.Context())
			<-done
		})
	}
}

// Fail closed on empty identities. Guards: CreatedByAzp != "" in contentFor, c.Oid == "" in mayDecide.
func TestEmptyIdentitiesFailClosed(t *testing.T) {
	person := testOid("A111111")
	if (sessionRow{PersonOid: &person}).contentFor(caller{Oid: person}) {
		t.Error("a caller with no azp reads a Delegated agentøkt with no stored azp")
	}
	sess := sessionRow{NS: "team-a", Visibility: VisibilityTeam, CreatedByAzp: appClientID, CreatedBy: `{"kind":"User","oid":"` + testOid("A111111") + `"}`}
	if err := mayDecide(sess, "ProfileTeam", caller{Teams: []string{"team-a"}, ClientID: appClientID, Azp: appClientID}); err == nil {
		t.Error("a caller without oid may decide")
	}
}

// waitForLockWait returns once another backend waits on a lock in pg_locks.
func waitForLockWait(t *testing.T, db *DB) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		var waiting bool
		if err := db.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
	}
	t.Fatal("no backend waited on a lock within 10 s")
}

// Part 6.3: a person's token with under 10 minutes left. Decision refuses with 401 TokenTooShort and leaves
// the request pending; create runs without MCP with mcp.reason TokenTooShort. Guard: the minTokenLife check
// in prepare (reverted, the decision is accepted and create stores the token).
func TestRealPostgresTokenTooShort(t *testing.T) {
	e := sessEnv(t)
	e.srv.orderer.obo = &fakeOBO{exp: time.Now().Add(9 * time.Minute)}
	e.create(delegated("A111111"), "kort", "studio")
	if got := e.scalar(`SELECT COALESCE(mcp_reason, '') FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid WHERE s.name = 'kort'`); got != causeTokenTooShort {
		t.Errorf("create mcp_reason = %q, want %s", got, causeTokenTooShort)
	}
	e.endLiveRun("kort")
	id := e.pendingRequest("kort", "SessionPrincipal")
	if rec := decide(e, delegated("A111111"), "kort", id, argsHash); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), ReasonTokenTooShort) {
		t.Errorf("decision = %d %s, want 401 TokenTooShort", rec.Code, rec.Body)
	}
	if got := e.scalar(`SELECT state FROM agent_input_requests WHERE id = $1`, id); got != "Pending" {
		t.Errorf("request = %s, want Pending", got)
	}
}

// Part 3: asking for an event id that is not stored gives 410 EventsExpired; a stored id still works.
// Guard: the existence check in sessionEvents (reverted, 200 with an empty page).
func TestRealPostgresEventsExpired(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "utl", "studio")
	last := e.scalar(`SELECT max(id)::text FROM agent_session_events v JOIN agent_sessions s ON s.uid = v.session_uid WHERE s.name = 'utl'`)
	if rec := do(t, e.h, http.MethodGet, sessBase+"/utl/events?after="+last, delegated("A111111"), ""); rec.Code != http.StatusOK {
		t.Errorf("stored id = %d %s, want 200", rec.Code, rec.Body)
	}
	e.exec(`DELETE FROM agent_session_events WHERE id = $1::bigint`, last)
	if rec := do(t, e.h, http.MethodGet, sessBase+"/utl/events?after="+last, delegated("A111111"), ""); rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), ReasonEventsExpired) {
		t.Errorf("deleted id = %d %s, want 410 EventsExpired", rec.Code, rec.Body)
	}
}

// killProfileRuns takes the kill-switch lock itself, so an engage in progress orders before it whatever the
// caller took. Guard: the shared lock at the top of killProfileRuns (reverted, it never waits).
func TestRealPostgresKillProfileRunsTakesSwitchLock(t *testing.T) {
	e := newRunEnv(t)
	e.queueRun("team-a", "s1", time.Hour)
	tx, err := e.db.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(t.Context(), `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- pgx.BeginFunc(context.Background(), e.db.pool, func(tx pgx.Tx) error {
			return killProfileRuns(context.Background(), tx, runSystem, "team-a", "studio", "ProfileChanged")
		})
	}()
	waitForLockWait(t, e.db)
	_ = tx.Rollback(t.Context())
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

// 14.2: resume sends exactly the bytes the hash was computed on. The arguments arrive with keys out of order
// and the number 1.0; their JCS form is stored and hashed, and the worker gets those bytes. Guard: resume
// built in Go from the stored text (reverted to jsonb, which puts shorter keys first, "c" moves before "antall"; or HTML escaping in writeJSON).
func TestRealPostgresResumeSendsHashedBytes(t *testing.T) {
	canonical, err := canon.JCS(json.RawMessage(`{"tittel":"<x>","antall":1.0,"c":{"z":1,"bb":[2.50]}}`))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(canonical)
	e := newRunEnv(t)
	run := e.followUp("b", TriggerDecision, "Approve")
	e.exec(`UPDATE agent_input_requests SET arguments = $2, arguments_hash = $3 WHERE approved_for_run = $1`, run, string(canonical), hex.EncodeToString(sum[:]))
	l := e.claimed(tok(1))
	var r struct {
		ToolCall struct {
			Arguments json.RawMessage `json:"arguments"`
		} `json:"toolCall"`
	}
	if err = json.Unmarshal(l.Resume, &r); err != nil {
		t.Fatal(err)
	}
	if got := sha256.Sum256(r.ToolCall.Arguments); string(r.ToolCall.Arguments) != string(canonical) || got != sum {
		t.Errorf("resume arguments = %s, want the hashed bytes %s", r.ToolCall.Arguments, canonical)
	}
}

// A JSON page whose continue cursor names a deleted event is 410 even when after names a later, kept one.
// Guard: eventKept on cur.ID in sessionEvents (reverted to checking max(after, cur.ID) only, 200).
func TestRealPostgresEventsExpiredContinue(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "fort", "studio")
	for _, text := range []string{"to", "tre"} {
		e.endLiveRun("fort")
		if rec := do(t, e.h, http.MethodPost, sessBase+"/fort/messages", delegated("A111111"), `{"text":"`+text+`"}`); rec.Code != http.StatusAccepted {
			t.Fatalf("message = %d %s", rec.Code, rec.Body)
		}
	}
	rec := do(t, e.h, http.MethodGet, sessBase+"/fort/events?limit=2", delegated("A111111"), "")
	var page struct {
		Metadata struct {
			Continue string `json:"continue"`
		} `json:"metadata"`
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Items) != 2 || page.Metadata.Continue == "" {
		t.Fatalf("page = %d %s", rec.Code, rec.Body)
	}
	e.exec(`DELETE FROM agent_session_events WHERE session_uid = $1 AND id = $2::bigint`, e.sessionUID("fort"), page.Items[1].ID)
	// after names a later, kept event: max(after, cursor) alone would hide the deleted cursor.
	last := e.scalar(`SELECT max(id)::text FROM agent_session_events WHERE session_uid = $1`, e.sessionUID("fort"))
	rec = do(t, e.h, http.MethodGet, sessBase+"/fort/events?limit=2&after="+last+"&continue="+page.Metadata.Continue, delegated("A111111"), "")
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), ReasonEventsExpired) {
		t.Errorf("deleted continue = %d %s, want 410 EventsExpired", rec.Code, rec.Body)
	}
}

// A decision's kjøring gets the runDeadline of the generation the agentøkt is locked to; a newer, unpublished
// generation is ignored. Guards: sessionRunDeadline in decideInput (reverted to the default, 1 h) and its
// generation filter (reverted to the newest generation, 30m).
func TestRealPostgresDecisionRunDeadlineFromLockedGeneration(t *testing.T) {
	e := sessEnv(t)
	e.exec(`UPDATE agent_profile_generations SET spec = spec || '{"runDeadline":"15m"}' WHERE namespace = 'team-a' AND name = 'studio'`)
	e.create(delegated("A111111"), "frist", "studio")
	e.exec(`INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, submitted_by, submitted_by_kind, submitted_by_oid, grant_hashes)
		SELECT namespace, name, 2, spec || '{"runDeadline":"30m"}', 'v1:ny', submitted_by, submitted_by_kind, submitted_by_oid, grant_hashes
		FROM agent_profile_generations WHERE namespace = 'team-a' AND name = 'studio' AND generation = 1`)
	e.endLiveRun("frist")
	id := e.pendingRequest("frist", "SessionPrincipal")
	if rec := decide(e, delegated("A111111"), "frist", id, argsHash); rec.Code != http.StatusOK {
		t.Fatalf("decision = %d %s", rec.Code, rec.Body)
	}
	v := e.scalar(`SELECT extract(epoch FROM r.deadline - r.created_at)::bigint::text FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid
		WHERE s.name = 'frist' AND r.trigger = 'Decision'`)
	if n, _ := strconv.Atoi(v); n < 14*60 || n > 16*60 {
		t.Errorf("decision deadline = %ss, want 15m", v)
	}
}

// runDeadline falls back to the platform default for a stored value outside 5m to 24h, not only for one that
// does not parse. Guard: the bounds in runDeadline (reverted to v > 0, 1m and 48h are used).
func TestRunDeadlineBoundsStoredValue(t *testing.T) {
	d := &DB{}
	for v, want := range map[string]time.Duration{"": defaultMaxRuntime, "15m": 15 * time.Minute, "1m": defaultMaxRuntime, "48h": defaultMaxRuntime, "x": defaultMaxRuntime} {
		if got := d.runDeadline(AgentProfileSpec{RunDeadline: v}); got != want {
			t.Errorf("runDeadline(%q) = %s, want %s", v, got, want)
		}
	}
}

// Pause stops new agentøkter in its scope and only there. Guard: lockSwitchAndCheck in session create
// (reverted, the order under Pause is created).
func TestRealPostgresPauseRefusesNewSession(t *testing.T) {
	e := sessEnv(t)
	pause := func(scope string) {
		if err := e.db.SetKillSwitch(t.Context(), caller{Kind: "User", Ident: "B111111"}, scope, true, "øvelse"); err != nil {
			t.Fatal(err)
		}
	}
	pause("team:team-b")
	e.create(delegated("A111111"), "utenfor", "studio")
	pause("team:team-a")
	rec := do(t, e.h, http.MethodPost, sessBase, delegated("A111111"), sessionJSON("under", "studio", ""))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), ReasonKillSwitchOn) {
		t.Errorf("create under Pause = %d %s, want 503 KillSwitchOn", rec.Code, rec.Body)
	}
	if got := e.scalar(`SELECT count(*)::text FROM agent_sessions WHERE name = 'under'`); got != "0" {
		t.Errorf("Pause let %s agentøkter be created", got)
	}
}
