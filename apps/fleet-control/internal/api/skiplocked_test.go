package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// holdRows locks the rows sql selects FOR UPDATE on its own connection, as another replica
// mid-transaction would, until release or the end of the test.
func holdRows(t *testing.T, db *DB, sql string, args ...any) (release func()) {
	t.Helper()
	ctx := context.Background()
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	release = func() { _ = tx.Rollback(ctx) }
	t.Cleanup(release)
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
	return release
}

// within fails the test when f has not returned after 3s: a held row must be skipped, not waited
// on. On timeout it releases the hold and waits for f, so f never outlives the test.
func within(t *testing.T, release func(), what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		release()
		<-done
		t.Fatalf("%s waited on a row another transaction holds", what)
	}
}

// Guard: SKIP LOCKED in Claim. A claim leases the next run instead of waiting for, or sharing, the
// oldest run another replica holds.
func TestRealPostgresRunClaimSkipsHeldRun(t *testing.T) {
	e := newRunEnv(t)
	_, held := e.queueRun("team-a", "s1", time.Hour)
	_, next := e.queueRun("team-a", "s2", time.Hour)
	e.exec(`UPDATE agent_runs SET created_at = created_at - interval '1 minute' WHERE uid = $1`, held)
	release := holdRows(t, e.db, `SELECT 1 FROM agent_runs WHERE uid = $1 FOR UPDATE`, held)
	var code int
	var l Lease
	within(t, release, "claim", func() { code, l = e.claim(tok(1)) })
	if code != http.StatusOK || l.RunUID != next {
		t.Fatalf("claim = %d run %q, want 200 run %q (the run nobody holds)", code, l.RunUID, next)
	}
}

// Guard: FOR UPDATE SKIP LOCKED in SweepLeases. Replicas sweep at once: a run one of them holds is
// left to it, the rest are ended.
func TestRealPostgresSweepSkipsHeldRun(t *testing.T) {
	e := newRunEnv(t)
	_, held := e.queueRun("team-a", "s1", -time.Second)
	_, other := e.queueRun("team-a", "s2", -time.Second)
	release := holdRows(t, e.db, `SELECT 1 FROM agent_runs WHERE uid = $1 FOR UPDATE`, held)
	var n int
	var err error
	within(t, release, "sweep", func() { n, err = e.db.SweepLeases(context.Background()) })
	if err != nil || n != 1 {
		t.Fatalf("sweep = %d %v, want 1", n, err)
	}
	if got := e.scalar(`SELECT state FROM agent_runs WHERE uid = $1`, other); got == "Queued" {
		t.Errorf("unheld run = %s, want ended", got)
	}
}

// Guard: FOR UPDATE SKIP LOCKED in deliverNotices. A notice another replica is sending is not sent
// twice, and the next one goes out without waiting.
func TestRealPostgresNoticeSkipsHeldRow(t *testing.T) {
	e := newRunEnv(t)
	e.exec(`INSERT INTO notice_outbox (team, kind, namespace, name, generation, change, role) VALUES
		('team-a', 'AgentProfile', 'team-a', 'one', 1, 'published', 'owner'), ('team-a', 'AgentProfile', 'team-a', 'two', 1, 'published', 'owner')`)
	first := e.scalar(`SELECT min(id)::text FROM notice_outbox`)
	release := holdRows(t, e.db, `SELECT 1 FROM notice_outbox WHERE id = $1 FOR UPDATE`, first)
	var posts atomic.Int32
	slack := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { posts.Add(1) }))
	t.Cleanup(slack.Close)
	var sent int
	var err error
	within(t, release, "deliverNotices", func() { sent, err = deliverNotices(context.Background(), e.db, newSlackNotifier(slack.URL)) })
	if err != nil || sent != 1 || posts.Load() != 1 {
		t.Fatalf("sent = %d (posts %d) %v, want 1", sent, posts.Load(), err)
	}
	if got := e.scalar(`SELECT (delivered_at IS NULL)::text FROM notice_outbox WHERE id = $1`, first); got != "true" {
		t.Errorf("held notice delivered = %s, want left to its holder", got)
	}
}

// Guard: FOR UPDATE SKIP LOCKED in sweepIdempotencyKeys. The background sweep deletes what it can
// and does not wait on an expired key a keyed write holds.
func TestRealPostgresIdempotencySweepSkipsHeldKey(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	idemStatus(t, idemCall(h, "POST", idemCollection, person("A111111"), serverJSON("team-a", "svc", "", "one"), idemKey), 201, "")
	idemExec(t, e.db, `INSERT INTO idempotency_keys (environment, actor_oid, method, path, key, body_hash, status, response, expires_at)
		SELECT environment, actor_oid, method, path, 'expired-' || n, body_hash, status, response, now() - interval '1 second'
		FROM idempotency_keys CROSS JOIN generate_series(1, 3) AS n`)
	release := holdRows(t, e.db, `SELECT 1 FROM idempotency_keys WHERE key = 'expired-1' FOR UPDATE`)
	var err error
	within(t, release, "sweepIdempotencyKeys", func() { err = e.db.sweepIdempotencyKeys(context.Background()) })
	if err != nil {
		t.Fatal(err)
	}
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys WHERE key LIKE 'expired-%'`, 1)
}
