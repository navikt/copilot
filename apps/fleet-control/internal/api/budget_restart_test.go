package api

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

// restartBudget drops the server and its pool (budgetEnv wiring) and starts both again against the same database, as a
// rollout or a crashed replica would.
func (e *runEnv) restartBudget() {
	e.t.Helper()
	e.db.Close()
	db, err := OpenDB(context.Background(), os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(db.Close)
	db.Cluster = "dev-gcp"
	if err := db.Migrate(context.Background()); err != nil {
		e.t.Fatal(err)
	}
	srv := newServer()
	srv.cluster = "dev-gcp"
	srv.operatorTeam = "team-b"
	srv.leaseLookup = true
	srv.store.Store(&storeBox{db})
	e.db, e.srv = db, srv
	e.h = srv.routes(runtimeGatewayAuthz(e.t), adminID, testTeams, testRuntimeAuth(e.t))
}

// Klarkriterium 7: what a run has spent lives in Postgres, so a restart of fleet-control neither
// forgets it nor lifts the cap. Red if spend or the hold were kept in memory.
func TestRealPostgresBudgetSurvivesRestart(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	if code, _ := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 4_000_000); code != http.StatusOK {
		t.Fatalf("first call = %d", code)
	}
	e.restartBudget()
	if code, r := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 4_000_000); code != http.StatusOK || r.Used != 4_000_000 || r.Cap != 5_000_000 {
		t.Fatalf("retried call after restart = %d %+v, want used 4000000 of 5000000", code, r)
	}
	if code, _ := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(2), 1_000_001); code != http.StatusForbidden {
		t.Fatalf("call past 5 USD after restart = %d, want 403", code)
	}
	if got := e.runState(run); got != "Killed/BudgetExceeded" {
		t.Errorf("run = %s", got)
	}
}

// The session cap holds across a restart too: a new run after it gets only what the session has left.
func TestRealPostgresBudgetSessionCapSurvivesRestart(t *testing.T) {
	e := budgetEnv(t)
	session, run := e.queueRun("team-a", "s1", time.Hour)
	e.spendPrior(session, 2, 22_000_000)
	e.restartBudget()
	e.claimed(tok(1))
	if got := e.reservation(run); got != "3000000/open" {
		t.Fatalf("hold after restart = %s, want the 3 USD the session has left", got)
	}
}

// Guard: a settlement that takes the run over its hold kills it. Red when CloseCall drops
// `live && used > hold`.
func TestRealPostgresBudgetSettleOverHoldKills(t *testing.T) {
	e := budgetEnv(t)
	_, run := e.queueRun("team-a", "s1", time.Hour)
	l := e.claimed(tok(1))
	if code, _ := e.budgetOp(BudgetReserve, run, l.LeaseID, callID(1), 4_000_000); code != http.StatusOK {
		t.Fatalf("reserve = %d", code)
	}
	if code, r := e.budgetOp(BudgetSettle, run, l.LeaseID, callID(1), 5_500_000); code != http.StatusOK || r.Used != 5_500_000 {
		t.Fatalf("settle = %d %+v", code, r)
	}
	if got := e.runState(run); got != "Killed/BudgetExceeded" {
		t.Errorf("run after settling past 5 USD = %s, want Killed/BudgetExceeded", got)
	}
}
