package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/local"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestTelemetryExportByBuild(t *testing.T) {
	const release = "2026.12.03-120000-abcdef0"
	for _, tc := range []struct {
		name, version           string
		optIn, enable, wantSend bool
		benchmark               bool
	}{
		{name: "dev", version: "dev", enable: true},
		{name: "empty version", enable: true},
		{name: "non-release", version: "v0.0.0-local", enable: true},
		{name: "dev opt-in", version: "dev", optIn: true, enable: true, wantSend: true},
		{name: "release", version: release, enable: true, wantSend: true},
		{name: "release benchmark", version: release, enable: true, benchmark: true},
		{name: "opted-in dev benchmark", version: "dev", optIn: true, enable: true, benchmark: true},
		{name: "test binary release", version: release},
		{name: "test binary dev opt-in", version: "dev", optIn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/v1/metrics" {
					posts.Add(1)
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer collector.Close()
			t.Setenv("NAV_PILOT_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
			t.Setenv("NAV_PILOT_TELEMETRY_ENDPOINT", collector.URL+"/v1/metrics")
			t.Setenv("DO_NOT_TRACK", "")
			SetDevOptIn(tc.optIn)
			t.Cleanup(func() { SetDevOptIn(false) })
			t.Setenv(local.BenchManifestEnv, "")
			if tc.benchmark {
				t.Setenv(local.BenchManifestEnv, filepath.Join(t.TempDir(), "models.json"))
			}
			if tc.enable {
				t.Setenv("NAV_PILOT_TELEMETRY_ENABLED", "")
			}

			recorder, err := InitTelemetry(t.Context(), tc.version, "false")
			if err != nil {
				t.Fatal(err)
			}
			defer recorder.Shutdown(t.Context())
			if _, noop := recorder.(NoopRecorder); tc.benchmark && !noop {
				t.Fatal("benchmark initialized a telemetry exporter")
			}
			if exporter, ok := recorder.(interface{ ForceFlush(context.Context) error }); ok {
				if err := exporter.ForceFlush(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if got := posts.Load() > 0; got != tc.wantSend {
				t.Errorf("sent telemetry = %t, want %t", got, tc.wantSend)
			}
			if tc.benchmark && BuildTelemetryEnabled(tc.version) {
				t.Error("benchmark enabled telemetry for the spool sender or launched clients")
			}
		})
	}
}

func TestLiveTelemetryDoesNotFollowRedirects(t *testing.T) {
	telemetryOn(t)
	var posts, redirects atomic.Int32
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/metrics" {
			posts.Add(1)
			http.Redirect(w, r, "/other/metrics", http.StatusTemporaryRedirect)
			return
		}
		redirects.Add(1)
	}))
	defer collector.Close()
	t.Setenv("NAV_PILOT_TELEMETRY_ENDPOINT", collector.URL+"/v1/metrics")
	recorder, err := InitTelemetry(t.Context(), "dev", "false")
	if err != nil {
		t.Fatal(err)
	}
	defer recorder.Shutdown(t.Context())
	if err := recorder.(*otelTelemetry).ForceFlush(t.Context()); err == nil {
		t.Error("live export accepted a redirect response")
	}
	if posts.Load() == 0 || redirects.Load() != 0 {
		t.Errorf("live export made %d initial and %d redirected requests; want an initial POST and no redirects", posts.Load(), redirects.Load())
	}
}

func TestTelemetryEnabled(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "")

	t.Setenv("NAV_PILOT_TELEMETRY_ENABLED", "")
	if !TelemetryEnabled() {
		t.Fatal("expected TelemetryEnabled to return true by default")
	}

	t.Setenv("NAV_PILOT_TELEMETRY_ENABLED", "1")
	if !TelemetryEnabled() {
		t.Fatal("expected TelemetryEnabled to return true for 1")
	}

	t.Setenv("NAV_PILOT_TELEMETRY_ENABLED", "0")
	if TelemetryEnabled() {
		t.Fatal("expected TelemetryEnabled to return false for 0")
	}

	t.Setenv("NAV_PILOT_TELEMETRY_ENABLED", "off")
	if TelemetryEnabled() {
		t.Fatal("expected TelemetryEnabled to return false for off")
	}
}

func TestNormalizeTelemetryDimension_AllowsStartupAndLaunch(t *testing.T) {
	if got := normalizeTelemetryDimension("startup", "unknown"); got != "startup" {
		t.Fatalf("normalizeTelemetryDimension(startup) = %q, want startup", got)
	}
	if got := normalizeTelemetryDimension("budget", "unknown"); got != "budget" {
		t.Fatalf("normalizeTelemetryDimension(budget) = %q, want budget", got)
	}
	if got := normalizeTelemetryDimension("launch", "unknown"); got != "launch" {
		t.Fatalf("normalizeTelemetryDimension(launch) = %q, want launch", got)
	}
	for _, val := range []string{"network_error", "auth_error", "sync_failed", "client_unsupported", "cplt_too_old"} {
		if got := normalizeTelemetryDimension(val, "unknown"); got != val {
			t.Fatalf("normalizeTelemetryDimension(%s) = %q, want %s", val, got, val)
		}
	}
}

func TestDetectExecutionContext(t *testing.T) {
	keys := []string{
		"NAV_PILOT_EXECUTION_CONTEXT",
		"GITHUB_ACTIONS",
		"CI",
		"GITLAB_CI",
		"JENKINS_URL",
		"BUILDKITE",
		"CIRCLECI",
		"TF_BUILD",
		"BUILD_ID",
	}

	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "override wins over github actions",
			env: map[string]string{
				"NAV_PILOT_EXECUTION_CONTEXT": "organic",
				"GITHUB_ACTIONS":              "true",
			},
			want: "organic",
		},
		{
			name: "github actions detected",
			env: map[string]string{
				"GITHUB_ACTIONS": "true",
			},
			want: "ci_github_actions",
		},
		{
			name: "generic ci detected",
			env: map[string]string{
				"CI": "true",
			},
			want: "ci_other",
		},
		{
			name: "generic ci env key detected",
			env: map[string]string{
				"GITLAB_CI": "1",
			},
			want: "ci_other",
		},
		{
			name: "unknown override allowed",
			env: map[string]string{
				"NAV_PILOT_EXECUTION_CONTEXT": "unknown",
			},
			want: "unknown",
		},
		{
			name: "invalid override falls back to github actions",
			env: map[string]string{
				"NAV_PILOT_EXECUTION_CONTEXT": "bogus",
				"GITHUB_ACTIONS":              "true",
			},
			want: "ci_github_actions",
		},
		{
			name: "organic by default",
			env:  map[string]string{},
			want: "organic",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, key := range keys {
				t.Setenv(key, "")
			}
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			if got := detectExecutionContext(); got != tt.want {
				t.Fatalf("detectExecutionContext() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOrUnset(t *testing.T) {
	if got := orUnset(""); got != "unset" {
		t.Errorf("orUnset(empty) = %q, want unset", got)
	}
	if got := orUnset("  "); got != "unset" {
		t.Errorf("orUnset(blank) = %q, want unset", got)
	}
	if got := orUnset("high"); got != "high" {
		t.Errorf("orUnset(high) = %q, want high", got)
	}
}

// newTestTelemetry builds an otelTelemetry backed by a ManualReader so tests
// can collect emitted metrics in-memory.
func newTestTelemetry(t *testing.T) (*otelTelemetry, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter("test")
	gauge := func(name string) metric.Int64Gauge {
		g, err := meter.Int64Gauge(name)
		if err != nil {
			t.Fatalf("create gauge %s: %v", name, err)
		}
		return g
	}
	return &otelTelemetry{
		provider:         provider,
		configInfo:       gauge("nav_pilot_config_info"),
		clientAvailable:  gauge("nav_pilot_client_available"),
		version:          "test",
		device:           "dev-1",
		executionContext: "organic",
	}, reader
}

func collectGauge(t *testing.T, reader *sdkmetric.ManualReader, name string) []metricdata.DataPoint[int64] {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			g, ok := m.Data.(metricdata.Gauge[int64])
			if !ok {
				t.Fatalf("metric %s is not an int64 gauge", name)
			}
			return g.DataPoints
		}
	}
	return nil
}

func TestRecordConfig_EmitsLabels(t *testing.T) {
	tel, reader := newTestTelemetry(t)
	tel.RecordConfig("opencode", "", "", "", "autopilot", "claude-opus-4.8", "high", "", "debug", true, false)

	dps := collectGauge(t, reader, "nav_pilot_config_info")
	if len(dps) != 1 {
		t.Fatalf("expected 1 datapoint, got %d", len(dps))
	}
	if dps[0].Value != 1 {
		t.Fatalf("expected value 1, got %d", dps[0].Value)
	}
	want := map[string]string{
		"client":           "opencode",
		"config_mode":      "autopilot",
		"model":            "claude-opus-4.8",
		"reasoning_effort": "high",
		"context_tier":     "unset",
		"otel_log_level":   "debug",
		"allow_all_tools":  "true",
		"ask_user":         "false",
		"device_id":        "dev-1",
	}
	attrs := dps[0].Attributes
	for k, v := range want {
		got, ok := attrs.Value(attribute.Key(k))
		if !ok {
			t.Errorf("missing label %q", k)
			continue
		}
		if got.AsString() != v {
			t.Errorf("label %q = %q, want %q", k, got.AsString(), v)
		}
	}
}

func TestRecordConfig_ClientMajor(t *testing.T) {
	for in, want := range map[string]string{"": "unset", "1": "1", "2": "2", "0": "unknown", "3": "unknown"} {
		tel, reader := newTestTelemetry(t)
		tel.RecordConfig("opencode", in, "", "", "default", "", "", "", "none", false, false)
		got, _ := collectGauge(t, reader, "nav_pilot_config_info")[0].Attributes.Value("client_major")
		if got.AsString() != want {
			t.Errorf("client_major for %q = %q, want %q", in, got.AsString(), want)
		}
	}
}

func TestRecordConfig_Sandbox(t *testing.T) {
	for _, tc := range []struct{ sandbox, version, wantSandbox, wantVersion string }{
		{"cplt", "2026.11.24-112325-0b16284", "cplt", "2026.11.24"},
		{"cplt", "", "cplt", "unknown"},
		{"cplt", "garbage", "cplt", "unknown"},
		{"none", "", "none", "none"},
		{"", "", "unset", "none"},
	} {
		tel, reader := newTestTelemetry(t)
		tel.RecordConfig("copilot", "", tc.sandbox, tc.version, "default", "", "", "", "none", false, false)
		attrs := collectGauge(t, reader, "nav_pilot_config_info")[0].Attributes
		s, _ := attrs.Value("sandbox")
		v, _ := attrs.Value("cplt_version")
		if s.AsString() != tc.wantSandbox || v.AsString() != tc.wantVersion {
			t.Errorf("%q %q: got %q %q, want %q %q", tc.sandbox, tc.version, s.AsString(), v.AsString(), tc.wantSandbox, tc.wantVersion)
		}
	}
}

func TestRecordClientAvailable_EmitsValue(t *testing.T) {
	tel, reader := newTestTelemetry(t)
	tel.RecordClientAvailable("copilot", true)
	tel.RecordClientAvailable("pi", false)

	dps := collectGauge(t, reader, "nav_pilot_client_available")
	got := map[string]int64{}
	for _, dp := range dps {
		c, _ := dp.Attributes.Value(attribute.Key("client"))
		got[c.AsString()] = dp.Value
	}
	if got["copilot"] != 1 {
		t.Errorf("copilot availability = %d, want 1", got["copilot"])
	}
	if got["pi"] != 0 {
		t.Errorf("pi availability = %d, want 0", got["pi"])
	}
}

func TestNoopRecordConfigAndClientAvailable(t *testing.T) {
	var rec Recorder = NoopRecorder{}
	rec.RecordConfig("copilot", "", "", "", "default", "", "", "", "none", false, true)
	rec.RecordClientAvailable("copilot", true)
}

func TestIsGenericCIEnvKeys(t *testing.T) {
	keys := []string{"GITLAB_CI", "JENKINS_URL", "BUILDKITE", "CIRCLECI", "TF_BUILD", "BUILD_ID"}
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			t.Setenv("CI", "")
			t.Setenv("GITLAB_CI", "")
			t.Setenv("JENKINS_URL", "")
			t.Setenv("BUILDKITE", "")
			t.Setenv("CIRCLECI", "")
			t.Setenv("TF_BUILD", "")
			t.Setenv("BUILD_ID", "")
			t.Setenv(key, "1")
			if !isGenericCI() {
				t.Fatalf("expected isGenericCI() to return true when %s is set", key)
			}
		})
	}
}
