package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type runEnv struct {
	t   *testing.T
	db  *DB
	h   http.Handler
	srv *server
}

// jobEnv and newJobEnv keep the runtime-binding, kill-switch and nødstopp tests on the new schema.
type jobEnv = runEnv

func newJobEnv(t *testing.T) *jobEnv { return newRunEnv(t) }

func newRunEnv(t *testing.T) *runEnv {
	t.Helper()
	db := openTestDB(t)
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := newServer()
	srv.cluster = "dev-gcp"
	srv.operatorTeam = "team-b"
	srv.store.Store(&storeBox{db})
	liveProfile(t, db, "team-a", "studio", appClientID, "Read")
	ra := testRuntimeAuth(t)
	if err := db.SeedRuntimeBindings(context.Background(), ra.allow); err != nil {
		t.Fatal(err)
	}
	return &runEnv{t: t, db: db, srv: srv, h: srv.routes(testAuthz(t), adminID, testTeams, ra)}
}

func (e *runEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.db.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *runEnv) scalar(sql string, args ...any) string {
	e.t.Helper()
	var s *string
	if err := e.db.pool.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	if s == nil {
		return "<nil>"
	}
	return *s
}

// queueRun inserts an agentøkt in ns under team-a/studio with one queued run, the way PR2's routes will.
func (e *runEnv) queueRun(ns, name string, deadline time.Duration) (session, run string) {
	e.t.Helper()
	ctx := context.Background()
	if err := e.db.pool.QueryRow(ctx, `INSERT INTO agent_sessions (namespace, name, profile_namespace, profile_name, profile_generation, message, created_by, orderer, person_oid, trace_id, idle_expires_at, expires_at, runs)
		VALUES ($1, $2, 'team-a', 'studio', 1, '{"text":"hei"}', '{"kind":"User"}', '{"kind":"User"}', $3, md5($2), now() + interval '7 days', now() + interval '30 days', 1) RETURNING uid::text`,
		ns, name, runPersonOid).Scan(&session); err != nil {
		e.t.Fatal(err)
	}
	if err := e.db.pool.QueryRow(ctx, `INSERT INTO agent_runs (session_uid, n, trigger, profile_generation, deadline) VALUES ($1, 1, 'Create', 1, now() + $2 * interval '1 millisecond') RETURNING uid::text`,
		session, deadline.Milliseconds()).Scan(&run); err != nil {
		e.t.Fatal(err)
	}
	return session, run
}

func (e *runEnv) claim(token string) (int, Lease) {
	e.t.Helper()
	rec := do(e.t, e.h, http.MethodPost, "/runtime/v1/claim", runtimeID, `{"claim_token":"`+token+`"}`)
	var l Lease
	if rec.Code == http.StatusOK {
		_ = json.Unmarshal(rec.Body.Bytes(), &l)
	}
	return rec.Code, l
}

func (e *runEnv) heartbeat(run, lease string) (int, HeartbeatResponse) {
	e.t.Helper()
	rec := do(e.t, e.h, http.MethodPost, "/runtime/v1/heartbeat", runtimeID, fmt.Sprintf(`{"run_uid":%q,"lease_id":%q}`, run, lease))
	var out HeartbeatResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func (e *runEnv) finish(path, run, lease, reason string) int {
	e.t.Helper()
	return do(e.t, e.h, http.MethodPost, "/runtime/v1/"+path, runtimeID, fmt.Sprintf(`{"run_uid":%q,"lease_id":%q,"reason":%q,"message":%q}`, run, lease, reason, strings.Repeat("ø", 500))).Code
}

func (e *runEnv) runState(run string) string {
	return e.scalar(`SELECT state || '/' || COALESCE(reason, '') FROM agent_runs WHERE uid = $1`, run)
}

func (e *runEnv) storeToken(run string) {
	e.exec(`INSERT INTO run_tokens (run_uid, oid, sealed, expires_at) VALUES ($1, $2, '\x00', now() + interval '1 hour')`, run, runPersonOid)
}

func (e *runEnv) tokens(run string) string {
	return e.scalar(`SELECT count(*)::text FROM run_tokens WHERE run_uid = $1`, run)
}

func (e *runEnv) claimed(token string) Lease {
	e.t.Helper()
	code, l := e.claim(token)
	if code != http.StatusOK {
		e.t.Fatalf("claim = %d", code)
	}
	return l
}

// Two workers race for one run: exactly one wins (SKIP LOCKED plus the unique lease per run).
func TestRealPostgresRunClaimOneWinner(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	var wg sync.WaitGroup
	codes := make(chan int, 8)
	for i := range 8 {
		wg.Go(func() {
			code, _ := e.claim(tok(i))
			codes <- code
		})
	}
	wg.Wait()
	close(codes)
	won := 0
	for c := range codes {
		if c == http.StatusOK {
			won++
		}
	}
	if won != 1 {
		t.Fatalf("winners = %d, want 1", won)
	}
	if got := e.scalar(`SELECT count(*)::text FROM run_leases WHERE run_uid = $1`, run); got != "1" {
		t.Errorf("leases = %s", got)
	}
}

func TestRealPostgresRunClaimIdempotentAndContent(t *testing.T) {
	e := newRunEnv(t)
	session, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	if l.RunUID != run || l.SessionUID != session || l.Namespace != "team-a" || l.Trigger != TriggerCreate || len(l.TraceID) != 32 || string(l.Message) != `{"text":"hei"}` {
		t.Errorf("lease = %+v", l)
	}
	if again := e.claimed(tok(1)); again.LeaseID != l.LeaseID {
		t.Errorf("repeat claim got lease %s, want %s", again.LeaseID, l.LeaseID)
	}
	if got := e.runState(run); got != "Running/" {
		t.Errorf("state = %s", got)
	}
}

// The pair (run_uid, lease_id) must match: a lease id with another run, or an unknown one, is 410.
func TestRealPostgresRunStalePair410(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	_, other := e.queueRun("team-a", "s2", time.Hour)
	l := e.claimed(tok(1))
	if code, _ := e.heartbeat(other, l.LeaseID); code != http.StatusGone {
		t.Errorf("lease with another run: %d", code)
	}
	if code, _ := e.heartbeat(run, "00000000-0000-4000-8000-000000000000"); code != http.StatusGone {
		t.Errorf("unknown lease: %d", code)
	}
	if code := e.finish("complete", other, l.LeaseID, "Completed"); code != http.StatusGone {
		t.Errorf("complete with another run: %d", code)
	}
	if code, hb := e.heartbeat(run, l.LeaseID); code != http.StatusOK || hb.Command != "continue" {
		t.Errorf("live pair: %d %+v", code, hb)
	}
}

// An expired lease is swept: the run fails Interrupted, the old pair is 410 everywhere, and the run
// is never claimed again.
func TestRealPostgresRunExpiredLeaseNotRetried(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	e.storeToken(run)
	e.exec(`UPDATE run_leases SET expires_at = now() - interval '1 second'`)
	// Before the sweep: the wall-clock check alone refuses the stale lease.
	if code, _ := e.heartbeat(run, l.LeaseID); code != http.StatusGone {
		t.Errorf("expired heartbeat: %d", code)
	}
	if n, err := e.db.SweepLeases(context.Background()); err != nil || n != 1 {
		t.Fatalf("sweep = %d %v", n, err)
	}
	if got := e.runState(run); got != "Failed/Interrupted" {
		t.Errorf("state = %s", got)
	}
	if got := e.tokens(run); got != "0" {
		t.Errorf("token left after sweep: %s", got)
	}
	if code := e.finish("complete", run, l.LeaseID, "Completed"); code != http.StatusGone {
		t.Errorf("complete after sweep: %d", code)
	}
	if code, _ := e.claim(tok(2)); code != http.StatusNoContent {
		t.Errorf("run claimed again: %d", code)
	}
	if code, _ := e.claim(tok(1)); code != http.StatusGone {
		t.Errorf("repeat claim on a swept lease: %d", code)
	}
}

func TestRealPostgresRunDeadline(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", 30*time.Second)
	l := e.claimed(tok(1))
	if _, hb := e.heartbeat(run, l.LeaseID); hb.LeaseTTLSeconds > 30 {
		t.Errorf("lease extended past the deadline: %d s", hb.LeaseTTLSeconds)
	}
	e.exec(`UPDATE agent_runs SET deadline = now() - interval '1 second'`)
	if code, _ := e.heartbeat(run, l.LeaseID); code != http.StatusGone {
		t.Errorf("heartbeat past deadline: %d", code)
	}
	_, queued := e.queueRun("team-a", "s2", -time.Second)
	if _, err := e.db.SweepLeases(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{run, queued} {
		if got := e.runState(r); got != "Failed/DeadlineExceeded" {
			t.Errorf("%s: state = %s", r, got)
		}
	}
}

// Turning a kill switch on kills running and queued runs at once (part 14.16): lease ended, token
// gone, heartbeat 410, nothing claimable in scope. Other teams keep running.
func TestRealPostgresRunKillSwitch(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	e.storeToken(run)
	_, queued := e.queueRun("team-a", "s2", time.Hour)
	if err := e.db.SetKillSwitch(context.Background(), caller{Ident: "A111111"}, "team:team-a", true, "stopp"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{run, queued} {
		if got := e.runState(r); got != "Killed/KillSwitch" {
			t.Errorf("%s: state = %s", r, got)
		}
	}
	if got := e.tokens(run); got != "0" {
		t.Errorf("token left after kill switch: %s", got)
	}
	if code, _ := e.heartbeat(run, l.LeaseID); code != http.StatusGone {
		t.Errorf("heartbeat after kill switch: %d", code)
	}
	_, later := e.queueRun("team-a", "s3", time.Hour)
	if code, _ := e.claim(tok(2)); code != http.StatusNoContent {
		t.Errorf("claim under kill switch: %d", code)
	}
	if err := e.db.SetKillSwitch(context.Background(), caller{Ident: "A111111"}, "team:team-a", false, ""); err != nil {
		t.Fatal(err)
	}
	if l := e.claimed(tok(3)); l.RunUID != later {
		t.Errorf("claim after switch off got %s", l.RunUID)
	}
}

// A switch row that appears without SetKillSwitch (another replica mid-rollout) still stops a
// held lease at the next heartbeat or finish.
func TestRealPostgresRunSwitchSeenAtHeartbeatAndFinish(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	e.exec(`INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('global', 'nødstopp', 'A111111')`)
	if code, _ := e.heartbeat(run, l.LeaseID); code != http.StatusGone {
		t.Errorf("heartbeat under switch: %d", code)
	}
	if got := e.runState(run); got != "Killed/KillSwitch" {
		t.Errorf("state = %s", got)
	}
	e.exec(`DELETE FROM runtime_kill_switches`)
	_, run2 := e.queueRun("team-a", "s2", time.Hour)
	l2 := e.claimed(tok(2))
	e.exec(`INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('team:team-a', 'stopp', 'A111111')`)
	if code := e.finish("complete", run2, l2.LeaseID, "Completed"); code != http.StatusNoContent {
		t.Errorf("finish under switch: %d", code)
	}
	if got := e.runState(run2); got != "Killed/KillSwitch" {
		t.Errorf("finish under switch: state = %s", got)
	}
}

// The worker's reason is checked against the catalogue (#3815 section 10): unknown, or a reason
// fleet-control decides, becomes HarnessError. The token is deleted when the run ends.
func TestRealPostgresRunFinishReasons(t *testing.T) {
	cases := []struct{ path, reason, want string }{
		{"complete", "Completed", "Succeeded/Completed"},
		{"complete", "AwaitingInput", "Succeeded/AwaitingInput"},
		{"complete", "SandboxRejected", "Failed/HarnessError"},
		{"fail", "SandboxRejected", "Failed/SandboxRejected"},
		{"fail", "TokenUnavailable", "Failed/TokenUnavailable"},
		{"fail", "KillSwitch", "Failed/HarnessError"},
		{"fail", "Completed", "Failed/HarnessError"},
		{"fail", "Whatever", "Failed/HarnessError"},
	}
	e := newRunEnv(t)
	for i, c := range cases {
		_, run := e.queueRun("team-a", fmt.Sprintf("s%d", i), time.Hour)
		l := e.claimed(tok(i))
		e.storeToken(run)
		if code := e.finish(c.path, run, l.LeaseID, c.reason); code != http.StatusNoContent {
			t.Fatalf("%s %s: %d", c.path, c.reason, code)
		}
		if got := e.runState(run); got != c.want {
			t.Errorf("%s %s: state = %s, want %s", c.path, c.reason, got, c.want)
		}
		if got := e.tokens(run); got != "0" {
			t.Errorf("%s %s: token left", c.path, c.reason)
		}
		if code := e.finish(c.path, run, l.LeaseID, c.reason); code != http.StatusGone {
			t.Errorf("%s %s: second finish = %d", c.path, c.reason, code)
		}
	}
	if code := e.finish("fail", "not-a-uuid", "00000000-0000-4000-8000-000000000000", "HarnessError"); code != http.StatusBadRequest {
		t.Errorf("bad run uid: %d", code)
	}
}

// Every run audit row carries the agentøkt, the run and the trace (part 14.12).
func TestRealPostgresRunAuditIDs(t *testing.T) {
	e := newRunEnv(t)
	session, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	if code := e.finish("complete", run, l.LeaseID, "Completed"); code != http.StatusNoContent {
		t.Fatal(code)
	}
	got := e.scalar(`SELECT string_agg(action || ':' || (session_uid::text = $2)::text || ':' || (trace_id = md5('s1'))::text, ',' ORDER BY id) FROM audit_events WHERE run_uid = $1`, run, session)
	if got != "run_claimed:true:true,run_ended:true:true" {
		t.Errorf("audit = %s", got)
	}
}

// A run under a revoked profile is not claimed, and a held one ends at its next heartbeat.
func TestRealPostgresRunProfileRevoked(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	_, queued := e.queueRun("team-a", "s2", time.Hour)
	e.exec(`UPDATE agent_profile_resources SET revoked = true`)
	if code, _ := e.heartbeat(run, l.LeaseID); code != http.StatusGone {
		t.Errorf("heartbeat after revoke: %d", code)
	}
	if got := e.runState(run); got != "Killed/ProfileRevoked" {
		t.Errorf("state = %s", got)
	}
	if code, _ := e.claim(tok(2)); code != http.StatusNoContent {
		t.Errorf("claimed under a revoked profile: %d", code)
	}
	if got := e.runState(queued); got != "Queued/" {
		t.Errorf("queued state = %s", got)
	}
}

// A changed principal closes the profile's agentøkter and kills their runs.
func TestRealPostgresRunProfileChangedClosesSessions(t *testing.T) {
	e := newRunEnv(t)
	session, run := e.queueRun("team-a", "s1", time.Hour)
	e.storeToken(run)
	if err := pgx.BeginFunc(t.Context(), e.db.pool, func(tx pgx.Tx) error {
		ctx := t.Context()
		return killProfileRuns(ctx, tx, runSystem, "team-a", "studio", "ProfileChanged")
	}); err != nil {
		t.Fatal(err)
	}
	if got := e.runState(run); got != "Killed/ProfileChanged" {
		t.Errorf("state = %s", got)
	}
	if got := e.scalar(`SELECT closed_reason FROM agent_sessions WHERE uid = $1`, session); got != "ProfileChanged" {
		t.Errorf("closed_reason = %s", got)
	}
	if got := e.tokens(run); got != "0" {
		t.Errorf("token left")
	}
	// Guard: the audit row in closeSessionExtras (reverted, the close leaves only an event).
	if got := e.scalar(`SELECT actor || '/' || (detail->>'reason') FROM audit_events WHERE action = 'session_closed' AND session_uid = $1`, session); got != "fleet-control/ProfileChanged" {
		t.Errorf("session_closed audit = %s", got)
	}
}

// F175: an agentøkt past its idle or total lifetime ends its lease on heartbeat, a repeated claim and
// the gateway's lookup. Guards: sessionExpiredSQL in leaseByToken, the heartbeat check and liveLeaseFrom.
func TestRealPostgresExpiredSessionLeaseGone(t *testing.T) {
	for _, col := range []string{"idle_expires_at", "expires_at"} {
		t.Run(col, func(t *testing.T) {
			e := newRunEnv(t)
			session, run := e.queueRun("team-a", "s1", time.Hour)
			l := e.claimed(tok(1))
			if _, err := e.db.ActiveLease(t.Context(), run, l.LeaseID); err != nil {
				t.Fatalf("lease before expiry: %v", err)
			}
			e.exec(`UPDATE agent_sessions SET `+col+` = clock_timestamp() - interval '1 second' WHERE uid = $1`, session)
			if _, err := e.db.ActiveLease(t.Context(), run, l.LeaseID); err == nil {
				t.Error("gateway lookup found an expired agentøkt's lease")
			}
			if code, _ := e.claim(tok(1)); code != http.StatusGone {
				t.Errorf("repeated claim on an expired agentøkt: %d", code)
			}
			if code, _ := e.heartbeat(run, l.LeaseID); code != http.StatusGone {
				t.Errorf("heartbeat on an expired agentøkt: %d", code)
			}
		})
	}
}

// F175: an expired agentøkt's queued run is never claimed, and a run started after the check cannot
// revive it. Guards: sessionExpiredSQL in Claim and in startRun's idle reset.
func TestRealPostgresExpiredSessionNoNewRun(t *testing.T) {
	e := newRunEnv(t)
	session, _ := e.queueRun("team-a", "s1", time.Hour)
	e.exec(`UPDATE agent_sessions SET idle_expires_at = clock_timestamp() - interval '1 second' WHERE uid = $1`, session)
	if code, _ := e.claim(tok(1)); code != http.StatusNoContent {
		t.Errorf("claimed an expired agentøkt's run: %d", code)
	}
	e.endLiveRun("s1")
	sess, err := e.db.sessionByName(t.Context(), "team-a", "s1", false)
	if err != nil {
		t.Fatal(err)
	}
	err = pgx.BeginFunc(t.Context(), e.db.pool, func(tx pgx.Tx) error {
		return startRun(t.Context(), tx, runSystem, sess, newUUID(), "Message", "", time.Now().Add(time.Hour), nil)
	})
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("startRun on an expired agentøkt = %v, want SessionExpired", err)
	}
	if got := e.scalar(`SELECT (idle_expires_at < clock_timestamp())::text FROM agent_sessions WHERE uid = $1`, session); got != "true" {
		t.Errorf("idle expiry revived: %s", got)
	}
}

// A runtime claims only the teams its binding names, and never a closed agentøkt's run.
func TestRealPostgresRunClaimScope(t *testing.T) {
	e := newRunEnv(t)
	e.queueRun("team-b", "s1", time.Hour)
	if code, _ := e.claim(tok(1)); code != http.StatusNoContent {
		t.Errorf("claimed another team's run: %d", code)
	}
	session, _ := e.queueRun("team-a", "s2", time.Hour)
	e.exec(`UPDATE agent_sessions SET closed_at = now(), closed_reason = 'Cancelled' WHERE uid = $1`, session)
	if code, _ := e.claim(tok(2)); code != http.StatusNoContent {
		t.Errorf("claimed a closed agentøkt's run: %d", code)
	}
}

const runPersonOid = "00000000-0000-4000-8000-0000000000a1"

// Revoking the whole profile ends its queued and running runs and closes its agentøkter (R9).
func TestRealPostgresRevokeProfileKillsRuns(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	e.claimed(tok(1))
	session, queued := e.queueRun("team-a", "s2", time.Hour)
	e.storeToken(queued)
	if err := e.db.revokeProfileV1(t.Context(), runSystem, "test", "team-a", "studio", "test", nil); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{run, queued} {
		if got := e.runState(r); got != "Killed/ProfileRevoked" {
			t.Errorf("state = %s", got)
		}
	}
	if got := e.scalar(`SELECT closed_reason FROM agent_sessions WHERE uid = $1`, session); got != "ProfileRevoked" {
		t.Errorf("closed_reason = %s", got)
	}
	if got := e.tokens(queued); got != "0" {
		t.Errorf("token left")
	}
}

// A closed agentøkt ends its lease on heartbeat and on a repeated claim.
func TestRealPostgresClosedSessionLeaseGone(t *testing.T) {
	e := newRunEnv(t)
	session, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	e.exec(`UPDATE agent_sessions SET closed_at = now(), closed_reason = 'Cancelled' WHERE uid = $1`, session)
	if code, _ := e.claim(tok(1)); code != http.StatusGone {
		t.Errorf("repeated claim on a closed agentøkt: %d", code)
	}
	if code, _ := e.heartbeat(run, l.LeaseID); code != http.StatusGone {
		t.Errorf("heartbeat on a closed agentøkt: %d", code)
	}
}

// mcp_until stops two minutes before the person token expires (part 14.15).
func TestRealPostgresMCPUntilMargin(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	exp := time.Now().Add(30 * time.Minute).Truncate(time.Second)
	st := sealedToken{sealed: []byte{0}, expiresAt: exp}
	if err := pgx.BeginFunc(t.Context(), e.db.pool, func(tx pgx.Tx) error { return st.persist(t.Context(), tx, run, runPersonOid) }); err != nil {
		t.Fatal(err)
	}
	if got := e.scalar(`SELECT extract(epoch FROM $2::timestamptz - mcp_until)::int::text FROM agent_runs WHERE uid = $1`, run, exp); got != "120" {
		t.Errorf("margin = %s s", got)
	}
}

// A lease that expires between the lease check and the renewal is not revived.
func TestRealPostgresHeartbeatNoRevive(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	afterHeartbeatLock = func(ctx context.Context, tx pgx.Tx) {
		if _, err := tx.Exec(ctx, `UPDATE run_leases SET expires_at = clock_timestamp() - interval '1 second' WHERE lease_id = $1`, l.LeaseID); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { afterHeartbeatLock = func(context.Context, pgx.Tx) {} })
	if code, _ := e.heartbeat(run, l.LeaseID); code != http.StatusGone {
		t.Errorf("heartbeat = %d", code)
	}
}
