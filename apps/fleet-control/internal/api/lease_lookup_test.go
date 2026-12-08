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
)

const (
	leaseLookupPath  = "/internal/v1/runtime/leases"
	runtimeGatewayID = "55555555-5555-4555-8555-555555555555"
)

func lookupLease(t *testing.T, h http.Handler, id int64, clientID, token string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, http.MethodGet, fmt.Sprintf("%s?job_id=%d&client_id=%s", leaseLookupPath, id, clientID), token, "")
}

func TestLeaseLookupConfig(t *testing.T) {
	a := testAuthz(t)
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
			api, err := New(Config{Authz: a})
			if tc.want == 0 {
				if err == nil || api != nil {
					t.Fatal("New accepted invalid FLEET_LEASE_LOOKUP")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := lookupLease(t, api.Handler(), 1, appClientID, gatewayID).Code; got != tc.want {
				t.Errorf("lookup status = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLeaseLookupAuth(t *testing.T) {
	s := newServer()
	s.leaseLookup = true
	h := s.routes(testAuthz(t), "", nil, nil)
	const gatewayClaims = `claims:{"idtyp":"app","azp":"` + gatewayID + `",`
	for _, tc := range []struct {
		name, token string
		want        int
	}{
		{"missing", "", http.StatusUnauthorized},
		{"registry", registryID, http.StatusForbidden},
		{"profile", appClientID, http.StatusForbidden},
		{"audience", gatewayClaims + `"aud":"unexpected"}`, http.StatusUnauthorized},
		{"issuer", gatewayClaims + `"iss":"https://unexpected.example"}`, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lookupLease(t, h, 1, appClientID, tc.token).Code; got != tc.want {
				t.Errorf("lookup status = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLeaseLookupBadParams(t *testing.T) {
	s := newServer()
	s.leaseLookup = true
	h := s.routes(testAuthz(t), "", nil, nil)
	const validUUID = "55555555-5555-4555-8555-55555555555a"
	for _, tc := range []struct{ name, jobID, clientID string }{
		{"missing_job", "", validUUID},
		{"zero_job", "0", validUUID},
		{"negative_job", "-1", validUUID},
		{"non_integer_job", "1.5", validUUID},
		{"overflow_job", "9223372036854775808", validUUID},
		{"missing_client", "1", ""},
		{"malformed_client", "1", "not-a-uuid"},
		{"uppercase_client", "1", "55555555-5555-4555-8555-55555555555A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := leaseLookupPath + "?job_id=" + tc.jobID + "&client_id=" + tc.clientID
			if got := do(t, h, http.MethodGet, path, gatewayID, "").Code; got != http.StatusBadRequest {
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
	a := testAuthz(t)
	if err := a.WithRuntimeGateway(runtimeGatewayID, "dev-gcp"); err != nil {
		t.Fatal(err)
	}
	e.h = s.routes(a, adminID, testTeams, testRuntimeAuth(t))
	e.srv = s
	id := e.createJob(`{"kind":"review","params":{"repo":"navikt/lease-test"}}`)
	token := tok(1)
	code, l := e.claim(token)
	if code != http.StatusOK || l.JobID != id || l.LeaseID == "" {
		t.Fatalf("claim status = %d, want 200 with a lease for job %d", code, id)
	}
	return e, l, token
}

func TestRealPostgresLeaseLookupHappyPath(t *testing.T) {
	e, claim, token := claimedLeaseForLookup(t)
	r := lookupLease(t, e.h, claim.JobID, appClientID, gatewayID)
	if r.Code != http.StatusOK || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("lookup status = %d, Cache-Control = %q; want 200, no-store", r.Code, r.Header().Get("Cache-Control"))
	}
	var l ActiveLease
	var fields map[string]json.RawMessage
	if json.Unmarshal(r.Body.Bytes(), &l) != nil || json.Unmarshal(r.Body.Bytes(), &fields) != nil {
		t.Fatal("invalid lease JSON")
	}
	if len(fields) != 7 || fields["params"] != nil || l.Command != "continue" {
		t.Fatal("lookup returned fields outside the lease contract")
	}
	if l.ClaimToken != token {
		t.Error("claim token differs from the original claim")
	}
	if l.JobID != claim.JobID || l.Team != claim.Team || l.LeaseID != claim.LeaseID ||
		!l.LeaseExpiresAt.Equal(claim.LeaseExpiresAt) || l.LeaseTTLSeconds <= 0 || l.LeaseTTLSeconds > claim.LeaseTTLSeconds {
		t.Error("lookup does not match the claimed lease")
	}
}

func TestRealPostgresLeaseLookupClient(t *testing.T) {
	for _, tc := range []struct{ name, client, sql string }{
		{"unknown", registryID, ""},
		{"unverified", appClientID, `UPDATE agent_profile_generations SET identity_verified_at = NULL`},
		{"generation_client_mismatch", appClientID, `ALTER TABLE agent_profile_generations DISABLE TRIGGER agent_profile_client_fixed;
			UPDATE agent_profile_generations SET entra_client_id = '66666666-6666-4666-8666-666666666666';
			ALTER TABLE agent_profile_generations ENABLE TRIGGER agent_profile_client_fixed`},
		{"published_client_missing", appClientID, `UPDATE agent_profile_resources SET published_client_id = NULL`},
		{"already_revoked", appClientID, `UPDATE agent_profile_resources SET revoked = true`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, l, _ := claimedLeaseForLookup(t)
			if tc.sql != "" {
				e.exec(tc.sql)
			}
			if got := lookupLease(t, e.h, l.JobID, tc.client, gatewayID).Code; got != http.StatusUnauthorized {
				t.Errorf("lookup status = %d, want 401", got)
			}
		})
	}
}

func TestRealPostgresLeaseLookupScope(t *testing.T) {
	const otherClient = "66666666-6666-4666-8666-666666666666"
	for _, tc := range []struct {
		name, client string
		change       func(*jobEnv)
	}{
		{"other_team", otherClient, func(e *jobEnv) { liveProfile(e.t, e.db, "team-b", "studio", otherClient, "Read") }},
		{"other_name", otherClient, func(e *jobEnv) { liveProfile(e.t, e.db, "team-a", "other", otherClient, "Read") }},
		{"wrong_job_team", appClientID, func(e *jobEnv) { e.exec(`UPDATE runtime_jobs SET team = 'team-b'`) }},
		{"wrong_spec_namespace", appClientID, func(e *jobEnv) {
			liveProfile(e.t, e.db, "team-b", "studio", otherClient, "Read")
			e.exec(`UPDATE runtime_jobs SET submitted_spec = '{"agentProfile":{"namespace":"team-b","name":"studio"}}'`)
		}},
		{"replaced_generation", appClientID, (*jobEnv).replaceGen1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, l, _ := claimedLeaseForLookup(t)
			tc.change(e)
			if got := lookupLease(t, e.h, l.JobID, tc.client, gatewayID).Code; got != http.StatusNotFound {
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
			if got := lookupLease(t, e.h, l.JobID, appClientID, gatewayID).Code; got != http.StatusNotFound {
				t.Errorf("lookup status = %d, want 404", got)
			}
		})
	}
}

func TestRealPostgresLeaseLookupMissing(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	if got := lookupLease(t, e.h, l.JobID+1, appClientID, gatewayID).Code; got != http.StatusNotFound {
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
	if got := lookupLease(t, e.h, l.JobID, appClientID, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("lookup status = %d, want 404", got)
	}
}

func TestRealPostgresLeaseLookupKilled(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	by := caller{Ident: "A111111"}
	if err := e.db.SetKillSwitch(t.Context(), by, "team:team-a", true, "test", false); err != nil {
		t.Fatal(err)
	}
	if code, cmd := e.heartbeat(l.LeaseID); code != http.StatusOK || cmd != cmdKill {
		t.Fatalf("heartbeat = %d %q, want 200 kill", code, cmd)
	}
	if err := e.db.SetKillSwitch(t.Context(), by, "team:team-a", false, "", false); err != nil {
		t.Fatal(err)
	}
	if got := lookupLease(t, e.h, l.JobID, appClientID, gatewayID).Code; got != http.StatusNotFound {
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
	t.Run("generation_mismatch", func(t *testing.T) {
		e, l, _ := claimedLeaseForLookup(t)
		assertLeaseLookupAfterProfileRead(t, e, l, func() {
			// Make the job live under generation 2 so only the generation read by the lookup rejects it.
			e.replaceGen1()
			e.exec(`UPDATE runtime_jobs SET agent_profile_generation = 2`)
		})
	})
	// The profile stays live under a new identity; only the client recheck in the lease read rejects it.
	// One column at a time, so each predicate has its own test.
	for name, sql := range map[string]string{
		"published_client_changes": `UPDATE agent_profile_resources SET published_client_id = '66666666-6666-4666-8666-666666666666'`,
		"generation_client_changes": `ALTER TABLE agent_profile_generations DISABLE TRIGGER agent_profile_client_fixed;
			UPDATE agent_profile_generations SET entra_client_id = '66666666-6666-4666-8666-666666666666';
			ALTER TABLE agent_profile_generations ENABLE TRIGGER agent_profile_client_fixed`,
	} {
		t.Run(name, func(t *testing.T) {
			e, l, _ := claimedLeaseForLookup(t)
			assertLeaseLookupAfterProfileRead(t, e, l, func() { e.exec(sql) })
		})
	}
}

func assertLeaseLookupAfterProfileRead(t *testing.T, e *jobEnv, l Lease, change func()) {
	t.Helper()
	cfg := e.db.pool.Config()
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
	if got := lookupLease(t, s.routes(testAuthz(t), "", nil, nil), l.JobID, appClientID, gatewayID).Code; got != http.StatusNotFound {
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
		return lookupLease(t, e.h, claim.JobID, appClientID, gatewayID)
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
	a := testAuthz(t)
	if err := a.WithRuntimeGateway(rtID, "dev-gcp"); err != nil {
		t.Fatal(err)
	}
	s := newServer()
	s.leaseLookup = true
	h := s.routes(a, "", nil, nil)
	if got := lookupLease(t, h, 1, appClientID, rtID).Code; got == http.StatusUnauthorized || got == http.StatusForbidden {
		t.Errorf("runtime gateway on lease lookup = %d, want past the guard", got)
	}
	for _, p := range []string{"/internal/v1/snapshots/routes", "/internal/v1/snapshots/registry"} {
		if got := do(t, h, http.MethodGet, p, rtID, "").Code; got != http.StatusForbidden {
			t.Errorf("runtime gateway on %s = %d, want 403", p, got)
		}
	}
	if got := do(t, h, http.MethodPost, leaseLookupPath+"?job_id=1&client_id="+appClientID, rtID, "").Code; got != http.StatusMethodNotAllowed {
		t.Errorf("POST lease lookup = %d, want 405", got)
	}
}

// A cancelled job keeps its lease for one TTL; the lookup says so, so the Vertex proxy can refuse new calls.
func TestRealPostgresLeaseLookupShowsCancel(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	e.exec(`UPDATE runtime_jobs SET command = 'cancel'`)
	r := lookupLease(t, e.h, l.JobID, appClientID, gatewayID)
	var got ActiveLease
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &got) != nil || got.Command != "cancel" {
		t.Errorf("lookup = %d %s, want 200 with command cancel", r.Code, r.Body)
	}
}

// The runtime gateway gets the lease without the worker's claim token; the gateway's answer is unchanged.
func TestRealPostgresLeaseLookupRuntimeHasNoClaimToken(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	r := lookupLease(t, e.h, l.JobID, appClientID, runtimeGatewayID)
	var fields map[string]json.RawMessage
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &fields) != nil {
		t.Fatalf("lookup = %d %s", r.Code, r.Body)
	}
	if _, ok := fields["claim_token"]; ok || len(fields) != 6 || string(fields["lease_id"]) != `"`+l.LeaseID+`"` {
		t.Errorf("runtime lease fields = %v, want the six without claim_token", fields)
	}
	if g := lookupLease(t, e.h, l.JobID, appClientID, gatewayID); !strings.Contains(g.Body.String(), `"claim_token"`) {
		t.Error("gateway answer lost claim_token")
	}
}

// claim_token is allowlisted to the gateway: the runtime gateway and a handler reached without a caller never get it,
// and the runtime gateway's answer still carries command, also when the job is cancelled.
func TestRealPostgresLeaseLookupClaimTokenAllowlist(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	noToken := func(name string, body []byte, wantCommand string) {
		t.Helper()
		var f map[string]json.RawMessage
		if json.Unmarshal(body, &f) != nil {
			t.Fatalf("%s: invalid JSON %s", name, body)
		}
		if _, ok := f["claim_token"]; ok {
			t.Errorf("%s: answer has claim_token", name)
		}
		if string(f["command"]) != `"`+wantCommand+`"` {
			t.Errorf("%s: command = %s, want %q", name, f["command"], wantCommand)
		}
	}
	r := httptest.NewRecorder()
	e.srv.activeLease(r, httptest.NewRequest(http.MethodGet, fmt.Sprintf("%s?job_id=%d&client_id=%s", leaseLookupPath, l.JobID, appClientID), nil))
	if r.Code != http.StatusOK {
		t.Fatalf("no caller: %d %s", r.Code, r.Body)
	}
	noToken("no caller", r.Body.Bytes(), "continue")
	e.exec(`UPDATE runtime_jobs SET command = 'cancel'`)
	rt := lookupLease(t, e.h, l.JobID, appClientID, runtimeGatewayID)
	if rt.Code != http.StatusOK {
		t.Fatalf("runtime gateway, cancelled: %d", rt.Code)
	}
	noToken("runtime gateway, cancelled", rt.Body.Bytes(), "cancel")
}
