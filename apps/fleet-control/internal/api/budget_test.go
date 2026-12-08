package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"testing"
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

func TestRealPostgresBudgetCapKillsJob(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	for range 5 {
		if _, err := e.db.Reserve(ctx, job, lease, resID(), usd); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.Reserve(ctx, job, lease, resID(), 1); !errors.Is(err, ErrJobBudgetExceeded) {
		t.Fatalf("over the cap: %v", err)
	}
	if got := e.used(job); got != 5*usd {
		t.Errorf("used %d", got)
	}
	var cmd string
	if err := e.db.pool.QueryRow(ctx, `SELECT command FROM runtime_jobs WHERE id = $1`, job).Scan(&cmd); err != nil || cmd != cmdKill {
		t.Errorf("job not killed over the cap: %q %v", cmd, err)
	}
	// Killed: no further reservation, even a small one after a release.
	if _, err := e.db.Reserve(ctx, job, lease, resID(), 1); err == nil {
		t.Error("reservation on a killed job")
	}
}

// Ten callers race for a 5 USD cap with 1 USD each: the job row lock lets exactly five through.
func TestRealPostgresBudgetConcurrentReservesHoldCap(t *testing.T) {
	e := newJobEnv(t)
	job, lease := e.leased()
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	start := make(chan struct{})
	for range 10 {
		wg.Go(func() {
			<-start
			if _, err := e.db.Reserve(context.Background(), job, lease, resID(), usd); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		})
	}
	close(start)
	wg.Wait()
	if ok != 5 || e.used(job) != 5*usd {
		t.Fatalf("admitted %d, used %d", ok, e.used(job))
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
	a, b, c := resID(), resID(), resID()
	for _, id := range []string{a, b, c} {
		if _, err := e.db.Reserve(ctx, job, lease, id, usd); err != nil {
			t.Fatal(err)
		}
	}
	// Overrun counts in full; a repeated settle does not count twice.
	for range 2 {
		if err := e.db.CloseReservation(ctx, a, BudgetSettled, 2*usd); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.db.CloseReservation(ctx, a, BudgetSettled, 1); !errors.Is(err, ErrReservationConflict) {
		t.Errorf("second settle with another cost: %v", err)
	}
	if err := e.db.CloseReservation(ctx, a, BudgetReleased, 0); !errors.Is(err, ErrReservationConflict) {
		t.Errorf("release after settle: %v", err)
	}
	if err := e.db.CloseReservation(ctx, b, BudgetReleased, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.db.CloseReservation(ctx, c, BudgetKept, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.db.CloseReservation(ctx, c, BudgetReleased, 0); !errors.Is(err, ErrReservationConflict) {
		t.Errorf("release after keep refunded a kept hold: %v", err)
	}
	if got := e.used(job); got != 3*usd {
		t.Errorf("used %d, want settled 2 + released 0 + kept 1 USD", got)
	}
	if err := e.db.CloseReservation(ctx, resID(), BudgetKept, 0); !errors.Is(err, ErrUnknownReservation) {
		t.Errorf("unknown reservation: %v", err)
	}
}

// Retries share the cap, and the spend survives a new connection pool (a restart of fleet-control).
func TestRealPostgresBudgetSharedAcrossAttemptsAndRestart(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	job, lease := e.leased()
	if _, err := e.db.Reserve(ctx, job, lease, resID(), 4*usd); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second' WHERE job_id = $1`, job)
	if _, err := e.db.Reserve(ctx, job, lease, resID(), usd); err == nil {
		t.Fatal("reservation on an expired lease")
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

func TestRealPostgresBudgetForeignLeaseRefused(t *testing.T) {
	e := newJobEnv(t)
	job, _ := e.leased()
	_, other := e.leased()
	if _, err := e.db.Reserve(context.Background(), job, other, resID(), 1); err == nil {
		t.Error("reservation with another job's lease")
	}
}
