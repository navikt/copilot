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
	"strings"
	"sync/atomic"
	"testing"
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

// A git wrapper logs every invocation: the token may appear only in the
// clone's GIT_CONFIG_VALUE_* header entry, never in argv or another command.
func TestFetchTokenOnlyInCloneHeaderEnv(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	real, err := exec.LookPath("git")
	must(t, err)
	bin, logDir := t.TempDir(), t.TempDir()
	script := "#!/bin/sh\nf=$(mktemp " + logDir + "/call.XXXXXX)\n" +
		"for a in \"$@\"; do printf 'ARG %s\\n' \"$a\"; done > \"$f\"\nenv | sed 's/^/ENV /' >> \"$f\"\nexec " + real + " \"$@\"\n"
	must(t, os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	o := opts(t, base)
	if _, err := Fetch(context.Background(), o, &fakeTokens{}); err != nil {
		t.Fatal(err)
	}
	enc := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + sentinel))
	calls, _ := filepath.Glob(filepath.Join(logDir, "call.*"))
	withToken := 0
	for _, c := range calls {
		b, _ := os.ReadFile(c)
		has := false
		for line := range strings.Lines(string(b)) {
			if !strings.Contains(line, sentinel) && !strings.Contains(line, enc) {
				continue
			}
			if !strings.HasPrefix(line, "ENV GIT_CONFIG_VALUE_") || !strings.Contains(line, "=Authorization: Basic "+enc) {
				t.Errorf("token outside the header env: %.60q", line)
			}
			has = true
		}
		if has {
			withToken++
			if !strings.Contains(string(b), "ARG clone\n") {
				t.Error("token reached a command other than clone")
			}
		}
	}
	if len(calls) < 3 || withToken != 1 {
		t.Errorf("%d git calls, %d with token; want the clone only", len(calls), withToken)
	}
}

// A scanner that writes a huge report is cut off while it writes.
func TestFetchReportSizeCap(t *testing.T) {
	needTools(t)
	base := makeRepo(t, nil)
	fake := filepath.Join(t.TempDir(), "gitleaks")
	// Writes 40 MiB to the --report-path argument, then exits 0.
	must(t, os.WriteFile(fake, []byte("#!/bin/sh\nwhile [ \"$1\" != --report-path ]; do shift; done\nhead -c 41943040 /dev/zero > \"$2\"\n"), 0o755))
	o := opts(t, base)
	o.gitleaks = fake
	if _, err := Fetch(context.Background(), o, &fakeTokens{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}
