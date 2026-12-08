package api

import (
	"context"
	"errors"
	"net/http/httptest"
	"time"

	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/navikt/copilot/fleet-control/internal/metrics"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

const (
	operatorGroupID    = "77777777-7777-4777-8777-777777777777"
	extraOperatorAdmin = "66666666-6666-4666-8666-666666666666"
)

// groupTok is a person's OBO token from my-copilot with the given groups claim.
func groupTok(azp, ident string, groups ...string) string {
	return claimsTok(map[string]any{}, azp, ident, groups...)
}

// claimsTok is groupTok with extra claims set or (nil) removed.
func claimsTok(extra map[string]any, azp, ident string, groups ...string) string {
	claims := map[string]any{"azp": azp, "NAVident": ident, "preferred_username": ident, "tid": testTenant, "oid": testOid(ident)}
	if groups != nil {
		claims["groups"] = groups
	}
	for k, v := range extra {
		if v == nil {
			delete(claims, k)
		} else {
			claims[k] = v
		}
	}
	raw, _ := json.Marshal(claims)
	return "claims:" + string(raw)
}

func TestOperatorRoutesNeedGroup(t *testing.T) {
	srv := newServer()
	srv.operatorTeam = "team-b"
	h := srv.routes(testAuthz(t), adminID, testTeams, nil)
	if c := do(t, h, http.MethodPost, apisPrefix+"/killswitches/global/engage", groupTok(adminID, "C111111", operatorGroupID), `{"reason":"x"}`).Code; c != 404 && c != 405 {
		t.Errorf("unconfigured group mounts the route: %d", c)
	}
	if _, err := New(Config{Authz: testAuthz(t), Teams: testTeams, AdminClientID: adminID, OperatorTeam: "team-b", OperatorGroupID: "not-a-uuid"}); err == nil {
		t.Error("invalid FLEET_CONTROL_OPERATOR_GROUP_ID accepted")
	}
}

// A failed break-glass setup is never silent: gauge 0 and a line in /ready.
func TestBreakGlassFailureIsVisible(t *testing.T) {
	t.Cleanup(func() { markBreakGlass(nil) })
	markBreakGlass(errors.New("permission denied to create role"))
	if v := testutil.ToFloat64(metrics.BreakGlassReady); v != 0 {
		t.Errorf("gauge %v after failure", v)
	}
	srv := newServer()
	srv.lastGood = nil
	rec := httptest.NewRecorder()
	srv.ready(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if !strings.Contains(rec.Body.String(), "break-glass role not ready") {
		t.Errorf("/ready: %q", rec.Body.String())
	}
	markBreakGlass(nil)
	if v := testutil.ToFloat64(metrics.BreakGlassReady); v != 1 {
		t.Errorf("gauge %v after success", v)
	}
}

// newOperatorEnv is newJobEnv with the operator group configured.
func newOperatorEnv(t *testing.T) *jobEnv {
	t.Helper()
	e := newJobEnv(t)
	srv := newServer()
	srv.cluster = "dev-gcp"
	srv.operatorTeam = "team-b"
	srv.operatorGroup = operatorGroupID
	srv.store.Store(&storeBox{e.db})
	a := testAuthz(t)
	if err := a.WithAdmins(extraOperatorAdmin, adminID); err != nil {
		t.Fatal(err)
	}
	if err := e.db.EnsureBreakGlass(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.h = srv.routes(a, adminID, testTeams, testRuntimeAuth(t))
	return e
}

// EnsureBreakGlass takes EXECUTE from anyone else, as default privileges
// may grant it to the runtime role.
func TestRealPostgresEnsureBreakGlassRevokesOthers(t *testing.T) {
	e := newOperatorEnv(t)
	e.exec(`DO $$ BEGIN CREATE ROLE fleet_exec_test; EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
	e.exec(`GRANT EXECUTE ON FUNCTION fleet_break_glass_engage(text, text, text) TO fleet_exec_test`)
	if err := e.db.EnsureBreakGlass(context.Background()); err != nil {
		t.Fatal(err)
	}
	var may bool
	if err := e.db.pool.QueryRow(context.Background(), `SELECT has_function_privilege('fleet_exec_test', 'fleet_break_glass_engage(text, text, text)', 'EXECUTE')`).Scan(&may); err != nil {
		t.Fatal(err)
	}
	if may {
		t.Error("another role kept EXECUTE on the break-glass function")
	}
	// A role that can log in is refused, and still loses no revoke: others stay revoked.
	e.exec(`GRANT EXECUTE ON FUNCTION fleet_break_glass_engage(text, text, text) TO fleet_exec_test`)
	e.exec(`ALTER ROLE fleet_break_glass LOGIN`)
	t.Cleanup(func() { e.exec(`ALTER ROLE fleet_break_glass NOLOGIN`) })
	if err := e.db.EnsureBreakGlass(context.Background()); err == nil {
		t.Error("a login fleet_break_glass was accepted")
	}
	for _, role := range []string{"fleet_exec_test", "fleet_break_glass"} {
		if err := e.db.pool.QueryRow(context.Background(), `SELECT has_function_privilege($1, 'fleet_break_glass_engage(text, text, text)', 'EXECUTE')`, role).Scan(&may); err != nil {
			t.Fatal(err)
		}
		if may {
			t.Errorf("a failed ensure left EXECUTE with %s", role)
		}
	}
}

// An unreadable switch is refused: the list is 503, never empty, and claim
// does not hand out a job.
func TestRealPostgresUnreadableKillSwitchRefuses(t *testing.T) {
	e := newOperatorEnv(t)
	e.queueRun("team-a", "s1", time.Hour)
	e.exec(`ALTER TABLE runtime_kill_switches RENAME TO runtime_kill_switches_gone`)
	if c := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", groupTok(adminID, "C111111", operatorGroupID), "").Code; c != 503 {
		t.Errorf("list of unreadable switch: %d", c)
	}
	if c, _ := e.claim(tok(1)); c == 200 {
		t.Error("claim succeeded while the switch was unreadable")
	}
}
