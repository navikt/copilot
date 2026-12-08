package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

type fakeCriterion struct {
	name string
	hits []Hit
	err  error
}

func (f fakeCriterion) Name() string { return f.name }
func (f fakeCriterion) Check(context.Context, time.Time) ([]Hit, error) {
	return f.hits, f.err
}

func signal(criterion, team string) float64 {
	return testutil.ToFloat64(nodstoppSignal.WithLabelValues(criterion, team))
}

func readErrs(cat string) float64 {
	return testutil.ToFloat64(nodstoppReadErrors.WithLabelValues(cat))
}

var known = map[string]bool{"team-a": true}

func fakeDetector(e *jobEnv, cs ...Criterion) *detector {
	nodstoppSignal.Reset()
	nodstoppLastSuccess.Reset()
	return &detector{db: e.db, teams: known, overlap: time.Minute, criteria: cs}
}

func (e *jobEnv) count(q string) int {
	e.t.Helper()
	var n int
	if err := e.db.pool.QueryRow(context.Background(), q).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestNodstoppFromEnv(t *testing.T) {
	for v, want := range map[string]bool{"": false, "on": true} {
		t.Setenv("FLEET_NODSTOPP", v)
		if got, err := nodstoppFromEnv(); err != nil || got != want {
			t.Errorf("%q: %v %v", v, got, err)
		}
	}
	for _, v := range []string{"off", "yes", "ON"} {
		t.Setenv("FLEET_NODSTOPP", v)
		if _, err := nodstoppFromEnv(); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}

func TestNodstoppNeedsRuntimes(t *testing.T) {
	t.Setenv("FLEET_NODSTOPP", "on")
	t.Setenv("FLEET_RUNTIME_SWEEP_INTERVAL", "")
	t.Setenv("FLEET_RUNTIME_CLIENT_IDS", "")
	if _, err := New(Config{Authz: testAuthz(t), Teams: apisTeams, OperatorTeam: "team-b", AdminClientID: adminID}); err == nil || !strings.Contains(err.Error(), "FLEET_RUNTIME_CLIENT_IDS") {
		t.Fatal("FLEET_NODSTOPP=on without runtimes accepted")
	}
}

func TestErrCategory(t *testing.T) {
	for err, want := range map[error]string{
		context.DeadlineExceeded:         "timeout",
		&pgconn.PgError{Code: "57014"}:   "timeout",
		&pgconn.PgError{Code: "42501"}:   "permission",
		errors.New("password=hunter2 x"): "other",
	} {
		if got := errCategory(fmt.Errorf("wrap: %w", err)); got != want {
			t.Errorf("%v: %s, want %s", err, got, want)
		}
	}
}

func TestDetectorReadErrorsStartAtZero(t *testing.T) {
	nodstoppReadErrors.Reset()
	nodstoppDetector(nil, nil, time.Second)
	if n := testutil.CollectAndCount(nodstoppReadErrors); n != 3 {
		t.Fatalf("%d read-error series before any failure, want 3", n)
	}
}

func TestRealPostgresNodstoppLeaseNotExpiring(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	c, l := e.claim(tok(1))
	if c != 200 {
		t.Fatalf("claim %d", c)
	}
	crit := leaseNotExpiring{db: e.db, grace: time.Minute}
	check := func() []Hit {
		t.Helper()
		h, err := crit.Check(context.Background(), time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if h := check(); len(h) != 0 {
		t.Fatalf("fresh lease met: %v", h)
	}
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '30 seconds' WHERE id = $1::uuid`, l.LeaseID)
	if h := check(); len(h) != 0 {
		t.Fatalf("lease inside grace met: %v", h)
	}
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '2 minutes' WHERE id = $1::uuid`, l.LeaseID)
	if h := check(); len(h) != 1 || h[0] != (Hit{Team: "team-a", Ref: l.LeaseID}) {
		t.Fatalf("stuck lease: %v", h)
	}
	e.exec(`UPDATE runtime_leases SET expires_at = 'infinity' WHERE id = $1::uuid`, l.LeaseID)
	if h := check(); len(h) != 1 {
		t.Fatalf("infinite lease: %v", h)
	}
	// Ended late by a sweeper that had stalled: reported while after the checkpoint.
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '5 minutes', ended_at = now() WHERE id = $1::uuid`, l.LeaseID)
	if h := check(); len(h) != 1 {
		t.Fatalf("lease ended late: %v", h)
	}
	if h, err := crit.Check(context.Background(), time.Now().Add(time.Minute)); err != nil || len(h) != 0 {
		t.Fatalf("lease ended before checkpoint: %v %v", h, err)
	}
	e.exec(`UPDATE runtime_leases SET expires_at = now() + interval '1 minute' WHERE id = $1::uuid`, l.LeaseID)
	if h := check(); len(h) != 0 {
		t.Fatalf("lease ended on time: %v", h)
	}
}

// Before the first success a criterion reads from the bound its first attempt
// stored, however long the failures last, so older evidence is not skipped.
func TestRealPostgresNodstoppFirstCheckReadsLookback(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	d := fakeDetector(e, fakeCriterion{name: "security_incident", err: errors.New("down")})
	d.run(context.Background())
	if n := e.count(`SELECT count(*) FROM nodstopp_checkpoints WHERE checked_at IS NOT NULL`); n != 0 {
		t.Fatalf("failed first check set %d checkpoints", n)
	}
	// The first attempt was 30 hours ago; failures went on since.
	e.exec(`UPDATE nodstopp_checkpoints SET first_from = first_from - interval '30 hours'`)
	d.run(context.Background())
	e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name, at) VALUES ('unknown-app', 'Application', 'job_claimed', 'team-x', '1', now() - interval '28 hours')`)
	d.criteria = []Criterion{runtimeOutsideTeams{db: e.db}}
	d.run(context.Background())
	if signal("security_incident", "unknown") != 1 {
		t.Fatal("evidence from before the first successful check was skipped")
	}
	if n := e.count(`SELECT count(*) FROM nodstopp_checkpoints WHERE checked_at > now() - interval '1 minute'`); n != 1 {
		t.Fatal("success did not set the checkpoint")
	}
	var got time.Time
	d2 := fakeDetector(e, recordSince{name: "fresh", since: &got})
	d2.run(context.Background())
	if age := time.Since(got); got.IsZero() || age < nodstoppFirstLookback-time.Minute || age > nodstoppFirstLookback+time.Minute {
		t.Fatalf("first read from %v ago, want %v", age, nodstoppFirstLookback)
	}
}

func TestRealPostgresNodstoppShutdownIsNotReadError(t *testing.T) {
	e := newJobEnv(t)
	d := fakeDetector(e, fakeCriterion{name: "c1", hits: []Hit{{"team-a", "r1"}}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := readErrs("other") + readErrs("timeout")
	d.run(ctx)
	if got := readErrs("other") + readErrs("timeout") - before; got != 0 {
		t.Fatalf("shutdown counted %v read errors", got)
	}
}

// A row written outside the detector cannot add label values.
func TestRealPostgresNodstoppRefreshBoundsLabels(t *testing.T) {
	e := newJobEnv(t)
	d := fakeDetector(e, fakeCriterion{name: "c1"})
	e.exec(`INSERT INTO nodstopp_signals (criterion, ref, team) VALUES ('evil', 'x', 'A123456'), ('c1', 'y', 'team-a')`)
	d.run(context.Background())
	if signal("unknown", "unknown") != 1 || signal("c1", "team-a") != 1 || testutil.CollectAndCount(nodstoppSignal) != 2 {
		t.Fatal("refresh published unbounded labels")
	}
}

func TestRealPostgresNodstoppSecurityIncident(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	if c, _ := e.claim(tok(1)); c != 200 {
		t.Fatalf("claim %d", c)
	}
	crit := runtimeOutsideTeams{db: e.db}
	check := func(since time.Time) []Hit {
		t.Helper()
		h, err := crit.Check(context.Background(), since)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	hourAgo := time.Now().Add(-time.Hour)
	if h := check(hourAgo); len(h) != 0 {
		t.Fatalf("allowed claim met: %v", h)
	}
	// The sweeper failing a requeued job past its deadline is not a runtime row (#3670).
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second'`)
	if _, err := e.db.SweepLeases(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE runtime_jobs SET deadline_at = now() - interval '1 second' WHERE state = 'queued'`)
	if _, err := e.db.SweepLeases(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action = 'job_failed' AND actor = 'fleet-control'`); n != 1 {
		t.Fatalf("sweeper job_failed rows: %d, want 1", n)
	}
	if h := check(hourAgo); len(h) != 0 {
		t.Fatalf("sweeper job_failed met: %v", h)
	}
	e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name, at) VALUES ($1, 'Application', 'job_claimed', 'team-y', '1', now() - interval '2 hours')`, runtimeID)
	if h := check(hourAgo); len(h) != 0 {
		t.Fatalf("row before since met: %v", h)
	}
	// lease_expired is the sweeper's row, not a runtime action.
	e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name) VALUES ($1, 'Application', 'lease_expired', 'team-x', '1')`, runtimeID)
	if h := check(hourAgo); len(h) != 0 {
		t.Fatalf("lease_expired met: %v", h)
	}
	e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name) VALUES ($1, 'Application', 'job_claimed', 'team-x', '1'), ('unknown-app', 'Application', 'kill_delivered', 'team-x', '1'), ($1, 'Application', 'job_succeeded', 'team-x', '1'), ($1, 'Application', 'job_failed', 'team-x', '1')`, runtimeID)
	h := check(hourAgo)
	if len(h) != 4 || h[0].Team != "team-x" || h[0].Ref == h[1].Ref {
		t.Fatalf("rows outside allowlist: %v, want four team-x hits", h)
	}
}

// The detector only alerts: a met criterion and a failing read leave the
// kill switch, jobs, leases and audit rows as they were.
func TestRealPostgresNodstoppWritesOnlyItsTables(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	e.exec(`UPDATE runtime_leases SET expires_at = 'infinity' WHERE id = $1::uuid`, l.LeaseID)
	e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name) VALUES ('unknown-app', 'Application', 'job_claimed', 'team-x', '1')`)
	state := `SELECT (SELECT count(*) FROM runtime_kill_switches) * 1000000 + (SELECT count(*) FROM audit_events) * 1000
		+ (SELECT count(*) FROM runtime_leases WHERE ended_at IS NULL) * 10 + (SELECT count(*) FROM runtime_jobs WHERE state = 'leased')`
	before := e.count(state)
	nodstoppSignal.Reset()
	d := nodstoppDetector(e.db, map[string][]string{runtimeID: {"team-a"}}, time.Second)
	d.criteria = append(d.criteria, fakeCriterion{name: "broken", err: errors.New("down")})
	errsBefore := readErrs("other")
	d.run(context.Background())
	if got := readErrs("other") - errsBefore; got != 1 {
		t.Fatalf("read errors +%v, want +1", got)
	}
	if signal("lease_not_expiring", "team-a") != 1 || signal("security_incident", "unknown") != 1 {
		t.Fatal("criteria did not emit")
	}
	if after := e.count(state); after != before {
		t.Fatalf("detector changed pilot state: %d, want %d", after, before)
	}
	if n := e.count(`SELECT count(*) FROM nodstopp_checkpoints WHERE checked_at IS NOT NULL`); n != 2 {
		t.Fatalf("%d checkpoints, want 2 (none for the broken one)", n)
	}
}

// Signals live in Postgres: a second run and a restarted detector see the
// same evidence once, and only an acknowledgement clears it.
func TestRealPostgresNodstoppSignalsSurviveRestart(t *testing.T) {
	e := newJobEnv(t)
	c := fakeCriterion{name: "c1", hits: []Hit{{"team-a", "r1"}, {"team-a", "r2"}}}
	d := fakeDetector(e, c)
	d.run(context.Background())
	d.run(context.Background())
	if got := signal("c1", "team-a"); got != 2 {
		t.Fatalf("signal %v after two runs, want 2", got)
	}
	nodstoppSignal.Reset()
	restarted := &detector{db: e.db, teams: known, criteria: []Criterion{fakeCriterion{name: "c1"}}}
	restarted.run(context.Background())
	if got := signal("c1", "team-a"); got != 2 {
		t.Fatalf("signal %v after restart with no new hits, want 2", got)
	}
	e.exec(`UPDATE nodstopp_signals SET acked_at = now(), acked_by = 'test'`)
	restarted.run(context.Background())
	if n := testutil.CollectAndCount(nodstoppSignal); n != 0 {
		t.Fatalf("%d series after ack, want 0", n)
	}
}

func TestRealPostgresNodstoppReadErrorKeepsSignal(t *testing.T) {
	e := newJobEnv(t)
	d := fakeDetector(e, fakeCriterion{name: "c1", hits: []Hit{{"team-a", "r1"}}})
	d.run(context.Background())
	ok := testutil.ToFloat64(nodstoppLastSuccess.WithLabelValues("c1"))
	if ok == 0 {
		t.Fatal("no last success after a good check")
	}
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	d.criteria = []Criterion{fakeCriterion{name: "c1", err: errors.New("SECRET-SENTINEL")}}
	time.Sleep(10 * time.Millisecond)
	d.run(context.Background())
	if signal("c1", "team-a") != 1 {
		t.Fatal("read error cleared the signal")
	}
	if testutil.ToFloat64(nodstoppLastSuccess.WithLabelValues("c1")) != ok {
		t.Fatal("failed check moved last success")
	}
	if strings.Contains(buf.String(), "SECRET-SENTINEL") || !strings.Contains(buf.String(), "category=other") {
		t.Fatalf("log: %s", buf.String())
	}
}

func TestRealPostgresNodstoppBoundsTeamLabel(t *testing.T) {
	e := newJobEnv(t)
	d := fakeDetector(e, fakeCriterion{name: "c1", hits: []Hit{{"team-a", "1"}, {"A123456 secret", "2"}, {"x", "3"}}})
	d.run(context.Background())
	if signal("c1", "unknown") != 2 || signal("c1", "team-a") != 1 {
		t.Fatal("unknown teams not folded into unknown")
	}
	if n := e.count(`SELECT count(*) FROM nodstopp_signals WHERE team NOT IN ('team-a', 'unknown')`); n != 0 {
		t.Fatalf("%d raw team values stored", n)
	}
}

// The checkpoint is shared: a read starts at the stored checkpoint minus the
// overlap, not at this replica's last run.
func TestRealPostgresNodstoppReadsFromCheckpoint(t *testing.T) {
	e := newJobEnv(t)
	var got time.Time
	rec := recordSince{name: "c1", since: &got}
	d := fakeDetector(e, rec)
	e.exec(`INSERT INTO nodstopp_checkpoints (criterion, checked_at, first_from) VALUES ('c1', now() - interval '1 hour', now())`)
	d.run(context.Background())
	if age := time.Since(got); age < time.Hour+50*time.Second || age > time.Hour+70*time.Second {
		t.Fatalf("read from %v ago, want checkpoint (1h) plus overlap (1m)", age)
	}
	if age := time.Duration(e.count(`SELECT extract(epoch FROM now() - checked_at)::int FROM nodstopp_checkpoints`)) * time.Second; age > 5*time.Second {
		t.Fatalf("checkpoint not moved: %v old", age)
	}
	e.exec(`UPDATE nodstopp_checkpoints SET checked_at = now() + interval '1 hour'`)
	d.run(context.Background())
	if n := e.count(`SELECT count(*) FROM nodstopp_checkpoints WHERE checked_at > now() + interval '50 minutes'`); n != 1 {
		t.Fatal("checkpoint moved backwards")
	}
}

type recordSince struct {
	name  string
	since *time.Time
}

func (r recordSince) Name() string { return r.name }
func (r recordSince) Check(_ context.Context, since time.Time) ([]Hit, error) {
	*r.since = since
	return nil, nil
}
