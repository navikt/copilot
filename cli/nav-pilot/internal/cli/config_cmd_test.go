package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
)

// captureStdout captures everything written to os.Stdout during f().
func captureStdout(f func()) string {
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	f()
	w.Close()
	os.Stdout = old
	out, _ := io.ReadAll(r)
	return string(out)
}

// ─── validateOptionalModel ────────────────────────────────────────────────────

func TestValidateOptionalModel_Blank(t *testing.T) {
	if err := validateOptionalModel(""); err != nil {
		t.Errorf("expected nil for blank string, got: %v", err)
	}
}

func TestValidateOptionalModel_WhitespaceOnly(t *testing.T) {
	if err := validateOptionalModel("   "); err != nil {
		t.Errorf("expected nil for whitespace-only string, got: %v", err)
	}
}

func TestValidateOptionalModel_ValidIDs(t *testing.T) {
	for _, id := range []string{
		"gpt-6-sol",
		"claude-opus-5.5",
		"auto",
		"anthropic/claude-3-5-sonnet",
		"gpt-5.3-codex",
	} {
		if err := validateOptionalModel(id); err != nil {
			t.Errorf("validateOptionalModel(%q) = %v, want nil", id, err)
		}
	}
}

func TestValidateOptionalModel_InvalidIDs(t *testing.T) {
	// Note: validateOptionalModel trims surrounding whitespace before validation,
	// so only ids that are invalid after trimming should be listed here.
	for _, id := range []string{
		"gpt 4o",
		"bad model!",
		"model with spaces inside",
		"has@at",
	} {
		if err := validateOptionalModel(id); err == nil {
			t.Errorf("validateOptionalModel(%q): expected error, got nil", id)
		}
	}
}

// ─── cmdConfig router ─────────────────────────────────────────────────────────

func TestCmdConfig_NoArgs(t *testing.T) {
	if err := cmdConfig(nil, false, false); err == nil {
		t.Error("expected error when no subcommand given")
	}
}

func TestCmdConfig_EmptyArgs(t *testing.T) {
	if err := cmdConfig([]string{}, false, false); err == nil {
		t.Error("expected error for empty args slice")
	}
}

func TestCmdConfig_UnknownSubcommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))
	if err := cmdConfig([]string{"bogussubcmd"}, false, false); err == nil {
		t.Error("expected error for unknown subcommand")
	}
}

func TestCmdConfig_GetNoKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))
	if err := cmdConfig([]string{"get"}, false, false); err == nil {
		t.Error("expected error for 'get' with no key argument")
	}
}

func TestCmdConfig_SetNoArgs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))
	if err := cmdConfig([]string{"set"}, false, false); err == nil {
		t.Error("expected error for 'set' with no arguments")
	}
}

func TestCmdConfig_SetOneArg(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))
	if err := cmdConfig([]string{"set", "client"}, false, false); err == nil {
		t.Error("expected error for 'set' with only one argument (missing value)")
	}
}

// ─── cmdConfigShow ────────────────────────────────────────────────────────────

func TestCmdConfigShow_NoFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))

	var out string
	var showErr error
	out = captureStdout(func() {
		showErr = cmdConfigShow(false)
	})

	if showErr != nil {
		t.Fatalf("cmdConfigShow(false) returned unexpected error: %v", showErr)
	}
	if !strings.Contains(out, "not found") {
		t.Errorf("expected 'not found' in output when config file absent, got: %q", out)
	}
	if !strings.Contains(out, "client") {
		t.Errorf("expected 'client' key listed in output, got: %q", out)
	}
}

func TestCmdConfigShow_WithFile(t *testing.T) {
	path := writeTempConfig(t, "version = 1\nclient = \"opencode\"\n")
	t.Setenv("NAV_PILOT_CONFIG", path)

	var out string
	var showErr error
	out = captureStdout(func() {
		showErr = cmdConfigShow(false)
	})

	if showErr != nil {
		t.Fatalf("cmdConfigShow(false) returned unexpected error: %v", showErr)
	}
	if !strings.Contains(out, "opencode") {
		t.Errorf("expected 'opencode' in output, got: %q", out)
	}
	if !strings.Contains(out, path) {
		t.Errorf("expected config file path %q in output, got: %q", path, out)
	}
}

func TestCmdConfigShow_JSON(t *testing.T) {
	path := writeTempConfig(t, "version = 1\nclient = \"opencode\"\nmode = \"plan\"\n")
	t.Setenv("NAV_PILOT_CONFIG", path)

	var out string
	var showErr error
	out = captureStdout(func() {
		showErr = cmdConfigShow(true)
	})

	if showErr != nil {
		t.Fatalf("cmdConfigShow(true) returned unexpected error: %v", showErr)
	}
	for _, want := range []string{`"client"`, `"model"`, `"mode"`, "opencode", "plan"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in JSON output, got: %q", want, out)
		}
	}
}

func TestCmdConfigShow_JSONDefaultValues(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))

	var out string
	var showErr error
	out = captureStdout(func() {
		showErr = cmdConfigShow(true)
	})

	if showErr != nil {
		t.Fatalf("cmdConfigShow(true) returned unexpected error: %v", showErr)
	}
	// Default agent should be copilot.
	if !strings.Contains(out, "copilot") {
		t.Errorf("expected default agent 'copilot' in JSON output, got: %q", out)
	}
}

// ─── cmdConfigPath ────────────────────────────────────────────────────────────

func TestCmdConfigPath_PrintsConfigPath(t *testing.T) {
	dir := t.TempDir()
	customPath := filepath.Join(dir, "my-config.toml")
	t.Setenv("NAV_PILOT_CONFIG", customPath)

	out := captureStdout(func() {
		if err := cmdConfigPath(false); err != nil {
			t.Errorf("cmdConfigPath(false) returned unexpected error: %v", err)
		}
	})

	if !strings.Contains(out, customPath) {
		t.Errorf("expected %q in output, got: %q", customPath, out)
	}
}

// ─── cmdConfigExplain + printKeyExplain ───────────────────────────────────────

func TestCmdConfigExplain_AllKeys(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))

	var out string
	var explainErr error
	out = captureStdout(func() {
		explainErr = cmdConfigExplain("")
	})

	if explainErr != nil {
		t.Fatalf("cmdConfigExplain(\"\") returned error: %v", explainErr)
	}
	for _, key := range []string{"client", "model", "mode", "reasoning_effort", "context_tier", "allow_all_tools", "ask_user", "auto_launch", "log_level", "otel_log_level", "version"} {
		if !strings.Contains(out, key) {
			t.Errorf("expected key %q in all-keys explain output", key)
		}
	}
}

func TestCmdConfigExplain_SingleKeyModel(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))

	var out string
	var explainErr error
	out = captureStdout(func() {
		explainErr = cmdConfigExplain("model")
	})

	if explainErr != nil {
		t.Fatalf("cmdConfigExplain(\"model\") returned error: %v", explainErr)
	}
	for _, want := range []string{"claude-opus-5.5", "gpt-6-sol", "any well-formed id"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in model explain output, got: %q", want, out)
		}
	}
}

func TestCmdConfigExplain_SingleKeyClient(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))

	var out string
	var explainErr error
	out = captureStdout(func() {
		explainErr = cmdConfigExplain("client")
	})

	if explainErr != nil {
		t.Fatalf("cmdConfigExplain(\"client\") returned error: %v", explainErr)
	}
	if !strings.Contains(out, "copilot") {
		t.Errorf("expected 'copilot' in client explain output, got: %q", out)
	}
}

func TestCmdConfigExplain_UnknownKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))

	if err := cmdConfigExplain("nosuchkey"); err == nil {
		t.Error("expected error for unknown key, got nil")
	}
}

// ─── cmdConfigSetup non-interactive paths ─────────────────────────────────────

func TestCmdConfigSetup_NoTerminalLeavesFileAlone(t *testing.T) {
	for _, force := range []bool{false, true} {
		path := writeTempConfig(t, "version = 1\n")
		t.Setenv("NAV_PILOT_CONFIG", path)

		err := cmdConfigSetup(force, false)
		if err == nil || !strings.Contains(err.Error(), "your config was left as it is") {
			t.Errorf("force=%v: err = %v, want the file-left-alone message", force, err)
		}
		if data, rerr := os.ReadFile(path); rerr != nil || string(data) != "version = 1\n" {
			t.Errorf("force=%v: config changed: %q, %v", force, data, rerr)
		}
	}
}

func TestCmdConfigSetup_NonInteractiveNoFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))
	forceNonInteractive = true
	defer func() { forceNonInteractive = false }()

	err := cmdConfigSetup(false, false)
	if err == nil {
		t.Fatal("expected error when non-interactive and no config file")
	}
	if !strings.Contains(err.Error(), "nav-pilot config set <key> <value>") {
		t.Errorf("expected the config set hint in error message, got: %v", err)
	}
}

// ─── otel_log_level in config show / get ─────────────────────────────────────

func TestCmdConfigShow_JSON_OtelLogLevel_DefaultNone(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))

	out := captureStdout(func() {
		if err := cmdConfigShow(true); err != nil {
			t.Fatalf("cmdConfigShow(true) returned unexpected error: %v", err)
		}
	})
	if !strings.Contains(out, `"otel_log_level"`) {
		t.Errorf("expected otel_log_level in JSON output, got: %q", out)
	}
	if !strings.Contains(out, `"none"`) {
		t.Errorf("expected otel_log_level default value 'none' in JSON output, got: %q", out)
	}
}

func TestCmdConfigGet_OtelLogLevel_DefaultNone(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(dir, "config.toml"))

	out := captureStdout(func() {
		if err := cmdConfigGet("otel_log_level", false); err != nil {
			t.Fatalf("cmdConfigGet(otel_log_level) returned unexpected error: %v", err)
		}
	})
	if strings.TrimSpace(out) != "none" {
		t.Errorf("config get otel_log_level = %q, want none", strings.TrimSpace(out))
	}
}

// ─── config set / setup permissions ──────────────────────────────────────────

func TestCmdConfigSet_KeepsFileMode(t *testing.T) {
	path := writeTempConfig(t, "version = 1\nagent = \"copilot\"\n")
	t.Setenv("NAV_PILOT_CONFIG", path)

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("chmod: %v", err)
	}

	if err := cmdConfigSet("client", "opencode"); err != nil {
		t.Fatalf("cmdConfigSet: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("mode = %o, want 0644 kept", info.Mode().Perm())
	}
}

// ─── configHints tests ────────────────────────────────────────────────────────

func TestConfigHints_ProviderQualifiedModelTriggersHint(t *testing.T) {
	m := "anthropic/claude-3-5-sonnet"
	cfg := &Config{Version: 1, Model: &m}
	hints := configAdvice(cfg, false)
	if len(hints) != 1 {
		t.Fatalf("expected 1 hint, got %d: %v", len(hints), hints)
	}
	if strings.Contains(hints[0], "translates automatically") {
		t.Errorf("only github-copilot/ is translated: %s", hints[0])
	}
	if !strings.Contains(hints[0], "anthropic/claude-3-5-sonnet") {
		t.Errorf("hint missing original model: %s", hints[0])
	}
}

func TestConfigHints_GithubCopilotPrefixTriggersHint(t *testing.T) {
	m := "github-copilot/claude-sonnet-5.5"
	cfg := &Config{Version: 1, Model: &m}
	hints := configAdvice(cfg, false)
	if len(hints) != 1 {
		t.Fatalf("expected 1 hint for github-copilot/ prefixed model, got %d: %v", len(hints), hints)
	}
	if !strings.Contains(hints[0], "claude-sonnet-5.5") {
		t.Errorf("hint missing canonical short-id: %s", hints[0])
	}
	if !strings.Contains(hints[0], "github-copilot/claude-sonnet-5.5") {
		t.Errorf("hint missing original model: %s", hints[0])
	}
}

func TestConfigHints_CanonicalShortIdNoHint(t *testing.T) {
	for _, known := range domain.KnownCopilotModels {
		m := known.ID
		t.Run(m, func(t *testing.T) {
			cfg := &Config{Version: 1, Model: &m}
			if hints := configAdvice(cfg, false); len(hints) != 0 {
				t.Errorf("unexpected hint for canonical model %q: %v", m, hints)
			}
		})
	}
}

func TestConfigHints_NilConfigNoHint(t *testing.T) {
	if hints := configAdvice(nil, false); len(hints) != 0 {
		t.Errorf("expected nil hints for nil config, got: %v", hints)
	}
}

func TestConfigHints_NilModelNoHint(t *testing.T) {
	cfg := &Config{Version: 1} // Model is nil
	if hints := configAdvice(cfg, false); len(hints) != 0 {
		t.Errorf("expected no hints when model is unset, got: %v", hints)
	}
}

func TestConfigHints_EmptyShortIDFallsBack(t *testing.T) {
	m := "anthropic/"
	cfg := &Config{Version: 1, Model: &m}
	hints := configAdvice(cfg, false)
	if len(hints) != 1 {
		t.Fatalf("expected 1 hint, got %d", len(hints))
	}
	if strings.Contains(hints[0], "model \"\"") {
		t.Errorf("hint should not suggest empty model: %s", hints[0])
	}
}

// Bare `config` opens the settings page only on a terminal without --json, and
// a page that cannot start falls back to the usage error instead of the raw
// TTY error.
func TestCmdConfig_NoArgsJSONAndPageFallback(t *testing.T) {
	isolatedConfig(t)
	forceInteractive(t)

	opened := false
	orig := cmdConfigPageFn
	t.Cleanup(func() { cmdConfigPageFn = orig })
	cmdConfigPageFn = func() error {
		opened = true
		return fmt.Errorf("%w: huh: could not open a new TTY", errConfigPageUnavailable)
	}

	err := cmdConfig(nil, false, true)
	if err == nil || !strings.Contains(err.Error(), "requires a subcommand") {
		t.Errorf("config --json = %v, want the usage error", err)
	}
	if opened {
		t.Error("config --json must not open the settings page")
	}

	err = cmdConfig(nil, false, false)
	if err == nil || !strings.Contains(err.Error(), "requires a subcommand") {
		t.Errorf("config with an unstartable page = %v, want the usage error", err)
	}
	if !opened {
		t.Error("config on a terminal must try the settings page")
	}
}

// A commented-out key must not be rewritten while an active one exists: that
// defines the key twice and leaves the config unparseable.
func TestWriteConfigKey_PrefersActiveLineOverComment(t *testing.T) {
	path := writeTempConfig(t, "version = 1\n# model = \"auto\"\nclient = \"copilot\"\nmodel = \"gpt-6-sol\"\n")
	t.Setenv("NAV_PILOT_CONFIG", path)

	if _, err := writeConfigKey("model", "claude-opus-5.5"); err != nil {
		t.Fatalf("writeConfigKey: %v", err)
	}

	cfg, err := readConfig()
	if err != nil {
		t.Fatalf("config no longer parses: %v", err)
	}
	if cfg.Model == nil || *cfg.Model != "claude-opus-5.5" {
		t.Errorf("model = %v, want claude-opus-5.5", cfg.Model)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	active := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "model") {
			active++
		}
	}
	if active != 1 {
		t.Errorf("%d active model keys, want 1:\n%s", active, data)
	}
}
