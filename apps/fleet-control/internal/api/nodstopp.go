package api

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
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
	nodstoppReadErrors = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "fleet_nodstopp_read_errors_total",
		Help: "Nødstopp criterion checks that failed to read their signals, by category: timeout, permission or other (#2686).",
	}, []string{"category"})
)

// nodstoppTimeout bounds each check on its own.
var nodstoppTimeout = 10 * time.Second

type detector struct {
	criteria []Criterion
	teams    map[string]bool // known teams; any other value is labelled unknown
	emitted  map[string]map[string]int
}

// teamLabel bounds label values and keeps free text from the database out of
// labels and logs.
func (d *detector) teamLabel(team string) string {
	if d.teams[team] {
		return team
	}
	return "unknown"
}

// errCategory names a failed read without its message, which can hold SQL or data.
func errCategory(err error) string {
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &pg) && pg.Code == "57014":
		return "timeout"
	case errors.As(err, &pg) && pg.Code == "42501":
		return "permission"
	}
	return "other"
}

func sqlState(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code
	}
	return ""
}

// run checks every criterion once. A failed read is counted and logged; the
// gauge keeps its last value, so an alert does not clear because reads fail.
func (d *detector) run(ctx context.Context) {
	for _, c := range d.criteria {
		cctx, cancel := context.WithTimeout(ctx, nodstoppTimeout)
		hits, err := c.Check(cctx)
		cancel()
		if err != nil {
			cat := errCategory(err)
			nodstoppReadErrors.WithLabelValues(cat).Inc()
			slog.Error("nødstopp: read failed", "criterion", c.Name(), "category", cat, "sqlstate", sqlState(err))
			continue
		}
		byLabel := map[string]int{}
		for team, n := range hits {
			byLabel[d.teamLabel(team)] += n
		}
		// Update continuing series in place, so a scrape never sees one missing.
		for team := range d.emitted[c.Name()] {
			if _, ok := byLabel[team]; !ok {
				nodstoppSignal.DeleteLabelValues(c.Name(), team)
			}
		}
		for team, n := range byLabel {
			nodstoppSignal.WithLabelValues(c.Name(), team).Set(float64(n))
			slog.Warn("nødstopp: stop criterion met; an operator decides whether to pause", "criterion", c.Name(), "team", team, "evidence", n)
		}
		if d.emitted == nil {
			d.emitted = map[string]map[string]int{}
		}
		d.emitted[c.Name()] = byLabel
	}
}

func (d *detector) loop(ctx context.Context, interval time.Duration) {
	for _, c := range []string{"timeout", "permission", "other"} {
		nodstoppReadErrors.WithLabelValues(c) // start at 0, so the first failure shows in increase()
	}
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
	teams := map[string]bool{}
	for _, ts := range allow {
		for _, t := range ts {
			teams[t] = true
		}
	}
	return &detector{teams: teams, criteria: []Criterion{
		leaseNotExpiring{db: db, grace: slack},
		runtimeOutsideTeams{db: db, allow: allow, window: slack},
	}}
}

// leaseNotExpiring is met when an active lease is past expiry by more than
// grace, the sign of a stalled sweeper. It only reads: the sweep loop ends
// leases, the detector reports when it does not.
type leaseNotExpiring struct {
	db    *DB
	grace time.Duration
}

func (leaseNotExpiring) Name() string { return "lease_not_expiring" }

func (c leaseNotExpiring) Check(ctx context.Context) (map[string]int, error) {
	rows, err := c.db.pool.Query(ctx, `SELECT j.team, count(*) FROM runtime_leases l JOIN runtime_jobs j ON j.id = l.job_id
		WHERE l.ended_at IS NULL AND (l.expires_at < now() - $1 * interval '1 millisecond' OR NOT isfinite(l.expires_at))
		GROUP BY j.team`, c.grace.Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := map[string]int{}
	for rows.Next() {
		var team string
		var n int
		if err := rows.Scan(&team, &n); err != nil {
			return nil, err
		}
		hits[team] = n
	}
	return hits, rows.Err()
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
