package api

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// tokenMarker is in every fake token, so a log or error that leaks one is found by grep.
const tokenMarker = "ORDERER-TOKEN-MARKER-7f3a" //nolint:gosec // a fake marker, not a credential

const ordererPath = "/internal/v1/runtime/orderertokens"

// gcmSealer is a real AEAD, so an AAD mismatch fails as it does in Cloud KMS.
type gcmSealer struct {
	aead   cipher.AEAD
	down   atomic.Bool
	onOpen func()
	onSeal func()
}

func newGCMSealer() *gcmSealer {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	return &gcmSealer{aead: aead}
}

func (g *gcmSealer) Seal(_ context.Context, plaintext, aad []byte) ([]byte, error) {
	if g.onSeal != nil {
		g.onSeal()
	}
	if g.down.Load() {
		return nil, errors.New("kms encrypt: status 503")
	}
	nonce := make([]byte, g.aead.NonceSize())
	_, _ = rand.Read(nonce)
	return g.aead.Seal(nonce, nonce, plaintext, aad), nil
}

func (g *gcmSealer) Open(_ context.Context, sealed, aad []byte) ([]byte, error) {
	if g.down.Load() {
		return nil, errors.New("kms decrypt: status 503")
	}
	if g.onOpen != nil {
		g.onOpen()
	}
	n := g.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("short")
	}
	return g.aead.Open(nil, sealed[:n], sealed[n:], aad)
}

type fakeOBO struct {
	exp  time.Time
	fail bool
}

func (f *fakeOBO) Exchange(_ context.Context, userToken string) (string, error) {
	if f.fail || userToken == "" {
		return "", errors.New("texas exchange: status 400")
	}
	return fakeJWT(f.exp), nil
}

func fakeJWT(exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(fmt.Appendf(nil, `{"exp":%d,"m":%q}`, exp.Unix(), "x")) + "." + tokenMarker
}

func testOrderer() *ordererTokens {
	return &ordererTokens{sealer: newGCMSealer(), obo: &fakeOBO{exp: time.Now().Add(30 * time.Minute)}}
}

const ordererOid = "00000000-0000-4000-8000-0000000000a1"

// ordererEnv has a job with a person and an attempt-1 lease, served by routes with the orderer feature on.
func ordererEnv(t *testing.T) (*jobEnv, *ordererTokens, int64) {
	t.Helper()
	e := newJobEnv(t)
	s := newServer()
	s.orderer = testOrderer()
	s.store.Store(&storeBox{e.db})
	e.srv, e.h = s, s.routes(testAuthz(t), adminID, testTeams, testRuntimeAuth(t))
	id := e.createJob(`{"kind":"review","params":{},"max_attempts":3}`)
	e.exec(`UPDATE runtime_jobs SET created_by_oid = $2 WHERE id = $1`, id, ordererOid)
	s.orderer.attach(t.Context(), e.db, "Bearer person", id, "team-a", ordererOid, time.Now())
	if code, l := e.claim(tok(1)); code != http.StatusOK || l.JobID != id {
		t.Fatalf("claim = %d", code)
	}
	return e, s.orderer, id
}

func fetchToken(t *testing.T, h http.Handler, id int64, attempt int, caller string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, http.MethodGet, fmt.Sprintf("%s?job_id=%d&team=team-a&attempt=%d", ordererPath, id, attempt), caller, "")
}

func auditCount(t *testing.T, e *jobEnv, action, detail string) int {
	t.Helper()
	var n int
	if err := e.db.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action = $1 AND detail::text LIKE '%' || $2 || '%'`, action, detail).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRealPostgresOrdererTokenServed(t *testing.T) {
	e, _, id := ordererEnv(t)
	var sealed []byte
	if err := e.db.pool.QueryRow(t.Context(), `SELECT sealed FROM runtime_orderer_tokens WHERE job_id = $1`, id).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	r := fetchToken(t, e.h, id, 1, gatewayID)
	if r.Code != http.StatusOK || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("fetch = %d %q, want 200 no-store", r.Code, r.Header().Get("Cache-Control"))
	}
	var out OrdererTokenResponse
	if json.Unmarshal(r.Body.Bytes(), &out) != nil || !strings.HasSuffix(out.Token, "."+tokenMarker) || out.OrdererOid != ordererOid {
		t.Fatalf("fetch body = %s", r.Body)
	}
	var leaseID string
	if err := e.db.pool.QueryRow(t.Context(), `SELECT id::text FROM runtime_leases WHERE job_id = $1`, id).Scan(&leaseID); err != nil || out.LeaseID != leaseID {
		t.Fatalf("lease_id = %q, want the live lease %q (%v)", out.LeaseID, leaseID, err)
	}
	if bytes.Contains(sealed, []byte(tokenMarker)) || bytes.Contains(sealed, []byte(strings.Split(out.Token, ".")[1])) {
		t.Fatal("token stored in plaintext")
	}
	if auditCount(t, e, "orderer_token_stored", "") != 1 || auditCount(t, e, "orderer_token_fetch", `"served"`) != 1 {
		t.Error("storing and fetching are not audited")
	}
	if auditCount(t, e, "orderer_token_fetch", ordererOid) != 0 {
		t.Error("the person's oid is in the token audit row")
	}
}

// Only fleet-gateway: the proxy's own identity (the runtime gateway) and others are refused.
func TestOrdererTokenCallers(t *testing.T) {
	s := newServer()
	s.orderer = testOrderer()
	a := testAuthz(t)
	if err := a.WithRuntimeGateway(runtimeGatewayID, "dev-gcp"); err != nil {
		t.Fatal(err)
	}
	h := s.routes(a, adminID, testTeams, testRuntimeAuth(t))
	for name, tc := range map[string]struct {
		tok  string
		want int
	}{
		"proxy":    {runtimeGatewayID, http.StatusForbidden},
		"worker":   {runtimeID, http.StatusForbidden},
		"registry": {registryID, http.StatusForbidden},
		"person":   {person("A111111"), http.StatusUnauthorized},
		"none":     {"", http.StatusUnauthorized},
	} {
		if got := fetchToken(t, h, 1, 1, tc.tok).Code; got != tc.want {
			t.Errorf("%s: fetch = %d, want %d", name, got, tc.want)
		}
	}
}

func TestOrdererTokenOffNotMounted(t *testing.T) {
	h := newServer().routes(testAuthz(t), adminID, testTeams, testRuntimeAuth(t))
	if got := fetchToken(t, h, 1, 1, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("fetch with the feature off = %d, want 404", got)
	}
}

// A blob moved to another job's row does not open: AAD binds job and person.
func TestRealPostgresOrdererTokenSwappedBlob(t *testing.T) {
	e, o, a := ordererEnv(t)
	b := e.createJob(`{"kind":"review","params":{},"max_attempts":3}`)
	e.exec(`UPDATE runtime_jobs SET created_by_oid = $2 WHERE id = $1`, b, ordererOid)
	o.attach(t.Context(), e.db, "Bearer person", b, "team-a", ordererOid, time.Now())
	// Swap: job a's row now holds job b's blob.
	e.exec(`UPDATE runtime_orderer_tokens SET sealed = (SELECT sealed FROM runtime_orderer_tokens WHERE job_id = $2) WHERE job_id = $1`, a, b)
	if got := fetchToken(t, e.h, a, 1, gatewayID).Code; got != http.StatusServiceUnavailable {
		t.Errorf("swapped blob = %d, want 503", got)
	}
	// Another person on the job: the oid in the AAD differs.
	e2, _, c := ordererEnv(t)
	e2.exec(`UPDATE runtime_jobs SET created_by_oid = '00000000-0000-4000-8000-0000000000b2' WHERE id = $1`, c)
	if got := fetchToken(t, e2.h, c, 1, gatewayID).Code; got != http.StatusServiceUnavailable {
		t.Errorf("other person = %d, want 503", got)
	}
	// expires_at pushed out in the database: the AAD differs.
	e3, _, d := ordererEnv(t)
	e3.exec(`UPDATE runtime_orderer_tokens SET expires_at = expires_at + interval '1 day' WHERE job_id = $1`, d)
	if got := fetchToken(t, e3.h, d, 1, gatewayID).Code; got != http.StatusServiceUnavailable {
		t.Errorf("extended expiry = %d, want 503", got)
	}
}

func TestOrdererAADDiffers(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	base := ordererAAD(1, ordererOid, 1, at)
	for _, other := range [][]byte{ordererAAD(2, ordererOid, 1, at), ordererAAD(1, "00000000-0000-4000-8000-0000000000b2", 1, at), ordererAAD(1, ordererOid, 2, at), ordererAAD(1, ordererOid, 1, at.Add(time.Hour))} {
		if bytes.Equal(base, other) {
			t.Errorf("AAD %q does not bind job, person and attempt", other)
		}
	}
}

func TestRealPostgresOrdererTokenNotServed(t *testing.T) {
	for name, tc := range map[string]struct {
		change  string
		attempt int
	}{
		"expired":     {`UPDATE runtime_orderer_tokens SET expires_at = date_trunc('second', now()) - interval '61 seconds'`, 1},
		"kill_switch": {`INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('team:team-a', 'test', 'A111111')`, 1},
		"killed":      {`UPDATE runtime_jobs SET command = 'kill'`, 1},
		"cancelled":   {`UPDATE runtime_jobs SET command = 'cancel'`, 1},
		"lease_ended": {`UPDATE runtime_leases SET ended_at = now()`, 1},
		"no_row":      {`DELETE FROM runtime_orderer_tokens`, 1},
		"attempt_2":   {`SELECT 1`, 2},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, id := ordererEnv(t)
			e.exec(tc.change)
			if got := fetchToken(t, e.h, id, tc.attempt, gatewayID).Code; got != http.StatusNotFound {
				t.Errorf("fetch = %d, want 404", got)
			}
		})
	}
}

// Attempt 2 gets nothing even with a live lease, and a row cannot claim another attempt.
func TestRealPostgresOrdererTokenSecondAttempt(t *testing.T) {
	e, _, id := ordererEnv(t)
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second' WHERE job_id = $1`, id)
	if c, l := e.claim(tok(2)); c != http.StatusOK || l.Attempt != 2 {
		t.Fatalf("reclaim = %d", c)
	}
	if got := fetchToken(t, e.h, id, 2, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("attempt 2 = %d, want 404", got)
	}
	if got := fetchToken(t, e.h, id, 1, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("stale attempt 1 = %d, want 404", got)
	}
	if _, err := e.db.pool.Exec(t.Context(), `UPDATE runtime_orderer_tokens SET attempt = 2`); err == nil {
		t.Error("a row for attempt 2 was accepted")
	}
	_, j, err := scanJob(e.db.pool.QueryRow(t.Context(), `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), "team-a")
	if err != nil || j.Status.Mcp == nil || j.Status.Mcp.Available || j.Status.Mcp.Message != "MCP-tilgang gjelder bare første forsøk." {
		t.Errorf("status mcp = %+v, %v", j.Status.Mcp, err)
	}
}

func TestRealPostgresOrdererTokenKMSDownAtFetch(t *testing.T) {
	e, o, id := ordererEnv(t)
	o.sealer.(*gcmSealer).down.Store(true)
	if got := fetchToken(t, e.h, id, 1, gatewayID).Code; got != http.StatusServiceUnavailable {
		t.Errorf("fetch = %d, want 503", got)
	}
	if auditCount(t, e, "orderer_token_fetch", "kms_error") != 1 {
		t.Error("kms_error is not audited")
	}
}

func TestRealPostgresOrdererTokenSweep(t *testing.T) {
	for name, tc := range map[string]struct {
		change, reason string
	}{
		"expired":         {`UPDATE runtime_orderer_tokens SET expires_at = date_trunc('second', now()) - interval '1 second'`, "expired"},
		"job_ended":       {`UPDATE runtime_jobs SET state = 'succeeded'`, "job_ended"},
		"cancelled":       {`UPDATE runtime_jobs SET command = 'cancel'`, "job_stopping"},
		"kill_switch":     {`INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('global', 'test', 'A111111')`, "kill_switch"},
		"lease_ended":     {`UPDATE runtime_leases SET ended_at = now()`, "attempt_ended"},
		"profile_revoked": {`UPDATE agent_profile_resources SET revoked = true`, "attempt_ended"},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, id := ordererEnv(t)
			if n, err := e.db.SweepOrdererTokens(t.Context()); err != nil || n != 0 {
				t.Fatalf("sweep of a live token = %d, %v; want 0", n, err)
			}
			e.exec(tc.change)
			if n, err := e.db.SweepOrdererTokens(t.Context()); err != nil || n != 1 {
				t.Fatalf("sweep = %d, %v; want 1", n, err)
			}
			var left int
			_ = e.db.pool.QueryRow(t.Context(), `SELECT count(*) FROM runtime_orderer_tokens WHERE job_id = $1`, id).Scan(&left)
			if left != 0 || auditCount(t, e, "orderer_token_deleted", tc.reason) != 1 {
				t.Errorf("left %d rows; deletion audited with %s: %d", left, tc.reason, auditCount(t, e, "orderer_token_deleted", tc.reason))
			}
			_, j, err := scanJob(e.db.pool.QueryRow(t.Context(), `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), "team-a")
			if err != nil || j.Status.Mcp == nil || j.Status.Mcp.Available {
				t.Errorf("status after deletion = %+v, %v; want not available", j.Status.Mcp, err)
			}
		})
	}
}

// The order is never refused: without a token the job runs without MCP, with the reason, and nothing is stored.
func TestRealPostgresOrdererTokenAtOrder(t *testing.T) {
	far := time.Now().Add(24 * time.Hour)
	for name, tc := range map[string]struct {
		obo     fakeOBO
		kmsDown bool
		reason  string
	}{
		"stored":        {fakeOBO{exp: far}, false, ""},
		"texas_down":    {fakeOBO{fail: true}, false, "obo_failed"},
		"kms_down":      {fakeOBO{exp: far}, true, "kms_failed"},
		"token_expired": {fakeOBO{exp: time.Now().Add(-time.Minute)}, false, "token_invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newApisEnv(t)
			liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
			sealer := newGCMSealer()
			sealer.down.Store(tc.kmsDown)
			// KMS must never run while the order holds the kill switch lock.
			locked := -1
			sealer.onSeal = func() {
				_ = e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory'`).Scan(&locked)
			}
			obo := tc.obo
			e.srv.orderer = &ordererTokens{sealer: sealer, obo: &obo}
			code, body := e.do("POST", nsBase+"team-a/agentjobs", person("A111111"), jobJSON("team-a", "mcp", studioRef))
			if code != http.StatusCreated {
				t.Fatalf("order = %d %s, want 201", code, body)
			}
			if tc.reason == "" && locked != 0 {
				t.Errorf("KMS sealed while %d advisory locks were held", locked)
			}
			mcp := decodeJob(t, body).Status.Mcp
			var rows int
			_ = e.db.pool.QueryRow(t.Context(), `SELECT count(*) FROM runtime_orderer_tokens`).Scan(&rows)
			if tc.reason == "" {
				// Capped at the job's max runtime, not the token's 24 h.
				var created time.Time
				_ = e.db.pool.QueryRow(t.Context(), `SELECT created_at FROM runtime_jobs`).Scan(&created)
				if rows != 1 || mcp == nil || !mcp.Available || mcp.Until.After(created.Add(defaultMaxRuntime)) {
					t.Fatalf("rows %d, mcp %+v; want one row and MCP until at most order + max runtime", rows, mcp)
				}
				return
			}
			if rows != 0 || mcp == nil || mcp.Available || mcp.Reason != ReasonMcpUnavailable {
				t.Fatalf("rows %d, mcp %+v; want no row and McpUnavailable", rows, mcp)
			}
			var n int
			_ = e.db.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action = 'orderer_token_unavailable' AND detail->>'reason' = $1`, tc.reason).Scan(&n)
			if n != 1 {
				t.Errorf("reason %s audited %d times, want 1", tc.reason, n)
			}
		})
	}
}

// App-ordered jobs get no MCP in the pilot: no exchange is tried.
func TestRealPostgresOrdererTokenNotForApps(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.srv.orderer = &ordererTokens{sealer: newGCMSealer(), obo: &fakeOBO{fail: true}}
	code, body := e.do("POST", nsBase+"team-a/agentjobs", delegated("A111111"), jobJSON("team-a", "app", ""))
	if code != http.StatusCreated {
		t.Fatalf("order = %d %s", code, body)
	}
	if mcp := decodeJob(t, body).Status.Mcp; mcp != nil {
		t.Errorf("app-ordered job has mcp status %+v", mcp)
	}
}

// No failure path logs the token.
func TestRealPostgresOrdererTokenNotLogged(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	e, o, id := ordererEnv(t)
	fetchToken(t, e.h, id, 1, gatewayID)
	fetchToken(t, e.h, id, 2, gatewayID)
	o.sealer.(*gcmSealer).down.Store(true)
	fetchToken(t, e.h, id, 1, gatewayID)
	o.attach(t.Context(), e.db, "Bearer person", id, "team-a", ordererOid, time.Now())
	o.sealer.(*gcmSealer).down.Store(false)
	o.obo = &fakeOBO{fail: true}
	o.attach(t.Context(), e.db, "Bearer person", id, "team-a", ordererOid, time.Now())
	e.exec(`UPDATE runtime_orderer_tokens SET sealed = 'garbage'`)
	fetchToken(t, e.h, id, 1, gatewayID)
	if _, err := e.db.SweepOrdererTokens(t.Context()); err != nil {
		t.Fatal(err)
	}
	if buf.Len() == 0 {
		t.Fatal("captured no log lines; the check would pass for the wrong reason")
	}
	if strings.Contains(buf.String(), tokenMarker) || strings.Contains(buf.String(), ordererOid) {
		t.Error("a log line holds the token or the person's oid")
	}
}

func TestMcpStatus(t *testing.T) {
	now := time.Now()
	later, earlier := now.Add(time.Minute), now.Add(-time.Minute)
	reason := "kms_failed"
	for name, tc := range map[string]struct {
		until    *time.Time
		reason   *string
		attempts int
		stored   bool
		avail    bool
		nilWant  bool
	}{
		"none":      {nil, nil, 1, false, false, true},
		"available": {&later, nil, 1, true, true, false},
		"deleted":   {&later, nil, 1, false, false, false},
		"attempt_2": {&later, nil, 2, true, false, false},
		"expired":   {&earlier, nil, 1, true, false, false},
		"failed":    {nil, &reason, 0, false, false, false},
	} {
		got := mcpStatus(tc.until, tc.reason, tc.attempts, tc.stored, now)
		if (got == nil) != tc.nilWant || (got != nil && got.Available != tc.avail) {
			t.Errorf("%s: mcpStatus = %+v", name, got)
		}
	}
}

func TestOrdererTokensFromEnv(t *testing.T) {
	const key = "projects/nais-dev-1234/locations/europe-north1/keyRings/fleet-control/cryptoKeys/orderer-token"
	for name, tc := range map[string]struct {
		key, target, endpoint string
		on, err               bool
	}{
		"off":        {"", "", "", false, false},
		"on":         {key, "api://dev-gcp.copilot.fleet-gateway/.default", "http://texas/exchange", true, false},
		"no_target":  {key, "", "http://texas/exchange", false, true},
		"no_key":     {"", "api://dev-gcp.copilot.fleet-gateway/.default", "http://texas/exchange", false, true},
		"no_texas":   {key, "api://dev-gcp.copilot.fleet-gateway/.default", "", false, true},
		"bad_key":    {"projects/x", "api://dev-gcp.copilot.fleet-gateway/.default", "http://texas/exchange", false, true},
		"bad_target": {key, "dev-gcp:copilot:fleet-gateway", "http://texas/exchange", false, true},
		"only_texas": {"", "", "http://texas/exchange", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FLEET_ORDERER_TOKEN_KMS_KEY", tc.key)
			t.Setenv("FLEET_ORDERER_OBO_TARGET", tc.target)
			t.Setenv("NAIS_TOKEN_EXCHANGE_ENDPOINT", tc.endpoint)
			o, err := ordererTokensFromEnv()
			if (err != nil) != tc.err || (o != nil) != tc.on {
				t.Errorf("got %v, %v", o != nil, err)
			}
		})
	}
}

// The KMS and Texas clients send the AAD and never put a response body in their errors.
func TestCloudKMSAndTexasClients(t *testing.T) {
	var gotAAD string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_, _ = w.Write([]byte(`{"access_token":"meta"}`))
		case strings.HasSuffix(r.URL.Path, ":encrypt"):
			var in map[string][]byte
			_ = json.NewDecoder(r.Body).Decode(&in)
			gotAAD = string(in["additionalAuthenticatedData"])
			_ = json.NewEncoder(w).Encode(map[string][]byte{"ciphertext": append([]byte("c:"), in["plaintext"]...)})
		case strings.HasSuffix(r.URL.Path, ":decrypt"):
			http.Error(w, `{"error":"`+tokenMarker+`"}`, http.StatusBadRequest)
		case r.URL.Path == "/exchange":
			http.Error(w, `{"error_description":"`+tokenMarker+`"}`, http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	k := &cloudKMS{key: "projects/p/locations/l/keyRings/r/cryptoKeys/k", base: srv.URL + "/v1/", tokenURL: srv.URL + "/token", client: srv.Client()}
	if _, err := k.Seal(t.Context(), []byte("x"), []byte("aad-1")); err != nil || gotAAD != "aad-1" {
		t.Fatalf("seal err %v, aad %q", err, gotAAD)
	}
	_, err := k.Open(t.Context(), []byte("c"), []byte("aad-1"))
	_, err2 := (&texasOBO{endpoint: srv.URL + "/exchange", target: "t", client: srv.Client()}).Exchange(t.Context(), "u")
	for _, e := range []error{err, err2} {
		if e == nil || strings.Contains(e.Error(), tokenMarker) {
			t.Errorf("error %v: want an error without the body", e)
		}
	}
}

// A lease that ends while KMS decrypts is seen by the second check: no token, and the audit says so.
func TestRealPostgresOrdererTokenEndsDuringFetch(t *testing.T) {
	e, o, id := ordererEnv(t)
	o.sealer.(*gcmSealer).onOpen = func() { e.exec(`UPDATE runtime_leases SET ended_at = now() WHERE job_id = $1`, id) }
	if got := fetchToken(t, e.h, id, 1, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("fetch = %d, want 404", got)
	}
	if auditCount(t, e, "orderer_token_fetch", "ended_during_fetch") != 1 {
		t.Error("the ended fetch is not audited")
	}
}

// A redirect is not followed: it would replay a body with the person's token elsewhere.
func TestOrdererClientsNoRedirect(t *testing.T) {
	var followed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed.Store(true)
			_, _ = w.Write([]byte(`{"access_token":"x"}`))
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	t.Setenv("FLEET_ORDERER_TOKEN_KMS_KEY", "projects/nais-dev-1234/locations/europe-north1/keyRings/fleet-control/cryptoKeys/orderer-token")
	t.Setenv("FLEET_ORDERER_OBO_TARGET", "api://dev-gcp.copilot.fleet-gateway/.default")
	t.Setenv("NAIS_TOKEN_EXCHANGE_ENDPOINT", srv.URL+"/exchange")
	o, err := ordererTokensFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.obo.Exchange(t.Context(), "u"); err == nil || followed.Load() {
		t.Errorf("redirect followed: err %v", err)
	}
}

// The check after KMS needs the same person and expiry that KMS authenticated.
func TestRealPostgresOrdererTokenChangedDuringFetch(t *testing.T) {
	for name, change := range map[string]string{
		"oid":    `UPDATE runtime_jobs SET created_by_oid = '00000000-0000-4000-8000-0000000000b2'`,
		"expiry": `UPDATE runtime_orderer_tokens SET expires_at = expires_at + interval '1 hour'`,
		"lease":  `UPDATE runtime_leases SET id = gen_random_uuid()`,
	} {
		t.Run(name, func(t *testing.T) {
			e, o, id := ordererEnv(t)
			o.sealer.(*gcmSealer).onOpen = func() { e.exec(change) }
			if got := fetchToken(t, e.h, id, 1, gatewayID).Code; got != http.StatusNotFound {
				t.Errorf("fetch = %d, want 404", got)
			}
		})
	}
}

// A remote call gets only what the request has left after the reserve, and none when nothing is left.
func TestCallCtxBudget(t *testing.T) {
	short, cancel := context.WithTimeout(context.Background(), ordererReserve/2)
	defer cancel()
	if _, c, ok := callCtx(short); ok {
		c()
		t.Error("a call was allowed inside the reserve")
	}
	long, cancel2 := context.WithTimeout(context.Background(), ordererReserve+500*time.Millisecond)
	defer cancel2()
	c, cc, ok := callCtx(long)
	defer cc()
	if dl, _ := c.Deadline(); !ok || time.Until(dl) > 600*time.Millisecond {
		t.Errorf("budget not cut to the request's deadline minus the reserve: ok %v, left %v", ok, time.Until(dl))
	}
}

// A backlog is swept in batches: every batch commits, and one call takes all of it.
func TestRealPostgresOrdererTokenSweepBatches(t *testing.T) {
	e, o, a := ordererEnv(t)
	b := e.createJob(`{"kind":"review","params":{},"max_attempts":3}`)
	e.exec(`UPDATE runtime_jobs SET created_by_oid = $2 WHERE id = $1`, b, ordererOid)
	o.attach(t.Context(), e.db, "Bearer person", b, "team-a", ordererOid, time.Now())
	e.exec(`UPDATE runtime_orderer_tokens SET expires_at = date_trunc('second', now()) - interval '1 second'`)
	old := ordererSweepBatch
	ordererSweepBatch = 1
	t.Cleanup(func() { ordererSweepBatch = old })
	if n, err := e.db.SweepOrdererTokens(t.Context()); err != nil || n != 2 {
		t.Errorf("sweep = %d, %v; want 2 (jobs %d, %d)", n, err, a, b)
	}
}

func TestRealPostgresOrdererTokenWholeSeconds(t *testing.T) {
	e, _, id := ordererEnv(t)
	if _, err := e.db.pool.Exec(t.Context(), `UPDATE runtime_orderer_tokens SET expires_at = expires_at + interval '0.5 second' WHERE job_id = $1`, id); err == nil {
		t.Error("a fractional expires_at was stored")
	}
}
