package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/navikt/copilot/fleet-gateway/internal/metrics"
	"github.com/navikt/copilot/fleet-gateway/internal/routing"
)

type fakeFleetControl struct {
	srv         *httptest.Server
	texasStatus int
	status      int
	body        any
	etag        string
	requests    atomic.Int32
	lastINM     string
	ignoreINM   bool   // answer 200 even when If-None-Match matches
	checkedAt   string // Fleet-Checked-At header; "-" omits it, "" means now
}

func snapRoute(name string) map[string]any {
	return map[string]any{
		"namespace": "copilot", "name": name, "path": "/mcp/copilot/" + name,
		"target": "dev-gcp:copilot:" + name, "upstream_url": "http://" + name + ".copilot/",
		"enabled": true, "tools": []string{"whoami"},
	}
}

// primaryRoute is newTestEnv's only route, so its primary resource.
func primaryRoute() map[string]any {
	return map[string]any{
		"namespace": "team-etterlevelse", "name": "etterlevelse", "path": "/mcp/team-etterlevelse/etterlevelse",
		"target": "dev-gcp:team-etterlevelse:nav-etterlevelse-mcp", "upstream_url": "http://nav-etterlevelse-mcp.team-etterlevelse",
		"enabled": true, "tools": []string{"whoami"},
	}
}

func snapBody(gen int, routes ...map[string]any) map[string]any {
	return map[string]any{"schema_version": 1, "generation": gen, "routes": routes}
}

func newFakeFleetControl(t *testing.T) *fakeFleetControl {
	f := &fakeFleetControl{texasStatus: http.StatusOK, status: http.StatusOK, etag: `"e1"`, body: snapBody(1, primaryRoute(), snapRoute("alpha"), snapRoute("beta"))}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		switch r.URL.Path {
		case "/texas":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if f.texasStatus != http.StatusOK || in["target"] != "api://dev-gcp.copilot.fleet-control/.default" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "m2m"})
		case "/internal/v1/snapshots/routes":
			if r.Header.Get("Authorization") != "Bearer m2m" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f.lastINM = r.Header.Get("If-None-Match")
			w.Header().Set("ETag", f.etag)
			switch f.checkedAt {
			case "":
				w.Header().Set("Fleet-Checked-At", time.Now().UTC().Format(time.RFC3339Nano))
			case "-":
			default:
				w.Header().Set("Fleet-Checked-At", f.checkedAt)
			}
			if f.lastINM == f.etag && !f.ignoreINM {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.WriteHeader(f.status)
			body := f.body
			if m, ok := body.(map[string]any); ok {
				if _, set := m["checked_at"]; !set {
					m = maps.Clone(m)
					m["checked_at"] = time.Now().UTC().Format(time.RFC3339Nano)
					body = m
				}
			}
			_ = json.NewEncoder(w).Encode(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func fleetControlGateway(t *testing.T, f *fakeFleetControl) (*Gateway, *fleetControlRoutes) {
	t.Helper()
	gw := newTestEnv(t).gw
	gw.cfg.FleetControlURL = f.srv.URL
	gw.cfg.TexasTokenEndpoint = f.srv.URL + "/texas"
	gw.cfg.FleetControlAudience = "api://dev-gcp.copilot.fleet-control/.default"
	// Rebuild through newGateway so the startup route table is the production one.
	gw, err := newGateway(gw.cfg, gw.now)
	if err != nil {
		t.Fatal(err)
	}
	return gw, &fleetControlRoutes{cfg: gw.cfg, client: f.srv.Client()}
}

func routePaths(gw *Gateway) []string {
	var out []string
	for _, r := range gw.table().Routes {
		out = append(out, r.Route)
	}
	return out
}

func TestSnapshotDataClassLenient(t *testing.T) {
	f := newFakeFleetControl(t)
	gw, src := fleetControlGateway(t, f)
	classified, malformed, missing, null := primaryRoute(), snapRoute("alpha"), snapRoute("beta"), snapRoute("gamma")
	classified["data_class"] = "Fortrolig"
	classified["tool_risk"] = "malformed"
	malformed["data_class"] = json.Number("1e400")
	empty := snapRoute("delta")
	empty["data_class"] = ""
	malformed["tool_risk"] = map[string]string{"whoami": "read"}
	null["data_class"] = nil
	f.body = snapBody(1, classified, malformed, missing, null, empty)

	gw.syncRoutes(context.Background(), src)
	routes := gw.table().Routes
	if len(routes) != 5 {
		t.Fatalf("snapshot loaded %d routes, want 5", len(routes))
	}
	if got := routes[0].DataClass; got != "Fortrolig" {
		t.Errorf("classified route DataClass = %q, want Fortrolig", got)
	}
	if got := routes[1].DataClass; got != "unknown" || routes[1].ToolRisk["whoami"] != "read" {
		t.Errorf("malformed data_class: DataClass = %q, tool_risk = %v; want unknown class and whoami=read", got, routes[1].ToolRisk)
	}
	for i, name := range map[int]string{2: "missing", 3: "null", 4: "empty"} {
		if got := routes[i].DataClass; got != "unknown" {
			t.Errorf("%s data_class: DataClass = %q, want unknown", name, got)
		}
	}
}

func TestSameGenerationPolicy(t *testing.T) {
	for _, tc := range []struct {
		field   string
		value   any
		restart bool
	}{
		{"data_class", "Intern", false},
		{"tool_risk", map[string]string{"whoami": "read"}, false},
		{"extensions", []string{"skills"}, false},
		{"data_class", "Intern", true},
	} {
		name := tc.field
		if tc.restart {
			name += "_after_restart"
		}
		t.Run(name, func(t *testing.T) {
			f := newFakeFleetControl(t)
			f.ignoreINM = true // compare 200 bodies even if the ETag matches
			route := primaryRoute()
			route["data_class"] = "Fortrolig"
			route["tool_risk"] = map[string]string{"whoami": "write"}
			body := snapBody(4, route)
			body["checked_at"] = time.Now().UTC().Format(time.RFC3339Nano)
			f.body = body
			gw, src := fleetControlGateway(t, f)
			gw.syncRoutes(t.Context(), src)
			if gw.awaitingSnapshot() {
				t.Fatal("initial snapshot was not applied")
			}
			if tc.restart {
				gw = restartGateway(t, gw)
				src = &fleetControlRoutes{cfg: gw.cfg, client: f.srv.Client()}
				gw.loadStoredSnapshot(t.Context(), src)
				if gw.awaitingSnapshot() {
					t.Fatal("stored snapshot was not applied")
				}
			} else if routes, err := src.fetch(t.Context(), gw.table()); err != nil || len(routes) != 1 {
				t.Fatalf("identical snapshot was not accepted: %v", err)
			}
			route[tc.field] = tc.value
			if _, err := src.fetch(t.Context(), gw.table()); err == nil || !strings.Contains(err.Error(), "changed body without a new generation") {
				t.Fatalf("expected rejection of same-generation %s change, got %v", tc.field, err)
			}
		})
	}
}

func TestRouteSyncSwapsThenHonoursETag(t *testing.T) {
	f := newFakeFleetControl(t)
	gw, src := fleetControlGateway(t, f)

	gw.syncRoutes(context.Background(), src)
	if got := routePaths(gw); len(got) != 3 || got[1] != "/mcp/copilot/alpha" {
		t.Fatalf("routes after first sync = %v", got)
	}
	// The new table serves at once: beta answers 401 (auth), not 404 (unknown).
	rec := httptest.NewRecorder()
	gw.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp/copilot/beta", strings.NewReader(`{}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /mcp/copilot/beta = %d, want 401 from the swapped table", rec.Code)
	}

	f.body = snapBody(2) // would be rejected if read: proves 304 skips the body
	gw.syncRoutes(context.Background(), src)
	if f.lastINM != `"e1"` {
		t.Fatalf("If-None-Match = %q, want the stored ETag", f.lastINM)
	}
	if got := routePaths(gw); len(got) != 3 {
		t.Fatalf("304 changed the table: %v", got)
	}
}

func TestRouteSyncFailsClosed(t *testing.T) {
	bad := snapRoute("gamma")
	bad["upstream_url"] = "http://gamma.other-ns/"
	noTools := snapRoute("delta")
	delete(noTools, "tools")
	pathMismatch := snapRoute("eps")
	pathMismatch["path"] = "/mcp/copilot/other"

	noEnabled := snapRoute("zeta")
	delete(noEnabled, "enabled")
	delete(noEnabled, "tools")
	nullEnabled := snapRoute("eta")
	nullEnabled["enabled"] = nil
	nullEnabled["tools"] = nil

	cases := map[string]func(f *fakeFleetControl){
		"missing enabled":     func(f *fakeFleetControl) { f.body = snapBody(2, primaryRoute(), snapRoute("alpha"), noEnabled) },
		"null enabled":        func(f *fakeFleetControl) { f.body = snapBody(2, primaryRoute(), snapRoute("alpha"), nullEnabled) },
		"empty snapshot":      func(f *fakeFleetControl) { f.body = snapBody(2) },
		"invalid upstream":    func(f *fakeFleetControl) { f.body = snapBody(2, primaryRoute(), snapRoute("alpha"), bad) },
		"route without tools": func(f *fakeFleetControl) { f.body = snapBody(2, primaryRoute(), snapRoute("alpha"), noTools) },
		"path mismatch":       func(f *fakeFleetControl) { f.body = snapBody(2, primaryRoute(), snapRoute("alpha"), pathMismatch) },
		"older generation":    func(f *fakeFleetControl) { f.body = snapBody(0, primaryRoute(), snapRoute("alpha")) },
		"unknown schema": func(f *fakeFleetControl) {
			f.body = map[string]any{"schema_version": 2, "generation": 2, "routes": []any{snapRoute("alpha")}}
		},
		"fleet-control down": func(f *fakeFleetControl) {
			f.status, f.body = http.StatusServiceUnavailable, snapBody(2, primaryRoute(), snapRoute("zeta"))
		},
		"texas down": func(f *fakeFleetControl) {
			f.texasStatus, f.body = http.StatusInternalServerError, snapBody(2, primaryRoute(), snapRoute("zeta"))
		},
		"primary removed": func(f *fakeFleetControl) {
			f.body = map[string]any{"schema_version": 1, "generation": 2, "routes": []any{snapRoute("alpha"), snapRoute("beta")}}
		},
		"same generation, new body": func(f *fakeFleetControl) { f.body = snapBody(1, primaryRoute(), snapRoute("alpha")) },
		"same generation and etag, new body": func(f *fakeFleetControl) {
			f.ignoreINM, f.body = true, snapBody(1, primaryRoute(), snapRoute("alpha"))
		},
		"stale checked_at": func(f *fakeFleetControl) {
			f.body = snapBody(2, primaryRoute(), snapRoute("zeta"))
			f.body.(map[string]any)["checked_at"] = time.Now().Add(-maxSnapshotAge - time.Minute).Format(time.RFC3339)
		},
		"future checked_at": func(f *fakeFleetControl) {
			f.body = snapBody(2, primaryRoute(), snapRoute("zeta"))
			f.body.(map[string]any)["checked_at"] = time.Now().Add(maxSnapshotAge + time.Minute).Format(time.RFC3339)
		},
		"no checked_at": func(f *fakeFleetControl) {
			f.body = snapBody(2, primaryRoute(), snapRoute("zeta"))
			f.body.(map[string]any)["checked_at"] = nil
		},
		"malformed json": func(f *fakeFleetControl) { f.body = "not an object" },
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleetControl(t)
			gw, src := fleetControlGateway(t, f)
			gw.syncRoutes(context.Background(), src)
			good := routePaths(gw)

			breakIt(f)
			if !f.ignoreINM {
				f.etag = `"e2"`
			}
			gw.syncRoutes(context.Background(), src)
			if got := routePaths(gw); !slices.Equal(got, good) {
				t.Fatalf("bad snapshot replaced the table: %v, want %v", got, good)
			}
		})
	}
}

// #2797: a pod that starts while fleet-control, Texas or the snapshot is bad
// must serve no routes (503, not ready), never the Git file's.
func TestRouteSyncNoSnapshotAtStartupFailsClosed(t *testing.T) {
	cases := map[string]func(f *fakeFleetControl){
		"fleet-control down": func(f *fakeFleetControl) { f.srv.Close() },
		"fleet-control 503":  func(f *fakeFleetControl) { f.status = http.StatusServiceUnavailable },
		"texas down":         func(f *fakeFleetControl) { f.texasStatus = http.StatusInternalServerError },
		"unknown schema": func(f *fakeFleetControl) {
			f.body = map[string]any{"schema_version": 2, "generation": 1, "routes": []any{primaryRoute()}}
		},
		"malformed json":     func(f *fakeFleetControl) { f.body = "not an object" },
		"304 on first fetch": func(f *fakeFleetControl) { f.status = http.StatusNotModified },
		"empty routes":       func(f *fakeFleetControl) { f.body = snapBody(1) },
		"generation zero":    func(f *fakeFleetControl) { f.body = snapBody(0, primaryRoute()) },
		"stale checked_at": func(f *fakeFleetControl) {
			f.body = snapBody(1, primaryRoute(), snapRoute("alpha"))
			f.body.(map[string]any)["checked_at"] = time.Now().Add(-maxSnapshotAge - time.Minute).Format(time.RFC3339)
		},
		"no checked_at": func(f *fakeFleetControl) {
			f.body = snapBody(1, primaryRoute(), snapRoute("alpha"))
			f.body.(map[string]any)["checked_at"] = nil
		},
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleetControl(t)
			gw, src := fleetControlGateway(t, f)
			breakIt(f)
			failures := testutil.ToFloat64(metrics.RouteSyncFailures)
			gw.syncRoutes(context.Background(), src)
			if got := testutil.ToFloat64(metrics.RouteSyncFailures); got != failures+1 {
				t.Fatalf("metrics.RouteSyncFailures = %v, want %v", got, failures+1)
			}
			if got := routePaths(gw); len(got) != 0 {
				t.Fatalf("routes = %v, want none before the first snapshot", got)
			}
			rec := httptest.NewRecorder()
			gw.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp/team-etterlevelse/etterlevelse", strings.NewReader(`{}`)))
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("Git route = %d, want 503", rec.Code)
			}
			rec = httptest.NewRecorder()
			gw.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("/ready = %d, want 503", rec.Code)
			}

			// First valid snapshot: routes served and ready.
			f2 := newFakeFleetControl(t)
			src.cfg.FleetControlURL, src.cfg.TexasTokenEndpoint, src.client = f2.srv.URL, f2.srv.URL+"/texas", f2.srv.Client()
			gw.syncRoutes(context.Background(), src)
			rec = httptest.NewRecorder()
			gw.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
			if len(routePaths(gw)) != 3 || rec.Code != http.StatusOK {
				t.Fatalf("after snapshot: routes %v, /ready %d", routePaths(gw), rec.Code)
			}
		})
	}
}

func TestRouteSyncReorderKeepsPrimary(t *testing.T) {
	f := newFakeFleetControl(t)
	gw, src := fleetControlGateway(t, f)
	primary := gw.table().PrimaryResource
	f.body = map[string]any{"schema_version": 1, "generation": 1, "routes": []any{snapRoute("beta"), snapRoute("alpha"), primaryRoute()}}
	gw.syncRoutes(context.Background(), src)
	if got := routePaths(gw); len(got) != 3 || got[0] != "/mcp/copilot/beta" {
		t.Fatalf("reordered snapshot not applied: %v", got)
	}
	if gw.table().PrimaryResource != primary {
		t.Fatalf("primary resource = %q, want %q", gw.table().PrimaryResource, primary)
	}
}

func TestRouteSyncAppliesLargeShrink(t *testing.T) {
	f := newFakeFleetControl(t)
	gw, src := fleetControlGateway(t, f)
	many := []map[string]any{primaryRoute()}
	for _, n := range []string{"a", "b", "c", "d", "e", "g", "h", "i"} {
		many = append(many, snapRoute(n))
	}
	f.body = map[string]any{"schema_version": 1, "generation": 1, "routes": many}
	gw.syncRoutes(context.Background(), src)
	good := routePaths(gw)
	if len(good) != 9 {
		t.Fatalf("setup: %v", good)
	}
	f.body, f.etag = map[string]any{"schema_version": 1, "generation": 2, "routes": many[:5]}, `"e2"` // drops 4 of 9, limit 3
	gw.syncRoutes(context.Background(), src)
	// fleet-control owns the shrink rule and exempts revocations: a big drop it publishes must apply.
	if got := routePaths(gw); len(got) != 5 {
		t.Fatalf("shrinking snapshot not applied: %v", got)
	}
}

func TestRouteSyncInitialisesMetricsForNewRoutes(t *testing.T) {
	f := newFakeFleetControl(t)
	gw, src := fleetControlGateway(t, f)
	f.body = map[string]any{"schema_version": 1, "generation": 1, "routes": []any{primaryRoute(), snapRoute("metricsonly")}}
	gw.syncRoutes(context.Background(), src)
	got := 0
	for _, d := range gatherFamily("fleet_gateway_mcp_requests_total") {
		for _, l := range d.GetLabel() {
			if l.GetValue() == "/mcp/copilot/metricsonly" {
				got++
				break
			}
		}
	}
	if got == 0 {
		t.Fatal("no mcp_requests series for a route added by a snapshot")
	}
}

// fleet-control publishes a revoked route as disabled (#2688). Revoking the
// primary route must pass the primary-resource guard and stop serving it.
func TestRouteSyncRevokedPrimaryAnswers503(t *testing.T) {
	f := newFakeFleetControl(t)
	gw, src := fleetControlGateway(t, f)
	revoked := primaryRoute()
	revoked["enabled"] = false
	f.body = snapBody(1, revoked)
	gw.syncRoutes(context.Background(), src)
	if got := routePaths(gw); len(got) != 1 || !gw.table().Routes[0].Disabled() {
		t.Fatalf("revoked primary not applied as disabled: %v", got)
	}
	rec := httptest.NewRecorder()
	gw.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp/team-etterlevelse/etterlevelse", strings.NewReader(`{}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("revoked route = %d, want 503", rec.Code)
	}
}

func TestRouteSnapshotAgeGauge(t *testing.T) {
	count := func() int {
		n, err := testutil.GatherAndCount(prometheus.DefaultGatherer, "fleet_gateway_route_snapshot_age_seconds")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if lastRouteSync.Load() == 0 && count() != 0 {
		t.Fatal("age gauge emitted before the first snapshot")
	}
	f := newFakeFleetControl(t)
	gw, src := fleetControlGateway(t, f)
	f.body = map[string]any{"schema_version": 1, "generation": 1, "routes": []any{primaryRoute()}}
	gw.syncRoutes(context.Background(), src)
	if count() != 1 {
		t.Fatal("age gauge missing after a snapshot")
	}
	lastRouteSync.Store(time.Now().Add(-time.Minute).UnixNano())
	got, _ := prometheus.DefaultGatherer.Gather()
	for _, mf := range got {
		if mf.GetName() == "fleet_gateway_route_snapshot_age_seconds" {
			if v := mf.GetMetric()[0].GetGauge().GetValue(); v < 59 || v > 120 {
				t.Fatalf("age = %v, want about 60", v)
			}
		}
	}
}

// A 304 from a replica serving a stale copy must count as a failure and must
// not reset the age gauge.
func TestRouteSync304ChecksCheckedAt(t *testing.T) {
	for name, header := range map[string]string{
		"stale":   time.Now().Add(-maxSnapshotAge - time.Minute).UTC().Format(time.RFC3339Nano),
		"future":  time.Now().Add(maxSnapshotAge + time.Minute).UTC().Format(time.RFC3339Nano),
		"missing": "-",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleetControl(t)
			gw, src := fleetControlGateway(t, f)
			gw.syncRoutes(context.Background(), src)
			f.checkedAt = header
			synced := lastRouteSync.Load()
			failures := testutil.ToFloat64(metrics.RouteSyncFailures)
			gw.syncRoutes(context.Background(), src)
			if f.lastINM != f.etag {
				t.Fatal("fixture did not take the 304 path")
			}
			if testutil.ToFloat64(metrics.RouteSyncFailures) != failures+1 || lastRouteSync.Load() != synced {
				t.Fatal("a 304 with a bad Fleet-Checked-At must count a failure and not mark the sync")
			}
		})
	}
}

// A disabled route without tools is accepted and answers 503 (#2734); one with
// tools still set never forwards either.
func TestRouteSyncDisabledRouteNeedsNoTools(t *testing.T) {
	cases := map[string]func(r map[string]any){
		"missing tools": func(r map[string]any) { delete(r, "tools") },
		"null tools":    func(r map[string]any) { r["tools"] = nil },
		"empty tools":   func(r map[string]any) { r["tools"] = []string{} },
		"tools set":     func(map[string]any) {},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleetControl(t)
			gw, src := fleetControlGateway(t, f)
			off := snapRoute("alpha")
			off["enabled"] = false
			mutate(off)
			f.body = snapBody(1, primaryRoute(), off)
			gw.syncRoutes(context.Background(), src)
			if got := routePaths(gw); len(got) != 2 || !gw.table().Routes[1].Disabled() {
				t.Fatalf("snapshot with disabled route not applied: %v", got)
			}
			rec := httptest.NewRecorder()
			gw.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp/copilot/alpha", strings.NewReader(`{}`)))
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("disabled route = %d, want 503", rec.Code)
			}
		})
	}
}

// A route from fleet-control without data_class must not let confidential
// writes through (#3685). TestConfidentialRisk_EndToEnd has the Git-route control.
func TestSnapshotWithoutDataClassRefusesWrite(t *testing.T) {
	missing, null := primaryRoute(), primaryRoute()
	null["data_class"] = nil
	for name, route := range map[string]map[string]any{"missing": missing, "null": null} {
		t.Run(name, func(t *testing.T) {
			route["tools"] = []string{"put"}
			route["tool_risk"] = map[string]string{"put": "write"}
			f := newFakeFleetControl(t)
			f.body = snapBody(1, route)
			fcGateway, src := fleetControlGateway(t, f)
			fcGateway.syncRoutes(context.Background(), src)
			got := fcGateway.table().Routes[0]
			setup := func(gw *Gateway) {
				gw.cfg.RiskEnforcement = "enforce"
				gw.cfg.Routes[0].AllowedTools = got.AllowedTools
				gw.cfg.Routes[0].ToolRisk = got.ToolRisk
				gw.cfg.Routes[0].DataClass = got.DataClass
			}
			body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"put"}}`
			if _, forwarded, code, _ := auditRisk(t, body, setup, nil); code != http.StatusForbidden || forwarded != nil {
				t.Fatalf("code=%d forwarded=%q, want 403 and nothing upstream", code, forwarded)
			}
		})
	}
}

func TestSwapRoutesWarnsAboutUnclassifiedRoutes(t *testing.T) {
	gw := newTestEnv(t).gw
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	gw.swapRoutes([]routing.Route{{Route: "/mcp/a/unclassified", DataClass: "unknown"}, {Route: "/mcp/a/open", DataClass: "Aapen"}})
	if out := buf.String(); !strings.Contains(out, "without a known data_class") || !strings.Contains(out, "/mcp/a/unclassified") || strings.Contains(out, "/mcp/a/open") {
		t.Fatalf("want one warning naming only the unclassified route, got %q", out)
	}
}
