package e2e

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// At exit nav-pilot spools its last export and starts a detached
// `nav-pilot __telemetry-send`, which sends the spool and removes it; the
// command itself does not wait for that. Inside cplt's sandbox no child is
// started and the spool waits for the next run.
func TestTelemetryChildSendsSpool(t *testing.T) {
	for _, sandboxed := range []bool{false, true} {
		e := newEnv(t)
		var posts atomic.Int32
		collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			posts.Add(1)
		}))
		t.Cleanup(collector.Close)

		e.runTelemetry(collector.URL, sandboxed, true, "config", "get", "client")
		spooled := func() int { return len(e.telemetrySpoolFiles()) }
		deadline := time.Now().Add(10 * time.Second)
		if sandboxed {
			deadline = time.Now().Add(time.Second)
		}
		for time.Now().Before(deadline) && (posts.Load() == 0 || spooled() != 0) {
			time.Sleep(20 * time.Millisecond)
		}
		if sandboxed {
			if posts.Load() != 0 || spooled() != 1 {
				t.Errorf("inside the sandbox: %d posts, %d spooled; want no child, the export left in the spool", posts.Load(), spooled())
			}
			continue
		}
		if posts.Load() != 1 || spooled() != 0 {
			t.Errorf("child: %d posts, %d spooled; want the export sent once and the spool emptied", posts.Load(), spooled())
		}
	}
}

func TestDefaultDevLeavesTelemetrySpoolUnsent(t *testing.T) {
	e := newEnv(t)
	var posts atomic.Int32
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
	}))
	defer collector.Close()

	// An opted-in, sandboxed run leaves a real payload for the same endpoint.
	e.runTelemetry(collector.URL, true, true, "config", "get", "client")
	seed := e.telemetrySpoolFiles()
	if len(seed) != 1 {
		t.Fatalf("seeded %d spool files, want one", len(seed))
	}
	e.runTelemetry(collector.URL, false, false, "config", "get", "client")
	e.runTelemetry(collector.URL, false, false, "__telemetry-send")
	if got := posts.Load(); got != 0 {
		t.Errorf("default dev build made %d posts, want none", got)
	}
	if !slices.Equal(e.telemetrySpoolFiles(), seed) {
		t.Error("default dev build changed the seeded spool")
	}
}

func (e *env) runTelemetry(collector string, sandboxed, optIn bool, args ...string) {
	e.t.Helper()
	cmd := exec.Command(binary(e.t), args...)
	cmd.Dir = e.root
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return key == "__CPLT_WRAPPED" || key == "NAV_PILOT_TELEMETRY_DEV" || key == "NAV_PILOT_E2E_VERSION"
	})
	cmd.Env = append(cmd.Env, "NO_COLOR=1", "NAV_PILOT_BENCH_MANIFEST=",
		"NAV_PILOT_TELEMETRY_ENABLED=true", "DO_NOT_TRACK=",
		"NAV_PILOT_TELEMETRY_ENDPOINT="+collector+"/v1/metrics",
		"NAV_PILOT_E2E_TELEMETRY_CHILD=1",
		"HTTP_PROXY=", "HTTPS_PROXY=", "http_proxy=", "https_proxy=")
	if sandboxed {
		cmd.Env = append(cmd.Env, "__CPLT_WRAPPED=1")
	}
	if optIn {
		cmd.Env = append(cmd.Env, "NAV_PILOT_TELEMETRY_DEV=1")
	}
	for k, v := range e.commandEnv() {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		e.t.Fatalf("nav-pilot %v: %v\n%s", args, err, out)
	}
}

func (e *env) telemetrySpoolFiles() []string {
	files, _ := filepath.Glob(filepath.Join(e.home, "telemetry-spool", "*", "*.pb"))
	return files
}
