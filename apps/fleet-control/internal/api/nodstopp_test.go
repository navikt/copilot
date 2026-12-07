package api

import (
	"context"
	"errors"
	"testing"
	"time"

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

func TestDetectorEmitsOnHit(t *testing.T) {
	nodstoppSignal.Reset()
	d := &detector{criteria: []Criterion{fakeCriterion{name: "c1", hits: map[string]int{"team-a": 3}}}}
	d.run(context.Background())
	if got := signal("c1", "team-a"); got != 3 {
		t.Fatalf("signal %v, want 3", got)
	}
}

func TestDetectorEmitsNothingOnMiss(t *testing.T) {
	nodstoppSignal.Reset()
	c := &fakeCriterion{name: "c1", hits: map[string]int{"team-a": 1}}
	d := &detector{criteria: []Criterion{c}}
	d.run(context.Background())
	c.hits = nil
	d = &detector{criteria: []Criterion{*c, fakeCriterion{name: "quiet"}}}
	d.run(context.Background())
	if n := testutil.CollectAndCount(nodstoppSignal); n != 0 {
		t.Fatalf("%d signal series after a miss, want 0", n)
	}
}

func TestDetectorReadErrorCountsAndKeepsSignal(t *testing.T) {
	nodstoppSignal.Reset()
	c := &fakeCriterion{name: "c1", hits: map[string]int{"team-a": 2}}
	d := &detector{criteria: []Criterion{c}}
	d.run(context.Background())
	before := testutil.ToFloat64(nodstoppReadErrors)
	d = &detector{criteria: []Criterion{fakeCriterion{name: "c1", err: errors.New("down")}}}
	d.run(context.Background())
	if got := testutil.ToFloat64(nodstoppReadErrors) - before; got != 1 {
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
	brokenSweep := func(context.Context) (int, error) { return 0, nil }
	crit := leaseNotExpiring{db: e.db, grace: time.Minute, sweep: brokenSweep}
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
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '2 minutes' WHERE id = $1::uuid`, l.LeaseID)
	// With the real sweep, a lease left over from an outage is ended, not counted.
	crit.sweep = e.db.SweepLeases
	if h, err := crit.Check(ctx); err != nil || len(h) != 0 {
		t.Fatalf("sweepable lease met: %v %v", h, err)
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
	before := testutil.ToFloat64(nodstoppReadErrors)
	d := nodstoppDetector(e.db, map[string][]string{runtimeID: {"team-a"}}, time.Second)
	d.criteria = append(d.criteria, fakeCriterion{name: "broken", err: errors.New("down")})
	d.run(context.Background())
	if got := testutil.ToFloat64(nodstoppReadErrors) - before; got != 1 {
		t.Fatalf("read errors +%v, want +1", got)
	}
	if signal("lease_not_expiring", "team-a") != 1 || signal("security_incident", "team-x") != 1 {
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
