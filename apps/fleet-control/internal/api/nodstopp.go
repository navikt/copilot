package api

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Nødstopp (#2686): stop criteria that alert. A person pauses the pilot with
// the kill switch; the detector never writes it (owner decision F109,
// 2026-12-07). It writes only nodstopp_checkpoints and nodstopp_signals.
// Sandbox and budget criteria plug in as further Criterion values.

// Criterion is one stop criterion.
type Criterion interface {
	Name() string
	// Check returns the evidence seen since the given time; empty when the
	// criterion is not met. A criterion without history may ignore since.
	Check(ctx context.Context, since time.Time) ([]Hit, error)
}

// Hit is one piece of evidence. Ref identifies it within its criterion, so
// overlapping windows and several replicas record it once.
type Hit struct {
	Team string
	Ref  string
}

var (
	nodstoppSignal = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "fleet_nodstopp_signal",
		Help: "Unacknowledged evidence of a met nødstopp criterion by team, read from nodstopp_signals (#2686).",
	}, []string{"criterion", "team"})
	nodstoppReadErrors = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "fleet_nodstopp_read_errors_total",
		Help: "Nødstopp checks that failed to read or record their signals, by category: timeout, permission or other (#2686).",
	}, []string{"category"})
	nodstoppLastSuccess = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "fleet_nodstopp_last_success_timestamp",
		Help: "Unix time of the last successful check per nødstopp criterion on this replica (#2686).",
	}, []string{"criterion"})
)

// nodstoppFirstLookback is how far back a criterion reads before its first
// successful check.
const nodstoppFirstLookback = 24 * time.Hour

// nodstoppTimeout bounds each check on its own.
var nodstoppTimeout = 10 * time.Second

type signalKey struct{ criterion, team string }

type detector struct {
	db       *DB
	criteria []Criterion
	teams    map[string]bool // known teams; any other value is labelled unknown
	overlap  time.Duration   // re-read before the checkpoint, for rows committed late
	emitted  map[signalKey]bool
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

func readFailed(criterion string, err error) {
	cat := errCategory(err)
	nodstoppReadErrors.WithLabelValues(cat).Inc()
	slog.Error("nødstopp: read failed", "criterion", criterion, "category", cat, "sqlstate", sqlState(err))
}

// run checks every criterion once, records new evidence and sets the gauge
// from the unacknowledged signals. A failed read is counted and logged, and
// the gauge keeps its last value, so an alert does not clear because reads fail.
// Last success moves only when both the check and the gauge refresh
// succeeded, so a blind gauge raises FleetNodstoppCheckStale. A shutdown is
// not counted as a read error.
func (d *detector) run(ctx context.Context) {
	var ok []string
	for _, c := range d.criteria {
		cctx, cancel := context.WithTimeout(ctx, nodstoppTimeout)
		err := d.check(cctx, c)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			readFailed(c.Name(), err)
			continue
		}
		ok = append(ok, c.Name())
	}
	cctx, cancel := context.WithTimeout(ctx, nodstoppTimeout)
	defer cancel()
	if err := d.refresh(cctx); err != nil {
		if ctx.Err() == nil {
			readFailed("signals", err)
		}
		return
	}
	for _, c := range ok {
		nodstoppLastSuccess.WithLabelValues(c).SetToCurrentTime()
	}
}

// check reads from the shared checkpoint minus the overlap, so a restart or
// another replica's progress never skips evidence, then records the hits and
// moves the checkpoint to the database time the read started, in one transaction.
func (d *detector) check(ctx context.Context, c Criterion) error {
	// The first attempt stores where reading starts (nodstoppFirstLookback
	// back) and retries reuse it, so nothing before the first successful check
	// is skipped. checked_at is written only with a successful check.
	if _, err := d.db.pool.Exec(ctx, `INSERT INTO nodstopp_checkpoints (criterion, first_from) VALUES ($1, now() - $2 * interval '1 millisecond') ON CONFLICT DO NOTHING`,
		c.Name(), nodstoppFirstLookback.Milliseconds()); err != nil {
		return err
	}
	var since, started time.Time
	if err := d.db.pool.QueryRow(ctx, `SELECT COALESCE(checked_at - $2 * interval '1 millisecond', first_from), now() FROM nodstopp_checkpoints WHERE criterion = $1`,
		c.Name(), d.overlap.Milliseconds()).Scan(&since, &started); err != nil {
		return err
	}
	hits, err := c.Check(ctx, since)
	if err != nil {
		return err
	}
	// One statement in ref order, so replicas inserting overlapping hits
	// cannot deadlock.
	slices.SortFunc(hits, func(a, b Hit) int { return strings.Compare(a.Ref, b.Ref) })
	refs := make([]string, len(hits))
	teams := make([]string, len(hits))
	for i, h := range hits {
		refs[i], teams[i] = h.Ref, d.teamLabel(h.Team)
	}
	var met []string
	err = pgx.BeginFunc(ctx, d.db.pool, func(tx pgx.Tx) error {
		rows, xerr := tx.Query(ctx, `INSERT INTO nodstopp_signals (criterion, ref, team)
			SELECT $1, r, t FROM unnest($2::text[], $3::text[]) WITH ORDINALITY AS u(r, t, o) ORDER BY o
			ON CONFLICT DO NOTHING RETURNING team`, c.Name(), refs, teams)
		if xerr != nil {
			return xerr
		}
		met, xerr = pgx.CollectRows(rows, pgx.RowTo[string])
		if xerr != nil {
			return xerr
		}
		// GREATEST ignores the NULL before the first success.
		_, xerr = tx.Exec(ctx, `UPDATE nodstopp_checkpoints SET checked_at = GREATEST(checked_at, $2) WHERE criterion = $1`, c.Name(), started)
		return xerr
	})
	if err != nil {
		return err
	}
	for _, team := range met {
		slog.Warn("nødstopp: stop criterion met; an operator decides whether to pause", "criterion", c.Name(), "team", team)
	}
	return nil
}

// refresh sets fleet_nodstopp_signal from the unacknowledged signals. Every
// replica reads the same rows, so a restart does not clear an alert.
func (d *detector) refresh(ctx context.Context) error {
	rows, err := d.db.pool.Query(ctx, `SELECT criterion, team, count(*) FROM nodstopp_signals WHERE acked_at IS NULL GROUP BY 1, 2`)
	if err != nil {
		return err
	}
	defer rows.Close()
	now := map[signalKey]int{}
	for rows.Next() {
		var k signalKey
		var n int
		if err := rows.Scan(&k.criterion, &k.team, &n); err != nil {
			return err
		}
		// Rows are bounded on insert; bound them again, since anyone with
		// database access can write the table.
		if !slices.ContainsFunc(d.criteria, func(c Criterion) bool { return c.Name() == k.criterion }) {
			k.criterion = "unknown"
		}
		k.team = d.teamLabel(k.team)
		now[k] += n
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Update continuing series in place, so a scrape never sees one missing.
	for k := range d.emitted {
		if _, ok := now[k]; !ok {
			nodstoppSignal.DeleteLabelValues(k.criterion, k.team)
		}
	}
	d.emitted = map[signalKey]bool{}
	for k, n := range now {
		nodstoppSignal.WithLabelValues(k.criterion, k.team).Set(float64(n))
		d.emitted[k] = true
	}
	return nil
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

// nodstoppFromEnv reads FLEET_NODSTOPP: "on" runs the detector, unset does
// not. Anything else is a startup error, so a typo is not silently off.
func nodstoppFromEnv() (bool, error) {
	switch os.Getenv("FLEET_NODSTOPP") {
	case "":
		return false, nil
	case "on":
		return true, nil
	}
	return false, errors.New("FLEET_NODSTOPP must be on or unset")
}

// nodstoppDetector builds the detector with the criteria that have signals
// today. Grace and overlap cover two missed sweeps plus slack. allow (the env
// list) only bounds the team labels; the criterion reads RuntimeBinding.
func nodstoppDetector(db *DB, allow map[string][]string, sweep time.Duration) *detector {
	for _, c := range []string{"timeout", "permission", "other"} {
		nodstoppReadErrors.WithLabelValues(c) // start at 0, so the first failure shows in increase()
	}
	slack := 2*sweep + 30*time.Second
	teams := map[string]bool{}
	for _, ts := range allow {
		for _, t := range ts {
			teams[t] = true
		}
	}
	return &detector{db: db, teams: teams, overlap: slack, criteria: []Criterion{
		leaseNotExpiring{db: db, grace: slack},
		runtimeOutsideTeams{db: db},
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

// A lease the sweeper ended late since the checkpoint also counts, so a stall
// that recovered while the detector was down is still reported.
func (c leaseNotExpiring) Check(ctx context.Context, since time.Time) ([]Hit, error) {
	rows, err := c.db.pool.Query(ctx, `SELECT j.team, l.id::text FROM runtime_leases l JOIN runtime_jobs j ON j.id = l.job_id
		WHERE (l.ended_at IS NULL AND (l.expires_at < now() - $1 * interval '1 millisecond' OR NOT isfinite(l.expires_at)))
		   OR (l.ended_at > $2 AND l.ended_at > l.expires_at + $1 * interval '1 millisecond')`, c.grace.Milliseconds(), since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Hit, error) {
		var h Hit
		return h, r.Scan(&h.Team, &h.Ref)
	})
}

// runtimeActions are the audit actions a runtime's own request writes.
// lease_expired is written by the sweeper with the runtime as actor, so it is
// not a runtime action. Heartbeats are not audited (known gap).
// Finish writes "job_" + the final state.
var runtimeActions = []string{"job_claimed", "job_succeeded", "job_failed", "job_killed", "job_cancelled", "kill_delivered", "cancel_delivered"}

// runtimeOutsideTeams is the security-incident criterion: audit rows since
// the checkpoint in which a runtime acted on a job of a team its RuntimeBinding
// does not name (#3603). Claim enforces the binding, so such a row means the
// guard failed or was bypassed. A row counts as served only inside the current
// generation's approval interval: from approved_at (or always, for a binding
// seeded from the env, which carries the env era) to the revocation. A binding
// proposed again has no interval yet, so older rows on it signal.
type runtimeOutsideTeams struct {
	db *DB
}

func (runtimeOutsideTeams) Name() string { return "security_incident" }

func (c runtimeOutsideTeams) Check(ctx context.Context, since time.Time) ([]Hit, error) {
	// shortcut: at is the writing transaction's start, so a row committed more
	// than the overlap after it starts is missed; runtime transactions are short.
	// Move to a commit-ordered cursor if they grow long.
	// shortcut: the minute before approved_at covers a claim transaction that
	// started before the approval committed; tighten if claims get slower.
	rows, err := c.db.pool.Query(ctx, `SELECT e.id, COALESCE(e.namespace, '') FROM audit_events e
		WHERE e.actor_kind = 'Application' AND e.action = ANY($1) AND e.at > $2
		  AND NOT EXISTS (SELECT 1 FROM runtime_bindings b WHERE b.client_id = e.actor AND e.namespace = ANY(b.teams)
		                  AND (b.proposed_by = $3 OR e.at >= b.approved_at - interval '1 minute') -- NULL approved_at never covers
		                  AND (b.state = 'approved' OR (b.state = 'revoked' AND e.at <= b.decided_at)))`, runtimeActions, since, envBinder)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Hit, error) {
		var id int64
		var h Hit
		err := r.Scan(&id, &h.Team)
		h.Ref = strconv.FormatInt(id, 10)
		return h, err
	})
}
