package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

type fakeFleetControl struct {
	srv         *httptest.Server
	texasStatus int
	status      int
	body        any
	etag        string
	lastINM     string
}

func snapshotEntries(t *testing.T, n int) []json.RawMessage {
	t.Helper()
	var doc struct{ Servers []json.RawMessage }
	if err := json.Unmarshal(snapshotFixture, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Servers[:n]
}

func regSnap(gen int, servers []json.RawMessage) map[string]any {
	return map[string]any{"schema_version": 1, "generation": gen, "servers": servers}
}

func newFakeFleetControl(t *testing.T) *fakeFleetControl {
	f := &fakeFleetControl{texasStatus: http.StatusOK, status: http.StatusOK, etag: `"e1"`, body: regSnap(1, snapshotEntries(t, 2))}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/texas":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if f.texasStatus != http.StatusOK || in["target"] != "api://dev-gcp.copilot.fleet-control/.default" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "m2m"})
		case "/internal/v1/snapshots/registry":
			if r.Header.Get("Authorization") != "Bearer m2m" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f.lastINM = r.Header.Get("If-None-Match")
			w.Header().Set("ETag", f.etag)
			if f.lastINM == f.etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.WriteHeader(f.status)
			_ = json.NewEncoder(w).Encode(f.body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func fleetStore(t *testing.T, f *fakeFleetControl) *Store {
	t.Helper()
	t.Setenv("FLEET_CONTROL_URL", f.srv.URL)
	t.Setenv("NAIS_TOKEN_ENDPOINT", f.srv.URL+"/texas")
	t.Setenv("FLEET_CONTROL_AUDIENCE", "api://dev-gcp.copilot.fleet-control/.default")
	fleet, err := FleetControlFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	return NewStore(testConfig(t), fleet)
}

func serverNames(t *testing.T, s *Store) []string {
	t.Helper()
	servers := s.GetServers()
	var out []string
	for _, sr := range servers {
		out = append(out, sr.Server.Name)
	}
	return out
}

func TestFleetControlSnapshotThenETag(t *testing.T) {
	f := newFakeFleetControl(t)
	s := fleetStore(t, f)
	if n := len(serverNames(t, s)); n != 0 {
		t.Fatalf("store should be empty before the first snapshot, got %d servers", n)
	}
	if err := s.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := serverNames(t, s); len(got) != 2 {
		t.Fatalf("servers after snapshot = %v, want 2", got)
	}

	f.body = regSnap(2, nil) // would be rejected if read: proves 304 skips the body
	if err := s.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.lastINM != `"e1"` {
		t.Fatalf("If-None-Match = %q, want the stored ETag", f.lastINM)
	}
	if got := serverNames(t, s); len(got) != 2 {
		t.Fatalf("304 changed the servers: %v", got)
	}
}

func TestFleetControlFailsClosed(t *testing.T) {
	invalid := json.RawMessage(`{"name":"io.github.navikt/x","version":"1.0.0"}`)
	cases := map[string]func(t *testing.T, f *fakeFleetControl){
		"empty snapshot":   func(_ *testing.T, f *fakeFleetControl) { f.body = regSnap(2, []json.RawMessage{}) },
		"null servers":     func(_ *testing.T, f *fakeFleetControl) { f.body = regSnap(2, nil) },
		"invalid entry":    func(t *testing.T, f *fakeFleetControl) { f.body = regSnap(2, append(snapshotEntries(t, 1), invalid)) },
		"older generation": func(t *testing.T, f *fakeFleetControl) { f.body = regSnap(0, snapshotEntries(t, 3)) },
		"unknown schema": func(t *testing.T, f *fakeFleetControl) {
			b := regSnap(2, snapshotEntries(t, 3))
			b["schema_version"] = 2
			f.body = b
		},
		"fleet-control down": func(t *testing.T, f *fakeFleetControl) {
			f.status, f.body = http.StatusServiceUnavailable, regSnap(2, snapshotEntries(t, 3))
		},
		"texas down": func(t *testing.T, f *fakeFleetControl) {
			f.texasStatus, f.body = http.StatusInternalServerError, regSnap(2, snapshotEntries(t, 3))
		},
		"malformed json": func(_ *testing.T, f *fakeFleetControl) { f.body = "not an object" },
		"oversized": func(_ *testing.T, f *fakeFleetControl) {
			// valid snapshot (newer generation, real servers): only the size guard rejects it
			b := regSnap(2, snapshotEntries(t, 3))
			b["pad"] = strings.Repeat("x", maxSnapshotBytes)
			f.body = b
		},
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleetControl(t)
			s := fleetStore(t, f)
			if err := s.Reload(t.Context()); err != nil {
				t.Fatal(err)
			}
			good := serverNames(t, s)

			breakIt(t, f)
			f.etag = `"e2"`
			failures := testutil.ToFloat64(fleetControlFetchFailures)
			_ = s.Reload(t.Context())
			if testutil.ToFloat64(fleetControlFetchFailures) != failures+1 {
				t.Fatal("failed fetch was not counted")
			}
			if got := serverNames(t, s); !slices.Equal(got, good) {
				t.Fatalf("bad snapshot replaced the servers: %v, want %v", got, good)
			}
		})
	}
}

func TestFleetControlDownAtStartupServesEmptyList(t *testing.T) {
	f := newFakeFleetControl(t)
	cfg := testConfig(t)
	cfg.Store = fleetStore(t, f)
	f.status = http.StatusServiceUnavailable
	if err := cfg.Store.Reload(t.Context()); err == nil {
		t.Fatal("expected snapshot fetch to fail")
	}
	w := httptest.NewRecorder()
	serversListHandler(w, httptest.NewRequest(http.MethodGet, "/v0.1/servers", nil), cfg)
	var response struct{ Servers []json.RawMessage }
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || response.Servers == nil || len(response.Servers) != 0 {
		t.Fatalf("status %d, body %s; want 200 with an empty servers array", w.Code, w.Body)
	}
}

func TestFleetControlFromEnv(t *testing.T) {
	full := map[string]string{ //nolint:gosec // env names, not credentials
		"FLEET_CONTROL_URL":   "http://fleet-control",
		"NAIS_TOKEN_ENDPOINT": "http://texas/api/v1/token", "FLEET_CONTROL_AUDIENCE": "api://x/.default",
	}
	cases := []struct {
		name, unset, wantErr string
	}{
		{name: "no URL", unset: "FLEET_CONTROL_URL", wantErr: "FLEET_CONTROL_URL"},
		{name: "no Texas", unset: "NAIS_TOKEN_ENDPOINT", wantErr: "NAIS_TOKEN_ENDPOINT"},
		{name: "no audience", unset: "FLEET_CONTROL_AUDIENCE", wantErr: "FLEET_CONTROL_AUDIENCE"},
		{name: "full"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range full {
				t.Setenv(k, v)
			}
			if tc.unset != "" {
				t.Setenv(tc.unset, "")
			}
			f, err := FleetControlFromEnv()
			switch {
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
			case err != nil || f == nil:
				t.Fatalf("fleet = %v, err = %v", f, err)
			}
		})
	}
}

func TestSnapshotAgeTracksLastGoodFetch(t *testing.T) {
	f := newFakeFleetControl(t)
	s := fleetStore(t, f)
	s.fleet.lastSuccess = time.Now().Add(-time.Hour)
	f.status = http.StatusServiceUnavailable
	_ = s.Reload(t.Context())
	if age := testutil.ToFloat64(fleetControlSnapshotAge); age < 3500 {
		t.Fatalf("age after failure = %v, want about an hour", age)
	}
	f.status = http.StatusOK
	if err := s.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if age := testutil.ToFloat64(fleetControlSnapshotAge); age > 5 {
		t.Fatalf("age after good fetch = %v, want near 0", age)
	}
}

// A body cut at the limit also fails to parse, so only the error text proves
// the size guard (not the parser) rejected it.
func TestFleetControlOversizedHitsSizeGuard(t *testing.T) {
	f := newFakeFleetControl(t)
	s := fleetStore(t, f)
	b := regSnap(2, snapshotEntries(t, 3))
	b["pad"] = strings.Repeat("x", maxSnapshotBytes)
	f.body = b
	err := s.Reload(t.Context())
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("err = %v, want snapshot too large", err)
	}
}

func TestFleetControlServesRegistryOnlyEntries(t *testing.T) {
	f := newFakeFleetControl(t)
	f.body = regSnap(1, []json.RawMessage{
		json.RawMessage(`{"name":"example.com/external","description":"External server","version":"1.0.0","remotes":[{"type":"streamable-http","url":"https://mcp.example.com/mcp"}]}`),
	})
	s := fleetStore(t, f)
	if err := s.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := serverNames(t, s); !slices.Equal(got, []string{"example.com/external"}) {
		t.Fatalf("servers = %v, want example.com/external", got)
	}
}

func TestReadyFollowsFirstSnapshot(t *testing.T) {
	f := newFakeFleetControl(t)
	cfg := &Config{Store: fleetStore(t, f)}
	probe := func() int {
		w := httptest.NewRecorder()
		MakeReadyHandler(cfg)(w, httptest.NewRequest(http.MethodGet, "/ready", nil))
		return w.Code
	}
	f.status = http.StatusServiceUnavailable
	if err := cfg.Store.Reload(t.Context()); err == nil {
		t.Fatal("expected snapshot fetch to fail")
	}
	if got := probe(); got != http.StatusServiceUnavailable {
		t.Fatalf("ready before first snapshot = %d, want 503", got)
	}
	f.status = http.StatusOK
	if err := cfg.Store.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := probe(); got != http.StatusOK {
		t.Fatalf("ready after snapshot = %d, want 200", got)
	}
	f.status = http.StatusServiceUnavailable
	_ = cfg.Store.Reload(t.Context())
	if got := probe(); got != http.StatusOK {
		t.Fatalf("ready after fleet-control went down = %d, want 200", got)
	}
}
