package mcpproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/navikt/copilot/fleet-gateway-runtime/internal/vertexproxy"
	"github.com/navikt/copilot/lib/actorjwt"
)

const (
	issuer = "https://issuer.example"
	gwAud  = "gw-aud"
	jwt    = "header.payload.sig-actor"
)

type fakeVerifier struct{ claims map[string]actorjwt.Claims }

func (f fakeVerifier) Verify(_ context.Context, bearer string) (actorjwt.Claims, error) {
	if bearer == "down" {
		return actorjwt.Claims{}, errors.New("key set down " + bearer)
	}
	c, ok := f.claims[bearer]
	if !ok {
		return actorjwt.Claims{}, actorjwt.ErrInvalidToken
	}
	return c, nil
}

const (
	runUID  = "0b0c0d0e-0000-4000-8000-000000000042"
	leaseID = "0b0c0d0e-0000-4000-8000-00000000000f"
)

func claims(aud []string, exp time.Duration) actorjwt.Claims {
	now := time.Now()
	return actorjwt.Claims{Issuer: issuer, Subject: "actor/fleet-team/r-" + runUID, Audience: aud, NotBefore: now.Add(-time.Minute), Expires: now.Add(exp)}
}

// fakeAuthz publishes real lease generations through vertexproxy.Leases.
type fakeAuthz struct {
	leases   vertexproxy.Leases
	ended    atomic.Bool
	revalErr atomic.Value // error
	revals   atomic.Int32
	hang     atomic.Bool  // Revalidate waits for its context, like a lookup stuck on the run lock
	slow     atomic.Int64 // Revalidate sleeps this long, ignoring its context, then succeeds
	run      atomic.Value // string: the grant's run uid when set, to test the proxy's own comparison
}

func (a *fakeAuthz) Authorize(context.Context, vertexproxy.Actor, string) (vertexproxy.Grant, error) {
	if a.ended.Load() {
		return vertexproxy.Grant{}, vertexproxy.ErrNoAccess
	}
	g := a.leases.Publish("k", leaseID, "team", time.Now().Add(time.Hour))
	run, _ := a.run.Load().(string)
	if run == "" {
		run = runUID
	}
	return vertexproxy.Grant{Team: "team", RunUID: run, SessionUID: "0b0c0d0e-0000-4000-8000-0000000000aa", LeaseID: leaseID, Lease: g}, nil
}

func (a *fakeAuthz) Revalidate(ctx context.Context, g vertexproxy.Grant) error {
	a.revals.Add(1)
	if d := time.Duration(a.slow.Load()); d > 0 {
		time.Sleep(d)
		return nil
	}
	if a.hang.Load() {
		<-ctx.Done()
		return ctx.Err()
	}
	if e, _ := a.revalErr.Load().(error); e != nil {
		return e
	}
	if _, _, live := g.Lease.State(); !live {
		return vertexproxy.ErrNoAccess
	}
	return nil
}

func (a *fakeAuthz) revoke() { a.leases.Revoke("k") }

type rig struct {
	t       *testing.T
	gw      *httptest.Server
	gwHits  atomic.Int32
	rtCalls atomic.Int32 // requests the proxy's client tried to send, counted at its RoundTripper
	authz   *fakeAuthz
	log     *bytes.Buffer
	proxy   *httptest.Server
	served  chan struct{} // one value per finished proxy call
	token   func(context.Context) (string, error)
	verbose sync.Mutex
}

// newRig starts a TLS fake gateway running gw and the proxy behind a real http.Server with the given timeouts.
func newRig(t *testing.T, gw http.HandlerFunc, readTimeout, writeTimeout time.Duration) *rig {
	t.Helper()
	r := &rig{t: t, authz: &fakeAuthz{}, log: &bytes.Buffer{}, served: make(chan struct{}, 16)}
	r.gw = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { r.gwHits.Add(1); gw(w, req) }))
	t.Cleanup(r.gw.Close)
	pool := x509.NewCertPool()
	pool.AddCert(r.gw.Certificate())
	r.token = func(context.Context) (string, error) { return "m2m-token", nil }
	h, err := New(r.gw.URL, issuer, gwAud, Deps{
		Verifier: fakeVerifier{claims: map[string]actorjwt.Claims{
			jwt:           claims([]string{gwAud}, 10*time.Minute),
			"vertex-tok":  claims([]string{"vertex-aud"}, 10*time.Minute),
			"multi-aud":   claims([]string{gwAud, "vertex-aud"}, 10*time.Minute),
			"short-lived": claims([]string{gwAud}, time.Second),
		}},
		Authz:  r.authz,
		Token:  func(ctx context.Context) (string, error) { return r.token(ctx) },
		Client: countingClient(NewClient(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}), &r.rtCalls),
		Log:    slog.New(slog.NewJSONHandler(lockedWriter{&r.verbose, r.log}, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp/{namespace}/{name}", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer func() { r.served <- struct{}{} }()
		h.ServeHTTP(w, req)
	}))
	r.proxy = httptest.NewUnstartedServer(mux)
	r.proxy.Config.ReadTimeout, r.proxy.Config.WriteTimeout = readTimeout, writeTimeout
	r.proxy.Start()
	t.Cleanup(r.proxy.Close)
	return r
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (r *rig) do(method, path, bearer string, hdr http.Header, body string) *http.Response {
	r.t.Helper()
	req, _ := http.NewRequest(method, r.proxy.URL+path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func ok(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") }

// Guard: fresh outbound headers. Copying r.Header, or adding inbound Fleet-* values, fails this.
func TestForwardsOnlyFreshHeaders(t *testing.T) {
	var got http.Header
	var path, query, body string
	r := newRig(t, func(w http.ResponseWriter, req *http.Request) {
		got, path, query = req.Header.Clone(), req.URL.Path, req.URL.RawQuery
		b, _ := io.ReadAll(req.Body)
		body = string(b)
		ok(w, req)
	}, 0, 0)
	resp := r.do(http.MethodPost, "/mcp/team/srv", jwt, http.Header{
		"Cookie": {"s=1"}, "Fleet-Actor-Binding": {"cnf-verified"}, "Fleet-Agent-Assertion": {"forged"},
		"Fleet-Actor-Token": {"forged"}, "X-Forwarded-For": {"1.2.3.4"}, "Forwarded": {"for=x"},
		"Mcp-Session-Id": {"s1"}, "Mcp-Param-Foo": {"bar"}, "Accept": {"application/json, text/event-stream"},
		"Content-Type": {"application/json"}, "X-Fleet-Run-Id": {"forged-run"}, "X-Fleet-Lease-Id": {"forged-lease"},
	}, `{"jsonrpc":"2.0"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	want := map[string][]string{
		"Authorization": {"Bearer m2m-token"}, "Fleet-Actor-Token": {jwt}, "Fleet-Actor-Binding": {"none"},
		"Mcp-Session-Id": {"s1"}, "Mcp-Param-Foo": {"bar"}, "Content-Type": {"application/json"},
		// Guard: run from the verified token, lease from the lookup, once each; the sandbox's copies never pass.
		"X-Fleet-Run-Id": {runUID}, "X-Fleet-Lease-Id": {leaseID},
	}
	for k, v := range want {
		if fmt.Sprint(got.Values(k)) != fmt.Sprint(v) {
			t.Errorf("%s = %q, want %q", k, got.Values(k), v)
		}
	}
	for _, k := range []string{"Cookie", "Fleet-Agent-Assertion", "X-Forwarded-For", "Forwarded"} {
		if got.Get(k) != "" {
			t.Errorf("%s forwarded", k)
		}
	}
	if path != "/agent/v1/mcp/team/srv" || query != "" || body != `{"jsonrpc":"2.0"}` {
		t.Errorf("path %q query %q body %q", path, query, body)
	}
}

// Guard: the MCP audience only, single aud (R1). Parsing with the Vertex audience, or allowing several, fails this.
func TestRejectsOtherAudience(t *testing.T) {
	r := newRig(t, ok, 0, 0)
	for _, tok := range []string{"vertex-tok", "multi-aud", "unknown", ""} {
		if c := r.do(http.MethodPost, "/mcp/team/srv", tok, nil, "{}").StatusCode; c != 401 {
			t.Errorf("%q: %d, want 401", tok, c)
		}
	}
	if c := r.do(http.MethodPost, "/mcp/team/srv", "down", nil, "{}").StatusCode; c != 503 {
		t.Errorf("key set down: %d, want 503", c)
	}
	if r.gwHits.Load() != 0 {
		t.Error("gateway reached")
	}
}

// Guards: no query, no encoded path, DNS-label segments, one copy of each credential or session header, three methods.
func TestRejectsBadRequests(t *testing.T) {
	r := newRig(t, ok, 0, 0)
	for name, tc := range map[string]struct {
		method, path string
		hdr          http.Header
		want         int
	}{
		"query":          {"POST", "/mcp/team/srv?x=1", nil, 400},
		"empty query":    {"POST", "/mcp/team/srv?", nil, 400},
		"encoded slash":  {"POST", "/mcp/te%2Fam/srv", nil, 404},
		"encoded dot":    {"POST", "/mcp/%2e%2e/srv", nil, 404},
		"encoded letter": {"POST", "/mcp/te%61m/srv", nil, 404},
		"uppercase":      {"POST", "/mcp/Team/srv", nil, 404},
		"dup session":    {"POST", "/mcp/team/srv", http.Header{"Mcp-Session-Id": {"a", "b"}}, 400},
		"dup auth":       {"POST", "/mcp/team/srv", http.Header{"Authorization": {"Bearer " + jwt, "Bearer " + jwt}}, 400},
		"dup method hdr": {"POST", "/mcp/team/srv", http.Header{"Mcp-Method": {"a", "b"}}, 400},
		"put":            {"PUT", "/mcp/team/srv", nil, 405},
		"get with body":  {"GET", "/mcp/team/srv", nil, 400},
	} {
		body := "{}"
		if code := r.do(tc.method, tc.path, jwt, tc.hdr, body).StatusCode; code != tc.want {
			t.Errorf("%s: %d, want %d", name, code, tc.want)
		}
	}
	if r.gwHits.Load() != 0 {
		t.Errorf("gateway reached %d times", r.gwHits.Load())
	}
}

// Guard: a grant for another kjøring than the token's is refused before anything leaves.
func TestRejectsGrantForOtherRun(t *testing.T) {
	r := newRig(t, ok, 0, 0)
	r.authz.run.Store("0b0c0d0e-0000-4000-8000-000000000043")
	if c := r.do(http.MethodPost, "/mcp/team/srv", jwt, nil, "{}").StatusCode; c != 503 || r.gwHits.Load() != 0 {
		t.Errorf("other run: %d, gateway hits %d, want 503 and none", c, r.gwHits.Load())
	}
}

// Guard: lease binding (G4). Skipping Authorize, or the recheck before dispatch, fails this.
func TestRejectsEndedLease(t *testing.T) {
	r := newRig(t, ok, 0, 0)
	r.authz.ended.Store(true)
	if c := r.do(http.MethodPost, "/mcp/team/srv", jwt, nil, "{}").StatusCode; c != 403 {
		t.Errorf("ended: %d, want 403", c)
	}
	r.authz.ended.Store(false)
	r.token = func(context.Context) (string, error) { r.authz.revoke(); return "m2m-token", nil }
	if c := r.do(http.MethodPost, "/mcp/team/srv", jwt, nil, "{}").StatusCode; c != 403 {
		t.Errorf("revoked before dispatch: %d, want 403", c)
	}
	// fleet-control's verdict arrives only through Revalidate; the local generation is still live.
	r.token = func(context.Context) (string, error) {
		r.authz.revalErr.Store(vertexproxy.ErrNoAccess)
		return "m2m-token", nil
	}
	if c := r.do(http.MethodPost, "/mcp/team/srv", jwt, nil, "{}").StatusCode; c != 403 {
		t.Errorf("verdict before dispatch: %d, want 403", c)
	}
	if r.gwHits.Load() != 0 {
		t.Error("gateway reached")
	}
}

// Guard: redirects are not followed and Location never reaches the sandbox.
func TestDoesNotFollowRedirects(t *testing.T) {
	r := newRig(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(http.StatusFound)
	}, 0, 0)
	resp := r.do(http.MethodPost, "/mcp/team/srv", jwt, nil, "{}")
	if resp.StatusCode != 302 || resp.Header.Get("Location") != "" || r.gwHits.Load() != 1 {
		t.Errorf("status %d location %q hits %d", resp.StatusCode, resp.Header.Get("Location"), r.gwHits.Load())
	}
}

// Guard: response allowlist (R6'). Retry-After and the metav1.Status body pass unchanged; cookies and auth challenges do not.
func TestPassesGatewayStatusThrough(t *testing.T) {
	const status = `{"kind":"Status","apiVersion":"v1","status":"Failure","code":503,"reason":"ServiceUnavailable"}`
	r := newRig(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.Header().Set("Set-Cookie", "s=1")
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, status)
	}, 0, 0)
	resp := r.do(http.MethodPost, "/mcp/team/srv", jwt, nil, "{}")
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "7" || string(b) != status {
		t.Errorf("status %d retry %q body %q", resp.StatusCode, resp.Header.Get("Retry-After"), b)
	}
	if resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("WWW-Authenticate") != "" {
		t.Error("cookie or challenge passed")
	}
}

// sse streams events every tick until the request ends, flushing each one.
func sse(tick time.Duration, size, max int) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		ev := "data: " + strings.Repeat("x", size) + "\n\n"
		for i := 0; max == 0 || i < max; i++ {
			if _, err := io.WriteString(w, ev); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-req.Context().Done():
				return
			case <-time.After(tick):
			}
		}
	}
}

// Guards: the body read deadline is cleared, and the write deadline is the call's, so a stream outlives the
// server's ReadTimeout and WriteTimeout. Removing either SetReadDeadline(time.Time{}) or the per-call write
// deadline cuts the stream.
func TestStreamOutlivesServerTimeouts(t *testing.T) {
	old := bodyReadTimeout
	bodyReadTimeout = 200 * time.Millisecond
	t.Cleanup(func() { bodyReadTimeout = old })
	r := newRig(t, sse(100*time.Millisecond, 10, 10), 300*time.Millisecond, 300*time.Millisecond)
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		body := ""
		if m == http.MethodPost {
			body = "{}"
		}
		resp := r.do(m, "/mcp/team/srv", jwt, nil, body)
		n := 0
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "data: ") {
				n++
			}
		}
		if n != 10 {
			t.Errorf("%s: %d events, want 10", m, n)
		}
	}
}

// Guard: the call deadline is at most the actor JWT's exp (R2). Dropping the exp clamp lets the stream run on.
func TestTokenExpiryEndsStream(t *testing.T) {
	r := newRig(t, sse(50*time.Millisecond, 10, 0), 0, 0)
	start := time.Now()
	resp := r.do(http.MethodGet, "/mcp/team/srv", "short-lived", nil, "")
	done := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, resp.Body); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream outlived the token")
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("ended after %s", time.Since(start))
	}
}

// Guard: lease end mid-stream closes the call even when the client stopped reading (R2, R4'). Removing the past
// write deadline in watch leaves the handler blocked in Write.
func TestLeaseEndStopsStalledStream(t *testing.T) {
	r := newRig(t, sse(0, 32<<10, 0), 0, 0)
	conn, err := net.Dial("tcp", r.proxy.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = fmt.Fprintf(conn, "GET /mcp/team/srv HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n\r\n", jwt)
	time.Sleep(500 * time.Millisecond) // buffers fill; the handler blocks in Write
	r.authz.revoke()
	select {
	case <-r.served:
	case <-time.After(5 * time.Second):
		t.Fatal("handler still running after the lease ended")
	}
}

// Guard: a failed revalidation ends the stream (R2'). Treating an outage as "keep going" fails this.
func TestRevalidationFailureEndsStream(t *testing.T) {
	old := revalidateEvery
	revalidateEvery = 100 * time.Millisecond
	t.Cleanup(func() { revalidateEvery = old })
	r := newRig(t, sse(20*time.Millisecond, 10, 0), 0, 0)
	resp := r.do(http.MethodGet, "/mcp/team/srv", jwt, nil, "")
	r.authz.revalErr.Store(errors.New("fleet-control down"))
	done := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, resp.Body); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream kept running after a failed revalidation")
	}
}

// Guard: no token or bearer in the log on 401, 502 and 503 paths; one metadata line per call.
func TestLogsNoTokens(t *testing.T) {
	r := newRig(t, ok, 0, 0)
	r.token = func(context.Context) (string, error) { return "m2m-MARKER", nil }
	_ = r.do(http.MethodPost, "/mcp/team/srv", "bad-MARKER", nil, "{}") // 401
	_ = r.do(http.MethodPost, "/mcp/team/srv", "down", nil, "{}")       // 503
	r.gw.Close()
	if c := r.do(http.MethodPost, "/mcp/team/srv", jwt, nil, "{}").StatusCode; c != 502 {
		t.Errorf("gateway down: %d, want 502", c)
	}
	r.token = func(context.Context) (string, error) { return "", errors.New("texas MARKER") }
	if c := r.do(http.MethodPost, "/mcp/team/srv", jwt, nil, "{}").StatusCode; c != 503 {
		t.Errorf("texas down: %d, want 503", c)
	}
	r.verbose.Lock()
	defer r.verbose.Unlock()
	logs := r.log.String()
	if strings.Contains(logs, "MARKER") || strings.Contains(logs, jwt) {
		t.Errorf("token in log: %s", logs)
	}
	if strings.Count(logs, `"msg":"mcp call"`) != 4 || !strings.Contains(logs, `"status":502`) || !strings.Contains(logs, `"lease":"0b0c0d0e-0000-4000-8000-00000000000f"`) {
		t.Errorf("audit lines: %s", logs)
	}
}

// Guard: a rejected request logs no route, and nothing it sent breaks the JSON line.
func TestRejectedRouteNotLogged(t *testing.T) {
	r := newRig(t, ok, 0, 0)
	for _, p := range []string{"/mcp/te%0Aam/srv", "/mcp/Team/srv%0D%0Ainjected", "/mcp/te%61m/srv"} {
		_ = r.do(http.MethodPost, p, jwt, nil, "{}")
	}
	r.verbose.Lock()
	defer r.verbose.Unlock()
	logs := r.log.String()
	if strings.Count(logs, "\n") != 3 || strings.Count(logs, `"route":""`) != 3 || strings.Contains(logs, "injected") || strings.Contains(logs, "srv") {
		t.Errorf("logs: %s", logs)
	}
}

func TestValidateGatewayURL(t *testing.T) {
	for u, good := range map[string]bool{"https://gw.example": true, "https://gw.example/": true, "http://gw": false, "http://fleet-gateway": true, "http://fleet-gateway/": true,
		"http://fleet-gateway:8080": false, "http://fleet-gateway.evil": false, "http://fleet-gateway/x": false, "https://gw/x": false,
		"https://gw?x": false, "https://gw.example#": false, "https://:443": false, "https://gw#f": false, "https://u@gw": false, "": false, "https:gw": false} {
		if (ValidateGatewayURL(u) == nil) != good {
			t.Errorf("%q: good=%v", u, !good)
		}
	}
}

func fastRevalidate(t *testing.T) {
	old := revalidateEvery
	revalidateEvery = 100 * time.Millisecond
	t.Cleanup(func() { revalidateEvery = old })
}

// readsToEnd reads the body in the background and reports how it ended, or fails after 5 s.
func readsToEnd(t *testing.T, resp *http.Response) (string, error) {
	t.Helper()
	type out struct {
		b   []byte
		err error
	}
	c := make(chan out, 1)
	go func() { b, err := io.ReadAll(resp.Body); c <- out{b, err} }()
	select {
	case o := <-c:
		return string(o.b), o.err
	case <-time.After(5 * time.Second):
		t.Fatal("stream still open")
		return "", nil
	}
}

// Guard: the stream ends when no revalidation has succeeded within one interval plus a tick, even while one is
// still pending (MUST 1). Dropping the staleness check keeps the stream open.
func TestPendingRevalidationEndsStream(t *testing.T) {
	fastRevalidate(t)
	r := newRig(t, sse(20*time.Millisecond, 10, 0), 0, 0)
	resp := r.do(http.MethodGet, "/mcp/team/srv", jwt, nil, "")
	r.authz.hang.Store(true)
	_, _ = readsToEnd(t, resp)
}

// Guard: an upstream read error is not a clean end (MUST 2). The client gets a cut response and the log says
// interrupted. Treating the error as EOF ends the response cleanly and fails this.
func TestUpstreamErrorAbortsResponse(t *testing.T) {
	r := newRig(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, "partial")
		w.(http.Flusher).Flush()
		conn, _, _ := http.NewResponseController(w).Hijack()
		_ = conn.Close()
	}, 0, 0)
	resp := r.do(http.MethodPost, "/mcp/team/srv", jwt, nil, "{}")
	if _, err := readsToEnd(t, resp); err == nil {
		t.Error("response ended cleanly after an upstream error")
	}
	<-r.served
	r.verbose.Lock()
	defer r.verbose.Unlock()
	if !strings.Contains(r.log.String(), `"interrupted":true`) || strings.Contains(r.log.String(), "partial") {
		t.Errorf("log: %s", r.log.String())
	}
}

// Guard: SSE headers are flushed before the first upstream read (MUST 2). Without the flush the client waits
// for the first event.
func TestSSEHeadersFlushedFirst(t *testing.T) {
	release := make(chan struct{})
	r := newRig(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-req.Context().Done():
		}
	}, 0, 0)
	t.Cleanup(func() { close(release) }) // registered after newRig, so it runs before the servers close
	got := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, r.proxy.URL+"/mcp/team/srv", nil)
		req.Header.Set("Authorization", "Bearer "+jwt)
		if resp, err := http.DefaultTransport.RoundTrip(req); err == nil {
			got <- resp.StatusCode
			_ = resp.Body.Close()
		}
	}()
	select {
	case c := <-got:
		if c != 200 {
			t.Errorf("status %d", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("headers not flushed before the first event")
	}
}

// Guard: one SSE event is capped across reads (MUST 3); events split over many reads still pass.
func TestSSEEventCap(t *testing.T) {
	old := maxEventBytes
	maxEventBytes = 100
	t.Cleanup(func() { maxEventBytes = old })
	pieces := func(chunks ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(200)
			for _, c := range chunks {
				_, _ = io.WriteString(w, c)
				w.(http.Flusher).Flush()
				time.Sleep(5 * time.Millisecond)
			}
		}
	}
	ok80 := "data: " + strings.Repeat("y", 74)
	var valid []string
	for range 10 {
		valid = append(valid, ok80[:30], ok80[30:], "\r\n", "\r\n")
	}
	r := newRig(t, pieces(valid...), 0, 0)
	body, err := readsToEnd(t, r.do(http.MethodGet, "/mcp/team/srv", jwt, nil, ""))
	if err != nil || strings.Count(body, "data: ") != 10 {
		t.Errorf("valid events: %d, err %v", strings.Count(body, "data: "), err)
	}
	// 40 one-character lines: 40 visible bytes, 120 with their CRLFs, over the cap of 100.
	r = newRig(t, pieces(strings.Repeat("a\r\n", 40), "\r\n", "data: after\n\n"), 0, 0)
	if body, err := readsToEnd(t, r.do(http.MethodGet, "/mcp/team/srv", jwt, nil, "")); err == nil || strings.Contains(body, "after") {
		t.Errorf("event over the cap by its line endings passed: err %v", err)
	}
	big := "data: " + strings.Repeat("z", 150)
	r = newRig(t, pieces(big[:60], big[60:120], big[120:], "\n\n", "data: after\n\n"), 0, 0)
	if body, err := readsToEnd(t, r.do(http.MethodGet, "/mcp/team/srv", jwt, nil, "")); err == nil || strings.Contains(body, "after") {
		t.Errorf("oversized event passed: err %v", err)
	}
}

// Guard: the 17th concurrent call gets a metav1.Status 503 with Retry-After and is audited (SHOULD 4).
func TestOverloadRefused(t *testing.T) {
	if MaxInFlight != 16 || maxEventBytes != 10<<20 {
		t.Fatalf("caps changed: %d in flight, %d event bytes; the contract says 16 and 10 MiB", MaxInFlight, maxEventBytes)
	}
	release := make(chan struct{})
	r := newRig(t, func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	}, 0, 0)
	for range MaxInFlight {
		go func() {
			req, _ := http.NewRequest(http.MethodPost, r.proxy.URL+"/mcp/team/srv", strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+jwt)
			if resp, err := http.DefaultTransport.RoundTrip(req); err == nil {
				_ = resp.Body.Close()
			}
		}()
	}
	for wait := time.Now().Add(5 * time.Second); r.gwHits.Load() < MaxInFlight; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(wait) {
			close(release)
			t.Fatalf("only %d calls reached the gateway", r.gwHits.Load())
		}
	}
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, r.proxy.URL+"/mcp/team/srv", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+jwt)
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "5" || !strings.Contains(string(b), `"kind":"Status"`) {
		t.Errorf("17th: %d %q %s", resp.StatusCode, resp.Header.Get("Retry-After"), b)
	}
	<-r.served
	r.verbose.Lock()
	defer r.verbose.Unlock()
	if !strings.Contains(r.log.String(), `"status":503`) {
		t.Errorf("refusal not audited: %s", r.log.String())
	}
}

type countRT struct {
	inner http.RoundTripper
	n     *atomic.Int32
}

func (c countRT) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return c.inner.RoundTrip(r)
}

func countingClient(c *http.Client, n *atomic.Int32) *http.Client {
	c.Transport = countRT{c.Transport, n}
	return c
}

// noWatcher takes the lease watcher out of play, so only the guards before Client.Do stand in the way.
func noWatcher(t *testing.T) {
	old := watchLease
	watchLease = func(context.Context, context.CancelFunc, vertexproxy.Authz, vertexproxy.Grant, time.Time, *http.ResponseController, *atomic.Bool) func() {
		return func() {}
	}
	t.Cleanup(func() { watchLease = old })
}

// Guard: a pre-send check that succeeds after its deadline sends nothing upstream (503). The watcher is off, so
// removing the late-success check lets the request reach the client's RoundTripper.
func TestLatePreSendSuccessSendsNothing(t *testing.T) {
	fastRevalidate(t)
	noWatcher(t)
	r := newRig(t, ok, 0, 0)
	r.authz.slow.Store(int64(150 * time.Millisecond))
	if c := r.do(http.MethodPost, "/mcp/team/srv", jwt, nil, "{}").StatusCode; c != 503 {
		t.Errorf("status %d, want 503", c)
	}
	if n := r.rtCalls.Load(); n != 0 {
		t.Errorf("%d requests sent after a late check", n)
	}
}

// Guard: a pre-send check that hangs is ended by its deadline: 503 within the interval, nothing sent. Removing the
// deadline leaves the call waiting on the request's own deadline.
func TestHangingPreSendCheckEnds(t *testing.T) {
	fastRevalidate(t)
	noWatcher(t)
	r := newRig(t, ok, 0, 0)
	r.authz.hang.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, r.proxy.URL+"/mcp/team/srv", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+jwt)
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatalf("no answer within 2 s: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "5" {
		t.Errorf("status %d, retry %q; want 503 with Retry-After", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	if n := r.rtCalls.Load(); n != 0 {
		t.Errorf("%d requests sent", n)
	}
}

// scriptedAuthz answers Revalidate after delay(), with err.
type scriptedAuthz struct {
	fakeAuthz
	delay func() time.Duration
}

func (a *scriptedAuthz) Revalidate(ctx context.Context, _ vertexproxy.Grant) error {
	select {
	case <-time.After(a.delay()):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// runWatch starts watch on a live lease with scaled timings and returns when ctx was cancelled (zero: not within d).
// It runs on synctest's fake clock: on the real one a wake-up 10 ms late on a busy machine is a missed deadline.
func runWatch(t *testing.T, delay func() time.Duration, d time.Duration) (cancelled time.Duration) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		fastRevalidate(t)
		a := &scriptedAuthz{delay: delay}
		gr, _ := a.Authorize(context.Background(), vertexproxy.Actor{}, "")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var streaming atomic.Bool
		start := time.Now()
		stop := watch(ctx, cancel, a, gr, start, nil, &streaming)
		defer stop()
		select {
		case <-ctx.Done():
			cancelled = time.Since(start)
		case <-time.After(d):
		}
	})
	return cancelled
}

// Guard: healthy revalidations answering in 35-40 ms (lookups every 50 ms) never cancel. A schedule that counts from the
// previous answer, not from a fixed start, drifts past the 100 ms window and fails this.
func TestWatchJitteredHealthyKeepsStream(t *testing.T) {
	var n atomic.Int32
	c := runWatch(t, func() time.Duration { return time.Duration(35+5*(n.Add(1)%2)) * time.Millisecond }, 1500*time.Millisecond)
	if c != 0 {
		t.Errorf("cancelled after %s", c)
	}
}

// Guard: the freshness deadline is enforced on time. A lookup that never answers cancels at exactly 100 ms
// (one interval); polling or a missing timer misses it.
func TestWatchDeadlineTight(t *testing.T) {
	c := runWatch(t, func() time.Duration { return time.Hour }, 2*time.Second)
	if c != 100*time.Millisecond {
		t.Errorf("cancelled after %s, want 100 ms", c)
	}
}

// Guard: a success that arrives after the deadline cancels; it does not refresh a stale call.
func TestWatchLateSuccessCancels(t *testing.T) {
	c := runWatch(t, func() time.Duration { return 30 * time.Millisecond }, time.Second)
	if c != 0 {
		t.Fatalf("on-time answers cancelled after %s", c)
	}
	c = runWatch(t, func() time.Duration { return 70 * time.Millisecond }, time.Second)
	if c != 100*time.Millisecond {
		t.Errorf("late answer: cancelled after %s, want 100 ms", c)
	}
}
