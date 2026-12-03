package telemetry

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	colmetricpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	metricpb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/proto"
)

// At exit the export goes to the spool without the network, even with one
// stuck in flight, which fails so its counts go with the export at exit; the
// next run sends the spool and removes it.
func TestSpoolRoundTrip(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "queue")
	stuck := make(chan struct{})
	hole := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body) // so the server sees the client hang up
		select {
		case <-stuck:
		case <-r.Context().Done():
		}
	}))
	defer hole.Close()
	defer close(stuck)

	s := newSpoolTransport(http.DefaultTransport, dir)
	client := &http.Client{Transport: s}
	inFlight := make(chan error)
	go func() {
		resp, err := client.Post(hole.URL, "application/x-protobuf", bytes.NewReader([]byte("early")))
		if err == nil {
			resp.Body.Close()
		}
		inFlight <- err
	}()
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	s.exit()
	if err := <-inFlight; err == nil {
		t.Fatalf("export in flight at exit reported success; its counts would be lost")
	}
	resp, err := client.Post(hole.URL, "application/x-protobuf", bytes.NewReader([]byte("last")))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("export at exit: %v %v", resp, err)
	}
	if took := time.Since(start); took > 200*time.Millisecond {
		t.Errorf("exit took %s", took)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "*.pb")); len(files) != 1 {
		t.Fatalf("spool = %v, want the export at exit only", files)
	} else if b, _ := os.ReadFile(files[0]); string(b) != "last" {
		t.Fatalf("spool = %q, want the export at exit", b)
	}
	// Each export holds only what is new, so a second one after exit is a
	// file of its own, not a replacement.
	s.write([]byte("later"))
	if files, _ := filepath.Glob(filepath.Join(dir, "*.pb")); len(files) != 2 {
		t.Fatalf("spool = %v, want both exports", files)
	}

	old := filepath.Join(dir, "1-1.pb")
	os.WriteFile(old, []byte("old"), 0o600)
	week := time.Now().Add(-8 * 24 * time.Hour)
	os.Chtimes(old, week, week)

	var got []string
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, string(b))
	}))
	defer collector.Close()
	pruneSpool(root)
	sendSpool(t.Context(), dir, collector.URL, collector.Client())
	if len(got) != 2 || got[0] != "last" || got[1] != "later" {
		t.Errorf("sent %q, want the two exports after exit, in order", got)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("spool not emptied: %v", left)
	}
}

// Turned off means nothing waiting in the spool is sent either.
func TestSpoolRemovedWhenOff(t *testing.T) {
	t.Setenv("NAV_PILOT_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	d := spoolDir(spoolRoot(), "dev", defaultTelemetryEndpoint)
	os.MkdirAll(d, 0o700)
	os.WriteFile(filepath.Join(d, "1-1.pb"), []byte("x"), 0o600)
	t.Setenv("DO_NOT_TRACK", "1")
	if _, err := InitTelemetry(t.Context(), "dev", "false"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(spoolRoot()); !os.IsNotExist(err) {
		t.Errorf("spool still there with DO_NOT_TRACK: %v", err)
	}
}

func TestLegacySpoolMigration(t *testing.T) {
	const release = "2026.12.03-120000-abcdef0"
	for _, tc := range []struct {
		name, version, override, value string
		migrate                        bool
	}{
		{name: "default release", version: release, migrate: true},
		{name: "default dev with opt-in", version: "dev"},
		{name: "explicit nav endpoint", version: release, override: "NAV_PILOT_TELEMETRY_ENDPOINT", value: defaultTelemetryEndpoint},
		{name: "explicit otel endpoint", version: release, override: "OTEL_EXPORTER_OTLP_ENDPOINT", value: defaultTelemetryEndpoint},
		{name: "empty override", version: release, override: "NAV_PILOT_TELEMETRY_ENDPOINT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			telemetryOn(t)
			for _, key := range []string{"NAV_PILOT_TELEMETRY_ENDPOINT", "OTEL_EXPORTER_OTLP_ENDPOINT"} {
				t.Setenv(key, "")
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}
			if tc.override != "" {
				t.Setenv(tc.override, tc.value)
			}
			root := spoolRoot()
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			legacy := filepath.Join(root, "1-1.pb")
			if err := os.WriteFile(legacy, []byte("legacy export"), 0o600); err != nil {
				t.Fatal(err)
			}
			dir, endpoint, err := prepareTelemetrySpool(tc.version)
			if err != nil || endpoint != defaultTelemetryEndpoint {
				t.Fatalf("preparing default spool: %v", err)
			}
			queued := filepath.Join(dir, filepath.Base(legacy))
			keep, gone := legacy, queued
			if tc.migrate {
				keep, gone = queued, legacy
			}
			if body, err := os.ReadFile(keep); err != nil || string(body) != "legacy export" {
				t.Fatalf("legacy export not in expected queue: %v", err)
			}
			if _, err := os.Stat(gone); !os.IsNotExist(err) {
				t.Errorf("unexpected copy of legacy export: %v", err)
			}
		})
	}
}

func TestSpoolPrunesAllQueues(t *testing.T) {
	for _, run := range []string{"startup without opt-in", "detached sender"} {
		t.Run(run, func(t *testing.T) {
			telemetryOn(t)
			const release = "2026.12.03-120000-abcdef0"
			root := spoolRoot()
			queues := []string{root, spoolDir(root, "dev", "https://old.example/v1/metrics"), spoolDir(root, release, defaultTelemetryEndpoint)}
			now := time.Now()
			write := func(path string, mtime time.Time) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, mtime, mtime); err != nil {
					t.Fatal(err)
				}
			}
			var expired, pending []string
			for i, name := range []string{"expired.pb", "expired.pb.sending", ".tmp-expired"} {
				path := filepath.Join(queues[i], name)
				write(path, now.Add(-spoolMaxAge-time.Hour))
				expired = append(expired, path)
			}
			for i := range spoolMaxFiles + len(queues) {
				path := filepath.Join(queues[i%len(queues)], fmt.Sprintf("%d.pb", i))
				write(path, now.Add(time.Duration(i-spoolMaxFiles)*time.Minute))
				pending = append(pending, path)
			}

			if run == "detached sender" {
				t.Setenv("NAV_PILOT_TELEMETRY_ENDPOINT", "http://127.0.0.1:0/v1/metrics")
				SendSpool("dev")
			} else {
				SetDevOptIn(false)
				if _, err := InitTelemetry(t.Context(), "dev", "false"); err != nil {
					t.Fatal(err)
				}
			}
			for _, path := range append(expired, pending[:len(queues)]...) {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("expired or over-cap file left in spool: %s (%v)", path, err)
				}
			}
			for _, path := range pending[len(queues):] {
				if _, err := os.Stat(path); err != nil {
					t.Errorf("retained file missing: %v", err)
				}
			}
		})
	}
}

func TestSpoolSendsOnlyToItsBuildAndEndpoint(t *testing.T) {
	const release = "2026.12.03-120000-abcdef0"
	for _, tc := range []struct {
		name, writer, sender string
		sameEndpoint         bool
	}{
		{name: "dev to release", writer: "dev", sender: release},
		{name: "release to dev", writer: release, sender: "dev"},
		{name: "same endpoint across builds", writer: "dev", sender: release, sameEndpoint: true},
		{name: "same build after endpoint change", writer: release, sender: release},
	} {
		t.Run(tc.name, func(t *testing.T) {
			telemetryOn(t)
			var posts atomic.Int32
			collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
			}))
			defer collector.Close()
			original := collector.URL + "/v1/metrics"
			other := collector.URL + "/other/metrics"
			if tc.sameEndpoint {
				other = original
			}
			t.Setenv("NAV_PILOT_TELEMETRY_ENDPOINT", original)
			writer, err := InitTelemetry(t.Context(), tc.writer, "false")
			if err != nil {
				t.Fatal(err)
			}
			if err := writer.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
			legacy := filepath.Join(spoolRoot(), "1-1.pb")
			if err := os.WriteFile(legacy, []byte("unknown endpoint"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("NAV_PILOT_TELEMETRY_ENDPOINT", other)
			SendSpool(tc.sender)
			if got := posts.Load(); got != 0 {
				t.Fatalf("detached sender made %d posts from a different queue", got)
			}
			reader, err := InitTelemetry(t.Context(), tc.sender, "false")
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Shutdown(t.Context())
			select {
			case <-reader.(*otelTelemetry).spoolSent:
			case <-time.After(5 * time.Second):
				t.Fatal("startup spool drain did not finish")
			}
			if got := posts.Load(); got != 0 {
				t.Fatalf("startup sender made %d posts from a different queue", got)
			}
			t.Setenv("NAV_PILOT_TELEMETRY_ENDPOINT", original)
			SendSpool(tc.writer)
			if got := posts.Load(); got != 1 {
				t.Fatalf("original sender made %d posts, want one", got)
			}
			if _, err := os.Stat(legacy); err != nil {
				t.Fatalf("legacy spool entry was touched: %v", err)
			}
		})
	}
}

func TestSpoolDoesNotFollowRedirects(t *testing.T) {
	dir := t.TempDir()
	queued := filepath.Join(dir, "1-1.pb")
	if err := os.WriteFile(queued, []byte("export"), 0o600); err != nil {
		t.Fatal(err)
	}
	var redirected atomic.Bool
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/metrics" {
			http.Redirect(w, r, "/other/metrics", http.StatusTemporaryRedirect)
			return
		}
		redirected.Store(true)
	}))
	defer collector.Close()
	sendSpool(t.Context(), dir, collector.URL+"/v1/metrics", collector.Client())
	if redirected.Load() {
		t.Fatal("spool sender followed a redirect to a different endpoint")
	}
	if _, err := os.Stat(queued); err != nil {
		t.Fatalf("redirected export was not left for retry: %v", err)
	}
}

// A spooled export is sent with its points at the time of sending, or Mimir
// drops it as out of order; a sender that holds the lock keeps others off
// until the holder closes its descriptor.
func TestSpoolRestampAndLock(t *testing.T) {
	dir := t.TempDir()
	hourAgo := uint64(time.Now().Add(-time.Hour).UnixNano())
	body, err := proto.Marshal(&colmetricpb.ExportMetricsServiceRequest{ResourceMetrics: []*metricpb.ResourceMetrics{{
		ScopeMetrics: []*metricpb.ScopeMetrics{{Metrics: []*metricpb.Metric{{
			Name: "c",
			Data: &metricpb.Metric_Sum{Sum: &metricpb.Sum{DataPoints: []*metricpb.NumberDataPoint{{
				StartTimeUnixNano: hourAgo, TimeUnixNano: hourAgo, Value: &metricpb.NumberDataPoint_AsInt{AsInt: 3},
			}}}},
		}}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "1-1.pb"), body, 0o600)

	var got [][]byte
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, b)
	}))
	defer collector.Close()

	held, err := os.OpenFile(filepath.Join(dir, ".send.lock"), os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	sendSpoolLocked(ctx, dir, collector.URL, collector.Client())
	cancel()
	if len(got) != 0 {
		t.Fatalf("sent while another sender held the lock")
	}
	// The holder exits (its descriptor closes): the waiting sender goes on.
	time.AfterFunc(200*time.Millisecond, func() { held.Close() })
	before := uint64(time.Now().UnixNano())
	sendSpoolLocked(t.Context(), dir, collector.URL, collector.Client())
	if len(got) != 1 {
		t.Fatalf("sent %d, want 1 once the lock was released", len(got))
	}
	var req colmetricpb.ExportMetricsServiceRequest
	if err := proto.Unmarshal(got[0], &req); err != nil {
		t.Fatal(err)
	}
	p := req.ResourceMetrics[0].ScopeMetrics[0].Metrics[0].GetSum().DataPoints[0]
	if p.TimeUnixNano < before || p.StartTimeUnixNano != hourAgo || p.GetAsInt() != 3 {
		t.Errorf("point = %v, want time re-stamped to now and the rest kept", p)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.pb")); len(left) != 0 {
		t.Errorf("spool left behind: %v", left)
	}
}

// The age prune leaves the lock file alone, however old it is.
func TestSpoolPruneKeepsLock(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, ".send.lock")
	os.WriteFile(lock, nil, 0o600)
	week := time.Now().Add(-8 * 24 * time.Hour)
	os.Chtimes(lock, week, week)
	pruneSpool(dir)
	if _, err := os.Stat(lock); err != nil {
		t.Errorf("lock file pruned: %v", err)
	}
}

// A filesystem where flock fails outright sends at once, unlocked, instead
// of waiting out the context as if the lock were held.
func TestSpoolSendsWhenFlockUnsupported(t *testing.T) {
	orig := flock
	flock = func(int, int) error { return syscall.ENOLCK }
	defer func() { flock = orig }()

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "1-1.pb"), []byte("x"), 0o600)
	sent := 0
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sent++ }))
	defer collector.Close()

	start := time.Now()
	sendSpoolLocked(t.Context(), dir, collector.URL, collector.Client())
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %s, want no wait", took)
	}
	if sent != 1 {
		t.Errorf("sent %d, want 1", sent)
	}
}

// A file another sender has claimed is not sent again, and a claim is given
// back when the send fails, so the next run still has the file.
func TestSpoolClaim(t *testing.T) {
	dir := t.TempDir()
	mine := filepath.Join(dir, "1-1.pb")
	theirs := filepath.Join(dir, "2-1.pb")
	os.WriteFile(mine, []byte("mine"), 0o600)
	os.WriteFile(theirs, []byte("theirs"), 0o600)
	if _, ok := claim(theirs); !ok {
		t.Fatal("claim failed")
	}
	if _, ok := claim(theirs); ok {
		t.Fatal("second claim of the same file succeeded")
	}

	var got []string
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, string(b))
	}))
	defer collector.Close()
	sendSpool(t.Context(), dir, collector.URL, collector.Client())
	if len(got) != 1 || got[0] != "mine" {
		t.Errorf("sent %q, want only the unclaimed file", got)
	}
	if _, err := os.Stat(theirs + ".sending"); err != nil {
		t.Errorf("another sender's claim disturbed: %v", err)
	}

	os.WriteFile(mine, []byte("mine"), 0o600)
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failing.Close()
	sendSpool(t.Context(), dir, failing.URL, failing.Client())
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("claim not given back after a 503: %v", err)
	}
	failing.Close()
	sendSpool(t.Context(), dir, failing.URL, failing.Client())
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("claim not given back after a network error: %v", err)
	}
}

// Exit ends the run's own send of an earlier spool and gives its claim back,
// so the child sends the file instead of it being left claimed, unsent.
func TestShutdownGivesClaimBack(t *testing.T) {
	telemetryOn(t)
	arrived := make(chan struct{}, 1)
	hole := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body) // so the server sees the client hang up
		select {
		case arrived <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer hole.Close()
	endpoint := hole.URL + "/"
	t.Setenv("NAV_PILOT_TELEMETRY_ENDPOINT", endpoint)
	d := spoolDir(spoolRoot(), "dev", endpoint)
	os.MkdirAll(d, 0o700)
	f := filepath.Join(d, "1-1.pb")
	os.WriteFile(f, []byte("x"), 0o600)

	r, err := InitTelemetry(t.Context(), "dev", "false")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.(*otelTelemetry); !ok {
		t.Fatalf("telemetry off in test: %T", r)
	}
	// Bounded: a hang here lasts until go test's timeout kills the binary,
	// and a killed binary leaves its t.TempDir in $TMPDIR.
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the earlier spool was never sent")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	start := time.Now()
	r.Shutdown(ctx)
	if took := time.Since(start); took > time.Second {
		t.Errorf("Shutdown took %s", took)
	}
	if _, err := os.Stat(f); err != nil {
		t.Errorf("claim not given back at exit: %v", err)
	}
}
