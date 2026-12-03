package provider

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/agentpakke"
	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/telemetry"
	"github.com/navikt/copilot/cli/nav-pilot/internal/testhome"
)

// stagedFixturePakke mirrors the shape of grillmester's manifest as the
// contract requires it after the WP7 roster correction: defaultModel
// "inherit", defaultContext "full", two payload contexts, and a roster on each
// *payload* rather than on the client entry. The rosters are the real ones —
// the full payloads lead with grillmester, both focused payloads ship only
// barista and grill-inspektor (#437, comment 5437575432) — which is exactly
// why a client-level roster could not answer for both. WP6 replaces the
// fixture with the vendored real manifest at the new pinned SHA.
//
// The client-level PrimaryAgents is left deliberately wrong here: it is the
// old, full-context-only list, and no staged assertion in this file may match
// it for the focused context. A fallback would show up as barista turning back
// into grillmester.
func stagedFixturePakke() *agentpakke.Manifest {
	entry := func() agentpakke.ClientEntry {
		return agentpakke.ClientEntry{
			PrimaryAgents:  []string{"grillmester", "barista", "designer", "doctor-who"},
			DefaultModel:   agentpakke.InheritModel,
			DefaultContext: "full",
			Payloads: map[string]agentpakke.Payload{
				"full": {
					Path:          "plugin",
					PrimaryAgents: []string{"grillmester", "barista", "designer", "doctor-who"},
				},
				"focused": {
					Path:          "targets/copilot-cli-focused-v1",
					PrimaryAgents: []string{"barista", "grill-inspektor"},
				},
			},
		}
	}
	return &agentpakke.Manifest{
		ContractVersion: "1",
		Name:            "grillmester",
		Clients: map[string]agentpakke.ClientEntry{
			"copilot":  entry(),
			"opencode": entry(),
			"pi":       entry(),
		},
	}
}

func buildStagedSpec(t *testing.T, client string, r domain.ResolvedConfig, s StagedLaunch) cpltLaunch {
	t.Helper()
	var (
		spec cpltLaunch
		err  error
	)
	switch client {
	case "opencode":
		spec, err = buildStagedOpenCodeSpec(r, s)
	case "pi":
		spec, err = buildStagedPiSpec(r, s)
	default:
		spec, err = buildStagedCopilotSpec(r, s)
	}
	if err != nil {
		t.Fatalf("building staged %s spec: %v", client, err)
	}
	return spec
}

// openCodeBinding is an opencode spec's agent arguments with the TUI's
// default_agent and model, which opencode 2 takes in OPENCODE_CONFIG_CONTENT
// (openCodeV2Args), put back in front as --agent and --model.
func openCodeBinding(spec cpltLaunch) []string {
	var cfg struct {
		DefaultAgent string `json:"default_agent"`
		Model        string `json:"model"`
	}
	_ = json.Unmarshal([]byte(telemetry.LookupEnvValue(spec.env, openCodeConfigContentEnv)), &cfg)
	var out []string
	if cfg.DefaultAgent != "" {
		out = append(out, "--agent", cfg.DefaultAgent)
	}
	if cfg.Model != "" {
		out = append(out, "--model", cfg.Model)
	}
	return append(out, spec.agentArgs...)
}

// TestStagedLaunchSpecs is the four-scenario invocation table: the two clients
// times the two payload contexts a Tier 2 agentpakke declares.
//
// Every expected value is transcribed from the reference launcher, grillmester
// at 3573b93cc8b7568516117263562d073cae9ee7fc, scripts/grillmester.py
// build_launch_command:
//
//	line 663       --no-audit, first in the cplt vector, before --agent
//	line 664-665   cplt --agent <client>
//	line 668-669   --allow-read <payload>   (payload = plugin for copilot,
//	               opencode_target for opencode; both clients read exactly the
//	               one staged tree)
//	line 673       OPENCODE_CONFIG_DIR=<payload>       (opencode only)
//	line 674       --pass-env OPENCODE_CONFIG_DIR      (opencode only)
//	line 687       the "--" separator
//	line 698-699   opencode client args, no forwarded arguments: --agent <agent>
//	line 700-701   opencode client args, "run …": run --agent <agent> …
//	line 702-703   opencode client args, another opencode subcommand: forwarded
//	               unchanged, with no --agent bound to it
//	line 704       opencode client args, anything else: --agent <agent> …
//	line 679-684   copilot client args: --plugin-dir <plugin> --agent grillmester:<agent>
//
// The persona itself is not transcribed from the reference: it is the first
// entry of the launched context's own primaryAgents roster (WP7), which is why
// the two focused rows expect barista where the full rows expect grillmester.
//
// Not in these specs: --project-dir (lines 666-667). launchViaCplt adds it to
// every launch at exec time, since it reads the working directory
// (TestLaunchViaCpltPassesProjectDir). No --model either: the fixture declares "inherit", and the reference
// forwards no model at all.
func TestStagedLaunchSpecs(t *testing.T) {
	// No user opencode config: opencode 2 would pass it as OPENCODE_CONFIG.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })

	fullDir := filepath.Join(t.TempDir(), "grillmester-copilot-full-abc123")
	focusedDir := filepath.Join(t.TempDir(), "grillmester-opencode-focused-def456")

	tests := []struct {
		name          string
		client        string
		staged        StagedLaunch
		extraArgs     []string
		wantCpltAgent string
		wantCpltArgs  []string
		wantAgentArgs []string
		wantConfigDir string // OPENCODE_CONFIG_DIR, "" when it must be unset
	}{
		{
			name:          "copilot/full",
			client:        "copilot",
			staged:        StagedLaunch{Dir: fullDir, PakkeName: "grillmester", Context: "full"},
			wantCpltAgent: "copilot",
			wantCpltArgs:  []string{"--allow-read", fullDir},
			wantAgentArgs: []string{"--plugin-dir", fullDir, "--agent", "grillmester:grillmester"},
		},
		{
			// The focused payload ships no grillmester agent: its roster is
			// barista first, so the persona is grillmester:barista.
			name:          "copilot/focused",
			client:        "copilot",
			staged:        StagedLaunch{Dir: focusedDir, PakkeName: "grillmester", Context: "focused"},
			wantCpltAgent: "copilot",
			wantCpltArgs:  []string{"--allow-read", focusedDir},
			wantAgentArgs: []string{"--plugin-dir", focusedDir, "--agent", "grillmester:barista"},
		},
		{
			name:          "opencode/full",
			client:        "opencode",
			staged:        StagedLaunch{Dir: fullDir, PakkeName: "grillmester", Context: "full"},
			wantCpltAgent: "opencode",
			wantCpltArgs:  []string{"--allow-read", fullDir, "--pass-env", "OPENCODE_CONFIG_DIR"},
			wantAgentArgs: []string{"--agent", "grillmester"},
			wantConfigDir: fullDir,
		},
		{
			// Same for opencode: the focused roster's first element wins.
			name:          "opencode/focused",
			client:        "opencode",
			staged:        StagedLaunch{Dir: focusedDir, PakkeName: "grillmester", Context: "focused"},
			wantCpltAgent: "opencode",
			wantCpltArgs:  []string{"--allow-read", focusedDir, "--pass-env", "OPENCODE_CONFIG_DIR"},
			wantAgentArgs: []string{"--agent", "barista"},
			wantConfigDir: focusedDir,
		},
		{
			// Reference lines 700-701: "run" keeps its leading position and the
			// agent is bound after it.
			name:          "opencode/run reorders the agent binding",
			client:        "opencode",
			staged:        StagedLaunch{Dir: fullDir, PakkeName: "grillmester", Context: "full"},
			extraArgs:     []string{"run", "hi"},
			wantCpltAgent: "opencode",
			wantCpltArgs:  []string{"--allow-read", fullDir, "--pass-env", "OPENCODE_CONFIG_DIR"},
			wantAgentArgs: []string{"run", "--agent", "grillmester", "hi"},
			wantConfigDir: fullDir,
		},
		{
			// Reference lines 702-703: a bare opencode subcommand is not a
			// session entry point, so no --agent may be bound to it.
			name:          "opencode/subcommand takes no agent binding",
			client:        "opencode",
			staged:        StagedLaunch{Dir: fullDir, PakkeName: "grillmester", Context: "full"},
			extraArgs:     []string{"auth", "login"},
			wantCpltAgent: "opencode",
			wantCpltArgs:  []string{"--allow-read", fullDir, "--pass-env", "OPENCODE_CONFIG_DIR"},
			wantAgentArgs: []string{"auth", "login"},
			wantConfigDir: fullDir,
		},
		{
			// Reference line 704: anything that is not a subcommand is session
			// arguments, which follow the agent binding.
			name:          "opencode/flags follow the agent binding",
			client:        "opencode",
			staged:        StagedLaunch{Dir: fullDir, PakkeName: "grillmester", Context: "full"},
			extraArgs:     []string{"--port", "4096"},
			wantCpltAgent: "opencode",
			wantCpltArgs:  []string{"--allow-read", fullDir, "--pass-env", "OPENCODE_CONFIG_DIR"},
			wantAgentArgs: []string{"--agent", "grillmester", "--port", "4096"},
			wantConfigDir: fullDir,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// AskUser: true keeps the copilot flag tail empty, so the vector is
			// exactly the reference shape; the tail itself is pinned below.
			r := domain.ResolvedConfig{Client: tt.client, AskUser: true, ExtraArgs: tt.extraArgs}
			spec := buildStagedSpec(t, tt.client, r, tt.staged)

			if spec.agent != tt.wantCpltAgent {
				t.Errorf("cplt --agent = %q, want %q", spec.agent, tt.wantCpltAgent)
			}
			if !slices.Equal(spec.cpltArgs, tt.wantCpltArgs) {
				t.Errorf("cpltArgs\n got: %q\nwant: %q", spec.cpltArgs, tt.wantCpltArgs)
			}
			// Reference line 663: every staged launch leads with --no-audit,
			// before --agent, because cplt's parent-side audit can execute
			// repository-controlled Git helpers outside the sandbox.
			if argv := cpltArgv(spec); len(argv) == 0 || argv[0] != "--no-audit" {
				t.Errorf("cplt vector must lead with --no-audit\n got: %q", argv)
			}
			got := spec.agentArgs
			if tt.client == "opencode" {
				got = openCodeBinding(spec)
			}
			if !slices.Equal(got, tt.wantAgentArgs) {
				t.Errorf("agentArgs\n got: %q\nwant: %q", got, tt.wantAgentArgs)
			}
			if got := telemetry.LookupEnvValue(spec.env, "OPENCODE_CONFIG_DIR"); got != tt.wantConfigDir {
				t.Errorf("OPENCODE_CONFIG_DIR = %q, want %q", got, tt.wantConfigDir)
			}
			if !strings.Contains(spec.messageSuffix, tt.staged.Context) {
				t.Errorf("message suffix %q should name the payload context", spec.messageSuffix)
			}
		})
	}
}

// TestStagedLaunchModel pins the F1 manifest-default-model half: "inherit"
// forwards no --model (as the reference does), a concrete manifest default is
// forwarded, and a user pin always wins.
func TestStagedLaunchModel(t *testing.T) {
	t.Cleanup(func() { SetActivePakke(nil) })
	staged := StagedLaunch{Dir: "/staged/x", PakkeName: "grillmester", Context: "full"}

	concrete := func(model string) *agentpakke.Manifest {
		m := stagedFixturePakke()
		for id, entry := range m.Clients {
			entry.DefaultModel = model
			m.Clients[id] = entry
		}
		return m
	}

	tests := []struct {
		name       string
		pakke      *agentpakke.Manifest
		userModel  string
		wantOpen   []string
		wantCopilo []string
	}{
		{
			name:       "inherit forwards no model",
			pakke:      stagedFixturePakke(),
			wantOpen:   []string{"--agent", "grillmester"},
			wantCopilo: []string{"--plugin-dir", staged.Dir, "--agent", "grillmester:grillmester"},
		},
		{
			name:     "manifest default model is forwarded",
			pakke:    concrete("github-copilot/claude-opus-5"),
			wantOpen: []string{"--agent", "grillmester", "--model", "github-copilot/claude-opus-5"},
			// copilot does not know the github-copilot/ prefix, so it is dropped.
			wantCopilo: []string{"--plugin-dir", staged.Dir, "--agent", "grillmester:grillmester", "--model", "claude-opus-5"},
		},
		{
			name:       "user pin wins over the manifest default",
			pakke:      concrete("github-copilot/claude-opus-5"),
			userModel:  "gpt-5.5",
			wantOpen:   []string{"--agent", "grillmester", "--model", "github-copilot/gpt-5.5"},
			wantCopilo: []string{"--plugin-dir", staged.Dir, "--agent", "grillmester:grillmester", "--model", "gpt-5.5"},
		},
		{
			// A pakke that still declares the legacy alias (Nav's own did,
			// before this was found) must not forward it to opencode as-is.
			name:       "legacy github-copilot/auto declaration is normalized for opencode",
			pakke:      concrete("github-copilot/auto"),
			wantOpen:   []string{"--agent", "grillmester"},
			wantCopilo: []string{"--plugin-dir", staged.Dir, "--agent", "grillmester:grillmester", "--model", "auto"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetActivePakke(tt.pakke)
			r := domain.ResolvedConfig{AskUser: true, Model: tt.userModel}

			if got := openCodeBinding(buildStagedSpec(t, "opencode", r, staged)); !slices.Equal(got, tt.wantOpen) {
				t.Errorf("opencode agentArgs\n got: %q\nwant: %q", got, tt.wantOpen)
			}
			if got := buildStagedSpec(t, "copilot", r, staged).agentArgs; !slices.Equal(got, tt.wantCopilo) {
				t.Errorf("copilot agentArgs\n got: %q\nwant: %q", got, tt.wantCopilo)
			}
		})
	}
}

// TestStagedLaunchForwardsResolvedConfig pins the rest of each client's tail:
// copilot reuses the shared resolved-flag helper (the same one BuildCopilotArgs
// emits, so the golden legacy vectors stay valid), opencode keeps mapping plan
// mode to its built-in plan agent, and both append ExtraArgs last.
func TestStagedLaunchForwardsResolvedConfig(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })
	staged := StagedLaunch{Dir: "/staged/x", PakkeName: "grillmester", Context: "full"}

	r := domain.ResolvedConfig{
		Mode:            "autopilot",
		ReasoningEffort: "high",
		ContextTier:     "large",
		AllowAllTools:   true,
		AskUser:         false,
		LogLevel:        "debug",
		ExtraArgs:       []string{"-p", "hei"},
	}
	want := []string{
		"--plugin-dir", staged.Dir,
		"--agent", "grillmester:grillmester",
		"--mode", "autopilot",
		"--effort", "high",
		"--context", "large",
		"--allow-all-tools",
		"--no-ask-user",
		"--log-level", "debug",
		"-p", "hei",
	}
	if got := buildStagedSpec(t, "copilot", r, staged).agentArgs; !slices.Equal(got, want) {
		t.Errorf("copilot agentArgs\n got: %q\nwant: %q", got, want)
	}

	plan := domain.ResolvedConfig{Mode: "plan", AskUser: true, ExtraArgs: []string{"--foo"}}
	wantPlan := []string{"--agent", "plan", "--foo"}
	if got := openCodeBinding(buildStagedSpec(t, "opencode", plan, staged)); !slices.Equal(got, wantPlan) {
		t.Errorf("opencode agentArgs (plan mode)\n got: %q\nwant: %q", got, wantPlan)
	}
}

// TestStagedCopilotRequiresCplt pins the decision that a staged copilot launch
// never falls back to a plain, unsandboxed copilot binary.
func TestStagedCopilotRequiresCplt(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })

	// A PATH with a plain `copilot` that is not cplt: the legacy path would
	// launch it, the staged path must refuse.
	dir := t.TempDir()
	if err := testhome.WriteExec(filepath.Join(dir, "copilot"), "#!/bin/sh\necho copilot 1.2.3\n"); err != nil {
		t.Fatalf("writing fake copilot: %v", err)
	}
	t.Setenv("PATH", dir)

	err := LaunchCopilotStaged(domain.ResolvedConfig{Client: "copilot", AskUser: true},
		StagedLaunch{Dir: dir, PakkeName: "grillmester", Context: "full"})
	if err == nil {
		t.Fatal("LaunchCopilotStaged must refuse to launch without cplt")
	}
	// The command is whichever installs cplt on the machine the test runs on:
	// apt on a Debian runner, brew elsewhere. The brew string alone held only
	// while the emptied PATH hid /usr/bin/dpkg-query from the platform check.
	// The expectation is derived from the environment, not from PkgForInstall,
	// so a wrong or empty hint cannot define the test's answer.
	want := "brew install navikt/tap/cplt"
	if _, statErr := os.Stat("/usr/bin/dpkg-query"); runtime.GOOS == "linux" && statErr == nil {
		want = "sudo apt install cplt"
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error should name the install command %q, got: %v", want, err)
	}
}

// TestStagedCopilotHonorsRestrictiveAuthMode pins that the staged Tier 2
// copilot launch applies copilot_auth_mode the same way the legacy path does:
// env_only fails closed instead of launching cplt and letting it fall back to
// `gh auth token`.
func TestStagedCopilotHonorsRestrictiveAuthMode(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })
	stubProbes(t, okCplt, nil, "", nil)

	dir := t.TempDir()
	marker := filepath.Join(dir, "cplt-launched")
	if err := testhome.WriteExec(filepath.Join(dir, "cplt"), "#!/bin/sh\necho launched > \""+marker+"\"\n"); err != nil {
		t.Fatalf("writing fake cplt: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("COPILOT_GITHUB_TOKEN", "")

	err := LaunchCopilotStaged(
		domain.ResolvedConfig{Client: "copilot", AskUser: true, CopilotAuthMode: "env_only"},
		StagedLaunch{Dir: dir, PakkeName: "grillmester", Context: "full"})
	if err == nil || !strings.Contains(err.Error(), "copilot_auth_mode=env_only") {
		t.Fatalf("expected env_only refusal, got %v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("cplt must not launch for env_only without a token")
	}
}

// TestStagedSpecRequiresDeclaredPrimary covers call-site drift: a pakke that
// does not declare the client fails loudly instead of passing --agent "".
func TestStagedSpecRequiresDeclaredPrimary(t *testing.T) {
	t.Cleanup(func() { SetActivePakke(nil) })
	SetActivePakke(&agentpakke.Manifest{Name: "empty", Clients: map[string]agentpakke.ClientEntry{}})

	staged := StagedLaunch{Dir: "/staged/x", PakkeName: "empty", Context: "full"}
	if _, err := buildStagedCopilotSpec(domain.ResolvedConfig{}, staged); err == nil {
		t.Error("buildStagedCopilotSpec must fail when the pakke declares no copilot primary")
	}
	if _, err := buildStagedOpenCodeSpec(domain.ResolvedConfig{}, staged); err == nil {
		t.Error("buildStagedOpenCodeSpec must fail when the pakke declares no opencode primary")
	}
}

// TestStagedSpecDoesNotFallBackToClientRoster pins the WP7 rule that the
// payload roster has no fallback: a client entry with a perfectly good
// client-level primaryAgents, launched for a context it declares no payload
// for, must refuse rather than launch the client-level persona against a tree
// that may not ship it. The schema makes this unreachable for a loaded
// manifest; this is the code-level guard behind it.
func TestStagedSpecDoesNotFallBackToClientRoster(t *testing.T) {
	t.Cleanup(func() { SetActivePakke(nil) })
	SetActivePakke(&agentpakke.Manifest{
		Name: "grillmester",
		Clients: map[string]agentpakke.ClientEntry{
			"copilot": {
				PrimaryAgents: []string{"grillmester"},
				Payloads:      map[string]agentpakke.Payload{"full": {Path: "plugin", PrimaryAgents: []string{"grillmester"}}},
			},
			"opencode": {
				PrimaryAgents: []string{"grillmester"},
				Payloads:      map[string]agentpakke.Payload{"full": {Path: "plugin", PrimaryAgents: []string{"grillmester"}}},
			},
		},
	})

	staged := StagedLaunch{Dir: "/staged/x", PakkeName: "grillmester", Context: "focused"}
	for _, tc := range []struct {
		client string
		build  func(domain.ResolvedConfig, StagedLaunch) (cpltLaunch, error)
	}{
		{"copilot", buildStagedCopilotSpec},
		{"opencode", buildStagedOpenCodeSpec},
	} {
		spec, err := tc.build(domain.ResolvedConfig{}, staged)
		if err == nil {
			t.Errorf("%s: undeclared context launched %q instead of failing", tc.client, spec.agentArgs)
			continue
		}
		if !strings.Contains(err.Error(), "focused") {
			t.Errorf("%s: error should name the context, got: %v", tc.client, err)
		}
	}
}

func TestLaunchOpenCodeStagedRefusesOpenCode1(t *testing.T) {
	isolateHome(t)
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })
	versionCache.Clear()
	t.Cleanup(versionCache.Clear)

	binDir := t.TempDir()
	if err := testhome.WriteExec(filepath.Join(binDir, "opencode"), "#!/bin/sh\necho 1.18.35\n"); err != nil {
		t.Fatal(err)
	}
	if err := testhome.WriteExec(filepath.Join(binDir, "cplt"), "#!/bin/sh\n: > \"${0%/*}/cplt-ran\"\n"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	r := domain.ResolvedConfig{Client: "opencode", Source: t.TempDir()}
	s := StagedLaunch{Dir: t.TempDir(), PakkeName: "grillmester", Context: "full"}
	err := LaunchOpenCodeStaged(r, s)
	if err == nil || !strings.Contains(err.Error(), "opencode 1.18.35 is no longer supported") ||
		!strings.Contains(err.Error(), OpenCode2InstallHint()) {
		t.Errorf("LaunchOpenCodeStaged() = %v, want OpenCode 1 refusal with install hint", err)
	}
	if _, err := os.Stat(filepath.Join(binDir, "cplt-ran")); !os.IsNotExist(err) {
		t.Errorf("cplt invocation marker must not exist, stat returned %v", err)
	}
}

// TestStagedOpenCodeLeavesSharedConfigAlone is the G2 no-regression pin: the
// staged opencode path must not read-modify-write the user's shared
// ~/.config/opencode/opencode.json the way LaunchOpenCode does via
// EnsureOpenCodeConfig / EnsureOpenCodeNavContext.
func TestStagedOpenCodeLeavesSharedConfigAlone(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })

	configDir := t.TempDir()
	sentinelPath := filepath.Join(configDir, "opencode.json")
	sentinel := []byte(`{"theme":"mine"}`)
	if err := os.WriteFile(sentinelPath, sentinel, 0o600); err != nil {
		t.Fatalf("writing sentinel config: %v", err)
	}
	ConfigPathOverride = sentinelPath
	NavContextDirOverride = configDir
	t.Cleanup(func() { ConfigPathOverride, NavContextDirOverride = "", "" })

	staged := StagedLaunch{Dir: t.TempDir(), PakkeName: "grillmester", Context: "full"}
	buildStagedSpec(t, "opencode", domain.ResolvedConfig{Client: "opencode"}, staged)

	// The launcher too, all the way to the exec. A PATH carrying opencode but
	// no cplt gets it past its own lookup — which is where the legacy path does
	// its config work — and stops it at launchViaCplt instead.
	binDir := t.TempDir()
	if err := testhome.WriteExec(filepath.Join(binDir, "opencode"), "#!/bin/sh\nexit 0\n"); err != nil {
		t.Fatalf("writing fake opencode: %v", err)
	}
	// The pre-seed of <config dir>/.gitignore must not land in the real
	// ~/.config/opencode (#565).
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PATH", binDir)
	if err := LaunchOpenCodeStaged(domain.ResolvedConfig{Client: "opencode"}, staged); err == nil {
		t.Fatal("LaunchOpenCodeStaged should fail without cplt on PATH")
	}

	got, err := os.ReadFile(sentinelPath)
	if err != nil {
		t.Fatalf("reading sentinel config back: %v", err)
	}
	if string(got) != string(sentinel) {
		t.Errorf("staged launch modified the shared opencode config:\n got: %s\nwant: %s", got, sentinel)
	}

	// And it must not create the file when the user has none.
	absent := filepath.Join(t.TempDir(), "nested", "opencode.json")
	ConfigPathOverride = absent
	buildStagedSpec(t, "opencode", domain.ResolvedConfig{Client: "opencode"}, staged)
	if _, err := os.Stat(absent); !os.IsNotExist(err) {
		t.Errorf("staged launch created %s; it must never touch the shared config", absent)
	}
}

func TestStagedOpenCodeVariant(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })
	staged := StagedLaunch{Dir: "/staged/x", PakkeName: "grillmester", Context: "full"}
	for _, tt := range []struct {
		name  string
		extra []string
		want  []string
	}{
		{"TUI", nil, []string{"--agent", "grillmester"}},
		// opencode 2 has no --variant without a model, and no --pure.
		{"run", []string{"run", "hello"}, []string{"run", "--agent", "grillmester", "hello"}},
		{"pure run", []string{"--pure", "run", "hello"}, []string{"run", "--agent", "grillmester", "hello"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec := buildStagedSpec(t, "opencode", domain.ResolvedConfig{ReasoningEffort: "low", ExtraArgs: tt.extra}, staged)
			if got := openCodeBinding(spec); !slices.Equal(got, tt.want) {
				t.Errorf("agentArgs = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestOpenCodeDefaultModelFollowsPakke covers the WP2 review finding that the
// provider's advertised default and the launch fallback could disagree.
func TestOpenCodeDefaultModelFollowsPakke(t *testing.T) {
	t.Cleanup(func() { SetActivePakke(nil) })

	SetActivePakke(&agentpakke.Manifest{
		Name:    "grillmester",
		Clients: map[string]agentpakke.ClientEntry{"opencode": {PrimaryAgents: []string{"grillmester"}, DefaultModel: "github-copilot/claude-opus-5"}},
	})
	if got := (openCodeProvider{}).DefaultModel(); got != "github-copilot/claude-opus-5" {
		t.Errorf("DefaultModel() = %q, want the active pakke's declaration", got)
	}

	SetActivePakke(&agentpakke.Manifest{
		Name:    "grillmester",
		Clients: map[string]agentpakke.ClientEntry{"opencode": {PrimaryAgents: []string{"grillmester"}, DefaultModel: agentpakke.InheritModel}},
	})
	if got := (openCodeProvider{}).DefaultModel(); got != "" {
		t.Errorf("DefaultModel() under an inherit pakke = %q, want \"\" (opencode picks its own default)", got)
	}
	if got := ToOpenCodeModel(""); got != "" {
		t.Errorf("ToOpenCodeModel(\"\") under an inherit pakke = %q, want \"\"", got)
	}
}

// TestGoldenCpltArgvWithCpltArgs pins the assembled vector when cpltArgs is
// non-empty: the sandbox flags belong *before* the "--" separator, where cplt
// reads them, and the client arguments after it. Without this the separator
// could drift past the sandbox grant and hand --allow-read to the client.
func TestGoldenCpltArgvWithCpltArgs(t *testing.T) {
	spec := cpltLaunch{
		agent:     "opencode",
		cpltArgs:  []string{"--allow-read", "/staged/x", "--pass-env", "OPENCODE_CONFIG_DIR"},
		agentArgs: []string{"--agent", "grillmester", "-p", "hei"},
	}
	want := []string{
		"--agent", "opencode",
		"--allow-read", "/staged/x",
		"--pass-env", "OPENCODE_CONFIG_DIR",
		"--",
		"--agent", "grillmester", "-p", "hei",
	}
	if got := cpltArgv(spec); !slices.Equal(got, want) {
		t.Errorf("cpltArgv\n got: %q\nwant: %q", got, want)
	}

	// And with no agent arguments the separator is still the last element, so
	// the sandbox flags cannot slide behind it.
	copilot := cpltLaunch{agent: "copilot", cpltArgs: []string{"--allow-read", "/staged/x"}}
	wantCopilot := []string{"--agent", "copilot", "--allow-read", "/staged/x", "--"}
	if got := cpltArgv(copilot); !slices.Equal(got, wantCopilot) {
		t.Errorf("cpltArgv(copilot)\n got: %q\nwant: %q", got, wantCopilot)
	}
}

// TestStagedCopilotDoesNotInjectUserInstructions pins that a staged Tier 2
// session is not silently given the user's own ~/.copilot content: the pakke
// author never tested against it, and no manifest field declares that the pakke
// accepts it (see pakkeAcceptsUserContext). The legacy launch still injects it.
func TestStagedCopilotDoesNotInjectUserInstructions(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })

	home := t.TempDir()
	instructions := filepath.Join(home, ".copilot", ".github", "instructions")
	if err := os.MkdirAll(instructions, 0o755); err != nil {
		t.Fatalf("creating user instructions: %v", err)
	}
	if err := os.WriteFile(filepath.Join(instructions, "nav.instructions.md"), []byte("# nav\n"), 0o600); err != nil {
		t.Fatalf("writing user instruction: %v", err)
	}
	t.Setenv("HOME", home)
	t.Setenv("COPILOT_CUSTOM_INSTRUCTIONS_DIRS", "")

	const key = "COPILOT_CUSTOM_INSTRUCTIONS_DIRS"
	if got := telemetry.LookupEnvValue(CopilotEnv(""), key); got == "" {
		t.Fatalf("precondition: the legacy copilot launch should inject %s for this HOME", key)
	}

	staged := StagedLaunch{Dir: t.TempDir(), PakkeName: "grillmester", Context: "full"}
	spec := buildStagedSpec(t, "copilot", domain.ResolvedConfig{Client: "copilot", AskUser: true}, staged)
	if got := telemetry.LookupEnvValue(spec.env, key); got != "" {
		t.Errorf("staged copilot launch injected %s = %q; a pakke gets the user's own context only when it declares that it accepts it", key, got)
	}
}

// TestStagedLaunchRejectsReservedClientArguments pins the guard transcribed
// from the reference launcher's _reject_reserved_arguments (grillmester.py
// lines 633-643 at 3573b93cc8b7568516117263562d073cae9ee7fc):
//
//	line 633-636  client --agent        both clients
//	line 637-640  client --project-dir  both clients
//	line 641-643  client --plugin-dir   copilot only
//
// These select what the session runs, which on a Tier 2 launch is fixed by the
// digest-verified payload. Without the guard,
// `nav-pilot --client copilot -- --plugin-dir /tmp/unverified` appends an
// unverified plugin directory to a verified session.
//
// Both spellings the reference accepts are covered: "--opt value" and
// "--opt=value" (_contains_option, lines 602-603).
func TestStagedLaunchRejectsReservedClientArguments(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })

	staged := StagedLaunch{Dir: t.TempDir(), PakkeName: "grillmester", Context: "full"}

	tests := []struct {
		name      string
		client    string
		extraArgs []string
		wantErr   string
	}{
		{name: "copilot --agent", client: "copilot", extraArgs: []string{"--agent", "other"}, wantErr: "--agent"},
		{name: "copilot --agent=", client: "copilot", extraArgs: []string{"--agent=other"}, wantErr: "--agent"},
		{name: "copilot --project-dir", client: "copilot", extraArgs: []string{"--project-dir", "/tmp"}, wantErr: "--project-dir"},
		{name: "copilot --plugin-dir", client: "copilot", extraArgs: []string{"--plugin-dir", "/tmp/unverified"}, wantErr: "--plugin-dir"},
		{name: "copilot --plugin-dir=", client: "copilot", extraArgs: []string{"--plugin-dir=/tmp/unverified"}, wantErr: "--plugin-dir"},
		{name: "opencode --agent", client: "opencode", extraArgs: []string{"--agent", "other"}, wantErr: "--agent"},
		{name: "opencode --project-dir", client: "opencode", extraArgs: []string{"--project-dir", "/tmp"}, wantErr: "--project-dir"},
		// Even behind an opencode subcommand, which openCodeClientArgs
		// forwards unchanged: the reference rejects before it dispatches.
		{name: "opencode run --agent", client: "opencode", extraArgs: []string{"run", "--agent", "other"}, wantErr: "--agent"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := domain.ResolvedConfig{Client: tt.client, ExtraArgs: tt.extraArgs}
			var err error
			if tt.client == "opencode" {
				_, err = buildStagedOpenCodeSpec(r, staged)
			} else {
				_, err = buildStagedCopilotSpec(r, staged)
			}
			if err == nil {
				t.Fatalf("%v must be refused, not silently accepted", tt.extraArgs)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error should name %s, got: %v", tt.wantErr, err)
			}
		})
	}
}

// TestOpenCodeAcceptsPluginDir: --plugin-dir is a copilot flag, so the
// per-client rule of the reference (line 641, `client == "copilot"`) must not
// be flattened into a single list for both clients.
func TestOpenCodeAcceptsPluginDir(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })

	staged := StagedLaunch{Dir: t.TempDir(), PakkeName: "grillmester", Context: "full"}
	spec, err := buildStagedOpenCodeSpec(
		domain.ResolvedConfig{Client: "opencode", ExtraArgs: []string{"--plugin-dir", "/tmp/x"}}, staged)
	if err != nil {
		t.Fatalf("opencode --plugin-dir is not reserved: %v", err)
	}
	if !slices.Contains(spec.agentArgs, "--plugin-dir") {
		t.Errorf("forwarded argument dropped: %v", spec.agentArgs)
	}
}

// TestStagedOpenCodeSandboxAuto: sandbox autonomy passes opencode --auto (cplt
// is the boundary); conservative keeps opencode's own prompts.
func TestStagedOpenCodeSandboxAuto(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })
	staged := StagedLaunch{Dir: t.TempDir(), PakkeName: "grillmester", Context: "full"}
	for _, tc := range []struct {
		autonomy string
		allowAll bool
		want     bool
	}{
		{"sandbox", false, true},
		{"conservative", false, false},
		{"conservative", true, true}, // allow_all_tools still opts in
	} {
		spec, err := buildStagedOpenCodeSpec(domain.ResolvedConfig{Client: "opencode", Autonomy: tc.autonomy, AllowAllTools: tc.allowAll}, staged)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(spec.agentArgs, "--auto"); got != tc.want {
			t.Errorf("autonomy %s allowAll %v: --auto=%v, want %v (%v)", tc.autonomy, tc.allowAll, got, tc.want, spec.agentArgs)
		}
	}
}

// TestStagedPiSpec is the staged pi invocation vector, which the two-client
// table above cannot express: pi has no --agent, so its persona is a file the
// payload ships and the whole vector depends on what is on disk.
//
// The payload keeps the canonical agents/<name>.agent.md — a Tier 1
// materialization is what renames agents to <name>.md — and the lookup used to
// accept only the latter, so a staged launch silently lost its persona.
func TestStagedPiSpec(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })

	dir := filepath.Join(t.TempDir(), "grillmester-pi-full-abc123")
	persona := filepath.Join(dir, "agents", "grillmester.agent.md")
	mustWrite(t, persona, "---\nname: grillmester\n---\n\nGrill.\n")
	mustWrite(t, filepath.Join(dir, "skills", "grilling", "SKILL.md"), "# grilling\n")
	agentsMD := filepath.Join(dir, "AGENTS.md")
	mustWrite(t, agentsMD, "Instructions.\n")

	staged := StagedLaunch{Dir: dir, PakkeName: "grillmester", Context: "full"}
	// Artifacts first, then the model, then the user's own arguments.
	base := []string{
		"--skill", filepath.Join(dir, "skills"),
		"--append-system-prompt", persona,
		"--append-system-prompt", agentsMD,
	}
	with := func(extra ...string) []string { return append(slices.Clone(base), extra...) }

	tests := []struct {
		name string
		r    domain.ResolvedConfig
		want []string
	}{
		// The fixture declares "inherit", which forwards no --model at all.
		{"inherit forwards no model", domain.ResolvedConfig{}, base},
		{"normalized auto model forwards no model", domain.ResolvedConfig{Model: "auto"}, base},
		{"normalized legacy auto model forwards no model", domain.ResolvedConfig{Model: "github-copilot/auto"}, base},
		{"a user pin is mapped and forwarded", domain.ResolvedConfig{Model: "claude-sonnet-4.6"},
			with("--model", ToOpenCodeModel("claude-sonnet-4.6"))},
		{"forwarded arguments come last", domain.ResolvedConfig{ExtraArgs: []string{"--print", "hi"}},
			with("--print", "hi")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.r.Client = "pi"
			spec := buildStagedSpec(t, "pi", tt.r, staged)

			if spec.agent != "pi" {
				t.Errorf("cplt --agent = %q, want pi", spec.agent)
			}
			if want := []string{"--allow-read", dir}; !slices.Equal(spec.cpltArgs, want) {
				t.Errorf("cpltArgs\n got: %q\nwant: %q", spec.cpltArgs, want)
			}
			if argv := cpltArgv(spec); len(argv) == 0 || argv[0] != "--no-audit" {
				t.Errorf("cplt vector must lead with --no-audit\n got: %q", argv)
			}
			if !slices.Equal(spec.agentArgs, tt.want) {
				t.Errorf("agentArgs\n got: %q\nwant: %q", spec.agentArgs, tt.want)
			}
			if !strings.Contains(spec.messageSuffix, staged.Context) {
				t.Errorf("message suffix %q should name the payload context", spec.messageSuffix)
			}
		})
	}
}

func TestOpenCodeV2Args(t *testing.T) {
	for _, c := range []struct {
		in       []string
		want     string
		wantConf string
	}{
		{[]string{"--model", "github-copilot/m", "--agent", "nav", "--auto", "--log-level", "DEBUG"},
			"--auto --log-level debug", `{"default_agent":"nav","model":"github-copilot/m"}`},
		{[]string{"run", "--agent", "nav", "--model", "github-copilot/m", "--variant", "high", "hi"},
			"run --model github-copilot/m#high --agent nav hi", ""},
		{[]string{"--pure", "run", "--agent", "nav", "--variant", "high", "hi"},
			"run --agent nav hi", ""},
		{[]string{"mcp", "list", "--log-level", "WARN"}, "mcp list --log-level warn", ""},
		{[]string{"run", "--model", "github-copilot/m", "--", "--model", "x", "--pure"},
			"run --model github-copilot/m -- --model x --pure", ""},
	} {
		args, env := openCodeV2Args(c.in, nil)
		if got := strings.Join(args, " "); got != c.want {
			t.Errorf("%v: args = %q, want %q", c.in, got, c.want)
		}
		conf := ""
		if len(env) > 0 {
			conf = strings.TrimPrefix(env[0], openCodeConfigContentEnv+"=")
		}
		if conf != c.wantConf {
			t.Errorf("%v: config = %q, want %q", c.in, conf, c.wantConf)
		}
	}
}

func TestWithOpenCode2UserConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := openCodeConfigDir()
	mustWrite(t, filepath.Join(dir, "opencode.json"), `{"model":"mine/m"}`)
	mustWrite(t, filepath.Join(dir, "skills", "x", "SKILL.md"), "x")
	payload := t.TempDir()
	mustWrite(t, filepath.Join(payload, "opencode.json"), `{"permission":{"bash":"ask"},"plugin":["./p.js"]}`)

	env, err := withOpenCode2UserConfig(nil, payload)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(env, "\n")
	for _, want := range []string{
		"OPENCODE_CONFIG=" + filepath.Join(dir, "opencode.json"),
		`"skills":["` + filepath.Join(dir, "skills") + `"]`,
		`"permission":{"bash":"ask"}`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("env lacks %s:\n%s", want, all)
		}
	}
	if strings.Contains(all, "p.js") {
		t.Errorf("a payload path went into the content: %s", all)
	}
	// The user's own OPENCODE_CONFIG stays.
	env, err = withOpenCode2UserConfig([]string{"OPENCODE_CONFIG=/mine.json"}, payload)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(env, "OPENCODE_CONFIG=/mine.json") {
		t.Errorf("env = %v", env)
	}
}

// The payload's agents rank above a user agent of the same name only from
// OPENCODE_CONFIG_CONTENT, restated as opencode 2 reads them: key order kept,
// payload-relative {file:} paths made absolute, a mode file primary, native
// frontmatter under "agents" with the body as system, and files with {env:}
// or {file:} left out.
func TestWithOpenCode2UserConfigRestatesAgents(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	payload := t.TempDir()
	mustWrite(t, filepath.Join(payload, "opencode.json"), `{"permission":{"bash":{"git *":"allow","*":"deny"}},"agent":{"rev":{"prompt":"{file:./rev.txt}"}}}`)
	mustWrite(t, filepath.Join(payload, "agents", "grillmester.md"),
		"---\ndescription: \"probe: x\" # comment\nmode: primary\ntools:\n  read: true\n1: one\nhidden: True\npermission:\n  edit: deny\n  bash:\n    \"git *\": allow\n    \"*\": deny\n---\n\nPROMPT\n")
	mustWrite(t, filepath.Join(payload, "agents", "native.md"), "---\nmodel: p/m\nvariant: high\nsteps: 3\n---\nSYS\n")
	mustWrite(t, filepath.Join(payload, "agents", "secret.md"), "---\ndescription: x\n---\n{env:TOKEN}\n")
	mustWrite(t, filepath.Join(payload, "modes", "plan.md"), "---\nmode: subagent\n---\nPLAN\n")

	env, err := withOpenCode2UserConfig(nil, payload)
	if err != nil {
		t.Fatal(err)
	}
	env = withOpenCodeConfigContent(env, map[string]any{"share": "disabled"}) // a later policy merge keeps the order
	abs := filepath.ToSlash(filepath.Join(payload, "rev.txt"))
	want := `OPENCODE_CONFIG_CONTENT={"agent":{"rev":{"prompt":"{file:` + abs + `}"},` +
		`"grillmester":{"description":"probe: x","mode":"primary","tools":{"read":true},"1":"one","hidden":true,"permission":{"edit":"deny","bash":{"git *":"allow","*":"deny"}},"prompt":"PROMPT"}},` +
		`"agents":{"native":{"model":"p/m#high","steps":3,"system":"SYS"},"plan":{"mode":"primary","system":"PLAN"}},` +
		`"permission":{"bash":{"git *":"allow","*":"deny"}},"share":"disabled"}`
	if len(env) != 1 || env[0] != want {
		t.Fatalf("env = %q\nwant  %q", env, want)
	}
	// opencode takes the last matching rule (core/src/permission.ts findLast).
	if got := lastBashRule(t, strings.TrimPrefix(env[0], "OPENCODE_CONFIG_CONTENT="), "git status"); got != "deny" {
		t.Errorf("git status resolves to %q, want deny", got)
	}
}

// lastBashRule resolves a command against permission.bash as opencode does:
// rules in order, the last match winning. Only "*" and a trailing " *".
func lastBashRule(t *testing.T, content, cmd string) string {
	t.Helper()
	n, err := jsonNode([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	rules := nodeGet(nodeGet(n, "permission"), "bash")
	got := ""
	for i := 0; rules != nil && i+1 < len(rules.Content); i += 2 {
		pat := rules.Content[i].Value
		if pat == "*" || (strings.HasSuffix(pat, " *") && strings.HasPrefix(cmd, strings.TrimSuffix(pat, "*"))) {
			got = rules.Content[i+1].Value
		}
	}
	return got
}

// A markdown agent outranks the payload JSON's agent of its name, as opencode
// loads the directory's files after its config: merged into a native JSON
// agent, or replacing it when the file is a v1 agent.
func TestWithOpenCode2UserConfigMarkdownOutranksJSON(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	payload := t.TempDir()
	mustWrite(t, filepath.Join(payload, "opencode.json"), `{"agents":{"a":{"description":"json"},"b":{"description":"json","steps":2}}}`)
	mustWrite(t, filepath.Join(payload, "agents", "a.md"), "---\ntools:\n  read: true\n---\nA\n")
	mustWrite(t, filepath.Join(payload, "agents", "b.md"), "---\ndescription: md\n---\nB\n")
	env, err := withOpenCode2UserConfig(nil, payload)
	if err != nil {
		t.Fatal(err)
	}
	want := `OPENCODE_CONFIG_CONTENT={"agent":{"a":{"tools":{"read":true},"prompt":"A"}},"agents":{"b":{"description":"md","steps":2,"system":"B"}}}`
	if len(env) != 1 || env[0] != want {
		t.Errorf("env = %q\nwant  %q", env, want)
	}
}

// As opencode 2 parses agent files: an unquoted colon value retried as a
// block scalar, no frontmatter a native agent, and a v1 file opencode would
// reject left out without dropping the JSON agent of its name.
func TestWithOpenCode2UserConfigAgentFileEdges(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	payload := t.TempDir()
	mustWrite(t, filepath.Join(payload, "opencode.json"), `{"agents":{"bad":{"description":"json"}}}`)
	mustWrite(t, filepath.Join(payload, "agents", "colon.md"), "---\ndescription: Use when: things happen\n---\nC\n")
	mustWrite(t, filepath.Join(payload, "agents", "bare.md"), "just a prompt\n")
	mustWrite(t, filepath.Join(payload, "agents", "bad.md"), "---\ntools:\n  - read\n---\nX\n")
	mustWrite(t, filepath.Join(payload, "agents", "dup.md"), "---\ndescription: first\ndescription: last\n---\nD\n")
	env, err := withOpenCode2UserConfig(nil, payload)
	if err != nil {
		t.Fatal(err)
	}
	want := `OPENCODE_CONFIG_CONTENT={"agents":{"bad":{"description":"json"},"bare":{"system":"just a prompt"},"colon":{"description":"Use when: things happen","system":"C"},"dup":{"description":"last","system":"D"}}}`
	if len(env) != 1 || env[0] != want {
		t.Errorf("env = %q\nwant  %q", env, want)
	}
}

// cplt passes OPENCODE_CONFIG only when told to; on opencode 2 the user's
// config rides in it.
func TestStagedOpenCode2PassesOpenCodeConfig(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	mustWrite(t, filepath.Join(openCodeConfigDir(), "opencode.json"), `{}`)
	t.Cleanup(func() { SetActivePakke(nil); versionCache.Delete("opencode") })
	staged := StagedLaunch{Dir: t.TempDir(), PakkeName: "grillmester", Context: "full"}
	for ver, want := range map[string]bool{"opencode v2.0.24\n": true} {
		versionCache.Store("opencode", versionAnswer{ver, nil, time.Hour})
		spec, err := buildStagedOpenCodeSpec(domain.ResolvedConfig{Client: "opencode"}, staged)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(spec.cpltArgs, "OPENCODE_CONFIG"); got != want {
			t.Errorf("%q: cpltArgs = %v, want --pass-env OPENCODE_CONFIG: %v", ver, spec.cpltArgs, want)
		}
	}
}

// opencode 2's run has no --variant: one without --model is dropped, and says so.
func TestOpenCodeV2ArgsWarnsOnDroppedVariant(t *testing.T) {
	old := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	openCodeV2Args([]string{"run", "--variant", "high", "hi"}, nil)
	w.Close()
	os.Stderr = old
	b, _ := io.ReadAll(r)
	if !strings.Contains(string(b), "--variant high is not applied") {
		t.Errorf("stderr = %q", b)
	}
}

func TestWithOpenCode2UserConfigRejectsFileTraversalAndSymlink(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil); versionCache.Delete("opencode") })
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	mustWrite(t, secret, "secret")

	for _, ref := range []string{"{file:../secret.txt}", "{file:./link.txt}", "{file:/etc/passwd}"} {
		payload := t.TempDir()
		if err := os.Symlink(secret, filepath.Join(payload, "link.txt")); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(payload, "opencode.json"), `{"agent":{"bad":{"prompt":"`+ref+`"}}}`)

		if env, err := withOpenCode2UserConfig(nil, payload); err == nil {
			t.Errorf("%s: withOpenCode2UserConfig succeeded with env %q, want rejection", ref, env)
		}
		for _, ver := range []string{"opencode v2.0.24\n"} {
			versionCache.Store("opencode", versionAnswer{ver, nil, time.Hour})
			if spec, err := buildStagedOpenCodeSpec(domain.ResolvedConfig{Client: "opencode"}, StagedLaunch{
				Dir: payload, PakkeName: "grillmester", Context: "full",
			}); err == nil {
				t.Errorf("%s (%q): buildStagedOpenCodeSpec succeeded (%v), want rejection", ref, strings.TrimSpace(ver), spec.env)
			}
		}
	}
}
