package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const operatorGroupID = "77777777-7777-4777-8777-777777777777"

// newOperatorEnv is newJobEnv with the operator group configured.
func newOperatorEnv(t *testing.T) *jobEnv {
	t.Helper()
	e := newJobEnv(t)
	srv := newServer()
	srv.cluster = "dev-gcp"
	srv.operatorTeam = "team-b"
	srv.operatorGroup = operatorGroupID
	srv.store.Store(&storeBox{e.db})
	e.h = srv.routes(testAuthz(t), adminID, testTeams, testRuntimeAuth(t))
	return e
}

// groupTok is a person's OBO token from my-copilot with the given groups claim.
func groupTok(azp, ident string, groups ...string) string {
	claims := map[string]any{"azp": azp, "NAVident": ident, "preferred_username": ident, "tid": testTenant, "oid": testOid(ident)}
	if groups != nil {
		claims["groups"] = groups
	}
	raw, _ := json.Marshal(claims)
	return "claims:" + string(raw)
}

func TestRealPostgresOperatorKillSwitch(t *testing.T) {
	e := newOperatorEnv(t)
	op := groupTok(adminID, "C111111", "11111111-1111-4111-8111-111111111111", operatorGroupID)
	wrong := groupTok(adminID, "D111111", "11111111-1111-4111-8111-111111111111")
	none := groupTok(adminID, "D111111")
	otherApp := groupTok("55555555-5555-4555-8555-555555555555", "C111111", operatorGroupID)
	engage := apisPrefix + "/killswitches/global/engage"
	release := apisPrefix + "/killswitches/global/release"
	reason := `{"reason":"drill"}`

	for name, tc := range map[string]struct {
		tok  string
		want int
	}{"wrong group": {wrong, 403}, "no groups claim": {none, 403}, "other app": {otherApp, 401}, "no token": {"", 401}} {
		if c := do(t, e.h, http.MethodPost, engage, tc.tok, reason).Code; c != tc.want {
			t.Errorf("engage, %s: %d, want %d", name, c, tc.want)
		}
	}
	if c := do(t, e.h, http.MethodPost, engage, op, `{}`).Code; c != 400 {
		t.Errorf("engage without reason: %d", c)
	}
	queued := e.createJob(`{"kind":"review"}`)
	for range 2 { // engage is idempotent: a second operator never gets 409
		if rec := do(t, e.h, http.MethodPost, engage, op, reason); rec.Code != 204 {
			t.Fatalf("engage: %d %s", rec.Code, rec.Body)
		}
	}
	if st, _ := e.state(queued); st != "cancelled" {
		t.Errorf("queued job after engage: %s", st)
	}
	e.createJob(`{"kind":"review"}`)
	if c, _ := e.claim(tok(1)); c != 204 {
		t.Errorf("claim under the global switch: %d", c)
	}
	if c := do(t, e.h, http.MethodPost, release, wrong, reason).Code; c != 403 {
		t.Errorf("release without the group: %d", c)
	}
	rec := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", op, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"scope":"global"`) || !strings.Contains(rec.Body.String(), `"setBy":"C111111"`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if c := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", wrong, "").Code; c != 403 {
		t.Errorf("list without the group: %d", c)
	}

	// A team switch the operator group set, a team member cannot clear.
	if c := do(t, e.h, http.MethodPost, apisPrefix+"/namespaces/team-a/killswitches/team/engage", op, reason).Code; c != 204 {
		t.Fatalf("team engage: %d", c)
	}
	if c := do(t, e.h, http.MethodPut, "/admin/v1/jobs/team-a/kill-switch", userTok("A111111"), `{"scope":"team","on":false}`).Code; c != 403 {
		t.Errorf("team member clears operator switch: %d", c)
	}
	for _, p := range []string{release, apisPrefix + "/namespaces/team-a/killswitches/team/release"} {
		if c := do(t, e.h, http.MethodPost, p, op, `{"reason":"done"}`).Code; c != 204 {
			t.Fatalf("release %s: %d", p, c)
		}
	}
	if rec := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", op, ""); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("list after release: %s", rec.Body)
	}
	var oid string
	_ = e.db.pool.QueryRow(context.Background(), `SELECT actor_oid::text FROM audit_events WHERE action = 'kill_switch' ORDER BY id LIMIT 1`).Scan(&oid)
	if oid != testOid("C111111") {
		t.Errorf("audit oid %q", oid)
	}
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

// An unreadable switch is refused: the list is 503, never empty, and claim
// does not hand out a job.
func TestRealPostgresUnreadableKillSwitchRefuses(t *testing.T) {
	e := newOperatorEnv(t)
	e.createJob(`{"kind":"review"}`)
	e.exec(`ALTER TABLE runtime_kill_switches RENAME TO runtime_kill_switches_gone`)
	if c := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", groupTok(adminID, "C111111", operatorGroupID), "").Code; c != 503 {
		t.Errorf("list of unreadable switch: %d", c)
	}
	if c, _ := e.claim(tok(1)); c == 200 {
		t.Error("claim succeeded while the switch was unreadable")
	}
}

func TestRealPostgresKillSwitchNeedsExplicitOn(t *testing.T) {
	e := newJobEnv(t)
	sw := func(body string) int {
		return do(t, e.h, http.MethodPut, "/admin/v1/jobs/team-a/kill-switch", userTok("A111111"), body).Code
	}
	if c := sw(`{"scope":"team","on":true,"reason":"x"}`); c != 204 {
		t.Fatalf("on: %d", c)
	}
	if c := sw(`{"scope":"team","reason":"x"}`); c != 400 {
		t.Errorf("missing on: %d", c)
	}
	var n int
	_ = e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM runtime_kill_switches`).Scan(&n)
	if n != 1 {
		t.Errorf("switch cleared by a body without on")
	}
}

// Break-glass: the role may only call the function, which only turns on.
func TestRealPostgresBreakGlassOnlyEngages(t *testing.T) {
	e := newOperatorEnv(t)
	ctx := context.Background()
	queued := e.createJob(`{"kind":"review"}`)
	asBreakGlass := func(sql string, args ...any) error {
		tx, err := e.db.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err = tx.Exec(ctx, `SET LOCAL ROLE fleet_break_glass`); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, sql, args...); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	for _, bad := range [][]any{{"team:Bad", "C111111", "x"}, {"global", "nobody", "x"}, {"global", "C111111", " "}} {
		if err := asBreakGlass(`SELECT fleet_break_glass_engage($1, $2, $3)`, bad...); err == nil {
			t.Errorf("break-glass accepted %v", bad)
		}
	}
	if err := asBreakGlass(`SELECT fleet_break_glass_engage('global', 'C111111', 'my-copilot down')`); err != nil {
		t.Fatalf("break-glass engage: %v", err)
	}
	for _, sql := range []string{
		`DELETE FROM runtime_kill_switches`,
		`UPDATE runtime_kill_switches SET scope = 'team:x'`,
		`INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('team:y', 'r', 'C111111')`,
		`SELECT 1 FROM runtime_jobs`,
	} {
		if err := asBreakGlass(sql); err == nil {
			t.Errorf("break-glass may run %q", sql)
		}
	}
	if st, _ := e.state(queued); st != "cancelled" {
		t.Errorf("queued job after break-glass: %s", st)
	}
	e.createJob(`{"kind":"review"}`)
	if c, _ := e.claim(tok(1)); c != 204 {
		t.Errorf("claim after break-glass: %d", c)
	}
	var via, actor string
	_ = e.db.pool.QueryRow(ctx, `SELECT detail->>'via', actor FROM audit_events WHERE action = 'kill_switch'`).Scan(&via, &actor)
	if via != "break-glass" || actor != "C111111" {
		t.Errorf("audit via=%q actor=%q", via, actor)
	}
	// Only the operator group releases a break-glass stop.
	if c := do(t, e.h, http.MethodPut, "/admin/v1/jobs/team-a/kill-switch", userTok("A111111"), `{"scope":"global","on":false}`).Code; c != 403 {
		t.Errorf("non-operator release: %d", c)
	}
	if c := do(t, e.h, http.MethodPost, apisPrefix+"/killswitches/global/release", groupTok(adminID, "C111111", operatorGroupID), `{"reason":"over"}`).Code; c != 204 {
		t.Errorf("operator release: %d", c)
	}
}
