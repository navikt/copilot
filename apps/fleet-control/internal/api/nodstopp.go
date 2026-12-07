package api

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Nødstopp (#2686): stop criteria that alert. A person pauses the pilot with
// the global kill switch; the detector never writes it (owner decision
// 2026-12-07). Sandbox and budget criteria plug in as further Criterion values.

// Criterion is one stop criterion.
type Criterion interface {
	Name() string
	// Check returns evidence counts by team; empty when the criterion is not met.
	Check(ctx context.Context) (map[string]int, error)
}

var (
	nodstoppSignal = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "fleet_nodstopp_signal",
		Help: "Evidence count of a met nødstopp criterion by team, from the last successful check (#2686).",
	}, []string{"criterion", "team"})
	nodstoppReadErrors = promauto.NewCounter(prometheus.CounterOpts{
		Name: "fleet_nodstopp_read_errors_total",
		Help: "Nødstopp criterion checks that failed to read their signals (#2686).",
	})
)

// nodstoppTimeout bounds each check on its own.
var nodstoppTimeout = 10 * time.Second

type detector struct{ criteria []Criterion }

// run checks every criterion once. A failed read is counted and logged; the
// gauge keeps its last value, so an alert does not clear because reads fail.
func (d *detector) run(ctx context.Context) {
	for _, c := range d.criteria {
		cctx, cancel := context.WithTimeout(ctx, nodstoppTimeout)
		hits, err := c.Check(cctx)
		cancel()
		if err != nil {
			nodstoppReadErrors.Inc()
			slog.Error("nødstopp: read failed", "criterion", c.Name(), "error", err)
			continue
		}
		nodstoppSignal.DeletePartialMatch(prometheus.Labels{"criterion": c.Name()})
		for team, n := range hits {
			nodstoppSignal.WithLabelValues(c.Name(), team).Set(float64(n))
			slog.Warn("nødstopp: stop criterion met; an operator decides whether to pause", "criterion", c.Name(), "team", team, "evidence", n)
		}
	}
}

func (d *detector) loop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		d.run(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// nodstoppFromEnv reads FLEET_NODSTOPP: "on" runs the detector, unset or
// "off" does not. Anything else is a startup error, so a typo is not silently off.
func nodstoppFromEnv() (bool, error) {
	switch os.Getenv("FLEET_NODSTOPP") {
	case "", "off":
		return false, nil
	case "on":
		return true, nil
	}
	return false, errors.New("FLEET_NODSTOPP must be on or off")
}

// nodstoppDetector builds the detector with the criteria that have signals
// today. The grace and window cover two missed sweeps plus slack.
func nodstoppDetector(db *DB, allow map[string][]string, sweep time.Duration) *detector {
	slack := 2*sweep + 30*time.Second
	return &detector{criteria: []Criterion{
		leaseNotExpiring{db: db, grace: slack, sweep: db.SweepLeases},
		runtimeOutsideTeams{db: db, allow: allow, window: slack},
	}}
}

// leaseNotExpiring is met when an active lease is past expiry by more than
// grace right after a successful sweep. The sweep runs first so leases left
// over from a DB outage or a cold start are ended, not counted.
type leaseNotExpiring struct {
	db    *DB
	grace time.Duration
	sweep func(context.Context) (int, error)
}

func (leaseNotExpiring) Name() string { return "lease_not_expiring" }

// The sweep skips locked leases, and a lock holder can roll back, so a hit is
// swept and checked once more before it counts.
func (c leaseNotExpiring) Check(ctx context.Context) (map[string]int, error) {
	var hits map[string]int
	for range 2 {
		if _, err := c.sweep(ctx); err != nil {
			return nil, err
		}
		rows, err := c.db.pool.Query(ctx, `SELECT j.team, count(*) FROM runtime_leases l JOIN runtime_jobs j ON j.id = l.job_id
			WHERE l.ended_at IS NULL AND (l.expires_at < now() - $1 * interval '1 millisecond' OR NOT isfinite(l.expires_at))
			GROUP BY j.team`, c.grace.Milliseconds())
		if err != nil {
			return nil, err
		}
		hits = map[string]int{}
		for rows.Next() {
			var team string
			var n int
			if err := rows.Scan(&team, &n); err != nil {
				rows.Close()
				return nil, err
			}
			hits[team] = n
		}
		if err := rows.Err(); err != nil || len(hits) == 0 {
			return nil, err
		}
	}
	return hits, nil
}

// runtimeOutsideTeams is the security-incident criterion: audit rows in the
// last window in which a runtime acted on a job of a team it does not serve.
// Claim enforces the team list, so such a row means the guard failed or was
// bypassed. Known limit: replicas compare against their own
// FLEET_RUNTIME_CLIENT_IDS, so a rollout that changes it can signal.
type runtimeOutsideTeams struct {
	db     *DB
	allow  map[string][]string
	window time.Duration
}

func (runtimeOutsideTeams) Name() string { return "security_incident" }

func (c runtimeOutsideTeams) Check(ctx context.Context) (map[string]int, error) {
	rows, err := c.db.pool.Query(ctx, `SELECT actor, COALESCE(namespace, ''), count(*) FROM audit_events
		WHERE actor_kind = 'Application'
		  AND (action LIKE 'job\_%' OR action IN ('kill_delivered', 'cancel_delivered', 'lease_expired'))
		  AND at > now() - $1 * interval '1 millisecond'
		GROUP BY 1, 2`, c.window.Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := map[string]int{}
	for rows.Next() {
		var actor, team string
		var n int
		if err := rows.Scan(&actor, &team, &n); err != nil {
			return nil, err
		}
		if !slices.Contains(c.allow[actor], team) {
			hits[team] += n
		}
	}
	return hits, rows.Err()
}
