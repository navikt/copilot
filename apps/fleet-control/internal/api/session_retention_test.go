package api

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
)

// closedSession is an agentøkt with one finished run and one row in every child table, closed
// daysAgo days ago (negative: still open). It returns the agentøkt uid.
func (e *runEnv) closedSession(name string, daysAgo int) string {
	e.t.Helper()
	session, run := e.queueRun("team-a", name, 3600e9)
	e.exec(`UPDATE agent_sessions SET title = 'hemmelig tittel' WHERE uid = $1`, session)
	e.exec(`INSERT INTO run_leases (run_uid, runtime, claim_token, expires_at, ended_at) VALUES ($1, 'rt', $1::text, now(), now())`, run)
	e.exec(`INSERT INTO run_tokens (run_uid, oid, sealed, expires_at) VALUES ($1, 'oid', '\x00', now())`, run)
	e.exec(`INSERT INTO run_budget_reservations (run_uid, session_uid, lease_id, reserved_micro_usd, settled_micro_usd, closed_at) VALUES ($1, $2, gen_random_uuid(), 10, 1, now())`, run, session)
	e.exec(`INSERT INTO run_budget_calls (id, run_uid, lease_id, reserved_micro_usd, charged_micro_usd, outcome, closed_at) VALUES (gen_random_uuid(), $1, gen_random_uuid(), 10, 1, 'settled', now())`, run)
	e.exec(`INSERT INTO agent_session_events (session_uid, id, run_uid, type, source, data) VALUES ($1, 1, $2, 'message', 'Harness', '{"text":"hemmelig svar"}')`, session, run)
	e.exec(`INSERT INTO agent_input_requests (session_uid, run_uid, profile_generation, arguments_hash, approver_policy, server, route, tool, arguments, state)
		VALUES ($1, $2, 1, repeat('a', 64), 'SessionPrincipal', 's', 'r', 't', '{"x":"hemmelig"}', 'Used')`, session, run)
	e.exec(`UPDATE agent_runs SET state = 'Succeeded', finished_at = now() WHERE uid = $1`, run)
	if daysAgo >= 0 {
		e.exec(`UPDATE agent_sessions SET closed_at = now() - make_interval(days => $2), closed_reason = 'Completed' WHERE uid = $1`, session, daysAgo)
	}
	return session
}

func (e *runEnv) hasContent(session string) bool {
	e.t.Helper()
	return e.scalar(`SELECT ((SELECT title IS NOT NULL OR message IS NOT NULL FROM agent_sessions WHERE uid = $1)
		OR EXISTS (SELECT 1 FROM agent_session_events WHERE session_uid = $1 AND data <> '{}')
		OR EXISTS (SELECT 1 FROM agent_input_requests WHERE session_uid = $1 AND arguments <> ''))::text`, session) == "true"
}

// contentFields counts the content fields still set: title, message, event data, arguments.
func (e *runEnv) contentFields(session string) string {
	e.t.Helper()
	return e.scalar(`SELECT ((SELECT (title IS NOT NULL)::int + (message IS NOT NULL)::int FROM agent_sessions WHERE uid = $1)
		+ (SELECT count(*) FROM agent_session_events WHERE session_uid = $1 AND data <> '{}')
		+ (SELECT count(*) FROM agent_input_requests WHERE session_uid = $1 AND arguments <> ''))::text`, session)
}

func (e *runEnv) exists(session string) bool {
	e.t.Helper()
	return e.scalar(`SELECT EXISTS (SELECT 1 FROM agent_sessions WHERE uid = $1)::text`, session) == "true"
}

func (e *runEnv) sweepRetention() RetentionResult {
	e.t.Helper()
	r, err := e.db.SweepSessionRetention(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// Guard: the 30-day content boundary. 29 days keeps content, 31 days blanks it and keeps the rows.
func TestRealPostgresRetentionContentBoundary(t *testing.T) {
	e := newRunEnv(t)
	young, old := e.closedSession("s29", 29), e.closedSession("s31", 31)
	r := e.sweepRetention()
	if e.contentFields(young) != "4" {
		t.Fatalf("closed 29 days ago: %s of 4 content fields left", e.contentFields(young))
	}
	if e.hasContent(old) || !e.exists(old) {
		t.Fatalf("closed 31 days ago: content=%t exists=%t, want blanked and kept", e.hasContent(old), e.exists(old))
	}
	if r.ContentSessions != 1 || r.Events != 1 || r.InputRequests != 1 || r.DeletedSessions != 0 {
		t.Fatalf("result %+v", r)
	}
	if got := e.scalar(`SELECT type || '/' || source FROM agent_session_events WHERE session_uid = $1`, old); got != "message/Harness" {
		t.Fatalf("event metadata = %q, want kept", got)
	}
	if got := e.scalar(`SELECT detail->>'events' FROM audit_events WHERE action = 'session_retention'`); got != "1" {
		t.Fatalf("audit events count = %q", got)
	}
	if got := e.scalar(`SELECT count(*)::text FROM audit_events WHERE action = 'session_retention' AND detail::text LIKE '%hemmelig%'`); got != "0" {
		t.Fatal("retention audit holds content")
	}
	if r := e.sweepRetention(); r != (RetentionResult{}) {
		t.Fatalf("second sweep changed %+v, want nothing", r)
	}
}

// Guard: the 90-day metadata boundary. 89 days keeps the agentøkt, 91 days deletes it with every child row.
func TestRealPostgresRetentionMetadataBoundary(t *testing.T) {
	e := newRunEnv(t)
	young, old := e.closedSession("s89", 89), e.closedSession("s91", 91)
	if r := e.sweepRetention(); r.DeletedSessions != 1 {
		t.Fatalf("result %+v, want one deleted", r)
	}
	if !e.exists(young) {
		t.Fatal("agentøkt closed 89 days ago was deleted")
	}
	if e.exists(old) {
		t.Fatal("agentøkt closed 91 days ago was kept")
	}
	for _, tbl := range []string{"agent_runs", "agent_session_events", "agent_input_requests", "run_budget_reservations"} {
		if n := e.scalar(fmt.Sprintf(`SELECT count(*)::text FROM %s WHERE session_uid = $1`, tbl), old); n != "0" {
			t.Fatalf("%s kept %s rows", tbl, n)
		}
	}
	if n := e.scalar(`SELECT (SELECT count(*) FROM run_leases) + (SELECT count(*) FROM run_tokens) + (SELECT count(*) FROM run_budget_calls)`); n != "3" {
		t.Fatalf("leases+tokens+calls = %s, want only the 89-day agentøkt's 3", n)
	}
}

// Guard: closed_at IS NULL never matches. An open agentøkt created long ago keeps everything.
func TestRealPostgresRetentionOpenSessionUntouched(t *testing.T) {
	e := newRunEnv(t)
	open := e.closedSession("open", -1)
	e.exec(`UPDATE agent_sessions SET created_at = now() - interval '200 days' WHERE uid = $1`, open)
	e.exec(`UPDATE agent_session_events SET created_at = now() - interval '200 days'`)
	if r := e.sweepRetention(); r != (RetentionResult{}) {
		t.Fatalf("result %+v", r)
	}
	if !e.exists(open) || e.contentFields(open) != "4" {
		t.Fatalf("open agentøkt was touched: %s of 4 content fields left", e.contentFields(open))
	}
}

// Rows written before retention existed: an agentøkt with only the first migration's columns, no
// title or message, content only in its events. They are blanked and deleted like new ones.
func TestRealPostgresRetentionOldRows(t *testing.T) {
	e := newRunEnv(t)
	old := e.closedSession("legacy", 40)
	e.exec(`UPDATE agent_sessions SET title = NULL, message = NULL, visibility = NULL, created_by_azp = '' WHERE uid = $1`, old)
	e.exec(`UPDATE agent_input_requests SET arguments = '' WHERE session_uid = $1`, old)
	gone := e.closedSession("legacy-gone", 120)
	e.exec(`UPDATE agent_sessions SET title = NULL, visibility = NULL WHERE uid = $1`, gone)
	e.sweepRetention()
	if e.hasContent(old) || !e.exists(old) || e.exists(gone) {
		t.Fatalf("old rows: content=%t exists=%t gone-exists=%t", e.hasContent(old), e.exists(old), e.exists(gone))
	}
}

// Guard: FOR UPDATE SKIP LOCKED. A replica holding one agentøkt does not make the sweep wait, and
// two sweeps at once never count one agentøkt twice.
func TestRealPostgresRetentionConcurrentSweeps(t *testing.T) {
	e := newRunEnv(t)
	held := e.closedSession("held", 95)
	release := holdRows(t, e.db, `SELECT 1 FROM agent_sessions WHERE uid = $1 FOR UPDATE`, held)
	within(t, release, "retention sweep", func() { e.sweepRetention() })
	if !e.exists(held) {
		t.Fatal("sweep deleted a held agentøkt")
	}
	release()

	old := retentionBatch
	retentionBatch = 3
	t.Cleanup(func() { retentionBatch = old })
	for i := range 20 {
		e.closedSession(fmt.Sprintf("c%d", i), 35+60*(i%2))
	}
	var wg sync.WaitGroup
	results := make([]RetentionResult, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); results[i], errs[i] = e.db.SweepSessionRetention(context.Background()) }()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	// held (95 days) plus the 10 at 95 days are deleted exactly once. The 10 at 35 days are blanked; a
	// 95-day agentøkt may be blanked by one sweep before the other deletes it, so blanking is a range.
	del, blank := results[0].DeletedSessions+results[1].DeletedSessions, results[0].ContentSessions+results[1].ContentSessions
	if del != 11 || blank < 10 || blank > 20 {
		t.Fatalf("deleted %d blanked %d, want 11 and 10 to 20", del, blank)
	}
	if n := e.scalar(`SELECT count(*)::text FROM agent_sessions WHERE title IS NOT NULL`); n != "0" {
		t.Fatalf("%s agentøkter kept content", n)
	}
	if n := e.scalar(`SELECT sum((detail->>'sessions')::int)::text FROM audit_events WHERE action = 'session_retention' AND detail->>'step' = 'metadata'`); n != "11" {
		t.Fatalf("audited deletions = %s, want 11", n)
	}
}

// Guard: the live-run exclusion. A closed agentøkt whose kjøring is still running keeps rows and content.
func TestRealPostgresRetentionLiveRunWaits(t *testing.T) {
	e := newRunEnv(t)
	s := e.closedSession("live", 120)
	e.exec(`UPDATE agent_runs SET state = 'Running', finished_at = NULL WHERE session_uid = $1`, s)
	if r := e.sweepRetention(); r != (RetentionResult{}) {
		t.Fatalf("result %+v", r)
	}
	if !e.exists(s) || e.contentFields(s) != "4" {
		t.Fatal("agentøkt with a running kjøring was touched")
	}
}

// Guard: runs locked with SKIP LOCKED after the agentøkt. A late budget settlement holds the run
// first (CloseCall); the sweep leaves that agentøkt instead of waiting, so the two never deadlock.
// A held 35-day agentøkt is skipped by the content step the same way.
func TestRealPostgresRetentionSkipsHeldRunAndContent(t *testing.T) {
	e := newRunEnv(t)
	run := e.closedSession("held-run", 95)
	// A second, free run: a held sibling must still keep the agentøkt out.
	e.exec(`INSERT INTO agent_runs (session_uid, n, trigger, profile_generation, deadline, state) VALUES ($1, 2, 'Message', 1, now(), 'Succeeded')`, run)
	other := e.closedSession("free", 95)
	young := e.closedSession("held-young", 35)
	releaseRun := holdRows(t, e.db, `SELECT 1 FROM agent_runs WHERE session_uid = $1 AND n = 1 FOR UPDATE`, run)
	releaseYoung := holdRows(t, e.db, `SELECT 1 FROM agent_sessions WHERE uid = $1 FOR UPDATE`, young)
	release := func() { releaseRun(); releaseYoung() }
	within(t, release, "retention sweep", func() { e.sweepRetention() })
	if !e.exists(run) || e.exists(other) {
		t.Fatalf("held-run exists=%t free exists=%t, want kept and deleted", e.exists(run), e.exists(other))
	}
	if e.contentFields(young) != "4" {
		t.Fatal("content step blanked a held agentøkt")
	}
	release()
	e.sweepRetention()
	if e.exists(run) || e.contentFields(young) != "0" {
		t.Fatal("released agentøkter not swept on the next run")
	}
}

// Retention deletes an agentøkt and the name is taken again between the stop and its re-read.
// A trigger on the stop's audit row moves the old agentøkt aside and inserts a fresh one under
// the same name. Guard: the UID comparison in stopSession (reverted, 200 with the new agentøkt).
func TestRealPostgresStopNeverAnswersWithReusedName(t *testing.T) {
	e := sessEnv(t)
	e.create(delegated("A111111"), "gjenbruk", "studio")
	old := e.scalar(`SELECT uid::text FROM agent_sessions WHERE name = 'gjenbruk'`)
	e.exec(`CREATE FUNCTION reuse_name() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			UPDATE agent_sessions SET name = 'slettet' WHERE name = 'gjenbruk';
			INSERT INTO agent_sessions SELECT (json_populate_record(s, json_build_object('uid', gen_random_uuid(), 'name', 'gjenbruk',
				'closed_at', NULL, 'closed_reason', NULL, 'stopped_by', NULL))).* FROM agent_sessions s WHERE name = 'slettet';
			RETURN NULL;
		END $$`)
	e.exec(`CREATE TRIGGER reuse_name AFTER INSERT ON audit_events FOR EACH ROW WHEN (NEW.action = 'session_terminated') EXECUTE FUNCTION reuse_name()`)
	if rec := do(t, e.h, http.MethodPost, sessBase+"/gjenbruk/termination", userTok("A111111"), `{"mode":"Kill","reason":"x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("stop after name reuse = %d %s, want 404", rec.Code, rec.Body)
	}
	if got := e.scalar(`SELECT (uid::text <> $1 AND closed_at IS NULL AND stopped_by IS NULL)::text FROM agent_sessions WHERE name = 'gjenbruk'`, old); got != "true" {
		t.Fatalf("new agentøkt touched or missing: %s", got)
	}
}
