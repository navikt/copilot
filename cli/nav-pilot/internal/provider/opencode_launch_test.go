package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/local"
	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
	telemetrypkg "github.com/navikt/copilot/cli/nav-pilot/internal/telemetry"
	"io"

	"github.com/navikt/copilot/cli/nav-pilot/internal/testhome"
)

func TestToOpenCodeModel(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", "github-copilot/gpt-6.2-sol"},
		{"auto", "github-copilot/gpt-6.2-sol"},
		{"  ", "github-copilot/gpt-6.2-sol"},
		{"claude-sonnet-4.6", "github-copilot/claude-sonnet-4.6"},
		{"gpt-5.5", "github-copilot/gpt-5.5"},
		// Legacy configs written against the old (broken) documented default.
		{"github-copilot/auto", "github-copilot/gpt-6.2-sol"},
		{"github-copilot/claude-opus-4.8", "github-copilot/claude-opus-4.8"},
		{"anthropic/claude-3-5-sonnet", "anthropic/claude-3-5-sonnet"},
		{"  claude-haiku-4.5 ", "github-copilot/claude-haiku-4.5"},
	}
	for _, tt := range tests {
		if got := ToOpenCodeModel(tt.in); got != tt.want {
			t.Errorf("ToOpenCodeModel(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestOpenCodeArgs(t *testing.T) {
	tests := []struct {
		name     string
		resolved domain.ResolvedConfig
		want     []string
	}{
		{
			name:     "empty resolved uses the package default",
			resolved: domain.ResolvedConfig{Mode: "default", AskUser: true},
			want:     []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot"},
		},
		{
			name:     "explicit model overrides default",
			resolved: domain.ResolvedConfig{Model: "anthropic/claude-3-5-sonnet", Mode: "default", AskUser: true},
			want:     []string{"--model", "anthropic/claude-3-5-sonnet", "--agent", "nav-pilot"},
		},
		{
			name:     "plan mode maps to --agent plan",
			resolved: domain.ResolvedConfig{Mode: "plan", AskUser: true},
			want:     []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "plan"},
		},
		{
			name:     "default mode not emitted",
			resolved: domain.ResolvedConfig{Mode: "default", AskUser: true},
			want:     []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot"},
		},
		{
			name:     "reasoning effort is not passed to the TUI",
			resolved: domain.ResolvedConfig{Mode: "default", ReasoningEffort: "high", AskUser: true},
			want:     []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot"},
		},
		{
			name:     "allow_all_tools maps to --auto",
			resolved: domain.ResolvedConfig{Mode: "default", AllowAllTools: true, AskUser: true},
			want:     []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot", "--auto"},
		},
		{
			name:     "sandbox autonomy maps to --auto",
			resolved: domain.ResolvedConfig{Mode: "default", Autonomy: "sandbox", AskUser: true},
			want:     []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot", "--auto"},
		},
		{
			name:     "conservative autonomy keeps prompts",
			resolved: domain.ResolvedConfig{Mode: "default", Autonomy: "conservative", AskUser: true},
			want:     []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot"},
		},
		{
			name:     "log level",
			resolved: domain.ResolvedConfig{Mode: "default", LogLevel: "debug", AskUser: true},
			want:     []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot", "--log-level", "DEBUG"},
		},
		{
			name: "all fields",
			resolved: domain.ResolvedConfig{
				Model:           "openai/gpt-4o",
				Mode:            "plan",
				ReasoningEffort: "max",
				AllowAllTools:   true,
				LogLevel:        "info",
			},
			want: []string{"--model", "openai/gpt-4o", "--agent", "plan",
				"--auto", "--log-level", "INFO"},
		},
		{
			name:     "ask_user false not emitted (opencode has no ask-user flag)",
			resolved: domain.ResolvedConfig{Mode: "default", AskUser: false},
			want:     []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := OpenCodeArgs(tt.resolved)
			if len(got) != len(tt.want) {
				t.Fatalf("OpenCodeArgs() = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("OpenCodeArgs()[%d] = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestOpenCodeAgentArgsVariant(t *testing.T) {
	for _, tt := range []struct {
		name  string
		extra []string
		want  []string
	}{
		{"TUI", nil, []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot"}},
		{"TUI prompt", []string{"--prompt", "hello"}, []string{"--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot", "--prompt", "hello"}},
		{"run", []string{"run", "hello"}, []string{"run", "--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot", "--variant", "low", "hello"}},
		{"pure run", []string{"--pure", "run", "hello"}, []string{"--pure", "run", "--model", "github-copilot/gpt-6.2-sol", "--agent", "nav-pilot", "--variant", "low", "hello"}},
		{"other command", []string{"models"}, []string{"models"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := domain.ResolvedConfig{ReasoningEffort: "low", ExtraArgs: tt.extra}
			if got := openCodeAgentArgs(r); !slices.Equal(got, tt.want) {
				t.Errorf("openCodeAgentArgs() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOpenCodeUnsupportedConfigWarnings(t *testing.T) {
	tests := []struct {
		name     string
		resolved domain.ResolvedConfig
		wantMsgs []string
		wantNone bool
	}{
		{
			name:     "default config — no warnings",
			resolved: domain.ResolvedConfig{Mode: "default", AskUser: true},
			wantNone: true,
		},
		{
			name:     "autopilot mode warns",
			resolved: domain.ResolvedConfig{Mode: "autopilot", AskUser: true},
			wantMsgs: []string{"autopilot", "no opencode equivalent"},
		},
		{
			name:     "context_tier set warns",
			resolved: domain.ResolvedConfig{Mode: "default", ContextTier: "long_context", AskUser: true},
			wantMsgs: []string{"context_tier", "no opencode equivalent"},
		},
		{
			name:     "ask_user false warns",
			resolved: domain.ResolvedConfig{Mode: "default", AskUser: false},
			wantMsgs: []string{"ask_user", "no opencode equivalent"},
		},
		{
			name:     "TUI ignores reasoning effort",
			resolved: domain.ResolvedConfig{ReasoningEffort: "low", AskUser: true},
			wantMsgs: []string{"reasoning_effort", "low", "#7354"},
		},
		{
			name:     "run applies reasoning effort",
			resolved: domain.ResolvedConfig{ReasoningEffort: "low", ExtraArgs: []string{"run", "hello"}, AskUser: true},
			wantNone: true,
		},
		{
			name:     "pure run applies reasoning effort",
			resolved: domain.ResolvedConfig{ReasoningEffort: "low", ExtraArgs: []string{"--pure", "run", "hello"}, AskUser: true},
			wantNone: true,
		},
		{
			name: "all three unmapped fields warn",
			resolved: domain.ResolvedConfig{
				Mode:        "autopilot",
				ContextTier: "long_context",
				AskUser:     false,
			},
			wantMsgs: []string{"autopilot", "context_tier", "ask_user"},
		},
		{
			name:     "plan mode — no warning (has opencode equivalent)",
			resolved: domain.ResolvedConfig{Mode: "plan", AskUser: true},
			wantNone: true,
		},
		{
			name:     "allow_all_tools — no warning (has opencode equivalent)",
			resolved: domain.ResolvedConfig{Mode: "default", AllowAllTools: true, AskUser: true},
			wantNone: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := OpenCodeUnsupportedConfigWarnings(tt.resolved)
			if tt.wantNone {
				if len(got) != 0 {
					t.Errorf("expected no warnings, got: %v", got)
				}
				return
			}
			joined := strings.Join(got, " ")
			for _, sub := range tt.wantMsgs {
				if !strings.Contains(joined, sub) {
					t.Errorf("warnings %v missing substring %q", got, sub)
				}
			}
		})
	}
}

func TestOpenCodeLogLevel(t *testing.T) {
	cases := map[string]string{
		"debug":   "DEBUG",
		"all":     "DEBUG",
		"info":    "INFO",
		"warning": "WARN",
		"error":   "ERROR",
		"none":    "",
		"default": "",
		"":        "",
	}
	for in, want := range cases {
		if got := openCodeLogLevel(in); got != want {
			t.Errorf("openCodeLogLevel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEnsureOpenCodeConfig(t *testing.T) {
	telemetryOn(t)
	t.Run("creates file with defaults when absent", func(t *testing.T) {
		dir := t.TempDir()
		configFile := filepath.Join(dir, "opencode.json")
		ConfigPathOverride = configFile
		defer func() { ConfigPathOverride = "" }()

		if _, err := EnsureOpenCodeConfig(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		data, err := os.ReadFile(configFile)
		if err != nil {
			t.Fatalf("file not created: %v", err)
		}
		var cfg map[string]any
		if err := json.Unmarshal(data, &cfg); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		exp, _ := cfg["experimental"].(map[string]any)
		if exp == nil || exp["openTelemetry"] != true {
			t.Errorf("experimental.openTelemetry not set: %v", cfg)
		}
		if cfg["autoupdate"] != "notify" {
			t.Errorf("expected autoupdate=notify, got %v", cfg["autoupdate"])
		}
		if cfg["share"] != "disabled" {
			t.Errorf("expected share=disabled, got %v", cfg["share"])
		}
	})

	t.Run("merges into existing file preserving other keys", func(t *testing.T) {
		dir := t.TempDir()
		configFile := filepath.Join(dir, "opencode.json")
		ConfigPathOverride = configFile
		defer func() { ConfigPathOverride = "" }()

		existing := map[string]any{
			"theme":      "dark",
			"autoupdate": "always",
			"experimental": map[string]any{
				"someOtherFlag": true,
			},
		}
		data, _ := json.MarshalIndent(existing, "", "  ")
		_ = os.WriteFile(configFile, data, 0o600)

		if _, err := EnsureOpenCodeConfig(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		data, _ = os.ReadFile(configFile)
		var cfg map[string]any
		_ = json.Unmarshal(data, &cfg)

		if cfg["theme"] != "dark" {
			t.Errorf("theme changed: %v", cfg["theme"])
		}
		if cfg["autoupdate"] != "always" {
			t.Errorf("autoupdate changed: %v", cfg["autoupdate"])
		}
		exp, _ := cfg["experimental"].(map[string]any)
		if exp == nil {
			t.Fatal("experimental missing")
		}
		if exp["someOtherFlag"] != true {
			t.Errorf("someOtherFlag lost: %v", exp)
		}
		if exp["openTelemetry"] != true {
			t.Errorf("openTelemetry not set: %v", exp)
		}
		if cfg["share"] != "disabled" {
			t.Errorf("share not disabled in an existing file: %v", cfg["share"])
		}
	})

	t.Run("an explicit share value is kept", func(t *testing.T) {
		configFile := filepath.Join(t.TempDir(), "opencode.json")
		ConfigPathOverride = configFile
		defer func() { ConfigPathOverride = "" }()
		_ = os.WriteFile(configFile, []byte(`{"share": "manual"}`), 0o600)

		if _, err := EnsureOpenCodeConfig(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		data, _ := os.ReadFile(configFile)
		var cfg map[string]any
		_ = json.Unmarshal(data, &cfg)
		if cfg["share"] != "manual" {
			t.Errorf("share overwritten: %v", cfg["share"])
		}
	})

	t.Run("opted out: an existing openTelemetry is left alone, nothing written", func(t *testing.T) {
		t.Setenv("DO_NOT_TRACK", "1")
		configFile := filepath.Join(t.TempDir(), "opencode.json")
		ConfigPathOverride = configFile
		defer func() { ConfigPathOverride = "" }()
		seed := `{"share": "disabled", "experimental": {"openTelemetry": true}}`
		_ = os.WriteFile(configFile, []byte(seed), 0o600)

		if _, err := EnsureOpenCodeConfig(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if after, _ := os.ReadFile(configFile); string(after) != seed {
			t.Errorf("file rewritten: %s", after)
		}
	})

	t.Run("a symlinked config stays a symlink", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "dotfiles.json")
		_ = os.WriteFile(target, []byte(`{"theme": "dark"}`), 0o600)
		link := filepath.Join(dir, "opencode.json")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		ConfigPathOverride = link
		defer func() { ConfigPathOverride = "" }()

		if _, err := EnsureOpenCodeConfig(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink replaced: %v", err)
		}
		data, _ := os.ReadFile(target)
		if !strings.Contains(string(data), `"share": "disabled"`) || !strings.Contains(string(data), `"theme": "dark"`) {
			t.Errorf("target not merged: %s", data)
		}
	})

	for _, optOut := range []struct{ key, value string }{
		{"DO_NOT_TRACK", "1"},
		{"NAV_PILOT_TELEMETRY_ENABLED", "false"},
	} {
		t.Run("opted out with "+optOut.key+": no openTelemetry", func(t *testing.T) {
			t.Setenv(optOut.key, optOut.value)
			configFile := filepath.Join(t.TempDir(), "opencode.json")
			ConfigPathOverride = configFile
			defer func() { ConfigPathOverride = "" }()

			if _, err := EnsureOpenCodeConfig(); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			data, _ := os.ReadFile(configFile)
			if strings.Contains(string(data), "openTelemetry") {
				t.Errorf("openTelemetry written for an opted-out user:\n%s", data)
			}
			if !strings.Contains(string(data), `"share": "disabled"`) {
				t.Errorf("share not disabled:\n%s", data)
			}
		})
	}

	t.Run("idempotent — second call produces identical output", func(t *testing.T) {
		dir := t.TempDir()
		configFile := filepath.Join(dir, "opencode.json")
		ConfigPathOverride = configFile
		defer func() { ConfigPathOverride = "" }()

		if _, err := EnsureOpenCodeConfig(); err != nil {
			t.Fatalf("first call failed: %v", err)
		}
		first, _ := os.ReadFile(configFile)

		if _, err := EnsureOpenCodeConfig(); err != nil {
			t.Fatalf("second call failed: %v", err)
		}
		second, _ := os.ReadFile(configFile)

		if string(first) != string(second) {
			t.Errorf("not idempotent:\nfirst:  %s\nsecond: %s", first, second)
		}
	})

	t.Run("fails on invalid JSON", func(t *testing.T) {
		dir := t.TempDir()
		configFile := filepath.Join(dir, "opencode.json")
		ConfigPathOverride = configFile
		defer func() { ConfigPathOverride = "" }()

		_ = os.WriteFile(configFile, []byte("{not valid json"), 0o600)

		if _, err := EnsureOpenCodeConfig(); err == nil {
			t.Error("expected error on invalid JSON, got nil")
		}
	})
}

func TestApplyOpenCodeOTelEnvInjectsClientWhenEndpointSet(t *testing.T) {
	telemetryOn(t)

	env := []string{"OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318"}
	result, changed := telemetrypkg.ApplyOpenCodeOTelEnv(env, cliVersion)
	if !changed {
		t.Error("expected changes when OTel endpoint is set")
	}

	found := false
	for _, e := range result {
		if e == "OPENCODE_CLIENT=nav-pilot" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("OPENCODE_CLIENT=nav-pilot not found in env: %v", result)
	}
}

func TestApplyOpenCodeOTelEnvDoesNotOverwriteExistingClient(t *testing.T) {
	telemetryOn(t)
	env := []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318",
		"OPENCODE_CLIENT=my-custom-client",
	}
	result, _ := telemetrypkg.ApplyOpenCodeOTelEnv(env, cliVersion)

	for _, e := range result {
		if e == "OPENCODE_CLIENT=nav-pilot" {
			t.Error("OPENCODE_CLIENT was overwritten by nav-pilot")
		}
	}
}

func TestOpenCodeNavContextDir_Override(t *testing.T) {
	old := NavContextDirOverride
	dir := t.TempDir()
	NavContextDirOverride = dir
	defer func() { NavContextDirOverride = old }()

	got := openCodeNavContextDir()
	if got != dir {
		t.Errorf("openCodeNavContextDir() = %q, want %q", got, dir)
	}
}

func TestOpenCodeNavContextDir_DefaultSuffix(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	old := NavContextDirOverride
	NavContextDirOverride = ""
	defer func() { NavContextDirOverride = old }()

	got := openCodeNavContextDir()
	want := filepath.Join(".config", "opencode")
	if !strings.HasSuffix(got, want) {
		t.Errorf("openCodeNavContextDir() = %q, want suffix %q", got, want)
	}
}

func TestOpenCodeConfigPath_EmptyHome_ReturnsAbsolute(t *testing.T) {
	old := ConfigPathOverride
	ConfigPathOverride = ""
	defer func() { ConfigPathOverride = old }()

	t.Setenv("HOME", "")

	got := openCodeConfigPath()
	if !filepath.IsAbs(got) {
		t.Errorf("openCodeConfigPath() with empty HOME = %q, want absolute path", got)
	}
}

func TestOpenCodeConfigPath_FallsBackToJSONC(t *testing.T) {
	old := ConfigPathOverride
	ConfigPathOverride = ""
	defer func() { ConfigPathOverride = old }()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	dir := filepath.Join(home, ".config", "opencode")
	jsonPath := filepath.Join(dir, "opencode.json")
	jsoncPath := filepath.Join(dir, "opencode.jsonc")

	if got := openCodeConfigPath(); got != jsonPath {
		t.Fatalf("neither exists: got %q, want %q", got, jsonPath)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsoncPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := openCodeConfigPath(); got != jsoncPath {
		t.Fatalf("only opencode.jsonc exists: got %q, want %q", got, jsoncPath)
	}
	if err := os.WriteFile(jsonPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := openCodeConfigPath(); got != jsonPath {
		t.Fatalf("both exist: got %q, want %q", got, jsonPath)
	}
}

func TestOpenCodeNavContextDir_EmptyHome_ReturnsAbsolute(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	old := NavContextDirOverride
	NavContextDirOverride = ""
	defer func() { NavContextDirOverride = old }()

	t.Setenv("HOME", "")

	got := openCodeNavContextDir()
	if !filepath.IsAbs(got) {
		t.Errorf("openCodeNavContextDir() with empty HOME = %q, want absolute path", got)
	}
}

func TestEnsureOpenCodeNavContext(t *testing.T) {
	outputDir := t.TempDir()
	old := NavContextDirOverride
	NavContextDirOverride = outputDir
	defer func() { NavContextDirOverride = old }()

	origClone := source.CloneRemoteFn
	defer func() { source.CloneRemoteFn = origClone }()
	sourceDir := setupTestSource(t)
	source.CloneRemoteFn = func(ref, sourceRepo string) (*source.Source, error) {
		return &source.Source{Dir: sourceDir, SHA: "test"}, nil
	}

	summary, err := EnsureOpenCodeNavContext("", "")
	if err != nil {
		t.Fatalf("EnsureOpenCodeNavContext() error: %v", err)
	}
	if summary == "" {
		t.Error("expected non-empty summary")
	}
	if !strings.Contains(summary, "skill") && !strings.Contains(summary, "AGENTS") {
		t.Errorf("summary should mention artifacts, got: %q", summary)
	}

	if _, err := os.Stat(filepath.Join(outputDir, "AGENTS.md")); err != nil {
		t.Errorf("AGENTS.md not found after EnsureOpenCodeNavContext: %v", err)
	}
}

func TestEnsureOpenCodeNavContextIdempotent(t *testing.T) {
	outputDir := t.TempDir()
	old := NavContextDirOverride
	NavContextDirOverride = outputDir
	defer func() { NavContextDirOverride = old }()

	origClone := source.CloneRemoteFn
	defer func() { source.CloneRemoteFn = origClone }()
	sourceDir := setupTestSource(t)
	source.CloneRemoteFn = func(ref, sourceRepo string) (*source.Source, error) {
		return &source.Source{Dir: sourceDir, SHA: "test"}, nil
	}

	s1, err := EnsureOpenCodeNavContext("", "")
	if err != nil {
		t.Fatalf("first call error: %v", err)
	}
	first, _ := os.ReadFile(filepath.Join(outputDir, "AGENTS.md"))

	s2, err := EnsureOpenCodeNavContext("", "")
	if err != nil {
		t.Fatalf("second call error: %v", err)
	}
	second, _ := os.ReadFile(filepath.Join(outputDir, "AGENTS.md"))

	if s1 != s2 {
		t.Errorf("summary changed between calls: %q vs %q", s1, s2)
	}
	if string(first) != string(second) {
		t.Errorf("AGENTS.md not idempotent")
	}
}

func TestPiUnsupportedConfigWarnings(t *testing.T) {
	cases := []struct {
		name    string
		cfg     domain.ResolvedConfig
		wantLen int
		wantSub []string
	}{
		// AskUser: true is what resolve() produces for an untouched config
		// (config.go's default), so it is the baseline "nothing set" case.
		{name: "nothing set", cfg: domain.ResolvedConfig{AskUser: true}, wantLen: 0},
		{name: "default mode and tier only", cfg: domain.ResolvedConfig{AskUser: true, Mode: "default", ContextTier: "default"}, wantLen: 0},
		// The model is forwarded now (pi takes --model), so it is no longer a
		// dropped setting and must not be warned about.
		{name: "model set is forwarded, not warned", cfg: domain.ResolvedConfig{AskUser: true, Model: "claude-sonnet-4.6"}, wantLen: 0},
		{name: "model forwarded, mode still dropped", cfg: domain.ResolvedConfig{AskUser: true, Model: "x", Mode: "plan"}, wantLen: 1, wantSub: []string{"mode", "pi"}},
		{name: "reasoning effort", cfg: domain.ResolvedConfig{AskUser: true, ReasoningEffort: "high"}, wantLen: 1, wantSub: []string{"reasoning_effort", "high"}},
		{name: "context tier", cfg: domain.ResolvedConfig{AskUser: true, ContextTier: "long_context"}, wantLen: 1, wantSub: []string{"context_tier", "long_context"}},
		{name: "allow all tools", cfg: domain.ResolvedConfig{AskUser: true, AllowAllTools: true}, wantLen: 1, wantSub: []string{"allow_all_tools"}},
		{name: "ask user off", cfg: domain.ResolvedConfig{AskUser: false}, wantLen: 1, wantSub: []string{"ask_user"}},
		{name: "log level", cfg: domain.ResolvedConfig{AskUser: true, LogLevel: "debug"}, wantLen: 1, wantSub: []string{"log_level", "debug"}},
		{
			name: "every dropped setting is named",
			cfg: domain.ResolvedConfig{
				Model:           "claude-opus-5",
				Mode:            "autopilot",
				ReasoningEffort: "high",
				ContextTier:     "long_context",
				AllowAllTools:   true,
				AskUser:         false,
				LogLevel:        "debug",
			},
			wantLen: 6,
			wantSub: []string{"mode", "reasoning_effort", "context_tier", "allow_all_tools", "ask_user", "log_level"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := PiUnsupportedConfigWarnings(tc.cfg)
			if len(got) != tc.wantLen {
				t.Fatalf("got %d warnings %v, want %d", len(got), got, tc.wantLen)
			}
			joined := strings.Join(got, " | ")
			for _, sub := range tc.wantSub {
				if !strings.Contains(joined, sub) {
					t.Errorf("warnings %q missing %q", joined, sub)
				}
			}
		})
	}
}

func TestLaunchPi_ErrorsWhenPiMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := LaunchPi(domain.ResolvedConfig{Client: "pi"})
	if err == nil {
		t.Fatal("LaunchPi must error when pi is not on PATH")
	}
	if !strings.Contains(err.Error(), "pi") {
		t.Errorf("error should mention pi, got: %v", err)
	}
}

func TestLaunchPi_RoutesThroughCplt(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "argv.txt")
	if err := testhome.WriteExec(filepath.Join(dir, "cplt"), "#!/bin/sh\nprintf 'cplt %s' \"$*\" > "+out+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := testhome.WriteExec(filepath.Join(dir, "pi"), "#!/bin/sh\n"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	// An empty context dir: no artifacts materialized, so no --skill or
	// --append-system-prompt. Without the override this reads the developer's
	// real ~/.nav-pilot/pi and the vector depends on their machine.
	PiNavContextDirOverride = t.TempDir()
	t.Cleanup(func() { PiNavContextDirOverride = "" })
	if err := LaunchPi(domain.ResolvedConfig{Client: "pi", Model: "claude-sonnet-4.6"}); err != nil {
		t.Fatalf("LaunchPi error: %v", err)
	}
	// A test binary has no terminal on stdin, so this spawns the launch on the
	// non-interactive path and is the one end-to-end proof that --yes actually
	// reaches cplt. The interactive vector — without --yes — is pinned by the
	// pure tests in golden_launch_test.go.
	// The launch materializes the pakke first, so the vector carries the
	// artifacts it wrote: skills by path, the persona as a system-prompt file,
	// then the model. pi has no --agent, which is why the persona is a file.
	d := PiNavContextDirOverride
	// --pass-env NAV_PILOT_SKILLS_DIR because the materialization above wrote
	// skills into this tree: pi does get a skills root, and the launch names it
	// so a skill's own scripts are findable (#858).
	// This package runs from a subfolder of the checkout, so the vector also
	// grants read access to the root's instructions (TestProjectDirReadsRepoInstructions).
	wd, _ := os.Getwd()
	// --project-dir first: every launch names the working directory, so cplt
	// cannot widen the sandbox to an enclosing git repository.
	want := "cplt --project-dir " + wd + allowReadsFor(wd) + " --yes --agent pi --allow-read " + d +
		" --pass-env NAV_PILOT_SKILLS_DIR --" +
		" --skill " + d + "/skills" +
		" --append-system-prompt " + d + "/agents/nav-pilot.md" +
		" --append-system-prompt " + d + "/AGENTS.md" +
		" --model github-copilot/claude-sonnet-4.6"
	got, _ := os.ReadFile(out)
	if string(got) != want {
		t.Errorf("cplt argv = %q, want %q", string(got), want)
	}
}

// TestLaunchPi_ForwardsExtraArgs pins the pass-through: everything after the
// nav-pilot "--" reaches pi. Without it `nav-pilot --client pi -- run "fix the
// flaky test"` started pi with an empty prompt and no error anywhere.
func TestLaunchPi_ForwardsExtraArgs(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "argv.txt")
	if err := testhome.WriteExec(filepath.Join(dir, "cplt"), "#!/bin/sh\nprintf 'cplt %s' \"$*\" > "+out+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := testhome.WriteExec(filepath.Join(dir, "pi"), "#!/bin/sh\n"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	PiNavContextDirOverride = t.TempDir()
	t.Cleanup(func() { PiNavContextDirOverride = "" })
	if err := LaunchPi(domain.ResolvedConfig{Client: "pi", ExtraArgs: []string{"run", "fix the flaky test"}}); err != nil {
		t.Fatalf("LaunchPi error: %v", err)
	}
	got, _ := os.ReadFile(out)
	// --yes, because a test has no terminal. withCpltConfirmation adds it only
	// when stdin is not a tty, so cplt cannot block on a confirmation prompt in
	// a launch nobody is watching. TestLaunchPi_RoutesThroughCplt above expects
	// the same prefix; this test was written on a branch where that behaviour
	// did not exist yet.
	d := PiNavContextDirOverride
	// --pass-env NAV_PILOT_SKILLS_DIR because the materialization above wrote
	// skills into this tree: pi does get a skills root, and the launch names it
	// so a skill's own scripts are findable (#858).
	// This package runs from a subfolder of the checkout, so the vector also
	// grants read access to the root's instructions (TestProjectDirReadsRepoInstructions).
	wd, _ := os.Getwd()
	// --project-dir first: every launch names the working directory, so cplt
	// cannot widen the sandbox to an enclosing git repository.
	want := "cplt --project-dir " + wd + allowReadsFor(wd) + " --yes --agent pi --allow-read " + d +
		" --pass-env NAV_PILOT_SKILLS_DIR --" +
		" --skill " + d + "/skills" +
		" --append-system-prompt " + d + "/agents/nav-pilot.md" +
		" --append-system-prompt " + d + "/AGENTS.md" +
		" --model github-copilot/gpt-6.2-sol" +
		" run fix the flaky test"
	if string(got) != want {
		t.Errorf("cplt argv = %q, want %q", string(got), want)
	}
}

// TestEnsureOpenCodeConfigNonObject covers configs that parse as valid JSON
// but are not objects. `null` is the dangerous one: json.Unmarshal into a
// map[string]any accepts it, leaves the map nil, and the write into
// cfg["experimental"] then panics. Arrays, strings and numbers already fail the
// unmarshal; they are here so the whole class stays covered.
func TestEnsureOpenCodeConfigNonObject(t *testing.T) {
	for _, content := range []string{"null", "[1, 2, 3]", `"a string"`, "42", "true"} {
		t.Run(content, func(t *testing.T) {
			configFile := filepath.Join(t.TempDir(), "opencode.json")
			ConfigPathOverride = configFile
			defer func() { ConfigPathOverride = "" }()

			if err := os.WriteFile(configFile, []byte(content+"\n"), 0o600); err != nil {
				t.Fatalf("seeding config: %v", err)
			}

			_, err := EnsureOpenCodeConfig()
			if err == nil {
				t.Fatal("expected an error for a non-object config, got nil")
			}
			if !strings.Contains(err.Error(), configFile) {
				t.Errorf("error does not name the file: %v", err)
			}

			after, readErr := os.ReadFile(configFile)
			if readErr != nil {
				t.Fatalf("config file gone: %v", readErr)
			}
			if string(after) != content+"\n" {
				t.Errorf("config was rewritten: %s", after)
			}
		})
	}
}

// TestUserModelReachesEveryClient asserts what the launch builders control: a
// model the user pinned reaches the client, on the command line for copilot and
// opencode and pi.
//
// Reaching the client is not the same as winning. On `opencode run` the flag is
// the request model and does outrank an agent's frontmatter, but in the TUI an
// agent declaring its own `model:` overrides the flag. What this test pins is
// the part nav-pilot owns: the pin is never silently dropped on the way out.
// One table keeps the three clients from drifting apart.
func TestUserModelReachesEveryClient(t *testing.T) {
	pinned := domain.ResolvedConfig{Model: "claude-opus-5"}

	if got := BuildCopilotArgs("copilot", pinned); !slices.Contains(got, "claude-opus-5") {
		t.Errorf("copilot: %q does not carry the pinned model", got)
	}
	if got := OpenCodeArgs(pinned); !slices.Contains(got, "github-copilot/claude-opus-5") {
		t.Errorf("opencode: %q does not carry the pinned model", got)
	}
	// pi takes --model, so the pin reaches it on the flag like the others, and
	// the warning list must not claim it was dropped.
	if got := piModelArg(pinned.Model); !slices.Contains(got, "github-copilot/claude-opus-5") {
		t.Errorf("pi: %q does not carry the pinned model", got)
	}
	warnings := strings.Join(PiUnsupportedConfigWarnings(pinned), "\n")
	if strings.Contains(warnings, "model") {
		t.Errorf("pi: warns about a model it forwards: %q", warnings)
	}

	// With nothing pinned, the package default reaches every client. Pi still
	// has nothing to warn about because the user did not set the model.
	unset := domain.ResolvedConfig{}
	if got := BuildCopilotArgs("copilot", unset); !slices.Contains(got, "gpt-6.2-sol") {
		t.Errorf("copilot: %q does not carry the package default", got)
	}
	if got := OpenCodeArgs(unset); !slices.Contains(got, "github-copilot/gpt-6.2-sol") {
		t.Errorf("opencode: %q does not carry the package default", got)
	}
	if got := piLaunchArgs("/context", "nav-pilot", unset); !slices.Contains(got, "github-copilot/gpt-6.2-sol") {
		t.Errorf("pi: %q does not carry the package default", got)
	}
	for _, w := range PiUnsupportedConfigWarnings(unset) {
		if strings.HasPrefix(w, "model ") {
			t.Errorf("pi: warns about a model the user never set: %q", w)
		}
	}
}

// TestNoServerWarningTellsThemWhatItCost: the no-server path must name both
// remedies, because a warning nobody can act on is not a warning. The reason it
// matters is in startLocalDispatch, not repeated here.
func TestNoServerWarningTellsThemWhatItCost(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // nothing recorded, so no server to find
	local.SetEnabled(true)
	t.Cleanup(func() { local.SetEnabled(false) })

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	guard, _ := startLocalDispatch("", nil, "github-copilot/claude-sonnet-4.6")
	if guard != nil {
		t.Error("a guard was returned with no server running; nothing should be wired on this path")
	}
	os.Stderr = old
	w.Close()
	out, _ := io.ReadAll(r)

	for _, want := range []string{
		"entirely in the cloud",
		"alpha local start",
		"local_autostart true",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the warning never mentions %q; a developer cannot act on it.\ngot: %s", want, out)
		}
	}
}

// telemetryOn neutralises both opt-out variables for a test that asserts the
// launcher injected something. The opt-out now covers the whole injection, so
// without this the suite fails on any machine with DO_NOT_TRACK set — which is
// exactly the machine whose owner cares most that it behaves correctly.
func telemetryOn(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(home, ".nav-pilot", "config.toml"))
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("NAV_PILOT_TELEMETRY_ENABLED", "")
	telemetrypkg.SetDevOptIn(true)
	t.Cleanup(func() { telemetrypkg.SetDevOptIn(false) })
}

func TestRepoScopeDir(t *testing.T) {
	outside := t.TempDir()
	t.Chdir(outside)
	if got := repoScopeDir(); got != "" {
		t.Errorf("outside a git repo: got %q, want \"\"", got)
	}

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "cli", "nav-pilot")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	// Named without .github/ existing: an install may not have run yet, and the
	// resolver treats a missing directory as no artifacts.
	got := repoScopeDir()
	if filepath.Base(got) != ".github" {
		t.Fatalf("scope dir is not a .github/: %q", got)
	}
	// t.Chdir lands on the resolved path on macOS, where /var is a symlink.
	resolve := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	got, want := resolve(filepath.Dir(got)), resolve(repo)
	if got != want {
		t.Errorf("from a subdirectory: git root %q, want %q", got, want)
	}
}

// A fresh machine: no config dir at all. The pre-seed must create the
// directory and the file with the exact bytes OpenCode 1.18.20 would have
// written, so OpenCode's own write-if-absent under cplt becomes a no-op (#565).
func TestEnsureOpenCodeRuntimeGitignoreCreatesFile(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	if err := ensureOpenCodeRuntimeGitignore(); err != nil {
		t.Fatalf("ensureOpenCodeRuntimeGitignore: %v", err)
	}

	path := filepath.Join(xdg, "opencode", ".gitignore")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading pre-seeded file: %v", err)
	}
	want := "node_modules\npackage.json\npackage-lock.json\nbun.lock\n.gitignore"
	if string(got) != want {
		t.Errorf("pre-seeded content = %q, want %q", got, want)
	}

	// Idempotent: a second call must not fail and must not change the file.
	if err := ensureOpenCodeRuntimeGitignore(); err != nil {
		t.Fatalf("second ensureOpenCodeRuntimeGitignore: %v", err)
	}
}

// An existing file is the user's (or OpenCode's own): never overwrite it,
// whatever it contains.
func TestEnsureOpenCodeRuntimeGitignoreLeavesExistingFile(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	dir := filepath.Join(xdg, "opencode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".gitignore")
	if err := os.WriteFile(path, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ensureOpenCodeRuntimeGitignore(); err != nil {
		t.Fatalf("ensureOpenCodeRuntimeGitignore: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "mine\n" {
		t.Errorf("existing file was rewritten to %q, want it untouched", got)
	}
}

// A stat that fails for any reason other than "not there" must stop the
// pre-seed: the directory cannot be inspected reliably, and creating into it
// anyway could mask the real problem.
func TestEnsureOpenCodeRuntimeGitignoreStopsOnStatError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("permission bits do not stop root")
	}
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	dir := filepath.Join(xdg, "opencode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// No search permission: Lstat inside fails with EACCES, not ENOENT.
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })

	if err := ensureOpenCodeRuntimeGitignore(); err == nil {
		t.Fatal("expected an error when the config dir cannot be inspected")
	}
}

// A dangling symlink at the .gitignore path is "there" to Lstat and absent to
// everything that resolves it, which is what OpenCode does. The pre-seed used
// to accept it and return nil, so the launch went ahead, OpenCode's
// write-if-absent fired against a read-only mount, and the session died with
// "Unexpected server error" — the #565 failure with the pre-seed reporting
// success. A client that cannot start must be reported as such (#662).
func TestEnsureOpenCodeRuntimeGitignoreRejectsDanglingSymlink(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	dir := filepath.Join(xdg, "opencode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".gitignore")
	if err := os.Symlink(filepath.Join(dir, "gone"), path); err != nil {
		t.Fatal(err)
	}

	err := ensureOpenCodeRuntimeGitignore()
	if err == nil {
		t.Fatal("a dangling .gitignore symlink was accepted; OpenCode resolves the link, finds nothing, and dies writing it under cplt")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error does not name the offending path: %v", err)
	}
}

// Same class, other shape: a directory at the path. OpenCode's existence check
// does not count it either, and the write it then attempts cannot succeed.
func TestEnsureOpenCodeRuntimeGitignoreRejectsDirectory(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	path := filepath.Join(xdg, "opencode", ".gitignore")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := ensureOpenCodeRuntimeGitignore(); err == nil {
		t.Fatal("a directory at the .gitignore path was accepted as a pre-seeded file")
	}
}

// A symlink that resolves to a regular file is fine: OpenCode follows it, sees
// the file, and writes nothing. The pre-seed must not "repair" it.
func TestEnsureOpenCodeRuntimeGitignoreAcceptsResolvableSymlink(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	dir := filepath.Join(xdg, "opencode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "real")
	if err := os.WriteFile(target, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".gitignore")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}

	if err := ensureOpenCodeRuntimeGitignore(); err != nil {
		t.Fatalf("a resolvable .gitignore symlink was rejected: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "mine\n" {
		t.Errorf("symlink target = %q, %v; want it untouched", got, err)
	}
}

func TestOpenCodeAgentArgsClientArgs(t *testing.T) {
	bind := []string{"--agent", "a"}
	for _, c := range []struct {
		client, dash, want []string
	}{
		{[]string{"--foo"}, nil, []string{"--agent", "a", "--foo"}},
		{[]string{"--foo"}, []string{"x"}, []string{"--agent", "a", "--foo", "x"}},
		{[]string{"--foo"}, []string{"run", "x"}, []string{"run", "--agent", "a", "--foo", "x"}},
		{[]string{"--foo"}, []string{"--pure", "run", "x"}, []string{"--pure", "run", "--agent", "a", "--foo", "x"}},
		{[]string{"--foo"}, []string{"session", "list"}, []string{"session", "--foo", "list"}},
		{nil, []string{"run", "x"}, []string{"run", "--agent", "a", "x"}},
	} {
		r := domain.ResolvedConfig{ClientArgs: c.client, ExtraArgs: append(slices.Clone(c.client), c.dash...)}
		client, dash := openCodeSplitArgs(r)
		if got := openCodeClientArgs(bind, client, dash, ""); !slices.Equal(got, c.want) {
			t.Errorf("client %v -- %v: got %v, want %v", c.client, c.dash, got, c.want)
		}
	}
	// ExtraArgs no longer starting with ClientArgs: all of it counts as after --.
	client, dash := openCodeSplitArgs(domain.ResolvedConfig{ClientArgs: []string{"--foo"}, ExtraArgs: []string{"run"}})
	if client != nil || !slices.Equal(dash, []string{"run"}) {
		t.Errorf("mismatch: client %v, dash %v", client, dash)
	}
	// The launch check sees the order opencode gets: `--client-arg -s -- attach
	// --title x http://y` is `attach -s --title x http://y`, not `-s attach …`
	// where -s would swallow the subcommand.
	r := domain.ResolvedConfig{ClientArgs: []string{"-s"}, ExtraArgs: []string{"-s", "attach", "--title", "x", "http://y"}}
	if got, want := openCodeUserArgs(r), []string{"attach", "-s", "--title", "x", "http://y"}; !slices.Equal(got, want) {
		t.Errorf("openCodeUserArgs = %v, want %v", got, want)
	}
	if !openCodeAttachArg(openCodeUserArgs(r)) {
		t.Error("attach after -- behind --client-arg -s not refused")
	}
}

func TestOpenCodeV2SubcommandsKeepClientArgsAfterCommand(t *testing.T) {
	for _, command := range []string{"api", "mini", "service", "reload", "pair", "update"} {
		r := domain.ResolvedConfig{ClientArgs: []string{"--help"}, ExtraArgs: []string{"--help", command}}
		want := []string{command, "--help"}
		if got := openCodeAgentArgs(r); !slices.Equal(got, want) {
			t.Errorf("openCodeAgentArgs for %s = %q, want %q", command, got, want)
		}
	}
}

// A catalogued local model is refused with local inference off too.
func TestLaunchPi_RefusesLocalModelWhenLocalDisabled(t *testing.T) {
	local.SetActive(local.EndpointManifest("qwen3.6:35b"))
	local.SetEnabled(false)
	t.Cleanup(func() { local.SetActive(nil) })
	t.Setenv("PATH", t.TempDir())
	err := LaunchPi(domain.ResolvedConfig{Client: "pi", Model: "qwen3.6:35b"})
	if err == nil || !strings.Contains(err.Error(), "local model") {
		t.Fatalf("err = %v, want the local-model refusal", err)
	}
}

// BeforeClientStart may switch to a local model; the refusal sees that.
func TestLaunchPi_RechecksModelAfterBeforeClientStart(t *testing.T) {
	local.SetActive(local.EndpointManifest("qwen3.6:35b"))
	local.SetEnabled(true)
	t.Cleanup(func() { local.SetActive(nil); local.SetEnabled(false) })
	dir := t.TempDir()
	for _, n := range []string{"cplt", "pi"} {
		if err := testhome.WriteExec(filepath.Join(dir, n), "#!/bin/sh\n"); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	PiNavContextDirOverride = t.TempDir()
	t.Cleanup(func() { PiNavContextDirOverride = "" })
	err := LaunchPi(domain.ResolvedConfig{Client: "pi", Model: "claude-sonnet-4.6",
		BeforeClientStart: func(r domain.ResolvedConfig) domain.ResolvedConfig { r.Model = "qwen3.6:35b"; return r }})
	if err == nil || !strings.Contains(err.Error(), "local model") {
		t.Fatalf("err = %v, want the local-model refusal", err)
	}
}
