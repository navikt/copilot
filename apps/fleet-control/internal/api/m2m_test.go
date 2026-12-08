package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

// M2M job ordering (#3707): an agent app orders with its own app token. One test per threat in the
// design review; each names the guard it holds.

// appSPOid is the agent app's service principal oid in its app token.
const appSPOid = "66666666-6666-4666-8666-666666666666"

// appToken is an app token (client credentials) from azp; extra overrides or, with nil, removes claims.
func appToken(azp string, extra map[string]any) string {
	claims := map[string]any{"idtyp": "app", "azp": azp, "oid": appSPOid, "tid": testTenant}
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

var appTok = appToken(appClientID, nil)

const jobsA = nsBase + "team-a/agentjobs"

// m2mEnv has team-a/studio published as DelegatedAndApplication for appClientID.
func m2mEnv(t *testing.T) *apisEnv {
	t.Helper()
	e := newApisEnv(t)
	liveProfileMode(t, e.db, "team-a", "studio", appClientID, "Read", "DelegatedAndApplication")
	return e
}

func (e *apisEnv) countJobs() int {
	e.t.Helper()
	var n int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM runtime_jobs`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestRealPostgresM2MHappyPath(t *testing.T) {
	e := m2mEnv(t)
	j := decodeJob(t, e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "first", "")))
	if j.Spec.AgentProfile == nil || j.Spec.AgentProfile.Name != "studio" {
		t.Fatalf("profile: %+v", j.Spec)
	}
	e.want(200, "GET", jobsA+"/first", appTok, "")
	if list := e.want(200, "GET", jobsA, appTok, ""); !strings.Contains(list, `"first"`) {
		t.Fatalf("list: %s", list)
	}
	e.want(200, "POST", jobsA+"/first/termination", appTok, `{"mode":"Cancel"}`)
	e.noOidLeak()
}

// Threat 1. Guard: Application refuses KnownClient (gateway, registry, admins, runtime clients),
// the primary admin client and fleet-control's own client, even when one is a live profile's app.
func TestRealPostgresM2M_SystemCallerAzp_401(t *testing.T) {
	const extraID = "88888888-8888-4888-8888-888888888888"
	a := testAuthz(t)
	if err := a.WithAdmins(extraID); err != nil {
		t.Fatal(err)
	}
	// The second runtime id is configured in uppercase; its token's azp is lowercase.
	const upperRuntimeID = "abcdef01-0000-4000-8000-0000000000ab"
	t.Setenv("FLEET_RUNTIME_CLIENT_IDS", runtimeID+"=team-a,"+strings.ToUpper(upperRuntimeID)+"=team-a")
	if _, err := runtimeAuthFromEnv(a); err != nil {
		t.Fatal(err)
	}
	e := newApisEnvWith(t, a)
	for i, id := range map[string]string{"gateway": gatewayID, "registry": registryID, "my-copilot": adminID, "extra admin": extraID, "runtime": runtimeID, "runtime upper": upperRuntimeID, "self": testAud} {
		ns := "sys-" + strings.ReplaceAll(i, " ", "-")
		e.apps.set("dev-gcp:"+ns+":studio-api", id, nil)
		liveProfileMode(t, e.db, ns, "studio", id, "Read", "DelegatedAndApplication")
		e.wantReason(401, ReasonUnknownClient, "GET", nsBase+ns+"/agentjobs", appToken(id, nil), "")
		e.wantReason(401, ReasonUnknownClient, "POST", nsBase+ns+"/agentjobs", appToken(id, nil), jobJSON(ns, "x", ""))
	}
	if n := e.countJobs(); n != 0 {
		t.Fatalf("a system client ordered %d jobs", n)
	}
}

// Threat 2. Guard: jobScope refuses a client that is no published profile.
func TestRealPostgresM2M_UnknownAzp_401UnknownClient(t *testing.T) {
	e := m2mEnv(t)
	other := appToken("33333333-3333-4333-8333-333333333333", nil)
	e.wantReason(401, ReasonUnknownClient, "GET", jobsA, other, "")
	e.wantReason(401, ReasonUnknownClient, "POST", jobsA, other, jobJSON("team-a", "x", ""))
}

// Threat 3a. Guard: modeSQL and the live-profile filter. A Delegated profile, or one revoked,
// expired or blocked, takes no app token.
func TestRealPostgresM2M_NoLiveProfile_401(t *testing.T) {
	for name, q := range map[string]string{
		"delegated only": `UPDATE agent_profile_generations SET spec = jsonb_set(spec, '{mode}', '"Delegated"')`,
		"revoked":        `UPDATE agent_profile_resources SET revoked = true`,
		"expired":        `UPDATE agent_profile_generations SET expires_at = now() - interval '1 second'`,
		"blocked":        `UPDATE agent_profile_generations SET blocked = true`,
	} {
		t.Run(name, func(t *testing.T) {
			e := m2mEnv(t)
			e.exec(q)
			e.wantReason(401, ReasonUnknownClient, "GET", jobsA, appTok, "")
			e.wantReason(401, ReasonUnknownClient, "POST", jobsA, appTok, jobJSON("team-a", "x", ""))
			if n := e.countJobs(); n != 0 {
				t.Fatalf("%d jobs", n)
			}
		})
	}
}

// Threat 3b. Guard: modeSQL in the insert transaction's recheck. The mode changes after jobScope
// and before the insert; the order must see it.
func TestRealPostgresM2M_RevokedBetweenScopeAndInsert_Refused(t *testing.T) {
	e := m2mEnv(t)
	ctx := t.Context()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE agent_profile_generations SET spec = jsonb_set(spec, '{mode}', '"Delegated"')`); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var code int
	go func() {
		defer close(done)
		code, _ = e.do("POST", jobsA, appTok, jobJSON("team-a", "racer", ""))
	}()
	if waitForBlockedBackend(t, e.db, tx.Conn().PgConn().PID(), done) == 0 {
		t.Fatalf("order completed before the mode change committed: HTTP %d", code)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if code == http.StatusCreated || e.countJobs() != 0 {
		t.Fatalf("order after the mode change: HTTP %d, %d jobs", code, e.countJobs())
	}
}

// Threat 4. Guard: appClientID resolves the app on every order. Inbound removed: refused.
func TestRealPostgresM2M_InboundRemoved_Refused(t *testing.T) {
	e := m2mEnv(t)
	e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "first", ""))
	e.apps.set("dev-gcp:team-a:studio-api", "", nil)
	e.wantReason(401, ReasonUnknownClient, "POST", jobsA, appTok, jobJSON("team-a", "second", ""))
	if n := e.countJobs(); n != 1 {
		t.Fatalf("%d jobs, want 1", n)
	}
}

// Threat 5a. Guard: only idtyp exactly "app" takes the app path. Absent, "user" or another
// casing goes the person path, which needs a NAVident.
func TestRealPostgresM2M_IdtypNotApp_401(t *testing.T) {
	e := m2mEnv(t)
	for _, idtyp := range []any{nil, "user", "App", ""} {
		e.wantReason(401, ReasonPersonTokenRequired, "POST", jobsA, appToken(appClientID, map[string]any{"idtyp": idtyp}), jobJSON("team-a", "x", ""))
	}
	if n := e.countJobs(); n != 0 {
		t.Fatalf("%d jobs", n)
	}
}

// Threat 5b. Guard: Application refuses an app token with a NAVident.
func TestRealPostgresM2M_AppWithNAVident_401(t *testing.T) {
	e := m2mEnv(t)
	e.wantReason(401, ReasonUnknownClient, "POST", jobsA, appToken(appClientID, map[string]any{"NAVident": "A111111"}), jobJSON("team-a", "x", ""))
}

// Threat 6a. Guard: Application requires a lowercase-UUID oid.
func TestRealPostgresM2M_NonUUIDOid_401(t *testing.T) {
	e := m2mEnv(t)
	for _, oid := range []any{nil, "", "not-a-uuid", "ABCDEF00-0000-4000-8000-000000000000"} {
		e.wantReason(401, ReasonUnknownClient, "POST", jobsA, appToken(appClientID, map[string]any{"oid": oid}), jobJSON("team-a", "x", ""))
	}
}

// Threat 6b. Guard: Application requires tid to be our tenant.
func TestRealPostgresM2M_ForeignTenant_401(t *testing.T) {
	e := m2mEnv(t)
	for _, tid := range []any{nil, "", "11111111-2222-4333-8444-555555555555"} {
		e.wantReason(401, ReasonUnknownClient, "POST", jobsA, appToken(appClientID, map[string]any{"tid": tid}), jobJSON("team-a", "x", ""))
	}
}

// Threat 7a. Guard: jobScope binds the app to its profile's namespace.
func TestRealPostgresM2M_OtherNamespace_404(t *testing.T) {
	e := m2mEnv(t)
	e.want(404, "GET", nsBase+"team-b/agentjobs", appTok, "")
	e.want(404, "POST", nsBase+"team-b/agentjobs", appTok, jobJSON("team-b", "x", ""))
}

// Threat 7b. Guard: createJobV1 refuses another profile in the body.
func TestRealPostgresM2M_ForeignProfileRef_422(t *testing.T) {
	e := m2mEnv(t)
	e.wantReason(422, ReasonInvalid, "POST", jobsA, appTok, jobJSON("team-a", "x", `,"agentProfile":{"namespace":"team-a","name":"other"}`))
}

// Threat 8. Guard: appProfileByLookup refuses an app that two profiles name, also when only one of
// them opts in: ambiguity is decided over every profile before the mode.
func TestRealPostgresM2M_AmbiguousClient_Refused(t *testing.T) {
	for _, mode := range []string{"DelegatedAndApplication", "Delegated"} {
		t.Run(mode, func(t *testing.T) {
			e := m2mEnv(t)
			liveProfileMode(t, e.db, "team-a", "studio-two", otherClientID, "Read", mode)
			e.wantReason(409, ReasonClientIDInUse, "POST", jobsA, appTok, jobJSON("team-a", "x", ""))
		})
	}
}

// Threat 9. Guard: ordererKey (azp, oid). The app, a person through the same app (OBO) and a person
// via my-copilot never see or stop each other's jobs.
func TestRealPostgresM2M_OrdererIsolation(t *testing.T) {
	e := m2mEnv(t)
	e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "app-job", ""))
	e.want(201, "POST", jobsA, delegated("A111111"), jobJSON("team-a", "obo-job", ""))
	e.want(201, "POST", jobsA, person("A111111"), jobJSON("team-a", "person-job", studioRef))
	for tok, others := range map[string][]string{
		appTok:               {"obo-job", "person-job"},
		delegated("A111111"): {"app-job", "person-job"},
		person("A111111"):    {"app-job", "obo-job"},
	} {
		list := e.want(200, "GET", jobsA, tok, "")
		for _, o := range others {
			if strings.Contains(list, `"`+o+`"`) {
				t.Errorf("%.40s lists %s", tok, o)
			}
			e.want(404, "GET", jobsA+"/"+o, tok, "")
			e.want(404, "POST", jobsA+"/"+o+"/termination", tok, `{"mode":"Kill"}`)
		}
	}
}

// Threat 10. Guard: names are unique per orderer. The same name from a person and from the app
// is two jobs, and each gets back its own.
func TestRealPostgresM2M_SameNameDifferentOrderer(t *testing.T) {
	e := m2mEnv(t)
	e.want(201, "POST", jobsA, person("A111111"), jobJSON("team-a", "foo", studioRef+`,"maxAttempts":2`))
	e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "foo", ""))
	if j := decodeJob(t, e.want(200, "GET", jobsA+"/foo", appTok, "")); j.Status.CreatedBy.Kind != kindApplication || j.Spec.MaxAttempts == 2 {
		t.Fatalf("app got another job: %+v", j)
	}
	if j := decodeJob(t, e.want(200, "GET", jobsA+"/foo", person("A111111"), "")); j.Status.CreatedBy.Kind != "User" || j.Spec.MaxAttempts != 2 {
		t.Fatalf("person got another job: %+v", j)
	}
}

// Threat 11a. Guard: appOrderer sets kind Application and the client id as name.
func TestRealPostgresM2M_CreatedByKindApplication(t *testing.T) {
	e := m2mEnv(t)
	j := decodeJob(t, e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "first", "")))
	want := Actor{Kind: kindApplication, Name: appClientID, ClientID: appClientID}
	if j.Status.CreatedBy != want || j.Status.Orderer == nil || j.Status.Orderer.ClientID != appClientID {
		t.Fatalf("createdBy %+v orderer %+v", j.Status.CreatedBy, j.Status.Orderer)
	}
}

// Threat 11b. Guard: the audit actor is the app, with no NAVident.
func TestRealPostgresM2M_AuditActorIsApp(t *testing.T) {
	e := m2mEnv(t)
	e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "first", ""))
	var actor, kind, client, oid string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT actor, actor_kind, actor_client_id, actor_oid::text FROM audit_events WHERE action = 'job_created'`).Scan(&actor, &kind, &client, &oid); err != nil {
		t.Fatal(err)
	}
	if actor != appClientID || kind != kindApplication || client != appClientID || oid != appSPOid {
		t.Fatalf("audit: actor=%s kind=%s client=%s oid=%s", actor, kind, client, oid)
	}
}

// Threat 12. Guard: only the agentjobs routes take a token from an app other than my-copilot.
// Every other route, in the route table and in v1alpha1, refuses a live agent app's token.
func TestRealPostgresRouteTable_ApplicationDeniedEverywhereElse(t *testing.T) {
	e := m2mEnv(t)
	var patterns []string
	for p := range routeTable {
		patterns = append(patterns, p)
	}
	for _, rt := range e.srv.apisRouteList(apisTeams) {
		patterns = append(patterns, rt.pattern)
	}
	path := strings.NewReplacer("{namespace}", "team-a", "{name}", "first", "{n}", "1", "{$}", "")
	checked := 0
	for _, p := range patterns {
		method, route, _ := strings.Cut(p, " ")
		switch p {
		case "GET " + apisPrefix + "/namespaces/{namespace}/agentjobs", "POST " + apisPrefix + "/namespaces/{namespace}/agentjobs",
			"GET " + apisPrefix + "/namespaces/{namespace}/agentjobs/{name}", "POST " + apisPrefix + "/namespaces/{namespace}/agentjobs/{name}/termination":
			continue
		}
		code, body := e.do(method, path.Replace(route), appTok, "{}")
		if code == http.StatusNotFound && !strings.Contains(body, `"kind":"Status"`) {
			continue // not mounted in this environment (runtime routes, lease lookup)
		}
		checked++
		if code != http.StatusUnauthorized && code != http.StatusForbidden {
			t.Errorf("%s: app token got HTTP %d", p, code)
		}
	}
	if checked < 30 {
		t.Fatalf("checked only %d routes", checked)
	}
}

// postRaw sends one order to the server at url and returns the status code and Retry-After.
func (e *apisEnv) postRaw(url, tok, body string) (int, string) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+jobsA, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // httptest server URL
	if err != nil {
		e.t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Retry-After")
}

// Threat 13a. Guard: takeAppOrder's orders-per-minute limit, 429 RateLimited with Retry-After.
func TestRealPostgresM2M_OverRate_429(t *testing.T) {
	e := m2mEnv(t)
	for i := range appOrdersPerMinute {
		e.want(201, "POST", jobsA, appTok, jobJSON("team-a", fmt.Sprintf("j%d", i), ""))
		e.exec(`UPDATE runtime_jobs SET state = 'succeeded'`) // stay under the active cap
	}
	if code, retry := e.postRaw(e.url, appTok, jobJSON("team-a", "over", "")); code != http.StatusTooManyRequests || retry == "" {
		t.Fatalf("order %d: HTTP %d, Retry-After %q", appOrdersPerMinute+1, code, retry)
	}
	e.wantReason(429, ReasonRateLimited, "POST", jobsA, appTok, jobJSON("team-a", "over", ""))
	// A new window lets the app order again.
	e.exec(`UPDATE app_order_limits SET window_start = now() - interval '61 seconds'`)
	e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "over", ""))
}

// Threat 13b. Guard: takeAppOrder's cap on active jobs.
func TestRealPostgresM2M_ActiveCap_429(t *testing.T) {
	e := m2mEnv(t)
	for i := range appMaxActiveJobs {
		e.want(201, "POST", jobsA, appTok, jobJSON("team-a", fmt.Sprintf("j%d", i), ""))
	}
	e.wantReason(429, ReasonRateLimited, "POST", jobsA, appTok, jobJSON("team-a", "over", ""))
	e.want(200, "POST", jobsA+"/j0/termination", appTok, `{"mode":"Cancel"}`)
	e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "over", ""))
}

// Threat 13c. Guard: the count lives in Postgres, so two replicas share it.
func TestRealPostgresM2M_RateSharedAcrossReplicas(t *testing.T) {
	e := m2mEnv(t)
	s2 := newServer()
	s2.cluster = "dev-gcp"
	s2.resolveClientID = e.apps.resolve
	s2.store.Store(&storeBox{e.db})
	ts2 := httptest.NewServer(s2.routes(testAuthz(t), adminID, apisTeams, nil))
	t.Cleanup(ts2.Close)
	for i := range appOrdersPerMinute {
		url := e.url
		if i%2 == 1 {
			url = ts2.URL
		}
		if code, _ := e.postRaw(url, appTok, jobJSON("team-a", fmt.Sprintf("j%d", i), "")); code != http.StatusCreated {
			t.Fatalf("order %d: HTTP %d", i, code)
		}
		e.exec(`UPDATE runtime_jobs SET state = 'succeeded'`)
	}
	if code, _ := e.postRaw(ts2.URL, appTok, jobJSON("team-a", "over", "")); code != http.StatusTooManyRequests {
		t.Fatalf("replica 2 over the shared limit: HTTP %d", code)
	}
}

// Threat 13d. Guard: a failing counter refuses (503), never lets the order through.
func TestRealPostgresM2M_RateStoreDown_503(t *testing.T) {
	e := m2mEnv(t)
	e.exec(`DROP TABLE app_order_limits`)
	e.wantReason(503, ReasonServiceUnavailable, "POST", jobsA, appTok, jobJSON("team-a", "x", ""))
	if n := e.countJobs(); n != 0 {
		t.Fatalf("%d jobs", n)
	}
	// A person's order does not use the counter.
	e.want(201, "POST", jobsA, person("A111111"), jobJSON("team-a", "x", studioRef))
}

// Threat 13e. Guard: the active count is read under the per-app row lock. A job that becomes
// active while an order waits for the lock is counted, so the cap is never overshot.
func TestRealPostgresM2M_ParallelAtActiveCap_NoOvershoot(t *testing.T) {
	e := m2mEnv(t)
	for i := range appMaxActiveJobs {
		e.want(201, "POST", jobsA, appTok, jobJSON("team-a", fmt.Sprintf("j%d", i), ""))
	}
	e.exec(`UPDATE runtime_jobs SET state = 'succeeded' WHERE name = 'j0'`)
	ctx := t.Context()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM app_order_limits WHERE azp = $1 FOR UPDATE`, appClientID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE runtime_jobs SET state = 'queued' WHERE name = 'j0'`); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var code int
	go func() {
		defer close(done)
		code, _ = e.do("POST", jobsA, appTok, jobJSON("team-a", "racer", ""))
	}()
	if waitForBlockedBackend(t, e.db, tx.Conn().PgConn().PID(), done) == 0 {
		t.Fatalf("order completed without waiting for the app's row: HTTP %d", code)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if code != http.StatusTooManyRequests {
		t.Fatalf("order at the cap: HTTP %d, want 429", code)
	}
	// And plain parallel orders at the cap.
	e.exec(`UPDATE runtime_jobs SET state = 'succeeded' WHERE name = 'j0'`)
	var wg sync.WaitGroup
	for i := range 5 {
		wg.Go(func() { e.do("POST", jobsA, appTok, jobJSON("team-a", fmt.Sprintf("p%d", i), "")) })
	}
	wg.Wait()
	var active int
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM runtime_jobs WHERE state = 'queued'`).Scan(&active); err != nil || active != appMaxActiveJobs {
		t.Fatalf("%d active jobs, cap %d (%v)", active, appMaxActiveJobs, err)
	}
}

// Threat 13f. Guard: the counter is in the insert's transaction, so a retry of an existing job
// costs no quota.
func TestRealPostgresM2M_RetryDoesNotBurnQuota(t *testing.T) {
	e := m2mEnv(t)
	e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "same", ""))
	for range appOrdersPerMinute + 2 {
		e.want(200, "POST", jobsA, appTok, jobJSON("team-a", "same", ""))
	}
	var orders int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT orders FROM app_order_limits`).Scan(&orders); err != nil || orders != 1 {
		t.Fatalf("orders %d, %v", orders, err)
	}
}

// Threat 14. Guard: the team kill switch stops app orders too.
func TestRealPostgresM2M_TeamKillSwitch_503(t *testing.T) {
	e := m2mEnv(t)
	e.exec(`INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('team:team-a', 'x', 'A111111')`)
	e.wantReason(503, ReasonKillSwitchOn, "POST", jobsA, appTok, jobJSON("team-a", "x", ""))
}

// Threat 15. Guard: Orderer, used by the release before this one, refuses an app token, so a
// replica on the old image refuses an order during rollout.
func TestOrderer_AppToken_401(t *testing.T) {
	a := testAuthz(t)
	// The second token carries the person claims too, so only the idtyp check refuses it.
	for _, tok := range []string{appTok, appToken(appClientID, map[string]any{"NAVident": "A111111", "preferred_username": "A111111"})} {
		for _, delegatedPath := range []bool{false, true} {
			if _, _, _, _, _, err := a.Orderer(context.Background(), "Bearer "+tok, adminID, delegatedPath); !errors.Is(err, auth.ErrUnauthorized) {
				t.Errorf("delegated=%v: %v, want ErrUnauthorized", delegatedPath, err)
			}
		}
	}
}

// Threat 16. Guard: approvals take only a person's token. An app never approves or submits.
func TestRealPostgresApprovals_ApplicationKindRefused(t *testing.T) {
	e := m2mEnv(t)
	for _, p := range []string{
		nsBase + "team-a/agentprofiles/studio/approval",
		nsBase + "team-a/agentprofiles/studio/revocation",
		nsBase + "team-a/agentprofiles/studio/appapproval",
		nsBase + "copilot/mcpservers/dolly/approval",
		nsBase + "team-a/agentprofiles",
	} {
		if code, _ := e.do("POST", p, appTok, `{"generation":1,"contentHash":"v1:x"}`); code != http.StatusUnauthorized && code != http.StatusForbidden {
			t.Errorf("%s: HTTP %d", p, code)
		}
	}
	var n int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM agent_profile_team_approvals WHERE approved_by = $1`, appClientID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("app approvals: %d %v", n, err)
	}
}

// The team stops one app-ordered job (decision on #3707). Guard: jobFilter lets a team member name the
// app with ?orderer on termination only; nobody else may, and it never reaches another orderer's job.
func TestRealPostgresM2M_TeamStopsAppJob(t *testing.T) {
	e := m2mEnv(t)
	e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "first", ""))
	e.want(201, "POST", jobsA, delegated("A111111"), jobJSON("team-a", "obo", ""))
	q := "?orderer=" + appClientID
	stop := `{"mode":"Cancel"}`
	// Reading the app's jobs is not part of the decision.
	e.want(400, "GET", jobsA+q, person("A222222"), "")
	e.want(400, "GET", jobsA+"/first"+q, person("A222222"), "")
	e.want(404, "POST", jobsA+"/first/termination"+q, person("B444444"), stop)
	e.want(400, "POST", jobsA+"/first/termination"+q, delegated("A111111"), stop)
	e.want(400, "POST", jobsA+"/first/termination"+q, appTok, stop)
	e.want(400, "POST", jobsA+"/first/termination?orderer=not-a-uuid", person("A222222"), stop)
	e.want(404, "POST", jobsA+"/obo/termination"+q, person("A222222"), stop)
	j := decodeJob(t, e.want(200, "POST", jobsA+"/first/termination"+q, person("A222222"), stop))
	if condOf(j.Status.Conditions, "Failed").Reason != "Cancelled" {
		t.Fatalf("not cancelled: %+v", j.Status.Conditions)
	}
	// Two service principals of the app with the same job name: refused, never guessed.
	e.want(201, "POST", jobsA, appToken(appClientID, map[string]any{"oid": "77777777-7777-4777-8777-0000000000aa"}), jobJSON("team-a", "first", ""))
	e.want(201, "POST", jobsA, appTok, jobJSON("team-a", "twin", ""))
	e.want(201, "POST", jobsA, appToken(appClientID, map[string]any{"oid": "77777777-7777-4777-8777-0000000000aa"}), jobJSON("team-a", "twin", ""))
	e.wantReason(409, ReasonAlreadyExists, "POST", jobsA+"/twin/termination"+q, person("A222222"), stop)
}

// The mode validator accepts the opt-in value. Guard: validateProfileSpec.
func TestValidateProfileSpecMode(t *testing.T) {
	for mode, ok := range map[string]bool{"Delegated": true, "DelegatedAndApplication": true, "Application": false, "": false} {
		spec := studioSpec(t)
		spec.Mode = mode
		_, err := validateProfileSpec(spec)
		se, isStatus := errors.AsType[*statusError](err)
		modeRefused := isStatus && len(se.causes) > 0 && se.causes[0].Field == "spec.mode"
		if modeRefused == ok {
			t.Errorf("mode %q: err %v", mode, err)
		}
	}
}

// Same-name retries that both miss the first lookup, at the active cap: the one that waited for the
// profile lock gets the twin back (200), not 429. Guard: the twin check before takeAppOrder.
func TestRealPostgresM2M_ConcurrentRetryAtCap(t *testing.T) {
	e := m2mEnv(t)
	for i := range appMaxActiveJobs - 1 {
		e.want(201, "POST", jobsA, appTok, jobJSON("team-a", fmt.Sprintf("j%d", i), ""))
	}
	ctx := t.Context()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_profile_resources WHERE namespace = 'team-a' AND name = 'studio' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	codes := make([]int, 2)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i], _ = e.do("POST", jobsA, appTok, jobJSON("team-a", "same", "")) })
	}
	// The second waiter queues behind the first, so count every backend waiting on a lock, not only those the holder blocks.
	for waited := 0; ; waited++ {
		var n int
		if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n >= 2 {
			break
		}
		if waited > 500 {
			t.Fatal("the two orders never both waited for the profile lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	slices.Sort(codes)
	if codes[0] != http.StatusOK || codes[1] != http.StatusCreated {
		t.Fatalf("concurrent retries at the cap: %v, want one 201 and one 200", codes)
	}
}
