package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

const (
	leaseLookupPath  = "/internal/v1/runtime/leases"
	runtimeGatewayID = "88888888-8888-4888-8888-888888888888" // distinct from appClientID, so the profile client cannot come from the caller
)

// lookupLease asks for attempt 1 of a team-a job, the lease claimedLeaseForLookup creates.
func lookupLease(t *testing.T, h http.Handler, id int64, token string) *httptest.ResponseRecorder {
	t.Helper()
	return lookupAttempt(t, h, id, "team-a", 1, token)
}

func lookupAttempt(t *testing.T, h http.Handler, id int64, team string, attempt int, token string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, http.MethodGet, fmt.Sprintf("%s?job_id=%d&team=%s&attempt=%d", leaseLookupPath, id, team, attempt), token, "")
}

func runtimeGatewayAuthz(t *testing.T) *auth.Authz {
	t.Helper()
	a := testAuthz(t)
	if err := a.WithRuntimeGateway(runtimeGatewayID, "dev-gcp"); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestLeaseLookupConfig(t *testing.T) {
	a := runtimeGatewayAuthz(t)
	t.Setenv("FLEET_RUNTIME_CLIENT_IDS", "")
	t.Setenv("FLEET_RUNTIME_SWEEP_INTERVAL", "")
	for _, tc := range []struct {
		name, env string
		want      int
	}{
		{"off", "", http.StatusNotFound},
		{"on", "on", http.StatusServiceUnavailable},
		{"invalid", "yes", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FLEET_LEASE_LOOKUP", tc.env)
			api, err := New(Config{Authz: a, OperatorTeam: "team-b"})
			if tc.want == 0 {
				if err == nil || api != nil {
					t.Fatal("New accepted invalid FLEET_LEASE_LOOKUP")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := lookupLease(t, api.Handler(), 1, runtimeGatewayID).Code; got != tc.want {
				t.Errorf("lookup status = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLeaseLookupAuth(t *testing.T) {
	s := newServer()
	s.leaseLookup = true
	h := s.routes(runtimeGatewayAuthz(t), "", nil, nil)
	const rtClaims = `claims:{"idtyp":"app","azp":"` + runtimeGatewayID + `",`
	for _, tc := range []struct {
		name, token string
		want        int
	}{
		{"missing", "", http.StatusUnauthorized},
		// The Vertex proxy (#3575) and fleet-gateway's agent ingress (#3768); no database here, so 503 past the guard.
		{"gateway", gatewayID, http.StatusServiceUnavailable},
		{"registry", registryID, http.StatusForbidden},
		{"profile", appClientID, http.StatusForbidden},
		{"audience", rtClaims + `"aud":"unexpected"}`, http.StatusUnauthorized},
		{"issuer", rtClaims + `"iss":"https://unexpected.example"}`, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lookupLease(t, h, 1, tc.token).Code; got != tc.want {
				t.Errorf("lookup status = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLeaseLookupBadParams(t *testing.T) {
	s := newServer()
	s.leaseLookup = true
	h := s.routes(runtimeGatewayAuthz(t), "", nil, nil)
	for _, tc := range []struct{ name, jobID, team, attempt string }{
		{"missing_job", "", "team-a", "1"},
		{"zero_job", "0", "team-a", "1"},
		{"negative_job", "-1", "team-a", "1"},
		{"non_integer_job", "1.5", "team-a", "1"},
		{"plus_job", "+1", "team-a", "1"},
		{"leading_zero_job", "01", "team-a", "1"},
		{"overflow_job", "9223372036854775808", "team-a", "1"},
		{"missing_team", "1", "", "1"},
		{"uppercase_team", "1", "Team-a", "1"},
		{"dash_team", "1", "-team", "1"},
		{"long_team", "1", strings.Repeat("a", 64), "1"},
		{"missing_attempt", "1", "team-a", ""},
		{"zero_attempt", "1", "team-a", "0"},
		{"leading_zero_attempt", "1", "team-a", "01"},
		{"int32_overflow_attempt", "1", "team-a", "2147483648"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := leaseLookupPath + "?job_id=" + tc.jobID + "&team=" + tc.team + "&attempt=" + tc.attempt
			if got := do(t, h, http.MethodGet, path, runtimeGatewayID, "").Code; got != http.StatusBadRequest {
				t.Errorf("lookup status = %d, want 400", got)
			}
		})
	}
}

func claimedLeaseForLookup(t *testing.T) (*jobEnv, Lease, string) {
	t.Helper()
	e := newJobEnv(t)
	s := newServer()
	s.leaseLookup = true
	s.store.Store(&storeBox{e.db})
	e.h = s.routes(runtimeGatewayAuthz(t), adminID, testTeams, testRuntimeAuth(t))
	e.srv = s
	id := e.createJob(`{"kind":"review","params":{"repo":"navikt/lease-test"},"max_attempts":3}`)
	bindApp(t, e.db, id)
	token := tok(1)
	code, l := e.claim(token)
	if code != http.StatusOK || l.JobID != id || l.LeaseID == "" {
		t.Fatalf("claim status = %d, want 200 with a lease for job %d", code, id)
	}
	return e, l, token
}

func TestRealPostgresLeaseLookupHappyPath(t *testing.T) {
	e, claim, _ := claimedLeaseForLookup(t)
	r := lookupLease(t, e.h, claim.JobID, runtimeGatewayID)
	if r.Code != http.StatusOK || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("lookup status = %d, Cache-Control = %q; want 200, no-store", r.Code, r.Header().Get("Cache-Control"))
	}
	var l ActiveLease
	var fields map[string]json.RawMessage
	if json.Unmarshal(r.Body.Bytes(), &l) != nil || json.Unmarshal(r.Body.Bytes(), &fields) != nil {
		t.Fatal("invalid lease JSON")
	}
	if _, ok := fields["claim_token"]; ok || len(fields) != 11 || fields["params"] != nil || l.Command != "continue" {
		t.Fatalf("lookup returned fields outside the lease contract: %s", r.Body)
	}
	if l.Attempt != 1 || l.WorkloadClientID == nil || *l.WorkloadClientID != appClientID {
		t.Errorf("attempt %d, workload client %v; want 1 and the job's client", l.Attempt, l.WorkloadClientID)
	}
	if l.JobID != claim.JobID || l.Team != claim.Team || l.LeaseID != claim.LeaseID ||
		!l.LeaseExpiresAt.Equal(claim.LeaseExpiresAt) || l.LeaseTTLSeconds <= 0 || l.LeaseTTLSeconds > claim.LeaseTTLSeconds {
		t.Error("lookup does not match the claimed lease")
	}
}

// fleet-gateway reads the job's principal and its pinned profile generation's grants from the same answer (#3768).
func TestRealPostgresLeaseLookupGrants(t *testing.T) {
	e, claim, _ := claimedLeaseForLookup(t)
	var ns, name, uid string
	var gen int
	var grants string
	if err := e.db.pool.QueryRow(t.Context(), `SELECT j.submitted_spec->'agentProfile'->>'namespace', j.submitted_spec->'agentProfile'->>'name', j.agent_profile_generation, g.spec->'grants', r.uid::text
		FROM runtime_jobs j JOIN agent_profile_generations g ON g.namespace = j.submitted_spec->'agentProfile'->>'namespace'
		AND g.name = j.submitted_spec->'agentProfile'->>'name' AND g.generation = j.agent_profile_generation
		JOIN agent_profile_resources r ON r.namespace = g.namespace AND r.name = g.name WHERE j.id = $1`, claim.JobID).Scan(&ns, &name, &gen, &grants, &uid); err != nil {
		t.Fatal(err)
	}
	var spec []AgentGrantV1
	if err := json.Unmarshal([]byte(grants), &spec); err != nil || len(spec) == 0 {
		t.Fatalf("fixture has no grants: %s", grants)
	}
	r := lookupLease(t, e.h, claim.JobID, gatewayID)
	var l ActiveLease
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &l) != nil {
		t.Fatalf("gateway lookup = %d %s, want 200", r.Code, r.Body)
	}
	if l.Principal != PrincipalDelegated || uid == "" || l.Profile != (LeaseProfile{ns, name, gen, uid}) || len(l.Grants) != len(spec) {
		t.Fatalf("principal %q profile %+v grants %+v; want Delegated %s/%s gen %d and %d grants", l.Principal, l.Profile, l.Grants, ns, name, gen, len(spec))
	}
	if g := l.Grants[0]; g.Route != spec[0].ServerRef.key() || g.MaxRisk != strings.ToLower(spec[0].MaxRisk) || strings.Join(g.Tools, ",") != strings.Join(spec[0].AllowedTools, ",") {
		t.Errorf("grant %+v does not match the generation's %+v", g, spec[0])
	}
}

// A profile or binding that is not live answers 404 like no lease.
func TestRealPostgresLeaseLookupProfile(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"already_revoked", `UPDATE agent_profile_resources SET revoked = true`},
		{"binding_profile_changed", `UPDATE workload_binding_generations SET spec = jsonb_set(spec, '{profileRef,name}', '"other"')`},
		{"job_client_not_live", `UPDATE runtime_jobs SET workload_client_id = '66666666-6666-4666-8666-666666666666'`},
		{"app_job_without_binding", `UPDATE runtime_jobs SET workload_binding_uid = NULL, workload_client_id = NULL, orderer_client_id = '` + appClientID + `'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, l, _ := claimedLeaseForLookup(t)
			e.exec(tc.sql)
			if got := lookupLease(t, e.h, l.JobID, runtimeGatewayID).Code; got != http.StatusNotFound {
				t.Errorf("lookup status = %d, want 404", got)
			}
		})
	}
}

// A token for an earlier attempt must not reach the lease of a later one, and a future attempt matches nothing.
func TestRealPostgresLeaseLookupAttempt(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	if got := lookupAttempt(t, e.h, l.JobID, "team-a", 2, runtimeGatewayID).Code; got != http.StatusNotFound {
		t.Errorf("future attempt = %d, want 404", got)
	}
	e.exec(`UPDATE runtime_leases SET expires_at = now() - interval '1 second' WHERE job_id = $1`, l.JobID)
	if c, again := e.claim(tok(2)); c != http.StatusOK || again.Attempt != 2 {
		t.Fatalf("reclaim = %d %+v, want attempt 2", c, again)
	}
	if got := lookupAttempt(t, e.h, l.JobID, "team-a", 1, runtimeGatewayID).Code; got != http.StatusNotFound {
		t.Errorf("stale attempt = %d, want 404", got)
	}
	if got := lookupAttempt(t, e.h, l.JobID, "team-a", 2, runtimeGatewayID).Code; got != http.StatusOK {
		t.Errorf("current attempt = %d, want 200", got)
	}
}

func TestRealPostgresLeaseLookupScope(t *testing.T) {
	const otherClient = "66666666-6666-4666-8666-666666666666"
	for _, tc := range []struct {
		name, team string
		change     func(*jobEnv)
	}{
		{"other_team_param", "team-b", func(e *jobEnv) { liveProfile(e.t, e.db, "team-b", "studio", otherClient, "Read") }},
		{"unknown_team_param", "team-zz", func(*jobEnv) {}},
		{"wrong_job_team", "team-a", func(e *jobEnv) { e.exec(`UPDATE runtime_jobs SET team = 'team-b'`) }},
		{"wrong_spec_namespace", "team-a", func(e *jobEnv) {
			liveProfile(e.t, e.db, "team-b", "studio", otherClient, "Read")
			e.exec(`UPDATE runtime_jobs SET submitted_spec = '{"agentProfile":{"namespace":"team-b","name":"studio"}}'`)
		}},
		{"replaced_generation", "team-a", (*jobEnv).replaceGen1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, l, _ := claimedLeaseForLookup(t)
			tc.change(e)
			if got := lookupAttempt(t, e.h, l.JobID, tc.team, 1, runtimeGatewayID).Code; got != http.StatusNotFound {
				t.Errorf("lookup status = %d, want 404", got)
			}
		})
	}
}

func TestRealPostgresLeaseLookupInactive(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"expired", `UPDATE runtime_leases SET expires_at = now() - interval '1 second'`},
		{"non_leased_job", `UPDATE runtime_jobs SET state = 'queued'`},
		{"pending_kill", `UPDATE runtime_jobs SET command = 'kill'`},
		{"team_kill_switch", `INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('team:team-a', 'test', 'A111111')`},
		{"global_kill_switch", `INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('global', 'test', 'A111111')`},
		{"null_spec", `UPDATE runtime_jobs SET submitted_spec = NULL`},
		{"null_generation", `UPDATE runtime_jobs SET agent_profile_generation = NULL`},
		{"revoked_grant", `UPDATE agent_profile_grants SET revoked_at = now()`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, l, _ := claimedLeaseForLookup(t)
			e.exec(tc.sql)
			if got := lookupLease(t, e.h, l.JobID, runtimeGatewayID).Code; got != http.StatusNotFound {
				t.Errorf("lookup status = %d, want 404", got)
			}
		})
	}
}

func TestRealPostgresLeaseLookupMissing(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	if got := lookupLease(t, e.h, l.JobID+1, runtimeGatewayID).Code; got != http.StatusNotFound {
		t.Errorf("lookup status = %d, want 404", got)
	}
}

func TestRealPostgresLeaseLookupFinished(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	if err := e.db.Finish(t.Context(), runtimeID, l.LeaseID, true, "ok", ""); err != nil {
		t.Fatal(err)
	}
	// Restore the job state to exercise the lease's ended_at guard on its own.
	e.exec(`UPDATE runtime_jobs SET state = 'leased'`)
	if got := lookupLease(t, e.h, l.JobID, runtimeGatewayID).Code; got != http.StatusNotFound {
		t.Errorf("lookup status = %d, want 404", got)
	}
}

func TestRealPostgresLeaseLookupKilled(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	by := caller{Ident: "A111111"}
	if err := e.db.SetKillSwitch(t.Context(), by, "team:team-a", true, "test"); err != nil {
		t.Fatal(err)
	}
	if code, cmd := e.heartbeat(l.LeaseID); code != http.StatusOK || cmd != cmdKill {
		t.Fatalf("heartbeat = %d %q, want 200 kill", code, cmd)
	}
	if err := e.db.SetKillSwitch(t.Context(), by, "team:team-a", false, ""); err != nil {
		t.Fatal(err)
	}
	if got := lookupLease(t, e.h, l.JobID, runtimeGatewayID).Code; got != http.StatusNotFound {
		t.Errorf("lookup status = %d, want 404", got)
	}
}

type beforeLeaseRead func()

func (f beforeLeaseRead) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.Contains(q.SQL, "FROM runtime_leases l JOIN runtime_jobs j") {
		f()
	}
	return ctx
}

func (beforeLeaseRead) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestRealPostgresLeaseLookupProfileChangesBetweenReads(t *testing.T) {
	t.Run("revoked_profile", func(t *testing.T) {
		e, l, _ := claimedLeaseForLookup(t)
		assertLeaseLookupAfterProfileRead(t, e, l, func() {
			e.exec(`UPDATE agent_profile_resources SET revoked = true`)
		})
	})
	// The profile stays live but the binding stops; the binding check in the lease read rejects it.
	for name, sql := range map[string]string{
		"binding_revoked":  `UPDATE workload_binding_resources SET revoked = true`,
		"workload_removed": `UPDATE workload_binding_workloads SET live = false`,
	} {
		t.Run(name, func(t *testing.T) {
			e, l, _ := claimedLeaseForLookup(t)
			assertLeaseLookupAfterProfileRead(t, e, l, func() { e.exec(sql) })
		})
	}
}

func assertLeaseLookupAfterProfileRead(t *testing.T, e *jobEnv, l Lease, change func()) {
	t.Helper()
	cfg := e.db.pool.(*pgxpool.Pool).Config()
	changed := false
	cfg.ConnConfig.Tracer = beforeLeaseRead(func() {
		change()
		changed = true
	})
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := newServer()
	s.leaseLookup = true
	s.store.Store(&storeBox{&DB{pool: pool}})
	if got := lookupLease(t, s.routes(runtimeGatewayAuthz(t), "", nil, nil), l.JobID, runtimeGatewayID).Code; got != http.StatusNotFound {
		t.Errorf("lookup status = %d, want 404", got)
	}
	if !changed {
		t.Error("profile was not changed before the lease read")
	}
}

func TestRealPostgresLeaseLookupHeartbeatRace(t *testing.T) {
	e, claim, _ := claimedLeaseForLookup(t)
	e.exec(`UPDATE runtime_leases SET expires_at = now() + interval '30 seconds'`)
	lookup := func() *httptest.ResponseRecorder {
		return lookupLease(t, e.h, claim.JobID, runtimeGatewayID)
	}
	readLive := func(r *httptest.ResponseRecorder) ActiveLease {
		var l ActiveLease
		if r.Code != http.StatusOK {
			t.Errorf("lookup status = %d, want 200", r.Code)
		} else if json.Unmarshal(r.Body.Bytes(), &l) != nil || !l.LeaseExpiresAt.After(time.Now()) {
			t.Error("lookup returned an invalid or expired lease")
		}
		return l
	}
	before := readLive(lookup())
	code, beat := e.heartbeatResp(claim.LeaseID)
	if code != http.StatusOK || beat.Command != cmdContinue {
		t.Fatalf("heartbeat = %d %q, want 200 continue", code, beat.Command)
	}
	after := readLive(lookup())
	if !after.LeaseExpiresAt.After(before.LeaseExpiresAt) || !after.LeaseExpiresAt.Equal(beat.LeaseExpiresAt) {
		t.Error("lookup expiry does not match the heartbeat extension")
	}

	const n = 50
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() { readLive(lookup()) })
		wg.Go(func() {
			if code, cmd := e.heartbeat(claim.LeaseID); code != http.StatusOK || cmd != cmdContinue {
				t.Errorf("concurrent heartbeat = %d %q, want 200 continue", code, cmd)
			}
		})
	}
	wg.Wait()
	if err := e.command("team-a", "A111111", claim.JobID, cmdKill); err != nil {
		t.Fatal(err)
	}
	if code, cmd := e.heartbeat(claim.LeaseID); code != http.StatusOK || cmd != cmdKill {
		t.Fatalf("heartbeat = %d %q, want 200 kill", code, cmd)
	}
	for range n {
		wg.Go(func() {
			if got := lookup().Code; got != http.StatusNotFound {
				t.Errorf("lookup after kill = %d, want 404", got)
			}
		})
		wg.Go(func() {
			if code, _ := e.heartbeat(claim.LeaseID); code != http.StatusGone {
				t.Errorf("heartbeat after kill = %d, want 410", code)
			}
		})
	}
	wg.Wait()
}

// The runtime gateway (dev, #3369) may read the lease lookup and nothing else.
func TestRuntimeGatewayOnlyOnLeaseLookup(t *testing.T) {
	const rtID = runtimeGatewayID
	s := newServer()
	s.leaseLookup = true
	h := s.routes(runtimeGatewayAuthz(t), "", nil, nil)
	if got := lookupLease(t, h, 1, rtID).Code; got == http.StatusUnauthorized || got == http.StatusForbidden {
		t.Errorf("runtime gateway on lease lookup = %d, want past the guard", got)
	}
	for _, p := range []string{"/internal/v1/snapshots/routes", "/internal/v1/snapshots/registry"} {
		if got := do(t, h, http.MethodGet, p, rtID, "").Code; got != http.StatusForbidden {
			t.Errorf("runtime gateway on %s = %d, want 403", p, got)
		}
	}
	if got := do(t, h, http.MethodPost, leaseLookupPath+"?job_id=1&team=team-a&attempt=1", rtID, "").Code; got != http.StatusMethodNotAllowed {
		t.Errorf("POST lease lookup = %d, want 405", got)
	}
}

// A cancelled job keeps its lease for one TTL; the lookup says so, so the Vertex proxy can refuse new calls.
func TestRealPostgresLeaseLookupShowsCancel(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	e.exec(`UPDATE runtime_jobs SET command = 'cancel'`)
	r := lookupLease(t, e.h, l.JobID, runtimeGatewayID)
	var got ActiveLease
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &got) != nil || got.Command != "cancel" {
		t.Errorf("lookup = %d %s, want 200 with command cancel", r.Code, r.Body)
	}
}
