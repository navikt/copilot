package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const ordererPath = "/internal/v1/runtime/orderertokens"

// tokenEnv has a claimed kjøring in team-a whose agentøkt belongs to runPersonOid, with a sealed
// person token, served by routes with the lease lookup and the token feature on.
func tokenEnv(t *testing.T) (e *runEnv, run, lease string) {
	t.Helper()
	e = newRunEnv(t)
	e.srv.leaseLookup = true
	e.srv.orderer = testOrderer()
	e.h = e.srv.routes(runtimeGatewayAuthz(t), adminID, testTeams, testRuntimeAuth(t))
	_, run = e.queueRun("team-a", "okt-"+t.Name()[len(t.Name())-6:], time.Hour)
	e.sealToken(run)
	code, l := e.claim(tok(1))
	if code != http.StatusOK || l.RunUID != run {
		t.Fatalf("claim = %d %+v", code, l)
	}
	return e, run, l.LeaseID
}

func (e *runEnv) sealToken(run string) {
	e.t.Helper()
	st := e.srv.orderer.prepare(e.t.Context(), "Bearer person", run, runPersonOid, time.Now().Add(time.Hour))
	if st.cause != "" {
		e.t.Fatalf("prepare: %s", st.cause)
	}
	if err := pgx.BeginFunc(e.t.Context(), e.db.pool, func(tx pgx.Tx) error { return st.persist(e.t.Context(), tx, run, runPersonOid) }); err != nil {
		e.t.Fatal(err)
	}
}

func fetchRunToken(t *testing.T, h http.Handler, run, lease, caller string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, http.MethodGet, ordererPath+"?run_uid="+run+"&lease_id="+lease, caller, "")
}

func lookupPair(t *testing.T, h http.Handler, run, lease, caller string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, http.MethodGet, leaseLookupPath+"?run_uid="+run+"&lease_id="+lease, caller, "")
}

const otherUUID = "00000000-0000-4000-8000-0000000000ff"

func TestRealPostgresRunTokenServed(t *testing.T) {
	e, run, lease := tokenEnv(t)
	var sealed []byte
	if err := e.db.pool.QueryRow(t.Context(), `SELECT sealed FROM run_tokens WHERE run_uid = $1`, run).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	r := fetchRunToken(t, e.h, run, lease, gatewayID)
	if r.Code != http.StatusOK || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("fetch = %d %q, want 200 no-store", r.Code, r.Header().Get("Cache-Control"))
	}
	var out OrdererTokenResponse
	if json.Unmarshal(r.Body.Bytes(), &out) != nil || !strings.HasSuffix(out.Token, "."+tokenMarker) || out.OrdererOid != runPersonOid || out.RunUID != run || out.LeaseID != lease {
		t.Fatalf("fetch body = %s", r.Body)
	}
	if bytes.Contains(sealed, []byte(tokenMarker)) {
		t.Fatal("token stored in plaintext")
	}
	if e.scalar(`SELECT count(*)::text FROM audit_events WHERE action = 'run_token_fetch' AND run_uid = $1 AND session_uid IS NOT NULL AND detail->>'outcome' = 'served'`, run) != "1" {
		t.Error("the fetch is not audited with the agentøkt's ids")
	}
	if e.scalar(`SELECT count(*)::text FROM audit_events WHERE detail::text LIKE '%' || $1 || '%'`, runPersonOid) != "0" {
		t.Error("the person's oid is in an audit row")
	}
}

// Guard: AAD (runUID, oid, expiry). A blob moved to another run's row, or a pushed-out expiry, does not open.
func TestRealPostgresRunTokenWrongAAD(t *testing.T) {
	e, run, lease := tokenEnv(t)
	_, other := e.queueRun("team-a", "okt-other", time.Hour)
	e.sealToken(other)
	e.exec(`UPDATE run_tokens SET sealed = (SELECT sealed FROM run_tokens WHERE run_uid = $2) WHERE run_uid = $1`, run, other)
	if got := fetchRunToken(t, e.h, run, lease, gatewayID).Code; got != http.StatusServiceUnavailable {
		t.Errorf("another run's blob = %d, want 503", got)
	}
	e2, run2, lease2 := tokenEnv(t)
	e2.exec(`UPDATE run_tokens SET expires_at = expires_at + interval '1 day' WHERE run_uid = $1`, run2)
	if got := fetchRunToken(t, e2.h, run2, lease2, gatewayID).Code; got != http.StatusServiceUnavailable {
		t.Errorf("extended expiry = %d, want 503", got)
	}
}

func TestRunTokenAADDiffers(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	base := string(runTokenAAD(otherUUID, runPersonOid, at))
	for name, aad := range map[string][]byte{
		"run":    runTokenAAD("00000000-0000-4000-8000-0000000000fe", runPersonOid, at),
		"oid":    runTokenAAD(otherUUID, "00000000-0000-4000-8000-0000000000b2", at),
		"expiry": runTokenAAD(otherUUID, runPersonOid, at.Add(time.Second)),
	} {
		if string(aad) == base {
			t.Errorf("AAD ignores the %s", name)
		}
	}
}

// Guard: the stored oid must be the agentøkt's person; another person's token is never served.
func TestRealPostgresRunTokenOidMismatch(t *testing.T) {
	e, run, lease := tokenEnv(t)
	e.exec(`UPDATE agent_sessions SET person_oid = '00000000-0000-4000-8000-0000000000b2' WHERE uid = (SELECT session_uid FROM agent_runs WHERE uid = $1)`, run)
	if got := fetchRunToken(t, e.h, run, lease, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("token of another person = %d, want 404", got)
	}
	e.exec(`UPDATE agent_sessions SET person_oid = NULL WHERE uid = (SELECT session_uid FROM agent_runs WHERE uid = $1)`, run)
	if got := fetchRunToken(t, e.h, run, lease, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("token on an agentøkt without a person = %d, want 404", got)
	}
}

// Guard: only the live pair. Another lease id, another run, and the pair after a 410 are all 404,
// for the lease lookup and the token alike, and the token is gone once the run ended.
func TestRealPostgresRunPairStale(t *testing.T) {
	e, run, lease := tokenEnv(t)
	for name, pair := range map[string][2]string{"other lease": {run, otherUUID}, "other run": {otherUUID, lease}} {
		if got := lookupPair(t, e.h, pair[0], pair[1], gatewayID).Code; got != http.StatusNotFound {
			t.Errorf("lookup, %s = %d, want 404", name, got)
		}
		if got := fetchRunToken(t, e.h, pair[0], pair[1], gatewayID).Code; got != http.StatusNotFound {
			t.Errorf("token, %s = %d, want 404", name, got)
		}
	}
	if code := e.finish("complete", run, lease, ReasonRunCompleted); code != http.StatusNoContent {
		t.Fatalf("complete = %d", code)
	}
	if code, _ := e.heartbeat(run, lease); code != http.StatusGone {
		t.Fatalf("heartbeat after complete = %d, want 410", code)
	}
	if got := lookupPair(t, e.h, run, lease, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("lookup after 410 = %d, want 404", got)
	}
	if got := fetchRunToken(t, e.h, run, lease, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("token after 410 = %d, want 404", got)
	}
	if n := e.scalar(`SELECT count(*)::text FROM run_tokens`); n != "0" {
		t.Errorf("%s tokens left after complete", n)
	}
}

// A kill switch ends the run: lease lookup and token fetch refuse, and the token row is deleted.
func TestRealPostgresRunTokenKillSwitch(t *testing.T) {
	e, run, lease := tokenEnv(t)
	if err := e.db.SetKillSwitch(t.Context(), caller{Ident: "op"}, "team:team-a", true, "drill"); err != nil {
		t.Fatal(err)
	}
	if got := lookupPair(t, e.h, run, lease, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("lookup under the switch = %d, want 404", got)
	}
	if got := fetchRunToken(t, e.h, run, lease, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("token under the switch = %d, want 404", got)
	}
	if n := e.scalar(`SELECT count(*)::text FROM run_tokens`); n != "0" {
		t.Errorf("%s tokens left after kill", n)
	}
}

func TestRealPostgresLeaseLookupPair(t *testing.T) {
	e, run, lease := tokenEnv(t)
	r := lookupPair(t, e.h, run, lease, runtimeGatewayID)
	if r.Code != http.StatusOK || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("lookup = %d %q", r.Code, r.Header().Get("Cache-Control"))
	}
	var l ActiveLease
	if json.Unmarshal(r.Body.Bytes(), &l) != nil {
		t.Fatal("invalid lease JSON")
	}
	if l.RunUID != run || l.LeaseID != lease || l.Team != "team-a" || l.SessionUID == "" || len(l.TraceID) != 32 ||
		l.Principal != "Delegated" || l.Profile.Name != "studio" || l.Profile.Generation != 1 || l.Profile.UID == "" || len(l.Grants) == 0 || l.LeaseTTLSeconds <= 0 {
		t.Errorf("lookup = %s", r.Body)
	}
	if strings.Contains(r.Body.String(), "claim_token") || strings.Contains(r.Body.String(), runPersonOid) {
		t.Errorf("lookup carries fields outside the contract: %s", r.Body)
	}
}

// Guard: fleet-gateway-runtime looks a lease up by run_uid alone (the actor JWT names no lease) and gets
// the run's one lease with the same liveness; fleet-gateway must send the pair.
func TestRealPostgresLeaseLookupRunOnly(t *testing.T) {
	e, run, lease := tokenEnv(t)
	r := do(t, e.h, http.MethodGet, leaseLookupPath+"?run_uid="+run, runtimeGatewayID, "")
	var l ActiveLease
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &l) != nil || l.RunUID != run || l.LeaseID != lease {
		t.Fatalf("run-only lookup = %d %s", r.Code, r.Body)
	}
	if got := do(t, e.h, http.MethodGet, leaseLookupPath+"?run_uid="+run, gatewayID, "").Code; got != http.StatusBadRequest {
		t.Errorf("run-only lookup by fleet-gateway = %d, want 400", got)
	}
	if got := do(t, e.h, http.MethodGet, leaseLookupPath+"?run_uid="+otherUUID, runtimeGatewayID, "").Code; got != http.StatusNotFound {
		t.Errorf("run-only lookup, other run = %d, want 404", got)
	}
	if code := e.finish("complete", run, lease, ReasonRunCompleted); code != http.StatusNoContent {
		t.Fatalf("complete = %d", code)
	}
	if got := do(t, e.h, http.MethodGet, leaseLookupPath+"?run_uid="+run, runtimeGatewayID, "").Code; got != http.StatusNotFound {
		t.Errorf("run-only lookup after complete = %d, want 404", got)
	}
}

// Guard: the sweep deletes expired tokens and never a live kjøring's unexpired one, so it cannot race
// a claim of a queued run out of its token.
func TestRealPostgresRunTokenSweep(t *testing.T) {
	e, run, _ := tokenEnv(t)
	_, queued := e.queueRun("team-a", "okt-queued", time.Hour)
	e.sealToken(queued)
	_, expired := e.queueRun("team-a", "okt-expired", time.Hour)
	e.storeToken(expired)
	e.exec(`UPDATE run_tokens SET expires_at = now() - interval '1 second' WHERE run_uid = $1`, expired)
	n, err := e.db.SweepRunTokens(t.Context())
	if err != nil || n != 1 {
		t.Fatalf("sweep = %d, %v; want 1", n, err)
	}
	if left := e.scalar(`SELECT string_agg(run_uid::text, ',' ORDER BY run_uid) FROM run_tokens WHERE run_uid IN ($1, $2, $3)`, run, queued, expired); strings.Contains(left, expired) ||
		!strings.Contains(left, run) || !strings.Contains(left, queued) {
		t.Errorf("tokens left = %s; want the running and the queued run's, not the expired one", left)
	}
	if e.scalar(`SELECT count(*)::text FROM audit_events WHERE action = 'run_token_deleted' AND run_uid = $1 AND detail->>'reason' = 'expired'`, expired) != "1" {
		t.Error("the deletion is not audited")
	}
	if code, l := e.claim(tok(2)); code != http.StatusOK || l.RunUID != queued {
		t.Fatalf("claim after sweep = %d", code)
	}
	if e.scalar(`SELECT count(*)::text FROM run_tokens WHERE run_uid = $1`, queued) != "1" {
		t.Error("the claimed run lost its token")
	}
}

func TestRealPostgresRunTokenSweepBatches(t *testing.T) {
	e, _, _ := tokenEnv(t)
	old := runTokenSweepBatch
	runTokenSweepBatch = 1
	t.Cleanup(func() { runTokenSweepBatch = old })
	for _, name := range []string{"okt-b1", "okt-b2", "okt-b3"} {
		_, r := e.queueRun("team-a", name, time.Hour)
		e.storeToken(r)
	}
	e.exec(`UPDATE run_tokens SET expires_at = now() - interval '1 second' WHERE run_uid IN (SELECT r.uid FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid WHERE s.name LIKE 'okt-b%')`)
	if n, err := e.db.SweepRunTokens(t.Context()); err != nil || n != 3 {
		t.Errorf("sweep = %d, %v; want 3 over three batches", n, err)
	}
}

// KMS down at fetch: 503, never the token or a 404 the gateway would read as a verdict.
func TestRealPostgresRunTokenKMSDownAtFetch(t *testing.T) {
	e, run, lease := tokenEnv(t)
	e.srv.orderer.sealer.(*gcmSealer).down.Store(true)
	if got := fetchRunToken(t, e.h, run, lease, gatewayID).Code; got != http.StatusServiceUnavailable {
		t.Errorf("KMS down = %d, want 503", got)
	}
}

// No path logs the token or the person's oid.
func TestRealPostgresRunTokenNotLogged(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	e, run, lease := tokenEnv(t)
	fetchRunToken(t, e.h, run, lease, gatewayID)
	fetchRunToken(t, e.h, run, otherUUID, gatewayID)
	o := e.srv.orderer
	o.sealer.(*gcmSealer).down.Store(true)
	fetchRunToken(t, e.h, run, lease, gatewayID)
	_, r2 := e.queueRun("team-a", "okt-log2", time.Hour)
	st := o.prepare(context.Background(), "Bearer person", r2, runPersonOid, time.Now().Add(time.Hour))
	_ = pgx.BeginFunc(t.Context(), e.db.pool, func(tx pgx.Tx) error { return st.persist(t.Context(), tx, r2, runPersonOid) })
	o.sealer.(*gcmSealer).down.Store(false)
	e.exec(`UPDATE run_tokens SET sealed = 'garbage' WHERE run_uid = $1`, run)
	fetchRunToken(t, e.h, run, lease, gatewayID)
	if _, err := e.db.SweepRunTokens(t.Context()); err != nil {
		t.Fatal(err)
	}
	if buf.Len() == 0 {
		t.Fatal("captured no log lines; the check would pass for the wrong reason")
	}
	if strings.Contains(buf.String(), tokenMarker) || strings.Contains(buf.String(), runPersonOid) {
		t.Error("a log line holds the token or the person's oid")
	}
}

// Guard: break-glass, run as the database function, kills the queued and running kjøringer in its
// scope like the button does: lease ended, token deleted, budget settled, one run_ended row each.
func TestRealPostgresBreakGlassKillsRuns(t *testing.T) {
	e, run, lease := tokenEnv(t)
	_, queued := e.queueRun("team-a", "okt-queued", time.Hour)
	_, other := e.queueRun("team-b", "okt-other", time.Hour)
	if n := e.scalar(`SELECT fleet_break_glass_engage('team:team-a', 'A123456', 'drill')::text`); n != "2" {
		t.Fatalf("break-glass killed %s runs, want 2", n)
	}
	for _, r := range []string{run, queued} {
		if s := e.scalar(`SELECT state || '/' || reason FROM agent_runs WHERE uid = $1`, r); s != "Killed/KillSwitch" {
			t.Errorf("run %s = %s, want Killed/KillSwitch", r, s)
		}
	}
	if s := e.scalar(`SELECT state FROM agent_runs WHERE uid = $1`, other); s != "Queued" {
		t.Errorf("run in another team = %s, want Queued", s)
	}
	if code, _ := e.heartbeat(run, lease); code != http.StatusGone {
		t.Errorf("heartbeat after break-glass = %d, want 410", code)
	}
	if n := e.scalar(`SELECT count(*)::text FROM run_leases WHERE ended_at IS NULL`); n != "0" {
		t.Errorf("%s leases still live", n)
	}
	if n := e.scalar(`SELECT count(*)::text FROM run_tokens`); n != "0" {
		t.Errorf("%s tokens left", n)
	}
	if n := e.scalar(`SELECT count(*)::text FROM run_budget_reservations WHERE closed_at IS NULL`); n != "0" {
		t.Errorf("%s budget reservations left open", n)
	}
	if n := e.scalar(`SELECT count(*)::text FROM audit_events WHERE action = 'run_ended' AND detail->>'via' = 'break-glass' AND run_uid IS NOT NULL AND session_uid IS NOT NULL AND trace_id IS NOT NULL`); n != "2" {
		t.Errorf("%s break-glass run_ended rows with ids, want 2", n)
	}
}

// A deadline inside the 2-minute margin gives no token, so mcp_until is never in the past at claim.
func TestRealPostgresShortDeadlineNoToken(t *testing.T) {
	e := newRunEnv(t)
	e.srv.orderer = testOrderer()
	_, run := e.queueRun("team-a", "okt-short", 90*time.Second)
	if st := e.srv.orderer.prepare(t.Context(), "Bearer person", run, runPersonOid, time.Now().Add(90*time.Second)); st.cause != "token_invalid" {
		t.Errorf("cause = %q", st.cause)
	}
}

// A queued run whose MCP cutoff passed is ended TokenUnavailable, never leased.
func TestRealPostgresClaimRefusesPassedCutoff(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "okt-cut", time.Hour)
	e.exec(`UPDATE agent_runs SET mcp_until = now() - interval '1 second' WHERE uid = $1`, run)
	if code, _ := e.claim(tok(1)); code != http.StatusNoContent {
		t.Errorf("claim = %d", code)
	}
	if got := e.runState(run); got != "Failed/TokenUnavailable" {
		t.Errorf("state = %s", got)
	}
}

func TestLogSafeStripsLineBreaks(t *testing.T) {
	if got := logSafe("a\nb\rc"); got != "abc" {
		t.Errorf("logSafe = %q", got)
	}
}
