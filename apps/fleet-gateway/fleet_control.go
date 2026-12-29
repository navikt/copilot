package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/navikt/copilot/fleet-gateway/internal/httpx"
	"github.com/navikt/copilot/fleet-gateway/internal/metrics"
	"github.com/navikt/copilot/fleet-gateway/internal/policy"
	"github.com/navikt/copilot/fleet-gateway/internal/routing"
)

// Routes come only from fleet-control (#2641). Until the first valid snapshot,
// live or stored (#2892), MCP routes answer 503 and /ready fails (#2797).
// PRIMARY_RESOURCE pins the resource every snapshot must keep.
const (
	routesSourceFleetControl = "fleet-control"

	fleetControlSyncInterval = 30 * time.Second
	// Leaves room for the storedSnapshot envelope under the seal limit (#2892).
	maxSnapshotBytes = sealMaxPlaintext - 4<<10
	// maxSnapshotAge bounds checked_at: a snapshot fleet-control has not
	// confirmed against its database for this long may be stale (#2849).
	maxSnapshotAge = 10 * time.Minute
)

// fleetControlRoutes fetches the routes snapshot. It is used by one goroutine
// at a time, so etag and generation need no lock.
type fleetControlRoutes struct {
	cfg        *Config
	client     *http.Client
	etag       string
	generation int64
	routesHash [sha256.Size]byte // of the accepted generation's routes
	policyHash [sha256.Size]byte
	accepted   []byte // body of the last accepted snapshot, persisted by syncRoutes
	checkedAt  time.Time
	// storePending is set when storing the accepted snapshot failed.
	storePending bool
}

type routesSnapshot struct {
	SchemaVersion int       `json:"schema_version"`
	Generation    int64     `json:"generation"`
	CheckedAt     time.Time `json:"checked_at"`
	Routes        []struct {
		Namespace   string   `json:"namespace"`
		Name        string   `json:"name"`
		Path        string   `json:"path"`
		Target      string   `json:"target"`
		UpstreamURL string   `json:"upstream_url"`
		Enabled     *bool    `json:"enabled"`
		Tools       []string `json:"tools"`
		// toolRisk is decoded apart (decodeToolRisk) so the routes hash, and
		// with it every stored snapshot, stays as before #2964.
		toolRisk map[string]string
		// extensions is decoded apart too, for the same reason.
		extensions policy.Extensions
		dataClass  string
	} `json:"routes"`
}

// m2mToken gets an app token for fleet-control from Texas.
func (f *fleetControlRoutes) m2mToken(ctx context.Context) (_ string, err error) {
	payload, err := json.Marshal(map[string]string{"identity_provider": "entra_id", "target": f.cfg.FleetControlAudience})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.cfg.TexasTokenEndpoint, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	defer func() { metrics.ObserveTexasRequest(start, err) }()
	resp, err := f.client.Do(req) //nolint:gosec // endpoint validated at startup
	if err != nil {
		return "", fmt.Errorf("texas token request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("texas token request: status %d", resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, httpx.MaxUpstreamBodyBytes)).Decode(&out); err != nil {
		return "", errors.New("invalid texas token response")
	}
	token, _ := out["access_token"].(string)
	if token == "" {
		return "", errors.New("invalid texas token response")
	}
	return token, nil
}

// fetch returns the validated routes, or nil routes and no error when the
// snapshot is unchanged (304). Any error means: keep what you have.
func (f *fleetControlRoutes) fetch(ctx context.Context, current *routing.Table) ([]routing.Route, error) {
	token, err := f.m2mToken(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.cfg.FleetControlURL+"/internal/v1/snapshots/routes", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if f.etag != "" {
		req.Header.Set("If-None-Match", f.etag)
	}
	resp, err := f.client.Do(req) //nolint:gosec // URL validated at startup
	if err != nil {
		return nil, fmt.Errorf("fleet-control request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotModified && f.etag != "":
		// A replica serving a stale copy answers 304 too; refuse it so the age gauge keeps rising.
		checked, perr := time.Parse(time.RFC3339Nano, resp.Header.Get("Fleet-Checked-At"))
		if perr != nil {
			return nil, errors.New("304 without a valid Fleet-Checked-At header")
		}
		if err = checkFresh(checked); err != nil {
			return nil, err
		}
		return nil, nil
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("fleet-control: status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSnapshotBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read snapshot: %w", err)
	}
	snap, routes, hash, policyHash, err := f.parseSnapshot(raw, current, true)
	if err != nil {
		return nil, err
	}
	if snap.Generation == f.generation && (hash != f.routesHash || policyHash != f.policyHash) {
		return nil, fmt.Errorf("snapshot generation %d changed body without a new generation", snap.Generation)
	}
	// The stored fallback must not pin the live generation after a database restore.
	if f.accepted != nil && snap.Generation < f.generation {
		return nil, fmt.Errorf("snapshot generation %d is older than %d", snap.Generation, f.generation)
	}
	// No shrink guard here: fleet-control applies it between its own
	// publications and exempts revocations. Comparing with this table instead
	// could reject valid snapshots forever and keep revoked routes live.
	f.etag = resp.Header.Get("ETag")
	f.generation = snap.Generation
	f.routesHash = hash
	f.policyHash = policyHash
	f.accepted = raw
	f.checkedAt = snap.CheckedAt
	return routes, nil
}

// parseSnapshot validates a snapshot body, live or stored. checkAge applies
// the past bound of maxSnapshotAge; a stored snapshot skips it (#2892).
func (f *fleetControlRoutes) parseSnapshot(raw []byte, current *routing.Table, checkAge bool) (routesSnapshot, []routing.Route, [sha256.Size]byte, [sha256.Size]byte, error) {
	var snap routesSnapshot
	var hash, policyHash [sha256.Size]byte
	if len(raw) > maxSnapshotBytes {
		return snap, nil, hash, policyHash, errors.New("snapshot too large")
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return snap, nil, hash, policyHash, fmt.Errorf("parse snapshot: %w", err)
	}
	if snap.SchemaVersion != 1 {
		return snap, nil, hash, policyHash, fmt.Errorf("unsupported snapshot schema_version %d", snap.SchemaVersion)
	}
	if snap.Generation <= 0 {
		return snap, nil, hash, policyHash, fmt.Errorf("snapshot generation %d must be positive", snap.Generation)
	}
	// A missing checked_at parses as zero and is refused here, so an old
	// fleet-control fails closed at startup and static afterwards.
	if snap.CheckedAt.IsZero() {
		return snap, nil, hash, policyHash, errors.New("snapshot has no checked_at")
	}
	if err := checkFresh(snap.CheckedAt); err != nil && (checkAge || snap.CheckedAt.After(time.Now())) {
		return snap, nil, hash, policyHash, err
	}
	routesJSON, err := json.Marshal(snap.Routes)
	if err != nil {
		return snap, nil, hash, policyHash, err
	}
	hash = sha256.Sum256(routesJSON)
	decodeToolRisk(raw, &snap)
	routes, err := snapshotRoutes(snap)
	if err != nil {
		return snap, nil, hash, policyHash, err
	}
	type routePolicy struct {
		Path       string
		DataClass  string
		ToolRisk   map[string]string
		Extensions policy.Extensions
	}
	policies := make([]routePolicy, len(routes))
	for i := range routes {
		route := &routes[i]
		route.FullRouteID = f.cfg.BaseURL + route.Route
		policies[i] = routePolicy{Path: route.Route, DataClass: route.DataClass, ToolRisk: route.ToolRisk, Extensions: route.Extensions}
	}
	// The primary resource is the token audience in PRM: never move it to another route.
	if _, ok := (&routing.Table{Routes: routes}).ByResource(current.PrimaryResource); !ok {
		return snap, nil, hash, policyHash, fmt.Errorf("snapshot drops the primary resource %q", current.PrimaryResource)
	}
	policyJSON, err := json.Marshal(policies) // JSON sorts ToolRisk keys by tool name.
	if err != nil {
		return snap, nil, hash, policyHash, err
	}
	return snap, routes, hash, sha256.Sum256(policyJSON), nil
}

// checkFresh refuses a checked_at more than maxSnapshotAge in the past or the future.
func checkFresh(checked time.Time) error {
	if age := time.Since(checked); age > maxSnapshotAge || age < -maxSnapshotAge {
		return fmt.Errorf("snapshot checked_at %s is more than %s from now", checked.Format(time.RFC3339), maxSnapshotAge)
	}
	return nil
}

// syncRoutes fetches once and swaps the route table on a new, valid snapshot.
func (g *Gateway) syncRoutes(ctx context.Context, f *fleetControlRoutes) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	routes, err := f.fetch(ctx, g.table())
	if err != nil {
		metrics.RouteSyncFailures.Inc()
		slog.Warn("fleet-control routes not updated, keeping current table", "error", err, "routes", len(g.table().Routes))
		return
	}
	markRouteSynced(time.Now())
	if routes == nil {
		if f.storePending { // a 304 must not skip a store that failed earlier
			f.storePending = !g.storeSnapshot(ctx, f)
		}
		return
	}
	g.swapRoutes(routes)
	metrics.RoutesFromStore.Set(0)
	slog.Info("route table loaded from fleet-control", "routes", len(routes), "generation", f.generation)
	f.storePending = !g.storeSnapshot(ctx, f)
}

const unknownDataClass = "unknown"

func (g *Gateway) swapRoutes(routes []routing.Route) {
	var unclassified []string
	for _, r := range routes {
		if r.DataClass == unknownDataClass {
			unclassified = append(unclassified, r.Route)
		}
	}
	if len(unclassified) > 0 {
		slog.Warn("routes without a known data_class: writes count as confidential", "routes", unclassified, "risk_enforcement", g.cfg.RiskEnforcement)
	}
	rt := routing.NewTable(routes)
	rt.PrimaryResource = g.table().PrimaryResource // parseSnapshot checked it is in routes
	previous := g.routeTable.Swap(rt)
	metrics.SetRouteStatus(rt, previous, g.cfg.DisabledRoutes)
	metrics.RoutesLoaded.Set(float64(len(routes)))
	metrics.Init(routes) // idempotent; pre-creates series for new routes and tools
}

// storedSnapshot is the last accepted live snapshot, kept in the gateway's
// own store so a pod can start while fleet-control is down (#2892). Body is
// the response as received, compacted; the other fields must agree with it.
type storedSnapshot struct {
	Body       json.RawMessage `json:"body"` // raw JSON, not base64, so the envelope stays under the seal limit; Marshal compacts it
	Generation int64           `json:"generation"`
	Hash       string          `json:"hash"` // hex sha256 of the routes, as in fleetControlRoutes.routesHash
	CheckedAt  time.Time       `json:"checked_at"`
}

const (
	kindRouteSnapshot = "route_snapshot"
	routeSnapshotKey  = "fleet-control"
	// Age is alert-only (#2826), so the row must outlive any outage.
	routeSnapshotTTL = 10 * 365 * 24 * time.Hour
)

// storeSnapshot persists the snapshot fetch just accepted. Failure only logs:
// the live table is already in place.
func (g *Gateway) storeSnapshot(ctx context.Context, f *fleetControlRoutes) bool {
	raw, err := json.Marshal(storedSnapshot{Body: f.accepted, Generation: f.generation, Hash: hex.EncodeToString(f.routesHash[:]), CheckedAt: f.checkedAt})
	// The newer checked_at wins. Not generation, which can reset when
	// fleet-control's database is restored. The row stays sealed (integrity
	// against DB writers), and SealedStore has no CompareAndSwap for sealed kinds.
	// shortcut: two replicas can race between Get and Put and store the older snapshot, so a restarting pod can authorize requests using stale data_class until it accepts the next live snapshot.
	if err == nil {
		var old []byte
		var ok bool
		// A row that cannot be read (corrupt, other key) counts as absent, or it would block storage until its TTL.
		if old, ok, err = g.store.Get(ctx, kindRouteSnapshot, routeSnapshotKey); err != nil {
			slog.Warn("stored route snapshot unreadable, replacing it", "error", err)
			ok = false
		}
		var cur storedSnapshot
		if ok && json.Unmarshal(old, &cur) == nil && cur.CheckedAt.After(f.checkedAt) {
			return true
		}
		if err = g.store.Put(ctx, kindRouteSnapshot, routeSnapshotKey, raw, routeSnapshotTTL); err == nil {
			return true
		}
	}
	slog.Warn("could not store route snapshot, retrying on the next poll", "error", err)
	return false
}

// loadStoredSnapshot serves the stored snapshot when startup found no live
// one. It skips the age bound and sets the baseline for same-generation checks.
func (g *Gateway) loadStoredSnapshot(ctx context.Context, f *fleetControlRoutes) {
	raw, ok, err := g.store.Get(ctx, kindRouteSnapshot, routeSnapshotKey)
	if err != nil || !ok {
		slog.Warn("no stored route snapshot to start from", "error", err)
		return
	}
	var st storedSnapshot
	if err = json.Unmarshal(raw, &st); err != nil {
		slog.Error("stored route snapshot rejected", "error", err)
		return
	}
	snap, routes, hash, policyHash, err := f.parseSnapshot(st.Body, g.table(), false)
	if err == nil && (snap.Generation != st.Generation || hex.EncodeToString(hash[:]) != st.Hash || !snap.CheckedAt.Equal(st.CheckedAt)) {
		err = errors.New("stored generation, hash or checked_at does not match the body")
	}
	if err != nil {
		slog.Error("stored route snapshot rejected", "error", err)
		return
	}
	f.generation = snap.Generation
	f.routesHash = hash
	f.policyHash = policyHash
	g.swapRoutes(routes)
	metrics.RoutesFromStore.Set(1)
	markRouteSynced(snap.CheckedAt) // age counts from checked_at, so the stale alert fires
	slog.Warn("route table loaded from stored snapshot, fleet-control unreachable", "routes", len(routes), "generation", snap.Generation, "age", time.Since(snap.CheckedAt).Round(time.Second).String())
}

// awaitingSnapshot reports that no valid snapshot has arrived yet.
// A valid snapshot is never empty, so an empty table means none has arrived.
func (g *Gateway) awaitingSnapshot() bool {
	return len(g.table().Routes) == 0
}

// startRouteSync syncs at startup and then every interval until ctx ends.
func (g *Gateway) startRouteSync(ctx context.Context, interval time.Duration) {
	f := &fleetControlRoutes{cfg: g.cfg, client: g.cfg.HTTPClient}
	g.syncRoutes(ctx, f)
	if g.awaitingSnapshot() {
		g.loadStoredSnapshot(ctx, f)
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				g.syncRoutes(ctx, f)
			}
		}
	}()
}

var (
	lastRouteSync     atomic.Int64 // unix nanoseconds of the last successful fetch, 0 before the first
	routeSyncAgeGauge sync.Once
)

// markRouteSynced records a successful fetch (new or unchanged snapshot). The
// age gauge is registered on the first one, so no series exists before it (#2637).
// A stored snapshot passes its checked_at instead of now.
func markRouteSynced(at time.Time) {
	lastRouteSync.Store(at.UnixNano())
	routeSyncAgeGauge.Do(func() {
		promauto.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "fleet_gateway_route_snapshot_age_seconds",
			Help: "Seconds since fleet-gateway last fetched a valid or unchanged fleet-control route snapshot. Absent until the first one.",
		}, func() float64 { return time.Since(time.Unix(0, lastRouteSync.Load())).Seconds() })
	})
}

// snapshotRoutes validates snapshot routes by the same rules as the Git file.
func snapshotRoutes(snap routesSnapshot) ([]routing.Route, error) {
	routes := make([]routing.Route, 0, len(snap.Routes))
	for _, r := range snap.Routes {
		if r.Path != "/mcp/"+r.Namespace+"/"+r.Name {
			return nil, fmt.Errorf("route %q does not match %s/%s", r.Path, r.Namespace, r.Name)
		}
		// A missing or null enabled must not read as disabled: that would skip tool validation.
		if r.Enabled == nil {
			return nil, fmt.Errorf("route %q: enabled is required", r.Path)
		}
		enabled := *r.Enabled
		pr := routing.Route{Route: r.Path, Team: r.Namespace, Target: r.Target, UpstreamURL: r.UpstreamURL, Enabled: &enabled, Tools: r.Tools, ToolRisk: r.toolRisk, Extensions: r.extensions, DataClass: r.dataClass}
		// Same rules as the Git file; passAllTools is operator-only and never comes from fleet-control.
		if err := routing.ApplyToolPolicy(&pr); err != nil {
			return nil, err
		}
		routes = append(routes, pr)
	}
	return routing.Validate(routes) // rejects an empty list
}

// decodeToolRisk reads each route's tool_risk leniently (#2964): a missing or
// malformed map, or a non-string value, leaves the tool unknown, which counts
// as write. It never rejects a snapshot. data_class is "unknown" unless the
// route has a non-empty string: "" would turn the confidential-write check off
// for an older fleet-control that omits the field (#3685).
func decodeToolRisk(raw []byte, snap *routesSnapshot) {
	for i := range snap.Routes {
		snap.Routes[i].dataClass = unknownDataClass
	}
	var doc struct {
		Routes []json.RawMessage `json:"routes"`
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Routes) != len(snap.Routes) {
		return
	}
	for i, route := range doc.Routes {
		// Malformed tool metadata must not hide a confidential classification.
		var classification struct {
			DataClass json.RawMessage `json:"data_class"`
		}
		if json.Unmarshal(route, &classification) == nil && classification.DataClass != nil {
			var dataClass string
			if json.Unmarshal(classification.DataClass, &dataClass) == nil && dataClass != "" {
				snap.Routes[i].dataClass = dataClass
			}
		}
		var r struct {
			ToolRisk   map[string]any `json:"tool_risk"`
			Extensions []any          `json:"extensions"`
		}
		if json.Unmarshal(route, &r) != nil {
			continue
		}
		// extensions is read as leniently: an unknown or non-string entry enables nothing.
		for _, e := range r.Extensions {
			switch e {
			case "skills":
				snap.Routes[i].extensions.Skills = true
			case "apps":
				snap.Routes[i].extensions.Apps = true
			}
		}
		for tool, v := range r.ToolRisk {
			if s, ok := v.(string); ok {
				if snap.Routes[i].toolRisk == nil {
					snap.Routes[i].toolRisk = map[string]string{}
				}
				snap.Routes[i].toolRisk[tool] = s
			}
		}
	}
}
