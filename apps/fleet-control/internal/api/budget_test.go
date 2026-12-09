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

const budgetPath = "/internal/v1/runtime/leases/budget"

func budgetEnv(t *testing.T) *runEnv {
	t.Helper()
	e := newRunEnv(t)
	e.srv.leaseLookup = true
	e.h = e.srv.routes(runtimeGatewayAuthz(t), adminID, testTeams, testRuntimeAuth(t))
	return e
}

func callID(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", i) }

func (e *runEnv) budgetOp(op, run, lease, id string, amount int64) (int, BudgetResponse) {
	e.t.Helper()
	body := fmt.Sprintf(`{"op":%q,"run_uid":%q,"lease_id":%q,"reservation_id":%q,"amount_micro_usd":%d}`, op, run, lease, id, amount)
	rec := do(e.t, e.h, http.MethodPost, budgetPath, runtimeGatewayID, body)
	var out BudgetResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// spendPrior gives session a settled earlier run that cost spent micro-USD.
func (e *runEnv) spendPrior(session string, n int, spent int64) {
	e.t.Helper()
	var run string
	if err := e.db.pool.QueryRow(context.Background(), `INSERT INTO agent_runs (session_uid, n, trigger, profile_generation, deadline, state, reason, finished_at)
		VALUES ($1, $2, 'Message', 1, now(), 'Succeeded', 'Completed', now()) RETURNING uid::text`, session, n).Scan(&run); err != nil {
		e.t.Fatal(err)
	}
	e.exec(`INSERT INTO run_budget_reservations (run_uid, session_uid, lease_id, reserved_micro_usd, settled_micro_usd, closed_at)
		VALUES ($1, $2, gen_random_uuid(), 5000000, $3, now())`, run, session, spent)
}

func (e *runEnv) reservation(run string) string {
	return e.scalar(`SELECT reserved_micro_usd || '/' || COALESCE(settled_micro_usd::text, 'open') FROM run_budget_reservations WHERE run_uid = $1`, run)
}

// Claim holds the run cap; calls charge against it once each; complete settles at the cost.
func TestRealPostgresBudgetLifecycle(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	if got := e.reservation(run); got != "5000000/open" {
		t.Fatalf("reservation at claim = %s", got)
	}
	if code, r := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 1_000_000); code != http.StatusOK || r.Used != 1_000_000 || r.Cap != 5_000_000 {
		t.Fatalf("reserve = %d %+v", code, r)
	}
	if code, r := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 1_000_000); code != http.StatusOK || r.Used != 1_000_000 {
		t.Fatalf("retried reserve charged twice: %d %+v", code, r)
	}
	if code, r := e.budgetOp(BudgetSettle, run, l.LeaseID, callID(1), 400_000); code != http.StatusOK || r.Used != 400_000 {
		t.Fatalf("settle = %d %+v", code, r)
	}
	if code, _ := e.budgetOp(BudgetSettle, run, l.LeaseID, callID(1), 500_000); code != http.StatusConflict {
		t.Errorf("second settle with another value = %d, want 409", code)
	}
	if code := e.finish("complete", run, l.LeaseID, "Completed"); code != http.StatusNoContent {
		t.Fatalf("complete = %d", code)
	}
	if got := e.reservation(run); got != "5000000/400000" {
		t.Errorf("reservation after complete = %s", got)
	}
	if got := e.scalar(`SELECT budget_used_micro_usd::text FROM agent_runs WHERE uid = $1`, run); got != "400000" {
		t.Errorf("budget_used = %s", got)
	}
}

// Guard: settleRun only closes an open reservation, so a second settle (complete racing the sweep)
// changes nothing. Red when `AND b.closed_at IS NULL` is removed.
func TestRealPostgresBudgetNoDoubleSettlement(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	if code := e.finish("complete", run, l.LeaseID, "Completed"); code != http.StatusNoContent {
		t.Fatalf("complete = %d", code)
	}
	before := e.scalar(`SELECT closed_at::text FROM run_budget_reservations WHERE run_uid = $1`, run)
	time.Sleep(5 * time.Millisecond)
	if err := pgx.BeginFunc(context.Background(), e.db.pool, func(tx pgx.Tx) error { return settleRun(context.Background(), tx, run) }); err != nil {
		t.Fatal(err)
	}
	if after := e.scalar(`SELECT closed_at::text FROM run_budget_reservations WHERE run_uid = $1`, run); after != before {
		t.Errorf("reservation settled twice: %s then %s", before, after)
	}
}

// Complete and the sweep race on an expired lease: exactly one ends and settles the run.
func TestRealPostgresBudgetCompleteRacesSweep(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 700_000)
	e.exec(`UPDATE run_leases SET expires_at = clock_timestamp() + interval '50 milliseconds'`)
	time.Sleep(60 * time.Millisecond)
	var wg sync.WaitGroup
	wg.Go(func() { e.finish("complete", run, l.LeaseID, "Completed") })
	wg.Go(func() { _, _ = e.db.SweepLeases(context.Background()) })
	wg.Wait()
	if n := e.scalar(`SELECT count(*)::text FROM audit_events WHERE run_uid = $1 AND action = 'run_ended'`, run); n != "1" {
		t.Errorf("run ended %s times", n)
	}
	if got := e.reservation(run); got != "5000000/700000" {
		t.Errorf("reservation = %s", got)
	}
}

// Guard: a run that dies (lease expired) has its reservation settled by the sweep, the open call at
// its hold. Red when endRun stops calling settleRun.
func TestRealPostgresBudgetDeadRunSettled(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 2_000_000)
	e.exec(`UPDATE run_leases SET expires_at = now() - interval '1 second'`)
	if n, err := e.db.SweepLeases(context.Background()); err != nil || n != 1 {
		t.Fatalf("sweep = %d %v", n, err)
	}
	if got := e.reservation(run); got != "5000000/2000000" {
		t.Errorf("reservation after sweep = %s, want settled at the open hold", got)
	}
	// The proxy's late close still counts, and keeps the settlement current.
	if code, _ := e.budgetOp(BudgetSettle, run, l.LeaseID, callID(1), 1_500_000); code != http.StatusOK {
		t.Errorf("late settle = %d", code)
	}
	if got := e.reservation(run); got != "5000000/1500000" {
		t.Errorf("reservation after late settle = %s", got)
	}
}

// Guard: the hold is what the session has left when that is under the run cap. Red when the hold is
// the run cap alone (hold := lim.Run).
func TestRealPostgresBudgetSessionCapAcrossRuns(t *testing.T) {
	e := budgetEnv(t)
	session, run := e.queueRun("team-a", "s1", time.Hour)
	e.spendPrior(session, 2, 22_000_000)
	l := e.claimed(tok(1))
	if got := e.reservation(run); got != "3000000/open" {
		t.Fatalf("hold = %s, want the 3 USD the session has left", got)
	}
	if code, _ := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 3_500_000); code != http.StatusForbidden {
		t.Errorf("call over the session's remainder = %d, want 403", code)
	}
}

// A session at its cap: the next run is killed at claim and the session closed BudgetExceeded.
func TestRealPostgresBudgetSessionAtCap(t *testing.T) {
	e := budgetEnv(t)
	session, run := e.queueRun("team-a", "s1", time.Hour)
	e.spendPrior(session, 2, 25_000_000)
	if code, _ := e.claim(tok(1)); code != http.StatusNoContent {
		t.Fatalf("claim = %d, want 204", code)
	}
	if got := e.runState(run); got != "Killed/BudgetExceeded" {
		t.Errorf("run = %s", got)
	}
	if got := e.scalar(`SELECT closed_reason FROM agent_sessions WHERE uid = $1`, session); got != "BudgetExceeded" {
		t.Errorf("session closed_reason = %s", got)
	}
	if n := e.scalar(`SELECT count(*)::text FROM run_leases WHERE run_uid = $1`, run); n != "0" {
		t.Errorf("leases = %s; the claim token must not be spent", n)
	}
}

// Guard: a call over the run's hold kills the run. Red when the over-hold check is removed.
func TestRealPostgresBudgetRunCap(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	if code, _ := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 4_000_000); code != http.StatusOK {
		t.Fatalf("first call = %d", code)
	}
	if code, _ := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(2), 1_000_001); code != http.StatusForbidden {
		t.Fatalf("call past 5 USD = %d, want 403", code)
	}
	if got := e.runState(run); got != "Killed/BudgetExceeded" {
		t.Errorf("run = %s", got)
	}
	if code, _ := e.heartbeat(run, l.LeaseID); code != http.StatusGone {
		t.Errorf("heartbeat after budget kill = %d", code)
	}
}

// Guard: negative and oversized amounts are refused before any write. Red when the bounds check goes.
func TestRealPostgresBudgetAmountBounds(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	for _, c := range []struct {
		op     string
		amount int64
	}{{BudgetReserve, -1}, {BudgetReserve, 0}, {BudgetReserve, 1 << 41}, {BudgetReserve, 1<<63 - 1}} {
		if code, _ := e.budgetOp(c.op, run, l.LeaseID, callID(9), c.amount); code != http.StatusBadRequest {
			t.Errorf("%s %d = %d, want 400", c.op, c.amount, code)
		}
	}
	e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 100)
	if code, _ := e.budgetOp(BudgetSettle, run, l.LeaseID, callID(1), -5); code != http.StatusBadRequest {
		t.Errorf("negative settle = %d, want 400", code)
	}
	if n := e.scalar(`SELECT count(*)::text FROM run_budget_calls`); n != "1" {
		t.Errorf("calls = %s", n)
	}
}

// Guard: a stale pair spends nothing: another run's lease, or a lease after complete, is 410. Red
// on the expired lease when Reserve stops checking the live pair.
func TestRealPostgresBudgetStalePair(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	_, other := e.queueRun("team-a", "s2", time.Hour)
	l := e.claimed(tok(1))
	if code, _ := e.budgetOp(BudgetReserve, other, l.LeaseID, callID(1), 100); code != http.StatusGone {
		t.Errorf("lease of another run = %d, want 410", code)
	}
	e.finish("complete", run, l.LeaseID, "Completed")
	if code, _ := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(2), 100); code != http.StatusGone {
		t.Errorf("after complete = %d, want 410", code)
	}
	// Expired but not yet swept: the reservation is still open, only the liveness check refuses.
	l2 := e.claimed(tok(2))
	e.exec(`UPDATE run_leases SET expires_at = now() - interval '1 second' WHERE lease_id = $1`, l2.LeaseID)
	if code, _ := e.budgetOp(BudgetReserve, other, l2.LeaseID, callID(3), 100); code != http.StatusGone {
		t.Errorf("expired lease = %d, want 410", code)
	}
	if n := e.scalar(`SELECT count(*)::text FROM run_budget_calls`); n != "0" {
		t.Errorf("calls = %s", n)
	}
}

// Guard: limits come from the session's purpose, never the request. A Test session has no limits in
// stage 1, so its run is killed at claim (red when the lookup ignores purpose), and a cap in the
// request body is 400.
func TestRealPostgresBudgetLimitsFromPurpose(t *testing.T) {
	e := budgetEnv(t)
	session, run := e.queueRun("team-a", "s1", time.Hour)
	e.exec(`UPDATE agent_sessions SET purpose = 'Test' WHERE uid = $1`, session)
	if code, _ := e.claim(tok(1)); code != http.StatusNoContent {
		t.Fatalf("claim = %d", code)
	}
	if got := e.runState(run); got != "Killed/BudgetExceeded" {
		t.Errorf("Test-purpose run = %s", got)
	}
	_, run2 := e.queueRun("team-a", "s2", time.Hour)
	l := e.claimed(tok(2))
	body := fmt.Sprintf(`{"op":"reserve","run_uid":%q,"lease_id":%q,"reservation_id":%q,"amount_micro_usd":1,"cap_micro_usd":99000000}`, run2, l.LeaseID, callID(1))
	if code := do(t, e.h, http.MethodPost, budgetPath, runtimeGatewayID, body).Code; code != http.StatusBadRequest {
		t.Errorf("cap in request = %d, want 400", code)
	}
}

// A live run shows what its calls have charged, in the run list and the agentøkt's total.
// Red when runBudgetUsed reads only budget_used_micro_usd, which is written when a run ends.
func TestRealPostgresBudgetLiveRunShowsSpend(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	if code, _ := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 1_000_000); code != http.StatusOK {
		t.Fatalf("reserve = %d", code)
	}
	sess, err := e.db.sessionByName(context.Background(), "team-a", "s1", false)
	if err != nil || sess.BudgetMicroUSD != 1_000_000 {
		t.Fatalf("agentøkt spend = %d, %v; want 1000000", sess.BudgetMicroUSD, err)
	}
	rec := do(t, e.h, http.MethodGet, "/apis/fleet.nav.no/v1alpha1/namespaces/team-a/agentsessions/s1/runs", userTok("A111111"), "")
	if !strings.Contains(rec.Body.String(), `"budgetUsedUSD":1`) {
		t.Fatalf("runs = %d %s", rec.Code, rec.Body)
	}
}
