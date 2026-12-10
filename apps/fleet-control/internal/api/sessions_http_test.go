package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const sessBase = apisPrefix + "/namespaces/team-a/agentsessions"

// sessEnv is a runEnv with the token store on: team-a/studio is a live Delegated profile bound to appClientID.
func sessEnv(t *testing.T) *runEnv {
	t.Helper()
	e := newRunEnv(t)
	e.srv.orderer = testOrderer()
	e.h = e.srv.routes(testAuthz(t), adminID, testTeams, testRuntimeAuth(t))
	return e
}

func sessionJSON(name, profile, extra string) string {
	return `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"AgentSession","metadata":{"name":"` + name + `","namespace":"team-a"},
		"spec":{"agentProfile":{"kind":"AgentProfile","name":"` + profile + `"},"title":"hemmelig tittel` + strings.Repeat("ø", 185) + `","message":{"text":"hemmelig melding"}}` + extra + `}`
}

func (e *runEnv) create(tok, name, profile string) {
	e.t.Helper()
	if rec := do(e.t, e.h, http.MethodPost, sessBase, tok, sessionJSON(name, profile, "")); rec.Code != http.StatusCreated {
		e.t.Fatalf("create %s = %d %s", name, rec.Code, rec.Body)
	}
}

// autonomousProfile publishes team-a/<name>, Autonomous with the given sessionVisibility and no grants.
func autonomousProfile(t *testing.T, e *runEnv, name, visibility string) {
	t.Helper()
	spec := `{"principal":"Autonomous","quota":{}` + map[bool]string{true: `,"sessionVisibility":"` + visibility + `"`, false: ""}[visibility != ""] + `}`
	for _, q := range []string{
		`INSERT INTO agent_profile_resources (namespace, name) VALUES ('team-a', $1)`,
		`INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, submitted_by, submitted_by_kind, submitted_by_oid, approved_at, expires_at, grant_hashes)
			VALUES ('team-a', $1, 1, $2::jsonb, 'v1:x', 'A111111', 'User', '` + testOid("A111111") + `', now(), now() + interval '1 day', '{}')`,
		`INSERT INTO agent_profile_team_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid) VALUES ('team-a', $1, 1, 'v1:x', 'A555555', '` + testOid("A555555") + `')`,
		`INSERT INTO agent_profile_operator_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid) VALUES ('team-a', $1, 1, 'v1:x', 'B111111', '` + testOid("B111111") + `')`,
		`UPDATE agent_profile_resources SET published_generation = 1 WHERE namespace = 'team-a' AND name = $1`,
	} {
		args := []any{name}
		if strings.Contains(q, "$2") {
			args = append(args, spec)
		}
		if _, err := e.db.pool.Exec(context.Background(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *runEnv) contentReads() string {
	return e.scalar(`SELECT count(*)::text FROM audit_events WHERE action = 'session_content_read'`)
}

func (e *runEnv) sessionUID(name string) string {
	return e.scalar(`SELECT uid::text FROM agent_sessions WHERE namespace = 'team-a' AND name = $1`, name)
}

// endLiveRun lets the agentøkt take its next kjøring, as the worker's complete would.
func (e *runEnv) endLiveRun(name string) {
	e.exec(`UPDATE agent_runs SET state = 'Succeeded', reason = 'AwaitingInput', finished_at = now() WHERE session_uid = $1 AND state IN ('Queued', 'Running')`, e.sessionUID(name))
}

const argsHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// pendingRequest stores a pending input request on the agentøkt's last run, as the gateway's consume will.
func (e *runEnv) pendingRequest(name, policy string) string {
	e.t.Helper()
	uid := e.sessionUID(name)
	return e.scalar(`INSERT INTO agent_input_requests (session_uid, run_uid, profile_generation, arguments_hash, approver_policy, server, route, tool, arguments)
		SELECT $1, (SELECT uid FROM agent_runs WHERE session_uid = $1 ORDER BY n DESC LIMIT 1), 1, $2, $3, 'copilot/dolly', 'https://dolly.example/mcp', 'opprett', '{"tittel":"x"}' RETURNING id::text`, uid, argsHash, policy)
}

func decide(e *runEnv, tok, name, id, hash string) *httptest.ResponseRecorder {
	return do(e.t, e.h, http.MethodPost, sessBase+"/"+name+"/inputrequests/"+id+"/decision", tok, `{"decision":"Approve","reason":"`+strings.Repeat("ø", 500)+`","argumentsHash":"`+hash+`"}`)
}

// Purpose is fleet-control's alone: Production at create, never from the client. Guard: the insert's
// literal 'Production' with no purpose field on AgentSessionSpec (revert by adding one and reading it: red).
func TestRealPostgresSessionPurposeNeverFromClient(t *testing.T) {
	e := sessEnv(t)
	if rec := do(t, e.h, http.MethodPost, sessBase, delegated("A111111"), sessionJSON("p1", "studio", `,"status":{"purpose":"Test"}`)); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	} else if !strings.Contains(rec.Body.String(), `"purpose":"Production"`) {
		t.Errorf("answer has no purpose Production: %s", rec.Body)
	}
	if got := e.scalar(`SELECT purpose FROM agent_sessions WHERE name = 'p1'`); got != "Production" {
		t.Errorf("purpose = %s, want Production", got)
	}
	body := strings.Replace(sessionJSON("p2", "studio", ""), `"title"`, `"purpose":"Test","title"`, 1)
	if rec := do(t, e.h, http.MethodPost, sessBase, delegated("A111111"), body); rec.Code != http.StatusBadRequest {
		t.Errorf("spec.purpose = %d, want 400", rec.Code)
	}
}

// AgentProfileDraft never runs. Guard: the AgentProfileDraft case (reverted, the generic kind check answers
// with another field).
func TestRealPostgresSessionDraftProfile400(t *testing.T) {
	e := sessEnv(t)
	rec := do(t, e.h, http.MethodPost, sessBase, userTok("A111111"), strings.Replace(sessionJSON("d1", "studio", ""), `"kind":"AgentProfile"`, `"kind":"AgentProfileDraft"`, 1))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "spec.agentProfile.kind") {
		t.Errorf("draft = %d %s, want 400 on spec.agentProfile.kind", rec.Code, rec.Body)
	}
}

// Create stores the person's fresh token on the first kjøring, sealed under AAD (run, person oid, exp).
func TestRealPostgresSessionCreateStoresSealedToken(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "t1", "studio")
	var run, oid string
	var sealed []byte
	var exp time.Time
	if err := e.db.pool.QueryRow(t.Context(), `SELECT t.run_uid::text, t.oid, t.sealed, t.expires_at FROM run_tokens t JOIN agent_runs r ON r.uid = t.run_uid
		JOIN agent_sessions s ON s.uid = r.session_uid WHERE s.name = 't1'`).Scan(&run, &oid, &sealed, &exp); err != nil {
		t.Fatal(err)
	}
	if oid != testOid("A111111") {
		t.Errorf("token oid = %s, want the creator's", oid)
	}
	if _, err := e.srv.orderer.sealer.Open(t.Context(), sealed, runTokenAAD(run, oid, exp)); err != nil {
		t.Errorf("token does not open under (run, oid, exp): %v", err)
	}
	if _, err := e.srv.orderer.sealer.Open(t.Context(), sealed, runTokenAAD(run, testOid("A222222"), exp)); err == nil {
		t.Error("token opens for another oid")
	}
}

// runToken never seals for anyone but the agentøkt's person. Guard: the c.Oid != person check in runToken.
func TestRunTokenOnlyForSessionPerson(t *testing.T) {
	s := &server{orderer: testOrderer()}
	person := testOid("A111111")
	sess := sessionRow{PersonOid: &person}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	if s.runToken(t.Context(), r, sess, caller{Oid: testOid("A222222")}, newUUID(), time.Now().Add(time.Hour)) != nil {
		t.Error("a token was prepared for another person")
	}
	if s.runToken(t.Context(), r, sess, caller{Oid: person}, newUUID(), time.Now().Add(time.Hour)) == nil {
		t.Error("no token for the agentøkt's person")
	}
	if s.runToken(t.Context(), r, sessionRow{}, caller{Oid: person}, newUUID(), time.Now().Add(time.Hour)) != nil {
		t.Error("a token was prepared for an Autonomous agentøkt")
	}
}

// Delegated content is for the person through the app that started it; everyone else sees metadata or 404.
// Guards: contentFor's oid check (A222222 reads events) and azp check (A111111 via /fleet reads events).
func TestRealPostgresSessionDelegatedVisibility(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "v1", "studio")
	reads := e.contentReads()
	get := func(tok, sub string) *httptest.ResponseRecorder {
		return do(t, e.h, http.MethodGet, sessBase+"/v1"+sub, tok, "")
	}
	if rec := get(delegated("A111111"), ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "hemmelig melding") {
		t.Fatalf("person via app = %d %s", rec.Code, rec.Body)
	}
	if e.contentReads() == reads {
		t.Error("the content read was not audited")
	}
	reads = e.contentReads()
	for _, tok := range []string{userTok("A222222"), userTok("A111111"), delegated("A222222")} {
		if rec := get(tok, ""); (rec.Code != 200 && rec.Code != http.StatusNotFound) || strings.Contains(rec.Body.String(), "hemmelig") {
			t.Errorf("%s get = %d %s, want metadata or 404", tok, rec.Code, rec.Body)
		}
		if rec := get(tok, "/events"); rec.Code != http.StatusNotFound {
			t.Errorf("%s events = %d, want 404", tok, rec.Code)
		}
	}
	if e.contentReads() != reads {
		t.Error("a metadata read was audited as content")
	}
	if rec := get(userTok("C333333"), ""); rec.Code != http.StatusNotFound {
		t.Errorf("other team = %d, want 404", rec.Code)
	}
	if rec := get(delegated("A111111"), "/events"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "hemmelig melding") {
		t.Errorf("person via app events = %d %s", rec.Code, rec.Body)
	}
}

// Autonomous: the team reads content by default; ApproverOnly gives the team metadata, and the pending
// request with arguments only. Guard: the ApproverOnly check in contentFor.
func TestRealPostgresSessionAutonomousVisibility(t *testing.T) {
	e := sessEnv(t)
	autonomousProfile(t, e, "lag", "")
	autonomousProfile(t, e, "lukket", VisibilityApproverOnly)
	e.create(userTok("A111111"), "team", "lag")
	e.create(userTok("A111111"), "godkj", "lukket")
	if rec := do(t, e.h, http.MethodGet, sessBase+"/team", userTok("A222222"), ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "hemmelig melding") {
		t.Errorf("Team: member = %d %s, want content", rec.Code, rec.Body)
	}
	if rec := do(t, e.h, http.MethodGet, sessBase+"/godkj", userTok("A222222"), ""); rec.Code != 200 || strings.Contains(rec.Body.String(), "hemmelig") {
		t.Errorf("ApproverOnly: member = %d %s, want metadata", rec.Code, rec.Body)
	}
	if rec := do(t, e.h, http.MethodGet, sessBase+"/godkj/events", userTok("A222222"), ""); rec.Code != http.StatusNotFound {
		t.Errorf("ApproverOnly: events = %d, want 404", rec.Code)
	}
	e.endLiveRun("godkj")
	e.pendingRequest("godkj", "ProfileTeam")
	if rec := do(t, e.h, http.MethodGet, sessBase+"/godkj/inputrequests", userTok("A222222"), ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"tittel"`) || !strings.Contains(rec.Body.String(), `"server":"copilot/dolly"`) {
		t.Errorf("ApproverOnly: approver's requests = %d %s", rec.Code, rec.Body)
	}
	// A resolved request and a pending one for the session principal stay metadata for the approver, unaudited.
	// Guard: the State/ApproverPolicy check (reverted, their arguments show and the read is audited).
	resolved := e.pendingRequestOnNewRun("godkj", "ProfileTeam")
	e.exec(`UPDATE agent_input_requests SET state = 'Rejected' WHERE id = $1`, resolved)
	other := e.pendingRequestOnNewRun("godkj", "SessionPrincipal")
	for _, id := range []string{resolved, other} {
		before := e.contentReads()
		rec := do(t, e.h, http.MethodGet, sessBase+"/godkj/inputrequests/"+id, userTok("A222222"), "")
		if rec.Code != 200 || strings.Contains(rec.Body.String(), `"arguments"`) || strings.Contains(rec.Body.String(), `"server"`) ||
			strings.Contains(rec.Body.String(), `"route"`) || !strings.Contains(rec.Body.String(), `"argumentsHash"`) {
			t.Errorf("ApproverOnly: approver reads %s = %d %s, want metadata", id, rec.Code, rec.Body)
		}
		if got := e.contentReads(); got != before {
			t.Errorf("ApproverOnly: metadata read of %s audited", id)
		}
	}
	// F181: the starter cannot approve, so under ApproverOnly gets metadata and the hash (part 14.9), unaudited.
	// Guard: the content/approverOnly check before arguments are set (reverted, the arguments show).
	reads := e.contentReads()
	if rec := do(t, e.h, http.MethodGet, sessBase+"/godkj/inputrequests", userTok("A111111"), ""); rec.Code != 200 || strings.Contains(rec.Body.String(), "tittel") ||
		strings.Contains(rec.Body.String(), `"arguments"`) || strings.Contains(rec.Body.String(), `"server"`) || !strings.Contains(rec.Body.String(), `"argumentsHash":"`+argsHash+`"`) {
		t.Errorf("ApproverOnly: starter's requests = %d %s, want metadata with argumentsHash", rec.Code, rec.Body)
	}
	// Guard: if shown (reverted, a metadata read is audited as a content read).
	if got := e.contentReads(); got != reads {
		t.Errorf("content reads = %s, want %s after a metadata read", got, reads)
	}
	if rec := do(t, e.h, http.MethodGet, sessBase+"/godkj/inputrequests", userTok("C333333"), ""); rec.Code != http.StatusNotFound {
		t.Errorf("other team requests = %d, want 404", rec.Code)
	}
}

// Delegated decision: only the person, through the app, with the hash it was shown. Guards: the hash
// comparison (wrong hash approves) and mayDecide (a team member approves).
func TestRealPostgresDecisionDelegated(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "dec", "studio")
	e.endLiveRun("dec")
	id := e.pendingRequest("dec", "SessionPrincipal")
	if rec := decide(e, delegated("A111111"), "dec", id, strings.Repeat("b", 64)); rec.Code != http.StatusConflict {
		t.Errorf("other hash = %d, want 409", rec.Code)
	}
	wrong := e.pendingRequestOnNewRun("dec", "ProfileTeam")
	if rec := decide(e, delegated("A222222"), "dec", wrong, argsHash); rec.Code != http.StatusNotFound {
		t.Errorf("ProfileTeam request on a Delegated agentøkt = %d, want 404", rec.Code)
	}
	if rec := decide(e, userTok("A222222"), "dec", id, argsHash); rec.Code != http.StatusNotFound {
		t.Errorf("team member = %d, want 404", rec.Code)
	}
	if rec := decide(e, userTok("A111111"), "dec", id, argsHash); rec.Code != http.StatusForbidden {
		t.Errorf("person via /fleet = %d, want 403", rec.Code)
	}
	if got := e.scalar(`SELECT state FROM agent_input_requests WHERE id = $1`, id); got != "Pending" {
		t.Fatalf("state after refusals = %s", got)
	}
	rec := decide(e, delegated("A111111"), "dec", id, argsHash)
	if rec.Code != http.StatusOK {
		t.Fatalf("person via app = %d %s", rec.Code, rec.Body)
	}
	if got := e.scalar(`SELECT i.state || '/' || r.trigger || '/' || (r.input_request = i.id)::text FROM agent_input_requests i JOIN agent_runs r ON r.uid = i.approved_for_run WHERE i.id = $1`, id); got != "Approved/Decision/true" {
		t.Errorf("approval binding = %s", got)
	}
	if got := e.scalar(`SELECT t.oid FROM run_tokens t JOIN agent_input_requests i ON i.approved_for_run = t.run_uid WHERE i.id = $1`, id); got != testOid("A111111") {
		t.Errorf("decision run token oid = %s", got)
	}
	if rec := decide(e, delegated("A111111"), "dec", id, argsHash); rec.Code != http.StatusConflict {
		t.Errorf("second decision = %d, want 409", rec.Code)
	}
}

// Autonomous decision: any member of the team now with their own token, never stored; an app token is 401.
func TestRealPostgresDecisionAutonomous(t *testing.T) {
	e := sessEnv(t)
	autonomousProfile(t, e, "lag", "")
	e.create(userTok("A111111"), "aut", "lag")
	e.endLiveRun("aut")
	id := e.pendingRequest("aut", "ProfileTeam")
	if got := e.scalar(`SELECT count(*)::text FROM run_tokens t JOIN agent_runs r ON r.uid = t.run_uid JOIN agent_sessions s ON s.uid = r.session_uid WHERE s.name = 'aut'`); got != "0" {
		t.Errorf("Autonomous runs hold %s tokens, want 0", got)
	}
	// An app that is not bound in a live workload binding is 401 before any decision, Approve or Reject.
	// Guard: sessionScope at the top of decideInput.
	unbound := "user:99999999-9999-9999-9999-999999999999:A222222"
	for _, d := range []string{"Approve", "Reject"} {
		rec := do(t, e.h, http.MethodPost, sessBase+"/aut/inputrequests/"+id+"/decision", unbound, `{"decision":"`+d+`","argumentsHash":"`+argsHash+`"}`)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s from an unbound app = %d %s, want 401", d, rec.Code, rec.Body)
		}
	}
	if rec := decide(e, appClientID, "aut", id, argsHash); rec.Code != http.StatusUnauthorized {
		t.Errorf("app token = %d, want 401", rec.Code)
	}
	if rec := decide(e, userTok("C333333"), "aut", id, argsHash); rec.Code != http.StatusNotFound {
		t.Errorf("other team = %d, want 404", rec.Code)
	}
	// /fleet is for reading: a member there gets 403 and the request stays Pending.
	if rec := decide(e, userTok("A222222"), "aut", id, argsHash); rec.Code != http.StatusForbidden {
		t.Errorf("member via /fleet = %d %s, want 403", rec.Code, rec.Body)
	}
	if got := e.scalar(`SELECT state FROM agent_input_requests WHERE id = $1`, id); got != "Pending" {
		t.Errorf("request after /fleet decision = %s, want Pending", got)
	}
}

// A message comes only from someone who may continue the agentøkt. Guard: postMessage's check (reverted,
// a team member starts a kjøring on another person's Delegated agentøkt).
func TestRealPostgresMessageOnlyFromPerson(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "m1", "studio")
	e.endLiveRun("m1")
	if rec := do(t, e.h, http.MethodPost, sessBase+"/m1/messages", userTok("A222222"), `{"text":"hei"}`); rec.Code != http.StatusNotFound {
		t.Errorf("team member message = %d, want 404", rec.Code)
	}
	if rec := do(t, e.h, http.MethodPost, sessBase+"/m1/messages", delegated("A111111"), `{"text":"hei igjen"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("person message = %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, e.h, http.MethodPost, sessBase+"/m1/messages", delegated("A111111"), `{"text":"en til"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ReasonRunInProgress) {
		t.Errorf("message during a run = %d %s, want 409 RunInProgress", rec.Code, rec.Body)
	}
	if got := e.scalar(`SELECT count(*)::text FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid WHERE s.name = 'm1'`); got != "2" {
		t.Errorf("runs = %s, want 2", got)
	}
}

var sseID = regexp.MustCompile(`(?m)^id: (\d+)$`)

func streamIDs(t *testing.T, e *runEnv, name, lastID string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, sessBase+"/"+name+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+delegated("A111111"))
	req.Header.Set("Accept", "text/event-stream")
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Result().Header.Get("Content-Type") != "text/event-stream" || rec.Result().Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("stream = %d %v %s", rec.Code, rec.Result().Header, rec.Body)
	}
	var ids []string
	for _, m := range sseID.FindAllStringSubmatch(rec.Body.String(), -1) {
		ids = append(ids, m[1])
	}
	if strings.Contains(rec.Body.String(), "fremmed") {
		t.Error("the stream carried another agentøkt's event")
	}
	return ids
}

// The stream reads one agentøkt's stored events after Last-Event-ID, each once, in order, and ends at
// session.closed. Guards: session_uid in eventsAfter (another agentøkt's events leak) and id > after
// (the last seen event repeats).
func TestRealPostgresSessionEventStream(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "s1", "studio")
	e.create(delegated("A111111"), "s2", "studio")
	for _, n := range []string{"s2", "s1", "s2"} {
		e.exec(`WITH n AS (UPDATE agent_sessions SET last_event_id = last_event_id + 1 WHERE name = $1 RETURNING uid, last_event_id)
			INSERT INTO agent_session_events (session_uid, id, type, source, data) SELECT uid, last_event_id, 'message.completed', 'Harness', $2::jsonb FROM n`,
			n, map[string]string{"s1": `{"text":"egen"}`, "s2": `{"text":"fremmed"}`}[n])
	}
	if rec := do(t, e.h, http.MethodPost, sessBase+"/s1/termination", delegated("A111111"), `{"mode":"Kill"}`); rec.Code != 200 {
		t.Fatalf("terminate = %d %s", rec.Code, rec.Body)
	}
	if got := strings.Join(streamIDs(t, e, "s1", ""), ","); got != "1,2,3" {
		t.Errorf("ids from start = %s, want 1,2,3", got)
	}
	if got := strings.Join(streamIDs(t, e, "s1", "2"), ","); got != "3" {
		t.Errorf("ids after 2 = %s, want 3", got)
	}
	rec := do(t, e.h, http.MethodGet, sessBase+"/s1/events?after=1&limit=1", delegated("A111111"), "")
	var page struct {
		Metadata map[string]string
		Items    []SessionEvent
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &page)
	if rec.Code != 200 || len(page.Items) != 1 || page.Items[0].ID != "2" || page.Metadata["continue"] == "" {
		t.Fatalf("JSON page = %d %s", rec.Code, rec.Body)
	}
	rec = do(t, e.h, http.MethodGet, sessBase+"/s1/events?limit=1&continue="+page.Metadata["continue"], delegated("A111111"), "")
	page.Items = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &page)
	if len(page.Items) != 1 || page.Items[0].ID != "3" {
		t.Errorf("next page = %s, want event 3", rec.Body)
	}
	start := time.Now()
	if got := strings.Join(streamIDs(t, e, "s1", "3"), ","); got != "" || time.Since(start) > 2*time.Second {
		t.Errorf("reconnect after session.closed = %q after %s, want nothing and an end before the 3 s cap", got, time.Since(start))
	}
	if rec := do(t, e.h, http.MethodGet, sessBase+"/s1/events?after=x", delegated("A111111"), ""); rec.Code != http.StatusBadRequest {
		t.Errorf("after=x = %d, want 400", rec.Code)
	}
}

// Termination closes the agentøkt and stops its kjøring; anyone who cannot see it gets 404.
func TestRealPostgresSessionTermination(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "k1", "studio")
	e.exec(`INSERT INTO agent_input_requests (session_uid, run_uid, profile_generation, arguments_hash, approver_policy, server, route, tool, arguments)
		SELECT session_uid, uid, 1, repeat('a', 64), 'SessionPrincipal', 'copilot/dolly', 'https://dolly.example/mcp', 'opprett', '{}' FROM agent_runs WHERE session_uid = $1`, e.sessionUID("k1"))
	if rec := do(t, e.h, http.MethodPost, sessBase+"/k1/termination", userTok("C333333"), `{"mode":"Cancel"}`); rec.Code != http.StatusNotFound {
		t.Errorf("other team = %d, want 404", rec.Code)
	}
	if rec := do(t, e.h, http.MethodPost, sessBase+"/k1/termination", userTok("A222222"), `{"mode":"Cancel","reason":"`+strings.Repeat("ø", 500)+`"}`); rec.Code != 200 {
		t.Fatalf("team member = %d %s", rec.Code, rec.Body)
	}
	if got := e.scalar(`SELECT s.closed_reason || '/' || r.state || '/' || r.reason || '/' || (r.stopped_by IS NOT NULL)::text FROM agent_sessions s JOIN agent_runs r ON r.session_uid = s.uid WHERE s.name = 'k1'`); got != "Cancelled/Failed/Interrupted/true" {
		t.Errorf("after termination = %s", got)
	}
	if got := e.scalar(`SELECT count(*)::text FROM run_tokens t JOIN agent_runs r ON r.uid = t.run_uid JOIN agent_sessions s ON s.uid = r.session_uid WHERE s.name = 'k1'`); got != "0" {
		t.Errorf("tokens left = %s", got)
	}
	if got := e.scalar(`SELECT string_agg(state, ',') FROM agent_input_requests WHERE session_uid = $1`, e.sessionUID("k1")); got != "Expired" {
		t.Errorf("pending request after termination = %s, want Expired", got)
	}
	if rec := do(t, e.h, http.MethodPost, sessBase+"/k1/messages", delegated("A111111"), `{"text":"hei"}`); rec.Code != http.StatusConflict {
		t.Errorf("message to a closed agentøkt = %d, want 409", rec.Code)
	}
}

// A revoked binding stops the kjøringer of the agentøkter its app started and closes them.
// Guard: cancelBindingJobs (a no-op leaves the run queued).
func TestRealPostgresBindingRevokeStopsSessions(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "b1", "studio")
	e.create(userTok("A111111"), "b2", "studio")
	binding := e.scalar(`SELECT binding_name FROM agent_sessions WHERE name = 'b1'`)
	if err := e.db.revokeWB(t.Context(), caller{Ident: "A111111", Oid: testOid("A111111")}, "A111111", "team-a", binding, "test"); err != nil {
		t.Fatal(err)
	}
	if got := e.scalar(`SELECT r.state || '/' || r.reason || '/' || s.closed_reason FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid WHERE s.name = 'b1'`); got != "Killed/"+ReasonBindingRevoked+"/Killed" {
		t.Errorf("app's agentøkt after revoke = %s", got)
	}
	if got := e.scalar(`SELECT r.state FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid WHERE s.name = 'b2'`); got != RunQueued {
		t.Errorf("/fleet agentøkt after revoke = %s, want untouched", got)
	}
	if got := e.scalar(`SELECT actor || '/' || (detail->>'reason') FROM audit_events WHERE action = 'session_closed' AND name = 'b1'`); got != "A111111/Killed" {
		t.Errorf("session_closed audit = %s", got)
	}
}

// F175: no new kjøring once the agentøkt is past its idle or total lifetime. Guard: the expiry check in actableSession.
func TestRealPostgresMessageAfterExpiry(t *testing.T) {
	for _, col := range []string{"idle_expires_at", "expires_at"} {
		t.Run(col, func(t *testing.T) {
			e := sessEnv(t)
			e.create(delegated("A111111"), "x1", "studio")
			e.endLiveRun("x1")
			e.exec(`UPDATE agent_sessions SET ` + col + ` = clock_timestamp() - interval '1 second' WHERE name = 'x1'`)
			if rec := do(t, e.h, http.MethodPost, sessBase+"/x1/messages", delegated("A111111"), `{"text":"hei"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ReasonSessionExpired) {
				t.Errorf("message after expiry = %d %s, want 409 SessionExpired", rec.Code, rec.Body)
			}
		})
	}
}

// F177: a team member continues an Autonomous agentøkt only when it stored Team. Guard: the Visibility
// check in postMessage (reverted, ApproverOnly and an older row without visibility take a message).
func TestRealPostgresAutonomousMessageNeedsTeamVisibility(t *testing.T) {
	e := sessEnv(t)
	autonomousProfile(t, e, "lag", "")
	autonomousProfile(t, e, "lukket", VisibilityApproverOnly)
	e.create(userTok("A111111"), "team", "lag")
	e.create(userTok("A111111"), "godkj", "lukket")
	e.create(userTok("A111111"), "gammel", "lag")
	e.exec(`UPDATE agent_sessions SET visibility = NULL WHERE name = 'gammel'`)
	for name, want := range map[string]int{"team": http.StatusAccepted, "godkj": http.StatusNotFound, "gammel": http.StatusNotFound} {
		e.endLiveRun(name)
		if rec := do(t, e.h, http.MethodPost, sessBase+"/"+name+"/messages", userTok("A222222"), `{"text":"hei"}`); rec.Code != want {
			t.Errorf("%s: member message = %d %s, want %d", name, rec.Code, rec.Body, want)
		}
	}
}

// The list is metadata: no title or message, an app sees only its own, paged with limit and continue.
func TestRealPostgresSessionList(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "l1", "studio")
	e.create(userTok("A111111"), "l2", "studio")
	rec := do(t, e.h, http.MethodGet, sessBase+"?limit=1", userTok("A222222"), "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "hemmelig") || !strings.Contains(rec.Body.String(), `"l1"`) || !strings.Contains(rec.Body.String(), `"continue"`) {
		t.Errorf("team list = %d %s", rec.Code, rec.Body)
	}
	rec = do(t, e.h, http.MethodGet, sessBase, delegated("A222222"), "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"l2"`) {
		t.Errorf("app list = %d %s, want only the app's own", rec.Code, rec.Body)
	}
	if rec := do(t, e.h, http.MethodGet, sessBase, userTok("C333333"), ""); rec.Code != http.StatusNotFound {
		t.Errorf("other team list = %d, want 404", rec.Code)
	}
}

// mayDecide needs membership of the team now for ProfileTeam, also when the route's own scope check is
// bypassed. Guard: the c.in check in mayDecide.
func TestMayDecideProfileTeamNeedsMember(t *testing.T) {
	sess := sessionRow{NS: "team-a", Visibility: VisibilityTeam, CreatedByAzp: appClientID, CreatedBy: `{"kind":"User","oid":"` + testOid("A111111") + `"}`}
	if err := mayDecide(sess, "ProfileTeam", caller{Oid: testOid("C333333")}); err == nil {
		t.Error("a non-member may decide")
	}
	if err := mayDecide(sess, "ProfileTeam", caller{Oid: testOid("A222222"), Teams: []string{"team-a"}, ClientID: appClientID, Azp: appClientID}); err != nil {
		t.Errorf("a member through the team's app may not decide: %v", err)
	}
	// Guard: the ClientID check in mayDecide's ProfileTeam case (reverted, /fleet approves).
	if err := mayDecide(sess, "ProfileTeam", caller{Oid: testOid("A222222"), Teams: []string{"team-a"}}); err == nil {
		t.Error("a member may decide from /fleet")
	}
	if err := mayDecide(sess, "Other", caller{Teams: []string{"team-a"}}); err == nil {
		t.Error("an unknown approverPolicy is allowed")
	}
}

// sessionVisibility is for Autonomous profiles only, Team or ApproverOnly (F177).
func TestSessionVisibilityValidation(t *testing.T) {
	base := AgentProfileSpec{Principal: PrincipalAutonomous, Quota: AgentQuotaV1{MaxInFlight: 1, RequestsPerMinute: 1, DailyCallsPerUser: 1, DailyCalls: 1}, DPIA: &AgentDPIAV1{Owner: "team-a", Reference: "x"}}
	for v, ok := range map[string]bool{"": true, VisibilityTeam: true, VisibilityApproverOnly: true, "Public": false} {
		spec := base
		spec.SessionVisibility = v
		if _, err := validateProfileSpec(spec); (err == nil) != ok {
			t.Errorf("Autonomous %q: err = %v", v, err)
		}
	}
	// spec.runDeadline: empty is the default; 5m to 24h; anything else 400. Guard: the bounds in validateProfileSpec.
	for v, ok := range map[string]bool{"": true, "15m": true, "5m": true, "24h": true, "4m59s": false, "25h": false, "kort": false} {
		spec := base
		spec.RunDeadline = v
		if _, err := validateProfileSpec(spec); (err == nil) != ok {
			t.Errorf("runDeadline %q: err = %v", v, err)
		}
	}
	spec := base
	spec.Principal, spec.SessionVisibility = PrincipalDelegated, VisibilityTeam
	spec.Grants = []AgentGrantV1{{ServerRef: TypedRef{Group: apiGroup, Kind: "MCPServer", Namespace: "copilot", Name: "dolly"}, AllowedTools: []string{"hent"}, MaxRisk: "Read"}}
	if _, err := validateProfileSpec(spec); err == nil || !strings.Contains(err.Error(), "sessionVisibility") {
		t.Errorf("Delegated with sessionVisibility: err = %v", err)
	}
}

// pendingRequestOnNewRun stores a pending request on a fresh ended run (one pending request per run).
func (e *runEnv) pendingRequestOnNewRun(name, policy string) string {
	e.t.Helper()
	uid := e.sessionUID(name)
	return e.scalar(`WITH r AS (INSERT INTO agent_runs (session_uid, n, trigger, profile_generation, deadline, state)
			SELECT $1, (SELECT max(n) + 100 FROM agent_runs WHERE session_uid = $1), 'Message', 1, now(), 'Succeeded' RETURNING uid)
		INSERT INTO agent_input_requests (session_uid, run_uid, profile_generation, arguments_hash, approver_policy, server, route, tool, arguments)
		SELECT $1, r.uid, 1, $2, $3, 'copilot/dolly', 'https://dolly.example/mcp', 'opprett', '{}' FROM r RETURNING id::text`, uid, argsHash, policy)
}

// prepare seals only a token whose oid is the agentøkt's person. Guard: the tokOid != oid check in prepare.
func TestPrepareRefusesTokenForAnotherOid(t *testing.T) {
	o := &ordererTokens{sealer: newGCMSealer(), obo: &fakeOBO{exp: time.Now().Add(30 * time.Minute), oid: testOid("A222222")}}
	if st := o.prepare(t.Context(), "Bearer "+delegated("A111111"), newUUID(), testOid("A111111"), time.Now().Add(time.Hour)); st.cause != "oid_mismatch" {
		t.Errorf("cause = %q, want oid_mismatch", st.cause)
	}
	// Both empty: never seal under no oid. Guard: oid == "" in prepare.
	o.obo = &fakeOBO{exp: time.Now().Add(30 * time.Minute), oid: "-"}
	if st := o.prepare(t.Context(), "Bearer x", newUUID(), "", time.Now().Add(time.Hour)); st.cause != "oid_mismatch" {
		t.Errorf("empty oid: cause = %q, want oid_mismatch", st.cause)
	}
	o.obo = &fakeOBO{exp: time.Now().Add(30 * time.Minute), oid: testOid("A111111")}
	if st := o.prepare(t.Context(), "Bearer "+delegated("A111111"), newUUID(), testOid("A111111"), time.Now().Add(time.Hour)); st.cause != "" {
		t.Errorf("matching oid: cause = %q, want none", st.cause)
	}
}

// A follow-up runs under the binding stored on the agentøkt, not the app's binding now. Guard: the stored
// binding check in lockForRun (reverted, the message and the decision start a kjøring).
func TestRealPostgresFollowUpNeedsStoredBinding(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "f1", "studio")
	e.endLiveRun("f1")
	// peek is read before the change, so a check that reads peek instead of the locked row passes.
	peek, err := e.db.sessionByName(t.Context(), "team-a", "f1", false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := sessionScope(t.Context(), e.db, caller{ClientID: appClientID, Teams: []string{"team-a"}}, "team-a")
	if err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE agent_sessions SET binding_name = 'en-annen' WHERE name = 'f1'`)
	lock := func(b *boundBinding, peek sessionRow) error {
		return pgx.BeginFunc(t.Context(), e.db.pool, func(tx pgx.Tx) error { _, lockErr := lockForRun(t.Context(), tx, b, peek); return lockErr })
	}
	if err = lock(b, peek); err == nil || !strings.Contains(err.Error(), "started under") {
		t.Errorf("lockForRun with a stale peek = %v, want 403 from the locked row", err)
	}
	if rec := do(t, e.h, http.MethodPost, sessBase+"/f1/messages", delegated("A111111"), `{"text":"hei"}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "started under") {
		t.Errorf("message under another binding = %d %s, want 403", rec.Code, rec.Body)
	}
	id := e.pendingRequest("f1", "SessionPrincipal")
	if rec := decide(e, delegated("A111111"), "f1", id, argsHash); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "started under") {
		t.Errorf("decision under another binding = %d %s, want 403", rec.Code, rec.Body)
	}
	// No binding at all (a caller without an app) never continues an agentøkt started through one.
	if err = lock(nil, peek); err == nil || !strings.Contains(err.Error(), "started under") {
		t.Errorf("lockForRun without a binding = %v, want 403", err)
	}
	// An app never continues an agentøkt a person started directly. Guard: stored != (b != nil).
	e.create(userTok("A111111"), "f2", "studio")
	e.endLiveRun("f2")
	direct, err := e.db.sessionByName(t.Context(), "team-a", "f2", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = lock(b, direct); err == nil || !strings.Contains(err.Error(), "started under") {
		t.Errorf("lockForRun by an app on a direct agentøkt = %v, want 403", err)
	}
}

// The stream ends at the first of the agentøkt's expiry, its idle expiry, the token's exp and the access
// interval. Guards: each bound in streamDeadline.
func TestStreamDeadline(t *testing.T) {
	now := time.Now()
	far := now.Add(time.Hour)
	if d := streamDeadline(caller{TokenExp: far}, sessionRow{Expires: far, IdleExpires: far}); d.After(now.Add(sseAccessInterval + time.Second)) {
		t.Errorf("deadline %s past the access interval", d)
	}
	for name, sess := range map[string]sessionRow{"expiry": {Expires: now.Add(time.Minute), IdleExpires: far}, "idle expiry": {Expires: far, IdleExpires: now.Add(time.Minute)}} {
		if d := streamDeadline(caller{TokenExp: far}, sess); !d.Equal(now.Add(time.Minute)) {
			t.Errorf("deadline %s, want the agentøkt's %s", d, name)
		}
	}
	if d := streamDeadline(caller{TokenExp: now.Add(time.Minute)}, sessionRow{Expires: far, IdleExpires: far}); !d.Equal(now.Add(time.Minute)) {
		t.Errorf("deadline %s, want the token's exp", d)
	}
}

// sessionEvents serves nothing past the deadline: an expired agentøkt's stream sends no event. Guard: the
// context deadline in sessionEvents (reverted, the stored events go out).
func TestRealPostgresStreamNothingPastDeadline(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "d1", "studio")
	e.exec(`UPDATE agent_sessions SET expires_at = now() - interval '1 second', idle_expires_at = now() - interval '1 second' WHERE name = 'd1'`)
	start := time.Now()
	if got := streamIDs(t, e, "d1", ""); len(got) != 0 || time.Since(start) > 2*time.Second {
		t.Errorf("expired stream sent %v after %s, want nothing at once", got, time.Since(start))
	}
}

// A stream without a verified token exp is refused before it opens. Guard: the TokenExp check in sessionEvents.
func TestRealPostgresStreamNeedsTokenExp(t *testing.T) {
	e := sessEnv(t)
	autonomousProfile(t, e, "lag", "")
	e.create(userTok("A111111"), "x1", "lag")
	noExp := `claims:{"azp":"` + adminID + `","NAVident":"A222222","preferred_username":"A222222","tid":"` + testTenant + `","oid":"` + testOid("A222222") + `"}`
	req := httptest.NewRequest(http.MethodGet, sessBase+"/x1/events", nil)
	req.Header.Set("Authorization", "Bearer "+noExp)
	req.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("stream without exp = %d %s, want 401", rec.Code, rec.Body)
	}
	req.Header.Set("Authorization", "Bearer "+userTok("A222222"))
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, req.WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Errorf("stream with exp = %d %s, want 200", rec.Code, rec.Body)
	}
}

// flipTeams is a team directory whose answer can be emptied while a stream is open.
type flipTeams struct {
	staticTeams
	gone *atomic.Bool
}

func (f flipTeams) Teams(ctx context.Context, id string) ([]string, error) {
	if f.gone.Load() {
		return []string{}, nil
	}
	return f.staticTeams.Teams(ctx, id)
}

// An open stream of the team's Autonomous agentøkt ends when the person leaves the team. Guard: the teamsNow
// lookup in streamStillReadable (reverted to the request's teams, the stream runs to the 3 s cap).
func TestRealPostgresStreamEndsOnTeamRemoval(t *testing.T) {
	e := sessEnv(t)
	gone := &atomic.Bool{}
	e.h = e.srv.routes(testAuthz(t), adminID, flipTeams{testTeams, gone}, testRuntimeAuth(t))
	old := sseRecheck
	sseRecheck = 100 * time.Millisecond
	t.Cleanup(func() { sseRecheck = old })
	autonomousViaApp(t, e, "m9")
	go func() {
		time.Sleep(300 * time.Millisecond)
		gone.Store(true)
	}()
	start := time.Now()
	streamIDs(t, e, "m9", "")
	if time.Since(start) > 2*time.Second {
		t.Errorf("stream ran %s after the person left the team, want an end within the recheck", time.Since(start))
	}
}

// An open stream checks access again and ends when the app's binding stops binding it. Guard: the recheck case
// in sessionEvents (reverted, the stream runs to the 3 s cap).
func TestRealPostgresStreamEndsOnRevoke(t *testing.T) {
	e := sessEnv(t)
	old := sseRecheck
	sseRecheck = 100 * time.Millisecond
	t.Cleanup(func() { sseRecheck = old })
	e.create(delegated("A111111"), "v1", "studio")
	binding := e.scalar(`SELECT binding_name FROM agent_sessions WHERE name = 'v1'`)
	go func() {
		time.Sleep(300 * time.Millisecond)
		// The binding stops binding the app without closing the agentøkt, so only the recheck can end the stream.
		_, _ = e.db.pool.Exec(context.Background(), `UPDATE workload_binding_generations SET revoked_at = now() WHERE namespace = 'team-a' AND name = $1`, binding)
	}()
	start := time.Now()
	streamIDs(t, e, "v1", "")
	if time.Since(start) > 2*time.Second {
		t.Errorf("stream ran %s after revoke, want an end within the recheck", time.Since(start))
	}
}

// A reconnect is a new request: it rechecks the app's binding before any event. Guard: sessionScope in
// readableSession (reverted, the stream reopens after the binding is revoked).
func TestRealPostgresStreamReconnectRechecksBinding(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "r1", "studio")
	binding := e.scalar(`SELECT binding_name FROM agent_sessions WHERE name = 'r1'`)
	if err := e.db.revokeWB(t.Context(), caller{Ident: "A111111", Oid: testOid("A111111")}, "A111111", "team-a", binding, "test"); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, sessBase+"/r1/events", nil)
	req.Header.Set("Authorization", "Bearer "+delegated("A111111"))
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Last-Event-ID", "1")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Errorf("reconnect after revoke = 200, want refused")
	}
}

// Guard: a revocation locks the binding's agentøkter in uid order. The highest uid is stored first and held
// by another transaction: in uid order the revocation has every other row locked when it waits; in storage
// order it waits holding none.
func TestRealPostgresBindingRevokeLocksInUIDOrder(t *testing.T) {
	e := newRunEnv(t)
	ctx := context.Background()
	for _, uid := range []string{"ffffffff-ffff-4fff-8fff-ffffffffffff", "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"} {
		e.exec(`INSERT INTO agent_sessions (uid, namespace, name, profile_namespace, profile_name, profile_generation, message, created_by, orderer, person_oid, trace_id, idle_expires_at, expires_at, runs, binding_namespace, binding_name)
			VALUES ($1, 'team-a', 'okt-' || left($1, 4), 'team-a', 'studio', 1, '{"text":"hei"}', '{"kind":"User"}', '{"kind":"User"}', $2, md5($1), now() + interval '7 days', now() + interval '30 days', 0, 'team-a', 'b-order')`,
			uid, runPersonOid)
	}
	holder, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `SELECT 1 FROM agent_sessions WHERE uid = 'ffffffff-ffff-4fff-8fff-ffffffffffff' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- pgx.BeginFunc(ctx, e.db.pool, func(tx pgx.Tx) error {
			return cancelBindingJobs(ctx, tx, caller{Kind: "System"}, "team-a", "b-order", nil, ReasonBindingRevoked)
		})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for e.scalar(`SELECT count(*)::text FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`) == "0" {
		if time.Now().After(deadline) {
			t.Fatal("the revocation never waited on the held row")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if free := e.scalar(`SELECT count(*)::text FROM (SELECT 1 FROM agent_sessions WHERE binding_name = 'b-order' FOR UPDATE SKIP LOCKED) x`); free != "0" {
		t.Errorf("%s agentøkter unlocked while the revocation waits, want 0 (uid order)", free)
	}
	_ = holder.Rollback(ctx)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := e.scalar(`SELECT count(*)::text FROM agent_sessions WHERE binding_name = 'b-order' AND closed_reason = 'Killed'`); n != "3" {
		t.Errorf("%s agentøkter closed, want 3", n)
	}
}
