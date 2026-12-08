//go:build lane3812legacy

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func (e *jobEnv) deadline(job int64) time.Time {
	e.t.Helper()
	var d time.Time
	if err := e.db.pool.QueryRow(context.Background(), `SELECT deadline_at FROM runtime_jobs WHERE id = $1`, job).Scan(&d); err != nil {
		e.t.Fatal(err)
	}
	return d
}

func TestRealPostgresContinueNeverPassesDeadline(t *testing.T) {
	e := newJobEnv(t)
	job := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	if d := e.deadline(job); time.Until(d) < 59*time.Minute {
		t.Fatalf("deadline from first claim: %v", d)
	}
	e.exec(`UPDATE runtime_jobs SET deadline_at = now() + interval '5 seconds' WHERE id = $1`, job)
	c, hb := e.heartbeatResp(l.LeaseID)
	if c != 200 || hb.Command != cmdContinue {
		t.Fatalf("heartbeat: %d %+v", c, hb)
	}
	if hb.LeaseExpiresAt.After(e.deadline(job)) || hb.LeaseTTLSeconds > 5 {
		t.Errorf("continue extended the lease past the deadline: %+v", hb)
	}
}

func TestRealPostgresRetryKeepsDeadline(t *testing.T) {
	e := newJobEnv(t)
	job := e.createJob(`{"kind":"review","max_attempts":3}`)
	e.claim(tok(1))
	first := e.deadline(job)
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second' WHERE job_id = $1`, job)
	if c, l := e.claim(tok(2)); c != 200 || l.Attempt != 2 {
		t.Fatalf("retry claim: %d %+v", c, l)
	}
	if got := e.deadline(job); !got.Equal(first) {
		t.Errorf("retry reset the deadline: %v, was %v", got, first)
	}
	// Deadline passes while leased: the expired lease fails the job, it does not requeue.
	e.exec(`UPDATE runtime_jobs SET deadline_at = now() - interval '1 second' WHERE id = $1`, job)
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second' WHERE job_id = $1 AND ended_at IS NULL`, job)
	if c, _ := e.claim(tok(3)); c != 204 {
		t.Errorf("claim after deadline: %d", c)
	}
	var st, code string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT state, result->>'code' FROM runtime_jobs WHERE id = $1`, job).Scan(&st, &code); err != nil {
		t.Fatal(err)
	}
	if st != "failed" || code != reasonMaxRuntime {
		t.Errorf("after deadline: %s %s", st, code)
	}
	// The expiry itself fails the job; it is never requeued first.
	if got := fmt.Sprint(e.audit(job)); got != "[job_created job_claimed lease_expired job_claimed lease_expired]" {
		t.Errorf("audit: %s", got)
	}
}

func TestRealPostgresOverdueQueuedJobFails(t *testing.T) {
	e := newJobEnv(t)
	job := e.createJob(`{"kind":"review"}`)
	e.exec(`UPDATE runtime_jobs SET attempts = 1, deadline_at = now() - interval '1 second' WHERE id = $1`, job)
	if c, _ := e.claim(tok(1)); c != 204 {
		t.Errorf("claimed a job past its deadline: %d", c)
	}
	if st, _ := e.state(job); st != "failed" {
		t.Errorf("overdue queued job: %s", st)
	}
	wantStopped(t, e.db, job, "Failed", stopDeadline, "System", "")
}

func TestRealPostgresHeartbeatAndFinishAfterDeadlineRefused(t *testing.T) {
	e := newJobEnv(t)
	job := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	// The lease row is still valid; only the job's deadline has passed.
	e.exec(`UPDATE runtime_jobs SET deadline_at = now() - interval '1 second' WHERE id = $1`, job)
	if c, _ := e.heartbeat(l.LeaseID); c != http.StatusGone {
		t.Errorf("heartbeat after deadline: %d", c)
	}
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, `{"lease_id":"`+l.LeaseID+`","code":"ok"}`); rec.Code != http.StatusGone {
		t.Errorf("complete after deadline: %d", rec.Code)
	}
}

func TestRealPostgresLeaseReadsAfterDeadlineRefused(t *testing.T) {
	e, l, token := claimedLeaseForLookup(t)
	e.exec(`UPDATE runtime_jobs SET deadline_at = now() - interval '1 second' WHERE id = $1`, l.JobID)
	if r := lookupLease(t, e.h, l.JobID, runtimeGatewayID); r.Code != http.StatusNotFound {
		t.Errorf("gateway lease lookup after deadline: %d", r.Code)
	}
	if c, _ := e.claim(token); c != http.StatusGone {
		t.Errorf("same-token claim after deadline: %d", c)
	}
}

// A job claimed by an older replica during rollout has no stored deadline;
// its effective deadline is its first lease plus the max runtime.
func TestRealPostgresMissingDeadlinePastLimit(t *testing.T) {
	e, l, token := claimedLeaseForLookup(t)
	e.exec(`UPDATE runtime_jobs SET deadline_at = NULL WHERE id = $1`, l.JobID)
	e.exec(`UPDATE runtime_leases SET created_at = now() - interval '2 hours', expires_at = now() + interval '10 minutes' WHERE job_id = $1`, l.JobID)
	if r := lookupLease(t, e.h, l.JobID, runtimeGatewayID); r.Code != http.StatusNotFound {
		t.Errorf("gateway lookup: %d", r.Code)
	}
	if c, _ := e.claim(token); c != http.StatusGone {
		t.Errorf("same-token claim: %d", c)
	}
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, `{"lease_id":"`+l.LeaseID+`","code":"ok"}`); rec.Code != http.StatusGone {
		t.Errorf("complete: %d", rec.Code)
	}
	if n, err := e.db.SweepLeases(context.Background()); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if st, _ := e.state(l.JobID); st != "failed" {
		t.Errorf("after sweep: %s", st)
	}
	// The expiry itself fails it; it is not requeued and then failed.
	if got := e.audit(l.JobID); got[len(got)-1] != "lease_expired" {
		t.Errorf("audit: %v", got)
	}
}

func TestRealPostgresRequeueWithoutDeadlineKeepsFirstLease(t *testing.T) {
	e := newJobEnv(t)
	job := e.createJob(`{"kind":"review","max_attempts":3}`)
	e.claim(tok(1))
	e.exec(`UPDATE runtime_jobs SET deadline_at = NULL WHERE id = $1`, job)
	e.exec(`UPDATE runtime_leases SET created_at = now() - interval '30 minutes', expires_at = now() - interval '1 second' WHERE job_id = $1`, job)
	if c, l := e.claim(tok(2)); c != 200 || l.Attempt != 2 {
		t.Fatalf("retry claim: %d %+v", c, l)
	}
	if left := time.Until(e.deadline(job)); left < 29*time.Minute || left > 31*time.Minute {
		t.Errorf("retry got a fresh budget: %v left", left)
	}
}

func TestRealPostgresSweepEndsLeaseAtDeadline(t *testing.T) {
	e := newJobEnv(t)
	job := e.createJob(`{"kind":"review"}`)
	e.claim(tok(1))
	// The lease row outlives the deadline, as an older replica's heartbeat could leave it.
	e.exec(`UPDATE runtime_leases SET expires_at = now() + interval '10 minutes' WHERE job_id = $1`, job)
	e.exec(`UPDATE runtime_jobs SET deadline_at = now() - interval '1 second' WHERE id = $1`, job)
	if n, err := e.db.SweepLeases(context.Background()); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if st, _ := e.state(job); st != "failed" {
		t.Errorf("after sweep: %s", st)
	}
	wantStopped(t, e.db, job, "Failed", stopDeadline, "System", "")
}

func TestRealPostgresLeaseReadsCappedAtDeadline(t *testing.T) {
	e, l, token := claimedLeaseForLookup(t)
	e.exec(`UPDATE runtime_leases SET expires_at = now() + interval '10 minutes' WHERE job_id = $1`, l.JobID)
	e.exec(`UPDATE runtime_jobs SET deadline_at = now() + interval '5 seconds' WHERE id = $1`, l.JobID)
	r := lookupLease(t, e.h, l.JobID, runtimeGatewayID)
	var got ActiveLease
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &got) != nil || got.LeaseTTLSeconds > 5 || time.Until(got.LeaseExpiresAt) > 6*time.Second {
		t.Errorf("gateway lookup not capped: %d %+v", r.Code, got)
	}
	if c, again := e.claim(token); c != 200 || again.LeaseTTLSeconds > 5 || time.Until(again.LeaseExpiresAt) > 6*time.Second {
		t.Errorf("same-token claim not capped: %d %+v", c, again)
	}
}

func TestRealPostgresKillWinsOverDeadline(t *testing.T) {
	e := newJobEnv(t)
	job := e.createJob(`{"kind":"review"}`)
	e.claim(tok(1))
	e.exec(`UPDATE runtime_jobs SET command = 'kill', deadline_at = now() - interval '1 second' WHERE id = $1`, job)
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second' WHERE job_id = $1`, job)
	e.claim(tok(2))
	var st string
	var code *string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT state, result->>'code' FROM runtime_jobs WHERE id = $1`, job).Scan(&st, &code); err != nil {
		t.Fatal(err)
	}
	if st != "killed" || code != nil {
		t.Errorf("kill past deadline: %s %v", st, code)
	}
}

func TestRealPostgresHeartbeatCapsAtFirstLeaseDeadline(t *testing.T) {
	e := newJobEnv(t)
	job := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	e.exec(`UPDATE runtime_jobs SET deadline_at = NULL WHERE id = $1`, job)
	e.exec(`UPDATE runtime_leases SET created_at = now() - interval '1 hour' + interval '5 seconds' WHERE job_id = $1`, job)
	if c, hb := e.heartbeatResp(l.LeaseID); c != 200 || hb.LeaseTTLSeconds > 5 {
		t.Errorf("heartbeat past the first-lease deadline: %d %+v", c, hb)
	}
}

func TestRealPostgresNeverClaimedJobGetsFullDeadline(t *testing.T) {
	e := newJobEnv(t)
	job := e.createJob(`{"kind":"review"}`)
	if c, _ := e.claim(tok(1)); c != 200 {
		t.Fatalf("never-claimed job not claimable: %d", c)
	}
	if left := time.Until(e.deadline(job)); left < 59*time.Minute || left > 61*time.Minute {
		t.Errorf("first claim deadline: %v left", left)
	}
}
