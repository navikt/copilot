package checkout

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const sentinel = "tok-SENTINEL-4f2a"

type fakeTokens struct {
	revoked   int
	revokeErr error
}

func (f *fakeTokens) Token(context.Context, string) (string, func(context.Context) error, error) {
	return sentinel, func(context.Context) error { f.revoked++; return f.revokeErr }, nil
}

func needTools(t *testing.T) {
	t.Helper()
	for _, b := range []string{"git", "gitleaks"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Fatalf("%s not on PATH: checkout tests need it (mise installs gitleaks)", b)
		}
	}
}

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", append([]string{"-c", "protocol.file.allow=always", "-c", "commit.gpgsign=false",
		"-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.hooksPath=/dev/null"}, args...)...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1") // no global excludes hiding fixtures
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// makeRepo builds base/org/repo.git with a malicious tree and returns base.
func makeRepo(t *testing.T, extra func(work string)) string {
	t.Helper()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	must(t, os.MkdirAll(work, 0o755))
	run(t, work, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(work, "README"), []byte("hi\n"), 0o644))
	must(t, os.Symlink("/etc/passwd", filepath.Join(work, "escape")))
	must(t, os.WriteFile(filepath.Join(work, ".gitattributes"), []byte("* filter=evil\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(work, ".gitmodules"),
		[]byte("[submodule \"s\"]\n\tpath = s\n\turl = "+filepath.Join(base, "sub")+"\n"), 0o644))
	// Repo-supplied gitleaks config that would allow everything.
	must(t, os.WriteFile(filepath.Join(work, ".gitleaks.toml"), []byte("[allowlist]\npaths = ['''.*''']\n"), 0o644))
	if extra != nil {
		extra(work)
	}
	run(t, work, "add", "-A")
	run(t, work, "commit", "-q", "-m", "init")
	must(t, os.MkdirAll(filepath.Join(base, "org"), 0o755))
	run(t, base, "clone", "-q", "--bare", work, filepath.Join(base, "org", "repo.git"))
	return base
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func opts(t *testing.T, base string) Options {
	return Options{Repo: "org/repo", Ref: "main", Dir: t.TempDir(), baseURL: "file://" + base + "/", protocols: "file"}
}

func TestFetchCleanRepo(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	o := opts(t, base)
	ft := &fakeTokens{}
	res, err := Fetch(context.Background(), o, ft)
	if err != nil {
		t.Fatal(err)
	}
	if res.Base["escape"] != "120000" {
		t.Errorf("Base = %v, want the escape symlink", res.Base)
	}
	if ft.revoked != 1 {
		t.Errorf("revoke called %d times, want 1", ft.revoked)
	}
	if len(res.Commit) != 40 {
		t.Errorf("commit %q", res.Commit)
	}
	// The token must not land on disk: not in config, the bundle or anywhere in Dir.
	must(t, filepath.WalkDir(o.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			t.Errorf("symlink materialised: %s", p)
		}
		if d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			if bytes.Contains(b, []byte(sentinel)) || bytes.Contains(b, []byte("dG9rLVNFTlRJTkVM")) {
				t.Errorf("token found in %s", p)
			}
		}
		return nil
	}))
	if _, err := os.Stat(filepath.Join(filepath.Dir(res.Bundle), "repo.git", "modules")); err == nil {
		t.Error("submodule fetched")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(res.Bundle), "repo.git", "escape")); err == nil {
		t.Error("work tree checked out")
	}
	// The bundle holds one ref, clones on its own and carries the scanned tree.
	out, err := exec.Command("git", "bundle", "list-heads", res.Bundle).Output()
	must(t, err)
	if f := strings.Fields(string(out)); len(f) != 2 || f[1] != "refs/heads/main" {
		t.Errorf("bundle heads %q", out)
	}
	dst := filepath.Join(t.TempDir(), "c")
	run(t, base, "clone", "-q", "--bare", res.Bundle, dst)
	run(t, dst, "fsck", "--strict")
	tree := func(gitDir, rev string) string {
		o, err := exec.Command("git", "--git-dir="+gitDir, "rev-parse", rev+"^{tree}").Output()
		must(t, err)
		return string(o)
	}
	if tree(dst, "main") != tree(filepath.Join(base, "org", "repo.git"), res.Commit) {
		t.Error("bundle tree differs from the scanned commit")
	}
}

// A shallow clone of a long history must still give a bundle that clones.
func TestFetchShallowBundleClones(t *testing.T) {
	needTools(t)
	base := makeRepo(t, func(work string) {
		for i := range 3 {
			must(t, os.WriteFile(filepath.Join(work, "n"), []byte{byte('0' + i)}, 0o644))
			run(t, work, "add", "-A")
			run(t, work, "commit", "-q", "-m", "c")
		}
		must(t, os.WriteFile(filepath.Join(work, "last"), []byte("x"), 0o644))
	})
	o := opts(t, base)
	o.Depth = 1
	res, err := Fetch(context.Background(), o, &fakeTokens{})
	must(t, err)
	run(t, base, "clone", "-q", res.Bundle, filepath.Join(t.TempDir(), "c"))
}

// One NUL byte makes git call a file binary; the secret must still be found.
func TestFetchSecretInBinaryFile(t *testing.T) {
	needTools(t)
	fake := "ghp_" + "R7wq2LmX9kTzB4vN8cYp" + "3sHd6JfA1gUe5iOo"
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, "blob.dat"), []byte("\x00token = \""+fake+"\"\n"), 0o644))
	})
	var sf *SecretFoundError
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.As(err, &sf) {
		t.Fatalf("err = %v, want secret_found", err)
	}
}

// An inline gitleaks:allow in repository content must not hide a finding.
func TestFetchIgnoresInlineAllow(t *testing.T) {
	needTools(t)
	fake := "ghp_" + "R7wq2LmX9kTzB4vN8cYp" + "3sHd6JfA1gUe5iOo"
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, "a.txt"), []byte("token = \""+fake+"\" # gitleaks"+":allow\n"), 0o644))
	})
	var sf *SecretFoundError
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.As(err, &sf) {
		t.Fatalf("err = %v, want secret_found", err)
	}
}

func TestFetchSecretInHistory(t *testing.T) {
	needTools(t)
	// Built at runtime so this repo's own gitleaks run does not flag the source.
	fake := "ghp_" + "R7wq2LmX9kTzB4vN8cYp" + "3sHd6JfA1gUe5iOo"
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, "cfg.txt"), []byte("token = \""+fake+"\"\n"), 0o644))
		run(t, work, "add", "-A")
		run(t, work, "commit", "-q", "-m", "oops")
		must(t, os.Remove(filepath.Join(work, "cfg.txt"))) // gone from the tree, still in history
	})
	o := opts(t, base)
	_, err := Fetch(context.Background(), o, &fakeTokens{})
	var sf *SecretFoundError
	if !errors.As(err, &sf) || sf.Count < 1 || sf.Reason() != "secret_found" {
		t.Fatalf("err = %v, want secret_found", err)
	}
	if strings.Contains(err.Error(), fake) {
		t.Error("secret value in error")
	}
	if m, _ := filepath.Glob(filepath.Join(o.Dir, "*", "repo.bundle")); len(m) > 0 {
		t.Error("bundle written despite finding")
	}
}

func TestFetchSizeCap(t *testing.T) {
	needTools(t)
	base := makeRepo(t, func(work string) {
		big := make([]byte, 4<<20)
		_, _ = rand.Read(big) // incompressible
		must(t, os.WriteFile(filepath.Join(work, "big.bin"), big, 0o644))
	})
	o := opts(t, base)
	o.MaxBytes = 1 << 20
	if _, err := Fetch(context.Background(), o, &fakeTokens{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

// A hook or config planted in the inherited environment must not run.
func TestFetchIgnoresInheritedEnv(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	tmpl := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	must(t, os.MkdirAll(filepath.Join(tmpl, "hooks"), 0o755))
	must(t, os.WriteFile(filepath.Join(tmpl, "hooks", "reference-transaction"),
		[]byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755))
	t.Setenv("GIT_TEMPLATE_DIR", tmpl)
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("hook ran")
	}
}

func TestFetchProtocolRestricted(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	o := opts(t, base)
	o.protocols = "" // default https only; the file:// URL must be refused
	if _, err := Fetch(context.Background(), o, &fakeTokens{}); err == nil {
		t.Fatal("file:// clone allowed")
	}
}

func TestFetchRejectsInput(t *testing.T) {
	for _, c := range []struct{ repo, ref string }{
		{"org/repo", "--upload-pack=touch x"},
		{"--upload-pack=x/y", "main"},
		{"org/../etc", "main"},
		{"org/repo/extra", "main"},
		{"org/repo", "a..b"},
		{"org/repo", "-main"},
		{"org/repo", "HEAD"},
		{"org/repo", "FETCH_HEAD"},
		{"org/repo", "refs/heads/main"},
	} {
		_, err := Fetch(context.Background(), Options{Repo: c.repo, Ref: c.ref, Dir: t.TempDir()}, &fakeTokens{})
		if !errors.Is(err, ErrInput) {
			t.Errorf("%q %q: err = %v", c.repo, c.ref, err)
		}
	}
}

// The token goes over HTTP as a header to the clone only, and a trace
// variable inherited from the parent must not dump it.
func TestFetchHTTPHeaderAndNoTrace(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	execPath, err := exec.Command("git", "--exec-path").Output()
	must(t, err)
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+sentinel))
	var auth atomic.Int32
	backend := &cgi.Handler{
		Path: filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + base, "GIT_HTTP_EXPORT_ALL=1"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		auth.Add(1)
		backend.ServeHTTP(w, r)
	}))
	defer srv.Close()
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE_CURL", trace)
	t.Setenv("GIT_TRACE_REDACT", "0")
	o := opts(t, base)
	o.baseURL, o.protocols = srv.URL+"/", "http"
	if _, err := Fetch(context.Background(), o, &fakeTokens{}); err != nil {
		t.Fatal(err)
	}
	if auth.Load() == 0 {
		t.Error("server never saw the token header")
	}
	if b, err := os.ReadFile(trace); err == nil {
		t.Errorf("inherited GIT_TRACE_CURL wrote %d bytes", len(b))
	}
}

func TestFetchRevokeFailureSurfaced(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	res, err := Fetch(context.Background(), opts(t, base), &fakeTokens{revokeErr: errors.New("bad " + sentinel)})
	must(t, err)
	if !errors.Is(res.RevokeErr, ErrRevoke) || strings.Contains(res.RevokeErr.Error(), sentinel) {
		t.Fatalf("RevokeErr = %v", res.RevokeErr)
	}
}

// gitleaks skips big files and the default config skips paths like *.png;
// neither may let a secret through.
func TestFetchSecretInAllowlistedPath(t *testing.T) {
	needTools(t)
	fake := "ghp_" + "R7wq2LmX9kTzB4vN8cYp" + "3sHd6JfA1gUe5iOo"
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, "logo.png"), []byte("token = \""+fake+"\"\n"), 0o644))
	})
	var sf *SecretFoundError
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.As(err, &sf) {
		t.Fatalf("err = %v, want secret_found", err)
	}
	base = makeRepo(t, func(work string) {
		d := filepath.Join(work, "@octokit", "auth-token") // node_modules may be in the developer's global gitignore
		must(t, os.MkdirAll(d, 0o755))
		must(t, os.WriteFile(filepath.Join(d, "README.md"), []byte(fake+"\n"), 0o644)) // only github-pat matches
	})
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.As(err, &sf) {
		t.Fatalf("rule path allowlist: err = %v, want secret_found", err)
	}
	// A failed revoke is reported next to the finding, not lost.
	_, err := Fetch(context.Background(), opts(t, base), &fakeTokens{revokeErr: errors.New("x")})
	if !errors.As(err, &sf) || !errors.Is(err, ErrRevoke) {
		t.Fatalf("err = %v, want secret_found and ErrRevoke", err)
	}
}

func TestFetchRefusesBlobGitleaksWouldSkip(t *testing.T) {
	needTools(t)
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, "zeros"), make([]byte, maxBlob+1), 0o644)) // compresses to almost nothing
	})
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

// gitServer serves base over smart HTTP and only with the right token header.
func gitServer(t *testing.T, base string) string {
	t.Helper()
	execPath, err := exec.Command("git", "--exec-path").Output()
	must(t, err)
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+sentinel))
	backend := &cgi.Handler{
		Path: filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + base, "GIT_HTTP_EXPORT_ALL=1"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/"
}

// recorder writes a wrapper for real that logs argv and env, then execs it.
func recorder(t *testing.T, path, real, logDir, tag string, extra string) {
	t.Helper()
	script := "#!/bin/sh\nf=$(mktemp " + logDir + "/" + tag + ".XXXXXX)\n" +
		"for a in \"$@\"; do printf 'ARG %s\\n' \"$a\"; done > \"$f\"\nenv | sed 's/^/ENV /' >> \"$f\"\nexec " + real + extra + " \"$@\"\n"
	must(t, os.WriteFile(path, []byte(script), 0o755))
}

// Over HTTP, the token may appear only as the clone's header config, which
// git and its HTTP helper carry in env; never in argv, in gitleaks or on disk.
func TestFetchTokenOnlyInCloneHeaderEnv(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	realGit, err := exec.LookPath("git")
	must(t, err)
	realLeaks, err := exec.LookPath("gitleaks")
	must(t, err)
	out, err := exec.Command("git", "--exec-path").Output()
	must(t, err)
	realExec := strings.TrimSpace(string(out))
	bin, logDir, execDir := t.TempDir(), t.TempDir(), t.TempDir()
	// A copy of git's exec path with git-remote-http swapped for a recorder.
	ents, err := os.ReadDir(realExec)
	must(t, err)
	for _, e := range ents {
		if e.Name() != "git-remote-http" {
			must(t, os.Symlink(filepath.Join(realExec, e.Name()), filepath.Join(execDir, e.Name())))
		}
	}
	recorder(t, filepath.Join(execDir, "git-remote-http"), filepath.Join(realExec, "git-remote-http"), logDir, "helper", "")
	recorder(t, filepath.Join(bin, "git"), realGit, logDir, "git", " --exec-path="+execDir)
	recorder(t, filepath.Join(bin, "gitleaks"), realLeaks, logDir, "leaks", "")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	o := opts(t, base)
	o.baseURL, o.protocols, o.gitleaks = gitServer(t, base), "http", filepath.Join(bin, "gitleaks")
	if _, err := Fetch(context.Background(), o, &fakeTokens{}); err != nil {
		t.Fatal(err)
	}
	enc := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + sentinel))
	leaks := func(b []byte) bool { return bytes.Contains(b, []byte(sentinel)) || bytes.Contains(b, []byte(enc)) }
	seen := map[string]int{}
	calls, _ := filepath.Glob(filepath.Join(logDir, "*"))
	for _, c := range calls {
		tag := strings.SplitN(filepath.Base(c), ".", 2)[0]
		seen[tag]++
		b, _ := os.ReadFile(c)
		isClone := tag == "helper" || strings.Contains(string(b), "ARG clone\n")
		for line := range strings.Lines(string(b)) {
			if !leaks([]byte(line)) {
				continue
			}
			if tag == "leaks" || !isClone || !strings.HasPrefix(line, "ENV GIT_CONFIG_VALUE_") ||
				!strings.Contains(line, "=Authorization: Basic "+enc) {
				t.Errorf("%s: token outside the clone header env: %.50q", tag, line)
			}
		}
	}
	if seen["git"] < 3 || seen["helper"] < 1 || seen["leaks"] != 2 {
		t.Errorf("calls seen %v, want git, helper and gitleaks", seen)
	}
	must(t, filepath.WalkDir(o.Dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if b, _ := os.ReadFile(p); leaks(b) {
				t.Errorf("token on disk in %s", p)
			}
		}
		return err
	}))
}

// A scanner that keeps writing is killed by the live watchdog, long before it
// would exit on its own.
func TestFetchReportSizeCap(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	fake := filepath.Join(t.TempDir(), "gitleaks")
	must(t, os.WriteFile(fake, []byte("#!/bin/sh\nwhile [ \"$1\" != --report-path ]; do shift; done\nhead -c 41943040 /dev/zero > \"$2\"\nexec sleep 60\n"), 0o755))
	o := opts(t, base)
	o.gitleaks = fake
	start := time.Now()
	_, err := Fetch(context.Background(), o, &fakeTokens{})
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("took %v: the watchdog did not stop the scanner", d)
	}
}

// The embedded config must not itself look like it holds secrets: GitHub
// secret scanning flagged the upstream example-key allowlist.
func TestGitleaksConfigHasNoSecrets(t *testing.T) {
	needTools(t)
	d := t.TempDir()
	must(t, os.WriteFile(filepath.Join(d, "cfg.txt"), gitleaksConfig, 0o600))
	// Scan with the rules only: an allowlist would hide its own literals.
	var rules strings.Builder
	skip := false
	for line := range strings.Lines(string(gitleaksConfig)) {
		switch {
		case strings.HasPrefix(line, "[allowlist]"), strings.HasPrefix(line, "[[rules.allowlists]]"):
			skip = true
		case strings.HasPrefix(line, "[[rules]]"):
			skip = false
		}
		if !skip {
			rules.WriteString(line)
		}
	}
	must(t, os.WriteFile(filepath.Join(d, "rules.toml"), []byte(rules.String()), 0o600))
	report := filepath.Join(d, "r.json")
	out, err := exec.Command("gitleaks", "dir", "--no-banner", "--redact", "--config", filepath.Join(d, "rules.toml"),
		"--exit-code", "0", "--report-format", "json", "--report-path", report, filepath.Join(d, "cfg.txt")).CombinedOutput()
	if err != nil {
		t.Fatalf("gitleaks: %v\n%s", err, out)
	}
	b, err := os.ReadFile(report)
	must(t, err)
	if s := strings.TrimSpace(string(b)); s != "[]" {
		t.Fatalf("embedded config has findings: %.300s", s)
	}
}

// If git log fails mid-scan, gitleaks sees a short history and finds nothing;
// that must stop the job, not pass it as clean.
func TestFetchFailsWhenHistoryUnreadable(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	o := opts(t, base)
	o.beforeScan = func(repo string) {
		packs, _ := filepath.Glob(filepath.Join(repo, "objects", "pack", "*.pack"))
		loose, _ := filepath.Glob(filepath.Join(repo, "objects", "??", "*"))
		for _, f := range append(packs, loose...) {
			must(t, os.Remove(f))
		}
	}
	if _, err := Fetch(context.Background(), o, &fakeTokens{}); !errors.Is(err, ErrScanIncomplete) {
		t.Fatalf("err = %v, want ErrScanIncomplete", err)
	}
}

// Line-content allowlists are bypasses too: the repository writes the line.
func TestFetchSecretOnAllowlistedLine(t *testing.T) {
	needTools(t)
	key := "Zq8" + "vT3kLm9Xp2Rw7Yb4Nc6Hd1Jf5"
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, "recipe.inc"), []byte("SRC_api_key = \""+key+"\"\n"), 0o644))
	})
	var sf *SecretFoundError
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.As(err, &sf) {
		t.Fatalf("err = %v, want secret_found", err)
	}
}

func TestFetchTreeListingCapped(t *testing.T) {
	needTools(t)
	base := makeRepo(t, func(work string) {
		for i := range 20 {
			must(t, os.WriteFile(filepath.Join(work, "f"+strconv.Itoa(i)), []byte{byte(i)}, 0o644))
		}
	})
	old := maxTreeEntries
	maxTreeEntries = 10
	t.Cleanup(func() { maxTreeEntries = old })
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

// A git log killed mid-scan (as the OOM killer would) leaves gitleaks with
// an empty report and exit 0; the shim's record must stop the job.
func TestFetchFailsWhenScanGitKilled(t *testing.T) {
	needTools(t)
	fake := "ghp_" + "R7wq2LmX9kTzB4vN8cYp" + "3sHd6JfA1gUe5iOo"
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, "cfg.txt"), []byte("token = \""+fake+"\"\n"), 0o644))
	})
	real, err := exec.LookPath("git")
	must(t, err)
	killer := filepath.Join(t.TempDir(), "git")
	must(t, os.WriteFile(killer, []byte("#!/bin/sh\nfor a in \"$@\"; do [ \"$a\" = log ] && kill -9 $$; done\nexec "+real+" \"$@\"\n"), 0o755))
	o := opts(t, base)
	o.realGit = killer
	if _, err := Fetch(context.Background(), o, &fakeTokens{}); !errors.Is(err, ErrScanIncomplete) {
		t.Fatalf("err = %v, want ErrScanIncomplete", err)
	}
}

// pkcs12-file matches on the file name alone. A pure rename to .p12 has no
// added lines, so only --no-renames makes the scan see the new name.
func TestFetchSecretByRenameToKeyFile(t *testing.T) {
	needTools(t)
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, "cert.bin"), []byte("opaque\n"), 0o644))
		run(t, work, "add", "-A")
		run(t, work, "commit", "-q", "-m", "add")
		run(t, work, "mv", "cert.bin", "cert.p12")
	})
	var sf *SecretFoundError
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.As(err, &sf) {
		t.Fatalf("err = %v, want secret_found", err)
	}
}

func TestFetchTreeEntrySizeCapped(t *testing.T) {
	needTools(t)
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, strings.Repeat("n", 200)), []byte("x"), 0o644))
	})
	old := maxTreeEntryBytes
	maxTreeEntryBytes = 128
	t.Cleanup(func() { maxTreeEntryBytes = old })
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

// If the shim around git log dies before it records anything, the remaining
// successful calls (ls-remote) must not count as a complete scan.
// A key split over two commits has no single diff that holds it whole, so
// only the tree scan sees it.
func TestFetchSecretSplitAcrossCommits(t *testing.T) {
	needTools(t)
	key := "-----BEGIN " + "RSA PRIVATE KEY-----\n" + strings.Repeat("MIIEowIBAAKCAQEAu1SU1LfVLPHCozMxH2Mo4lgOEePzNm0tRgeLezV6ffAt0gunVTLw7onLRnrq0\n", 4)
	end := "-----END " + "RSA PRIVATE KEY-----\n"
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, "id"), []byte(key), 0o644))
		run(t, work, "add", "-A")
		run(t, work, "commit", "-q", "-m", "half")
		must(t, os.WriteFile(filepath.Join(work, "id"), []byte(key+end), 0o644))
	})
	var sf *SecretFoundError
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.As(err, &sf) {
		t.Fatalf("err = %v, want secret_found", err)
	}
}

// The tree scan reads raw blob bytes: a working-tree-encoding attribute
// must not re-encode the file gitleaks sees while the bundle keeps UTF-8.
func TestFetchTreeScanIgnoresAttributes(t *testing.T) {
	needTools(t)
	key := "-----BEGIN " + "RSA PRIVATE KEY-----\n" + strings.Repeat("MIIEowIBAAKCAQEAu1SU1LfVLPHCozMxH2Mo4lgOEePzNm0tRgeLezV6ffAt0gunVTLw7onLRnrq0\n", 4)
	end := "-----END " + "RSA PRIVATE KEY-----\n"
	base := makeRepo(t, func(work string) {
		must(t, os.WriteFile(filepath.Join(work, "id"), []byte(key), 0o644))
		run(t, work, "add", "-A")
		run(t, work, "commit", "-q", "-m", "half")
		must(t, os.WriteFile(filepath.Join(work, "id"), []byte(key+end), 0o644))
		run(t, work, "add", "-A")
		run(t, work, "commit", "-q", "-m", "rest")
		run(t, work, "update-index", "--assume-unchanged", "id") // keep add -A from re-encoding the blob
		must(t, os.WriteFile(filepath.Join(work, ".gitattributes"), []byte("id working-tree-encoding=UTF-16LE\n"), 0o644))
	})
	var sf *SecretFoundError
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.As(err, &sf) {
		t.Fatalf("err = %v, want secret_found", err)
	}
}

// gitleaks drops a source error to stderr and still exits 0 with [].
func TestFetchFailsOnGitleaksStderr(t *testing.T) {
	needTools(t)
	fake := filepath.Join(t.TempDir(), "gitleaks")
	script := "#!/bin/sh\nfor a; do [ \"$p\" = --report-path ] && echo '[]' > \"$a\"; p=$a; done\nfor r; do :; done\ngit --git-dir=\"$r\" log --all >/dev/null\necho 'refname is ambiguous' >&2\n"
	must(t, os.WriteFile(fake, []byte(script), 0o755))
	o := opts(t, makeRepo(t, nil))
	o.gitleaks = fake
	if _, err := Fetch(context.Background(), o, &fakeTokens{}); !errors.Is(err, ErrScanIncomplete) {
		t.Fatalf("err = %v, want ErrScanIncomplete", err)
	}
}

func TestFetchRequiresSuccessfulGitLog(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	real, err := exec.LookPath("git")
	must(t, err)
	killer := filepath.Join(t.TempDir(), "git")
	must(t, os.WriteFile(killer, []byte("#!/bin/sh\nfor a in \"$@\"; do [ \"$a\" = log ] && "+
		"{ rm -f \"$FLEET_GIT_STATUS/start.$PPID\"; kill -9 $PPID $$; }; done\nexec "+real+" \"$@\"\n"), 0o755))
	o := opts(t, base)
	o.realGit = killer
	if _, err := Fetch(context.Background(), o, &fakeTokens{}); !errors.Is(err, ErrScanIncomplete) {
		t.Fatalf("err = %v, want ErrScanIncomplete", err)
	}
}

func TestFetchObjectCountCapped(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	old := maxObjects
	maxObjects = 3
	t.Cleanup(func() { maxObjects = old })
	if _, err := Fetch(context.Background(), opts(t, base), &fakeTokens{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestCountObjectsCapped(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	repo := filepath.Join(base, "org", "repo.git")
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	must(t, countObjects(context.Background(), env, repo, t.TempDir(), 1<<30))
	old := maxObjects
	maxObjects = 3
	t.Cleanup(func() { maxObjects = old })
	if err := countObjects(context.Background(), env, repo, t.TempDir(), 1<<30); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	maxObjects = old
	if err := countObjects(context.Background(), env, repo, t.TempDir(), 1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("size: err = %v, want ErrTooLarge", err)
	}
}
