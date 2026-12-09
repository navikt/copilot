package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

const (
	testAud   = "https://fleet-deploy.ekstern.dev.nav.no"
	testOwner = "11848947"
	validBody = `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","spec":{"repositoryID":1,"sha":"abc","objects":[]}}`
)

var testKey = mustKey()

func mustKey() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}

type fixture struct {
	t         *testing.T
	s         *server
	clock     time.Time
	jwksHits  atomic.Int32
	jwksDown  atomic.Bool
	jwksKid   atomic.Value
	jwksGate  chan struct{} // when set, a JWKS fetch waits for it
	jwksRedir string
	coreQuery string
	logs      bytes.Buffer
	coreHits  atomic.Int32
	coreReq   *http.Request
	coreBody  []byte
	coreReply func(w http.ResponseWriter)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, clock: time.Date(2026, 12, 8, 12, 0, 30, 0, time.UTC)}
	f.jwksKid.Store("k1")
	f.coreReply = func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"kind":"ApplySet"}`)
	}
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.jwksHits.Add(1)
		if f.jwksGate != nil {
			<-f.jwksGate
		}
		if f.jwksRedir != "" {
			http.Redirect(w, r, f.jwksRedir, http.StatusFound)
			return
		}
		if f.jwksDown.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		pub := testKey.PublicKey
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": f.jwksKid.Load().(string), "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		}}})
	}))
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.coreHits.Add(1)
		f.coreReq = r
		f.coreQuery = r.URL.RawQuery
		f.coreBody, _ = io.ReadAll(r.Body)
		f.coreReply(w)
	}))
	t.Cleanup(jwksSrv.Close)
	t.Cleanup(core.Close)
	now := func() time.Time { return f.clock }
	f.s = &server{
		audience:  testAud,
		ownerIDs:  []string{testOwner},
		coreURL:   core.URL,
		jwks:      &jwks{url: jwksSrv.URL, client: &http.Client{CheckRedirect: noRedirect}, now: now, fetching: make(chan struct{}, 1)},
		appToken:  func(context.Context) (string, error) { return "app-token", nil },
		core:      &http.Client{Timeout: coreTimeout, CheckRedirect: noRedirect},
		bodySlots: make(chan struct{}, maxBodyReaders),
		perIP:     newLimiter(120, 1000, now),
		global:    newLimiter(600, 1, now),
		perRepo:   newLimiter(30, 1000, now),
		requests:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fleet_ci_requests_total"}, []string{"verdict", "reason"}),
		xffHops:   prometheus.NewHistogram(prometheus.HistogramOpts{Name: "fleet_ci_xff_hops"}),
		now:       now,
		log:       slog.New(slog.NewJSONHandler(&f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	return f
}

func (f *fixture) claims() map[string]any {
	n := f.clock.Unix()
	return map[string]any{
		"iss": githubIssuer, "aud": testAud, "exp": n + 300, "nbf": n - 5, "iat": n - 5,
		"repository_owner_id": testOwner, "repository_id": "42", "run_id": "7", "sha": "abc",
		"event_name": "push", "ref": "refs/heads/main", "ref_type": "branch",
	}
}

func sign(hdr, cl map[string]any) string {
	h, _ := json.Marshal(hdr)
	c, _ := json.Marshal(cl)
	in := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
	d := sha256.Sum256([]byte(in))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, testKey, crypto.SHA256, d[:])
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func token(cl map[string]any) string {
	return sign(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"}, cl)
}

func (f *fixture) post(tok string, mod ...func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, applySetsPath, strings.NewReader(validBody))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+tok)
	for _, m := range mod {
		m(r)
	}
	w := httptest.NewRecorder()
	f.s.ServeHTTP(w, r)
	return w
}

func (f *fixture) ok() string { return token(f.claims()) }

func TestValidRequestForwarded(t *testing.T) {
	f := newFixture(t)
	tok := f.ok()
	w := f.post(tok, func(r *http.Request) {
		r.URL.RawQuery = "dryRun=All"
		r.Header.Set("X-Fleet-GitHub-Token", "forged")
		r.Header.Set("X-Fleet-Caller", "forged")
		r.Header.Set("Cookie", "x=y")
	})
	if w.Code != http.StatusCreated || w.Body.String() != `{"kind":"ApplySet"}` {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
	r := f.coreReq
	if string(f.coreBody) != validBody {
		t.Errorf("body changed: %q", f.coreBody)
	}
	if r.URL.Path != applySetsPath || r.URL.RawQuery != "dryRun=All" {
		t.Errorf("target %s?%s", r.URL.Path, r.URL.RawQuery)
	}
	if got := r.Header.Values("X-Fleet-GitHub-Token"); len(got) != 1 || got[0] != tok {
		t.Errorf("X-Fleet-GitHub-Token = %v", got)
	}
	if r.Header.Get("X-Fleet-Caller") != "" || r.Header.Get("Cookie") != "" {
		t.Error("client headers reached the core")
	}
	if r.Header.Get("Authorization") != "Bearer app-token" {
		t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
	}
	if len(r.Header.Get("X-Request-Id")) != 32 {
		t.Errorf("X-Request-Id = %q", r.Header.Get("X-Request-Id"))
	}
	if v := testutil.ToFloat64(f.s.requests.WithLabelValues("forwarded", "core_201")); v != 1 {
		t.Errorf("metric = %v", v)
	}
}

func TestPerIPLimit(t *testing.T) {
	f := newFixture(t)
	spoof := 0
	req := func() int {
		spoof++
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		r.RemoteAddr = "10.0.0.1:1234"
		// Rotating client-supplied entries must not create new buckets.
		r.Header.Set("X-Forwarded-For", "10.0.0."+string(rune('0'+spoof%10))+", 203.0.113.9")
		w := httptest.NewRecorder()
		f.s.ServeHTTP(w, r)
		return w.Code
	}
	for range 120 {
		if c := req(); c != http.StatusNotFound {
			t.Fatalf("under limit got %d", c)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	w := httptest.NewRecorder()
	f.s.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("got %d retry=%q", w.Code, w.Header().Get("Retry-After"))
	}
	f.clock = f.clock.Add(time.Minute)
	if c := req(); c != http.StatusNotFound {
		t.Fatalf("next window got %d", c)
	}
}

func TestLimiterBoundedKeys(t *testing.T) {
	now := time.Unix(0, 0)
	l := newLimiter(10, 2, func() time.Time { return now })
	l.allow("a")
	l.allow("b")
	if ok, _ := l.allow("c"); ok {
		t.Fatal("new key past the cap was allowed")
	}
	if len(l.counts) != 2 {
		t.Fatalf("map grew to %d", len(l.counts))
	}
}

func TestEverythingElseIs404(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct{ m, p string }{
		{http.MethodGet, "/health"}, {http.MethodGet, "/metrics"}, {http.MethodGet, applySetsPath},
		{http.MethodPut, applySetsPath}, {http.MethodPost, applySetsPath + "/x"}, {http.MethodPost, "/"},
	} {
		r := httptest.NewRequest(c.m, c.p, strings.NewReader(validBody))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.s.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound || w.Body.Len() != 0 {
			t.Errorf("%s %s: %d %q", c.m, c.p, w.Code, w.Body.String())
		}
	}
	if f.coreHits.Load() != 0 {
		t.Error("core called")
	}
}

func TestContentTypeAndSize(t *testing.T) {
	f := newFixture(t)
	tok := f.ok()
	if w := f.post(tok, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("content type: %d", w.Code)
	}
	if w := f.post(tok, func(r *http.Request) { r.Header.Set("Content-Type", "application/json; charset=utf-8") }); w.Code != http.StatusCreated {
		t.Errorf("json with charset: %d", w.Code)
	}
	big := `{"a":"` + strings.Repeat("x", maxBodyBytes) + `"}`
	// Declared length over the cap.
	if w := f.post(tok, func(r *http.Request) {
		r.Body = io.NopCloser(strings.NewReader(big))
		r.ContentLength = int64(len(big))
	}); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("declared size: %d", w.Code)
	}
	// Unknown length (chunked).
	if w := f.post(tok, func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(big)); r.ContentLength = -1 }); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("chunked size: %d", w.Code)
	}
	if w := f.post(tok, func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("{")); r.ContentLength = 1 }); w.Code != http.StatusBadRequest {
		t.Errorf("bad json: %d", w.Code)
	}
	if f.coreHits.Load() != 1 {
		t.Errorf("core hits %d", f.coreHits.Load())
	}
}

func TestUnauthorizedHasNoDetail(t *testing.T) {
	f := newFixture(t)
	w := f.post("garbage")
	if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != `Bearer error="invalid_token"` {
		t.Fatalf("got %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	var st map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &st)
	if st["reason"] != "Unauthorized" || st["message"] != "" || st["details"] != nil || st["kind"] != "Status" {
		t.Fatalf("body %s", w.Body.String())
	}
}

func TestTokenChecks(t *testing.T) {
	f := newFixture(t)
	n := f.clock.Unix()
	cases := map[string]string{
		"alg none":  sign(map[string]any{"alg": "none", "kid": "k1"}, f.claims()),
		"alg HS256": sign(map[string]any{"alg": "HS256", "kid": "k1"}, f.claims()),
		"no kid":    sign(map[string]any{"alg": "RS256"}, f.claims()),
		"crit":      sign(map[string]any{"alg": "RS256", "kid": "k1", "crit": []string{"x"}}, f.claims()),
		"bad sig":   f.ok()[:len(f.ok())-4] + "AAAA",
	}
	mut := func(k string, v any) string {
		c := f.claims()
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
		return token(c)
	}
	cases["iss"] = mut("iss", "https://token.actions.githubusercontent.com/")
	cases["aud"] = mut("aud", "https://fleet-deploy.nav.no")
	cases["aud array two"] = mut("aud", []string{testAud, "x"})
	cases["expired"] = mut("exp", n-61)
	cases["expired past skew, iat earlier"] = func() string { c := f.claims(); c["iat"] = n - 300; c["exp"] = n - 61; return token(c) }()
	cases["expired at skew edge"] = func() string { c := f.claims(); c["iat"] = n - 300; c["exp"] = n - 60; return token(c) }()
	cases["nbf future"] = mut("nbf", n+61)
	cases["no nbf"] = mut("nbf", nil)
	cases["long lived"] = func() string { c := f.claims(); c["iat"] = n - 400; c["exp"] = n + 201; return token(c) }()
	cases["repo id missing"] = mut("repository_id", nil)
	cases["repo id empty"] = mut("repository_id", "")
	cases["owner"] = mut("repository_owner_id", "29488289")
	cases["owner missing"] = mut("repository_owner_id", nil)
	for name, tok := range cases {
		if w := f.post(tok); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: got %d", name, w.Code)
		}
	}
	if w := f.post(mut("aud", []string{testAud})); w.Code != http.StatusCreated {
		t.Errorf("aud single array: %d", w.Code)
	}
	if w := f.post(func() string { c := f.claims(); c["iat"] = n - 300; c["exp"] = n - 59; return token(c) }()); w.Code != http.StatusCreated {
		t.Errorf("within skew: %d", w.Code)
	}
	if f.coreHits.Load() != 2 {
		t.Errorf("core hits %d", f.coreHits.Load())
	}
}

func TestEmptyOwnerListRefusesAll(t *testing.T) {
	f := newFixture(t)
	f.s.ownerIDs = nil
	if w := f.post(f.ok()); w.Code != http.StatusUnauthorized {
		t.Fatalf("got %d", w.Code)
	}
}

func TestUnknownKidRefetchAtMostOncePerMinute(t *testing.T) {
	f := newFixture(t)
	f.post(f.ok())
	if f.jwksHits.Load() != 1 {
		t.Fatalf("initial fetch hits %d", f.jwksHits.Load())
	}
	bad := sign(map[string]any{"alg": "RS256", "kid": "unknown"}, f.claims())
	f.clock = f.clock.Add(jwksRefetchGap)
	for range 50 {
		if w := f.post(bad); w.Code != http.StatusUnauthorized {
			t.Fatalf("got %d", w.Code)
		}
	}
	if f.jwksHits.Load() != 2 {
		t.Fatalf("hits %d, want 2", f.jwksHits.Load())
	}
}

func TestJWKSUnavailable(t *testing.T) {
	f := newFixture(t)
	f.jwksDown.Store(true)
	if w := f.post(f.ok()); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no cache: %d", w.Code)
	}
	f.jwksDown.Store(false)
	f.clock = f.clock.Add(jwksRefetchGap)
	if w := f.post(f.ok()); w.Code != http.StatusCreated {
		t.Fatalf("recovered: %d", w.Code)
	}
	// Stale cache keeps serving while GitHub is down, until jwksMaxAge.
	f.jwksDown.Store(true)
	f.clock = f.clock.Add(2 * jwksRefreshAge)
	if w := f.post(f.ok()); w.Code != http.StatusCreated {
		t.Fatalf("stale cache: %d", w.Code)
	}
	f.clock = f.clock.Add(jwksMaxAge)
	if w := f.post(f.ok()); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expired cache: %d", w.Code)
	}
}

func TestGlobalAndRepoLimits(t *testing.T) {
	f := newFixture(t)
	f.s.global = newLimiter(5, 1, func() time.Time { return f.clock })
	f.s.perRepo = newLimiter(3, 100, func() time.Time { return f.clock })
	for i := range 3 {
		if w := f.post(f.ok()); w.Code != http.StatusCreated {
			t.Fatalf("req %d: %d", i, w.Code)
		}
	}
	if w := f.post(f.ok()); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("repo limit: %d", w.Code)
	}
	other := f.claims()
	other["repository_id"] = "43"
	if w := f.post(token(other)); w.Code != http.StatusTooManyRequests {
		// Global is at 5 after 4 counted calls + this one; this one is the 5th, so allowed.
		if w.Code != http.StatusCreated {
			t.Fatalf("other repo: %d", w.Code)
		}
	}
	if w := f.post(token(other)); w.Code != http.StatusTooManyRequests {
		t.Fatalf("global limit: %d", w.Code)
	}
	if v := testutil.ToFloat64(f.s.requests.WithLabelValues("rejected", "global_limit")); v != 1 {
		t.Errorf("global_limit metric %v", v)
	}
}

func TestEventGate(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		event, ref, refType string
		want                int
	}{
		{"push", "refs/heads/main", "branch", http.StatusCreated},
		{"workflow_dispatch", "refs/heads/x", "branch", http.StatusCreated},
		{"pull_request", "refs/pull/12/merge", "", http.StatusCreated},
		{"push", "refs/tags/v1", "tag", http.StatusForbidden},
		{"push", "refs/tags/x", "branch", http.StatusForbidden},
		{"push", "refs/pull/1/merge", "branch", http.StatusForbidden},
		{"workflow_dispatch", "refs/tags/x", "branch", http.StatusForbidden},
		{"pull_request", "refs/pull/12/head", "", http.StatusForbidden},
		{"pull_request", "refs/pull/x/merge", "", http.StatusForbidden},
		{"pull_request_target", "refs/heads/main", "branch", http.StatusForbidden},
		{"workflow_run", "refs/heads/main", "branch", http.StatusForbidden},
	}
	for _, c := range cases {
		cl := f.claims()
		cl["event_name"], cl["ref"], cl["ref_type"] = c.event, c.ref, c.refType
		if w := f.post(token(cl)); w.Code != c.want {
			t.Errorf("%s %s: %d, want %d", c.event, c.ref, w.Code, c.want)
		}
	}
}

func TestCoreResponses(t *testing.T) {
	f := newFixture(t)
	reply := func(code int, ct, body string) {
		f.coreReply = func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Retry-After", "9")
			w.Header().Set("Set-Cookie", "leak=1")
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}
	}
	statusBody := `{"apiVersion":"v1","kind":"Status","status":"Failure","code":503,"reason":"ServiceUnavailable","message":"kill switch"}`
	cases := []struct {
		code       int
		ct, body   string
		wantCode   int
		wantVerbat bool
	}{
		{422, "application/json", `{"odd":true}`, 422, true},
		{404, "application/json", `{"kind":"Status","code":404}`, 404, true},
		{429, "application/json", `{}`, 429, true},
		{503, "application/json", statusBody, 503, true},
		{500, "text/html", "<h1>boom</h1>", 503, false},
		{502, "application/json", `{"kind":"Status"}`, 503, false},
		{503, "application/json", strings.Replace(statusBody, `"code":503`, `"code":500`, 1), 503, false},
		{503, "application/json", strings.Replace(statusBody, `"Failure"`, `"Success"`, 1), 503, false},
		{503, "application/json", strings.Replace(statusBody, `"apiVersion":"v1"`, `"apiVersion":"v2"`, 1), 503, false},
		{503, "application/json", strings.Replace(statusBody, "kill switch", strings.Repeat("k", 900<<10), 1), 503, true},
	}
	for _, c := range cases {
		reply(c.code, c.ct, c.body)
		w := f.post(f.ok())
		if w.Code != c.wantCode {
			t.Errorf("core %d: got %d", c.code, w.Code)
			continue
		}
		if w.Header().Get("Set-Cookie") != "" {
			t.Errorf("core %d: Set-Cookie passed", c.code)
		}
		if c.wantVerbat {
			if w.Body.String() != c.body || w.Header().Get("Content-Type") != c.ct || w.Header().Get("Retry-After") != "9" {
				t.Errorf("core %d: not verbatim: %q %q", c.code, w.Body.String(), w.Header())
			}
		} else if !isStatus(w.Body.Bytes(), 503) || w.Body.String() == c.body || !strings.Contains(w.Body.String(), "upstream unavailable") {
			t.Errorf("core %d: body %q", c.code, w.Body.String())
		}
	}
}

func TestCoreTimeoutAndNoRetry(t *testing.T) {
	f := newFixture(t)
	f.s.core.Timeout = 50 * time.Millisecond
	f.coreReply = func(http.ResponseWriter) { time.Sleep(200 * time.Millisecond) }
	if w := f.post(f.ok()); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("timeout: %d", w.Code)
	}
	f.s.coreURL = "http://127.0.0.1:1"
	if w := f.post(f.ok()); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("connection refused: %d", w.Code)
	}
	if f.coreHits.Load() != 1 {
		t.Fatalf("core hits %d, want 1 (no retry)", f.coreHits.Load())
	}
}

func TestAppTokenFailure(t *testing.T) {
	f := newFixture(t)
	f.s.appToken = func(context.Context) (string, error) { return "", errors.New("down") }
	if w := f.post(f.ok()); w.Code != http.StatusServiceUnavailable || f.coreHits.Load() != 0 {
		t.Fatalf("got %d, core hits %d", w.Code, f.coreHits.Load())
	}
}

func TestClientIPUsesRightmostHop(t *testing.T) {
	f := newFixture(t)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.1.1.1:1234"
	r.Header.Add("X-Forwarded-For", "1.1.1.1")
	r.Header.Add("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	if got, hops := f.s.clientIP(r); got != "203.0.113.9" || hops != 3 {
		t.Fatalf("got %s hops %d", got, hops)
	}
	if strings.Contains(f.logs.String(), "203.0.113.9") || strings.Contains(f.logs.String(), "6.6.6.6") {
		t.Errorf("raw client address logged: %s", f.logs.String())
	}
	r.Header.Del("X-Forwarded-For")
	if got, _ := f.s.clientIP(r); got != "10.1.1.1" {
		t.Fatalf("no XFF: got %s", got)
	}
	// A public peer is not the ingress: its XFF is ignored.
	r.RemoteAddr = "198.51.100.7:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got, _ := f.s.clientIP(r); got != "198.51.100.7" {
		t.Fatalf("public peer: got %s", got)
	}
}

func TestIPLimitSaturatedReason(t *testing.T) {
	f := newFixture(t)
	f.s.perIP = newLimiter(120, 1, func() time.Time { return f.clock })
	for _, ip := range []string{"10.0.0.1", "10.0.0.2"} {
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		r.RemoteAddr = ip + ":1"
		f.s.ServeHTTP(httptest.NewRecorder(), r)
	}
	if v := testutil.ToFloat64(f.s.requests.WithLabelValues("rejected", "ip_limit_saturated")); v != 1 {
		t.Fatalf("saturated metric %v", v)
	}
	if v := testutil.ToFloat64(f.s.requests.WithLabelValues("rejected", "ip_limit")); v != 0 {
		t.Fatalf("ip_limit metric %v", v)
	}
}

func TestJWKSColdStartSurvivesCallerCancel(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := verify(ctx, f.s.jwks, f.ok(), testAud, f.clock); err != nil {
		t.Fatalf("cancelled caller: %v", err)
	}
	if w := f.post(f.ok()); w.Code != http.StatusCreated || f.jwksHits.Load() != 1 {
		t.Fatalf("next caller: %d, jwks hits %d", w.Code, f.jwksHits.Load())
	}
}

func TestRemovedKeyStopsVerifyingAfterRefresh(t *testing.T) {
	f := newFixture(t)
	if w := f.post(f.ok()); w.Code != http.StatusCreated {
		t.Fatalf("first: %d", w.Code)
	}
	f.jwksKid.Store("k2") // GitHub rotated k1 out.
	f.clock = f.clock.Add(jwksRefreshAge - time.Second)
	if w := f.post(f.ok()); w.Code != http.StatusCreated {
		t.Fatalf("before refresh: %d", w.Code)
	}
	f.clock = f.clock.Add(2 * time.Second)
	if w := f.post(f.ok()); w.Code != http.StatusUnauthorized {
		t.Fatalf("after refresh: %d", w.Code)
	}
}

func TestCoreBodyFailsAfterHeaders(t *testing.T) {
	f := newFixture(t)
	f.coreReply = func(w http.ResponseWriter) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"kind":`)
	}
	w := f.post(f.ok())
	if w.Code != http.StatusServiceUnavailable || !isStatus(w.Body.Bytes(), 503) {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(f.logs.String(), `"level":"ERROR"`) {
		t.Error("not logged as error")
	}
}

func TestOptionsStarIs404(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = newPublicServer(f.s)
	srv.Start()
	t.Cleanup(srv.Close)
	req, _ := http.NewRequest(http.MethodOptions, srv.URL, nil)
	req.URL.Opaque = "*"
	resp, err := srv.Client().Do(req) //nolint:gosec // local test server
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("OPTIONS *: %d", resp.StatusCode)
	}
}

func TestLogsHoldNoTokenOrBody(t *testing.T) {
	f := newFixture(t)
	tok := f.ok()
	f.post(tok)
	f.post(tok, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	f.post(token(map[string]any{"iss": "x"}))
	f.coreReply = func(w http.ResponseWriter) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusCreated)
	}
	f.post(tok)
	logs := f.logs.String()
	if !strings.Contains(logs, `"verdict":"forwarded"`) {
		t.Fatalf("no request log: %s", logs)
	}
	for _, secret := range []string{tok, strings.Split(tok, ".")[2], "app-token", `"repositoryID"`, "ApplySet"} {
		if strings.Contains(logs, secret) {
			t.Errorf("log contains %q", secret)
		}
	}
}

func TestConfigFailsClosed(t *testing.T) {
	env := map[string]string{ //nolint:gosec // test config, no credentials
		"FLEET_CI_AUDIENCE": testAud, "FLEET_CONTROL_URL": "http://fleet-control",
		"FLEET_CONTROL_AUDIENCE": "api://dev-gcp.copilot.fleet-control/.default", "NAIS_TOKEN_ENDPOINT": "http://texas/token",
	}
	for _, k := range []string{"FLEET_CI_AUDIENCE", "FLEET_CONTROL_URL", "FLEET_CONTROL_AUDIENCE", "NAIS_TOKEN_ENDPOINT"} {
		missing := map[string]string{}
		for kk, v := range env {
			if kk != k {
				missing[kk] = v
			}
		}
		if _, err := newServer(func(s string) string { return missing[s] }, slog.New(slog.DiscardHandler), prometheus.NewRegistry()); err == nil {
			t.Errorf("started without %s", k)
		}
	}
	s, err := newServer(func(s string) string { return env[s] }, slog.New(slog.DiscardHandler), prometheus.NewRegistry())
	if err != nil || len(s.ownerIDs) != 0 {
		t.Fatalf("err %v owners %v", err, s.ownerIDs)
	}
}

func TestWriteTimeoutCoversRequestBudget(t *testing.T) {
	srv := newPublicServer(http.NotFoundHandler())
	if srv.WriteTimeout <= srv.ReadTimeout+jwksFetchTimeout+coreTimeout {
		t.Fatalf("WriteTimeout %v does not cover read %v + JWKS %v + core %v", srv.WriteTimeout, srv.ReadTimeout, jwksFetchTimeout, coreTimeout)
	}
}

func TestKnownKidNotBlockedByRefresh(t *testing.T) {
	f := newFixture(t)
	f.post(f.ok())
	f.jwksGate = make(chan struct{})
	defer close(f.jwksGate)
	f.clock = f.clock.Add(jwksRefetchGap)
	bad := sign(map[string]any{"alg": "RS256", "kid": "unknown"}, f.claims())
	go func() { _, _ = verify(context.Background(), f.s.jwks, bad, testAud, f.clock) }()
	for f.jwksHits.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	done := make(chan error, 1)
	go func() { _, err := verify(context.Background(), f.s.jwks, f.ok(), testAud, f.clock); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("known kid during refresh: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("known kid blocked by refresh")
	}
	f.s.jwks.mu.Lock()
	f.s.jwks.triedAt = time.Time{} // make a second fetch due while the first is in flight
	f.s.jwks.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := verify(ctx, f.s.jwks, sign(map[string]any{"alg": "RS256", "kid": "other"}, f.claims()), testAud, f.clock); !errors.Is(err, errJWKSUnavailable) {
		t.Fatalf("waiter ignored ctx: %v", err)
	}
}

func TestBodyReadersBounded(t *testing.T) {
	f := newFixture(t)
	for range maxBodyReaders {
		f.s.bodySlots <- struct{}{}
	}
	w := f.post(f.ok())
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("got %d", w.Code)
	}
	<-f.s.bodySlots
	if w := f.post(f.ok()); w.Code != http.StatusCreated {
		t.Fatalf("slot free: %d", w.Code)
	}
}

func TestBadJSONAfterAuth(t *testing.T) {
	f := newFixture(t)
	bad := func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("{")) }
	if w := f.post("x.y.z", bad); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated bad JSON: %d", w.Code)
	}
	if w := f.post(f.ok(), bad); w.Code != http.StatusBadRequest {
		t.Fatalf("authenticated bad JSON: %d", w.Code)
	}
}

func TestClaimTimeOverflowRejected(t *testing.T) {
	f := newFixture(t)
	c := f.claims()
	c["iat"] = int64(math.MinInt64 + 1000)
	if w := f.post(token(c)); w.Code != http.StatusUnauthorized {
		t.Fatalf("overflowing iat: %d", w.Code)
	}
}

func TestNonCanonicalSignatureRejected(t *testing.T) {
	f := newFixture(t)
	tok := f.ok()
	last := tok[len(tok)-1]
	// 2048-bit signature: the last char carries 4 unused bits; flip one.
	alpha := "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	tok = tok[:len(tok)-1] + string(alpha[strings.IndexByte(alpha, last)^1])
	if w := f.post(tok); w.Code != http.StatusUnauthorized {
		t.Fatalf("non-canonical signature: %d", w.Code)
	}
}

func TestQueryForwardedVerbatim(t *testing.T) {
	f := newFixture(t)
	q := "dryRun=All#x"
	if w := f.post(f.ok(), func(r *http.Request) { r.URL.RawQuery = q }); w.Code != http.StatusCreated {
		t.Fatalf("got %d", w.Code)
	}
	if f.coreQuery != q {
		t.Fatalf("core saw query %q, want %q", f.coreQuery, q)
	}
}

func TestRedirectsNotFollowed(t *testing.T) {
	var hits atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(trap.Close)
	f := newFixture(t)
	f.coreReply = func(w http.ResponseWriter) {
		w.Header().Set("Location", trap.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}
	f.post(f.ok())
	if hits.Load() != 0 {
		t.Fatal("core redirect followed: GitHub token sent to the redirect target")
	}
	g := newFixture(t)
	g.jwksRedir = trap.URL
	if w := g.post(g.ok()); w.Code != http.StatusServiceUnavailable || hits.Load() != 0 {
		t.Fatalf("jwks redirect: %d, trap hits %d", w.Code, hits.Load())
	}
}

func TestBadJSONFromForeignOwnerIs401(t *testing.T) {
	f := newFixture(t)
	c := f.claims()
	c["repository_owner_id"] = "999"
	if w := f.post(token(c), func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("{")) }); w.Code != http.StatusUnauthorized {
		t.Fatalf("foreign owner, bad JSON: %d", w.Code)
	}
}

func TestColdStartConcurrentMissesShareOneFetch(t *testing.T) {
	f := newFixture(t)
	f.jwksGate = make(chan struct{})
	release := sync.OnceFunc(func() { close(f.jwksGate) })
	t.Cleanup(release) // jwksSrv.Close waits for a handler held at the gate
	waiting := make(chan struct{}, 2)
	f.s.jwks.onWait = func() { waiting <- struct{}{} }
	errs := make(chan error, 2)
	call := func() { _, err := verify(context.Background(), f.s.jwks, f.ok(), testAud, f.clock); errs <- err }
	go call()
	for f.jwksHits.Load() < 1 {
		runtime.Gosched()
	}
	go call()
	select {
	case <-waiting:
	case err := <-errs:
		t.Fatalf("second miss did not wait for the fetch in flight: %v", err)
	}
	release()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent cold-start miss: %v", err)
		}
	}
	if n := f.jwksHits.Load(); n != 1 {
		t.Fatalf("jwks hits %d, want 1", n)
	}
}

func TestUnknownKidAfterFailedFetchIs503(t *testing.T) {
	f := newFixture(t)
	f.post(f.ok())
	f.jwksDown.Store(true)
	f.clock = f.clock.Add(jwksRefetchGap)
	bad := sign(map[string]any{"alg": "RS256", "kid": "new"}, f.claims())
	if w := f.post(bad); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unknown kid, fetch failed: %d", w.Code)
	}
	if w := f.post(f.ok()); w.Code != http.StatusCreated {
		t.Fatalf("known kid from cache: %d", w.Code)
	}
}

// The workflow prints X-Request-Id; every answer carries the id the core got, never the core's own.
func TestRequestIDOnEveryResponse(t *testing.T) {
	f := newFixture(t)
	f.coreReply = func(w http.ResponseWriter) {
		w.Header().Set("X-Request-Id", "from-core")
		w.WriteHeader(http.StatusCreated)
	}
	w := f.post(f.ok())
	if got := w.Header().Get("X-Request-Id"); len(got) != 32 || got != f.coreReq.Header.Get("X-Request-Id") {
		t.Errorf("forwarded: X-Request-Id = %q, core got %q", got, f.coreReq.Header.Get("X-Request-Id"))
	}
	if w := f.post("not-a-token"); w.Code != http.StatusUnauthorized || len(w.Header().Get("X-Request-Id")) != 32 {
		t.Errorf("rejection: %d X-Request-Id = %q", w.Code, w.Header().Get("X-Request-Id"))
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	f.s.ServeHTTP(rec, r)
	if len(rec.Header().Get("X-Request-Id")) != 32 {
		t.Errorf("404: X-Request-Id = %q", rec.Header().Get("X-Request-Id"))
	}
}

type countingReader struct{ n atomic.Int64 }

func (c *countingReader) Read(p []byte) (int, error) { c.n.Add(int64(len(p))); return 0, io.EOF }

// M2: no token, a bad token or a foreign owner is refused before a body slot is taken or a body byte read.
func TestAuthBeforeBody(t *testing.T) {
	f := newFixture(t)
	foreign := f.claims()
	foreign["repository_owner_id"] = "999"
	for name, tok := range map[string]string{"none": "", "garbage": "x.y.z", "foreign owner": token(foreign)} {
		for range maxBodyReaders {
			f.s.bodySlots <- struct{}{}
		}
		var rd countingReader
		w := f.post(tok, func(r *http.Request) {
			r.Body = io.NopCloser(&rd)
			if tok == "" {
				r.Header.Del("Authorization")
			}
		})
		for range maxBodyReaders {
			<-f.s.bodySlots
		}
		if w.Code != http.StatusUnauthorized || rd.n.Load() != 0 {
			t.Errorf("%s: %d, %d body bytes asked for; want 401 and none", name, w.Code, rd.n.Load())
		}
	}
}

func TestJWKSSkipsWeakOrWrongAlgKeys(t *testing.T) {
	weak, err := rsa.GenerateKey(rand.Reader, 1024) //nolint:gosec // the weak key is the point of the test
	if err != nil {
		t.Fatal(err)
	}
	jwk := func(kid, alg string, pub *rsa.PublicKey) map[string]string {
		return map[string]string{"kty": "RSA", "kid": kid, "use": "sig", "alg": alg,
			"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			jwk("good", "RS256", &testKey.PublicKey), jwk("rs512", "RS512", &testKey.PublicKey), jwk("weak", "RS256", &weak.PublicKey),
		}})
	}))
	t.Cleanup(srv.Close)
	keys, err := (&jwks{url: srv.URL, client: srv.Client()}).fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if keys["good"] == nil || keys["rs512"] != nil || keys["weak"] != nil {
		t.Errorf("keys = %v, want only good", keys)
	}
}
