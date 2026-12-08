//go:build lane3812legacy

package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sync"
	"testing"
	"time"
)

func resID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

const usd = 1_000_000

func (e *jobEnv) leased() (int64, string) {
	e.t.Helper()
	job := e.createJob(`{"kind":"review","max_attempts":3}`)
	c, l := e.claim(tok(int(job)))
	if c != http.StatusOK {
		e.t.Fatalf("claim: %d", c)
	}
	return job, l.LeaseID
}

func (e *jobEnv) used(job int64) int64 {
	e.t.Helper()
	u, err := e.db.JobBudgetUsed(context.Background(), job)
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

func (e *jobEnv) reserve(job int64, lease string, amount int64) string {
	e.t.Helper()
	id := resID()
	if _, err := e.db.Reserve(context.Background(), job, lease, id, amount); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *jobEnv) jobCommand(job int64) string {
	e.t.Helper()
	var cmd string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT command FROM runtime_jobs WHERE id = $1`, job).Scan(&cmd); err != nil {
		e.t.Fatal(err)
	}
	return cmd
}

func isNotFound(err error) bool { return errors.Is(err, errV1NotFound) }

func TestRealPostgresBudgetCapKillsJob(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	for range 5 {
		e.reserve(job, lease, usd)
	}
	if _, err := e.db.Reserve(ctx, job, lease, resID(), 1); !errors.Is(err, ErrJobBudgetExceeded) {
		t.Fatalf("over the cap: %v", err)
	}
	if got := e.used(job); got != 5*usd {
		t.Errorf("used %d", got)
	}
	if e.jobCommand(job) != cmdKill || !slices.Contains(e.audit(job), "job_kill") {
		t.Errorf("job not killed over the cap: %q %v", e.jobCommand(job), e.audit(job))
	}
	e.heartbeat(lease)
	wantStopped(t, e.db, job, "Killed", stopBudgetExceeded, "System", "")
}

// Two reserves at once that each fit alone but not together: the job row lock lets exactly one through,
// and the other is refused over the cap with the kill and its audit row committed. Repeated over 20 jobs,
// since an unlocked race does not show on every run.
func TestRealPostgresBudgetConcurrentReservesHoldCap(t *testing.T) {
	e := newJobEnv(t)
	for range 20 {
		job, lease := e.leased()
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		for i := range 2 {
			wg.Go(func() {
				<-start
				_, errs[i] = e.db.Reserve(context.Background(), job, lease, resID(), 3*usd)
			})
		}
		close(start)
		wg.Wait()
		okN, overN := 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				okN++
			case errors.Is(err, ErrJobBudgetExceeded):
				overN++
			default:
				t.Fatalf("job %d: unexpected error %v", job, err)
			}
		}
		if okN != 1 || overN != 1 || e.used(job) != 3*usd {
			t.Fatalf("job %d: %d admitted, %d over the cap, used %d", job, okN, overN, e.used(job))
		}
		if e.jobCommand(job) != cmdKill || !slices.Contains(e.audit(job), "job_kill") {
			t.Fatalf("job %d: kill not committed: %q %v", job, e.jobCommand(job), e.audit(job))
		}
	}
}

// One hold above the cap is a cap refusal with kill and audit, not a bad request.
func TestRealPostgresBudgetSingleHoldAboveCap(t *testing.T) {
	e := newJobEnv(t)
	job, lease := e.leased()
	if _, err := e.db.Reserve(context.Background(), job, lease, resID(), 6*usd); !errors.Is(err, ErrJobBudgetExceeded) {
		t.Fatalf("hold above the cap: %v", err)
	}
	if e.jobCommand(job) != cmdKill || !slices.Contains(e.audit(job), "job_kill") {
		t.Errorf("not killed: %q %v", e.jobCommand(job), e.audit(job))
	}
}

// A replay is 200 only for an open reservation on a live lease; closed, ended or another job's ID is the same 404.
func TestRealPostgresBudgetReplayNeedsOpenReservationAndLiveLease(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	released := e.reserve(job, lease, usd)
	if _, err := e.db.CloseReservation(ctx, job, released, BudgetRelease, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Reserve(ctx, job, lease, released, usd); !isNotFound(err) {
		t.Errorf("replay of a released reservation: %v", err)
	}
	open := e.reserve(job, lease, usd)
	other, otherLease := e.leased()
	if _, err := e.db.Reserve(ctx, other, otherLease, open, usd); !isNotFound(err) {
		t.Errorf("another job's reservation ID: %v", err)
	}
	e.exec(`UPDATE runtime_leases SET ended_at = now() WHERE job_id = $1`, job)
	if _, err := e.db.Reserve(ctx, job, lease, open, usd); !isNotFound(err) {
		t.Errorf("replay after the lease ended: %v", err)
	}
}

// Two jobs insert one reservation ID at once: one wins, the other gets 404, never a database error.
func TestRealPostgresBudgetConcurrentIDReuseAcrossJobs(t *testing.T) {
	e := newJobEnv(t)
	for range 10 {
		a, la := e.leased()
		b, lb := e.leased()
		id := resID()
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		for i, j := range []struct {
			job   int64
			lease string
		}{{a, la}, {b, lb}} {
			wg.Go(func() {
				<-start
				_, errs[i] = e.db.Reserve(context.Background(), j.job, j.lease, id, usd)
			})
		}
		close(start)
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) || (!isNotFound(errs[0]) && !isNotFound(errs[1])) {
			t.Fatalf("errors %v, want one success and one 404", errs)
		}
	}
}

// A late overrun after the lease expired and the job was requeued kills the queued job, audited once.
func TestRealPostgresBudgetOverrunKillsRequeuedJob(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	a, b := e.reserve(job, lease, usd), e.reserve(job, lease, usd)
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second' WHERE job_id = $1`, job)
	if _, err := e.db.SweepLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.state(job); st != "queued" {
		t.Fatalf("not requeued: %s", st)
	}
	for _, id := range []string{a, b} {
		if _, err := e.db.CloseReservation(ctx, job, id, BudgetSettle, 3*usd); err != nil {
			t.Fatal(err)
		}
	}
	if st, _ := e.state(job); st != "killed" {
		t.Errorf("requeued job not killed: %s", st)
	}
	n := 0
	for _, act := range e.audit(job) {
		if act == "job_kill" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d job_kill rows, want 1 (audit only on change)", n)
	}
}

// The sweeper's estimate is replaced once by the proxy's late actual, which can kill the job.
func TestRealPostgresBudgetLateSettleAfterSweep(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	a := e.reserve(job, lease, usd)
	e.exec(`UPDATE runtime_leases SET ended_at = now() - interval '6 minutes' WHERE job_id = $1`, job)
	if _, err := e.db.SweepLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if e.used(job) != usd {
		t.Fatalf("sweep estimate: %d", e.used(job))
	}
	for range 2 {
		if _, err := e.db.CloseReservation(ctx, job, a, BudgetSettle, 6*usd); err != nil {
			t.Fatalf("late actual after the sweep: %v", err)
		}
	}
	if e.used(job) != 6*usd || e.jobCommand(job) != cmdKill {
		t.Errorf("used %d, command %q", e.used(job), e.jobCommand(job))
	}
	if _, err := e.db.CloseReservation(ctx, job, a, BudgetSettle, 7*usd); !errors.Is(err, ErrReservationConflict) {
		t.Errorf("second actual: %v", err)
	}
}

// A reservation locked by another transaction is skipped, so sweeper replicas do not wait on each other.
func TestRealPostgresBudgetSweepSkipsLocked(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	a := e.reserve(job, lease, usd)
	e.exec(`UPDATE runtime_leases SET ended_at = now() - interval '6 minutes' WHERE job_id = $1`, job)
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM runtime_budget_reservations WHERE reservation_id = $1::uuid FOR UPDATE`, a); err != nil {
		t.Fatal(err)
	}
	sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := e.db.SweepLeases(sctx); err != nil {
		t.Fatalf("sweep waited on a locked reservation: %v", err)
	}
}

func TestRealPostgresBudgetReserveIdempotent(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	id := resID()
	for range 2 {
		if _, err := e.db.Reserve(ctx, job, lease, id, usd); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.used(job); got != usd {
		t.Errorf("retried reserve charged twice: %d", got)
	}
	if _, err := e.db.Reserve(ctx, job, lease, id, 2*usd); !errors.Is(err, ErrReservationConflict) {
		t.Errorf("same ID, other amount: %v", err)
	}
}

func TestRealPostgresBudgetCloseOnce(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	a, b := e.reserve(job, lease, usd), e.reserve(job, lease, usd)
	for range 2 {
		if _, err := e.db.CloseReservation(ctx, job, a, BudgetSettle, usd/2); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.CloseReservation(ctx, job, a, BudgetSettle, 1); !errors.Is(err, ErrReservationConflict) {
		t.Errorf("second settle with another cost: %v", err)
	}
	if _, err := e.db.CloseReservation(ctx, job, a, BudgetRelease, 0); !errors.Is(err, ErrReservationConflict) {
		t.Errorf("release after settle: %v", err)
	}
	if _, err := e.db.CloseReservation(ctx, job, b, BudgetRelease, 0); err != nil {
		t.Fatal(err)
	}
	if got := e.used(job); got != usd/2 {
		t.Errorf("used %d, want settled 0.5 + released 0 USD", got)
	}
	if _, err := e.db.CloseReservation(ctx, job, resID(), BudgetSettle, 0); !isNotFound(err) {
		t.Errorf("unknown reservation: %v", err)
	}
	other, _ := e.leased()
	if _, err := e.db.CloseReservation(ctx, other, b, BudgetRelease, 0); !isNotFound(err) {
		t.Errorf("reservation closed through another job: %v", err)
	}
}

// The spend has happened, so settle and release work after the lease ends; reserve does not.
func TestRealPostgresBudgetCloseAfterLeaseEnd(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	a, b := e.reserve(job, lease, usd), e.reserve(job, lease, usd)
	e.exec(`UPDATE runtime_leases SET ended_at = now() WHERE job_id = $1`, job)
	if _, err := e.db.CloseReservation(ctx, job, a, BudgetSettle, usd/4); err != nil {
		t.Errorf("settle after lease end: %v", err)
	}
	if _, err := e.db.CloseReservation(ctx, job, b, BudgetRelease, 0); err != nil {
		t.Errorf("release after lease end: %v", err)
	}
	if _, err := e.db.Reserve(ctx, job, lease, resID(), 1); !isNotFound(err) {
		t.Errorf("reserve on an ended lease: %v", err)
	}
}

// An overrun is recorded in full; past the cap it kills the job, and the settle still succeeds.
func TestRealPostgresBudgetOverrunPastCapKills(t *testing.T) {
	e := newJobEnv(t)
	job, lease := e.leased()
	a, b := e.reserve(job, lease, usd), e.reserve(job, lease, usd)
	used, err := e.db.CloseReservation(context.Background(), job, a, BudgetSettle, 6*usd)
	if err != nil || used != 7*usd || e.used(job) != 7*usd {
		t.Fatalf("overrun settle: used %d, %v", used, err)
	}
	if e.jobCommand(job) != cmdKill {
		t.Error("overrun past the cap did not kill the job")
	}
	// Still past the cap after the next settle, but the job is already killed: no second audit row.
	if _, err := e.db.CloseReservation(context.Background(), job, b, BudgetSettle, usd); err != nil {
		t.Fatal(err)
	}
	if n := slices.Index(e.audit(job), "job_kill"); n < 0 || slices.Contains(e.audit(job)[n+1:], "job_kill") {
		t.Errorf("want exactly one job_kill: %v", e.audit(job))
	}
}

// Retries share the cap, and the spend survives a new connection pool (a restart of fleet-control).
func TestRealPostgresBudgetSharedAcrossAttemptsAndRestart(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	e.reserve(job, lease, 4*usd)
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second' WHERE job_id = $1`, job)
	if _, err := e.db.Reserve(ctx, job, lease, resID(), usd); !isNotFound(err) {
		t.Fatalf("reservation on an expired lease: %v", err)
	}
	c, l2 := e.claim(tok(1000 + int(job)))
	if c != http.StatusOK || l2.JobID != job {
		t.Fatalf("retry claim: %d %+v", c, l2)
	}
	db2, err := OpenDB(ctx, os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if _, err := db2.Reserve(ctx, job, l2.LeaseID, resID(), 2*usd); !errors.Is(err, ErrJobBudgetExceeded) {
		t.Errorf("second attempt did not share the first attempt's spend: %v", err)
	}
}

func TestRealPostgresBudgetForeignLeaseAndUnknownJobSameAnswer(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, _ := e.leased()
	_, other := e.leased()
	if _, err := e.db.Reserve(ctx, job, other, resID(), 1); !isNotFound(err) {
		t.Errorf("another job's lease: %v", err)
	}
	if _, err := e.db.Reserve(ctx, 999999, other, resID(), 1); !isNotFound(err) {
		t.Errorf("unknown job: %v", err)
	}
}

// The sweeper settles reservations left open past the grace at the full hold, with an audit row, and
// leaves those inside the grace to the proxy.
func TestRealPostgresBudgetSweepSettlesAbandoned(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	a := e.reserve(job, lease, usd)
	e.exec(`UPDATE runtime_leases SET ended_at = now() - interval '1 minute' WHERE job_id = $1`, job)
	if _, err := e.db.SweepLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(e.audit(job), "budget_settled_at_lease_end") {
		t.Fatal("swept inside the grace")
	}
	if _, err := e.db.CloseReservation(ctx, job, a, BudgetRelease, 0); err != nil {
		t.Fatal(err)
	}
	b := resID()
	e.exec(`UPDATE runtime_leases SET ended_at = NULL WHERE job_id = $1`, job)
	if _, err := e.db.Reserve(ctx, job, lease, b, 2*usd); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE runtime_leases SET ended_at = now() - interval '6 minutes' WHERE job_id = $1`, job)
	if _, err := e.db.SweepLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if e.used(job) != 2*usd || !slices.Contains(e.audit(job), "budget_settled_at_lease_end") {
		t.Errorf("abandoned reservation not settled at the hold: used %d, audit %v", e.used(job), e.audit(job))
	}
}

func budgetHandler(t *testing.T, e *jobEnv) http.Handler {
	t.Helper()
	a := testAuthz(t)
	if err := a.WithRuntimeGateway(runtimeGatewayID, "dev-gcp"); err != nil {
		t.Fatal(err)
	}
	s := newServer()
	s.leaseLookup = true
	s.store.Store(&storeBox{e.db})
	return s.routes(a, "", nil, nil)
}

func TestRealPostgresBudgetHTTP(t *testing.T) {
	e := newJobEnv(t)
	h := budgetHandler(t, e)
	job, lease := e.leased()
	path := fmt.Sprintf("/internal/v1/runtime/leases/%d/budget", job)
	body := func(op, lease, id string, amount int64) string {
		return fmt.Sprintf(`{"op":%q,"lease_id":%q,"reservation_id":%q,"amount_micro_usd":%d}`, op, lease, id, amount)
	}
	id := resID()
	if w := do(t, h, http.MethodPost, path, gatewayID, body("reserve", lease, id, usd)); w.Code != http.StatusForbidden {
		t.Errorf("gateway on the budget route: %d, want 403", w.Code)
	}
	if w := do(t, h, http.MethodPost, path, runtimeGatewayID, body("reserve", lease, id, usd)); w.Code != 200 || w.Body.String() != "{\"used_micro_usd\":1000000,\"cap_micro_usd\":5000000}\n" {
		t.Fatalf("reserve: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, http.MethodPost, path, runtimeGatewayID, body("settle", "", id, usd/2)); w.Code != 200 {
		t.Fatalf("settle: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, http.MethodPost, path, runtimeGatewayID, body("settle", "", id, usd)); w.Code != http.StatusConflict {
		t.Errorf("settle again with another cost: %d", w.Code)
	}
	if w := do(t, h, http.MethodPost, path, runtimeGatewayID, body("keep", "", id, 0)); w.Code != http.StatusBadRequest {
		t.Errorf("keep is not an operation: %d", w.Code)
	}
	_, other := e.leased()
	foreign := do(t, h, http.MethodPost, path, runtimeGatewayID, body("reserve", other, resID(), 1))
	unknown := do(t, h, http.MethodPost, "/internal/v1/runtime/leases/999999/budget", runtimeGatewayID, body("reserve", lease, resID(), 1))
	if foreign.Code != 404 || unknown.Code != 404 || foreign.Body.String() != unknown.Body.String() {
		t.Errorf("foreign lease %d %q, unknown job %d %q: want the same 404", foreign.Code, foreign.Body, unknown.Code, unknown.Body)
	}
	if w := do(t, h, http.MethodPost, path, runtimeGatewayID, body("reserve", lease, resID(), 5*usd)); w.Code != http.StatusForbidden || w.Body.String() != `{"code":"budget_exceeded"}` {
		t.Errorf("over the cap: %d %s", w.Code, w.Body)
	}
}

// The cycle the lock order prevents: a sweeper holding an abandoned reservation waits for the kill-switch
// lock, SetKillSwitch (here a transaction holding the lock exclusively) waits for the job, and a late settle
// holds the job and waits for the reservation. With the order kept, nothing waits in a cycle and all finish.
func TestRealPostgresBudgetLockOrder(t *testing.T) {
	e := newJobEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	job, lease := e.leased()
	r := e.reserve(job, lease, usd)
	e.exec(`UPDATE runtime_leases SET ended_at = now() - interval '6 minutes' WHERE job_id = $1`, job)
	ks, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ks.Rollback(context.Background()) }()
	if _, err := ks.Exec(ctx, `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
		t.Fatal(err)
	}
	waiting := func(n int) {
		t.Helper()
		for ctx.Err() == nil {
			var got int
			if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock'`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got >= n {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("fewer than %d transactions ever waited", n)
	}
	errs := make(chan error, 2)
	go func() { _, err := e.db.SweepLeases(ctx); errs <- err }()
	waiting(1)
	go func() { _, err := e.db.CloseReservation(ctx, job, r, BudgetSettle, usd/2); errs <- err }()
	waiting(2)
	// SetKillSwitch's next step: lock the job. Out of order, the late settle holds it and this closes the cycle.
	if _, err := ks.Exec(ctx, `SELECT 1 FROM runtime_jobs WHERE id = $1 FOR UPDATE`, job); err != nil {
		t.Fatalf("kill switch could not lock the job: %v", err)
	}
	if err := ks.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Errorf("lock cycle: %v", err)
		}
	}
	if e.used(job) != usd/2 {
		t.Errorf("used %d, want the late actual", e.used(job))
	}
}

// W4 (#3760): revoking the profile or the RuntimeBinding mid-lease ends the lease for Reserve, the same 404.
func TestRealPostgresReserveRefusedAfterProfileOrBindingRevoked(t *testing.T) {
	for name, revoke := range map[string]string{
		"profile": `UPDATE agent_profile_resources SET revoked = true`,
		"binding": `UPDATE runtime_bindings SET state = 'revoked'`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newJobEnv(t)
			job, lease := e.leased()
			e.reserve(job, lease, usd)
			e.exec(revoke)
			if _, err := e.db.Reserve(context.Background(), job, lease, resID(), usd); !isNotFound(err) {
				t.Errorf("reserve after %s revoked: %v", name, err)
			}
		})
	}
}

// W4 (#3760): Reserve uses ActiveLease's predicate, so a revoked WorkloadBinding or a principal change ends an app job's lease too.
func TestRealPostgresReserveRefusedAfterWorkloadBindingOrPrincipal(t *testing.T) {
	for name, change := range map[string]string{
		"workload binding": `UPDATE workload_binding_resources SET revoked = true`,
		"principal":        `UPDATE runtime_jobs SET principal = 'Delegated'`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newJobEnv(t)
			e.autonomousStudio()
			job, lease := e.leasedApp()
			e.reserve(job, lease, usd)
			e.exec(change)
			if _, err := e.db.Reserve(context.Background(), job, lease, resID(), usd); !isNotFound(err) {
				t.Errorf("reserve after %s: %v", name, err)
			}
		})
	}
}
