package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fake serves both the GitHub token endpoint (host token.test) and fleet-ci
// (any other host) over real TLS, so httptrace and timeouts behave as in a run.
type fake struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	tokens   []string // audience per token request
	posts    []*http.Request
	bodies   [][]byte
	jtis     []string
	issued   map[string]string // token -> jti
	fleet    func(n int, w http.ResponseWriter, r *http.Request)
	dialFail atomic.Int32 // fail this many dials to the fleet host
	masked   []string
	slept    []time.Duration
	sha      string
	wfSHA    string // job_workflow_sha; defaults to builtFrom
	wfRef    string // job_workflow_ref; defaults to the allowed workflow at v1
	tokRedir bool
}

func newFake(t *testing.T, fleet func(n int, w http.ResponseWriter, r *http.Request)) *fake {
	f := &fake{t: t, fleet: fleet, issued: map[string]string{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	if r.Host == "token.test" {
		if f.tokRedir {
			f.mu.Lock()
			f.tokens = append(f.tokens, "redirect")
			f.mu.Unlock()
			http.Redirect(w, r, "https://token.test/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		f.mu.Lock()
		n := len(f.tokens)
		f.tokens = append(f.tokens, r.URL.Query().Get("audience"))
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "bearer req-token" {
			w.WriteHeader(401)
			return
		}
		jti := fmt.Sprintf("jti-%d", n)
		wfSHA, wfRef := builtFrom, workflowRefPrefix+"refs/tags/v1"
		if f.wfSHA != "" {
			wfSHA = f.wfSHA
		}
		if f.wfRef != "" {
			wfRef = f.wfRef
		}
		tok := jwt(map[string]any{"repository_id": "42", "sha": f.sha, "jti": jti, "job_workflow_sha": wfSHA, "job_workflow_ref": wfRef})
		f.mu.Lock()
		f.issued[tok] = jti
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"value": tok})
		return
	}
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	n := len(f.posts)
	f.posts = append(f.posts, r)
	f.bodies = append(f.bodies, b)
	f.jtis = append(f.jtis, f.issued[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")])
	f.mu.Unlock()
	f.fleet(n, w, r)
}

func jwt(claims map[string]any) string {
	b, _ := json.Marshal(claims)
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc(b) + ".sig"
}

func (f *fake) deps() deps {
	addr := f.srv.Listener.Addr().String()
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- test server
		DialContext: func(ctx context.Context, network, a string) (net.Conn, error) {
			if !strings.HasPrefix(a, "token.test") && f.dialFail.Add(-1) >= 0 {
				return nil, fmt.Errorf("connection refused")
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
		DisableKeepAlives: true,
	}
	return deps{
		http:    newHTTPClient(tr),
		timeout: 2 * time.Second,
		sleep:   func(d time.Duration) { f.mu.Lock(); f.slept = append(f.slept, d); f.mu.Unlock() },
		now:     func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) },
		mask:    func(s string) { f.mu.Lock(); f.masked = append(f.masked, s); f.mu.Unlock() },
	}
}

type runOut struct {
	code    int
	summary string
	log     string
}

// runWith runs the binary logic with a workspace and environment overrides.
func (f *fake) run(t *testing.T, ws string, env map[string]string) runOut {
	t.Helper()
	sum := filepath.Join(t.TempDir(), "summary.md")
	if out, err := testGit(ws, "rev-parse", "HEAD"); err == nil {
		f.sha = strings.TrimSpace(out)
	}
	base := map[string]string{
		"FLEET_CLUSTER":                  "dev-gcp",
		"ACTIONS_ID_TOKEN_REQUEST_URL":   "https://token.test/token?api-version=2.0",
		"ACTIONS_ID_TOKEN_REQUEST_TOKEN": "req-token",
		"GITHUB_WORKSPACE":               ws,
		"GITHUB_STEP_SUMMARY":            sum,
		"GITHUB_EVENT_NAME":              "push",
		"GITHUB_SHA":                     f.sha,
	}
	for k, v := range env {
		base[k] = v
	}
	if v, ok := env["TOKEN_SHA"]; ok {
		f.sha = v
	}
	var log strings.Builder
	code := run(context.Background(), func(k string) string { return base[k] }, f.deps(), &log)
	b, _ := os.ReadFile(sum)
	return runOut{code: code, summary: string(b), log: log.String()}
}

// workspace writes files under .nais/fleet, runs setup, commits everything
// and returns the root.
func workspace(t *testing.T, files map[string]string, setup ...func(root string)) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, ".nais", "fleet")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range setup {
		s(root)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := testGit(root, args...); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return root
}

func testGit(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + root}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func obj(kind, ns, name string) string {
	return fmt.Sprintf("apiVersion: fleet.nav.no/v1alpha1\nkind: %s\nmetadata:\n  namespace: %s\n  name: %s\nspec:\n  x: 1\n", kind, ns, name)
}

// reply writes a fixed answer.
func reply(code int, body string, hdr ...string) func(int, http.ResponseWriter, *http.Request) {
	return func(_ int, w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(hdr); i += 2 {
			w.Header().Set(hdr[i], hdr[i+1])
		}
		w.Header().Set("X-Request-Id", "req-1")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func results(items ...string) string {
	return `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"results":[` + strings.Join(items, ",") + `]}}`
}

func res(kind, ns, name, result string, gen int) string {
	return fmt.Sprintf(`{"kind":%q,"namespace":%q,"name":%q,"result":%q,"generation":%d,"contentHash":"v1:sha256:aa"}`, kind, ns, name, result, gen)
}

func statusBody(code int, reason string) string {
	return fmt.Sprintf(`{"apiVersion":"v1","kind":"Status","status":"Failure","code":%d,"reason":%q,"message":"server prose"}`, code, reason)
}

func noFleet(t *testing.T) func(int, http.ResponseWriter, *http.Request) {
	return func(int, http.ResponseWriter, *http.Request) { t.Error("unexpected POST") }
}

func mustContain(t *testing.T, s, want string) {
	t.Helper()
	if !strings.Contains(s, want) {
		t.Errorf("missing %q in:\n%s", want, s)
	}
}

func mustNotContain(t *testing.T, s, bad string) {
	t.Helper()
	if strings.Contains(s, bad) {
		t.Errorf("found %q in:\n%s", bad, s)
	}
}

func init() { builtFrom = strings.Repeat("c", 40) }
