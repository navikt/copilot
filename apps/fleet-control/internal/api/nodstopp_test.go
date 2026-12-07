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
	hits map[string]int
	err  error
}

func (f fakeCriterion) Name() string                                  { return f.name }
func (f fakeCriterion) Check(context.Context) (map[string]int, error) { return f.hits, f.err }

func signal(criterion, team string) float64 {
	return testutil.ToFloat64(nodstoppSignal.WithLabelValues(criterion, team))
}

func readErrs(cat string) float64 {
	return testutil.ToFloat64(nodstoppReadErrors.WithLabelValues(cat))
}

var known = map[string]bool{"team-a": true}

func TestDetectorEmitsOnHit(t *testing.T) {
	nodstoppSignal.Reset()
	d := &detector{teams: known, criteria: []Criterion{fakeCriterion{name: "c1", hits: map[string]int{"team-a": 3}}}}
	d.run(context.Background())
	if got := signal("c1", "team-a"); got != 3 {
		t.Fatalf("signal %v, want 3", got)
	}
}

func TestDetectorEmitsNothingOnMiss(t *testing.T) {
	nodstoppSignal.Reset()
	c := &fakeCriterion{name: "c1", hits: map[string]int{"team-a": 1}}
	d := &detector{teams: known, criteria: []Criterion{c}}
	d.run(context.Background())
	c.hits = nil
	d.criteria = append(d.criteria, fakeCriterion{name: "quiet"})
	d.run(context.Background())
	if n := testutil.CollectAndCount(nodstoppSignal); n != 0 {
		t.Fatalf("%d signal series after a miss, want 0", n)
	}
}

func TestDetectorReadErrorCountsAndKeepsSignal(t *testing.T) {
	nodstoppSignal.Reset()
	c := &fakeCriterion{name: "c1", hits: map[string]int{"team-a": 2}}
	d := &detector{teams: known, criteria: []Criterion{c}}
	d.run(context.Background())
	before := readErrs("other")
	d = &detector{teams: known, criteria: []Criterion{fakeCriterion{name: "c1", err: errors.New("down")}}}
	d.run(context.Background())
	if got := readErrs("other") - before; got != 1 {
		t.Fatalf("read errors +%v, want +1", got)
	}
	if got := signal("c1", "team-a"); got != 2 {
		t.Fatalf("signal %v after a failed read, want the last value 2", got)
	}
}

func TestNodstoppFromEnv(t *testing.T) {
	for v, want := range map[string]bool{"": false, "off": false, "on": true} {
		t.Setenv("FLEET_NODSTOPP", v)
		if got, err := nodstoppFromEnv(); err != nil || got != want {
			t.Errorf("%q: %v %v", v, got, err)
		}
	}
	t.Setenv("FLEET_NODSTOPP", "yes")
	if _, err := nodstoppFromEnv(); err == nil {
		t.Error("typo accepted")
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
	ctx := context.Background()
	if h, err := crit.Check(ctx); err != nil || len(h) != 0 {
		t.Fatalf("fresh lease met: %v %v", h, err)
	}
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '30 seconds' WHERE id = $1::uuid`, l.LeaseID)
	if h, err := crit.Check(ctx); err != nil || len(h) != 0 {
		t.Fatalf("lease inside grace met: %v %v", h, err)
	}
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '2 minutes' WHERE id = $1::uuid`, l.LeaseID)
	if h, err := crit.Check(ctx); err != nil || h["team-a"] != 1 {
		t.Fatalf("stuck lease not met: %v %v", h, err)
	}
	e.exec(`UPDATE runtime_leases SET expires_at = 'infinity' WHERE id = $1::uuid`, l.LeaseID)
	if h, err := crit.Check(ctx); err != nil || h["team-a"] != 1 {
		t.Fatalf("infinite lease not met: %v %v", h, err)
	}
	// Read-only: the overdue lease stays active and no audit row is added.
	var active, audits int
	if err := e.db.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM runtime_leases WHERE ended_at IS NULL), (SELECT count(*) FROM audit_events WHERE action = 'lease_expired')`).Scan(&active, &audits); err != nil || active != 1 || audits != 0 {
		t.Fatalf("detector changed state: active %d lease_expired %d %v", active, audits, err)
	}
}

func TestRealPostgresNodstoppSecurityIncident(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	if c, _ := e.claim(tok(1)); c != 200 {
		t.Fatalf("claim %d", c)
	}
	crit := runtimeOutsideTeams{db: e.db, allow: map[string][]string{runtimeID: {"team-a"}}, window: time.Hour}
	check := func() map[string]int {
		t.Helper()
		h, err := crit.Check(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if h := check(); len(h) != 0 {
		t.Fatalf("allowed claim met: %v", h)
	}
	e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name, at) VALUES ($1, 'Application', 'job_claimed', 'team-y', '1', now() - interval '2 hours')`, runtimeID)
	if h := check(); len(h) != 0 {
		t.Fatalf("row outside window met: %v", h)
	}
	e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name) VALUES ($1, 'Application', 'job_claimed', 'team-x', '1'), ('unknown-app', 'Application', 'kill_delivered', 'team-x', '1')`, runtimeID)
	if h := check(); len(h) != 1 || h["team-x"] != 2 {
		t.Fatalf("rows outside allowlist: %v, want team-x: 2", h)
	}
}

// The detector only alerts: a met criterion and a failing read both leave
// the kill switch unwritten.
func TestRealPostgresNodstoppNeverWritesSwitch(t *testing.T) {
	e := newJobEnv(t)
	e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	e.exec(`UPDATE runtime_leases SET expires_at = 'infinity' WHERE id = $1::uuid`, l.LeaseID)
	e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name) VALUES ('unknown-app', 'Application', 'job_claimed', 'team-x', '1')`)
	before := readErrs("other")
	d := nodstoppDetector(e.db, map[string][]string{runtimeID: {"team-a"}}, time.Second)
	d.criteria = append(d.criteria, fakeCriterion{name: "broken", err: errors.New("down")})
	d.run(context.Background())
	if got := readErrs("other") - before; got != 1 {
		t.Fatalf("read errors +%v, want +1", got)
	}
	if signal("lease_not_expiring", "team-a") != 1 || signal("security_incident", "unknown") != 1 {
		t.Fatal("criteria did not emit")
	}
	var n int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM runtime_kill_switches`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("kill switches %d %v, want 0", n, err)
	}
}

func TestNodstoppNeedsRuntimes(t *testing.T) {
	t.Setenv("FLEET_NODSTOPP", "on")
	t.Setenv("FLEET_RUNTIME_SWEEP_INTERVAL", "")
	t.Setenv("FLEET_RUNTIME_CLIENT_IDS", "")
	if _, err := New(Config{Authz: testAuthz(t), Teams: apisTeams, OperatorTeam: "team-b", AdminClientID: adminID}); err == nil {
		t.Fatal("FLEET_NODSTOPP=on without runtimes accepted")
	}
}

func TestDetectorBoundsTeamLabel(t *testing.T) {
	nodstoppSignal.Reset()
	d := &detector{teams: known, criteria: []Criterion{fakeCriterion{name: "c1", hits: map[string]int{"team-a": 1, "A123456 secret": 2, "x": 1}}}}
	d.run(context.Background())
	if signal("c1", "unknown") != 3 || signal("c1", "team-a") != 1 {
		t.Fatal("unknown teams not folded into unknown")
	}
	if n := testutil.CollectAndCount(nodstoppSignal); n != 2 {
		t.Fatalf("%d series, want 2", n)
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

func TestDetectorReadErrorLogHasNoRawError(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	d := &detector{teams: known, criteria: []Criterion{fakeCriterion{name: "c1", err: errors.New("SECRET-SENTINEL")}}}
	d.run(context.Background())
	if strings.Contains(buf.String(), "SECRET-SENTINEL") || !strings.Contains(buf.String(), "category=other") {
		t.Fatalf("log: %s", buf.String())
	}
}

func TestDetectorKeepsContinuingSeries(t *testing.T) {
	nodstoppSignal.Reset()
	c := fakeCriterion{name: "c1", hits: map[string]int{"team-a": 1}}
	d := &detector{teams: known, criteria: []Criterion{c}}
	d.run(context.Background())
	m, _ := nodstoppSignal.GetMetricWithLabelValues("c1", "team-a")
	d.run(context.Background())
	m2, _ := nodstoppSignal.GetMetricWithLabelValues("c1", "team-a")
	if m != m2 {
		t.Fatal("continuing series was deleted and recreated")
	}
}

func TestDetectorReadErrorsStartAtZero(t *testing.T) {
	nodstoppReadErrors.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	(&detector{}).loop(ctx, time.Hour)
	if n := testutil.CollectAndCount(nodstoppReadErrors); n != 3 {
		t.Fatalf("%d read-error series before any failure, want 3", n)
	}
	for _, c := range []string{"timeout", "permission", "other"} {
		if v := readErrs(c); v != 0 {
			t.Errorf("%s = %v, want 0", c, v)
		}
	}
}
