package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/testhome"
)

const pinnedAgent = "---\nname: grillmester\ndescription: griller\nmodel: GPT-6 Sol\n---\n\nGrill.\n"

func envValue(env []string, key string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, key+"="); ok {
			return v
		}
	}
	return ""
}

// The user's model wins over the primary agent's pin on Copilot CLI by
// running a copy of the agent without the pin; with no user model the
// launch is the one it always was.
func TestCopilotUserModelBeatsAgentPin(t *testing.T) {
	home, _ := os.UserHomeDir()
	mustWrite(t, filepath.Join(home, ".copilot", "agents", "grillmester.agent.md"), pinnedAgent)
	project := t.TempDir()

	args := BuildCopilotArgs("cplt", domain.ResolvedConfig{Persona: "grillmester", Model: "gpt-6.1-sol", ProjectDir: project})
	if !slices.Contains(args, copilotSessionPlugin+":grillmester") || !slices.Contains(args, "--plugin-dir") {
		t.Fatalf("user model set: want the session copy of the agent, got %q", args)
	}
	copyFile := filepath.Join(home, ".copilot", copilotSessionPlugin, strconv.Itoa(os.Getpid()), "agents", "grillmester.agent.md")
	data, err := os.ReadFile(copyFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "model:") || !strings.Contains(string(data), "Grill.") || !strings.Contains(string(data), "description: griller") {
		t.Errorf("the copy must keep everything but the pin:\n%s", data)
	}

	// Control: no user model, the pinned agent runs as it is.
	args = BuildCopilotArgs("cplt", domain.ResolvedConfig{Persona: "grillmester", ProjectDir: project})
	if slices.Contains(args, "--plugin-dir") || !slices.Contains(args, "grillmester") {
		t.Errorf("no user model: want --agent grillmester and no plugin, got %q", args)
	}
}

func TestStagedCopilotUserModelBeatsAgentPin(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "agents", "grillmester.agent.md"), pinnedAgent)
	staged := StagedLaunch{Dir: dir, PakkeName: "grillmester", Context: "full"}

	spec := buildStagedSpec(t, "copilot", domain.ResolvedConfig{Model: "gpt-6.1-sol", AskUser: true}, staged)
	if !slices.Contains(spec.agentArgs, copilotSessionPlugin+":grillmester") {
		t.Errorf("user model set: want the session copy, got %q", spec.agentArgs)
	}
	if i := slices.Index(spec.cpltArgs, filepath.Join(os.Getenv("HOME"), ".copilot", copilotSessionPlugin, strconv.Itoa(os.Getpid()))); i < 1 || spec.cpltArgs[i-1] != "--allow-read" {
		t.Errorf("cplt must be allowed to read the session plugin: %q", spec.cpltArgs)
	}

	spec = buildStagedSpec(t, "copilot", domain.ResolvedConfig{AskUser: true}, staged)
	if !slices.Contains(spec.agentArgs, "grillmester:grillmester") {
		t.Errorf("no user model: want the pakke's agent, got %q", spec.agentArgs)
	}
}

func TestStagedCopilotReplacesRetiredAgentPin(t *testing.T) {
	pakke := stagedFixturePakke()
	entry := pakke.Clients["copilot"]
	entry.DefaultModel = "gemini-4-argon"
	pakke.Clients["copilot"] = entry
	SetActivePakke(pakke)
	t.Cleanup(func() { SetActivePakke(nil) })
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	file := filepath.Join(dir, "agents", "grillmester.agent.md")
	staged := StagedLaunch{Dir: dir, PakkeName: "grillmester", Context: "full"}

	for _, pin := range []string{"gemini-4-argon", "github-copilot/gemini-4-argon", "Gemini 4 Argon"} {
		t.Run(pin, func(t *testing.T) {
			mustWrite(t, file, strings.Replace(pinnedAgent, "GPT-6 Sol", pin, 1))
			for _, userModel := range []string{"", "gemini-4-carbon"} {
				spec := buildStagedSpec(t, "copilot", domain.ResolvedConfig{Model: userModel, AskUser: true}, staged)
				i := slices.Index(spec.agentArgs, "--model")
				if i < 0 || i+1 >= len(spec.agentArgs) || spec.agentArgs[i+1] != "gemini-4-carbon" {
					t.Fatalf("launch must pass --model gemini-4-carbon, got %q", spec.agentArgs)
				}
				if !slices.Contains(spec.agentArgs, copilotSessionPlugin+":grillmester") {
					t.Fatalf("launch must select the session copy, got %q", spec.agentArgs)
				}
				copyFile := filepath.Join(os.Getenv("HOME"), ".copilot", copilotSessionPlugin, strconv.Itoa(os.Getpid()), "agents", "grillmester.agent.md")
				want := "gemini-4-carbon"
				if userModel != "" {
					want = ""
				}
				if got := AgentModelPin(copyFile); got != want {
					t.Errorf("session pin with user model %q = %q, want %q", userModel, got, want)
				}
				if got := AgentModelPin(file); got != pin {
					t.Errorf("staged pin changed to %q, want %q", got, pin)
				}
			}
		})
	}
}

// opencode: the user's model is set on the launched agent in
// OPENCODE_CONFIG_CONTENT, which both majors merge after the agent files.
func TestOpenCodeUserModelBeatsAgentPin(t *testing.T) {
	env := withUserAgentModel(nil, domain.ResolvedConfig{Model: "gpt-6.1-sol"}, "grillmester")
	if got := envValue(env, openCodeConfigContentEnv); !strings.Contains(got, `"grillmester":{"model":"github-copilot/gpt-6.1-sol"}`) {
		t.Errorf("want agent.grillmester.model = github-copilot/gpt-6.1-sol, got %q", got)
	}
	for _, r := range []domain.ResolvedConfig{{}, {Model: "auto"}} {
		if env := withUserAgentModel(nil, r, "grillmester"); len(env) != 0 {
			t.Errorf("model %q is no user model: want no config, got %q", r.Model, env)
		}
	}
	if env := withUserAgentModel(nil, domain.ResolvedConfig{Model: "gpt-6.1-sol"}, "plan"); len(env) != 0 {
		t.Errorf("the built-in plan agent pins nothing: got %q", env)
	}
}

func isolatedConfig(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
}

func TestStagedOpenCodeReplacesRetiredAgentPin(t *testing.T) {
	isolatedConfig(t)
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })
	staged := StagedLaunch{Dir: t.TempDir(), PakkeName: "grillmester", Context: "full"}
	mustWrite(t, filepath.Join(staged.Dir, "agents", "grillmester.md"),
		strings.Replace(pinnedAgent, "GPT-6 Sol", "github-copilot/gemini-4-argon", 1))

	spec := stagedOpenCodeSession(t, domain.ResolvedConfig{AskUser: true}, staged)
	cfg, err := jsonNode([]byte(envValue(spec.env, openCodeConfigContentEnv)))
	if err != nil {
		t.Fatal("invalid OpenCode session config")
	}
	agent := nodeGet(nodeGet(cfg, "agents"), spec.openCodeAgent)
	if agent == nil {
		agent = nodeGet(nodeGet(cfg, "agent"), spec.openCodeAgent)
	}
	if model := nodeGet(agent, "model"); model == nil || model.Value != "github-copilot/gemini-4-carbon" {
		t.Fatal("effective staged agent model must be github-copilot/gemini-4-carbon")
	}
}

func TestStagedOpenCodeReplacesRetiredAgentPinWithFileRef(t *testing.T) {
	isolatedConfig(t)
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })
	staged := StagedLaunch{Dir: t.TempDir(), PakkeName: "grillmester", Context: "full"}
	path := filepath.Join(staged.Dir, "agents", "grillmester.md")
	const original = "---\r\nmodel: 'github-copilot/gemini-4-argon' # pin\r\n---\r\n{file:./prompt.txt}\r\n"
	mustWrite(t, path, original)

	t.Cleanup(StubMCPPolicy(""))
	versionCache.Clear()
	t.Cleanup(versionCache.Clear)
	bin := t.TempDir()
	if err := testhome.WriteExec(filepath.Join(bin, "opencode"), "#!/bin/sh\necho 'opencode v2.0.24'\n"); err != nil {
		t.Fatal(err)
	}
	if err := testhome.WriteExec(filepath.Join(bin, "cplt"), `#!/bin/sh
if [ "$1" = --version ]; then
    echo 'cplt 2026.10.22-172931-b37a8ab'
    exit 0
fi
/bin/cp "$OPENCODE_CONFIG_DIR/agents/grillmester.md" "${0%/*}/launched-agent.md"
`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/bin:/usr/bin")
	if err := LaunchOpenCodeStaged(domain.ResolvedConfig{Client: "opencode", AskUser: true, Source: t.TempDir()}, staged); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(bin, "launched-agent.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != strings.Replace(original, "gemini-4-argon", "gemini-4-carbon", 1) {
		t.Fatal("staged agent must pin Carbon and preserve the rest of the file")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != original {
		t.Fatal("the pinned payload must stay unchanged")
	}
}

func TestStagedOpenCodeUserModelBeatsAgentPin(t *testing.T) {
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })
	staged := StagedLaunch{Dir: t.TempDir(), PakkeName: "grillmester", Context: "full"}

	spec := stagedOpenCodeSession(t, domain.ResolvedConfig{Model: "gpt-6.1-sol", AskUser: true}, staged)
	if got := envValue(spec.env, openCodeConfigContentEnv); !strings.Contains(got, `"grillmester":{"model":"github-copilot/gpt-6.1-sol"}`) {
		t.Errorf("user model set: want it on the agent, got %q", got)
	}
	spec = stagedOpenCodeSession(t, domain.ResolvedConfig{AskUser: true}, staged)
	if got := envValue(spec.env, openCodeConfigContentEnv); strings.Contains(got, `"agent"`) {
		t.Errorf("no user model: want no agent override, got %q", got)
	}
}

// pi has no agent model: the persona is text, and --model carries the
// user's choice as it always did.
func TestPiUserModelIsTheSessionModel(t *testing.T) {
	if got := piModelArg("gpt-6.1-sol"); !slices.Equal(got, []string{"--model", "github-copilot/gpt-6.1-sol"}) {
		t.Errorf("user model: got %q", got)
	}
	if got := piModelArg(""); got != nil {
		t.Errorf("no user model: want no flag, got %q", got)
	}
}

func TestRecommendedModel(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a.agent.md")
	mustWrite(t, f, pinnedAgent)
	if got := RecommendedModel("copilot", f); got != "gpt-6-sol" {
		t.Errorf("label pin: got %q, want gpt-6-sol", got)
	}
	mustWrite(t, f, "---\nname: a\nmodel: github-copilot/gpt-6.1-sol\n---\n")
	if got := RecommendedModel("opencode", f); got != "gpt-6.1-sol" {
		t.Errorf("opencode id pin: got %q, want gpt-6.1-sol", got)
	}
}

// A session plugin directory whose nav-pilot is gone is removed; a live one stays.
func TestPruneSessionPlugins(t *testing.T) {
	root := t.TempDir()
	dead, live := filepath.Join(root, "999999999"), filepath.Join(root, strconv.Itoa(os.Getppid()))
	mustWrite(t, filepath.Join(dead, "plugin.json"), "{}")
	mustWrite(t, filepath.Join(live, "plugin.json"), "{}")
	pruneSessionPlugins(root)
	if fileExists(filepath.Join(dead, "plugin.json")) || !fileExists(filepath.Join(live, "plugin.json")) {
		t.Errorf("want the dead pid's directory gone and the live one kept")
	}
}

// On opencode 2 a staged launch restates the payload's agents in
// OPENCODE_CONFIG_CONTENT, pin included; the user's model must be set after
// that, or the pin wins again.
func TestStagedOpenCode2UserModelBeatsRestatedPin(t *testing.T) {
	versionCache.Store("opencode", versionAnswer{"opencode v2.1.3\n", nil, time.Hour})
	t.Cleanup(func() { versionCache.Delete("opencode") })
	SetActivePakke(stagedFixturePakke())
	t.Cleanup(func() { SetActivePakke(nil) })
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "agents", "grillmester.md"), "---\ndescription: g\nmode: primary\nmodel: github-copilot/gpt-6-sol\n---\nGrill.\n")
	staged := StagedLaunch{Dir: dir, PakkeName: "grillmester", Context: "full"}

	spec := stagedOpenCodeSession(t, domain.ResolvedConfig{Model: "gpt-6.1-sol", AskUser: true}, staged)
	type entry struct {
		Model string `json:"model"`
	}
	var cfg struct {
		Agent  map[string]entry `json:"agent"`
		Agents map[string]entry `json:"agents"`
	}
	content := envValue(spec.env, openCodeConfigContentEnv)
	if err := json.Unmarshal([]byte(content), &cfg); err != nil {
		t.Fatal(err)
	}
	// opencode 2 takes a native (agents) entry whole over a legacy one, so
	// every grillmester entry must carry the user's model.
	for key, m := range map[string]map[string]entry{"agent": cfg.Agent, "agents": cfg.Agents} {
		if e, ok := m["grillmester"]; ok && e.Model != "github-copilot/gpt-6.1-sol" {
			t.Errorf("%s.grillmester.model = %q, want github-copilot/gpt-6.1-sol\n%s", key, e.Model, content)
		}
	}
}

// A pin that is neither a known label nor a valid id recommends nothing.
func TestRecommendedModelUnknownLabel(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a.agent.md")
	mustWrite(t, f, "---\nname: a\nmodel: Some Future Model\n---\n")
	if got := RecommendedModel("copilot", f); got != "" {
		t.Errorf("got %q, want no recommendation", got)
	}
}

// A persona that is not a plain file name never reaches a path, and a user
// model equal to the pin needs no copy.
func TestCopilotUserModelAgentSkips(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a.agent.md")
	mustWrite(t, f, pinnedAgent)
	for _, c := range []struct{ persona, model string }{
		{"../evil", "gpt-6.1-sol"}, {".hidden", "gpt-6.1-sol"}, {"a/b", "gpt-6.1-sol"},
		{"grillmester", "GPT-6-SOL"}, {"grillmester", "github-copilot/gpt-6-sol"},
	} {
		if a, dir, err := copilotUserModelAgent(domain.ResolvedConfig{Model: c.model}, c.persona, f); a != "" || dir != "" || err != nil {
			t.Errorf("persona %q model %q: got %q %q %v, want nothing", c.persona, c.model, a, dir, err)
		}
	}
}

// A symlinked session plugin root, or a directory that cannot be written,
// stops the launch rather than running the pinned agent on its pin.
func TestCopilotUserModelAgentRefuses(t *testing.T) {
	home, _ := os.UserHomeDir()
	f := filepath.Join(t.TempDir(), "grillmester.agent.md")
	mustWrite(t, f, pinnedAgent)
	r := domain.ResolvedConfig{Model: "gpt-6.1-sol"}
	root := filepath.Join(home, ".copilot", copilotSessionPlugin)
	_ = os.MkdirAll(filepath.Dir(root), 0o755)
	_ = os.RemoveAll(root)
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, root); err != nil {
		t.Fatal(err)
	}
	if a, _, err := copilotUserModelAgent(r, "grillmester", f); err == nil || a != "" {
		t.Errorf("symlinked root: want an error, got agent %q", a)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("wrote through the symlink: %v", entries)
	}
	_ = os.Remove(root)

	// Unwritable: a file where the root directory should be.
	mustWrite(t, root, "not a directory")
	t.Cleanup(func() { _ = os.Remove(root) })
	if a, _, err := copilotUserModelAgent(r, "grillmester", f); err == nil || a != "" || !strings.Contains(err.Error(), "gpt-6.1-sol") {
		t.Errorf("unwritable root: want an error naming the model, got %q %v", a, err)
	}
}

// stagedOpenCodeSession is a staged opencode spec with nav-pilot's part of
// OPENCODE_CONFIG_CONTENT added, as LaunchOpenCodeStaged adds it.
func stagedOpenCodeSession(t *testing.T, r domain.ResolvedConfig, s StagedLaunch) cpltLaunch {
	t.Helper()
	spec := buildStagedSpec(t, "opencode", r, s)
	spec.env, spec.cpltArgs = openCodeSessionEnv(r, spec.openCodeAgent, spec.env, spec.cpltArgs)
	return spec
}
