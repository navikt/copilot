package api

import (
	"net/http"
	"testing"
	"time"
)

// Klarkriterium 6, guard: the lease handed out at claim ends at the run's deadline, not at the
// lease TTL. Red when the claim drops LEAST(…, r.deadline).
func TestRealPostgresRunClaimLeaseCappedAtDeadline(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", 30*time.Second)
	l := e.claimed(tok(1))
	if l.RunUID != run {
		t.Fatalf("claimed %s, want %s", l.RunUID, run)
	}
	if l.LeaseExpiresAt.After(l.Deadline) || l.LeaseTTLSeconds > 30 {
		t.Errorf("lease at claim runs past the deadline: expires %s, deadline %s, ttl %d s", l.LeaseExpiresAt, l.Deadline, l.LeaseTTLSeconds)
	}
}

// Klarkriterium 6: a queued run past its deadline is never leased. Claim sweeps first and its query
// checks the deadline again; the second check only matters in the window between the two, so this is
// red only when both go.
func TestRealPostgresRunPastDeadlineNotClaimed(t *testing.T) {
	e := newRunEnv(t)
	_, run := e.queueRun("team-a", "s1", -time.Second)
	if code, _ := e.claim(tok(1)); code != http.StatusNoContent {
		t.Errorf("claim of a run past its deadline = %d, want 204", code)
	}
	if n := e.scalar(`SELECT count(*)::text FROM run_leases WHERE run_uid = $1`, run); n != "0" {
		t.Errorf("run past its deadline got %s leases", n)
	}
}

// Klarkriterium 6, guard: past the deadline the pair is no longer live for the proxy either, even
// while the lease itself has time left. Red when liveLeaseFrom drops `ru.deadline > clock_timestamp()`.
func TestRealPostgresBudgetRefusedPastDeadline(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	e.exec(`UPDATE agent_runs SET deadline = now() - interval '1 second' WHERE uid = $1`, run)
	if code, _ := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 100_000); code != http.StatusGone {
		t.Errorf("reserve past the deadline = %d, want 410", code)
	}
}
