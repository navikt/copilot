package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"time"

	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/navikt/copilot/fleet-control/internal/metrics"
	"github.com/navikt/copilot/fleet-control/internal/store"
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

// Guard: a missing role warns once per process, at WARN, and still shows in the gauge and /ready.
func TestBreakGlassMissingRoleWarnsOnce(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	markBreakGlass(nil)
	breakGlassMissingWarned.Store(false)
	t.Cleanup(func() { slog.SetDefault(prev); markBreakGlass(nil); breakGlassMissingWarned.Store(false) })
	for range 3 {
		markBreakGlass(fmt.Errorf("start: %w", store.ErrBreakGlassRoleMissing))
	}
	if n := strings.Count(buf.String(), "break-glass role missing"); n != 1 {
		t.Errorf("%d warnings, want 1: %q", n, buf.String())
	}
	if !strings.Contains(buf.String(), "level=WARN") || strings.Contains(buf.String(), "level=ERROR") {
		t.Errorf("want one WARN line, no ERROR: %q", buf.String())
	}
	if v := testutil.ToFloat64(metrics.BreakGlassReady); v != 0 {
		t.Errorf("gauge %v with the role missing", v)
	}
	srv := newServer()
	srv.lastGood = nil
	rec := httptest.NewRecorder()
	srv.ready(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if !strings.Contains(rec.Body.String(), "break-glass role not ready") {
		t.Errorf("/ready: %q", rec.Body.String())
	}
}

// Guards: startup never creates the role (the owner lacks CREATEROLE), and a
// missing role fails closed: no other role keeps EXECUTE on the function.
func TestRealPostgresEnsureBreakGlassMissingRole(t *testing.T) {
	e := newOperatorEnv(t)
	ctx := context.Background()
	e.exec(`DO $$ BEGIN CREATE ROLE fleet_exec_test; EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
	e.exec(`DO $$ BEGIN CREATE ROLE fleet_exec2_test; EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
	e.exec(`GRANT USAGE ON SCHEMA public TO fleet_exec_test`)
	e.exec(`GRANT EXECUTE ON FUNCTION fleet_break_glass_engage(text, text, text) TO PUBLIC`)
	e.exec(`GRANT EXECUTE ON FUNCTION fleet_break_glass_engage(text, text, text) TO fleet_exec_test WITH GRANT OPTION`)
	e.exec(`BEGIN; SET LOCAL ROLE fleet_exec_test; GRANT EXECUTE ON FUNCTION fleet_break_glass_engage(text, text, text) TO fleet_exec2_test; COMMIT`)
	e.exec(`DROP OWNED BY fleet_break_glass`)
	e.exec(`DROP ROLE fleet_break_glass`)
	t.Cleanup(func() {
		e.exec(`DO $$ BEGIN CREATE ROLE fleet_break_glass NOLOGIN; EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
	})
	// Replicas start together: every one must see the missing role, none an ACL race.
	errs := make(chan error, 4)
	for range 4 {
		go func() { errs <- e.db.EnsureBreakGlass(ctx) }()
	}
	for range 4 {
		if err := <-errs; !errors.Is(err, store.ErrBreakGlassRoleMissing) {
			t.Errorf("err %v, want ErrBreakGlassRoleMissing", err)
		}
	}
	if n := e.scalar(`SELECT count(*)::text FROM pg_roles WHERE rolname = 'fleet_break_glass'`); n != "0" {
		t.Error("EnsureBreakGlass created fleet_break_glass")
	}
	for _, role := range []string{"fleet_exec_test", "fleet_exec2_test"} {
		if may := e.scalar(`SELECT has_function_privilege($1, 'fleet_break_glass_engage(text, text, text)', 'EXECUTE')::text`, role); may != "false" {
			t.Errorf("%s kept EXECUTE while fleet_break_glass is missing", role)
		}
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
	e.exec(`DO $$ BEGIN CREATE ROLE fleet_break_glass NOLOGIN; EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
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
	if may := e.scalar(`SELECT has_function_privilege('fleet_break_glass', 'fleet_break_glass_engage(text, text, text)', 'EXECUTE')::text`); may != "true" {
		t.Error("fleet_break_glass lacks EXECUTE after setup")
	}
	// Guard: a grant fleet_break_glass made onward with a grant option is gone after setup.
	e.exec(`DO $$ BEGIN CREATE ROLE fleet_exec3_test; EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
	e.exec(`GRANT EXECUTE ON FUNCTION fleet_break_glass_engage(text, text, text) TO fleet_break_glass WITH GRANT OPTION`)
	e.exec(`BEGIN; SET LOCAL ROLE fleet_break_glass; GRANT EXECUTE ON FUNCTION fleet_break_glass_engage(text, text, text) TO fleet_exec3_test; COMMIT`)
	if err := e.db.EnsureBreakGlass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if may := e.scalar(`SELECT has_function_privilege('fleet_exec3_test', 'fleet_break_glass_engage(text, text, text)', 'EXECUTE')::text`); may != "false" {
		t.Error("a grant made onward by fleet_break_glass survived setup")
	}
	if may := e.scalar(`SELECT has_function_privilege('fleet_break_glass', 'fleet_break_glass_engage(text, text, text)', 'EXECUTE')::text`); may != "true" {
		t.Error("fleet_break_glass lost EXECUTE")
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

// The operator group engages and releases switches; setBy shows a name, never the NAVident.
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
	for range 2 { // engage is idempotent: a second operator never gets 409
		// engage answers the one switch that changed, not the list.
		if rec := do(t, e.h, http.MethodPost, engage, op, reason); rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"KillSwitch","metadata":{"name":"global"},"status":{"engaged":true,"reason":"drill"`) {
			t.Fatalf("engage: %d %s", rec.Code, rec.Body)
		}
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

// Scope ci (#3601) stops applysets, never kjøringer: a queued run is still claimed, the switch shows as ci,
// the engage is audited, and an unknown scope is refused at the API and in the database.
func TestRealPostgresCIKillSwitch(t *testing.T) {
	e := newOperatorEnv(t)
	op := groupTok(adminID, "C111111", "11111111-1111-4111-8111-111111111111", operatorGroupID)
	e.queueRun("team-a", "s1", time.Hour)
	if rec := do(t, e.h, http.MethodPost, apisPrefix+"/killswitches/ci/engage", op, `{"reason":"drill"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"metadata":{"name":"ci"},"status":{"engaged":true,"reason":"drill"`) || !strings.Contains(rec.Body.String(), `"team":"team-b"`) {
		t.Fatalf("ci engage: %d %s", rec.Code, rec.Body)
	}
	if c, _ := e.claim(tok(1)); c != 200 {
		t.Errorf("ci switch stopped a claim: %d", c)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action = 'kill_switch' AND name = 'ci' AND detail->>'on' = 'true'`); n != 1 {
		t.Errorf("ci audit rows: %d", n)
	}
	if err := e.db.SetKillSwitch(context.Background(), caller{Ident: "C111111"}, "cix", true, "x"); err == nil || !strings.Contains(err.Error(), "scope must be") {
		t.Errorf("unknown scope not refused before the database: %v", err)
	}
	if _, err := e.db.pool.Exec(context.Background(), `INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('bogus', 'x', 'op')`); err == nil {
		t.Error("database accepted an unknown scope")
	}
	if rec := do(t, e.h, http.MethodPost, apisPrefix+"/killswitches/ci/release", op, `{"reason":"done"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"metadata":{"name":"ci"},"status":{"engaged":false}`) {
		t.Fatalf("ci release: %d %s", rec.Code, rec.Body)
	}
}
