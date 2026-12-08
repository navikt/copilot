package api

import (
	"errors"
	"net/http/httptest"

	"context"
	"encoding/json"
	"github.com/navikt/copilot/fleet-control/internal/metrics"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"net/http"
	"strings"
	"testing"
)

const (
	operatorGroupID    = "77777777-7777-4777-8777-777777777777"
	extraOperatorAdmin = "66666666-6666-4666-8666-666666666666"
)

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
	}{
		"wrong group":        {wrong, 403},
		"no groups claim":    {none, 403},
		"other app":          {otherApp, 401},
		"no token":           {"", 401},
		"extra admin client": {groupTok(extraOperatorAdmin, "C111111", operatorGroupID), 401},
		"app token":          {claimsTok(map[string]any{"idtyp": "app"}, adminID, "C111111", operatorGroupID), 401},
		"guest":              {claimsTok(map[string]any{"acct": 1}, adminID, "C111111", operatorGroupID), 401},
		"no oid":             {claimsTok(map[string]any{"oid": nil}, adminID, "C111111", operatorGroupID), 401},
		"groups not a list":  {claimsTok(map[string]any{"groups": operatorGroupID}, adminID, "C111111"), 503},
	} {
		if c := do(t, e.h, http.MethodPost, engage, tc.tok, reason).Code; c != tc.want {
			t.Errorf("engage, %s: %d, want %d", name, c, tc.want)
		}
	}
	var n int
	_ = e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM runtime_kill_switches`).Scan(&n)
	if n != 0 {
		t.Fatalf("a refused engage set %d switches", n)
	}
	if c := do(t, e.h, http.MethodPost, engage, op, `{}`).Code; c != 400 {
		t.Errorf("engage without reason: %d", c)
	}
	queued := e.createJob(`{"kind":"review"}`)
	for range 2 { // engage is idempotent: a second operator never gets 409
		// engage answers the one switch that changed, not the list.
		if rec := do(t, e.h, http.MethodPost, engage, op, reason); rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"KillSwitch","metadata":{"name":"global"},"status":{"engaged":true,"reason":"drill"`) {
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
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"metadata":{"name":"global"}`) || !strings.Contains(rec.Body.String(), `"kind":"KillSwitchList","metadata":{}`) || !strings.Contains(rec.Body.String(), `"setBy":{"kind":"User","team":"team-b"}`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if c := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", wrong, "").Code; c != 403 {
		t.Errorf("list without the group: %d", c)
	}

	// The operator group sets a team switch.
	// The operator route stores the name from the token, so setBy shows a name, never the NAVident.
	named := claimsTok(map[string]any{"name": "Kari-Nordmann"}, adminID, "C111111", operatorGroupID)
	if rec := do(t, e.h, http.MethodPost, apisPrefix+"/namespaces/team-a/killswitches/team/engage", named, reason); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"setBy":{"kind":"User","displayName":"Kari-Nordmann","team":"team-b"`) || strings.Contains(rec.Body.String(), "C111111") {
		t.Fatalf("team engage: %d %s", rec.Code, rec.Body)
	}
	// A locked name row costs at most the name, never the stop.
	lock, err := e.db.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lock.Exec(context.Background(), `SELECT 1 FROM person_names WHERE ident = 'C111111' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	if rec := do(t, e.h, http.MethodPost, engage, named, reason); rec.Code != 200 {
		t.Errorf("engage while the name row is locked: %d %s", rec.Code, rec.Body)
	}
	_ = lock.Rollback(context.Background())
	// Each request uses its own namespace: a second team must not hit the first team's switch.
	if c := do(t, e.h, http.MethodPost, apisPrefix+"/namespaces/team-c/killswitches/team/engage", op, reason).Code; c != 200 {
		t.Fatalf("second team engage: %d", c)
	}
	if body := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", op, "").Body.String(); !strings.Contains(body, `"metadata":{"name":"team","namespace":"team-c"}`) || !strings.Contains(body, `"metadata":{"name":"team","namespace":"team-a"}`) {
		t.Errorf("second team switch missing: %s", body)
	}
	// Each GET answers its own switch, not another engaged one.
	for path, want := range map[string]string{
		"/namespaces/team-c/killswitches/team": `"metadata":{"name":"team","namespace":"team-c"},"status":{"engaged":true,"reason":"drill"`,
		"/namespaces/team-a/killswitches/team": `"metadata":{"name":"team","namespace":"team-a"},"status":{"engaged":true,"reason":"drill"`,
		"/killswitches/global":                 `"metadata":{"name":"global"},"status":{"engaged":true,"reason":"drill"`,
	} {
		if rec := do(t, e.h, http.MethodGet, apisPrefix+path, op, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("get %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	// A row from before the operator mark (set_by_operator false) still says so, so the UI never drops it.
	e.exec(`INSERT INTO runtime_kill_switches (scope, reason, set_by, set_by_operator) VALUES ('team:legacy', 'old', 'C111111', false)`)
	if rec := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", op, ""); !strings.Contains(rec.Body.String(), `"setByOperator":false`) {
		t.Errorf("legacy row: %s", rec.Body)
	}
	e.exec(`DELETE FROM runtime_kill_switches WHERE scope = 'team:legacy'`)
	if rec := do(t, e.h, http.MethodGet, apisPrefix+"/namespaces/team-c/killswitches/team", wrong, ""); rec.Code != 403 {
		t.Errorf("get team switch without the group: %d", rec.Code)
	}
	if rec := do(t, e.h, http.MethodPost, apisPrefix+"/namespaces/team-c/killswitches/team/release", op, reason); rec.Code != 200 || rec.Body.String() != `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"KillSwitch","metadata":{"name":"team","namespace":"team-c"},"status":{"engaged":false}}`+"\n" {
		t.Fatalf("second team release: %d %q", rec.Code, rec.Body)
	}
	// Off is a state: the other team's switch is untouched, and a switch never set reads as off.
	if rec := do(t, e.h, http.MethodGet, apisPrefix+"/namespaces/team-x/killswitches/team", op, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":{"engaged":false}`) {
		t.Errorf("get unset team switch: %d %s", rec.Code, rec.Body)
	}
	for _, p := range []string{release, apisPrefix + "/namespaces/team-a/killswitches/team/release"} {
		if c := do(t, e.h, http.MethodPost, p, op, `{"reason":"done"}`).Code; c != 200 {
			t.Fatalf("release %s: %d", p, c)
		}
	}
	if rec := do(t, e.h, http.MethodGet, apisPrefix+"/killswitches", op, ""); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("list after release: %s", rec.Body)
	}
	var oid, kind, client string
	_ = e.db.pool.QueryRow(context.Background(), `SELECT actor_oid::text, actor_kind, actor_client_id FROM audit_events WHERE action = 'kill_switch' ORDER BY id LIMIT 1`).Scan(&oid, &kind, &client)
	if oid != testOid("C111111") || kind != "User" || client != adminID {
		t.Errorf("audit oid %q kind %q client %q", oid, kind, client)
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
	// A temp table the caller makes must not stand in for the real one under SECURITY DEFINER.
	if err := asBreakGlass(`CREATE TEMP TABLE runtime_kill_switches (scope TEXT PRIMARY KEY, reason TEXT, set_by TEXT, set_by_operator BOOLEAN) ON COMMIT DROP; SELECT fleet_break_glass_engage('team:shadow', 'C111111', 'x')`); err != nil {
		t.Fatalf("break-glass with a temp table: %v", err)
	}
	var shadow int
	_ = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM public.runtime_kill_switches WHERE scope = 'team:shadow'`).Scan(&shadow)
	if shadow != 1 {
		t.Errorf("break-glass wrote to the caller's temp table")
	}
	e.exec(`DELETE FROM runtime_kill_switches`)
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
	wantStopped(t, e.db, queued, "Failed", stopKillSwitch, "System", "my-copilot down")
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
	if c := do(t, e.h, http.MethodPost, apisPrefix+"/killswitches/global/release", groupTok(adminID, "A111111", "11111111-1111-4111-8111-111111111111"), `{"reason":"over"}`).Code; c != 403 {
		t.Errorf("release without the group: %d", c)
	}
	if c := do(t, e.h, http.MethodPost, apisPrefix+"/killswitches/global/release", groupTok(adminID, "C111111", operatorGroupID), `{"reason":"over"}`).Code; c != 200 {
		t.Errorf("operator release: %d", c)
	}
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
