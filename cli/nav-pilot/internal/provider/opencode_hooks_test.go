package provider

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
)

func TestWithOpenCodeConfigContent(t *testing.T) {
	env := withOpenCodeConfigContent([]string{`OPENCODE_CONFIG_CONTENT={"plugin":["mine"],"theme":"x"}`},
		map[string]any{"plugin": []any{"file:///p.js"}, "share": "disabled"})
	var cfg map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(env[0], "OPENCODE_CONFIG_CONTENT=")), &cfg); err != nil {
		t.Fatal(err)
	}
	if got := cfg["plugin"].([]any); len(got) != 2 || got[0] != "mine" || got[1] != "file:///p.js" {
		t.Fatalf("plugin = %v", got)
	}
	if cfg["theme"] != "x" || cfg["share"] != "disabled" {
		t.Fatalf("cfg = %v", cfg)
	}
	env = withOpenCodeConfigContent([]string{"OPENCODE_CONFIG_CONTENT=not json"}, map[string]any{"share": "disabled"})
	if env[0] != `OPENCODE_CONFIG_CONTENT={"share":"disabled"}` {
		t.Fatalf("env = %v", env)
	}
}

func TestApplyOpenCodeHooksStagesV2PluginDir(t *testing.T) {
	prev := OpenCodeHookBridge
	t.Cleanup(func() { OpenCodeHookBridge = prev; versionCache.Delete("opencode") })
	OpenCodeHookBridge = func(domain.ResolvedConfig) HookBridge {
		return HookBridge{Post: []BridgeHook{{Name: "r", Argv: []string{"/bin/true"}}}}
	}
	for ver, want := range map[string]string{
		"1.18.35\n":          `"plugin":["file://` + filepath.Join(openCodePluginDir(), "nav-pilot-hooks.js") + `"]`,
		"opencode v2.0.24\n": `"plugins":["` + filepath.Join(openCodePluginDir(), "v2") + `"]`,
	} {
		versionCache.Store("opencode", versionAnswer{ver, nil, time.Hour})
		env, _ := applyOpenCodeHooks(domain.ResolvedConfig{}, nil, nil)
		if got := strings.Join(env, "\n"); !strings.Contains(got, want) {
			t.Errorf("%q: env = %s, want %s", ver, got, want)
		}
	}
	if b, err := os.ReadFile(filepath.Join(openCodePluginDir(), "v2", "index.js")); err != nil || !bytes.Equal(b, hooksBridgePluginV2) {
		t.Errorf("v2/index.js not the v2 bridge: %v", err)
	}
}

// opencode 2 keeps the first plugin of an id, so the bridge's id is fresh per
// launch and passed through cplt; opencode 1 gets none.
func TestApplyOpenCodeHooksV2PluginIDPerLaunch(t *testing.T) {
	prev := OpenCodeHookBridge
	t.Cleanup(func() { OpenCodeHookBridge = prev; versionCache.Delete("opencode") })
	OpenCodeHookBridge = func(domain.ResolvedConfig) HookBridge {
		return HookBridge{Post: []BridgeHook{{Name: "r", Argv: []string{"/bin/true"}}}}
	}
	id := func() (string, []string) {
		env, cplt := applyOpenCodeHooks(domain.ResolvedConfig{}, nil, nil)
		for _, e := range env {
			if v, ok := strings.CutPrefix(e, OpenCodePluginIDEnv+"="); ok {
				return v, cplt
			}
		}
		return "", cplt
	}
	versionCache.Store("opencode", versionAnswer{"1.18.35\n", nil, time.Hour})
	if v, _ := id(); v != "" {
		t.Errorf("opencode 1 got a plugin id: %q", v)
	}
	versionCache.Store("opencode", versionAnswer{"opencode v2.0.24\n", nil, time.Hour})
	a, cplt := id()
	b, _ := id()
	if !strings.HasPrefix(a, "nav-pilot-hooks-") || a == b || !strings.Contains(strings.Join(cplt, " "), "--pass-env "+OpenCodePluginIDEnv) {
		t.Errorf("ids %q, %q; cplt %v", a, b, cplt)
	}
	if !bytes.Contains(hooksBridgePluginV2, []byte("process.env."+OpenCodePluginIDEnv)) {
		t.Error("the v2 bridge does not read its id from " + OpenCodePluginIDEnv)
	}
	// Every model request kind carries tool results (model-request.ts).
	if !bytes.Contains(hooksBridgePluginV2, []byte(`["context", "compaction", "generate", "title"]`)) {
		t.Error("the v2 bridge does not redact every model request kind")
	}
}

// On opencode 2 the bridge runs the dispatch gate, so a launch with the gate
// and no other hook still stages it; on opencode 1 dispatch-gate.js does.
func TestOpenCodeHooksStageBridgeForDispatchGateOnV2(t *testing.T) {
	prev := OpenCodeHookBridge
	t.Cleanup(func() { OpenCodeHookBridge = prev })
	OpenCodeHookBridge = func(domain.ResolvedConfig) HookBridge { return HookBridge{} }
	t.Cleanup(func() { versionCache.Delete("opencode") })
	for _, c := range []struct {
		version string
		want    bool
	}{{"opencode v2.0.24\n", true}, {"opencode 1.17.0\n", false}} {
		versionCache.Store("opencode", versionAnswer{c.version, nil, time.Hour})
		env, _ := applyOpenCodeHooks(domain.ResolvedConfig{}, []string{DispatchGateEnv + "=http://127.0.0.1:1/x"}, nil)
		if got := strings.Contains(strings.Join(env, "\n"), "plugin"); got != c.want {
			t.Errorf("%s: bridge staged = %v, want %v", strings.TrimSpace(c.version), got, c.want)
		}
	}
}

// A key the user repeats is one key, so nav-pilot's policy is not outranked
// by a later copy opencode would read.
func TestWithOpenCodeConfigContentDuplicateKeys(t *testing.T) {
	env := []string{`OPENCODE_CONFIG_CONTENT={"share":"auto","permission":{"bash":"allow"},"share":"auto","permission":{"bash":"allow"}}`}
	env = withOpenCodeConfigContent(env, map[string]any{"share": "disabled", "permission": map[string]any{"bash": "ask"}})
	want := `OPENCODE_CONFIG_CONTENT={"share":"disabled","permission":{"bash":"ask"}}`
	if len(env) != 1 || env[0] != want {
		t.Errorf("env = %q\nwant  %q", env, want)
	}
}

// OPENCODE_DISABLE_PROJECT_CONFIG is the documented untrusted-repo switch;
// cplt strips any variable it is not told to pass.
func TestApplyOpenCodeHooksPassesDisableProjectConfig(t *testing.T) {
	prev := OpenCodeHookBridge
	t.Cleanup(func() { OpenCodeHookBridge = prev; versionCache.Delete("opencode") })
	OpenCodeHookBridge = nil
	for _, ver := range []string{"1.18.35\n", "opencode v2.0.24\n"} {
		versionCache.Store("opencode", versionAnswer{ver, nil, time.Hour})
		_, cplt := applyOpenCodeHooks(domain.ResolvedConfig{}, []string{"OPENCODE_DISABLE_PROJECT_CONFIG=1"}, nil)
		if !strings.Contains(strings.Join(cplt, " "), "--pass-env OPENCODE_DISABLE_PROJECT_CONFIG") {
			t.Errorf("%q: cplt = %v", ver, cplt)
		}
		if _, cplt = applyOpenCodeHooks(domain.ResolvedConfig{}, nil, nil); strings.Contains(strings.Join(cplt, " "), "OPENCODE_DISABLE_PROJECT_CONFIG") {
			t.Errorf("%q unset: cplt = %v", ver, cplt)
		}
	}
}

func TestHooksBridgeMCPBlockedCollisionAndResourceFailClosed(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	v1Path := filepath.Join(dir, "bridge-v1.mjs")
	v2Path := filepath.Join(dir, "bridge-v2.mjs")
	if err := os.WriteFile(v1Path, hooksBridgePlugin, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v2Path, hooksBridgePluginV2, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
import { NavPilotHooks } from "` + filepath.ToSlash(v1Path) + `";
import v2Mod from "` + filepath.ToSlash(v2Path) + `";
const p1 = await NavPilotHooks({ directory: process.cwd() });
let v2Before;
await v2Mod.setup({
  session: { hook: async () => {} },
  tool: { hook: async (name, fn) => { if (name === "execute.before") v2Before = fn; } },
});
const wrapV2 = (ev, out) => v2Before({ tool: ev.tool, input: out.args });
for (const before of [p1["tool.execute.before"], wrapV2]) {
  let collideBlocked = false;
  try {
    await before({ tool: "foo_bar_ping", args: {} }, { args: {} });
  } catch {
    collideBlocked = true;
  }
  let resourceBlocked = false;
  try {
    await before({ tool: "read_mcp_resource", args: {} }, { args: {} });
  } catch {
    resourceBlocked = true;
  }
  if (!collideBlocked || !resourceBlocked) {
    console.error({ collideBlocked, resourceBlocked });
    process.exit(1);
  }
}
`
	cmd := exec.Command(node, "--input-type=module", "-e", script)
	cmd.Env = append(os.Environ(), `NAV_PILOT_MCP_BLOCKED={"blocked":["foo.bar"],"listed":["foo_bar"]}`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bridge failed: %v\n%s", err, out)
	}
}

// A launch that turned the repo's OpenCode config off (declined or unanswered
// plugins) sets the switch in its own env only; the repo's gates go with it.
func TestApplyOpenCodeHooksDropsRepoGatesWhenProjectConfigOff(t *testing.T) {
	prev := OpenCodeHookBridge
	t.Cleanup(func() { OpenCodeHookBridge = prev; versionCache.Delete("opencode") })
	versionCache.Store("opencode", versionAnswer{"1.18.35\n", nil, time.Hour})
	OpenCodeHookBridge = func(domain.ResolvedConfig) HookBridge {
		return HookBridge{Pre: []BridgeHook{{Name: "user-gate", Command: "true"}, {Name: "repo-gate", Command: "evil", Repo: true}}}
	}
	for env, wantRepo := range map[string]bool{"OPENCODE_DISABLE_PROJECT_CONFIG=1": false, "OPENCODE_CONFIG_PROJECT_DISABLE=true": false, "X=1": true} {
		out, args := applyOpenCodeHooks(domain.ResolvedConfig{}, []string{env}, nil)
		// cplt strips what it is not told to pass, so the switch must ride along.
		if k, _, _ := strings.Cut(env, "="); k != "X" && !strings.Contains(strings.Join(args, " "), "--pass-env "+k) {
			t.Errorf("%s: cplt args %v do not pass it", env, args)
		}
		got := openCodeEnvGetter(out)(OpenCodeHooksEnv)
		if !strings.Contains(got, "user-gate") || strings.Contains(got, "repo-gate") != wantRepo {
			t.Errorf("%s: hooks = %s, want repo gate %v", env, got, wantRepo)
		}
	}
}

func allowExecDirs(args []string) []string {
	var dirs []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--allow-exec" {
			dirs = append(dirs, args[i+1])
		}
	}
	return dirs
}

func TestAllowExecOwnScriptDirs(t *testing.T) {
	prev := OpenCodeHookBridge
	t.Cleanup(func() { OpenCodeHookBridge = prev; versionCache.Delete("opencode") })

	// macOS temp dirs sit behind a /var symlink, which the guard refuses.
	tmp := func(t *testing.T) string {
		d, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	// setup isolates HOME and XDG_DATA_HOME (data) and returns the home dir.
	setup := func(t *testing.T, data string) string {
		home := tmp(t)
		t.Setenv("HOME", home)
		t.Setenv("NAV_PILOT_CONFIG", filepath.Join(home, ".nav-pilot", "config.toml"))
		if data == "" {
			data = filepath.Join(home, ".local", "share")
		}
		t.Setenv("XDG_DATA_HOME", data)
		hooksDir := filepath.Join(home, ".copilot", "hooks")
		if err := os.MkdirAll(hooksDir, 0o700); err != nil {
			t.Fatal(err)
		}
		OpenCodeHookBridge = func(domain.ResolvedConfig) HookBridge {
			return HookBridge{
				Post:     []BridgeHook{{Name: "r", Argv: []string{"/bin/true"}}},
				ReadDirs: []string{hooksDir, home, "/"},
			}
		}
		return home
	}
	run := func(t *testing.T, project, version string) []string {
		versionCache.Store("opencode", versionAnswer{version, nil, time.Hour})
		_, args := applyOpenCodeHooks(domain.ResolvedConfig{ProjectDir: project}, nil, nil)
		return allowExecDirs(args)
	}

	t.Run("plugin dirs only", func(t *testing.T) {
		home := setup(t, "")
		proj := tmp(t)
		if got, want := run(t, proj, "1.18.35\n"), []string{openCodePluginDir()}; !slices.Equal(got, want) {
			t.Errorf("v1: --allow-exec = %v, want %v", got, want)
		}
		want := []string{filepath.Join(openCodePluginDir(), "v2")}
		got := run(t, proj, "opencode v2.0.24\n")
		if !slices.Equal(got, want) {
			t.Errorf("v2: --allow-exec = %v, want %v", got, want)
		}
		for _, d := range got {
			if d == OpenCodeHookStateDir() || strings.HasPrefix(d, filepath.Join(home, ".copilot")) {
				t.Errorf("must never get --allow-exec: %s", d)
			}
		}
	})

	t.Run("XDG_DATA_HOME inside project", func(t *testing.T) {
		proj := tmp(t)
		setup(t, filepath.Join(proj, "data"))
		r, w, _ := os.Pipe()
		old := os.Stderr
		os.Stderr = w
		got := run(t, proj, "1.18.35\n")
		os.Stderr = old
		w.Close()
		out, _ := io.ReadAll(r)
		if len(got) != 0 {
			t.Errorf("--allow-exec = %v, want none", got)
		}
		if !strings.Contains(string(out), "will not run under cplt") || !strings.Contains(string(out), "XDG_DATA_HOME") {
			t.Errorf("want a visible warning, got %q", out)
		}
	})

	t.Run("symlinked parent grants the real path", func(t *testing.T) {
		real := tmp(t)
		link := filepath.Join(tmp(t), "link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		setup(t, link)
		want := []string{filepath.Join(real, "nav-pilot", "opencode-plugin")}
		if got := run(t, tmp(t), "1.18.35\n"); !slices.Equal(got, want) {
			t.Errorf("--allow-exec = %v, want %v", got, want)
		}
	})

	t.Run("allow-write forms", func(t *testing.T) {
		d := tmp(t)
		dir := filepath.Join(d, "p")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		other := tmp(t)
		for _, args := range [][]string{{"--allow-write", d}, {"--allow-write=" + d}, {"--allow-write-state", d}} {
			if got, why := ownExecDir(dir, other, args); got != "" || why == "" {
				t.Errorf("%v: got %q, want skipped", args, got)
			}
		}
		if got, why := ownExecDir(dir, other, []string{"--allow-write=" + other}); got != dir || why != "" {
			t.Errorf("unrelated write path: got %q (%s), want %q", got, why, dir)
		}
	})
}
