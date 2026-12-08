package api

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

const (
	fleetCIID      = "77777777-7777-4777-8777-777777777777"
	testCIAud      = "https://fleet-deploy.ekstern.dev.nav.no"
	testCIWorkflow = "navikt/fleet-ci/.github/workflows/apply.yml@refs/tags/v1"
	testCISHA      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// ciEntra is fleet-ci's Entra app token as a JWT, so ciGuard can read its azp; fakeTexas answers with its payload.
var ciEntra = "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"idtyp":"app","azp":"`+fleetCIID+`"}`)) + ".sig"

var ciKey = func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}()

// testCIVerifier verifies against a local JWKS; down makes the JWKS answer 500. Never calls GitHub.
func testCIVerifier(t *testing.T) (*auth.GitHubVerifier, *atomic.Bool) {
	t.Helper()
	down := &atomic.Bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1",
			"n": base64.RawURLEncoding.EncodeToString(ciKey.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(ciKey.E)).Bytes())}}})
	}))
	t.Cleanup(srv.Close)
	v, err := auth.NewGitHubVerifier(srv.URL, testCIAud, testCIWorkflow, testCISHA, 11848947)
	if err != nil {
		t.Fatal(err)
	}
	return v, down
}

func ciToken(jti string, mut func(map[string]any)) string {
	now := time.Now()
	c := map[string]any{"iss": auth.GitHubIssuer, "aud": testCIAud, "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"jti": jti, "repository_id": "123", "repository_owner_id": "11848947", "ref": "refs/heads/main", "ref_type": "branch",
		"sha": "0123456789abcdef0123456789abcdef01234567", "event_name": "push", "job_workflow_ref": testCIWorkflow, "job_workflow_sha": testCISHA,
		"runner_environment": "github-hosted", "ref_protected": "true", "actor_id": "4242"}
	if mut != nil {
		mut(c)
	}
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1"})
	b, _ := json.Marshal(c)
	in := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(b)
	d := sha256.Sum256([]byte(in))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, ciKey, crypto.SHA256, d[:])
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// jtiFake is an in-memory jti store; err fails every call.
type jtiFake struct {
	snapshotStore
	mu   sync.Mutex
	seen map[string]bool
	err  error
}

func (f *jtiFake) ReserveJTI(_ context.Context, jti string, _ time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	if f.seen[jti] {
		return false, nil
	}
	f.seen[jti] = true
	return true, nil
}

func ciServer(t *testing.T) (h http.Handler, js *jtiFake, down *atomic.Bool) {
	t.Helper()
	s := newServer()
	s.ci, down = testCIVerifier(t)
	js = &jtiFake{seen: map[string]bool{}}
	s.store.Store(&storeBox{js})
	a := testAuthz(t)
	if err := a.WithFleetCI(fleetCIID); err != nil {
		t.Fatal(err)
	}
	return s.routes(a, adminID, testTeams, nil), js, down
}

func doCI(t *testing.T, h http.Handler, method, path, tok string, gh ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for _, g := range gh {
		req.Header.Add("X-Fleet-GitHub-Token", g)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestApplySetsCIToken(t *testing.T) {
	h, js, _ := ciServer(t)
	post := func(tok string, gh ...string) int { return doCI(t, h, http.MethodPost, applySetsPath, tok, gh...).Code }

	// The jti store here is no database, so the handler stops at 503; applysets_test.go runs it on Postgres.
	if got := post(ciEntra, ciToken("ok-1", nil)); got != http.StatusServiceUnavailable {
		t.Fatalf("fleet-ci with a valid token: %d, want 503 without a database", got)
	}
	cases := map[string]struct {
		code int
		tok  string
		gh   []string
	}{
		"jti reused":                  {401, ciEntra, []string{ciToken("ok-1", nil)}},
		"no github token":             {401, ciEntra, nil},
		"empty github token":          {401, ciEntra, []string{""}},
		"two github tokens":           {401, ciEntra, []string{ciToken("two-a", nil), ciToken("two-b", nil)}},
		"entra token as github token": {401, ciEntra, []string{ciEntra}},
		"no entra token":              {401, "", []string{ciToken("no-entra", nil)}},
		"inactive entra token":        {401, "inactive", []string{ciToken("inactive", nil)}},
		"other app with the header":   {403, gatewayID, []string{ciToken("gw", nil)}},
		"person with the header":      {403, "user:" + adminID + ":A111111", []string{ciToken("person", nil)}},
		"event gate":                  {403, ciEntra, []string{ciToken("ev", func(c map[string]any) { c["event_name"] = "pull_request_target" })}},
		"other workflow":              {403, ciEntra, []string{ciToken("wf", func(c map[string]any) { c["job_workflow_ref"] = "navikt/x/.github/workflows/a.yml@refs/tags/v1" })}},
		"self-hosted runner":          {403, ciEntra, []string{ciToken("rn", func(c map[string]any) { c["runner_environment"] = "self-hosted" })}},
		"same ref, other sha":         {403, ciEntra, []string{ciToken("sha", func(c map[string]any) { c["job_workflow_sha"] = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" })}},
		"aud array":                   {401, ciEntra, []string{ciToken("aud", func(c map[string]any) { c["aud"] = []string{testCIAud} })}},
		"other org":                   {401, ciEntra, []string{ciToken("org", func(c map[string]any) { c["repository_owner_id"] = "1" })}},
		"expired": {401, ciEntra, []string{ciToken("exp", func(c map[string]any) {
			c["exp"] = time.Now().Add(-2 * time.Minute).Unix()
			c["iat"] = time.Now().Add(-5 * time.Minute).Unix()
		})}},
		"texas down": {503, "texas-500", []string{ciToken("texas", nil)}},
	}
	for name, tc := range cases {
		if got := post(tc.tok, tc.gh...); got != tc.code {
			t.Errorf("%s: %d, want %d", name, got, tc.code)
		}
	}

	// Two Authorization headers are two Entra tokens: 401.
	req := httptest.NewRequest(http.MethodPost, applySetsPath, nil)
	req.Header.Add("Authorization", "Bearer "+ciEntra)
	req.Header.Add("Authorization", "Bearer "+ciEntra)
	req.Header.Set("X-Fleet-GitHub-Token", ciToken("two-auth", nil))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("two Authorization headers: %d, want 401", rec.Code)
	}

	// The 401 says nothing about which check failed.
	rec = doCI(t, h, http.MethodPost, applySetsPath, ciEntra, ciToken("ok-1", nil))
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["kind"] != "Status" || body["reason"] != "Unauthorized" || body["message"] != "" || body["details"] != nil ||
		rec.Header().Get("WWW-Authenticate") != `Bearer error="invalid_token"` {
		t.Errorf("401 body %s, headers %v", rec.Body, rec.Header())
	}

	// A wrong workflow commit says what to use; the event gate says nothing.
	for _, tc := range []struct {
		name, reason, msg string
		mut               func(map[string]any)
	}{
		{"wsha", "WorkflowNotAllowed", "bruk navikt/copilot/.github/workflows/fleet-deploy.yaml@v1", func(c map[string]any) { c["job_workflow_sha"] = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" }},
		{"wev", "Forbidden", "", func(c map[string]any) { c["event_name"] = "pull_request_target" }},
	} {
		rec = doCI(t, h, http.MethodPost, applySetsPath, ciEntra, ciToken(tc.name, tc.mut))
		body = map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusForbidden || body["reason"] != tc.reason || body["message"] != tc.msg {
			t.Errorf("%s: %d %s", tc.name, rec.Code, rec.Body)
		}
	}

	js.err = errors.New("db down")
	if got := post(ciEntra, ciToken("db-down", nil)); got != http.StatusServiceUnavailable {
		t.Errorf("jti store down: %d, want 503", got)
	}
	fresh, _, freshDown := ciServer(t)
	freshDown.Store(true)
	if got := doCI(t, fresh, http.MethodPost, applySetsPath, ciEntra, ciToken("jwks", nil)).Code; got != http.StatusServiceUnavailable {
		t.Errorf("JWKS down without cache: %d, want 503", got)
	}
}

// The header is refused on every other route, whoever calls, before any token check.
func TestCIHeaderRefusedElsewhere(t *testing.T) {
	h, _, _ := ciServer(t)
	for _, tc := range []struct{ method, path, tok string }{
		{http.MethodGet, "/internal/v1/snapshots/routes", gatewayID},
		{http.MethodGet, "/internal/v1/snapshots/routes", ciEntra},
		{http.MethodGet, apisPrefix + "/namespaces/team-a/mcpservers", "user:" + adminID + ":A111111"},
		{http.MethodGet, applySetsPath, ciEntra},
		{http.MethodGet, "/health", ""},
	} {
		if got := doCI(t, h, tc.method, tc.path, tc.tok, ciToken("x", nil)).Code; got != http.StatusForbidden {
			t.Errorf("%s %s as %s with the header: %d, want 403", tc.method, tc.path, tc.tok, got)
		}
	}
	// fleet-ci's Entra token alone is 403 everywhere but POST applysets, probes and person routes included.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/health"}, {http.MethodGet, "/ready"}, {http.MethodGet, "/metrics"},
		{http.MethodGet, "/internal/v1/snapshots/routes"}, {http.MethodGet, apisPrefix + "/namespaces/team-a/mcpservers"},
		{http.MethodGet, apisPrefix + "/whoami"}, {http.MethodGet, applySetsPath},
	} {
		if got := doCI(t, h, tc.method, tc.path, ciEntra).Code; got != http.StatusForbidden {
			t.Errorf("%s %s as fleet-ci without the header: %d, want 403", tc.method, tc.path, got)
		}
	}
	for _, p := range []string{"/health", "/metrics"} {
		if got := doCI(t, h, http.MethodGet, p, "").Code; got != http.StatusOK {
			t.Errorf("%s without a token: %d", p, got)
		}
	}
}

// Without fleet-ci configured the route does not exist, and ciRoute refuses anything but fleet-ci.
func TestApplySetsNotMountedWithoutFleetCI(t *testing.T) {
	h := newServer().routes(testAuthz(t), adminID, testTeams, nil)
	if got := do(t, h, http.MethodPost, applySetsPath, ciEntra, "{}").Code; got == http.StatusOK || got == http.StatusUnauthorized {
		t.Errorf("unconfigured applysets: %d", got)
	}
	// Not mounted: the header is refused on applysets too.
	if got := doCI(t, h, http.MethodPost, applySetsPath, gatewayID, ciToken("off", nil)).Code; got != http.StatusForbidden {
		t.Errorf("unconfigured applysets with the header: %d, want 403", got)
	}
	s := newServer()
	s.ci, _ = testCIVerifier(t)
	reached := false
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, applySetsPath, nil)
	req.Header.Set("X-Fleet-GitHub-Token", ciToken("direct", nil))
	req = req.WithContext(context.WithValue(req.Context(), callerCtxKey{}, &tableCaller{typ: callerGateway}))
	s.ciRoute(func(http.ResponseWriter, *http.Request) { reached = true })(rec, req)
	if rec.Code != http.StatusForbidden || reached {
		t.Errorf("ciRoute as gateway: %d, reached %v", rec.Code, reached)
	}
}

// ciRoute hands the verified claims to the handler.
func TestCIRouteExposesClaims(t *testing.T) {
	s := newServer()
	s.ci, _ = testCIVerifier(t)
	s.store.Store(&storeBox{&jtiFake{seen: map[string]bool{}}})
	var got *auth.GitHubClaims
	req := httptest.NewRequest(http.MethodPost, applySetsPath, nil)
	req.Header.Set("X-Fleet-GitHub-Token", ciToken("claims", nil))
	req = req.WithContext(context.WithValue(req.Context(), callerCtxKey{}, &tableCaller{typ: callerFleetCI}))
	s.ciRoute(func(_ http.ResponseWriter, r *http.Request) { got = CIClaimsOf(r.Context()) })(httptest.NewRecorder(), req)
	if got == nil || got.RepositoryID != 123 || got.JTI != "claims" || got.EventName != "push" {
		t.Errorf("claims = %+v", got)
	}
}

// Real Postgres: a jti is spent once even under concurrent inserts from many replicas, and expired rows go.
func TestRealPostgresReserveJTI(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(10 * time.Minute)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			ok, err := db.ReserveJTI(ctx, "race", until)
			if err != nil {
				t.Error(err)
			}
			if ok {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d concurrent reservations won, want 1", wins.Load())
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO ci_token_jti VALUES ('old', now() - interval '1 second')`); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.ReserveJTI(ctx, "next", until); !ok || err != nil {
		t.Fatalf("next: %v %v", ok, err)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM ci_token_jti WHERE jti = 'old'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("expired row left: %d %v", n, err)
	}
}

// Only a Bearer credential counts: a raw JWT or another scheme with the same payload is not read.
func TestUnverifiedAzpNeedsBearer(t *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"azp":"fleet-ci"}`))
	jwt := "e30." + payload + ".sig"
	for h, want := range map[string]int{"Bearer " + jwt: 1, jwt: 0, "Basic " + jwt: 0} {
		r := httptest.NewRequest(http.MethodGet, "/health", nil)
		r.Header.Set("Authorization", h)
		if got := len(unverifiedAzp(r)); got != want {
			t.Errorf("%q: %d azp, want %d", h[:6], got, want)
		}
	}
}
