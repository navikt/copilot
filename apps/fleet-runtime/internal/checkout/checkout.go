// Package checkout fetches one repository outside the sandbox, scans it for
// secrets and packs it as a git bundle the sandbox can read. Repository
// content is untrusted: nothing here checks out a work tree, runs a hook,
// a filter or a submodule, or reads config from the repository.
package checkout

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// TokenSource hands out a short-lived read token for exactly one repository.
// revoke is called once the clone is done, whatever the outcome.
type TokenSource interface {
	Token(ctx context.Context, repo string) (token string, revoke func(context.Context) error, err error)
}

// Options for Fetch. Zero values get the defaults below.
type Options struct {
	Repo     string // owner/name
	Ref      string // branch name
	Dir      string // empty scratch directory owned by the caller
	Depth    int
	MaxBytes int64
	Timeout  time.Duration

	baseURL   string // tests point this at a local file:// repo
	protocols string // GIT_ALLOW_PROTOCOL
	gitleaks  string
	// beforeScan lets tests break the clone between checks and scan.
	beforeScan func(repo string)
	realGit    string // the git the scan shim runs; tests swap in a failing one
}

// Result points at the bundle for the sandbox and the commit it was made
// from. RevokeErr is set when the token could not be revoked early; it still
// expires on its own, so the caller logs it rather than failing the job.
type Result struct {
	Bundle    string
	Commit    string
	Base      BaseTree // pass to Patch.Validate
	RevokeErr error
}

// SecretFoundError stops the job. It carries a count only, never a finding.
type SecretFoundError struct{ Count int }

func (e *SecretFoundError) Error() string { return fmt.Sprintf("secret_found: %d finding(s)", e.Count) }

// Reason is the fail code the worker reports.
func (e *SecretFoundError) Reason() string { return "secret_found" }

var (
	ErrTooLarge = errors.New("repository exceeds size cap")
	ErrInput    = errors.New("invalid repo or ref")
	ErrRevoke   = errors.New("token revoke failed")
	// ErrScanIncomplete: a git call under gitleaks failed, so the history was not fully scanned.
	ErrScanIncomplete = errors.New("secret scan incomplete")

	repoRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
	refRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)

	//go:embed gitleaks.toml
	gitleaksConfig []byte
)

// Fetch clones opts.Repo at opts.Ref as a bare repository, scans it with
// gitleaks and writes a bundle. The token only ever lives in the clone
// command's own environment.
func Fetch(ctx context.Context, opts Options, ts TokenSource) (_ *Result, err error) {
	if !repoRe.MatchString(opts.Repo) || strings.Contains(opts.Repo, "..") ||
		!refRe.MatchString(opts.Ref) || strings.Contains(opts.Ref, "..") || strings.HasSuffix(opts.Ref, ".lock") ||
		strings.HasSuffix(opts.Ref, "HEAD") || strings.HasPrefix(opts.Ref, "refs/") { // HEAD, FETCH_HEAD...: ambiguous to git log
		return nil, ErrInput
	}
	if opts.Depth <= 0 {
		opts.Depth = 50
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 500 << 20
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Minute
	}
	opts.baseURL = cmp(opts.baseURL, "https://github.com/")
	opts.protocols = cmp(opts.protocols, "https")
	opts.gitleaks = cmp(opts.gitleaks, "gitleaks")
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	if strings.ContainsAny(opts.baseURL, "\r\n\x00 ") {
		return nil, ErrInput
	}
	work, err := os.MkdirTemp(opts.Dir, "checkout-") // our own 0700 dir: nothing pre-planted
	if err != nil {
		return nil, err
	}
	home, repo, empty, tmp := filepath.Join(work, "home"), filepath.Join(work, "repo.git"), filepath.Join(work, "empty"), filepath.Join(work, "tmp")
	for _, d := range []string{home, empty, tmp} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return nil, err
		}
	}
	// Built from scratch, never os.Environ: GIT_TRACE_CURL, GIT_CONFIG_PARAMETERS,
	// GIT_SSH_COMMAND and friends from the parent must not reach git.
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + home,
		"TMPDIR=" + tmp,
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_LFS_SKIP_SMUDGE=1",
		"GIT_ALLOW_PROTOCOL=" + opts.protocols,
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_AUTHOR_NAME=fleet", "GIT_AUTHOR_EMAIL=fleet@invalid", "GIT_AUTHOR_DATE=@0 +0000",
		"GIT_COMMITTER_NAME=fleet", "GIT_COMMITTER_EMAIL=fleet@invalid", "GIT_COMMITTER_DATE=@0 +0000",
	}
	// Passed as GIT_CONFIG_* so the git that gitleaks spawns gets it too.
	cfg := [][2]string{
		{"core.hooksPath", os.DevNull},
		{"core.fsmonitor", "false"},
		{"core.symlinks", "false"},
		{"core.pager", "cat"},
		{"core.attributesFile", os.DevNull},
		{"diff.external", ""},
		{"protocol.allow", "never"},
		{"protocol." + opts.protocols + ".allow", "always"},
		{"submodule.recurse", "false"},
		{"fetch.recurseSubmodules", "false"},
		{"credential.helper", ""},
		{"http.followRedirects", "false"},
		{"http.sslVerify", "true"},
		{"http.cookieFile", ""},
		{"transfer.fsckObjects", "true"},
		{"fetch.fsckObjects", "true"},
		{"fetch.unpackLimit", "1"},
		{"gc.auto", "0"},
		{"commit.gpgSign", "false"},
		{"safe.directory", repo},
	}
	withCfg := func(extra ...[2]string) []string {
		all := append(append([][2]string{}, cfg...), extra...)
		e := append(env[:len(env):len(env)], "GIT_CONFIG_COUNT="+strconv.Itoa(len(all)))
		for i, kv := range all {
			e = append(e, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
		}
		return e
	}
	safeEnv := withCfg()

	tok, revoke, err := ts.Token(ctx, opts.Repo)
	if err != nil {
		return nil, fmt.Errorf("token: %w", err)
	}
	// Once, right after the clone, with a fresh context: a timed-out clone must still revoke.
	var revokeErr error
	revokeNow := sync.OnceFunc(func() {
		if revoke != nil {
			rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			if revoke(rctx) != nil {
				revokeErr = ErrRevoke // the cause may quote the token
			}
			rcancel()
		}
	})
	defer func() {
		revokeNow()
		if err != nil {
			err = errors.Join(err, revokeErr)
		}
	}()
	if tok == "" || strings.ContainsAny(tok, "\r\n\x00") {
		return nil, fmt.Errorf("token: %w", ErrInput)
	}
	// Header scoped to the base URL, so a redirect elsewhere never gets it.
	cloneEnv := withCfg([2]string{"http." + opts.baseURL + ".extraHeader",
		"Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+tok))})
	err = runCapped(ctx, cloneEnv, work, opts.MaxBytes, nil, nil, "git", "clone", "--bare", "--quiet", "--template="+empty,
		"--no-tags", "--single-branch", "--no-recurse-submodules", "--depth", strconv.Itoa(opts.Depth),
		"--branch", opts.Ref, "--", opts.baseURL+opts.Repo+".git", repo)
	revokeNow()
	if err != nil {
		return nil, fmt.Errorf("clone: %w", err)
	}

	git := func(a ...string) ([]byte, error) {
		c := command(ctx, "git", append([]string{"--git-dir=" + repo}, a...)...)
		c.Env, c.Dir = safeEnv, empty
		return c.Output()
	}
	out, err := git("rev-parse", "--verify", "--end-of-options", "refs/heads/"+opts.Ref+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("rev-parse: %w", err)
	}
	commit := strings.TrimSpace(string(out))

	if err := countObjects(ctx, safeEnv, repo, empty, opts.MaxBytes); err != nil {
		return nil, err
	}
	if err := checkExpanded(ctx, safeEnv, repo, empty, opts.MaxBytes); err != nil {
		return nil, err
	}
	realGit := opts.realGit
	if realGit == "" {
		if realGit, err = exec.LookPath("git"); err != nil {
			return nil, err
		}
	}
	// A shallow clone bundles with a dangling parent, so the sandbox gets one
	// parentless commit with the tree. It is made first, so the main scan
	// reads exactly what goes into the bundle.
	out, err = git("commit-tree", "-m", "fleet checkout "+commit, commit+"^{tree}")
	if err != nil {
		return nil, fmt.Errorf("commit-tree: %w", err)
	}
	synthetic := strings.TrimSpace(string(out))
	var blobs []treeEntry
	baseTree, err := specialEntries(ctx, safeEnv, repo, empty, synthetic, &blobs)
	if err != nil {
		return nil, err
	}
	if opts.beforeScan != nil {
		opts.beforeScan(repo)
	}
	// Both scans must pass: the history, and the tree the sandbox gets.
	if err := scan(ctx, opts.gitleaks, realGit, safeEnv, repo, empty, work); err != nil {
		return nil, err
	}
	if err := scanTree(ctx, opts.gitleaks, safeEnv, repo, empty, work, blobs); err != nil {
		return nil, err
	}
	if _, err := git("update-ref", "refs/heads/"+opts.Ref, synthetic); err != nil {
		return nil, fmt.Errorf("update-ref: %w", err)
	}
	bundle := filepath.Join(work, "repo.bundle")
	if _, err := git("bundle", "create", bundle, "refs/heads/"+opts.Ref); err != nil {
		return nil, fmt.Errorf("bundle: %w", err)
	}
	return &Result{Bundle: bundle, Commit: commit, Base: baseTree, RevokeErr: revokeErr}, nil
}

// Limits on the recursive tree listing: reused subtrees can expand to far
// more paths than the object count suggests.
// vars so tests can lower them; one entry is a mode, a hash and a path.
var maxTreeEntries, maxTreeBytes, maxTreeEntryBytes = 1_000_000, 256 << 20, 64 << 10

// specialEntries streams the recursive tree of commit and keeps only the
// symlinks and gitlinks.
func specialEntries(ctx context.Context, env []string, repo, dir, commit string, blobs *[]treeEntry) (BaseTree, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // kills ls-tree's process group if we stop early
	c := command(ctx, "git", "--git-dir="+repo, "ls-tree", "-r", "-z", "--full-tree", commit)
	c.Env, c.Dir = env, dir
	out, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := c.Start(); err != nil {
		return nil, fmt.Errorf("ls-tree: %w", err)
	}
	t, n, size := BaseTree{}, 0, 0
	r := bufio.NewReaderSize(out, maxTreeEntryBytes)
	for {
		// ReadSlice never grows past the reader's buffer: an oversized entry
		// is an error here, not an allocation.
		b, rerr := r.ReadSlice(0)
		if errors.Is(rerr, bufio.ErrBufferFull) {
			cancel()
			_ = c.Wait()
			return nil, ErrTooLarge
		}
		e := string(b)
		n, size = n+1, size+len(e)
		if n > maxTreeEntries || size > maxTreeBytes {
			cancel()
			_ = c.Wait()
			return nil, ErrTooLarge
		}
		meta, name, ok := strings.Cut(strings.TrimSuffix(e, "\x00"), "\t")
		mode, rest, _ := strings.Cut(meta, " ")
		if ok && (mode == "120000" || mode == "160000") {
			t[name] = mode
		}
		if _, sha, _ := strings.Cut(rest, " "); ok && mode != "160000" {
			*blobs = append(*blobs, treeEntry{sha, name})
		}
		if rerr != nil {
			break
		}
	}
	if err := c.Wait(); err != nil {
		return nil, fmt.Errorf("ls-tree: %w", err)
	}
	return t, nil
}

// maxBlob is the largest file gitleaks gets. gitleaks skips bigger ones
// silently, so they are refused here instead of passing unscanned.
const maxBlob = 10 << 20

var maxObjects int64 = 2_000_000 // var so tests can lower it

// countObjects checks git's own object count and pack size before anything
// lists objects: cat-file --batch-all-objects sorts every id in memory first.
func countObjects(ctx context.Context, env []string, repo, dir string, maxBytes int64) error {
	c := command(ctx, "git", "--git-dir="+repo, "count-objects", "-v")
	c.Env, c.Dir = env, dir
	out, err := c.Output()
	if err != nil {
		return fmt.Errorf("count-objects: %w", err)
	}
	var objects, sizeKiB int64
	for line := range strings.Lines(string(out)) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), ": ")
		n, err := strconv.ParseInt(v, 10, 64)
		switch k {
		case "count", "in-pack":
			objects += n
		case "size", "size-pack":
			sizeKiB += n
		default:
			continue
		}
		if err != nil {
			return fmt.Errorf("count-objects: %w", err)
		}
	}
	if objects > maxObjects || sizeKiB*1024 > maxBytes {
		return ErrTooLarge
	}
	return nil
}

// checkExpanded bounds what the scan inflates: a small pack can hold a
// huge blob. Total uncompressed blobs may be at most 4 x maxBytes. The
// listing is streamed, so the object limit holds before memory grows.
func checkExpanded(ctx context.Context, env []string, repo, dir string, maxBytes int64) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // kills cat-file's process group if we stop early
	c := command(ctx, "git", "--git-dir="+repo, "cat-file", "--batch-all-objects", "--batch-check=%(objecttype) %(objectsize)")
	c.Env, c.Dir = env, dir
	out, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return fmt.Errorf("cat-file: %w", err)
	}
	stop := func(err error) error { cancel(); _ = c.Wait(); return err }
	// shortcut: counts distinct blobs, so one blob at many paths is scanned
	// many times; the clone timeout bounds that, per-path accounting if it bites.
	var total, objects int64
	r := bufio.NewReaderSize(out, 64) // "commit 123...": a line never fills this
	for {
		line, rerr := r.ReadSlice('\n')
		if errors.Is(rerr, bufio.ErrBufferFull) {
			return stop(fmt.Errorf("cat-file: line too long"))
		}
		if len(line) > 0 {
			if objects++; objects > maxObjects {
				return stop(ErrTooLarge)
			}
			typ, size, _ := strings.Cut(strings.TrimSpace(string(line)), " ")
			n, err := strconv.ParseInt(size, 10, 64)
			if err != nil {
				return stop(fmt.Errorf("cat-file: %w", err))
			}
			if typ == "blob" {
				if total += n; n > maxBlob || total > 4*maxBytes {
					return stop(ErrTooLarge)
				}
			}
		}
		if rerr != nil {
			break
		}
	}
	if err := c.Wait(); err != nil {
		return fmt.Errorf("cat-file: %w", err)
	}
	return nil
}

// scan runs gitleaks over every commit in the clone with the platform's own
// config; the repository's .gitleaks.toml and .gitleaksignore are never read.
func scan(ctx context.Context, bin, realGit string, env []string, repo, empty, dir string) error {
	cfg, report := filepath.Join(dir, "gitleaks.toml"), filepath.Join(dir, "gitleaks.json")
	if err := os.WriteFile(cfg, gitleaksConfig, 0o600); err != nil {
		return err
	}
	// gitleaks git exits 0 with an empty report when its own git log fails or
	// is killed (a big repo can get it OOM-killed). So gitleaks finds a git
	// shim first on PATH that records every call's start and exit status; the
	// scan counts only if every call it started ended with 0.
	shim, status := filepath.Join(dir, "shim"), filepath.Join(dir, "status")
	for _, d := range []string{shim, status} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return err
		}
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$FLEET_GIT_STATUS/start.$$\"\n\"$FLEET_REAL_GIT\" \"$@\"\ns=$?\n" +
		"printf '%s\\n' \"$s\" > \"$FLEET_GIT_STATUS/exit.$$\"\nexit $s\n"
	if err := os.WriteFile(filepath.Join(shim, "git"), []byte(script), 0o700); err != nil {
		return err
	}
	// -m and --text: secrets added in merges or in files git calls binary.
	// --no-renames: a pure rename has no added lines, so rules keyed on the
	// new file name would never see the content.
	err := runLeaks(ctx, append(env[:len(env):len(env)], "GITLEAKS_CONFIG="+cfg,
		"PATH="+shim+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FLEET_REAL_GIT="+realGit, "FLEET_GIT_STATUS="+status), dir, report,
		bin, "git", "--config", cfg, "--gitleaks-ignore-path", empty,
		"--log-opts", "--all --full-history -m --text --no-renames", repo)
	if err != nil {
		return err
	}
	if err := gitCallsOK(status); err != nil {
		return err
	}
	return readReport(report)
}

// scanTree runs gitleaks dir over the exact tree the sandbox gets, written
// out as plain files with their raw blob bytes. This is the main check: no git log, no diffs, so a secret
// split across commits is whole here.
func scanTree(ctx context.Context, bin string, env []string, repo, empty, dir string, blobs []treeEntry) error {
	cfg, report, tree := filepath.Join(dir, "gitleaks.toml"), filepath.Join(dir, "tree.json"), filepath.Join(dir, "tree")
	if err := os.WriteFile(cfg, gitleaksConfig, 0o600); err != nil {
		return err
	}
	if err := os.Mkdir(tree, 0o700); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tree) }()
	if err := exportBlobs(ctx, env, repo, dir, tree, blobs); err != nil {
		return err
	}
	if err := runLeaks(ctx, append(env[:len(env):len(env)], "GITLEAKS_CONFIG="+cfg), dir, report,
		bin, "dir", "--config", cfg, "--gitleaks-ignore-path", empty, tree); err != nil {
		return err
	}
	return readReport(report)
}

// runLeaks runs gitleaks with the flags both scans share. gitleaks reports
// some source errors only on stderr and still exits 0 with an empty report,
// so any stderr output fails the scan. Its text is never logged.
func runLeaks(ctx context.Context, env []string, dir, report, bin string, args ...string) error {
	var stderr countWriter
	args = append(args[:1:1], append([]string{"--no-banner", "--no-color", "--redact", "--log-level", "error",
		"--ignore-gitleaks-allow", "--exit-code", "0", "--report-format", "json", "--report-path", report}, args[1:]...)...)
	if err := runCapped(ctx, env, dir, dirSize(dir)+16<<20, nil, &stderr, bin, args...); err != nil {
		return fmt.Errorf("gitleaks: %w", err) // fail closed: no scan, no bundle
	}
	if stderr > 0 {
		return ErrScanIncomplete
	}
	return nil
}

// countWriter counts bytes and keeps none: stderr may quote repo content.
type countWriter int

func (c *countWriter) Write(p []byte) (int, error) { *c += countWriter(len(p)); return len(p), nil }

// readReport counts the findings in a gitleaks JSON report, then removes it.
func readReport(report string) error {
	defer func() { _ = os.Remove(report) }() // redacted, but holds file names and rule hits
	if fi, err := os.Stat(report); err != nil || fi.Size() > 16<<20 {
		return fmt.Errorf("gitleaks report missing or too large")
	}
	b, err := os.ReadFile(report)
	if err != nil {
		return fmt.Errorf("gitleaks report: %w", err)
	}
	var findings []json.RawMessage
	if err := json.Unmarshal(b, &findings); err != nil {
		return fmt.Errorf("gitleaks report: %w", err)
	}
	if len(findings) > 0 {
		return &SecretFoundError{Count: len(findings)}
	}
	return nil
}

// gitCallsOK checks the shim's records: every call that started wrote exit
// status 0, and at least one of them was the git log that produced the
// history. A shell killed by signal N leaves 128+N, and a killed shim leaves
// no exit file; other calls (ls-remote) cannot stand in for the log.
func gitCallsOK(dir string) error {
	starts, _ := filepath.Glob(filepath.Join(dir, "start.*"))
	logOK := false
	for _, st := range starts {
		b, err := os.ReadFile(filepath.Join(dir, "exit."+strings.TrimPrefix(filepath.Base(st), "start.")))
		if err != nil || strings.TrimSpace(string(b)) != "0" {
			return ErrScanIncomplete
		}
		args, err := os.ReadFile(st)
		if err != nil {
			return ErrScanIncomplete
		}
		logOK = logOK || slices.Contains(strings.Split(string(args), "\n"), "log")
	}
	if !logOK {
		return ErrScanIncomplete
	}
	return nil
}

// runCapped runs a command and kills it if dir grows past max bytes.
func runCapped(ctx context.Context, env []string, dir string, max int64, stdin io.Reader, stderr io.Writer, name string, args ...string) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	c := command(ctx, name, args...)
	c.Env, c.Dir, c.Stdin, c.Stderr = env, dir, stdin, stderr
	if err := c.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if dirSize(dir) > max {
					cancel(ErrTooLarge)
					return
				}
			}
		}
	}()
	err := c.Wait()
	close(done)
	if dirSize(dir) > max || errors.Is(context.Cause(ctx), ErrTooLarge) {
		return ErrTooLarge
	}
	if err != nil {
		return fmt.Errorf("%s exited: %w", name, err)
	}
	return nil
}

// shortcut: git children run without their own memory limit (no prlimit or
// cgroup in the distroless image); the R6d sandbox pod's memory limit is the
// upgrade. Until then the object, tree and size caps above bound the work.
//
// command runs in its own process group, and cancel kills the whole group:
// git-remote-https and index-pack outlive a killed git otherwise.
type treeEntry struct{ sha, name string }

// exportBlobs writes each blob's raw bytes to dir/<path> with cat-file
// --batch. No checkout: .gitattributes filters, eol and encoding never
// touch the bytes, so gitleaks reads what the bundle holds. A symlink
// becomes a file holding its target.
func exportBlobs(ctx context.Context, env []string, repo, work, dir string, blobs []treeEntry) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var in bytes.Buffer
	for _, b := range blobs {
		in.WriteString(b.sha + "\n")
	}
	c := command(ctx, "git", "--git-dir="+repo, "cat-file", "--batch")
	c.Env, c.Dir, c.Stdin = env, work, &in
	out, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return fmt.Errorf("cat-file: %w", err)
	}
	fail := func(err error) error { cancel(); _ = c.Wait(); return err }
	r := bufio.NewReader(out)
	for _, b := range blobs {
		head, err := r.ReadString('\n')
		if err != nil {
			return fail(fmt.Errorf("cat-file: %w", err))
		}
		f := strings.Fields(head)
		if len(f) != 3 || f[0] != b.sha || f[1] != "blob" {
			return fail(ErrInput)
		}
		n, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil || n < 0 || n > maxBlob {
			return fail(ErrInput)
		}
		// Names come from an untrusted tree: no escapes, and O_EXCL so a
		// case-folding collision fails instead of hiding a file.
		if b.name == "" || strings.HasPrefix(b.name, "/") || slices.Contains(strings.Split(b.name, "/"), "..") ||
			slices.Contains(strings.Split(b.name, "/"), "") {
			return fail(ErrInput)
		}
		p := filepath.Join(dir, filepath.FromSlash(b.name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return fail(fmt.Errorf("%w: export path", ErrInput))
		}
		w, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fail(fmt.Errorf("%w: export path", ErrInput))
		}
		_, err = io.CopyN(w, r, n)
		if cerr := w.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fail(fmt.Errorf("export: %w", err))
		}
		if _, err := r.Discard(1); err != nil { // trailing LF
			return fail(fmt.Errorf("cat-file: %w", err))
		}
	}
	if err := c.Wait(); err != nil {
		return fmt.Errorf("cat-file: %w", err)
	}
	return nil
}

func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 5 * time.Second
	return c
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if i, e := d.Info(); e == nil {
				n += i.Size()
			}
		}
		return nil
	})
	return n
}

func cmp(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
