package runtimecfg

import (
	"fmt"
	"strings"
	"testing"
)

func TestRuntimeContractConfig(t *testing.T) {
	want := Config{ToolPath: "ingress", JobChannel: "http"}
	if got, err := Parse("ingress", "http"); err != nil || got != want {
		t.Fatalf("Parse(ingress, http) = %+v, %v; want %+v", got, err, want)
	}
	t.Run("unknown_tool_path", func(t *testing.T) {
		for _, value := range []string{"psc", "mesh", "relay", "unknown"} {
			if _, err := Parse(value, "http"); err == nil {
				t.Errorf("accepted TOOL_PATH %q", value)
			}
		}
	})
	t.Run("empty_tool_path", func(t *testing.T) {
		if _, err := Parse("", "http"); err == nil {
			t.Error("accepted empty TOOL_PATH")
		}
	})
	t.Run("non_http_channel", func(t *testing.T) {
		for _, value := range []string{"pubsub", ""} {
			if _, err := Parse("ingress", value); err == nil {
				t.Errorf("accepted JOB_CHANNEL %q", value)
			}
		}
	})
}

func TestRuntimeContractModelAllowlist(t *testing.T) {
	if DefaultModel != "Gemini 4 Neon" {
		t.Errorf("default model = %q, want Gemini 4 Neon", DefaultModel)
	}
	for _, model := range []string{"Gemini 4 Neon"} {
		if !ModelAllowed(model, false) {
			t.Errorf("rejected %q", model)
		}
	}
	for _, model := range []string{"Gemini 4 Carbon", "Gemini 4 Argon", "Gemini 4 Hydrogen", "unknown"} {
		if ModelAllowed(model, true) || ModelAllowed(model, false) {
			t.Errorf("accepted unlisted model %q", model)
		}
	}
}

func TestRuntimeContractCopilotOnlyModels(t *testing.T) {
	for _, model := range []string{"GPT-6.x Sol", "GPT-6.x Astra"} {
		if !ModelAllowed(model, true) || ModelAllowed(model, false) {
			t.Errorf("%q must be allowed only via the Copilot API", model)
		}
	}
}

func TestRuntimeContractDefaultMonthlyCap(t *testing.T) {
	for _, tc := range []struct {
		cents uint64
		want  bool
	}{{4_999, true}, {5_000, true}, {5_001, false}} {
		if got := WithinDefaultMonthlyCap(tc.cents); got != tc.want {
			t.Errorf("WithinDefaultMonthlyCap(%d) = %t, want %t", tc.cents, got, tc.want)
		}
	}
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestRuntimeContractLoad(t *testing.T) {
	ok := map[string]string{EnvEnabled: "true", EnvToolPath: "ingress", EnvChannel: "http", EnvWhitelist: "203.0.113.4/32, 198.51.100.0/24"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range ok {
			m[a] = b
		}
		m[k] = v
		return m
	}
	cfg, wl, enabled, err := Load(env(ok))
	if err != nil || !enabled || cfg != (Config{ToolPath: "ingress", JobChannel: "http"}) || len(wl) != 2 {
		t.Fatalf("Load(ok) = %+v %v %t %v", cfg, wl, enabled, err)
	}
	t.Run("off_by_default", func(t *testing.T) {
		for _, m := range []map[string]string{{}, {EnvEnabled: "false"}, {EnvEnabled: "false", EnvToolPath: "bogus"}} {
			if _, _, enabled, err := Load(env(m)); enabled || err != nil {
				t.Errorf("Load(%v) enabled=%t err=%v; want off, no error", m, enabled, err)
			}
		}
	})
	t.Run("unknown_enabled", func(t *testing.T) {
		for _, v := range []string{"1", "yes", "TRUE", "on"} {
			if _, _, enabled, err := Load(env(with(EnvEnabled, v))); enabled || err == nil {
				t.Errorf("accepted RUNTIME_ENABLED %q", v)
			}
		}
	})
	t.Run("enabled_requires_transport", func(t *testing.T) {
		for _, k := range []string{EnvToolPath, EnvChannel} {
			if _, _, enabled, err := Load(env(with(k, ""))); enabled || err == nil {
				t.Errorf("enabled with empty %s", k)
			}
		}
	})
	t.Run("whitelist_bounds_accepted", func(t *testing.T) {
		if _, err := ParseWhitelist("10.0.0.0/8, 2001:db8::/32"); err != nil {
			t.Error(err)
		}
	})
	t.Run("whitelist_entry_cap", func(t *testing.T) {
		list := func(n int) string {
			var parts []string
			for i := 0; i < n; i++ {
				parts = append(parts, fmt.Sprintf("203.0.113.%d/32", i))
			}
			return strings.Join(parts, ",")
		}
		if _, err := ParseWhitelist(list(32)); err != nil {
			t.Errorf("rejected 32 entries: %v", err)
		}
		if _, err := ParseWhitelist(list(33)); err == nil {
			t.Errorf("accepted 33 entries")
		}
	})
	t.Run("enabled_requires_whitelist", func(t *testing.T) {
		for _, v := range []string{"", "  ", ",", "203.0.113.4/32,", "bogus", "203.0.113.4", "0.0.0.0/0", "::/0", "0.0.0.0/1,128.0.0.0/1", "::ffff:0.0.0.0/96", "::/1", "::/32", "::fffe:0:0/95", "7.0.0.0/7", "2001::/31", "203.0.113.4/32,\n198.51.100.0/24", "10.0.0.0/8,0.0.0.0/0"} {
			if _, _, enabled, err := Load(env(with(EnvWhitelist, v))); enabled || err == nil {
				t.Errorf("accepted whitelist %q", v)
			}
		}
	})
}
