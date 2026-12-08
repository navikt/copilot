package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

// Runtime routes for fleet-runtime workers; the run contract is in runs.go.

// WorkloadClientID is the client id the app's job was ordered with, from the job row, never from the
// caller; null for a person's job from my-copilot (#3756).
type ActiveLease struct {
	JobID            int64     `json:"job_id"`
	Team             string    `json:"team"`
	Attempt          int       `json:"attempt"`
	LeaseID          string    `json:"lease_id"`
	WorkloadClientID *string   `json:"workload_client_id"`
	LeaseTTLSeconds  int       `json:"lease_ttl_seconds"`
	LeaseExpiresAt   time.Time `json:"lease_expires_at"`
	// Command is continue or cancel (kill never matches). The Vertex proxy starts no call while it is cancel (#3369).
	Command string `json:"command"`
	// Principal, Profile and Grants come from the job row and its pinned profile generation, read in the
	// same statement as the lease, so fleet-gateway never pairs a live lease with other grants (#3768).
	Principal string       `json:"principal"`
	Profile   LeaseProfile `json:"profile"`
	Grants    []LeaseGrant `json:"grants"`
}

// LeaseProfile is the AgentProfile generation a job was ordered under.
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
		if n, err := d.SweepOrdererTokens(tctx); err != nil {
			slog.Error("orderer token sweep failed", "error", err)
		} else if n > 0 {
			slog.Info("orderer token sweep", "deleted", n)
		}
		tcancel()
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
	// maxRuntime is each job's deadline, counted from its first claim.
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
		// A runtime claims only the jobs of the teams it serves (#2854).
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

// teamRe is a Kubernetes namespace name (DNS-1123 label).
var teamRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// leaseQuery reads team, job_id and attempt, answering 400 for a bad one.
func leaseQuery(w http.ResponseWriter, r *http.Request) (team string, jobID int64, attempt int, ok bool) {
	q := r.URL.Query()
	jobID, err := strconv.ParseInt(q.Get("job_id"), 10, 64)
	if err != nil || jobID <= 0 || strconv.FormatInt(jobID, 10) != q.Get("job_id") {
		http.Error(w, "job_id must be a positive integer", http.StatusBadRequest)
		return "", 0, 0, false
	}
	// 32 bits: runtime_jobs.attempts is a Postgres INT, so a larger value must be a 400, not a database error.
	attempt64, err := strconv.ParseInt(q.Get("attempt"), 10, 32)
	attempt = int(attempt64)
	if err != nil || attempt <= 0 || strconv.Itoa(attempt) != q.Get("attempt") {
		http.Error(w, "attempt must be a positive integer", http.StatusBadRequest)
		return "", 0, 0, false
	}
	team = q.Get("team")
	if !teamRe.MatchString(team) {
		http.Error(w, "team must be a namespace name", http.StatusBadRequest)
		return "", 0, 0, false
	}
	return team, jobID, attempt, true
}

func (s *server) activeLease(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	team, jobID, attempt, ok := leaseQuery(w, r)
	if !ok {
		return
	}
	js := s.runs()
	if js == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := dbCtx(r)
	defer cancel()
	l, err := js.ActiveLease(ctx, team, jobID, attempt)
	if err != nil {
		writeAPIError(w, "active lease lookup", err)
		return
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
	slog.Error(what+" failed", "error", err)
	http.Error(w, "database unavailable", http.StatusServiceUnavailable)
}
