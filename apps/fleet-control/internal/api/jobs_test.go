package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/multitracer"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/navikt/copilot/fleet-control/internal/metrics"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

const (
	runtimeID      = "55555555-5555-5555-5555-555555555555"
	otherRuntimeID = "66666666-6666-6666-6666-666666666666"
	// secondRuntimeID is allowlisted too, for team-b, and holds no lease.
	secondRuntimeID = "77777777-7777-7777-7777-777777777777"
)

func testRuntimeAuth(t *testing.T) *runtimeAuth {
	t.Helper()
	ra, err := newRuntimeAuth(testAuthz(t), runtimeID+"=team-a,"+secondRuntimeID+"=team-b", "")
	if err != nil || ra == nil {
		t.Fatalf("runtime auth: %v", err)
	}
	ra.wait = 0 // claims answer at once in tests
	return ra
}

func TestRuntimeAuthConfig(t *testing.T) {
	a := testAuthz(t)
	if ra, err := newRuntimeAuth(a, " , ", ""); err != nil || ra != nil {
		t.Errorf("unset allowlist must leave the routes off: %v %v", ra, err)
	}
	for _, ids := range []string{runtimeID, runtimeID + "=", runtimeID + "=team-a|", runtimeID + "=Team_A"} {
		if _, err := newRuntimeAuth(a, ids, ""); err == nil {
			t.Errorf("%q: a runtime without valid teams must be refused", ids)
		}
	}
	if _, err := newRuntimeAuth(a, gatewayID+"=team-a", ""); err == nil {
		t.Error("a runtime id equal to another caller must be refused")
	}
	for _, ttl := range []string{"5s", "1h", "sixty"} {
		if _, err := newRuntimeAuth(a, runtimeID+"=team-a", ttl); err == nil {
			t.Errorf("ttl %q: want error", ttl)
		}
	}
	if ra, err := newRuntimeAuth(a, runtimeID+"=team-a|team-b,"+otherRuntimeID+"=team-c", "90s"); err != nil || ra.ttl != 90*time.Second || len(ra.allow) != 2 || len(ra.allow[runtimeID]) != 2 {
		t.Errorf("valid config: %+v %v", ra, err)
	}
	if ra, _ := newRuntimeAuth(a, runtimeID+"=team-a", ""); ra.ttl != defaultLeaseTTL {
		t.Errorf("default ttl: %v", ra.ttl)
	}
}

func TestRuntimeGuardsFailClosed(t *testing.T) {
	srv := newServer() // no database
	h := srv.routes(testAuthz(t), "", nil, testRuntimeAuth(t))
	body := `{"claim_token":"aaaaaaaaaaaaaaaa"}`
	cases := map[string]struct {
		h    http.Handler
		tok  string
		want int
	}{
		"routes off":        {srv.routes(testAuthz(t), "", nil, nil), runtimeID, 404},
		"no token":          {h, "", 401},
		"user token":        {h, "user:" + runtimeID + ":A111111", 401},
		"inactive":          {h, "inactive", 401},
		"texas fails":       {h, "texas-500", 503},
		"azp not allowed":   {h, otherRuntimeID, 403},
		"gateway not here":  {h, gatewayID, 403},
		"wrong aud":         {h, `claims:{"idtyp":"app","azp":"` + runtimeID + `","aud":"other"}`, 401},
		"wrong iss":         {h, `claims:{"idtyp":"app","azp":"` + runtimeID + `","iss":"other"}`, 401},
		"no aud":            {h, `claims:{"idtyp":"app","azp":"` + runtimeID + `","aud":"omit"}`, 401},
		"no iss":            {h, `claims:{"idtyp":"app","azp":"` + runtimeID + `","iss":"omit"}`, 401},
		"database down":     {h, runtimeID, 503},
		"allowlisted works": {h, runtimeID, 503},
	}
	for name, c := range cases {
		if rec := do(t, c.h, http.MethodPost, "/runtime/v1/claim", c.tok, body); rec.Code != c.want {
			t.Errorf("%s: got %d, want %d (%s)", name, rec.Code, c.want, rec.Body)
		}
	}
}

// The long-poll must outlive ReadTimeout: it bounds reading the request, not
// the response.
func TestLongPollOutlivesReadTimeout(t *testing.T) {
	ctxErr := make(chan error, 1)
	hs := newHTTPServer("0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(600 * time.Millisecond)
		ctxErr <- r.Context().Err()
		_, _ = io.WriteString(w, "job")
	}))
	if hs.WriteTimeout != 0 && hs.WriteTimeout <= claimWait+5*time.Second {
		t.Fatalf("WriteTimeout %v would cut the claim long-poll", hs.WriteTimeout)
	}
	hs.ReadTimeout = 200 * time.Millisecond // stands in for 30 s
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = hs.Serve(ln) }()
	t.Cleanup(func() { _ = hs.Close() })
	resp, err := http.Post("http://"+ln.Addr().String(), "application/json", nil) //nolint:noctx // test
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, _ := io.ReadAll(resp.Body)
	if string(got) != "job" || <-ctxErr != nil {
		t.Errorf("long-poll cut: %q", got)
	}
}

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
	e.exec(`INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, entra_client_id, submitted_by, submitted_by_kind,
		approved_at, expires_at, identity_verified_at, grant_hashes)
		SELECT namespace, name, 2, spec, 'v1:y', entra_client_id, submitted_by, submitted_by_kind, now(), now() + interval '1 day', now(), grant_hashes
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

func TestRealPostgresHeartbeatAfterGenerationReplaced(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	e.replaceGen1()
	if code, cmd := e.heartbeat(l.LeaseID); code != 200 || cmd != cmdCancel {
		t.Fatalf("heartbeat on a replaced generation: %d %s", code, cmd)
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
func (e *jobEnv) sw(ident, scope string, on bool, reason string, byOperator bool) int {
	e.t.Helper()
	err := e.db.SetKillSwitch(context.Background(), caller{Ident: ident}, scope, on, reason, byOperator)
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

func tok(i int) string { return fmt.Sprintf("claim-token-%04d", i) }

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

func TestRealPostgresKillSwitches(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	queued := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	if c := e.sw("A111111", "team:team-a", true, "incident", false); c != 204 {
		t.Fatalf("team switch: %d", c)
	}
	if st, _ := e.state(queued); st != "cancelled" {
		t.Errorf("queued job after team switch: %s, want cancelled", st)
	}
	if got := fmt.Sprint(e.audit(queued)); got != "[job_created job_cancel]" {
		t.Errorf("queued job audit: %s", got)
	}
	if c, cmd := e.heartbeat(l.LeaseID); c != 200 || cmd != cmdKill {
		t.Errorf("team switch delivery: %d %s", c, cmd)
	}
	if c, _ := e.claim(tok(2)); c != 204 {
		t.Errorf("claim while team switch on: %d", c)
	}
	if c := e.sw("A111111", "team:team-a", false, "", false); c != 204 {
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
	if c := e.sw("B111111", "global", true, "incident", true); c != 204 {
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
}

// stubRuntime is the runtime side of the contract, as fleet-runtime must
// implement it. The job's context ends on cancel, kill or 410, and on a local
// deadline that a timer enforces even while a heartbeat hangs. The deadline is
// the monotonic send time of the acked request plus lease_ttl_seconds; each
// heartbeat is bounded by the time left, and a late ack is ignored. sent is
// when the claim request was sent.
func stubRuntime(parent context.Context, sent time.Time, ttl, every time.Duration, heartbeat func(context.Context) (HeartbeatResponse, error)) context.Context {
	job, stop := context.WithCancel(parent)
	deadline := sent.Add(ttl)
	timer := time.AfterFunc(time.Until(deadline), stop) // independent of the heartbeat loop
	go func() {
		defer stop()
		defer timer.Stop()
		for {
			select {
			case <-job.Done():
				return
			case <-time.After(every):
			}
			sentAt := time.Now()
			hctx, cancel := context.WithDeadline(job, deadline)
			hb, err := heartbeat(hctx)
			cancel()
			if apiErr, ok := errors.AsType[*apiError](err); ok && apiErr.code == http.StatusGone {
				return
			}
			if err != nil || !time.Now().Before(deadline) {
				continue // no ack, or a late one: the deadline stays
			}
			if hb.Command != cmdContinue {
				return
			}
			deadline = sentAt.Add(time.Duration(hb.LeaseTTLSeconds) * time.Second)
			timer.Reset(time.Until(deadline))
		}
	}()
	return job
}

func TestStubRuntimeStopsWhileHeartbeatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var requestDeadline time.Time
		release := make(chan struct{})
		defer close(release)
		job := stubRuntime(t.Context(), start, 5*time.Second, 2*time.Second, func(ctx context.Context) (HeartbeatResponse, error) {
			requestDeadline, _ = ctx.Deadline()
			<-release // transport hangs despite cancellation
			return HeartbeatResponse{Command: cmdContinue, LeaseTTLSeconds: 60}, nil
		})
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if want := start.Add(5 * time.Second); !requestDeadline.Equal(want) {
			t.Errorf("heartbeat deadline = %v, want %v", requestDeadline, want)
		}
		if job.Err() == nil {
			t.Error("job kept running after the lease expired while the heartbeat hung")
		}
	})
}

func TestStubRuntimeAnchorsToSendTime(t *testing.T) {
	// The claim was sent 900 ms before the answer arrived: 1 s TTL leaves 100 ms.
	start := time.Now()
	job := stubRuntime(context.Background(), start.Add(-900*time.Millisecond), time.Second, time.Hour, nil)
	select {
	case <-job.Done():
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Errorf("deadline counted from receipt: %v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("job outlived its lease")
	}
}

func TestStubRuntimeIgnoresLateAck(t *testing.T) {
	start := time.Now()
	job := stubRuntime(context.Background(), start, 200*time.Millisecond, 10*time.Millisecond, func(context.Context) (HeartbeatResponse, error) {
		time.Sleep(300 * time.Millisecond) // the ack lands after the deadline
		return HeartbeatResponse{Command: cmdContinue, LeaseTTLSeconds: 60}, nil
	})
	time.Sleep(600 * time.Millisecond)
	if job.Err() == nil {
		t.Error("a late ack revived the job")
	}
}

func TestStubRuntimeAnchorsHeartbeatRenewalToSendTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		job := stubRuntime(t.Context(), time.Now(), 8*time.Second, time.Second, func(ctx context.Context) (HeartbeatResponse, error) {
			attempts++
			if attempts == 1 {
				time.Sleep(3 * time.Second)
				return HeartbeatResponse{Command: cmdContinue, LeaseTTLSeconds: 10}, nil
			}
			<-ctx.Done()
			return HeartbeatResponse{}, ctx.Err()
		})
		// Sent at +1s, received at +4s. The renewed lease ends at +11s.
		time.Sleep(11*time.Second - time.Nanosecond)
		synctest.Wait()
		if job.Err() != nil {
			t.Fatal("job stopped before the renewed lease expired")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if job.Err() == nil {
			t.Fatal("job outlived heartbeat send time plus remaining lease")
		}
	})
}

func TestStubRuntimeStopsOnHeartbeatGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		job := stubRuntime(t.Context(), time.Now(), time.Minute, time.Second, func(context.Context) (HeartbeatResponse, error) {
			attempts++
			return HeartbeatResponse{}, refuse(http.StatusGone, ReasonLeaseEnded, "lease ended")
		})
		time.Sleep(time.Second)
		synctest.Wait()
		if job.Err() == nil || attempts != 1 {
			t.Fatalf("after the first heartbeat: job error = %v, attempts = %d, want canceled after one attempt", job.Err(), attempts)
		}
	})
}

func TestStubRuntimeStopsWithoutHeartbeatAck(t *testing.T) {
	start := time.Now()
	job := stubRuntime(context.Background(), start, 300*time.Millisecond, 50*time.Millisecond, func(context.Context) (HeartbeatResponse, error) {
		return HeartbeatResponse{}, io.ErrUnexpectedEOF // fleet-control unreachable
	})
	select {
	case <-job.Done():
		if d := time.Since(start); d > time.Second {
			t.Errorf("stopped late: %v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("job kept running without a heartbeat ack")
	}
}

func TestStubRuntimeStopsOnKill(t *testing.T) {
	job := stubRuntime(context.Background(), time.Now(), time.Minute, 10*time.Millisecond, func(context.Context) (HeartbeatResponse, error) {
		return HeartbeatResponse{Command: cmdKill}, nil
	})
	select {
	case <-job.Done():
	case <-time.After(time.Second):
		t.Fatal("job kept running after kill")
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

func TestSweepIntervalFromEnv(t *testing.T) {
	if d, err := sweepIntervalFromEnv(); err != nil || d != 15*time.Second {
		t.Errorf("default: %v %v", d, err)
	}
	for _, v := range []string{"500ms", "1h", "x"} {
		t.Setenv("FLEET_RUNTIME_SWEEP_INTERVAL", v)
		if _, err := sweepIntervalFromEnv(); err == nil {
			t.Errorf("%q: want error", v)
		}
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
	if c := e.sw("A111111", "team:team-a", true, "x", false); c != 204 {
		t.Fatalf("switch: %d", c)
	}
	_ = do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, `{"lease_id":"`+l.LeaseID+`","code":"ok"}`)
	if st, _ := e.state(id); st != "killed" {
		t.Errorf("kill switch: state %s, want killed", st)
	}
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

// The operator team may switch off another team; that team cannot turn the
// switch back on by itself, nor downgrade it by setting it again (#2854).
func TestRealPostgresKillSwitchOperatorSetStays(t *testing.T) {
	e := newJobEnv(t) // operator team is team-b
	if c := e.sw("B111111", "team:team-a", true, "incident", true); c != 204 {
		t.Fatalf("operator sets team-a: %d", c)
	}
	readSwitch := func() (reason, setBy string, setAt time.Time, byOp bool) {
		t.Helper()
		if err := e.db.pool.QueryRow(context.Background(),
			`SELECT reason, set_by, set_at, set_by_operator FROM runtime_kill_switches WHERE scope = 'team:team-a'`,
		).Scan(&reason, &setBy, &setAt, &byOp); err != nil {
			t.Fatalf("read switch: %v", err)
		}
		return
	}
	_, _, opSetAt, _ := readSwitch()
	if c := e.sw("A111111", "team:team-a", true, "again", false); c != 204 {
		t.Fatalf("team re-sets: %d", c)
	}
	if reason, setBy, setAt, byOp := readSwitch(); reason != "incident" || setBy != "B111111" || !setAt.Equal(opSetAt) || !byOp {
		t.Errorf("team overwrote operator switch: reason=%q set_by=%q set_at=%v (want %v) by_op=%v", reason, setBy, setAt, opSetAt, byOp)
	}
	if c := e.sw("B111111", "team:team-a", true, "updated", true); c != 204 {
		t.Fatalf("operator updates team-a: %d", c)
	}
	if reason, setBy, _, byOp := readSwitch(); reason != "updated" || setBy != "B111111" || !byOp {
		t.Errorf("operator update did not stick: reason=%q set_by=%q by_op=%v", reason, setBy, byOp)
	}
	if c := e.sw("A111111", "team:team-a", false, "", false); c != 403 {
		t.Errorf("team cleared the operator's switch: %d", c)
	}
	e.createJob(`{"kind":"review"}`)
	if c, _ := e.claim(tok(1)); c != 204 {
		t.Errorf("claim while operator switch on: %d", c)
	}
	if c := e.sw("B111111", "team:team-a", false, "", true); c != 204 {
		t.Fatalf("operator clears: %d", c)
	}
	if c, _ := e.claim(tok(2)); c != 200 {
		t.Errorf("claim after clear: %d", c)
	}
	if c := e.sw("A111111", "team:team-a", true, "self", false); c != 204 {
		t.Fatalf("team sets own switch: %d", c)
	}
	if c := e.sw("A111111", "team:team-a", true, "self2", false); c != 204 {
		t.Fatalf("team updates own switch: %d", c)
	}
	if reason, setBy, _, byOp := readSwitch(); reason != "self2" || setBy != "A111111" || byOp {
		t.Errorf("team update of own switch: reason=%q set_by=%q by_op=%v", reason, setBy, byOp)
	}
	if c := e.sw("B111111", "team:team-a", true, "escalated", true); c != 204 {
		t.Fatalf("operator upgrades team switch: %d", c)
	}
	if reason, setBy, _, byOp := readSwitch(); reason != "escalated" || setBy != "B111111" || !byOp {
		t.Errorf("operator upgrade: reason=%q set_by=%q by_op=%v", reason, setBy, byOp)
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
	if c := e.sw("A111111", "team:team-a", true, "team incident", false); c != 204 {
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
	if c := e.sw("A111111", "team:team-a", false, "", false); c != 204 {
		t.Fatalf("team-a switch off: %d", c)
	}
	if c, _ := e.claim(tok(3)); c != 204 {
		t.Errorf("cancelled team-a job claimed after switch off: %d", c)
	}

	// Global switch cancels queued jobs across every team (including legacy rows).
	aFresh := e.createJob(`{"kind":"review"}`)
	if c := e.sw("B111111", "global", true, "global stop", true); c != 204 {
		t.Fatalf("global switch on: %d", c)
	}
	checkCancelled(aFresh, "B111111", "team-a", "global", "global stop")
	checkCancelled(bQueued, "B111111", "team-b", "global", "global stop")
	checkCancelled(bLegacy, "B111111", "team-b", "global", "global stop")

	// Re-setting an active switch does not duplicate cancel audit rows.
	if c := e.sw("B111111", "global", true, "still down", true); c != 204 {
		t.Fatalf("global switch re-set: %d", c)
	}
	var cancelRows int
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action = 'job_cancel'`).Scan(&cancelRows); err != nil || cancelRows != 6 {
		t.Errorf("job_cancel audit rows: %d, err=%v, want 6", cancelRows, err)
	}

	// Turning global off does not revive cancelled jobs in either team.
	if c := e.sw("B111111", "global", false, "", true); c != 204 {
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
		if err, ok := errors.AsType[*apiError](e.db.SetKillSwitch(ctx, caller{Ident: "A111111"}, bad, true, "x", true)); !ok || err.code != http.StatusBadRequest {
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
			if c := e.sw("B111111", tc.scope, true, "stop", true); c != 204 {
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
			if c := e.sw("B111111", tc.scope, false, "", true); c != 204 {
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
		if c := e.sw("B111111", "team:team-b", true, "b only", true); c != 204 {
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
				if c := e.sw("A111111", "team:team-a", true, "stop", false); c != 204 {
					t.Fatalf("team switch: %d", c)
				}
			},
			wantGone: true,
		},
		"global switch": {
			act: func(t *testing.T, e *jobEnv, _ int64) {
				if c := e.sw("B111111", "global", true, "stop", true); c != 204 {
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
				if c := e.sw("B111111", "team:team-b", true, "b only", true); c != 204 {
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
	if err := tracedDB.SetKillSwitch(ctx, by, "team:team-a", true, reason, false); err != nil {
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
		a, err := New(Config{Cluster: cluster})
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
			if c := e.sw("A111111", "team:team-a", true, "x", false); c != 204 {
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
