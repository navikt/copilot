package source

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/testhome"
)

// runPowerShell runs script's PowerShell command as Copilot does on Windows,
// on a machine whose Python does not default to UTF-8. python is the body of
// the `python` on PATH, or empty for none.
func runPowerShell(t *testing.T, python, script, stdin string) string {
	t.Helper()
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("no pwsh on the CI runner, so nothing runs the Windows hook command")
		}
		t.Skip("no pwsh")
	}
	bin := t.TempDir()
	if python != "" {
		if err := testhome.WriteExec(filepath.Join(bin, "python"), python); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(pwsh, "-NoProfile", "-NonInteractive", "-Command", HookPowerShell(script, false))
	// The C locale stands in for a Windows code page: Python reads stdin as
	// something other than UTF-8 unless told otherwise.
	cmd.Env = []string{"PATH=" + bin, "HOME=" + t.TempDir(), "LC_ALL=C", "PYTHONCOERCECLOCALE=0", "PYTHONUTF8=0",
		"POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off"}
	cmd.Stdin = strings.NewReader(stdin)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("hook exited %v, and Copilot denies the call on that: %s", err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// A gate that looks for a Norwegian word finds it only when Python reads the
// payload as UTF-8.
func TestHookPowerShellReadsUTF8(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate.py")
	body := "import sys\nprint('deny' if 'bl\\u00e5b\\u00e6r' in sys.stdin.read() else 'allow')\n"
	if err := os.WriteFile(gate, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	python := "#!/bin/sh\nexec '" + testhome.Python3(t) + "' \"$@\"\n"
	if out := runPowerShell(t, python, gate, `{"command":"echo blåbær"}`); out != "deny" {
		t.Errorf("gate answered %q, want deny", out)
	}
}

// Copilot denies the call when a preToolUse hook exits non-zero, so a missing
// or failing python must still end in exit 0, which runPowerShell checks.
func TestHookPowerShellAllowsWithoutPython(t *testing.T) {
	if out := runPowerShell(t, "", "gate.py", "{}"); out != "" {
		t.Errorf("no python: stdout %q, want nothing", out)
	}
	if out := runPowerShell(t, "#!/bin/sh\nexit 49\n", "gate.py", "{}"); out != "" {
		t.Errorf("failing python: stdout %q, want nothing", out)
	}
}

func TestHookPowerShellQuotesThePath(t *testing.T) {
	path := "Hans Kristian's ‘home’ $(1+1)/gate.py"
	echo := "#!/bin/sh\nfor a; do last=$a; done\nprintf '%s' \"$last\"\n"
	if got := runPowerShell(t, echo, path, "{}"); got != path {
		t.Errorf("python got %q, want %q", got, path)
	}
}

// Runs without pwsh, so a local run also notices a changed command.
func TestHookPowerShellCommand(t *testing.T) {
	want := "if (Get-Command python -ErrorAction SilentlyContinue) { python -X utf8 '.github/hooks/it''s.py' }; exit 0"
	if got := HookPowerShell(".github/hooks/it's.py", false); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// This command allows when python fails. A failClosed gate must not.
	if got := HookPowerShell("gate.py", true); got != "" {
		t.Errorf("a failClosed gate got a command that allows on failure: %s", got)
	}
}

// Copilot matches a pattern against the whole tool name, and the shell tool is
// called powershell on Windows. gh-poll-gate reads sh syntax only.
func TestShippedMatchersOnWindows(t *testing.T) {
	for name, want := range map[string]bool{"klarsprak-gate": true, "gh-poll-gate": false} {
		matcher := LoadHookMeta(filepath.Join("..", "..", "..", "..", "hooks", name+".py")).Matcher
		re := regexp.MustCompile("^(?:" + matcher + ")$")
		if !re.MatchString("bash") || re.MatchString("powershell") != want {
			t.Errorf("%s: matcher %q; want bash matched and powershell %v", name, matcher, want)
		}
	}
}
