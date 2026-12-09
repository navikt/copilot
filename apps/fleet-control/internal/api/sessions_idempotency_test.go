package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func doKey(t *testing.T, h http.Handler, method, path, tok, body, key string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	if key != "" {
		req.Header.Set(idempotencyHeader, key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func (e *runEnv) runsOf(name string) string {
	return e.scalar(`SELECT count(*)::text FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid WHERE s.name = $1`, name)
}

// Guard: replay before the write. Revert (skip idem.replay) and the retry is 409 RunInProgress with two runs.
func TestRealPostgresSessionMessageReplay(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "i1", "studio")
	e.endLiveRun("i1")
	first := doKey(t, e.h, http.MethodPost, sessBase+"/i1/messages", delegated("A111111"), `{"text":"hei"}`, "msg-1")
	if first.Code != http.StatusAccepted {
		t.Fatalf("first = %d %s", first.Code, first.Body)
	}
	again := doKey(t, e.h, http.MethodPost, sessBase+"/i1/messages", delegated("A111111"), `{"text":"hei"}`, "msg-1")
	if again.Code != http.StatusAccepted || again.Header().Get("Idempotency-Replayed") != "true" || again.Body.String() != first.Body.String() {
		t.Fatalf("retry = %d %q %s, want the stored 202", again.Code, again.Header().Get("Idempotency-Replayed"), again.Body)
	}
	if got := e.runsOf("i1"); got != "2" {
		t.Errorf("runs = %s, want 2", got)
	}
	// Guard: conflictOnMismatch. Revert and this is 400.
	other := doKey(t, e.h, http.MethodPost, sessBase+"/i1/messages", delegated("A111111"), `{"text":"noe annet"}`, "msg-1")
	if other.Code != http.StatusConflict || !strings.Contains(other.Body.String(), "idempotency-key") {
		t.Errorf("other body = %d %s, want 409 on idempotency-key", other.Code, other.Body)
	}
	// Without a key nothing changes for callers that send none.
	if rec := doKey(t, e.h, http.MethodPost, sessBase+"/i1/messages", delegated("A111111"), `{"text":"hei"}`, ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ReasonRunInProgress) {
		t.Errorf("no key = %d %s, want 409 RunInProgress", rec.Code, rec.Body)
	}
}

// Guard: the scope holds oid and azp. Drop either from the scope and one of these replays the 201.
func TestRealPostgresSessionCreateKeyPerCaller(t *testing.T) {
	e := sessEnv(t)
	body := sessionJSON("i2", "studio", "")
	if rec := doKey(t, e.h, http.MethodPost, sessBase, delegated("A111111"), body, "create-1"); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	if rec := doKey(t, e.h, http.MethodPost, sessBase, delegated("A111111"), body, "create-1"); rec.Code != http.StatusCreated || rec.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("retry = %d %s, want stored 201", rec.Code, rec.Body)
	}
	for _, tok := range []string{delegated("A222222"), userTok("A111111")} {
		if rec := doKey(t, e.h, http.MethodPost, sessBase, tok, body, "create-1"); rec.Code == http.StatusCreated || rec.Header().Get("Idempotency-Replayed") != "" {
			t.Errorf("%s with the same key = %d %s, must not replay", tok, rec.Code, rec.Body)
		}
	}
	if got := e.scalar(`SELECT count(*)::text FROM agent_sessions WHERE name = 'i2'`); got != "1" {
		t.Errorf("sessions = %s, want 1", got)
	}
}

// Guard: the advisory lock in the write's transaction. Revert (skip i.lock in replay) and one of the
// concurrent requests is 409 RunInProgress instead of the replayed 202.
func TestRealPostgresSessionMessageConcurrentKey(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "i3", "studio")
	e.endLiveRun("i3")
	codes := make([]int, 8)
	var wg sync.WaitGroup
	for n := range codes {
		wg.Go(func() {
			codes[n] = doKey(t, e.h, http.MethodPost, sessBase+"/i3/messages", delegated("A111111"), `{"text":"hei"}`, "msg-c").Code
		})
	}
	wg.Wait()
	for _, code := range codes {
		if code != http.StatusAccepted {
			t.Errorf("codes = %v, want all 202", codes)
			break
		}
	}
	if got := e.runsOf("i3"); got != "2" {
		t.Errorf("runs = %s, want 2", got)
	}
}

// Guard: the decision is keyed too. Revert and the retry is 409 (the request is no longer Pending).
func TestRealPostgresSessionDecisionReplay(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "i4", "studio")
	e.endLiveRun("i4")
	id := e.pendingRequest("i4", "SessionPrincipal")
	body := `{"decision":"Approve","argumentsHash":"` + argsHash + `"}`
	path := sessBase + "/i4/inputrequests/" + id + "/decision"
	first := doKey(t, e.h, http.MethodPost, path, delegated("A111111"), body, "dec-1")
	if first.Code != http.StatusOK {
		t.Fatalf("decision = %d %s", first.Code, first.Body)
	}
	// Guard: idem.early before the token exchange. Revert and a retry with a short token is 401.
	e.srv.orderer.obo = &fakeOBO{exp: time.Now().Add(9 * time.Minute)}
	if again := doKey(t, e.h, http.MethodPost, path, delegated("A111111"), body, "dec-1"); again.Code != http.StatusOK || again.Body.String() != first.Body.String() {
		t.Errorf("retry = %d %s, want the stored 200", again.Code, again.Body)
	}
}

// Guard: the session routes take no caller-attested hash or replay-only probe.
func TestSessionIdempotencyRefusesMCPServerHeaders(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, sessBase+"/x/messages", nil)
	r.Header.Set(idempotencyHeader, "k")
	r.Header.Set(requestHashHeader, strings.Repeat("a", 64))
	if _, err := readWriteIdempotency(r, caller{Oid: testOid("A111111"), Azp: appClientID}, 202, nil); err == nil {
		t.Error("request hash accepted on a session write")
	}
	r.Header.Del(requestHashHeader)
	if _, err := readWriteIdempotency(r, caller{Azp: appClientID}, 202, nil); err == nil {
		t.Error("key accepted without an oid")
	}
	if _, err := readWriteIdempotency(r, caller{Oid: testOid("A111111")}, 202, nil); err == nil {
		t.Error("key accepted without an azp")
	}
}

// Guard: the periodic sweep. Revert (no delete) and the expired answer with agentøkt content stays.
func TestRealPostgresIdempotencySweep(t *testing.T) {
	e := sessEnv(t)
	if rec := doKey(t, e.h, http.MethodPost, sessBase, delegated("A111111"), sessionJSON("i5", "studio", ""), "sweep-1"); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	if _, err := e.db.pool.Exec(t.Context(), `UPDATE idempotency_keys SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if err := e.db.sweepIdempotencyKeys(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := e.scalar(`SELECT count(*)::text FROM idempotency_keys`); got != "0" {
		t.Errorf("keys after sweep = %s, want 0", got)
	}
}

// Guard: Connect starts the idempotency sweep without runtime auth. Move the start behind a.ra != nil
// and the expired row stays.
func TestRealPostgresIdempotencySweepWithoutRuntimeAuth(t *testing.T) {
	e := sessEnv(t)
	for _, key := range []string{"old", "live"} {
		if rec := doKey(t, e.h, http.MethodPost, sessBase, delegated("A111111"), sessionJSON("s-"+key, "studio", ""), key); rec.Code != http.StatusCreated {
			t.Fatalf("create = %d %s", rec.Code, rec.Body)
		}
	}
	if _, err := e.db.pool.Exec(t.Context(), `UPDATE idempotency_keys SET expires_at = now() - interval '1 second' WHERE key = 'v2:old'`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	a := &API{srv: newServer(), idemEvery: 20 * time.Millisecond}
	a.serve(ctx, e.db)
	deadline := time.Now().Add(5 * time.Second)
	for e.scalar(`SELECT count(*)::text FROM idempotency_keys WHERE key = 'v2:old'`) != "0" {
		if time.Now().After(deadline) {
			t.Fatal("expired key not swept without runtime auth")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := e.scalar(`SELECT count(*)::text FROM idempotency_keys WHERE key = 'v2:live'`); got != "1" {
		t.Errorf("live keys = %s, want 1", got)
	}
	cancel()
	// After cancel the loop has stopped: a newly expired row stays.
	time.Sleep(60 * time.Millisecond)
	if _, err := e.db.pool.Exec(t.Context(), `UPDATE idempotency_keys SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := e.scalar(`SELECT count(*)::text FROM idempotency_keys`); got != "1" {
		t.Errorf("keys after cancel = %s, want 1 (loop still running)", got)
	}
}
