//go:build lane3812legacy

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/multitracer"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/navikt/copilot/fleet-control/internal/metrics"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

// from jobs_test.go
func TestRealPostgresHeartbeatAfterGenerationReplaced(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	e.replaceGen1()
	if code, cmd := e.heartbeat(l.LeaseID); code != 200 || cmd != cmdCancel {
		t.Fatalf("heartbeat on a replaced generation: %d %s", code, cmd)
	}
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/fail", runtimeID, `{"lease_id":"`+l.LeaseID+`","code":"cancelled"}`); rec.Code != 204 {
		t.Fatalf("fail: %d %s", rec.Code, rec.Body)
	}
	wantStopped(t, e.db, l.JobID, "Failed", stopProfileNotLive, "System", "")
}

// from jobs_test.go
func TestRealPostgresIdempotentClaim(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	younger := e.createJob(`{"kind":"review"}`)
	ctx := t.Context()
	// Pause the older job's claim after it locks the job but before it writes a lease.
	if _, err := e.db.pool.Exec(ctx, `CREATE FUNCTION pause_oldest_claim() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.job_id = (SELECT min(id) FROM runtime_jobs) THEN
				PERFORM pg_advisory_xact_lock(2776);
			END IF;
			RETURN NEW;
		END;
		$$;
		CREATE TRIGGER pause_oldest_claim BEFORE INSERT ON runtime_leases
		FOR EACH ROW EXECUTE FUNCTION pause_oldest_claim()`); err != nil {
		t.Fatal(err)
	}
	gate, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	defer func() {
		_ = gate.Rollback(ctx)
		wg.Wait()
	}()
	if _, err := gate.Exec(ctx, `SELECT pg_advisory_xact_lock(2776)`); err != nil {
		t.Fatal(err)
	}
	type claimResult struct {
		done  chan struct{}
		code  int
		lease Lease
	}
	startClaim := func() *claimResult {
		result := &claimResult{done: make(chan struct{})}
		wg.Go(func() {
			defer close(result.done)
			result.code, result.lease = e.claim(tok(1))
		})
		return result
	}
	a := startClaim()
	firstPID := waitForBlockedBackend(t, e.db, gate.Conn().PgConn().PID(), a.done)
	if firstPID == 0 {
		t.Fatalf("first claim did not reach lease insertion: HTTP %d", a.code)
	}
	b := startClaim()
	if waitForBlockedBackend(t, e.db, firstPID, b.done) == 0 {
		t.Fatalf("second claim bypassed the first: HTTP %d, job %d", b.code, b.lease.JobID)
	}
	if err := gate.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if a.code != http.StatusOK || b.code != http.StatusOK {
		t.Fatalf("both claims must return HTTP 200: got %d and %d", a.code, b.code)
	}
	first := a.lease
	if b.lease.LeaseID != first.LeaseID || b.lease.JobID != first.JobID {
		t.Errorf("same-token claims returned different leases or jobs")
	}
	if first.JobID != id || first.LeaseID == "" || time.Until(first.LeaseExpiresAt) < 50*time.Second {
		t.Errorf("lease: %+v", first)
	}
	// The second job is still there for another token.
	if c, l := e.claim(tok(2)); c != 200 || l.JobID != younger {
		t.Errorf("second claim: %d %+v", c, l)
	}
	// A finished lease is not handed out again under its token.
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, `{"lease_id":"`+first.LeaseID+`","code":"ok"}`); rec.Code != 204 {
		t.Fatalf("complete: %d %s", rec.Code, rec.Body)
	}
	if c, _ := e.claim(tok(1)); c != http.StatusGone {
		t.Errorf("claim on finished token: %d", c)
	}
	if st, _ := e.state(id); st != "succeeded" {
		t.Errorf("state %s", st)
	}
	if got := fmt.Sprint(e.audit(id)); got != "[job_created job_claimed job_succeeded]" {
		t.Errorf("audit: %s", got)
	}
}

// from jobs_test.go
func TestRealPostgresLeaseExpiry(t *testing.T) {
	e := newJobEnv(t)
	requeue := e.createJob(`{"kind":"review","max_attempts":2}`)
	fail := e.createJob(`{"kind":"review","on_expiry":"fail"}`)
	expire := func(job int64) {
		if _, err := e.db.pool.Exec(context.Background(), `UPDATE runtime_leases SET expires_at = now() - interval '1 second' WHERE job_id = $1 AND ended_at IS NULL`, job); err != nil {
			t.Fatal(err)
		}
	}
	_, l1 := e.claim(tok(1))
	_, l2 := e.claim(tok(2))
	if l1.JobID != requeue || l2.JobID != fail {
		t.Fatalf("claim order: %d %d", l1.JobID, l2.JobID)
	}
	expire(requeue)
	expire(fail)
	if c, _ := e.heartbeat(l1.LeaseID); c != http.StatusGone {
		t.Errorf("heartbeat on expired lease: %d", c)
	}
	// The next claim sweeps: requeue comes back as attempt 2, fail fails.
	c, l3 := e.claim(tok(3))
	if c != 200 || l3.JobID != requeue || l3.Attempt != 2 {
		t.Fatalf("requeued claim: %d %+v", c, l3)
	}
	if st, _ := e.state(fail); st != "failed" {
		t.Errorf("on_expiry fail: %s", st)
	}
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, `{"lease_id":"`+l1.LeaseID+`","code":"ok"}`); rec.Code != http.StatusGone {
		t.Errorf("complete on expired lease: %d", rec.Code)
	}
	// Out of attempts: the job fails instead of returning.
	expire(requeue)
	if c, _ := e.claim(tok(4)); c != 204 {
		t.Errorf("claim after last attempt: %d", c)
	}
	if st, n := e.state(requeue); st != "failed" || n != 2 {
		t.Errorf("after max attempts: %s %d", st, n)
	}
	if got := fmt.Sprint(e.audit(requeue)); got != "[job_created job_claimed lease_expired job_claimed lease_expired]" {
		t.Errorf("audit: %s", got)
	}
}

// from jobs_test.go
func TestRealPostgresKillSwitches(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	queued := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	if c := e.sw("A111111", "team:team-a", true, "incident"); c != 204 {
		t.Fatalf("team switch: %d", c)
	}
	if st, _ := e.state(queued); st != "cancelled" {
		t.Errorf("queued job after team switch: %s, want cancelled", st)
	}
	if got := fmt.Sprint(e.audit(queued)); got != "[job_created job_cancel]" {
		t.Errorf("queued job audit: %s", got)
	}
	wantStopped(t, e.db, queued, "Failed", stopKillSwitch, "System", "incident")
	if c, cmd := e.heartbeat(l.LeaseID); c != 200 || cmd != cmdKill {
		t.Errorf("team switch delivery: %d %s", c, cmd)
	}
	if c, _ := e.claim(tok(2)); c != 204 {
		t.Errorf("claim while team switch on: %d", c)
	}
	if c := e.sw("A111111", "team:team-a", false, ""); c != 204 {
		t.Fatalf("team switch off: %d", c)
	}
	if c, _ := e.claim(tok(3)); c != 204 {
		t.Fatalf("cancelled job resumed after switch off: %d", c)
	}
	after := e.createJob(`{"kind":"review"}`)
	c, l2 := e.claim(tok(4))
	if c != 200 || l2.JobID != after {
		t.Fatalf("claim fresh job after switch off: %d %+v", c, l2)
	}
	if c := e.sw("B111111", "global", true, "incident"); c != 204 {
		t.Fatalf("global switch: %d", c)
	}
	if c, cmd := e.heartbeat(l2.LeaseID); c != 200 || cmd != cmdKill {
		t.Errorf("global switch delivery: %d %s", c, cmd)
	}
	var n int
	_ = e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE action = 'kill_switch'`).Scan(&n)
	if n != 3 {
		t.Errorf("kill switch audit rows: %d", n)
	}
	if st, _ := e.state(id); st != "killed" {
		t.Errorf("state %s", st)
	}
	if st, _ := e.state(after); st != "killed" {
		t.Errorf("after state %s", st)
	}
	wantStopped(t, e.db, id, "Killed", stopKillSwitch, "System", "incident")
}

// from jobs_test.go
// A runtime claims only jobs of the teams it serves (#2854).
func TestRealPostgresClaimOnlyServedTeams(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`) // team-a
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/claim", secondRuntimeID, `{"claim_token":"`+tok(1)+`"}`); rec.Code != 204 {
		t.Fatalf("team-b runtime claimed a team-a job: %d %s", rec.Code, rec.Body)
	}
	if c, l := e.claim(tok(2)); c != 200 || l.JobID != id {
		t.Fatalf("team-a runtime: %d %+v", c, l)
	}
}

// from jobs_test.go
func TestRuntimeContractAwaitingInputNotClaimable(t *testing.T) {
	e := newJobEnv(t)
	var ready int64
	if !t.Run("claim filter", func(t *testing.T) {
		e := jobEnv{t: t, db: e.db, h: e.h}
		awaiting := e.createJob(`{"kind":"review"}`)
		// The current schema has no AwaitingInput state; admit it only here to exercise the claim filter.
		e.exec(`ALTER TABLE runtime_jobs DROP CONSTRAINT runtime_jobs_state_check`)
		t.Cleanup(func() {
			e.exec(`DELETE FROM runtime_leases WHERE job_id = $1`, awaiting)
			e.exec(`DELETE FROM runtime_jobs WHERE id = $1`, awaiting)
			e.exec(`ALTER TABLE runtime_jobs ADD CONSTRAINT runtime_jobs_state_check
				CHECK (state IN ('queued', 'leased', 'succeeded', 'failed', 'cancelled', 'killed'))`)
		})
		e.exec(`UPDATE runtime_jobs SET state = 'awaiting_input' WHERE id = $1`, awaiting)
		ready = e.createJob(`{"kind":"review"}`)
		if code, lease := e.claim(tok(1)); code != http.StatusOK || lease.JobID != ready {
			t.Fatalf("claim: got %d job %d, want 200 queued job %d", code, lease.JobID, ready)
		}
		if code, _ := e.claim(tok(2)); code != http.StatusNoContent {
			t.Fatalf("claim with only AwaitingInput available: got %d, want 204", code)
		}
	}) {
		return
	}

	ctx := t.Context()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `UPDATE runtime_jobs SET state = 'awaiting_input' WHERE id = $1`, ready)
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "23514" || pgErr.ConstraintName != "runtime_jobs_state_check" {
		t.Fatalf("update after cleanup: got %v, want runtime_jobs_state_check violation", err)
	}
}

// from principal_test.go
// F155: an Autonomous app spends at most 25 USD over 24 hours across its jobs; a person's job is not counted.
func TestBudget_AutonomousAppDailyCap(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	person, personLease := e.leased() // Delegated on its own profile: not the app's daily cap
	liveProfile(t, e.db, "team-a", "own", "", "Read")
	e.exec(`UPDATE runtime_jobs SET submitted_spec = '{"agentProfile":{"namespace":"team-a","name":"own"}}' WHERE id = $1`, person)
	e.autonomousStudio()
	var jobs []int64
	var leases []string
	for range 6 {
		j, l := e.leasedApp()
		jobs, leases = append(jobs, j), append(leases, l)
	}
	for i := range 5 {
		e.reserve(jobs[i], leases[i], JobBudgetCapMicroUSD)
	}
	if _, err := e.db.Reserve(ctx, person, personLease, resID(), usd); err != nil {
		t.Fatalf("person job: %v", err)
	}
	if _, err := e.db.Reserve(ctx, jobs[5], leases[5], resID(), 1); !errors.Is(err, ErrJobBudgetExceeded) {
		t.Fatalf("over the app's daily cap: %v", err)
	}
	if e.jobCommand(jobs[5]) != "kill" {
		t.Fatal("job over the app's daily cap not killed")
	}
}

// from workloadbinding_test.go
func appLease(t *testing.T, change string) (*jobEnv, int) {
	t.Helper()
	e, l, _ := claimedLeaseForLookup(t)
	if change != "" {
		e.exec(change)
	}
	return e, lookupLease(t, e.h, l.JobID, runtimeGatewayID).Code
}

// from principal_test.go
// Threat 8: a lease whose job principal is not the profile's is not live.
func TestLease_PrincipalMismatch_404(t *testing.T) {
	for name, change := range map[string]string{
		"profile": `UPDATE runtime_jobs SET principal = 'Autonomous'; UPDATE workload_binding_generations SET principal = 'Autonomous'`,
		"binding": `UPDATE workload_binding_generations SET principal = 'Autonomous'`,
	} {
		if _, code := appLease(t, change); code != 404 {
			t.Errorf("%s: lease with another principal: %d", name, code)
		}
	}
}

// from principal_test.go
func TestLease_BindingApprovedBeforeTypeChange_404(t *testing.T) {
	if _, code := appLease(t, `UPDATE agent_profile_resources SET principal_changed_at = clock_timestamp()`); code != 404 {
		t.Fatalf("lease on a stale binding: %d", code)
	}
}

// from workloadbinding_test.go
// Threat 11: a revoked binding ends its app's leases.
func TestLease_RevokedBinding_404(t *testing.T) {
	if _, code := appLease(t, `UPDATE workload_binding_resources SET revoked = true`); code != http.StatusNotFound {
		t.Fatalf("lease after revocation: %d", code)
	}
}

// from workloadbinding_test.go
// Threat 11: narrowing a workload out of the binding ends its leases.
func TestLease_WorkloadRemoved_404(t *testing.T) {
	if _, code := appLease(t, `UPDATE workload_binding_workloads SET live = false`); code != http.StatusNotFound {
		t.Fatalf("lease after the workload was removed: %d", code)
	}
}

// from workloadbinding_test.go
// Threat 11: the client id in the lease answer is the job row's, null for a person's job.
func TestLease_ProfileFromJobRow(t *testing.T) {
	e, code := appLease(t, "")
	if code != http.StatusOK {
		t.Fatalf("app lease: %d", code)
	}
	var id int64
	if err := e.db.pool.QueryRow(context.Background(), `SELECT id FROM runtime_jobs`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var l ActiveLease
	if err := json.Unmarshal(lookupLease(t, e.h, id, runtimeGatewayID).Body.Bytes(), &l); err != nil || l.WorkloadClientID == nil || *l.WorkloadClientID != appClientID {
		t.Fatalf("app lease client: %v %v", l.WorkloadClientID, err)
	}
	e.exec(`UPDATE runtime_jobs SET workload_binding_uid = NULL, workload_binding_generation = NULL, workload_client_id = NULL`)
	r := lookupLease(t, e.h, id, runtimeGatewayID)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"workload_client_id":null`) {
		t.Fatalf("person lease: %d %s", r.Code, r.Body)
	}
}

// from workloadbinding_test.go
// A revocation is final for jobs ordered under it, even when the binding is
// later published again with the same workload and client id.
func TestLease_RevokedThenRepublished_404(t *testing.T) {
	// Generation 1 revoked, then generation 2 with the same workload published (trigger off: approvals are not the point).
	sql := `SET session_replication_role = replica;
		UPDATE workload_binding_generations SET revoked_at = now();
		INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind)
			SELECT namespace, name, generation + 1, spec, spec_hash, true, submitted_by, submitted_by_kind FROM workload_binding_generations;
		UPDATE workload_binding_workloads SET live = false;
		INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at, live)
			SELECT namespace, name, generation + 1, cluster, workload_namespace, app, client_id, verified_at, true FROM workload_binding_workloads;
		UPDATE workload_binding_resources SET published_generation = published_generation + 1, revoked = false;
		SET session_replication_role = DEFAULT`
	if _, code := appLease(t, sql); code != http.StatusNotFound {
		t.Fatalf("lease of a job ordered under a revoked generation: %d", code)
	}
}

// from workloadbinding_test.go
// Threat 3 (round 3): a published generation without the job's workload
// cancels the job (BindingNarrowed), and adding the workload back later does
// not revive it.
func TestLease_NarrowedThenAddedBack_Cancelled(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	ctx := context.Background()
	publish := func() {
		t.Helper()
		var ns, name string
		var gen int
		if err := e.db.pool.QueryRow(ctx, `SELECT namespace, name, max(generation) FROM workload_binding_generations GROUP BY namespace, name`).Scan(&ns, &name, &gen); err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, e.db.pool, func(tx pgx.Tx) error { return publishBinding(ctx, tx, caller{}, ns, name, gen) }); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(narrowedGen(false))
	publish()
	var state, command string
	if err := e.db.pool.QueryRow(ctx, `SELECT state, command FROM runtime_jobs WHERE id = $1`, l.JobID).Scan(&state, &command); err != nil {
		t.Fatal(err)
	}
	if command != "cancel" {
		t.Fatalf("narrowed binding left the job running: state %s command %s", state, command)
	}
	e.exec(`UPDATE runtime_jobs SET state = 'cancelled' WHERE id = $1`, l.JobID)
	wantStopped(t, e.db, l.JobID, "Failed", ReasonBindingNarrowed, "System", "")
	e.exec(`UPDATE runtime_jobs SET state = $2 WHERE id = $1`, l.JobID, state)
	// Add it back, and undo the cancellation, so only the liveness check stands between.
	e.exec(narrowedGen(false) + `UPDATE runtime_jobs SET command = 'continue'`)
	e.exec(`INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at)
		SELECT w.namespace, w.name, (SELECT max(generation) FROM workload_binding_generations), w.cluster, w.workload_namespace, w.app, w.client_id, w.verified_at
		FROM workload_binding_workloads w WHERE w.generation = 1`)
	e.exec(`SET session_replication_role = replica; UPDATE workload_binding_resources SET published_generation = published_generation + 1;
		UPDATE workload_binding_workloads SET live = (generation = (SELECT max(generation) FROM workload_binding_generations)); SET session_replication_role = DEFAULT`)
	if code := lookupLease(t, e.h, l.JobID, runtimeGatewayID).Code; code != http.StatusNotFound {
		t.Fatalf("workload added back revived the job's lease: %d", code)
	}
}

// from workloadbinding_test.go
// Revoking a binding cancels its app's jobs at once (BindingRevoked).
// Revoking never turns a pending kill into a cancel.
func TestWB_RevokeKeepsKill(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	ctx := context.Background()
	var ns, name string
	if err := e.db.pool.QueryRow(ctx, `SELECT namespace, name FROM workload_binding_resources`).Scan(&ns, &name); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetJobCommand(ctx, caller{Ident: "A111111"}, l.Team, l.JobID, cmdKill, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.db.revokeWB(ctx, caller{}, "owner", ns, name, "test"); err != nil {
		t.Fatal(err)
	}
	var command string
	if err := e.db.pool.QueryRow(ctx, `SELECT command FROM runtime_jobs WHERE id = $1`, l.JobID).Scan(&command); err != nil || command != "kill" {
		t.Fatalf("revoke turned the kill into %q %v", command, err)
	}
}

// from workloadbinding_test.go
func TestWB_RevokeCancelsJobs(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	ctx := context.Background()
	var ns, name string
	if err := e.db.pool.QueryRow(ctx, `SELECT namespace, name FROM workload_binding_resources`).Scan(&ns, &name); err != nil {
		t.Fatal(err)
	}
	if err := e.db.revokeWB(ctx, caller{}, "owner", ns, name, "test"); err != nil {
		t.Fatal(err)
	}
	var command string
	if err := e.db.pool.QueryRow(ctx, `SELECT command FROM runtime_jobs WHERE id = $1`, l.JobID).Scan(&command); err != nil || command != "cancel" {
		t.Fatalf("revoked binding left the job running: %q %v", command, err)
	}
	e.exec(`UPDATE runtime_jobs SET state = 'cancelled' WHERE id = $1`, l.JobID)
	wantStopped(t, e.db, l.JobID, "Failed", ReasonBindingRevoked, "System", "")
}

// from jobs_test.go
type jobEnv struct {
	t   *testing.T
	db  *DB
	h   http.Handler
	srv *server // set by claimedLeaseForLookup, to call a handler outside Require
}

func newJobEnv(t *testing.T) *jobEnv {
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
	return &jobEnv{t: t, db: db, h: srv.routes(testAuthz(t), adminID, testTeams, ra)}
}

// createJob queues a job for team-a as A111111, the way a row reaches the
// runtime whatever wrote it. Defaults match the agentjobs API.
func (e *jobEnv) createJob(body string) int64 {
	e.t.Helper()
	req := CreateJobRequest{OnExpiry: "requeue", MaxAttempts: 3, Params: json.RawMessage("{}")}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		e.t.Fatal(err)
	}
	id, err := createTestJob(context.Background(), e.db, "A111111", "team-a", req)
	if err != nil {
		e.t.Fatal(err)
	}
	bindStudio(e.t, e.db, id)
	return id
}

// bindStudio binds job id to team-a/studio, as the agentjobs API binds every job.
func bindStudio(t *testing.T, db *DB, id int64) {
	t.Helper()
	if _, err := db.pool.Exec(context.Background(), `UPDATE runtime_jobs SET submitted_spec = '{"agentProfile":{"namespace":"team-a","name":"studio"}}', agent_profile_generation = 1 WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

// bindApp makes job id an app's job through the binding team-a/studio, with appClientID.
func bindApp(t *testing.T, db *DB, id int64) {
	t.Helper()
	if _, err := db.pool.Exec(context.Background(), `UPDATE runtime_jobs SET workload_binding_uid = (SELECT uid FROM workload_binding_resources WHERE namespace = 'team-a' AND name = 'studio'),
		workload_binding_generation = 1, workload_client_id = $2::uuid WHERE id = $1`, id, appClientID); err != nil {
		t.Fatal(err)
	}
}

func (e *jobEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.db.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

// A queued job whose profile was revoked, or has expired, is never leased (#3113).
func TestRealPostgresClaimAfterProfileRevoked(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	e.exec(`UPDATE agent_profile_resources SET revoked = true`)
	if code, _ := e.claim(tok(1)); code != 204 {
		t.Fatalf("claim after revoke: %d", code)
	}
	if st, _ := e.state(id); st != "queued" {
		t.Fatalf("job: %s", st)
	}
}

func TestRealPostgresClaimAfterProfileExpired(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	e.exec(`UPDATE agent_profile_generations SET expires_at = now() - interval '1 second'`)
	if code, _ := e.claim(tok(1)); code != 204 {
		t.Fatalf("claim after expiry: %d", code)
	}
}

// replaceGen1 revokes generation 1 of team-a/studio and publishes a live generation 2.
func (e *jobEnv) replaceGen1() {
	e.exec(`INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, submitted_by, submitted_by_kind,
		approved_at, expires_at, grant_hashes)
		SELECT namespace, name, 2, spec, 'v1:y', submitted_by, submitted_by_kind, now(), now() + interval '1 day', grant_hashes
		FROM agent_profile_generations WHERE generation = 1`)
	e.exec(`INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by, granted_at)
		SELECT namespace, name, 2, server, content_hash, granted_by, now()
		FROM agent_profile_grants WHERE generation = 1`)
	e.exec(`INSERT INTO agent_profile_team_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid)
		SELECT namespace, name, 2, spec_hash, 'T000000', gen_random_uuid() FROM agent_profile_generations WHERE generation = 2`)
	// Publish while generation 1 is live, so the app stays known (#3715), then revoke it.
	e.exec(`UPDATE agent_profile_resources SET published_generation = 2`)
	e.exec(`UPDATE agent_profile_generations SET revoked_at = now() WHERE generation = 1`)
}

// A job bound to a revoked generation stays dead after a newer one is approved.
func TestRealPostgresClaimAfterGenerationReplaced(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	e.replaceGen1()
	if code, _ := e.claim(tok(1)); code != 204 {
		t.Fatalf("claim on a replaced generation: %d", code)
	}
}

// An expired lease on a dead profile is cancelled, not requeued.
func TestRealPostgresExpiryAfterProfileRevoked(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	if code, _ := e.claim(tok(1)); code != 200 {
		t.Fatalf("claim: %d", code)
	}
	e.exec(`UPDATE agent_profile_resources SET revoked = true`)
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second'`)
	if _, err := e.db.SweepLeases(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.state(id); st != "cancelled" {
		t.Fatalf("job after expiry: %s", st)
	}
	wantStopped(t, e.db, id, "Failed", stopProfileNotLive, "System", "")
}

// A job that reports success after its profile was revoked is cancelled.
func TestRealPostgresFinishAfterProfileRevoked(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	e.exec(`UPDATE agent_profile_resources SET revoked = true`)
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, `{"lease_id":"`+l.LeaseID+`","code":"ok"}`); rec.Code >= 300 {
		t.Fatalf("complete: %d %s", rec.Code, rec.Body)
	}
	if st, _ := e.state(id); st != "cancelled" {
		t.Fatalf("job after complete: %s", st)
	}
	wantStopped(t, e.db, id, "Failed", stopProfileNotLive, "System", "")
}

// A leased job whose profile is revoked gets cancel on its next heartbeat.
func TestRealPostgresHeartbeatAfterProfileRevoked(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	code, l := e.claim(tok(1))
	if code != 200 {
		t.Fatalf("claim: %d", code)
	}
	if code, cmd := e.heartbeat(l.LeaseID); code != 200 || cmd != cmdContinue {
		t.Fatalf("heartbeat before revoke: %d %s", code, cmd)
	}
	e.exec(`UPDATE agent_profile_resources SET revoked = true`)
	if code, cmd := e.heartbeat(l.LeaseID); code != 200 || cmd != cmdCancel {
		t.Fatalf("heartbeat after revoke: %d %s", code, cmd)
	}
	var cmd string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT command FROM runtime_jobs WHERE id = $1`, id).Scan(&cmd); err != nil || cmd != cmdCancel {
		t.Fatalf("job command: %q %v", cmd, err)
	}
}

// CreateJobRequest is the row createTestJob inserts; jobEnv.createJob decodes it from JSON.
type CreateJobRequest struct {
	Kind        string          `json:"kind"`
	Params      json.RawMessage `json:"params,omitempty"`
	OnExpiry    string          `json:"on_expiry,omitempty"`
	MaxAttempts int             `json:"max_attempts,omitempty"`
}

func createTestJob(ctx context.Context, d *DB, actor, team string, req CreateJobRequest) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO runtime_jobs (team, kind, params, on_expiry, max_attempts, created_by) VALUES ($1, $2, $3::jsonb, $4, $5, $6) RETURNING id`,
			team, req.Kind, string(req.Params), req.OnExpiry, req.MaxAttempts, actor).Scan(&id); err != nil {
			return err
		}
		return jobAudit(ctx, tx, caller{Ident: actor}, "job_created", team, id, map[string]any{"kind": req.Kind, "on_expiry": req.OnExpiry, "max_attempts": req.MaxAttempts})
	})
	return id, err
}

// command cancels or kills a job the way the agentjobs termination route does.
func (e *jobEnv) command(team, ident string, id int64, cmd string) error {
	return e.db.SetJobCommand(context.Background(), caller{Ident: ident}, team, id, cmd, "")
}

// sw sets a kill switch through SetKillSwitch, as the operator routes do, and returns 204 or the refusal's status.
func (e *jobEnv) sw(ident, scope string, on bool, reason string) int {
	e.t.Helper()
	err := e.db.SetKillSwitch(context.Background(), caller{Ident: ident}, scope, on, reason)
	if err == nil {
		return http.StatusNoContent
	}
	if apiErr, ok := errors.AsType[*apiError](err); ok {
		return apiErr.code
	}
	e.t.Fatalf("SetKillSwitch: %v", err)
	return 0
}

func (e *jobEnv) claim(token string) (int, Lease) {
	e.t.Helper()
	rec := do(e.t, e.h, http.MethodPost, "/runtime/v1/claim", runtimeID, `{"claim_token":"`+token+`"}`)
	var l Lease
	if rec.Code == 200 {
		_ = json.Unmarshal(rec.Body.Bytes(), &l)
	}
	return rec.Code, l
}

func (e *jobEnv) heartbeat(lease string) (int, string) {
	e.t.Helper()
	rec := do(e.t, e.h, http.MethodPost, "/runtime/v1/heartbeat", runtimeID, `{"lease_id":"`+lease+`"}`)
	var out HeartbeatResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out.Command
}

func (e *jobEnv) state(id int64) (state string, attempts int) {
	e.t.Helper()
	if err := e.db.pool.QueryRow(context.Background(), `SELECT state, attempts FROM runtime_jobs WHERE id = $1`, id).Scan(&state, &attempts); err != nil {
		e.t.Fatal(err)
	}
	return state, attempts
}

func (e *jobEnv) audit(id int64) []string {
	e.t.Helper()
	rows, err := e.db.pool.Query(context.Background(), `SELECT action FROM audit_events WHERE name = $1 ORDER BY id`, fmt.Sprintf("job/%d", id))
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		_ = rows.Scan(&a)
		out = append(out, a)
	}
	return out
}

func TestRealPostgresConcurrentClaimsOneWinner(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review","params":{"repo":"navikt/x"}}`)
	var wg sync.WaitGroup
	codes := make(chan int, 20)
	for i := range 20 {
		wg.Go(func() {
			c, _ := e.claim(tok(i))
			codes <- c
		})
	}
	wg.Wait()
	close(codes)
	won := 0
	for c := range codes {
		switch c {
		case 200:
			won++
		case 204:
		default:
			t.Errorf("claim: %d", c)
		}
	}
	if won != 1 {
		t.Fatalf("want exactly one winner, got %d", won)
	}
	if st, n := e.state(id); st != "leased" || n != 1 {
		t.Errorf("job: %s attempts %d", st, n)
	}
}

func TestRealPostgresHeartbeatAndKill(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	if c, cmd := e.heartbeat(l.LeaseID); c != 200 || cmd != cmdContinue {
		t.Fatalf("heartbeat: %d %s", c, cmd)
	}
	// Another allowlisted runtime cannot heartbeat or finish this lease.
	for path, body := range map[string]string{
		"/runtime/v1/heartbeat": `{"lease_id":"` + l.LeaseID + `"}`,
		"/runtime/v1/complete":  `{"lease_id":"` + l.LeaseID + `","code":"ok"}`,
	} {
		if rec := do(t, e.h, http.MethodPost, path, secondRuntimeID, body); rec.Code != 404 {
			t.Errorf("%s by another runtime: %d", path, rec.Code)
		}
	}
	if err, ok := errors.AsType[*apiError](e.command("team-b", "B111111", id, cmdKill)); !ok || err.code != http.StatusNotFound {
		t.Errorf("kill from another team: %v", err)
	}
	if err := e.command("team-a", "A222222", id, cmdKill); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if c, cmd := e.heartbeat(l.LeaseID); c != 200 || cmd != cmdKill {
		t.Fatalf("kill delivery: %d %s", c, cmd)
	}
	if c, _ := e.heartbeat(l.LeaseID); c != http.StatusGone {
		t.Errorf("heartbeat after kill: %d", c)
	}
	if st, _ := e.state(id); st != "killed" {
		t.Errorf("state %s", st)
	}
	if got := fmt.Sprint(e.audit(id)); got != "[job_created job_claimed job_kill kill_delivered]" {
		t.Errorf("audit: %s", got)
	}
	wantStopped(t, e.db, id, "Killed", stopKilled, "User", "")
}

func TestRealPostgresCancel(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	queued := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	for _, job := range []int64{id, queued} {
		if err := e.command("team-a", "A111111", job, cmdCancel); err != nil {
			t.Fatalf("cancel: %v", err)
		}
	}
	if st, _ := e.state(queued); st != "cancelled" {
		t.Errorf("queued job cancelled at once: %s", st)
	}
	wantStopped(t, e.db, queued, "Failed", stopCancelled, "User", "")
	if c, cmd := e.heartbeat(l.LeaseID); c != 200 || cmd != cmdCancel {
		t.Fatalf("cancel delivery: %d %s", c, cmd)
	}
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/fail", runtimeID, `{"lease_id":"`+l.LeaseID+`","code":"cancelled"}`); rec.Code != 204 {
		t.Fatalf("fail: %d %s", rec.Code, rec.Body)
	}
	if st, _ := e.state(id); st != "cancelled" {
		t.Errorf("state %s", st)
	}
}

func TestRealPostgresSweepWorker(t *testing.T) {
	e := newJobEnv(t)
	var ids []int64
	for i := range 10 {
		ids = append(ids, e.createJob(`{"kind":"review"}`))
		e.claim(tok(i))
	}
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE runtime_leases SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	// Two replicas sweep at once: every lease expires exactly once.
	var wg sync.WaitGroup
	counts := make(chan int, 2)
	for range 2 {
		wg.Go(func() {
			n, err := e.db.SweepLeases(context.Background())
			if err != nil {
				t.Error(err)
			}
			counts <- n
		})
	}
	wg.Wait()
	close(counts)
	total := 0
	for n := range counts {
		total += n
	}
	if total != 10 {
		t.Errorf("expired %d leases, want 10", total)
	}
	for _, id := range ids {
		if st, _ := e.state(id); st != "queued" {
			t.Errorf("job %d: %s", id, st)
		}
		if got := fmt.Sprint(e.audit(id)); got != "[job_created job_claimed lease_expired]" {
			t.Errorf("job %d audit: %s", id, got)
		}
	}
	// The loop sweeps without any claim.
	e.claim(tok(100))
	_, _ = e.db.pool.Exec(context.Background(), `UPDATE runtime_leases SET expires_at = now() - interval '1 second' WHERE ended_at IS NULL`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sweepLoop(ctx, e.db, 20*time.Millisecond)
	for deadline := time.Now().Add(2 * time.Second); ; {
		var active int
		_ = e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM runtime_leases WHERE ended_at IS NULL`).Scan(&active)
		if active == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sweep loop did not expire the lease")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (e *jobEnv) heartbeatResp(lease string) (int, HeartbeatResponse) {
	e.t.Helper()
	rec := do(e.t, e.h, http.MethodPost, "/runtime/v1/heartbeat", runtimeID, `{"lease_id":"`+lease+`"}`)
	var out HeartbeatResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// The runtime counts lease_ttl_seconds from receipt, so every lease answer
// carries it, and a repeated claim gets what is left, not a fresh TTL.
func TestRealPostgresLeaseTTLSeconds(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	if l.LeaseTTLSeconds < 59 || l.LeaseTTLSeconds > 60 {
		t.Errorf("claim ttl: %d", l.LeaseTTLSeconds)
	}
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE runtime_leases SET expires_at = now() + interval '10.5 seconds'`); err != nil {
		t.Fatal(err)
	}
	if _, again := e.claim(tok(1)); again.LeaseTTLSeconds != 10 {
		t.Errorf("repeated claim ttl: %d, want 10", again.LeaseTTLSeconds)
	}
	if c, hb := e.heartbeatResp(l.LeaseID); c != 200 || hb.LeaseTTLSeconds < 59 || hb.LeaseTTLSeconds > 60 {
		t.Errorf("heartbeat ttl: %d %d", c, hb.LeaseTTLSeconds)
	}
}

// After cancel is delivered, heartbeats repeat it but never extend the lease
// past one TTL from the first delivery; then the sweeper cancels the job.
func TestRealPostgresCancelDoesNotExtendLease(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	if err := e.command("team-a", "A111111", id, cmdCancel); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if c, hb := e.heartbeatResp(l.LeaseID); c != 200 || hb.Command != cmdCancel || hb.LeaseTTLSeconds < 59 {
		t.Fatalf("first delivery: %d %+v", c, hb)
	}
	// 55 s later the runtime still heartbeats: it gets cancel and what is left.
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE runtime_leases SET cancel_delivered_at = cancel_delivered_at - interval '55 seconds', expires_at = expires_at - interval '55 seconds'`); err != nil {
		t.Fatal(err)
	}
	c, hb := e.heartbeatResp(l.LeaseID)
	if c != 200 || hb.Command != cmdCancel || hb.LeaseTTLSeconds > 5 {
		t.Fatalf("repeat delivery extended the lease: %d %+v", c, hb)
	}
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE runtime_leases SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if c, _ := e.heartbeatResp(l.LeaseID); c != http.StatusGone {
		t.Errorf("after grace: %d", c)
	}
	if _, err := e.db.SweepLeases(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.state(id); st != "cancelled" {
		t.Errorf("state %s", st)
	}
	if got := fmt.Sprint(e.audit(id)); got != "[job_created job_claimed job_cancel cancel_delivered lease_expired]" {
		t.Errorf("audit: %s", got)
	}
}

func TestRealPostgresRepeatedClaimOnExpiredLease(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	e.claim(tok(1))
	// Expired by DB time but not yet swept. Claim sweeps first, so this
	// checks the lookup it falls back to on its own.
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE runtime_leases SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	_, err := e.db.leaseByToken(context.Background(), runtimeID, tok(1))
	if apiErr, ok := errors.AsType[*apiError](err); !ok || apiErr.code != http.StatusGone {
		t.Errorf("repeated claim on an expired, unswept lease: %v, want 410", err)
	}
}

func TestRealPostgresKillWinsOverFinish(t *testing.T) {
	for name, path := range map[string]string{"complete": "/runtime/v1/complete", "fail": "/runtime/v1/fail"} {
		t.Run(name, func(t *testing.T) {
			e := newJobEnv(t)
			id := e.createJob(`{"kind":"review"}`)
			_, l := e.claim(tok(1))
			if err := e.command("team-a", "A111111", id, cmdKill); err != nil {
				t.Fatalf("kill: %v", err)
			}
			if rec := do(t, e.h, http.MethodPost, path, runtimeID, `{"lease_id":"`+l.LeaseID+`","code":"ok"}`); rec.Code != 204 {
				t.Fatalf("finish: %d %s", rec.Code, rec.Body)
			}
			if st, _ := e.state(id); st != "killed" {
				t.Errorf("state %s, want killed", st)
			}
		})
	}
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	if c := e.sw("A111111", "team:team-a", true, "x"); c != 204 {
		t.Fatalf("switch: %d", c)
	}
	_ = do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, `{"lease_id":"`+l.LeaseID+`","code":"ok"}`)
	if st, _ := e.state(id); st != "killed" {
		t.Errorf("kill switch: state %s, want killed", st)
	}
	wantStopped(t, e.db, id, "Killed", stopKillSwitch, "System", "x")
}

// A lease that expires while a call waits for its row lock is gone: expiry is
// checked after the lock, not at transaction start.
func TestRealPostgresLeaseExpiresWhileWaitingForLock(t *testing.T) {
	for name, path := range map[string]string{"heartbeat": "/runtime/v1/heartbeat", "complete": "/runtime/v1/complete"} {
		t.Run(name, func(t *testing.T) {
			extra := map[string]string{"heartbeat": "", "complete": `,"code":"ok"`}[name]
			e := newJobEnv(t)
			e.createJob(`{"kind":"review"}`)
			_, l := e.claim(tok(1))
			ctx := context.Background()
			if _, err := e.db.pool.Exec(ctx, `UPDATE runtime_leases SET expires_at = clock_timestamp() + interval '300 milliseconds' WHERE id = $1::uuid`, l.LeaseID); err != nil {
				t.Fatal(err)
			}
			hold, err := e.db.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := hold.Exec(ctx, `SELECT 1 FROM runtime_leases WHERE id = $1::uuid FOR UPDATE`, l.LeaseID); err != nil {
				t.Fatal(err)
			}
			code := make(chan int, 1)
			go func() {
				code <- do(t, e.h, http.MethodPost, path, runtimeID, `{"lease_id":"`+l.LeaseID+`"`+extra+`}`).Code
			}()
			time.Sleep(600 * time.Millisecond) // past expiry, the call waits on the lock
			if err := hold.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if c := <-code; c != http.StatusGone {
				t.Errorf("got %d, want 410", c)
			}
		})
	}
}

// A switch set while a job insert is in flight is seen by that insert: the
// check runs in the insert's transaction, under the kill-switch lock (#2854).
func TestRealPostgresKillSwitchBlocksInFlightCreate(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	ctx := context.Background()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// What SetKillSwitch does, held open while the create runs.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('team:team-a', 'x', 'A111111')`); err != nil {
		t.Fatal(err)
	}
	code := make(chan int, 1)
	go func() {
		c, _ := e.do("POST", nsBase+"team-a/agentjobs", person("A111111"), jobJSON("team-a", "racer", studioRef))
		code <- c
	}()
	// Wait until the create blocks on the lock, then commit the switch.
	for deadline := time.Now().Add(5 * time.Second); ; {
		var waiting bool
		if err = e.db.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case c := <-code:
			t.Fatalf("create did not wait for the kill-switch lock: %d", c)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("create never reached the kill-switch lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if c := <-code; c != 503 {
		t.Fatalf("create during kill switch: %d, want 503", c)
	}
}

// Turning a kill switch on cancels every queued job in scope (including
// older-version rows with NULL fields) with a job_cancel audit row each (#3150).
func TestRealPostgresKillSwitchCancelsQueuedJobs(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	liveProfile(t, e.db, "team-b", "studio", "66666666-6666-4666-8666-666666666666", "Read")
	createLegacy := func(team string) int64 {
		var id int64
		if err := e.db.pool.QueryRow(ctx, `INSERT INTO runtime_jobs (team, kind, params, on_expiry, max_attempts, created_by) VALUES ($1, 'review', '{}', 'requeue', 3, 'A111111') RETURNING id`, team).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	createTeamB := func() int64 {
		id := createLegacy("team-b")
		if _, err := e.db.pool.Exec(ctx, `UPDATE runtime_jobs SET submitted_spec = '{"agentProfile":{"namespace":"team-b","name":"studio"}}', agent_profile_generation = 1 WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	checkCancelled := func(id int64, wantActor, wantTeam, wantScope, wantReason string) {
		t.Helper()
		var st, cmd string
		if err := e.db.pool.QueryRow(ctx, `SELECT state, command FROM runtime_jobs WHERE id = $1`, id).Scan(&st, &cmd); err != nil {
			t.Fatal(err)
		}
		if st != "cancelled" || cmd != cmdCancel {
			t.Errorf("job %d: state=%s command=%s, want cancelled/cancel", id, st, cmd)
		}
		var actor, ns, detailRaw string
		err := e.db.pool.QueryRow(ctx, `SELECT actor, namespace, detail::text FROM audit_events WHERE action = 'job_cancel' AND name = $1`, fmt.Sprintf("job/%d", id)).Scan(&actor, &ns, &detailRaw)
		if err != nil {
			t.Fatalf("job %d cancel audit: %v", id, err)
		}
		var detail map[string]any
		if err := json.Unmarshal([]byte(detailRaw), &detail); err != nil {
			t.Fatal(err)
		}
		if actor != wantActor || ns != wantTeam || detail["before"] != "queued" || detail["after"] != "cancelled" || detail["kill_switch"] != wantScope || detail["reason"] != wantReason {
			t.Errorf("job %d cancel audit: actor=%q ns=%q detail=%v", id, actor, ns, detail)
		}
	}

	aDone := e.createJob(`{"kind":"review"}`)
	_, lDone := e.claim(tok(1))
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, `{"lease_id":"`+lDone.LeaseID+`","code":"ok"}`); rec.Code != 204 {
		t.Fatalf("complete: %d", rec.Code)
	}
	aLeased := e.createJob(`{"kind":"review"}`)
	if c, _ := e.claim(tok(2)); c != 200 {
		t.Fatalf("claim leased: %d", c)
	}
	aQueued1 := e.createJob(`{"kind":"review"}`)
	aQueued2 := e.createJob(`{"kind":"review"}`)
	aLegacy := createLegacy("team-a")
	bQueued := createTeamB()
	bLegacy := createLegacy("team-b")

	// Team switch cancels only team-a's queued jobs (including legacy NULL rows).
	if c := e.sw("A111111", "team:team-a", true, "team incident"); c != 204 {
		t.Fatalf("team-a switch on: %d", c)
	}
	for _, id := range []int64{aQueued1, aQueued2, aLegacy} {
		checkCancelled(id, "A111111", "team-a", "team:team-a", "team incident")
	}
	if st, _ := e.state(aDone); st != "succeeded" {
		t.Errorf("terminal job touched: %s", st)
	}
	if st, _ := e.state(aLeased); st != "leased" {
		t.Errorf("leased job state: %s", st)
	}
	for _, id := range []int64{bQueued, bLegacy} {
		if st, _ := e.state(id); st != "queued" {
			t.Errorf("other team job %d touched: %s", id, st)
		}
	}
	// Turning team-a off leaves cancelled jobs dead.
	if c := e.sw("A111111", "team:team-a", false, ""); c != 204 {
		t.Fatalf("team-a switch off: %d", c)
	}
	if c, _ := e.claim(tok(3)); c != 204 {
		t.Errorf("cancelled team-a job claimed after switch off: %d", c)
	}

	// Global switch cancels queued jobs across every team (including legacy rows).
	aFresh := e.createJob(`{"kind":"review"}`)
	if c := e.sw("B111111", "global", true, "global stop"); c != 204 {
		t.Fatalf("global switch on: %d", c)
	}
	checkCancelled(aFresh, "B111111", "team-a", "global", "global stop")
	checkCancelled(bQueued, "B111111", "team-b", "global", "global stop")
	checkCancelled(bLegacy, "B111111", "team-b", "global", "global stop")

	// Re-setting an active switch does not duplicate cancel audit rows.
	if c := e.sw("B111111", "global", true, "still down"); c != 204 {
		t.Fatalf("global switch re-set: %d", c)
	}
	var cancelRows int
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action = 'job_cancel'`).Scan(&cancelRows); err != nil || cancelRows != 6 {
		t.Errorf("job_cancel audit rows: %d, err=%v, want 6", cancelRows, err)
	}

	// Turning global off does not revive cancelled jobs in either team.
	if c := e.sw("B111111", "global", false, ""); c != 204 {
		t.Fatalf("global switch off: %d", c)
	}
	if c, _ := e.claim(tok(4)); c != 204 {
		t.Errorf("team-a claim after global off: %d", c)
	}
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/claim", secondRuntimeID, `{"claim_token":"`+tok(5)+`"}`); rec.Code != 204 {
		t.Errorf("team-b claim after global off: %d", rec.Code)
	}

	// Invalid scopes fail closed when SetKillSwitch is called directly.
	for _, bad := range []string{"", "team:", "other"} {
		if err, ok := errors.AsType[*apiError](e.db.SetKillSwitch(ctx, caller{Ident: "A111111"}, bad, true, "x")); !ok || err.code != http.StatusBadRequest {
			t.Errorf("scope %q: got %v, want 400", bad, err)
		}
	}
}

// An expiring lease in scope of an active kill switch is killed instead of
// requeued, and an in-flight switch blocks requeue via the shared lock (#3150).
func TestRealPostgresExpiryDuringKillSwitchKillsJob(t *testing.T) {
	for name, tc := range map[string]struct {
		scope  string
		legacy bool
	}{
		"team":       {"team:team-a", false},
		"global":     {"global", false},
		"legacy row": {"team:team-a", true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newJobEnv(t)
			ctx := context.Background()
			id := e.createJob(`{"kind":"review","on_expiry":"requeue","max_attempts":3}`)
			if c, _ := e.claim(tok(1)); c != 200 {
				t.Fatalf("claim: %d", c)
			}
			if tc.legacy {
				e.exec(`UPDATE runtime_jobs SET submitted_spec = NULL, agent_profile_generation = NULL`)
			}
			if c := e.sw("B111111", tc.scope, true, "stop"); c != 204 {
				t.Fatalf("switch on: %d", c)
			}
			e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second'`)
			if n, err := e.db.SweepLeases(ctx); err != nil || n != 1 {
				t.Fatalf("sweep: %d %v", n, err)
			}
			if st, _ := e.state(id); st != "killed" {
				t.Fatalf("job state after expiry under kill switch: %s, want killed", st)
			}
			var after string
			if err := e.db.pool.QueryRow(ctx, `SELECT detail->>'after' FROM audit_events WHERE action = 'lease_expired' AND name = $1`, fmt.Sprintf("job/%d", id)).Scan(&after); err != nil || after != "killed" {
				t.Errorf("lease_expired audit after=%q err=%v", after, err)
			}
			if c := e.sw("B111111", tc.scope, false, ""); c != 204 {
				t.Fatalf("switch off: %d", c)
			}
			if c, _ := e.claim(tok(2)); c != 204 {
				t.Errorf("killed job claimed after switch off: %d", c)
			}
		})
	}

	t.Run("unrelated team switch still requeues", func(t *testing.T) {
		e := newJobEnv(t)
		id := e.createJob(`{"kind":"review","on_expiry":"requeue","max_attempts":3}`)
		if c, _ := e.claim(tok(1)); c != 200 {
			t.Fatalf("claim: %d", c)
		}
		if c := e.sw("B111111", "team:team-b", true, "b only"); c != 204 {
			t.Fatalf("team-b switch on: %d", c)
		}
		e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second'`)
		if n, err := e.db.SweepLeases(context.Background()); err != nil || n != 1 {
			t.Fatalf("sweep: %d %v", n, err)
		}
		if st, _ := e.state(id); st != "queued" {
			t.Fatalf("team-a job under team-b switch: %s, want queued", st)
		}
	})

	t.Run("in-flight switch blocks requeue", func(t *testing.T) {
		e := newJobEnv(t)
		ctx := context.Background()
		id := e.createJob(`{"kind":"review","on_expiry":"requeue","max_attempts":3}`)
		if c, _ := e.claim(tok(1)); c != 200 {
			t.Fatalf("claim: %d", c)
		}
		e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second'`)
		tx, err := e.db.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('team:team-a', 'x', 'A111111')`); err != nil {
			t.Fatal(err)
		}
		type result struct {
			n   int
			err error
		}
		done := make(chan result, 1)
		go func() {
			n, sweepErr := e.db.SweepLeases(ctx)
			done <- result{n, sweepErr}
		}()
		for deadline := time.Now().Add(5 * time.Second); ; {
			var waiting bool
			if err = e.db.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted)`).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			select {
			case r := <-done:
				t.Fatalf("SweepLeases did not wait for the kill-switch lock: %+v", r)
			default:
			}
			if time.Now().After(deadline) {
				t.Fatal("SweepLeases never reached the kill-switch lock")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		r := <-done
		if r.err != nil || r.n != 1 {
			t.Fatalf("SweepLeases: %+v", r)
		}
		if st, _ := e.state(id); st != "killed" {
			t.Fatalf("job state after in-flight switch: %s, want killed", st)
		}
		if c := condOfV1(mustJob(t, e.db, id).Status.Conditions, "Killed"); c.Reason != stopKillSwitch || c.Message != "x" {
			t.Errorf("killed by the switch during expiry: %+v", c)
		}
	})
}

// A switch set while a claim is in flight is seen by that claim: Claim takes
// the shared kill-switch lock before selecting a queued job (#3150).
func TestRealPostgresKillSwitchBlocksInFlightClaim(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	id := e.createJob(`{"kind":"review"}`)
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('team:team-a', 'x', 'A111111')`); err != nil {
		t.Fatal(err)
	}
	code := make(chan int, 1)
	go func() {
		c, _ := e.claim(tok(1))
		code <- c
	}()
	for deadline := time.Now().Add(5 * time.Second); ; {
		var waiting bool
		if err = e.db.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case c := <-code:
			t.Fatalf("claim did not wait for the kill-switch lock: %d", c)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("claim never reached the kill-switch lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if c := <-code; c != 204 {
		t.Fatalf("claim during kill switch: %d, want 204", c)
	}
	if st, _ := e.state(id); st != "queued" {
		t.Fatalf("job was leased despite in-flight switch: %s", st)
	}
}

// leaseByToken treats an active kill switch in scope or a pending kill command
// as ended (410 LeaseEnded), so claim retries cannot hand out a live lease (#3150).
func TestRealPostgresLeaseByTokenEndedOnKillOrSwitch(t *testing.T) {
	for name, tc := range map[string]struct {
		act      func(t *testing.T, e *jobEnv, id int64)
		wantGone bool
	}{
		"team switch": {
			act: func(t *testing.T, e *jobEnv, _ int64) {
				if c := e.sw("A111111", "team:team-a", true, "stop"); c != 204 {
					t.Fatalf("team switch: %d", c)
				}
			},
			wantGone: true,
		},
		"global switch": {
			act: func(t *testing.T, e *jobEnv, _ int64) {
				if c := e.sw("B111111", "global", true, "stop"); c != 204 {
					t.Fatalf("global switch: %d", c)
				}
			},
			wantGone: true,
		},
		"kill command": {
			act: func(t *testing.T, e *jobEnv, id int64) {
				if err := e.command("team-a", "A111111", id, cmdKill); err != nil {
					t.Fatalf("kill command: %v", err)
				}
			},
			wantGone: true,
		},
		"unrelated team switch": {
			act: func(t *testing.T, e *jobEnv, _ int64) {
				if c := e.sw("B111111", "team:team-b", true, "b only"); c != 204 {
					t.Fatalf("team-b switch: %d", c)
				}
			},
			wantGone: false,
		},
		"cancel command": {
			act: func(t *testing.T, e *jobEnv, id int64) {
				if err := e.command("team-a", "A111111", id, cmdCancel); err != nil {
					t.Fatalf("cancel command: %v", err)
				}
			},
			wantGone: false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newJobEnv(t)
			id := e.createJob(`{"kind":"review"}`)
			c, l := e.claim(tok(1))
			if c != 200 {
				t.Fatalf("initial claim: %d", c)
			}
			tc.act(t, e, id)
			gotCode, gotLease := e.claim(tok(1))
			_, directErr := e.db.leaseByToken(context.Background(), runtimeID, tok(1))
			if tc.wantGone {
				if gotCode != http.StatusGone {
					t.Errorf("claim retry: got %d, want 410", gotCode)
				}
				if apiErr, ok := errors.AsType[*apiError](directErr); !ok || apiErr.code != http.StatusGone || apiErr.reason != ReasonLeaseEnded {
					t.Errorf("leaseByToken: got %v, want 410 %s", directErr, ReasonLeaseEnded)
				}
				return
			}
			if gotCode != http.StatusOK || gotLease.LeaseID != l.LeaseID {
				t.Errorf("claim retry: got %d %+v, want 200 lease %s", gotCode, gotLease, l.LeaseID)
			}
			if directErr != nil {
				t.Errorf("leaseByToken: unexpected error %v", directErr)
			}
		})
	}
}

type auditInsertCounter struct {
	n atomic.Int64
}

func (c *auditInsertCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "INSERT INTO audit_events") {
		c.n.Add(1)
	}
	return ctx
}

func (*auditInsertCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// SetKillSwitch batches per-job cancel audit inserts into a single statement so
// a large queued backlog cannot time out the switch (#3150).
func TestRealPostgresKillSwitchCancelsManyQueuedJobs(t *testing.T) {
	e := newJobEnv(t)
	ctx := context.Background()
	const count = 500
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO runtime_jobs (team, kind, params, on_expiry, max_attempts, created_by)
		SELECT 'team-a', 'review', '{}'::jsonb, 'requeue', 3, 'A111111' FROM generate_series(1, $1)`, count); err != nil {
		t.Fatal(err)
	}

	var counter auditInsertCounter
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	cfg.ConnConfig.Tracer = multitracer.New(store.PendingAudit, metrics.DBTracer{}, &counter)
	cfg.BeforeClose = store.PendingAudit.Forget
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	tracedDB := &DB{Store: store.New(pool), pool: pool}

	lines := captureAuditLines(t)
	const reason = `backlog: "quoted" 'incident' \ stop`
	by := caller{Ident: "A111111", Kind: "User", Oid: testOid("A111111"), ClientID: adminID}
	if err := tracedDB.SetKillSwitch(ctx, by, "team:team-a", true, reason); err != nil {
		t.Fatalf("SetKillSwitch: %v", err)
	}
	if got := counter.n.Load(); got != 2 {
		t.Errorf("INSERT INTO audit_events statements = %d, want 2 (1 kill_switch + 1 batched job_cancel)", got)
	}
	var cancelled int
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM runtime_jobs WHERE team = 'team-a' AND state = 'cancelled' AND command = 'cancel'`).Scan(&cancelled); err != nil || cancelled != count {
		t.Errorf("cancelled jobs = %d, err=%v, want %d", cancelled, err, count)
	}
	var audited int
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events
		WHERE action = 'job_cancel' AND namespace = 'team-a'
		  AND actor = $1 AND actor_kind = $2 AND actor_oid = $3::uuid AND actor_client_id = $4
		  AND detail->>'before' = 'queued' AND detail->>'after' = 'cancelled' AND detail->>'kill_switch' = 'team:team-a' AND detail->>'reason' = $5`,
		by.Ident, by.Kind, by.Oid, by.ClientID, reason).Scan(&audited); err != nil || audited != count {
		t.Errorf("job_cancel audit rows = %d, err=%v, want %d", audited, err, count)
	}
	var switchAudited int
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events
		WHERE action = 'kill_switch' AND namespace = 'team-a' AND name = 'team:team-a'
		  AND actor = $1 AND actor_kind = $2 AND actor_oid = $3::uuid AND actor_client_id = $4`,
		by.Ident, by.Kind, by.Oid, by.ClientID).Scan(&switchAudited); err != nil || switchAudited != 1 {
		t.Errorf("kill_switch audit rows = %d, err=%v, want 1", switchAudited, err)
	}
	logged := lines()
	if len(logged) != count+1 {
		t.Errorf("committed audit log lines = %d, want %d", len(logged), count+1)
	}
	for _, l := range logged {
		sub := l["subject"].(map[string]any)
		props := sub["properties"].(map[string]any)
		if sub["type"] != "user" || sub["id"] != by.Ident || props["oid"] != by.Oid || props["client_id"] != by.ClientID {
			t.Errorf("audit log subject = %v, want user/%s oid=%s client_id=%s", sub, by.Ident, by.Oid, by.ClientID)
			break
		}
	}
}

// Revoking a grant, revoking/unpublishing an MCP server, or revoking a server
// version after the grant blocks claim, leaseByToken retry, heartbeat, finish,
// and lease expiry requeue (#3115).
func TestRealPostgresRuntimeBlockedByRevokedGrantOrServer(t *testing.T) {
	cases := []struct {
		name    string
		breakFn func(e *jobEnv)
	}{
		{
			name: "single grant revoked",
			breakFn: func(e *jobEnv) {
				e.exec(`UPDATE agent_profile_grants SET revoked_at = clock_timestamp() WHERE server = 'copilot/dolly'`)
			},
		},
		{
			name: "one of two grants revoked",
			breakFn: func(e *jobEnv) {
				e.exec(`INSERT INTO servers (namespace, name, published_version, status) VALUES ('copilot', 'other', 1, 'published')`)
				e.exec(`INSERT INTO server_versions (namespace, name, version, route_path, target, upstream_url, enabled, tools, submitted_by, published_at, approved_via)
					VALUES ('copilot', 'other', 1, '/mcp/copilot/other', 'http://other', 'http://other', true, ARRAY['hent'], 'seed', now(), 'seed')`)
				e.exec(`UPDATE agent_profile_generations SET
					spec = jsonb_set(spec, '{grants}', spec->'grants' || '[{"serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"copilot","name":"other"},"allowedTools":["hent"],"maxRisk":"Read"}]'::jsonb),
					grant_hashes = grant_hashes || '{"copilot/other":"v1:grant-other"}'::jsonb`)
				e.exec(`INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by, granted_at, revoked_at)
					VALUES ('team-a', 'studio', 1, 'copilot/other', 'v1:grant-other', 'A222222', now(), clock_timestamp())`)
			},
		},
		{
			name: "server revoked",
			breakFn: func(e *jobEnv) {
				e.exec(`UPDATE servers SET status = 'revoked' WHERE namespace = 'copilot' AND name = 'dolly'`)
				e.exec(`UPDATE server_versions SET revoked_at = clock_timestamp() WHERE namespace = 'copilot' AND name = 'dolly' AND version = 1`)
			},
		},
		{
			name: "server unpublished draft",
			breakFn: func(e *jobEnv) {
				e.exec(`UPDATE servers SET status = 'draft', published_version = NULL WHERE namespace = 'copilot' AND name = 'dolly'`)
			},
		},
		{
			name: "server revoked after grant then republished",
			breakFn: func(e *jobEnv) {
				e.exec(`UPDATE server_versions SET revoked_at = clock_timestamp() WHERE namespace = 'copilot' AND name = 'dolly' AND version = 1`)
				e.exec(`INSERT INTO server_versions (namespace, name, version, route_path, target, upstream_url, enabled, tools, submitted_by, published_at, approved_via)
					VALUES ('copilot', 'dolly', 2, '/mcp/copilot/dolly', 'http://dolly', 'http://dolly', true, ARRAY['hent'], 'seed', now(), 'seed')`)
				e.exec(`UPDATE servers SET status = 'published', published_version = 2 WHERE namespace = 'copilot' AND name = 'dolly'`)
			},
		},
		{
			name: "published server version has no route",
			breakFn: func(e *jobEnv) {
				e.exec(`UPDATE server_versions SET registry = '{"name":"no.nav.copilot/dolly"}'::jsonb, route_path = NULL, target = NULL, upstream_url = NULL, tools = NULL WHERE namespace = 'copilot' AND name = 'dolly' AND version = 1`)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/claim", func(t *testing.T) {
			e := newJobEnv(t)
			id := e.createJob(`{"kind":"review"}`)
			tc.breakFn(e)
			if code, _ := e.claim(tok(1)); code != 204 {
				t.Fatalf("claim: got %d, want 204", code)
			}
			if st, _ := e.state(id); st != "queued" {
				t.Fatalf("state: %s, want queued", st)
			}
		})

		t.Run(tc.name+"/leaseByToken_retry", func(t *testing.T) {
			e := newJobEnv(t)
			e.createJob(`{"kind":"review"}`)
			if code, _ := e.claim(tok(1)); code != 200 {
				t.Fatalf("initial claim: %d", code)
			}
			tc.breakFn(e)
			if code, _ := e.claim(tok(1)); code != http.StatusGone {
				t.Fatalf("retry claim with same token: got %d, want 410", code)
			}
		})

		t.Run(tc.name+"/heartbeat", func(t *testing.T) {
			e := newJobEnv(t)
			id := e.createJob(`{"kind":"review"}`)
			code, l := e.claim(tok(1))
			if code != 200 {
				t.Fatalf("claim: %d", code)
			}
			tc.breakFn(e)
			if code, cmd := e.heartbeat(l.LeaseID); code != 200 || cmd != cmdCancel {
				t.Fatalf("heartbeat: got %d %q, want 200 %q", code, cmd, cmdCancel)
			}
			var cmd string
			if err := e.db.pool.QueryRow(context.Background(), `SELECT command FROM runtime_jobs WHERE id = $1`, id).Scan(&cmd); err != nil || cmd != cmdCancel {
				t.Fatalf("job command: %q %v", cmd, err)
			}
		})

		t.Run(tc.name+"/finish", func(t *testing.T) {
			e := newJobEnv(t)
			id := e.createJob(`{"kind":"review"}`)
			_, l := e.claim(tok(1))
			tc.breakFn(e)
			if rec := do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, `{"lease_id":"`+l.LeaseID+`","code":"ok"}`); rec.Code != 204 {
				t.Fatalf("complete: %d %s", rec.Code, rec.Body)
			}
			if st, _ := e.state(id); st != "cancelled" {
				t.Fatalf("state after complete: %s, want cancelled", st)
			}
		})

		t.Run(tc.name+"/expiry", func(t *testing.T) {
			e := newJobEnv(t)
			id := e.createJob(`{"kind":"review"}`)
			if code, _ := e.claim(tok(1)); code != 200 {
				t.Fatalf("claim: %d", code)
			}
			tc.breakFn(e)
			e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second'`)
			if _, err := e.db.SweepLeases(context.Background()); err != nil {
				t.Fatal(err)
			}
			if st, _ := e.state(id); st != "cancelled" {
				t.Fatalf("state after expiry: %s, want cancelled", st)
			}
		})
	}
}

// A retried claim with the same token fails with 410 after the profile is revoked (#3115).
func TestRealPostgresLeaseByTokenAfterProfileRevoked(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	if code, _ := e.claim(tok(1)); code != 200 {
		t.Fatalf("initial claim: %d", code)
	}
	e.exec(`UPDATE agent_profile_resources SET revoked = true`)
	if code, _ := e.claim(tok(1)); code != http.StatusGone {
		t.Fatalf("retry claim after profile revoke: got %d, want 410", code)
	}
}

// Rows from older versions (empty/malformed grant_hashes, missing grants,
// NULL submitted_spec or agent_profile_generation) fail closed on runtime paths (#3115).
func TestRealPostgresRuntimeFailsClosedOnOldRows(t *testing.T) {
	cases := []struct {
		name string
		sql  string
	}{
		{"empty grant_hashes", `UPDATE agent_profile_generations SET grant_hashes = '{}'::jsonb`},
		{"non-object grant_hashes", `UPDATE agent_profile_generations SET grant_hashes = '[]'::jsonb`},
		{"missing agent_profile_grants", `DELETE FROM agent_profile_grants`},
		{"null submitted_spec", `UPDATE runtime_jobs SET submitted_spec = NULL`},
		{"null agent_profile_generation", `UPDATE runtime_jobs SET agent_profile_generation = NULL`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newJobEnv(t)
			e.createJob(`{"kind":"review"}`)
			e.exec(tc.sql)
			if code, _ := e.claim(tok(1)); code != 204 {
				t.Fatalf("claim: got %d, want 204", code)
			}
		})
	}
}

// New wires devPublish from the cluster name: only dev-* publishes without
// approval; prod, an unknown cluster and an empty value fail closed.
func TestNewSetsDevPublishFromCluster(t *testing.T) {
	for cluster, want := range map[string]bool{"dev-gcp": true, "prod-gcp": false, "": false, "staging-gcp": false} {
		a, err := New(Config{Cluster: cluster, OperatorTeam: "team-b"})
		if err != nil {
			t.Fatalf("New(%q): %v", cluster, err)
		}
		if a.srv.devPublish != want {
			t.Errorf("cluster %q: devPublish = %v, want %v", cluster, a.srv.devPublish, want)
		}
	}
}

// A sandbox rejection reported on fail ends the job for good (#3566): no
// requeue, no new claim, a retry gets 410, and cancel does not hide it.
func TestRealPostgresSandboxRejectionEndsJob(t *testing.T) {
	rejected := func(l Lease) string {
		return `{"lease_id":"` + l.LeaseID + `","code":"` + codeSandboxRejected + `"}`
	}
	t.Run("final", func(t *testing.T) {
		e := newJobEnv(t)
		id := e.createJob(`{"kind":"review","on_expiry":"requeue","max_attempts":3}`)
		_, l := e.claim(tok(1))
		// The other runtime serves team-a too, so only the lease-owner check refuses it.
		e.exec(`UPDATE runtime_bindings SET teams = array_append(teams, 'team-a') WHERE client_id = $1`, secondRuntimeID)
		if rec := do(t, e.h, http.MethodPost, "/runtime/v1/fail", secondRuntimeID, rejected(l)); rec.Code != 404 {
			t.Fatalf("fail by another runtime: %d %s, want 404", rec.Code, rec.Body)
		}
		if st, _ := e.state(id); st != "leased" {
			t.Fatalf("state after foreign fail %s, want leased", st)
		}
		if rec := do(t, e.h, http.MethodPost, "/runtime/v1/fail", runtimeID, rejected(l)); rec.Code != 204 {
			t.Fatalf("fail: %d %s", rec.Code, rec.Body)
		}
		if rec := do(t, e.h, http.MethodPost, "/runtime/v1/fail", runtimeID, rejected(l)); rec.Code != 410 {
			t.Fatalf("repeat fail: %d, want 410", rec.Code)
		}
		e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second'`)
		if n, err := e.db.SweepLeases(context.Background()); err != nil || n != 0 {
			t.Fatalf("sweep: %d %v", n, err)
		}
		if c, _ := e.claim(tok(2)); c == 200 {
			t.Fatal("rejected job was claimed again")
		}
		if st, attempts := e.state(id); st != "failed" || attempts != 1 {
			t.Fatalf("state %s attempts %d, want failed 1", st, attempts)
		}
		var code string
		if err := e.db.pool.QueryRow(context.Background(), `SELECT detail->>'code' FROM audit_events WHERE action = 'job_failed' AND name = $1`, fmt.Sprintf("job/%d", id)).Scan(&code); err != nil || code != codeSandboxRejected {
			t.Fatalf("audit code %q %v", code, err)
		}
		wantStopped(t, e.db, id, "Failed", stopSandboxRejected, "System", "")
	})
	t.Run("beats cancel", func(t *testing.T) {
		e := newJobEnv(t)
		id := e.createJob(`{"kind":"review"}`)
		_, l := e.claim(tok(1))
		if err := e.command("team-a", "A111111", id, cmdCancel); err != nil {
			t.Fatalf("cancel: %v", err)
		}
		if rec := do(t, e.h, http.MethodPost, "/runtime/v1/fail", runtimeID, rejected(l)); rec.Code != 204 {
			t.Fatalf("fail: %d %s", rec.Code, rec.Body)
		}
		if st, _ := e.state(id); st != "failed" {
			t.Fatalf("state %s, want failed", st)
		}
		wantStopped(t, e.db, id, "Failed", stopSandboxRejected, "System", "")
	})
	t.Run("revoked profile stays failed", func(t *testing.T) {
		e := newJobEnv(t)
		id := e.createJob(`{"kind":"review"}`)
		_, l := e.claim(tok(1))
		e.exec(`UPDATE agent_profile_resources SET revoked = true`)
		if rec := do(t, e.h, http.MethodPost, "/runtime/v1/fail", runtimeID, rejected(l)); rec.Code != 204 {
			t.Fatalf("fail: %d %s", rec.Code, rec.Body)
		}
		if st, _ := e.state(id); st != "failed" {
			t.Fatalf("state %s, want failed", st)
		}
	})
	for name, stop := range map[string]func(e *jobEnv, id int64){
		"kill wins": func(e *jobEnv, id int64) {
			if err := e.command("team-a", "A111111", id, cmdKill); err != nil {
				t.Fatalf("kill: %v", err)
			}
		},
		"kill switch wins": func(e *jobEnv, _ int64) {
			if c := e.sw("A111111", "team:team-a", true, "x"); c != 204 {
				t.Fatalf("switch: %d", c)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newJobEnv(t)
			id := e.createJob(`{"kind":"review"}`)
			_, l := e.claim(tok(1))
			stop(e, id)
			if rec := do(t, e.h, http.MethodPost, "/runtime/v1/fail", runtimeID, rejected(l)); rec.Code != 204 {
				t.Fatalf("fail: %d %s", rec.Code, rec.Body)
			}
			if st, _ := e.state(id); st != "killed" {
				t.Fatalf("state %s, want killed", st)
			}
			var code string
			if err := e.db.pool.QueryRow(context.Background(), `SELECT detail->>'code' FROM audit_events WHERE action = 'job_killed' AND name = $1`, fmt.Sprintf("job/%d", id)).Scan(&code); err != nil || code != codeSandboxRejected {
				t.Fatalf("audit code %q %v", code, err)
			}
		})
	}
	t.Run("not on complete", func(t *testing.T) {
		e := newJobEnv(t)
		id := e.createJob(`{"kind":"review"}`)
		_, l := e.claim(tok(1))
		if rec := do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, rejected(l)); rec.Code != 400 {
			t.Fatalf("complete: %d, want 400", rec.Code)
		}
		if st, _ := e.state(id); st != "leased" {
			t.Fatalf("state %s, want leased", st)
		}
	})
}

// from principal_test.go
// autonomousStudio turns team-a/studio and its workload binding Autonomous, as published, so app jobs on it are live.
func (e *jobEnv) autonomousStudio() {
	e.t.Helper()
	e.exec(`UPDATE agent_profile_generations SET spec = jsonb_set(spec, '{principal}', '"Autonomous"') WHERE namespace = 'team-a' AND name = 'studio'`)
	e.exec(`UPDATE workload_binding_generations SET principal = 'Autonomous' WHERE namespace = 'team-a' AND name = 'studio'`)
	e.exec(`UPDATE workload_binding_workloads SET principal = 'Autonomous' WHERE namespace = 'team-a' AND name = 'studio'`)
}

// from principal_test.go
// appJob makes job id an Autonomous job ordered through team-a/studio's workload, live by ActiveLease's predicate.
func (e *jobEnv) appJob(id int64) {
	e.t.Helper()
	e.exec(`UPDATE runtime_jobs j SET principal = 'Autonomous', workload_client_id = w.client_id, workload_binding_uid = r.uid, workload_binding_generation = 1
		FROM workload_binding_resources r JOIN workload_binding_workloads w ON w.namespace = r.namespace AND w.name = r.name AND w.generation = 1
		WHERE r.namespace = 'team-a' AND r.name = 'studio' AND j.id = $1`, id)
}

// from principal_test.go
// leasedApp is leased for an app job on team-a/studio (appJob), made one before the claim.
func (e *jobEnv) leasedApp() (int64, string) {
	e.t.Helper()
	job := e.createJob(`{"kind":"review","max_attempts":1}`)
	e.appJob(job)
	c, l := e.claim(tok(int(job)))
	if c != http.StatusOK {
		e.t.Fatalf("claim: %d", c)
	}
	return job, l.LeaseID
}

// from stop_test.go
// A person's name comes from person_names; a switch after a person's kill keeps the person.
func TestRealPostgresStoppedByNameAndKillBeforeSwitch(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	e.exec(`INSERT INTO person_names (ident, name) VALUES ('A222222', 'Kari Nordmann')`)
	if err := e.db.SetJobCommand(context.Background(), caller{Ident: "A222222"}, "team-a", id, cmdKill, "stopp"); err != nil {
		t.Fatal(err)
	}
	if c := e.sw("B111111", "global", true, "incident"); c != 204 {
		t.Fatalf("switch: %d", c)
	}
	e.heartbeat(l.LeaseID)
	wantStopped(t, e.db, id, "Killed", stopKilled, "User", "stopp")
	if by := mustJob(t, e.db, id).Status.StoppedBy; by.DisplayName != "Kari Nordmann" {
		t.Errorf("displayName %q", by.DisplayName)
	}
}

// from stop_test.go
// A kill outranks an earlier cancel: the job ends killed, and the condition says Killed.
func TestRealPostgresKillOutranksCancel(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	if err := e.db.SetJobCommand(context.Background(), caller{Ident: "A111111"}, "team-a", id, cmdCancel, "first"); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetJobCommand(context.Background(), caller{Ident: "A222222"}, "team-a", id, cmdKill, "second"); err != nil {
		t.Fatal(err)
	}
	e.heartbeat(l.LeaseID)
	wantStopped(t, e.db, id, "Killed", stopKilled, "User", "second")
}

// from stop_test.go
// A job stopped before the stop was recorded keeps the state name and has no stoppedBy: nothing is guessed.
func TestRealPostgresOldStopRowShowsWhatIsKnown(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	e.exec(`UPDATE runtime_jobs SET state = 'killed', command = 'kill', stop = NULL WHERE id = $1`, id)
	_, j, err := scanJob(e.db.pool.QueryRow(context.Background(), `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), "team-a")
	if err != nil {
		t.Fatal(err)
	}
	if c := condOfV1(j.Status.Conditions, "Killed"); c.Reason != "Killed" || c.Message != "" || j.Status.StoppedBy != nil {
		t.Fatalf("old row: %+v %+v", c, j.Status.StoppedBy)
	}
}

// from stop_test.go
// A kill pending from before the stop was recorded is not blamed on a switch that is also on.
func TestRealPostgresOldKillNotBlamedOnSwitch(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	e.exec(`UPDATE runtime_jobs SET command = 'kill', stop = NULL WHERE id = $1`, id)
	if c := e.sw("B111111", "global", true, "incident"); c != 204 {
		t.Fatalf("switch: %d", c)
	}
	e.heartbeat(l.LeaseID)
	if j := mustJob(t, e.db, id); j.Status.StoppedBy != nil {
		t.Fatalf("old kill blamed on %+v", j.Status.StoppedBy)
	}
}

// from principal_test.go
// Threat 2: a person never orders with an Autonomous profile, from my-copilot or through an app.
func TestOrder_PersonOnAutonomous_403PrincipalMismatch(t *testing.T) {
	e := newApisEnv(t)
	liveBinding(t, e.db, "aksel-studio", "auto-b", "auto", "studio-api", appClientID)
	e.publishAutonomous("auto")
	e.wantReason(403, ReasonPrincipalMismatch, "POST", nsBase+"aksel-studio/agentjobs", person("A111111"), jobJSON("aksel-studio", "x", `,"agentProfile":{"namespace":"aksel-studio","name":"auto"}`))
	// An app bound only for «På vegne av team»: a person's token through it is 403, not 401.
	e.exec(`UPDATE workload_binding_workloads SET principal = 'Autonomous'`)
	e.wantReason(403, ReasonPrincipalMismatch, "POST", nsBase+"aksel-studio/agentjobs", delegated("A111111"), jobJSON("aksel-studio", "y", ""))
	if n := e.count(`SELECT count(*) FROM runtime_jobs`); n != 0 {
		t.Fatalf("%d jobs", n)
	}
}

// from principal_test.go
// Threats 3 and 8: the profile changes type between the checks and the insert; no job on the old type.
func TestOrder_RaceWithPrincipalPublish_NoOldJob(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "aksel-studio", "a", "", "Read")
	p := e.teamOK("a", e.putAutonomous("a"))
	orderHook = func() {
		e.want(200, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	}
	t.Cleanup(func() { orderHook = func() {} })
	e.wantReason(403, ReasonPrincipalMismatch, "POST", nsBase+"aksel-studio/agentjobs", person("A111111"), jobJSON("aksel-studio", "x", `,"agentProfile":{"namespace":"aksel-studio","name":"a"}`))
	if n := e.count(`SELECT count(*) FROM runtime_jobs`); n != 0 {
		t.Fatalf("%d jobs on the old type", n)
	}
}

// from principal_test.go
// Threat 8: publishing a type change cancels the profile's queued and leased jobs.
func TestPublish_PrincipalChange_CancelsNonFinal(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "aksel-studio", "a", "", "Read")
	e.want(201, "POST", nsBase+"aksel-studio/agentjobs", person("A111111"), jobJSON("aksel-studio", "x", `,"agentProfile":{"namespace":"aksel-studio","name":"a"}`))
	p := e.teamOK("a", e.putAutonomous("a"))
	e.want(200, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	if n := e.count(`SELECT count(*) FROM runtime_jobs WHERE state = 'cancelled' AND command = 'cancel'`); n != 1 {
		t.Fatalf("job not cancelled: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action = 'job_cancel' AND detail->>'reason' = $1`, ReasonProfilePrincipalChanged); n != 1 {
		t.Fatalf("cancel audit rows: %d", n)
	}
	var id int64
	_ = e.db.pool.QueryRow(context.Background(), `SELECT id FROM runtime_jobs`).Scan(&id)
	wantStopped(t, e.db, id, "Failed", ReasonProfilePrincipalChanged, "System", "")
}

// from principal_test.go
// Threat 11, Delegated half: a person's job is audited as User, never Application.
func TestAudit_DelegatedIsUser(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.want(201, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "x", ""))
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action = 'job_created' AND actor_kind = 'User' AND actor = 'A333333'`); n != 1 {
		t.Fatalf("job_created audited as User: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM runtime_jobs WHERE principal = 'Delegated' AND created_by_kind = 'User'`); n != 1 {
		t.Fatalf("job row: %d", n)
	}
}

// from principal_test.go
// Threat 8, round trip: a binding approved before the profile's last type change never serves again,
// even when the type changes back; the same spec again needs the team.
func TestWB_ApprovedBeforeTypeChange_Stale(t *testing.T) {
	e := newWBEnv(t)
	b := e.publishBinding("b", studioWL)
	via := "user:" + b.Status.Workloads[0].ClientID + ":A111111"
	e.want(201, "POST", nsBase+"aksel-studio/agentjobs", via, jobJSON("aksel-studio", "before", ""))
	e.exec(`UPDATE agent_profile_resources SET principal_changed_at = clock_timestamp() WHERE name = 'assistant'`)
	b = decodeWB(t, e.want(200, "GET", wbBase+"/b", person("A111111"), ""))
	if c := condOfV1(b.Status.Conditions, "Ready"); c.Status != "False" || c.Reason != ReasonProfilePrincipalChanged {
		t.Fatalf("stale binding Ready: %+v", c)
	}
	e.wantReason(401, ReasonUnknownClient, "POST", nsBase+"aksel-studio/agentjobs", via, jobJSON("aksel-studio", "x", ""))
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "assistant", studioWL)
	if b.Status.Pending == nil {
		t.Fatalf("the same spec after a type change published at once: %+v", b.Status)
	}
}

// from principal_test.go
// A type change never turns a kill into a cancel.
func TestPublish_PrincipalChange_KeepsKill(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "aksel-studio", "a", "", "Read")
	e.want(201, "POST", nsBase+"aksel-studio/agentjobs", person("A111111"), jobJSON("aksel-studio", "x", `,"agentProfile":{"namespace":"aksel-studio","name":"a"}`))
	e.exec(`UPDATE runtime_jobs SET state = 'leased', command = 'kill'`)
	p := e.teamOK("a", e.putAutonomous("a"))
	e.want(200, "POST", apBase+"/a/operatorapproval", appOpTok, teamBody(p.Status.Pending.Generation, p.Status.Pending.ContentHash))
	if n := e.count(`SELECT count(*) FROM runtime_jobs WHERE command = 'kill'`); n != 1 {
		t.Fatal("kill downgraded to cancel")
	}
}

// from identity_test.go
// New jobs carry {issuer, subject}, and a person's job keeps NULL, not ”
// (#2896). The backfill of rows from before 012 is covered in internal/store.
func TestRealPostgresIdentityIssuerSubject(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	var withOrderer, persons int

	// New writes: refused without an issuer, both forms with one.
	entraIssuer = ""
	e.want(503, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "refused", ""))
	entraIssuer = testIssuer
	e.want(201, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "first", ""))
	e.want(201, "POST", nsBase+"team-a/agentjobs", person("A111111"), jobJSON("team-a", "mine", studioRef))
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE name = 'first' AND orderer_issuer = $1 AND orderer_client = orderer_client_id AND orderer_sub = orderer_subject),
		count(*) FILTER (WHERE name = 'mine' AND orderer_issuer IS NULL AND orderer_client IS NULL AND orderer_sub IS NULL) FROM runtime_jobs`, testIssuer).Scan(&withOrderer, &persons); err != nil || withOrderer != 1 || persons != 1 {
		t.Fatalf("new jobs: delegated %d person %d %v", withOrderer, persons, err)
	}
	// The schema refuses a half identity and a verified row with none.
	for _, q := range []string{
		`UPDATE runtime_jobs SET orderer_sub = NULL WHERE name = 'first'`,
		`UPDATE runtime_jobs SET orderer_issuer = 'x' WHERE name = 'mine'`,
	} {
		if _, err := e.db.pool.Exec(ctx, q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
}

// from workloadbinding_test.go
// Threat 8: a binding revoked between the checks and the insert stops the
// order in its transaction. The M2M path from #3707 reuses this recheck.
func TestM2M_BindingRevokedInTx_Refused(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	orderHook = func() {
		if err := e.db.revokeWB(context.Background(), caller{Ident: "A222222"}, "owner", "team-a", "studio", "test"); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { orderHook = func() {} })
	e.wantReason(403, ReasonBindingNotReady, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "late", ""))
	var jobs int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM runtime_jobs`).Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("%d jobs after revocation: %v", jobs, err)
	}
}

// from workloadbinding_test.go
// Threat 9 (F148): a person outside the binding's team cannot order through its app.
func TestOrder_NotTeamMember_403(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.wantReason(403, ReasonNotTeamMember, "POST", nsBase+"team-a/agentjobs", delegated("B444444"), jobJSON("team-a", "x", ""))
	e.want(201, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "x", ""))
}

// from workloadbinding_test.go
// Delegated reads end once the binding's profile is revoked.
func TestOrder_DelegatedReadAfterProfileRevoked_404(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	base := nsBase + "team-a/agentjobs"
	e.want(201, "POST", base, delegated("A333333"), jobJSON("team-a", "app-job", ""))
	e.exec(`UPDATE agent_profile_resources SET revoked = true`)
	e.want(404, "GET", base, delegated("A333333"), "")
	e.want(404, "GET", base+"/app-job", delegated("A333333"), "")
	e.want(200, "GET", base, person("A111111"), "")
}

// from foreign_test.go
// R5: a non-member gets the same answer for another team's object as for one that does not exist,
// so nobody can probe names. NotTeamMember through a team's app (F148) is the one exception.
func TestRealPostgresForeignEqualsMissing(t *testing.T) {
	e := newWBEnv(t)
	e.srv.githubOrgID = testOrgID
	const ns = "aksel-studio"
	const ref = `,"agentProfile":{"namespace":"` + ns + `","name":"assistant"}`
	e.publish(ns, "x", "A111111", "search")
	e.publishBinding("x", studioWL)
	e.want(201, "POST", nsBase+ns+"/repositorybindings", person("A111111"), bindingJSON(ns, "x", 101, testOrgID))
	e.want(201, "POST", nsBase+ns+"/agentjobs", person("A111111"), jobJSON(ns, "x", ref))

	approve, reason := `{"generation":1,"contentHash":"x"}`, `{"reason":"probe"}`
	// Each route with a body its handler accepts, so the answer comes from the lookup, not the decoder.
	type route struct{ method, path, body string }
	groups := map[string]struct {
		existing string
		put      func(name string) string
		create   func(name string) string
		routes   []route
	}{
		"mcpservers": {"x", func(n string) string { return serverJSON(ns, n, "1", "search") }, func(n string) string { return serverJSON(ns, n, "", "search") },
			[]route{{"GET", "", ""}, {"GET", "/generations/1", ""}, {"POST", "/approval", approve}, {"POST", "/revocation", reason}, {"POST", "/rollback", `{"fromGeneration":1,"reason":"probe"}`}, {"GET", "/history", ""}}},
		"agentprofiles": {"assistant", func(n string) string { return profileJSON(ns, n, "1", ns+"/x=search") }, func(n string) string { return profileJSON(ns, n, "", ns+"/x=search") },
			[]route{{"GET", "", ""}, {"GET", "/generations/1", ""}, {"POST", "/approval", approve}, {"POST", "/revocation", reason}, {"GET", "/history", ""}}},
		"workloadbindings": {"x", func(n string) string { return wbJSON(n, "1", "assistant", studioWL) }, func(n string) string { return wbJSON(n, "", "assistant", studioWL) },
			[]route{{"GET", "", ""}, {"POST", "/approval", approve}, {"POST", "/revocation", reason}, {"GET", "/history", ""}}},
		"repositorybindings": {"x", func(n string) string { return bindingJSON(ns, n, 101, testOrgID) }, func(n string) string { return bindingJSON(ns, n, 102, testOrgID) },
			[]route{{"GET", "", ""}, {"DELETE", "", ""}, {"POST", "/approval", `{"generation":1}`}, {"POST", "/revocation", reason}}},
		"agentjobs": {"x", nil, func(n string) string { return jobJSON(ns, n, ref) },
			[]route{{"GET", "", ""}, {"POST", "/termination", `{"mode":"Kill"}`}}},
	}
	stranger := person("B444444")
	same := func(t *testing.T, what string, fc int, fb string, mc int, mb string) {
		t.Helper()
		if fc != 404 || !strings.Contains(fb, `"reason":"NotFound"`) || fc != mc || fb != mb {
			t.Errorf("%s: foreign %d %s, missing %d %s", what, fc, fb, mc, mb)
		}
	}
	for kind, g := range groups {
		t.Run(kind, func(t *testing.T) {
			routes := g.routes
			if g.put != nil {
				routes = append(routes, route{"PUT", "", ""})
			}
			for _, rt := range routes {
				call := func(name string) (int, string) {
					body := rt.body
					if rt.method == "PUT" {
						body = g.put(name)
					}
					code, out := e.do(rt.method, nsBase+ns+"/"+kind+"/"+name+rt.path, stranger, body)
					return code, maskName(t, out, name)
				}
				fc, fb := call(g.existing)
				mc, mb := call("does-not-exist")
				same(t, rt.method+" {name}"+rt.path, fc, fb, mc, mb)
			}
			fc, fb := e.do("GET", nsBase+ns+"/"+kind, stranger, "")
			mc, mb := e.do("GET", nsBase+"no-such-team/"+kind, stranger, "")
			same(t, "list", fc, fb, mc, mb)
			// Creating a taken name must not answer AlreadyExists to a stranger.
			fc, fb = e.do("POST", nsBase+ns+"/"+kind, stranger, g.create(g.existing))
			mc, mb = e.do("POST", nsBase+ns+"/"+kind, stranger, g.create("unused"))
			same(t, "create", fc, fb, mc, mb)
		})
	}
}

// from apis_writes_lists_test.go
func TestRealPostgresV1AuditRequest(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	h := e.srv.routes(testAuthz(t), adminID, apisTeams, nil)
	const actor = "A111111"
	for _, tc := range []struct {
		cluster, env, input, path, body, action string
	}{
		{"dev-gcp", "dev-gcp", "Fleet.2a_1-2", "mcpservers", serverJSON("team-a", "audit", "", "lookup"), "draft_submitted"},
		{"prod-gcp", "prod-gcp", "not valid", "agentjobs", jobJSON("team-a", "first", studioRef), "job_created"},
		{"other", "", "", "mcpservers", readServerJSON("team-a", "other", "", "", "lookup"), "draft_submitted"},
	} {
		t.Run(tc.cluster, func(t *testing.T) {
			e.srv.cluster = tc.cluster
			r := httptest.NewRequest(http.MethodPost, nsBase+"team-a/"+tc.path, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer "+person(actor))
			r.Header.Set("X-Correlation-ID", tc.input)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 201 {
				t.Fatalf("POST = %d: %s", w.Code, w.Body)
			}
			id := w.Header().Get("X-Correlation-ID")
			if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) || id == tc.input {
				t.Fatalf("unexpected response correlation ID %q", id)
			}
			var detail, oid string
			err := e.db.pool.QueryRow(t.Context(), `SELECT detail::text, actor_oid::text FROM audit_events WHERE action = $1 AND detail->>'correlationId' = $2`, tc.action, id).Scan(&detail, &oid)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(detail), &fields); err != nil {
				t.Fatal(err)
			}
			if tc.env == "" && fields["environment"] != nil || tc.env != "" && string(fields["environment"]) != fmt.Sprintf("%q", tc.env) {
				t.Fatalf("unexpected audit environment: %s", fields["environment"])
			}
			if oid != testOid(actor) || strings.Contains(detail, oid) {
				t.Fatal("actor oid must appear only in its dedicated column")
			}
		})
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	r := httptest.NewRequest(http.MethodPut, nsBase+"team-a/mcpservers/other", strings.NewReader(readServerJSON("team-a", "other", "", "", "lookup")))
	r.Header.Set("Authorization", "Bearer "+person(actor))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	id := w.Header().Get("X-Correlation-ID")
	if w.Code != 409 || id == "" || !strings.Contains(logs.String(), `"msg":"v1alpha1 write rejected"`) || !strings.Contains(logs.String(), `"correlationId":"`+id+`"`) {
		t.Fatalf("rejected PUT = %d, correlation ID %q, logs %s", w.Code, id, &logs)
	}
}

// from auditlog_test.go
// Each writer records who acted: a person with the token's azp, a runtime as
// Application.
func TestRealPostgresAuditActorKindAndClientID(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	if err := e.db.SeedRuntimeBindings(ctx, map[string][]string{"rt-1": {"team-a"}}); err != nil {
		t.Fatal(err)
	}
	lines := captureAuditLines(t)
	e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), serverJSON("team-a", "draft", "", "search"))
	id, jobErr := createTestJob(ctx, e.db, "A111111", "team-a", CreateJobRequest{Kind: "k", Params: json.RawMessage("{}"), OnExpiry: "requeue", MaxAttempts: 3})
	if jobErr != nil {
		t.Fatal(jobErr)
	}
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	bindStudio(t, e.db, id)
	if l, err := e.db.Claim(ctx, "rt-1", "tok-1", time.Minute); err != nil || l == nil {
		t.Fatalf("claim: %v %v", l, err)
	}
	want := map[string][2]string{
		"job_created": {"user", ""},
		"job_claimed": {"application", ""},
	}
	got := map[string][2]string{}
	for _, l := range lines() {
		s := l["subject"].(map[string]any)
		got[l["action"].(map[string]any)["name"].(string)] = [2]string{s["type"].(string), s["properties"].(map[string]any)["client_id"].(string)}
	}
	for a, w := range want {
		if got[a] != w {
			t.Errorf("%s: subject type, client_id = %v, want %v", a, got[a], w)
		}
	}
	var created [2]string
	for a, v := range got {
		if a != "job_created" && a != "job_claimed" {
			created = v
		}
	}
	if created != [2]string{"user", adminID} {
		t.Errorf("v1 create: subject type, client_id = %v, want user, %s", created, adminID)
	}
	var stored string
	if err := e.db.pool.QueryRow(ctx, `SELECT actor_client_id FROM audit_events WHERE actor = 'A111111' AND resource_kind IS NOT NULL`).Scan(&stored); err != nil || stored != adminID {
		t.Errorf("stored actor_client_id = %q, %v", stored, err)
	}
}

// from killswitch_test.go
func TestRealPostgresOperatorKillSwitch(t *testing.T) {
	e := newOperatorEnv(t)
	op := groupTok(adminID, "C111111", "11111111-1111-4111-8111-111111111111", operatorGroupID)
	wrong := groupTok(adminID, "D111111", "11111111-1111-4111-8111-111111111111")
	none := groupTok(adminID, "D111111")
	otherApp := groupTok("55555555-5555-4555-8555-555555555555", "C111111", operatorGroupID)
	engage := apisPrefix + "/killswitches/global/engage"
	release := apisPrefix + "/killswitches/global/release"
	reason := `{"reason":"drill"}`

	for name, tc := range map[string]struct {
		tok  string
		want int
	}{
		"wrong group":        {wrong, 403},
		"no groups claim":    {none, 403},
		"other app":          {otherApp, 401},
		"no token":           {"", 401},
		"extra admin client": {groupTok(extraOperatorAdmin, "C111111", operatorGroupID), 401},
		"app token":          {claimsTok(map[string]any{"idtyp": "app"}, adminID, "C111111", operatorGroupID), 401},
		"guest":              {claimsTok(map[string]any{"acct": 1}, adminID, "C111111", operatorGroupID), 401},
		"no oid":             {claimsTok(map[string]any{"oid": nil}, adminID, "C111111", operatorGroupID), 401},
		"groups not a list":  {claimsTok(map[string]any{"groups": operatorGroupID}, adminID, "C111111"), 503},
	} {
		if c := do(t, e.h, http.MethodPost, engage, tc.tok, reason).Code; c != tc.want {
			t.Errorf("engage, %s: %d, want %d", name, c, tc.want)
		}
	}
	var n int
	_ = e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM runtime_kill_switches`).Scan(&n)
	if n != 0 {
		t.Fatalf("a refused engage set %d switches", n)
	}
	if c := do(t, e.h, http.MethodPost, engage, op, `{}`).Code; c != 400 {
		t.Errorf("engage without reason: %d", c)
	}
	queued := e.queueRun("team-a", "s1", time.Hour)
	for range 2 { // engage is idempotent: a second operator never gets 409
		if rec := do(t, e.h, http.MethodPost, engage, op, reason); rec.Code != 200 {
			t.Fatalf("engage: %d %s", rec.Code, rec.Body)
		}
	}
	if st, _ := e.state(queued); st != "cancelled" {
		t.Errorf("queued job after engage: %s", st)
	}
	e.queueRun("team-a", "s1", time.Hour)
	if c, _ := e.claim(tok(1)); c != 204 {
		t.Errorf("claim under the global switch: %d", c)
	}
	if c := do(t, e.h, http.MethodPost, release, wrong, reason).Code; c != 403 {
		t.Errorf("release without the group: %d", c)
	}
	rec := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", op, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"scope":"global"`) || !strings.Contains(rec.Body.String(), `"setBy":{"kind":"User","team":"team-b"}`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if c := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", wrong, "").Code; c != 403 {
		t.Errorf("list without the group: %d", c)
	}

	// The operator group sets a team switch.
	if c := do(t, e.h, http.MethodPost, apisPrefix+"/namespaces/team-a/killswitches/team/engage", op, reason).Code; c != 200 {
		t.Fatalf("team engage: %d", c)
	}
	// Each request uses its own namespace: a second team must not hit the first team's switch.
	if c := do(t, e.h, http.MethodPost, apisPrefix+"/namespaces/team-c/killswitches/team/engage", op, reason).Code; c != 200 {
		t.Fatalf("second team engage: %d", c)
	}
	if body := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", op, "").Body.String(); !strings.Contains(body, `"scope":"team:team-c"`) || !strings.Contains(body, `"scope":"team:team-a"`) {
		t.Errorf("second team switch missing: %s", body)
	}
	if c := do(t, e.h, http.MethodPost, apisPrefix+"/namespaces/team-c/killswitches/team/release", op, reason).Code; c != 200 {
		t.Fatalf("second team release: %d", c)
	}
	for _, p := range []string{release, apisPrefix + "/namespaces/team-a/killswitches/team/release"} {
		if c := do(t, e.h, http.MethodPost, p, op, `{"reason":"done"}`).Code; c != 200 {
			t.Fatalf("release %s: %d", p, c)
		}
	}
	if rec := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", op, ""); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("list after release: %s", rec.Body)
	}
	var oid, kind, client string
	_ = e.db.pool.QueryRow(context.Background(), `SELECT actor_oid::text, actor_kind, actor_client_id FROM audit_events WHERE action = 'kill_switch' ORDER BY id LIMIT 1`).Scan(&oid, &kind, &client)
	if oid != testOid("C111111") || kind != "User" || client != adminID {
		t.Errorf("audit oid %q kind %q client %q", oid, kind, client)
	}
}

// from killswitch_test.go
// Break-glass: the role may only call the function, which only turns on.
func TestRealPostgresBreakGlassOnlyEngages(t *testing.T) {
	e := newOperatorEnv(t)
	ctx := context.Background()
	queued := e.queueRun("team-a", "s1", time.Hour)
	asBreakGlass := func(sql string, args ...any) error {
		tx, err := e.db.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err = tx.Exec(ctx, `SET LOCAL ROLE fleet_break_glass`); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, sql, args...); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	for _, bad := range [][]any{{"team:Bad", "C111111", "x"}, {"global", "nobody", "x"}, {"global", "C111111", " "}} {
		if err := asBreakGlass(`SELECT fleet_break_glass_engage($1, $2, $3)`, bad...); err == nil {
			t.Errorf("break-glass accepted %v", bad)
		}
	}
	// A temp table the caller makes must not stand in for the real one under SECURITY DEFINER.
	if err := asBreakGlass(`CREATE TEMP TABLE runtime_kill_switches (scope TEXT PRIMARY KEY, reason TEXT, set_by TEXT, set_by_operator BOOLEAN) ON COMMIT DROP; SELECT fleet_break_glass_engage('team:shadow', 'C111111', 'x')`); err != nil {
		t.Fatalf("break-glass with a temp table: %v", err)
	}
	var shadow int
	_ = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM public.runtime_kill_switches WHERE scope = 'team:shadow'`).Scan(&shadow)
	if shadow != 1 {
		t.Errorf("break-glass wrote to the caller's temp table")
	}
	e.exec(`DELETE FROM runtime_kill_switches`)
	if err := asBreakGlass(`SELECT fleet_break_glass_engage('global', 'C111111', 'my-copilot down')`); err != nil {
		t.Fatalf("break-glass engage: %v", err)
	}
	for _, sql := range []string{
		`DELETE FROM runtime_kill_switches`,
		`UPDATE runtime_kill_switches SET scope = 'team:x'`,
		`INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('team:y', 'r', 'C111111')`,
		`SELECT 1 FROM runtime_jobs`,
	} {
		if err := asBreakGlass(sql); err == nil {
			t.Errorf("break-glass may run %q", sql)
		}
	}
	if st, _ := e.state(queued); st != "cancelled" {
		t.Errorf("queued job after break-glass: %s", st)
	}
	wantStopped(t, e.db, queued, "Failed", stopKillSwitch, "System", "my-copilot down")
	e.queueRun("team-a", "s1", time.Hour)
	if c, _ := e.claim(tok(1)); c != 204 {
		t.Errorf("claim after break-glass: %d", c)
	}
	var via, actor string
	_ = e.db.pool.QueryRow(ctx, `SELECT detail->>'via', actor FROM audit_events WHERE action = 'kill_switch'`).Scan(&via, &actor)
	if via != "break-glass" || actor != "C111111" {
		t.Errorf("audit via=%q actor=%q", via, actor)
	}
	// Only the operator group releases a break-glass stop.
	if c := do(t, e.h, http.MethodPost, apisPrefix+"/killswitches/global/release", groupTok(adminID, "A111111", "11111111-1111-4111-8111-111111111111"), `{"reason":"over"}`).Code; c != 403 {
		t.Errorf("release without the group: %d", c)
	}
	if c := do(t, e.h, http.MethodPost, apisPrefix+"/killswitches/global/release", groupTok(adminID, "C111111", operatorGroupID), `{"reason":"over"}`).Code; c != 200 {
		t.Errorf("operator release: %d", c)
	}
}

// from runtimebinding_test.go
func TestRealPostgresBindingFourEyes(t *testing.T) {
	e := newBindingEnv(t)
	id := e.queueRun("team-a", "s1", time.Hour)
	if code, _ := e.propose("C111111", "rt", otherRuntimeID, `["team-a"]`); code != http.StatusUnprocessableEntity {
		t.Fatalf("client outside the manifest: %d, want 422", code)
	}
	code, b := e.propose("C111111", "rt", runtimeID, `["team-a","team-a"]`)
	if code != http.StatusCreated || b.Status.Phase != "proposed" || len(b.Spec.Teams) != 1 {
		t.Fatalf("propose: %d %+v", code, b)
	}
	if c, _ := e.claim(tok(1)); c != http.StatusForbidden {
		t.Fatalf("claim on a proposal: %d, want 403", c)
	}
	if c := e.decide("C111111", "rt", "approval", `{"generation":1}`); c != http.StatusForbidden {
		t.Fatalf("self-approval: %d, want 403", c)
	}
	// The proposer's NAVident under another oid is still the proposer (W7, #3760).
	if rec := do(t, e.h, http.MethodPost, bindingsPath+"/rt/approval", claimsTok(map[string]any{"oid": testOid("Z999999")}, adminID, "C111111", operatorGroupID), `{"generation":1}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ReasonSelfApproval) {
		t.Fatalf("self-approval under another oid: %d %s", rec.Code, rec.Body.String())
	}
	if c := e.decide("D222222", "rt", "approval", `{"generation":2}`); c != http.StatusConflict {
		t.Fatalf("approval of another generation: %d, want 409", c)
	}
	if c, _ := e.propose("D222222", "rt", runtimeID, `["team-a"]`); c != http.StatusConflict {
		t.Fatalf("propose over a live binding: %d, want 409", c)
	}
	if c := e.decide("D222222", "rt", "approval", `{"generation":1}`); c != http.StatusOK {
		t.Fatalf("approval: %d", c)
	}
	code, l := e.claim(tok(1))
	if code != http.StatusOK || l.JobID != id {
		t.Fatalf("claim after approval: %d", code)
	}
	if c := e.decide("D222222", "rt", "revocation", `{}`); c != http.StatusOK {
		t.Fatalf("revocation: %d", c)
	}
	// The route refuses every runtime call once the binding is gone, not only claims.
	if code, _ := e.heartbeat(l.LeaseID); code != http.StatusForbidden {
		t.Fatalf("heartbeat after revocation: %d, want 403", code)
	}
	if code, _ := e.claim(tok(2)); code != http.StatusForbidden {
		t.Fatalf("claim after revocation: %d, want 403", code)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action LIKE 'runtime_binding_%' AND actor_oid IS NOT NULL`); n != 3 {
		t.Fatalf("audit rows: %d, want 3", n)
	}
	// A revoked binding may be proposed again; the generation moves on.
	if code, b := e.propose("C111111", "rt", runtimeID, `["team-a"]`); code != http.StatusCreated || b.Metadata.Generation != 2 {
		t.Fatalf("propose again: %d %+v", code, b)
	}
	// The proposer still cannot approve, but may revoke their own proposal.
	if c := e.decide("C111111", "rt", "approval", `{"generation":2}`); c != http.StatusForbidden {
		t.Fatalf("self-approval of generation 2: %d, want 403", c)
	}
	if c := e.decide("C111111", "rt", "revocation", `{}`); c != http.StatusOK {
		t.Fatalf("proposer revocation: %d, want 200", c)
	}
}

// from runtimebinding_test.go
// Heartbeat, a claim retry and the lease lookup each recheck the binding against the job's team:
// a narrower binding stops them even though the client still has an approved binding.
func TestRealPostgresNarrowedBindingStopsLease(t *testing.T) {
	e, l, token := claimedLeaseForLookup(t)
	e.exec(`UPDATE runtime_bindings SET teams = '{team-b}' WHERE client_id = $1`, runtimeID)
	if code, _ := e.heartbeat(l.LeaseID); code != http.StatusForbidden {
		t.Fatalf("heartbeat for a team outside the binding: %d, want 403", code)
	}
	if code, _ := e.claim(token); code != http.StatusForbidden {
		t.Fatalf("claim retry for a team outside the binding: %d, want 403", code)
	}
	if r := lookupLease(t, e.h, l.JobID, runtimeGatewayID); r.Code != http.StatusNotFound {
		t.Fatalf("lease lookup for a team outside the binding: %d, want 404", r.Code)
	}
}

// from db_test.go
func waitForBlockedBackend(t *testing.T, db *DB, blocker uint32, done <-chan struct{}) uint32 {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var pid uint32
		if err := db.pool.QueryRow(ctx, `SELECT COALESCE(min(pid), 0) FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND $1::bigint = ANY(pg_blocking_pids(pid))`, int64(blocker)).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		if pid != 0 {
			return pid
		}
		select {
		case <-done:
			return 0
		case <-ctx.Done():
			t.Fatal("request never reached the expected PostgreSQL lock")
		case <-ticker.C:
		}
	}
}

// from fixtures_test.go
const studioRef = `,"agentProfile":{"namespace":"team-a","name":"studio"}`

// from fixtures_test.go
const ordererPath = "/internal/v1/runtime/orderertokens"

// from runtimebinding_test.go
func (e *jobEnv) propose(ident, name, client, teams string) (int, runtimeBinding) {
	e.t.Helper()
	rec := do(e.t, e.h, http.MethodPost, bindingsPath, opTok(ident), `{"metadata":{"name":"`+name+`"},"spec":{"clientID":"`+client+`","teams":`+teams+`}}`)
	var b runtimeBinding
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	return rec.Code, b
}

// from stop_test.go
// wantStopped checks job id as the API renders it: the true condition typ with reason cause and
// message, and stoppedBy of kind; an ident or oid in stoppedBy fails (#3757).
func wantStopped(t *testing.T, db *DB, id int64, typ, cause, kind, message string) {
	t.Helper()
	ctx := context.Background()
	var team string
	if err := db.pool.QueryRow(ctx, `SELECT team FROM runtime_jobs WHERE id = $1`, id).Scan(&team); err != nil {
		t.Fatal(err)
	}
	_, j, err := scanJob(db.pool.QueryRow(ctx, `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), team)
	if err != nil {
		t.Fatal(err)
	}
	c := condOfV1(j.Status.Conditions, typ)
	if c.Status != "True" || c.Reason != cause || c.Message != message {
		t.Errorf("job %d %s: %+v, want reason %s message %q", id, typ, c, cause, message)
	}
	for _, o := range j.Status.Conditions {
		// Cancelled and Killed are also the state names every condition carries.
		if o.Status != "True" && o.Reason == cause && cause != stopCancelled && cause != stopKilled {
			t.Errorf("job %d: false condition %s carries the cause", id, o.Type)
		}
	}
	by := j.Status.StoppedBy
	if by == nil || by.Kind != kind {
		t.Fatalf("job %d stoppedBy %+v, want kind %s", id, by, kind)
	}
	if kind != "System" && by.Team != team {
		t.Errorf("job %d stoppedBy team %q, want %q", id, by.Team, team)
	}
	noIdentInActor(t, by)
}

// from stop_test.go
// identLike is a NAVident, or the oid prefix the test tokens carry (clientID is an app's id, not an oid).
func mustJob(t *testing.T, db *DB, id int64) AgentJob {
	t.Helper()
	_, j, err := scanJob(db.pool.QueryRow(context.Background(), `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), "team-a")
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// from workloadbinding_test.go
// narrowedGen adds generation published+1 to the job's binding: a copy of the
// published one, with its workloads only when keep is set.
func narrowedGen(keep bool) string {
	sql := `INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind)
		SELECT g.namespace, g.name, g.generation + 1, g.spec, g.spec_hash, false, g.submitted_by, g.submitted_by_kind
		FROM workload_binding_generations g JOIN workload_binding_resources r ON r.namespace = g.namespace AND r.name = g.name AND r.published_generation = g.generation;`
	if keep {
		sql += `INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at)
			SELECT w.namespace, w.name, w.generation + 1, w.cluster, w.workload_namespace, w.app, w.client_id, w.verified_at
			FROM workload_binding_workloads w WHERE w.live;`
	}
	return sql
}
