package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

// Runtime routes for fleet-runtime workers; the run contract is in runs.go.

// ActiveLease is the gateway's view of a live pair (runUID, leaseID). Every field is read in one
// statement with the liveness check, so fleet-gateway never pairs a live lease with other grants.
// A kjøring that is stopping has no live lease, so there is no command field.
type ActiveLease struct {
	RunUID          string    `json:"run_uid"`
	SessionUID      string    `json:"session_uid"`
	Team            string    `json:"team"`
	LeaseID         string    `json:"lease_id"`
	TraceID         string    `json:"trace_id"`
	LeaseTTLSeconds int       `json:"lease_ttl_seconds"`
	LeaseExpiresAt  time.Time `json:"lease_expires_at"`
	// Principal, Profile and Grants come from the agentøkt's pinned profile generation.
	Principal string       `json:"principal"`
	Profile   LeaseProfile `json:"profile"`
	Grants    []LeaseGrant `json:"grants"`
	// PolicyVersion says how to read the grants (part 14.7). A gateway refuses grants from a version it
	// does not know.
	PolicyVersion int `json:"policyVersion"`
}

// leasePolicyVersion 1: every grant carries approval, Required or None.
const leasePolicyVersion = 1

// Approval of a grant's tool calls (part 5): anything above read needs a decision first.
const (
	ApprovalRequired = "Required"
	ApprovalNone     = "None"
)

// approvalCapable: the caller sent Fleet-Capabilities: approval=v1, so it asks for a decision before a
// call under an approval: Required grant. Without it those grants are left out (part 12, 14.7), so a
// gateway older than the approval flow never lets a write through unapproved.
func approvalCapable(r *http.Request) bool {
	for _, v := range r.Header.Values("Fleet-Capabilities") {
		for c := range strings.SplitSeq(v, ",") {
			if strings.TrimSpace(c) == "approval=v1" {
				return true
			}
		}
	}
	return false
}

// LeaseProfile is the AgentProfile generation the agentøkt was created under.
type LeaseProfile struct {
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Generation int    `json:"generation"`
	// UID is the profile resource's uid; a profile deleted and created again gets a new one (#3745).
	UID string `json:"uid"`
}

// LeaseGrant is one MCP grant of that generation: route "<namespace>/<name>", its tools and max_risk (lower case).
type LeaseGrant struct {
	Route   string   `json:"route"`
	Tools   []string `json:"tools"`
	MaxRisk string   `json:"max_risk"`
	// Approval is Required or None; a gateway reads a missing or unknown value as Required.
	Approval string `json:"approval"`
}

// sweepLoop runs SweepLeases every interval until ctx ends, so leases expire
// even when no runtime claims.
func sweepLoop(ctx context.Context, d *DB, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if n, err := d.SweepLeases(sctx); err != nil {
			slog.Error("lease sweep failed", "error", err)
		} else if n > 0 {
			slog.Info("lease sweep", "expired", n)
		}
		cancel()
		// Its own budget, so a slow lease sweep cannot starve the token deletion.
		tctx, tcancel := context.WithTimeout(ctx, 10*time.Second)
		if n, err := d.SweepRunTokens(tctx); err != nil {
			slog.Error("run token sweep failed", "error", err)
		} else if n > 0 {
			slog.Info("run token sweep", "deleted", n)
		}
		tcancel()
		// Stored answers can hold agentøkt content; delete them at expiry even when no keyed write follows.
		ictx, icancel := context.WithTimeout(ctx, 10*time.Second)
		if err := d.sweepIdempotencyKeys(ictx); err != nil {
			slog.Error("idempotency sweep failed", "error", err)
		}
		icancel()
	}
}

// sweepIntervalFromEnv reads FLEET_RUNTIME_SWEEP_INTERVAL (1s to 5m, default 15s).
func sweepIntervalFromEnv() (time.Duration, error) {
	raw := os.Getenv("FLEET_RUNTIME_SWEEP_INTERVAL")
	if raw == "" {
		return 15 * time.Second, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < time.Second || d > 5*time.Minute {
		return 0, errors.New("FLEET_RUNTIME_SWEEP_INTERVAL must be a duration from 1s to 5m")
	}
	return d, nil
}

// runtimeAuth lets only fleet-runtime's Entra app tokens through: idtyp=app
// and an azp on the exact allowlist.
type runtimeAuth struct {
	a     *auth.Authz
	allow map[string][]string // the manifest: client id to the teams that seed its RuntimeBinding
	ttl   time.Duration
	// maxRuntime is each kjøring's deadline, counted from its claim.
	maxRuntime time.Duration
	wait       time.Duration
}

// runtimeAuthFromEnv reads FLEET_RUNTIME_CLIENT_IDS (comma-separated
// <Entra client id>=<team>[|<team>...]) and FLEET_RUNTIME_LEASE_TTL. An unset allowlist returns nil:
// the /runtime routes are not mounted.
func runtimeAuthFromEnv(a *auth.Authz) (*runtimeAuth, error) {
	ra, err := newRuntimeAuth(a, os.Getenv("FLEET_RUNTIME_CLIENT_IDS"), os.Getenv("FLEET_RUNTIME_LEASE_TTL"))
	if ra == nil || err != nil {
		return ra, err
	}
	if raw := os.Getenv("FLEET_RUNTIME_MAX_JOB_RUNTIME"); raw != "" {
		if ra.maxRuntime, err = time.ParseDuration(raw); err != nil || ra.maxRuntime < time.Minute || ra.maxRuntime > 24*time.Hour {
			return nil, errors.New("FLEET_RUNTIME_MAX_JOB_RUNTIME must be a duration from 1m to 24h")
		}
	}
	return ra, nil
}

func newRuntimeAuth(a *auth.Authz, ids, ttlRaw string) (*runtimeAuth, error) {
	allow := map[string][]string{}
	for entry := range strings.SplitSeq(ids, ",") {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}
		// A runtime claims only the kjøringer of the teams it serves (#2854).
		id, teamList, _ := strings.Cut(entry, "=")
		if id = strings.TrimSpace(id); id == "" {
			return nil, errors.New("FLEET_RUNTIME_CLIENT_IDS: an entry has no client id")
		}
		var teams []string
		for team := range strings.SplitSeq(teamList, "|") {
			if !dnsLabelRegex.MatchString(team) {
				return nil, fmt.Errorf("FLEET_RUNTIME_CLIENT_IDS: %s needs =<team>[|<team>...] with valid team names", id)
			}
			teams = append(teams, team)
		}
		if a.KnownClient(id) {
			return nil, fmt.Errorf("FLEET_RUNTIME_CLIENT_IDS: %s is already another caller", id)
		}
		allow[id] = teams
	}
	if len(allow) == 0 {
		return nil, nil
	}
	ttl := defaultLeaseTTL
	if ttlRaw != "" {
		var err error
		if ttl, err = time.ParseDuration(ttlRaw); err != nil || ttl < 10*time.Second || ttl > 10*time.Minute {
			return nil, errors.New("FLEET_RUNTIME_LEASE_TTL must be a duration from 10s to 10m")
		}
	}
	return &runtimeAuth{a: a, allow: allow, ttl: ttl, maxRuntime: defaultMaxRuntime, wait: claimWait}, nil
}

type runtimeHandler func(w http.ResponseWriter, r *http.Request, js runStore, runtime string) error

// runtimeRoute needs a runtime worker admitted by routeTable (403 otherwise)
// and the database (503).
func (s *server) runtimeRoute(h runtimeHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r.Context())
		if c == nil || c.typ != callerRuntimeWorker {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		js := s.runs()
		if js == nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		// The manifest admitted the client; it also needs an approved binding (#3603). Claim rechecks in its transaction.
		if db, ok := js.(*DB); ok {
			ctx, cancel := dbCtx(r)
			bound, err := db.RuntimeBound(ctx, c.azp)
			cancel()
			if err != nil {
				writeAPIError(w, "runtime", err)
				return
			}
			if !bound {
				http.Error(w, "no approved RuntimeBinding for this client", http.StatusForbidden)
				return
			}
		}
		writeAPIError(w, "runtime", h(w, r, js, c.azp))
	}
}

func (s *server) runs() runStore {
	if box := s.store.Load(); box != nil {
		js, _ := box.snapshotStore.(runStore)
		return js
	}
	return nil
}

func (s *server) activeLease(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var runUID, leaseID string
	var ok bool
	if q := r.URL.Query(); !q.Has("lease_id") && callerOf(r.Context()).isRuntimeGateway() {
		// fleet-gateway-runtime knows only the run, from the actor JWT; a run has one lease (run_leases_one_per_run).
		runUID = q.Get("run_uid")
		if len(q["run_uid"]) != 1 || !uuidRegex.MatchString(runUID) {
			http.Error(w, "run_uid must be a lowercase UUID", http.StatusBadRequest)
			return
		}
	} else if runUID, leaseID, ok = leasePair(w, r); !ok {
		return
	}
	js := s.runs()
	if js == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := dbCtx(r)
	defer cancel()
	l, err := js.ActiveLease(ctx, runUID, leaseID)
	if err != nil {
		writeAPIError(w, "active lease lookup", err)
		return
	}
	if !approvalCapable(r) {
		l.Grants = slices.DeleteFunc(l.Grants, func(g LeaseGrant) bool { return g.Approval != ApprovalNone })
	}
	writeJSON(w, l)
}

func dbCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 5*time.Second)
}

func (ra *runtimeAuth) claim(w http.ResponseWriter, r *http.Request, js runStore, runtime string) error {
	var req ClaimRequest
	if err := decodeBody(w, r, &req); err != nil {
		return err
	}
	if !claimTokenRegex.MatchString(req.ClaimToken) {
		return refuse(http.StatusBadRequest, ReasonBadRequest, "claim_token must be 16 to 128 characters of [A-Za-z0-9._-]")
	}
	deadline := time.Now().Add(ra.wait)
	for {
		ctx, cancel := dbCtx(r)
		l, err := js.Claim(ctx, runtime, req.ClaimToken, ra.ttl)
		cancel()
		if err == nil {
			writeJSON(w, l)
			return nil
		}
		if !errors.Is(err, errNoRun) {
			return err
		}
		// shortcut: polls every second; LISTEN/NOTIFY if claim load matters.
		if time.Until(deadline) < time.Second {
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		select {
		case <-r.Context().Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

func validLease(run, lease string) error {
	if !uuidRegex.MatchString(run) || !uuidRegex.MatchString(lease) {
		return refuse(http.StatusBadRequest, ReasonBadRequest, "run_uid and lease_id must be lowercase UUIDs")
	}
	return nil
}

func (ra *runtimeAuth) heartbeat(w http.ResponseWriter, r *http.Request, js runStore, runtime string) error {
	var req RunLeaseRequest
	if err := decodeBody(w, r, &req); err != nil {
		return err
	}
	if err := validLease(req.RunUID, req.LeaseID); err != nil {
		return err
	}
	ctx, cancel := dbCtx(r)
	defer cancel()
	out, err := js.Heartbeat(ctx, runtime, req.RunUID, req.LeaseID, ra.ttl)
	if err == nil {
		writeJSON(w, out)
	}
	return err
}

func finish(ok bool) runtimeHandler {
	return func(w http.ResponseWriter, r *http.Request, js runStore, runtime string) error {
		var req FinishRequest
		if err := decodeBody(w, r, &req); err != nil {
			return err
		}
		if err := validLease(req.RunUID, req.LeaseID); err != nil {
			return err
		}
		if !reasonRegex.MatchString(req.Reason) || len(req.Message) > 500 {
			return refuse(http.StatusBadRequest, ReasonBadRequest, "reason must match [A-Za-z]{1,64} and message be at most 500 characters")
		}
		ctx, cancel := dbCtx(r)
		defer cancel()
		if err := js.Finish(ctx, runtime, req.RunUID, req.LeaseID, ok, req.Reason, req.Message); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

// writeAuthError answers a failed token check and reports whether err was nil.
func writeAuthError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, auth.ErrUnauthorized):
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	default:
		slog.Error("token introspection failed", "error", err)
		http.Error(w, "token validation unavailable", http.StatusServiceUnavailable)
	}
	return false
}

// writeAPIError answers an apiError with its code and anything else with 503.
func writeAPIError(w http.ResponseWriter, what string, err error) {
	if err == nil {
		return
	}
	if apiErr, ok := errors.AsType[*apiError](err); ok {
		http.Error(w, apiErr.msg, apiErr.code)
		return
	}
	if status, ok := errors.AsType[*statusError](err); ok {
		http.Error(w, status.msg, status.code)
		return
	}
	slog.Error(logSafe(what)+" failed", "error", logSafe(err.Error()))
	http.Error(w, "database unavailable", http.StatusServiceUnavailable)
}
