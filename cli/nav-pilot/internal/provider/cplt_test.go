package provider

import (
	"github.com/navikt/copilot/cli/nav-pilot/internal/telemetry"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/testhome"
)

func TestLaunchViaCplt_CpltNotFound(t *testing.T) {
	// Empty PATH so neither cplt nor copilot is resolvable.
	t.Setenv("PATH", t.TempDir())

	err := launchViaCplt(cpltLaunch{
		agent:       "opencode",
		agentArgs:   []string{"--model", "anthropic/claude-sonnet-4-5"},
		displayName: "opencode",
	})
	if err == nil {
		t.Fatal("launchViaCplt must return an error when cplt is not on PATH")
	}
	if !strings.Contains(err.Error(), "cplt") {
		t.Errorf("error should mention cplt, got: %v", err)
	}
	if !strings.Contains(err.Error(), "opencode") {
		t.Errorf("error should mention the client display name, got: %v", err)
	}
}

// Without cplt, LaunchOpenCode fails and opencode never runs: nav-pilot does
// not launch a client outside the sandbox.
func TestLaunchOpenCodeWithoutCpltFails(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	if err := testhome.WriteExec(filepath.Join(dir, "opencode"), "#!/bin/sh\necho \"$@\" > "+marker+"\n"); err != nil {
		t.Fatalf("writing fake opencode: %v", err)
	}
	t.Setenv("PATH", dir)
	// Avoid writing Nav context into the real ~/.config/opencode.
	NavContextDirOverride = t.TempDir()
	t.Cleanup(func() { NavContextDirOverride = "" })
	// The pre-seed of <config dir>/.gitignore must not land in the real
	// ~/.config/opencode (#565).
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	err := LaunchOpenCode(domain.ResolvedConfig{Client: "opencode", Mode: "default"})
	if err == nil || !strings.Contains(err.Error(), "install cplt") {
		t.Fatalf("LaunchOpenCode without cplt: want install guidance, got %v", err)
	}
	// A --version probe may run; a session would pass --agent.
	if got, _ := os.ReadFile(marker); strings.Contains(string(got), "--agent") {
		t.Fatalf("opencode ran without cplt: %q", got)
	}
}

// TestClassifyLaunchErrorSeparatesQuittingFromFailing pins the distinction the
// instrument exists for.
//
// cmd.Run returns an *exec.ExitError whenever the launched client exits
// non-zero, Ctrl-C included, and every one of those used to be recorded as
// "launch_failed". A counter described as "client launch failures" was
// therefore mostly a count of normal session endings: the more people used the
// tool, the worse the panel looked.
func TestClassifyLaunchErrorSeparatesQuittingFromFailing(t *testing.T) {
	run := func(t *testing.T, script string) error {
		t.Helper()
		return exec.Command("/bin/sh", "-c", script).Run()
	}

	tests := []struct {
		name   string
		err    error
		want   string
		reason string
	}{
		{"nothing went wrong", nil, "", "no error is not an event"},
		{"binary is not on PATH", exec.ErrNotFound, "client_not_found",
			"the real launch failure: nothing ever ran"},
		{"the client exited non-zero", run(t, "exit 3"), "client_exit",
			"it started and then failed, which is not a launch failure"},
		{"the developer pressed Ctrl-C", run(t, "kill -INT $$"), "",
			"quitting is not worth a data point"},
		{"a shell reported a signalled child", run(t, "exit 130"), "",
			"128+SIGINT, how a shell passes its child's status through"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyLaunchError(tt.err); got != tt.want {
				t.Errorf("classifyLaunchError(%v) = %q, want %q — %s", tt.err, got, tt.want, tt.reason)
			}
		})
	}
}

// fakeCpltArgs puts a cplt on PATH that records its argument vector, one
// argument per line, and returns the file it records to.
func fakeCpltArgs(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "args.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + out + "\n"
	if err := testhome.WriteExec(filepath.Join(dir, "cplt"), script); err != nil {
		t.Fatal(err)
	}
	// cplt runs the Copilot CLI on PATH, and nav-pilot hands off only when
	// there is one (#1064).
	if err := testhome.WriteExec(filepath.Join(dir, "copilot"), "#!/bin/sh\nexit 0\n"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return out
}

// projectDirArg returns the operand of --project-dir in the recorded vector,
// and fails the test when there is none or it is not ahead of the "--".
func projectDirArg(t *testing.T, out string) string {
	t.Helper()
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("the fake cplt recorded nothing: %v", err)
	}
	args := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	i := slices.Index(args, "--project-dir")
	sep := slices.Index(args, "--")
	if i < 0 || i+1 >= len(args) || (sep >= 0 && i > sep) {
		t.Fatalf("cplt vector %q has no --project-dir operand before --", args)
	}
	return args[i+1]
}

func sameDir(t *testing.T, got, want string) {
	t.Helper()
	g, err1 := filepath.EvalSymlinks(got)
	w, err2 := filepath.EvalSymlinks(want)
	if err1 != nil || err2 != nil || g != w {
		t.Errorf("--project-dir = %q, want %q", got, want)
	}
}

// TestLaunchViaCpltPassesProjectDir pins the sandbox scope to the working
// directory. Without an explicit --project-dir, cplt widens a directory inside
// a git repository to the repository root, so a session started from a
// subfolder that is not a repository itself could edit its siblings.
func TestLaunchViaCpltPassesProjectDir(t *testing.T) {
	isolateHome(t)
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "workspaces", "one")
	mustMkdir(t, sub)
	t.Chdir(sub)

	t.Run("working directory by default", func(t *testing.T) {
		out := fakeCpltArgs(t)
		if err := launchViaCplt(cpltLaunch{agent: "opencode", displayName: "opencode"}); err != nil {
			t.Fatalf("launchViaCplt: %v", err)
		}
		sameDir(t, projectDirArg(t, out), sub)
	})

	t.Run("explicit --project-dir wins, made absolute", func(t *testing.T) {
		out := fakeCpltArgs(t)
		if err := launchViaCplt(cpltLaunch{agent: "opencode", displayName: "opencode", projectDir: "../.."}); err != nil {
			t.Fatalf("launchViaCplt: %v", err)
		}
		got := projectDirArg(t, out)
		if !filepath.IsAbs(got) {
			t.Errorf("--project-dir %q is not absolute", got)
		}
		sameDir(t, got, repo)
	})

	t.Run("legacy copilot seam, explicit --project-dir wins", func(t *testing.T) {
		out := fakeCpltArgs(t)
		if err := LaunchCopilotResolved(domain.ResolvedConfig{Client: "copilot", AskUser: true, ProjectDir: repo}); err != nil {
			t.Fatalf("LaunchCopilotResolved: %v", err)
		}
		sameDir(t, projectDirArg(t, out), repo)
	})

	t.Run("legacy copilot seam, working directory by default", func(t *testing.T) {
		out := fakeCpltArgs(t)
		if err := LaunchCopilotResolved(domain.ResolvedConfig{Client: "copilot", AskUser: true}); err != nil {
			t.Fatalf("LaunchCopilotResolved: %v", err)
		}
		sameDir(t, projectDirArg(t, out), sub)
	})
}

// TestLaunchViaCpltHandsHomeToCplt: nav-pilot does not duplicate cplt's own
// refusal of $HOME and / as too broad ("cplt refuses to sandbox '<dir>', it
// is too broad"). It passes the directory through unchanged and lets cplt say
// no.
func TestLaunchViaCpltHandsHomeToCplt(t *testing.T) {
	home := isolateHome(t)
	t.Chdir(home)
	out := fakeCpltArgs(t)
	if err := launchViaCplt(cpltLaunch{agent: "opencode", displayName: "opencode"}); err != nil {
		t.Fatalf("launchViaCplt: %v", err)
	}
	sameDir(t, projectDirArg(t, out), home)
}

// TestProjectDirReadsRepoInstructions: a sandbox scoped to a subfolder of a
// repository keeps its write scope, and gets read access to the repository's
// instruction files at the root. Without it copilot could not read the
// .github/copilot-instructions.md nav-pilot had just installed ("Operation not
// permitted"), a regression from scoping to the working directory (#969).
func TestProjectDirReadsRepoInstructions(t *testing.T) {
	isolateHome(t)
	repo := t.TempDir()
	for _, d := range []string{".git", ".github", "app"} {
		mustMkdir(t, filepath.Join(repo, d))
	}
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	allowReads := func(t *testing.T, out string) []string {
		t.Helper()
		raw, _ := os.ReadFile(out)
		args := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		var got []string
		for i, a := range args {
			if a == "--" {
				break
			}
			if a == "--allow-read" && i+1 < len(args) {
				got = append(got, args[i+1])
			}
		}
		return got
	}

	t.Run("subfolder: root instructions are readable, writes stay in the subfolder", func(t *testing.T) {
		t.Chdir(filepath.Join(repo, "app"))
		out := fakeCpltArgs(t)
		if err := launchViaCplt(cpltLaunch{agent: "copilot", displayName: "copilot"}); err != nil {
			t.Fatalf("launchViaCplt: %v", err)
		}
		sameDir(t, projectDirArg(t, out), filepath.Join(repo, "app"))
		want := []string{filepath.Join(repo, ".github"), filepath.Join(repo, "AGENTS.md")}
		if got := allowReads(t, out); !slices.Equal(got, want) {
			t.Errorf("--allow-read = %q, want %q", got, want)
		}
	})

	t.Run("a symlinked instruction path is not granted", func(t *testing.T) {
		secret := t.TempDir()
		if err := os.Symlink(secret, filepath.Join(repo, "CLAUDE.md")); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Remove(filepath.Join(repo, "CLAUDE.md")) })
		t.Chdir(filepath.Join(repo, "app"))
		out := fakeCpltArgs(t)
		if err := launchViaCplt(cpltLaunch{agent: "copilot", displayName: "copilot"}); err != nil {
			t.Fatalf("launchViaCplt: %v", err)
		}
		for _, p := range allowReads(t, out) {
			if filepath.Base(p) == "CLAUDE.md" {
				t.Errorf("--allow-read %q follows a symlink out of the repository", p)
			}
		}
	})

	t.Run("repository root: nothing extra", func(t *testing.T) {
		t.Chdir(repo)
		out := fakeCpltArgs(t)
		if err := LaunchCopilotResolved(domain.ResolvedConfig{Client: "copilot", AskUser: true}); err != nil {
			t.Fatalf("LaunchCopilotResolved: %v", err)
		}
		if got := allowReads(t, out); len(got) != 0 {
			t.Errorf("--allow-read = %q at the repository root, want none", got)
		}
	})
}

// allowReadsFor is the --allow-read part withCpltProjectDir adds for dir, as
// it appears in a space-joined vector.
func allowReadsFor(dir string) string {
	_, reads := repoInstructionReads(dir)
	var s string
	for _, p := range reads {
		s += " --allow-read " + p
	}
	return s
}

// A github-copilot/ prefix is dropped for copilot wherever the model comes
// from, the agentpakke's own default included.
func TestCopilotSessionModelDropsPrefix(t *testing.T) {
	if got := copilotSessionModel("github-copilot/claude-opus-4.7"); got != "claude-opus-4.7" {
		t.Errorf("copilotSessionModel = %q", got)
	}
	if id, dropped := CopilotModelID("anthropic/x"); dropped || id != "anthropic/x" {
		t.Errorf("CopilotModelID(anthropic/x) = %q, %v", id, dropped)
	}
}

// FirstTime answers true once per name, then false: the marker lives in
// nav-pilot's config directory, so the next process sees it too.
func TestFirstTime(t *testing.T) {
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	if !FirstTime("x") || FirstTime("x") {
		t.Error("FirstTime(x) should be true once, then false")
	}
	if !FirstTime("y") {
		t.Error("another name has its own marker")
	}
}

// cplt runs the Copilot CLI on PATH. A copilot that is cplt itself (the
// alias install) does not count; a real one further down PATH does (#1064).
func TestCopilotBesideCplt(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	cplt := filepath.Join(first, "cplt")
	if err := testhome.WriteExec(cplt, "#!/bin/sh\nexit 0\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cplt, filepath.Join(first, "copilot")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", first)
	if CopilotBesideCplt(cplt) {
		t.Error("the alias counted as the Copilot CLI")
	}
	if err := testhome.WriteExec(filepath.Join(second, "copilot"), "#!/bin/sh\nexit 0\n"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", first+string(os.PathListSeparator)+second)
	if !CopilotBesideCplt(cplt) {
		t.Error("the real copilot after the alias was not found")
	}
}

// TestExitGroup pins the bounded labels behind launch_error's exit_group and
// opencode's shutdown_type (#3230).
func TestExitGroup(t *testing.T) {
	run := func(script string) error { return exec.Command("/bin/sh", "-c", script).Run() }
	for _, tt := range []struct {
		err  error
		want string
	}{
		{nil, "routine"},
		{exec.ErrNotFound, "start_failed"},
		{run("exit 1"), "exit_1"},
		{run("exit 127"), "exit_127"},
		{run("exit 3"), "exit_other"},
		{run("exit 143"), "signal"},
		{run("kill -TERM $$"), "signal"},
	} {
		if got := exitGroup(tt.err); got != tt.want {
			t.Errorf("exitGroup(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
}

type sessionRecorder struct {
	telemetry.NoopRecorder
	got []telemetry.CopilotSession
}

func (r *sessionRecorder) RecordCopilotSession(s telemetry.CopilotSession) { r.got = append(r.got, s) }

// TestRecordOpenCodeSessionsSetsShutdownType pins that an opencode session gets
// how cplt ended as shutdown_type, and that a value already set is kept (#3230).
func TestRecordOpenCodeSessionsSetsShutdownType(t *testing.T) {
	orig := telemetryRecorder
	t.Cleanup(func() { telemetryRecorder = orig })
	rec := &sessionRecorder{}
	telemetryRecorder = rec

	recordOpenCodeSessions([]telemetry.CopilotSession{{}, {ShutdownType: "routine"}},
		exec.Command("/bin/sh", "-c", "exit 1").Run())
	if len(rec.got) != 2 || rec.got[0].ShutdownType != "exit_1" || rec.got[1].ShutdownType != "routine" {
		t.Fatalf("recorded %+v, want shutdown types exit_1 and routine", rec.got)
	}
}
