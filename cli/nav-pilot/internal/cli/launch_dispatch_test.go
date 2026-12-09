package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	providerpkg "github.com/navikt/copilot/cli/nav-pilot/internal/provider"
	"github.com/navikt/copilot/cli/nav-pilot/internal/testhome"
)

// ─── launchPi ─────────────────────────────────────────────────────────────────

func TestLaunchPi_ReturnsErrorWhenPiNotInPath(t *testing.T) {
	// Empty PATH so exec.LookPath("pi") fails.
	t.Setenv("PATH", t.TempDir())
	err := launchPi(ResolvedConfig{Client: "pi"})
	if err == nil {
		t.Fatal("launchPi() must return a non-nil error when pi is not in PATH")
	}
}

func TestLaunchPi_ErrorMentionsPi(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := launchPi(ResolvedConfig{Client: "pi"})
	if err == nil {
		t.Fatal("launchPi() must return a non-nil error when pi is not in PATH")
	}
	if !strings.Contains(err.Error(), "pi") {
		t.Errorf("launchPi() error should mention 'pi', got: %v", err)
	}
}

// ─── launchClient ─────────────────────────────────────────────────────────────

func TestLaunchClient_Pi(t *testing.T) {
	// Empty PATH so pi is not resolvable and launch fails deterministically.
	t.Setenv("PATH", t.TempDir())
	err := launchClient(ResolvedConfig{Client: "pi"})
	if err == nil {
		t.Fatal("launchClient({Client:\"pi\"}) must return a non-nil error when pi is not in PATH")
	}
}

func TestLaunchClient_OpenCodeNotInPath(t *testing.T) {
	// Point PATH to an empty temp dir so exec.LookPath("opencode") fails.
	t.Setenv("PATH", t.TempDir())

	err := launchClient(ResolvedConfig{Client: "opencode", Mode: "default"})
	if err == nil {
		t.Fatal("launchClient(opencode) must return error when opencode is not in PATH")
	}
	if !strings.Contains(err.Error(), "opencode") {
		t.Errorf("expected 'opencode' in error message, got: %v", err)
	}
}

func TestLaunchClientRejectsNpmCopilotAlias(t *testing.T) {
	const probeEnv = "NAV_PILOT_TEST_NPM_COPILOT_PROBE"
	probe := os.Getenv(probeEnv)
	if probe == "" {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		// Start with an empty process-wide version cache for each probe.
		for _, probe := range []string{"session-id", "tier-1"} {
			t.Run(probe, func(t *testing.T) {
				cmd := exec.CommandContext(t.Context(), self, "-test.run=^TestLaunchClientRejectsNpmCopilotAlias$")
				cmd.Env = append(os.Environ(), probeEnv+"="+probe)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			})
		}
		return
	}

	isolatedConfig(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	marker := filepath.Join(dir, "probed")
	t.Setenv("PROBE_MARKER", marker)
	if err := testhome.WriteExec(filepath.Join(dir, "npm-loader.js"), "#!/bin/sh\n: > \"$PROBE_MARKER\"\necho 'GitHub Copilot CLI 1.0.81'\n"); err != nil {
		t.Fatal(err)
	}
	for _, link := range [][2]string{{"copilot", "npm-loader.js"}, {"cplt", "copilot"}} {
		if err := os.Symlink(link[1], filepath.Join(dir, link[0])); err != nil {
			t.Fatal(err)
		}
	}
	resolved := ResolvedConfig{Client: "copilot", ExtraArgs: []string{"-p", "hei"}}
	if probe == "tier-1" {
		// --continue leaves the session ID alone, so only compatibility can probe.
		resolved.ExtraArgs = []string{"--continue"}
		resolved.Source = "navikt/grillmester"
		src := &Source{Dir: pakkeSourceTree(t, tier1CompatManifestJSON), SHA: "def5678", Version: "dev", Repo: resolved.Source}
		if err := attachPakke(src); err != nil {
			t.Fatal(err)
		}
		stubResolveSource(t, src)
	}
	if err := launchClient(resolved); err == nil || !strings.Contains(err.Error(), providerpkg.ErrCpltMissing("Copilot").Error()) {
		t.Errorf("launchClient = %v, want the cplt install hint", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("npm-loader.js ran or its marker could not be checked: %v", err)
	}
}
