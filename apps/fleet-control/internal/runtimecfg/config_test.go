package runtimecfg

import "testing"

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
	for _, model := range []string{"Gemini 4 Neon", "Gemini 4 Carbon"} {
		if !ModelAllowed(model, false) {
			t.Errorf("rejected %q", model)
		}
	}
	for _, model := range []string{"Gemini 4 Argon", "Gemini 4 Hydrogen", "unknown"} {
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
