package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

const (
	idemCollection = nsBase + "team-a/mcpservers"
	idemPath       = idemCollection + "/svc"
	idemKey        = "key.a_B~1-2"
	idemExtraAdmin = "55555555-5555-5555-5555-555555555555"
)

func idemHandler(t *testing.T, s *server, teams staticTeams) http.Handler {
	t.Helper()
	a := testAuthz(t)
	if err := a.WithAdmins(idemExtraAdmin, adminID); err != nil {
		t.Fatal(err)
	}
	return s.routes(a, adminID, teams, nil)
}

func idemRequest(method, path, token, body string, keys ...string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for _, key := range keys {
		r.Header.Add(idempotencyHeader, key)
	}
	return r
}

func idemCall(h http.Handler, method, path, token, body string, keys ...string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, idemRequest(method, path, token, body, keys...))
	return w
}

func idemStatus(t *testing.T, w *httptest.ResponseRecorder, code int, reason string) {
	t.Helper()
	if w.Code != code || (reason != "" && !strings.Contains(w.Body.String(), `"reason":"`+reason+`"`)) {
		t.Fatalf("want %d %s, got %d %s", code, reason, w.Code, w.Body)
	}
}

func idemReplay(t *testing.T, first, replay *httptest.ResponseRecorder) {
	t.Helper()
	if first.Header().Get("Idempotency-Replayed") != "" || replay.Header().Get("Idempotency-Replayed") != "true" ||
		replay.Code != first.Code || replay.Body.String() != first.Body.String() ||
		replay.Header().Get("ETag") != first.Header().Get("ETag") ||
		replay.Header().Get("Content-Type") != first.Header().Get("Content-Type") {
		t.Fatalf("replay differs: first %d %v %s; replay %d %v %s", first.Code, first.Header(), first.Body, replay.Code, replay.Header(), replay.Body)
	}
}

func idemExec(t *testing.T, db *DB, sql string, args ...any) {
	t.Helper()
	if _, err := db.pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func idemCount(t *testing.T, db *DB, sql string, want int) {
	t.Helper()
	var got int
	if err := db.pool.QueryRow(t.Context(), sql).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d, want %d, err=%v", sql, got, want, err)
	}
}

func TestRealPostgresIdempotencyScope(t *testing.T) {
	for _, scope := range []string{"user", "environment", "method", "path", "key", "azp", "row without azp"} {
		t.Run(scope, func(t *testing.T) {
			e := newApisEnv(t)
			h := idemHandler(t, e.srv, apisTeams)
			actor := person("A111111")
			body := readServerJSON("team-a", "svc", "", "", "lookup")
			first := idemCall(h, "POST", idemCollection, actor, body, idemKey)
			idemStatus(t, first, 201, "")
			want, reason := 409, ReasonAlreadyExists
			var second *httptest.ResponseRecorder
			switch scope {
			case "user":
				second = idemCall(h, "POST", idemCollection, person("A222222"), body, idemKey)
			case "environment":
				prod := newServer()
				prod.cluster, prod.operatorTeam = "prod-gcp", e.srv.operatorTeam
				prod.store.Store(&storeBox{e.db})
				second = idemCall(idemHandler(t, prod, apisTeams), "POST", idemCollection, actor, body, idemKey)
			case "key":
				second = idemCall(h, "POST", idemCollection, actor, body, "another-key")
			case "azp", "row without azp":
				// Another client's row, or one stored before azp was in the key, is never replayed.
				azp := "11111111-2222-4333-8444-555555555555"
				if scope == "row without azp" {
					azp = ""
				}
				idemExec(t, e.db, `UPDATE idempotency_keys SET azp = $1`, azp)
				second = idemCall(h, "POST", idemCollection, actor, body, idemKey)
			case "method", "path":
				path, name, rv := idemPath, "svc", decodeServer(t, first.Body.String()).Metadata.ResourceVersion
				if scope == "method" {
					// Simulate a POST key on the exact PUT path so only method differs.
					idemExec(t, e.db, `UPDATE idempotency_keys SET path = $1`, idemPath)
				} else {
					idemStatus(t, idemCall(h, "PUT", idemPath, actor, serverJSON("team-a", "svc", rv, "one"), "put-key"), 200, "")
					other := idemCall(h, "POST", idemCollection, actor, serverJSON("team-a", "other", "", "one"))
					idemStatus(t, other, 201, "")
					path, name, rv = idemCollection+"/other", "other", decodeServer(t, other.Body.String()).Metadata.ResourceVersion
				}
				key := idemKey
				if scope == "path" {
					key = "put-key"
				}
				second = idemCall(h, "PUT", path, actor, serverJSON("team-a", name, rv, "two"), key)
				want, reason = 200, ""
			}
			idemStatus(t, second, want, reason)
			if second.Header().Get("Idempotency-Replayed") != "" {
				t.Fatal("replayed another scope")
			}
		})
	}
}

func TestRealPostgresIdempotencyBody(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor := person("A111111")
	body := serverJSON("team-a", "svc", "", "one")
	first := idemCall(h, "POST", idemCollection, actor, body, idemKey)
	idemStatus(t, first, 201, "")
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &object); err != nil {
		t.Fatal(err)
	}
	reordered := ` { "spec": ` + string(object["spec"]) + `, "metadata": ` + string(object["metadata"]) +
		`, "kind": "MCPServer", "apiVersion": "` + apiGroupVersion + `" } `
	idemReplay(t, first, idemCall(h, "POST", idemCollection, actor, reordered, idemKey))
	for _, shadowed := range []string{
		`"spec":{"allowedTools":["shadowed"]},`,
		`"SPEC":{"allowedTools":["shadowed"]},`,
	} {
		idemReplay(t, first, idemCall(h, "POST", idemCollection, actor, "{"+shadowed+body[1:], idemKey))
	}
	// The typed decoder retains fields omitted from the later spec object.
	merged := `{"spec":{"readme":"kept by the write"},` + body[1:]
	idemKeyConflict(t, idemCall(h, "POST", idemCollection, actor, merged, idemKey))
	idemKeyConflict(t, idemCall(h, "POST", idemCollection, actor, serverJSON("team-a", "svc", "", "two"), idemKey))
	wrong := idemCall(h, "POST", idemCollection, actor, serverJSON("team-a", "other", "", "two"), idemKey)
	idemKeyConflict(t, wrong)
	if strings.Contains(wrong.Body.String(), idemKey) || wrong.Header().Get("Idempotency-Replayed") != "" {
		t.Fatal("key mismatch disclosed or replayed the key")
	}
	idemCount(t, e.db, `SELECT count(*) FROM servers`, 1)
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys`, 1)
	idemReplay(t, first, idemCall(h, "POST", idemCollection, actor, body, idemKey))

	for _, tc := range []struct {
		body, reason string
		code         int
	}{
		{body + ` {}`, ReasonBadRequest, 400},
		{body + strings.Repeat(" ", 1<<20), ReasonRequestTooLarge, 413},
	} {
		idemStatus(t, idemCall(h, "POST", idemCollection, actor, tc.body, idemKey), tc.code, tc.reason)
	}
}

func TestRealPostgresIdempotencyConcurrentAndSideEffects(t *testing.T) {
	e := newApisEnv(t)
	notices := make(chan struct{}, 2)
	slack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		notices <- struct{}{}
		w.WriteHeader(200)
	}))
	t.Cleanup(slack.Close)
	e.srv.notifier = newSlackNotifier(slack.URL)
	h := idemHandler(t, e.srv, apisTeams)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var firstWrite sync.Once
	beforeIdempotencyInsert = func() error {
		firstWrite.Do(func() { close(entered) })
		<-release
		return nil
	}
	var requests sync.WaitGroup
	defer func() {
		unblock()
		requests.Wait()
		beforeIdempotencyInsert = nil
	}()
	var first, second *httptest.ResponseRecorder
	call := func() *httptest.ResponseRecorder {
		return idemCall(h, "POST", idemCollection, person("A111111"), serverJSON("team-a", "svc", "", "lookup"), idemKey)
	}
	requests.Go(func() { first = call() })
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first write never reached the key insert")
	}
	requests.Go(func() { second = call() })
	idemWaitForLock(t, e.db)
	unblock()
	requests.Wait()
	idemStatus(t, first, 201, "")
	idemReplay(t, first, second)
	idemCount(t, e.db, `SELECT count(*) FROM servers`, 1)
	idemCount(t, e.db, `SELECT count(*) FROM server_versions`, 1)
	idemCount(t, e.db, `SELECT count(*) FROM audit_events`, 1)
	// F181: a first version waits for the platform team, in dev too, so neither call sends a notice.
	idemCount(t, e.db, `SELECT count(*) FROM audit_events WHERE action = 'draft_submitted' AND generation = 1`, 1)
	select {
	case <-notices:
		t.Fatal("a pending submission sent a Slack notice")
	case <-time.After(100 * time.Millisecond):
	}
}

func idemWaitForLock(t *testing.T, db *DB) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		var waiting bool
		if err := db.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("second request never waited on the scope lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRealPostgresIdempotencyTTL(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor := person("A111111")
	body := serverJSON("team-a", "svc", "", "lookup")
	call := func(key string) *httptest.ResponseRecorder {
		return idemCall(h, "POST", idemCollection, actor, body, key)
	}
	first := call(idemKey)
	idemStatus(t, first, 201, "")
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys WHERE expires_at - created_at = interval '24 hours'`, 1)
	idemExec(t, e.db, `UPDATE idempotency_keys SET expires_at = now() + interval '1 second'`)
	idemReplay(t, first, call(idemKey))

	tx, beginErr := e.db.pool.Begin(t.Context())
	if beginErr != nil {
		t.Fatal(beginErr)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `UPDATE idempotency_keys SET expires_at = now()`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `INSERT INTO idempotency_keys (environment, actor_oid, method, path, key, body_hash, status, response, expires_at)
		SELECT environment, actor_oid, method, path, 'cleanup-at-now', body_hash, status, response, now() FROM idempotency_keys`); err != nil {
		t.Fatal(err)
	}
	i, err := readIdempotency(idemRequest("POST", idemCollection, "", body, idemKey), caller{Oid: testOid("A111111")}, 201)
	if err != nil {
		t.Fatal(err)
	}
	i.scope[0] = "dev-gcp"
	if found, err := i.lookup(t.Context(), tx, true); err != nil || found {
		t.Fatalf("exact DB now() boundary: found=%v err=%v", found, err)
	}
	if err := i.insert(t.Context(), tx, i.response); err != nil {
		t.Fatal(err)
	}
	var expired int
	if err := tx.QueryRow(t.Context(), `SELECT count(*) FROM idempotency_keys WHERE expires_at = now()`).Scan(&expired); err != nil || expired != 0 {
		t.Fatalf("cleanup at exact DB now() boundary: expired=%d err=%v", expired, err)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	idemStatus(t, call("expired-other-scope"), 409, ReasonAlreadyExists)
	idemExec(t, e.db, `UPDATE idempotency_keys SET expires_at = now()`)
	validation := strings.Replace(body, `"Intern"`, `"unsupported"`, 1)
	idemStatus(t, idemCall(h, "POST", idemCollection, actor, validation, idemKey), 422, ReasonInvalid)
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys WHERE key = 'v2:key.a_B~1-2'`, 1)
	second := call(idemKey)
	idemStatus(t, second, 409, ReasonAlreadyExists)
	idemReplay(t, second, call(idemKey))
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys`, 1)
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys WHERE status = 409 AND expires_at - created_at = interval '24 hours'`, 1)
}

func TestRealPostgresIdempotencyExpiresAfterLock(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	call := func(key string) *httptest.ResponseRecorder {
		return idemCall(h, "POST", idemCollection, person("A111111"), serverJSON("team-a", "svc", "", "lookup"), key)
	}
	idemStatus(t, call(idemKey), 201, "")
	idemStatus(t, call("cleanup-after-lock"), 409, ReasonAlreadyExists)
	idemExec(t, e.db, `UPDATE idempotency_keys SET expires_at = now() + interval '700 milliseconds'`)
	afterIdempotencyLock = func() { time.Sleep(800 * time.Millisecond) }
	t.Cleanup(func() { afterIdempotencyLock = nil })
	second := call(idemKey)
	idemStatus(t, second, 409, ReasonAlreadyExists)
	if second.Header().Get("Idempotency-Replayed") != "" {
		t.Fatal("replayed an expired key")
	}
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys WHERE key = 'cleanup-after-lock'`, 0)
}

func TestRealPostgresIdempotencyBoundedCleanup(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor := person("A111111")
	idemStatus(t, idemCall(h, "POST", idemCollection, actor, serverJSON("team-a", "svc", "", "one"), idemKey), 201, "")
	idemExec(t, e.db, `INSERT INTO idempotency_keys (environment, actor_oid, method, path, key, body_hash, status, response, expires_at)
		SELECT environment, actor_oid, method, path, 'expired-' || n, body_hash, status, response, now() - n * interval '1 second'
		FROM idempotency_keys CROSS JOIN generate_series(1, 250) AS n`)
	tx, err := e.db.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM idempotency_keys WHERE key = 'expired-250' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, idemRequest("POST", idemCollection, actor, serverJSON("team-a", "other", "", "one"), "fresh-key").WithContext(ctx))
	idemStatus(t, w, 201, "")
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys WHERE expires_at <= clock_timestamp()`, 150)
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys WHERE key = 'expired-250'`, 1)
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys WHERE key = 'expired-150'`, 0)
	// This key is newer than the next cleanup batch but still expired.
	idemStatus(t, idemCall(h, "POST", idemCollection, actor, serverJSON("team-a", "third", "", "one"), "expired-1"), 201, "")
}

func TestRealPostgresIdempotencyConflictWaiter(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor, body := person("A111111"), serverJSON("team-a", "svc", "", "lookup")
	idemStatus(t, idemCall(h, "POST", idemCollection, actor, body), 201, "")
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var calls atomic.Int32
	beforeIdempotencyWrite = func() {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	var requests sync.WaitGroup
	defer func() {
		unblock()
		requests.Wait()
		beforeIdempotencyWrite = nil
	}()
	var first, second *httptest.ResponseRecorder
	requests.Go(func() { first = idemCall(h, "POST", idemCollection, actor, body, idemKey) })
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first write never reached the callback")
	}
	requests.Go(func() { second = idemCall(h, "POST", idemCollection, actor, body, idemKey) })
	idemWaitForLock(t, e.db)
	unblock()
	requests.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("write ran %d times, want 1", got)
	}
	idemStatus(t, first, 409, ReasonAlreadyExists)
	idemReplay(t, first, second)
}

func TestRealPostgresIdempotencyFailureReplay(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor := person("A111111")
	create := serverJSON("team-a", "svc", "", "lookup")
	e.publish("team-a", "svc", "A111111", "lookup")
	conflict := idemCall(h, "POST", idemCollection, actor, create, "conflict")
	idemStatus(t, conflict, 409, ReasonAlreadyExists)
	idemReplay(t, conflict, idemCall(h, "POST", idemCollection, actor, create, "conflict"))

	revoked := e.want(200, "POST", idemPath+"/revocation", actor, `{"reason":"incident","block":true}`)
	rv := decodeServer(t, revoked).Metadata.ResourceVersion
	blocked := serverJSON("team-a", "svc", rv, "lookup")
	first := idemCall(h, "PUT", idemPath, actor, blocked, "blocked")
	idemStatus(t, first, 422, ReasonContentBlocked)
	e.want(200, "PUT", idemPath, actor, serverJSON("team-a", "svc", rv, "other"))
	idemReplay(t, first, idemCall(h, "PUT", idemPath, actor, blocked, "blocked"))
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys WHERE status IN (409, 422)`, 2)
}

func TestRealPostgresIdempotencyUnstoredFailures(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor := person("A111111")
	body := serverJSON("team-a", "svc", "", "lookup")
	call := func(h http.Handler, token, body string) *httptest.ResponseRecorder {
		return idemCall(h, "POST", idemCollection, token, body, idemKey)
	}
	validation := strings.Replace(body, `"Intern"`, `"unsupported"`, 1)
	idemStatus(t, call(h, actor, validation), 422, ReasonInvalid)
	idemStatus(t, call(h, "", body), 401, ReasonPersonTokenRequired)
	idemStatus(t, call(h, "user:"+idemExtraAdmin+":A111111", body), 403, ReasonUnknownClient)
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys`, 0)

	for _, failure := range []error{
		stErr(400, ReasonBadRequest, "invalid"), stErr(401, ReasonPersonTokenRequired, "unauthorized"),
		stErr(403, ReasonUnknownClient, "forbidden"), errV1NotFound, stErr(503, ReasonServiceUnavailable, "unavailable"),
		refuse(409, ReasonAlreadyExists, "not a statusError"), errors.New("test write failed"),
	} {
		i, err := readIdempotency(idemRequest("POST", idemCollection, actor, body, idemKey), caller{Oid: testOid("A111111")}, 201)
		if err != nil {
			t.Fatal(err)
		}
		err = e.db.submitIdempotent(t.Context(), i, "team-a", "svc", func(pgx.Tx) error { return failure })
		if err != failure || i.replayed {
			t.Fatalf("write returned %v, want %v", err, failure)
		}
		idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys`, 0)
	}
	first := call(h, actor, body)
	idemStatus(t, first, 201, "")
	idemStatus(t, call(h, "", body), 401, ReasonPersonTokenRequired)
	idemStatus(t, call(h, "user:"+idemExtraAdmin+":A111111", body), 403, ReasonUnknownClient)
	idemStatus(t, call(idemHandler(t, e.srv, staticTeams{}), actor, body), 404, ReasonNotFound)
	idemKeyConflict(t, call(h, actor, validation))
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys`, 1)
	idemReplay(t, first, call(h, actor, body))
}

func TestRealPostgresIdempotencyAtomic(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor, body := person("A111111"), serverJSON("team-a", "svc", "", "lookup")
	beforeIdempotencyInsert = func() error { return errors.New("injected before key insert") }
	t.Cleanup(func() { beforeIdempotencyInsert = nil })
	idemStatus(t, idemCall(h, "POST", idemCollection, actor, body, idemKey), 503, ReasonServiceUnavailable)
	idemCount(t, e.db, `SELECT count(*) FROM servers`, 0)
	idemCount(t, e.db, `SELECT count(*) FROM server_versions`, 0)
	idemCount(t, e.db, `SELECT count(*) FROM audit_events`, 0)
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys`, 0)
	beforeIdempotencyInsert = nil
	idemStatus(t, idemCall(h, "POST", idemCollection, actor, body, idemKey), 201, "")
}

func TestRealPostgresIdempotencyFailureRollsBackAudit(t *testing.T) {
	e := newApisEnv(t)
	lines := captureAuditLines(t)
	i := &serverIdempotency{scope: [6]string{"dev-gcp", testOid("A111111"), "", "POST", idemCollection, idemKey}}
	failure := stErr(409, ReasonAlreadyExists, "write failed")
	err := e.db.submitIdempotent(t.Context(), i, "team-a", "svc", func(tx pgx.Tx) error {
		if err := store.InsertAudit(t.Context(), tx, store.AuditRow{Actor: "test", Action: "discard", Namespace: "team-a", Name: "svc"}); err != nil {
			return err
		}
		return failure
	})
	if err != failure {
		t.Fatalf("got %v, want %v", err, failure)
	}
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys WHERE status = 409`, 1)
	idemCount(t, e.db, `SELECT count(*) FROM audit_events`, 0)
	if got := lines(); len(got) != 0 {
		t.Fatalf("logged %d rolled-back audit rows", len(got))
	}
}

// idemKeyConflict: a live key reused with another body is 409 on idempotency-key (R6).
func idemKeyConflict(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	idemStatus(t, w, 409, ReasonConflict)
	if !strings.Contains(w.Body.String(), `"field":"idempotency-key"`) {
		t.Fatalf("missing idempotency-key cause: %s", w.Body)
	}
}

func idemBadKey(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	idemStatus(t, w, 400, ReasonBadRequest)
	if !strings.Contains(w.Body.String(), `"field":"idempotency-key"`) {
		t.Fatalf("missing idempotency-key cause: %s", w.Body)
	}
}

func TestRealPostgresIdempotencyHeader(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor, body := person("A111111"), serverJSON("team-a", "svc", "", "lookup")
	for _, tc := range []struct {
		name string
		keys []string
	}{
		{"empty", []string{""}}, {"long", []string{strings.Repeat("x", 129)}},
		{"charset", []string{"bad,key"}}, {"multiple", []string{idemKey, idemKey}},
	} {
		t.Run(tc.name, func(t *testing.T) { idemBadKey(t, idemCall(h, "POST", idemCollection, actor, body, tc.keys...)) })
	}
	first := idemCall(h, "POST", idemCollection, actor, body)
	idemStatus(t, first, 201, "")
	idemStatus(t, idemCall(h, "POST", idemCollection, actor, body), 409, ReasonAlreadyExists)
	idemCount(t, e.db, `SELECT count(*) FROM idempotency_keys`, 0)
}

func TestRealPostgresIdempotencyPutReplay(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor := person("A111111")
	created := idemCall(h, "POST", idemCollection, actor, serverJSON("team-a", "svc", "", "one"))
	idemStatus(t, created, 201, "")
	rv := decodeServer(t, created.Body.String()).Metadata.ResourceVersion
	body := serverJSON("team-a", "svc", rv, "two")
	first := idemCall(h, "PUT", idemPath, actor, body, idemKey)
	idemStatus(t, first, 200, "")
	got := idemCall(h, "GET", idemPath, actor, "")
	rv = decodeServer(t, first.Body.String()).Metadata.ResourceVersion
	if first.Header().Get("ETag") != `"`+rv+`"` || first.Header().Get("ETag") != got.Header().Get("ETag") || first.Body.String() != got.Body.String() {
		t.Fatal("stored PUT answer differs from the owner GET view")
	}
	newer := idemCall(h, "PUT", idemPath, actor, serverJSON("team-a", "svc", rv, "three"))
	idemStatus(t, newer, 200, "")
	if newer.Header().Get("ETag") == first.Header().Get("ETag") {
		t.Fatal("second PUT did not change resourceVersion")
	}
	idemStatus(t, idemCall(h, "PUT", idemPath, actor, body, "fresh-key"), 409, ReasonStaleResourceVersion)
	idemCount(t, e.db, `SELECT count(*) FROM audit_events`, 3)
	idemReplay(t, first, idemCall(h, "PUT", idemPath, actor, body, idemKey))
	idemCount(t, e.db, `SELECT count(*) FROM audit_events`, 3)
}

func TestRealPostgresIdempotencyLifetimeStartsAfterLockWait(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	afterIdempotencyLock = func() { time.Sleep(600 * time.Millisecond) }
	t.Cleanup(func() { afterIdempotencyLock = nil })
	start := time.Now()
	idemStatus(t, idemCall(h, "POST", idemCollection, person("A111111"), serverJSON("team-a", "svc", "", "lookup"), idemKey), 201, "")
	var expires time.Time
	if err := e.db.pool.QueryRow(t.Context(), `SELECT expires_at FROM idempotency_keys`).Scan(&expires); err != nil {
		t.Fatal(err)
	}
	if expires.Before(start.Add(24*time.Hour + 500*time.Millisecond)) {
		t.Fatalf("expires_at %v counts the lock wait inside the 24 hours (start %v)", expires, start)
	}
}

var (
	idemHashA = strings.Repeat("a", 64)
	idemHashB = strings.Repeat("b", 64)
)

func idemHashed(h http.Handler, method, path, token, body, hash string, replayOnly bool, extra ...string) *httptest.ResponseRecorder {
	r := idemRequest(method, path, token, body, idemKey)
	if hash != "" {
		r.Header.Set(requestHashHeader, hash)
	}
	if replayOnly {
		r.Header.Set(replayOnlyHeader, "true")
	}
	for i := 0; i+1 < len(extra); i += 2 {
		r.Header.Set(extra[i], extra[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// A retry rebuilds the controller body from current state; the caller's request hash decides the match.
func TestRealPostgresIdempotencyRequestHash(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor := person("A111111")
	created := idemCall(h, "POST", idemCollection, actor, serverJSON("team-a", "svc", "", "one"))
	idemStatus(t, created, 201, "")
	rv := decodeServer(t, created.Body.String()).Metadata.ResourceVersion
	first := idemHashed(h, "PUT", idemPath, actor, serverJSON("team-a", "svc", rv, "two"), idemHashA, false)
	idemStatus(t, first, 200, "")
	rv2 := decodeServer(t, first.Body.String()).Metadata.ResourceVersion
	idemStatus(t, idemCall(h, "PUT", idemPath, actor, serverJSON("team-a", "svc", rv2, "three")), 200, "")

	// Same request hash, controller body changed by the intervening edit.
	changed := serverJSON("team-a", "svc", rv2, "three")
	idemReplay(t, first, idemHashed(h, "PUT", idemPath, actor, changed, idemHashA, false))
	idemKeyConflict(t, idemHashed(h, "PUT", idemPath, actor, changed, idemHashB, false))
	// Without the header the controller body hash decides, and it differs.
	idemKeyConflict(t, idemCall(h, "PUT", idemPath, actor, changed, idemKey))
	idemCount(t, e.db, `SELECT count(*) FROM audit_events`, 3)
}

func TestRealPostgresIdempotencyReplayOnly(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	actor := person("A111111")
	created := idemCall(h, "POST", idemCollection, actor, serverJSON("team-a", "svc", "", "one"))
	idemStatus(t, created, 201, "")
	rv := decodeServer(t, created.Body.String()).Metadata.ResourceVersion
	first := idemHashed(h, "PUT", idemPath, actor, serverJSON("team-a", "svc", rv, "two"), idemHashA, false)
	idemStatus(t, first, 200, "")
	audit := func() { idemCount(t, e.db, `SELECT count(*) FROM audit_events`, 2) }
	replay := func(token, hash string) *httptest.ResponseRecorder {
		return idemHashed(h, "PUT", idemPath, token, "{}", hash, true)
	}

	idemReplay(t, first, replay(actor, idemHashA))
	idemKeyConflict(t, replay(actor, idemHashB))
	idemStatus(t, replay(person("A222222"), idemHashA), 409, ReasonStaleResourceVersion)
	idemStatus(t, idemHashed(h, "PUT", idemPath, actor, "{}", idemHashA, true, idempotencyHeader, "unknown"), 409, ReasonStaleResourceVersion)
	idemBadKey(t, idemHashed(h, "POST", idemCollection, actor, "{}", idemHashA, true))
	idemBadKey(t, idemHashed(h, "POST", idemCollection, actor, serverJSON("team-a", "other", "", "one"), idemHashA, false))
	idemCount(t, e.db, `SELECT count(*) FROM servers`, 1)
	// Not a member of the team: refused before any lookup.
	if w := replay(person("A333333"), idemHashA); w.Code < 400 || w.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("outsider got %d %s", w.Code, w.Body)
	}

	// An older row without request_hash cannot be matched: fail closed, never write.
	idemExec(t, e.db, `UPDATE idempotency_keys SET request_hash = NULL`)
	idemStatus(t, replay(actor, idemHashA), 409, ReasonStaleResourceVersion)

	// Past the TTL the row is gone, so there is nothing to replay.
	idemExec(t, e.db, `UPDATE idempotency_keys SET request_hash = $1, expires_at = now()`, idemHashA)
	idemStatus(t, replay(actor, idemHashA), 409, ReasonStaleResourceVersion)
	audit()
	idemCount(t, e.db, `SELECT count(*) FROM server_versions`, 2)

	for _, tc := range []struct {
		name    string
		headers []string
	}{
		{"hash without key", nil},
		{"bad hash", []string{requestHashHeader, "ABC"}},
		{"replay-only without hash", []string{replayOnlyHeader, "true"}},
		{"replay-only value", []string{requestHashHeader, idemHashA, replayOnlyHeader, "yes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := idemRequest("PUT", idemPath, actor, "{}")
			if tc.name != "hash without key" {
				r.Header.Set(idempotencyHeader, idemKey)
			} else {
				r.Header.Set(requestHashHeader, idemHashA)
			}
			for i := 0; i+1 < len(tc.headers); i += 2 {
				r.Header.Set(tc.headers[i], tc.headers[i+1])
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			idemBadKey(t, w)
		})
	}
}

// A stored answer from before the Actor change (#3717) held a NAVident; it is never replayed.
func TestRealPostgresIdempotencyOldShapeNotReplayed(t *testing.T) {
	e := newApisEnv(t)
	h := idemHandler(t, e.srv, apisTeams)
	body := serverJSON("team-a", "svc", "", "lookup")
	idemStatus(t, idemCall(h, "POST", idemCollection, person("A111111"), body, idemKey), 201, "")
	idemExec(t, e.db, `UPDATE idempotency_keys SET key = 'key.a_B~1-2', response = '{"submittedBy":{"name":"A111111"}}'`)
	if w := idemCall(h, "POST", idemCollection, person("A111111"), body, idemKey); strings.Contains(w.Body.String(), "A111111") {
		t.Fatalf("old shape replayed: %s", w.Body)
	}
}

// During a rollout an MCPServer key locks as older pods do (no azp), and an agentøkt key keeps its azp.
func TestIdempotencyLockKey(t *testing.T) {
	c := caller{Oid: "00000000-0000-4000-8000-000041111111", Azp: "app"}
	r := httptest.NewRequest("POST", idemCollection, strings.NewReader("{}"))
	r.Header.Set(idempotencyHeader, idemKey)
	server, err := readIdempotency(r, c, 201)
	if err != nil {
		t.Fatal(err)
	}
	session, err := readWriteIdempotency(r, c, 201, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	key := func(parts ...string) string { return hex.EncodeToString([]byte(strings.Join(parts, "\x00"))) }
	if got, want := server.lockKey(), key("", c.Oid, "POST", idemCollection, idempotencyShape+idemKey); got != want {
		t.Errorf("MCPServer lock: got %s, want %s", got, want)
	}
	if got, want := session.lockKey(), key("", c.Oid, "app", "POST", idemCollection, idempotencyShape+idemKey); got != want {
		t.Errorf("agentøkt lock: got %s, want %s", got, want)
	}
}
