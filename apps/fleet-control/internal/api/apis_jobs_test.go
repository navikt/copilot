package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const appClientID = "55555555-5555-4555-8555-555555555555"

// delegated is a person's OBO token obtained by the app appClientID.
func delegated(ident string) string { return "user:" + appClientID + ":" + ident }

// liveProfile stores a published, unexpired profile with an active grant
// on a published copilot/dolly server and, for a non-empty clientID, a live
// workload binding of the same name for dev-gcp:<ns>:studio-api.
func liveProfile(t *testing.T, db *DB, ns, name, clientID, risk string) {
	t.Helper()
	spec := `{"principal":"Delegated","grants":[{"serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"copilot","name":"dolly"},"allowedTools":["hent"],"maxRisk":"` + risk + `"}],"quota":{}}`
	ctx := context.Background()
	if _, err := db.pool.Exec(ctx, `INSERT INTO servers (namespace, name, published_version, status) VALUES ('copilot', 'dolly', 1, 'published') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, route_path, target, upstream_url, enabled, tools, submitted_by, published_at, approved_via)
		VALUES ('copilot', 'dolly', 1, '/mcp/copilot/dolly', 'http://dolly', 'http://dolly', true, ARRAY['hent'], 'seed', now(), 'seed') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	// Published last, through the update the approval trigger checks (#3583).
	for _, q := range []string{
		`INSERT INTO agent_profile_resources (namespace, name) VALUES ($1, $2)`,
		`INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, submitted_by, submitted_by_kind, submitted_by_oid,
			approved_at, expires_at, grant_hashes) VALUES ($1, $2, 1, $3::jsonb, 'v1:x', 'A111111', 'User', '` + testOid("A111111") + `', now(), now() + interval '1 day', '{"copilot/dolly":"v1:grant-dolly"}')`,
		`INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by, granted_at) VALUES ($1, $2, 1, 'copilot/dolly', 'v1:grant-dolly', 'A222222', now())`,
		`INSERT INTO agent_profile_team_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid) VALUES ($1, $2, 1, 'v1:x', 'A555555', '` + testOid("A555555") + `')`,
		`UPDATE agent_profile_resources SET published_generation = 1 WHERE namespace = $1 AND name = $2`,
	} {
		args := []any{ns, name}
		if strings.Contains(q, "$3") {
			args = append(args, spec)
		}
		if _, err := db.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	if clientID != "" {
		liveBinding(t, db, ns, name, name, "studio-api", clientID)
	}
}

// liveBinding stores a published workload binding ns/name for
// dev-gcp:<ns>:<app> with clientID, approved by the team and the operator
// group through the publish trigger.
func liveBinding(t *testing.T, db *DB, ns, name, profile, app, clientID string) {
	t.Helper()
	ctx := context.Background()
	spec := `{"profileRef":{"name":"` + profile + `"},"workloads":[{"cluster":"dev-gcp","namespace":"` + ns + `","app":"` + app + `"}]}`
	for _, q := range []string{
		`INSERT INTO workload_binding_resources (namespace, name) VALUES ($1, $2)`,
		`INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind, submitted_by_oid)
			VALUES ($1, $2, 1, '` + spec + `'::jsonb, 'v1:b', true, 'A111111', 'User', '` + testOid("A111111") + `')`,
		`INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at)
			VALUES ($1, $2, 1, 'dev-gcp', $1, '` + app + `', '` + clientID + `', now())`,
		`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid) VALUES ($1, $2, 1, 'team', 'v1:b', 'A555555', '` + testOid("A555555") + `')`,
		`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid) VALUES ($1, $2, 1, 'operator', 'v1:b', 'O777777', '` + testOid("O777777") + `')`,
		`UPDATE workload_binding_resources SET published_generation = 1 WHERE namespace = $1 AND name = $2`,
		`UPDATE workload_binding_workloads SET live = true WHERE namespace = $1 AND name = $2`,
	} {
		if _, err := db.pool.Exec(ctx, q, ns, name); err != nil {
			t.Fatal(err)
		}
	}
}

func jobJSON(ns, name, extra string) string {
	return `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"AgentJob","metadata":{"name":"` + name + `","namespace":"` + ns + `"},"spec":{"type":"kodeprototype","params":{"repo":"navikt/eksempel"}` + extra + `}}`
}

const studioRef = `,"agentProfile":{"namespace":"team-a","name":"studio"}`

func TestRealPostgresAgentJobRechecksGrantAfterRevocation(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	ctx := t.Context()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// This lock is taken after the first grant check and before the recheck.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE agent_profile_grants SET revoked_at = now()
		WHERE namespace = 'team-a' AND name = 'studio' AND generation = 1 AND server = 'copilot/dolly'`); err != nil {
		t.Fatal(err)
	}
	base := nsBase + "team-a/agentjobs"
	done := make(chan struct{})
	var code int
	var body string
	go func() {
		defer close(done)
		code, body = e.do("POST", base, person("A111111"), jobJSON("team-a", "racer", studioRef))
	}()
	defer func() {
		_ = tx.Rollback(ctx)
		<-done
	}()
	if waitForBlockedBackend(t, e.db, tx.Conn().PgConn().PID(), done) == 0 {
		t.Fatalf("create completed before revocation committed: HTTP %d", code)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, `"reason":"Invalid"`) {
		t.Fatalf("create after grant revocation: got HTTP %d, want 422 Invalid", code)
	}
	var jobs int
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM runtime_jobs`).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("denied create wrote %d jobs", jobs)
	}
}

func decodeJob(t *testing.T, body string) AgentJob {
	t.Helper()
	var j AgentJob
	if err := json.Unmarshal([]byte(body), &j); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return j
}

func TestRealPostgresAgentJobPerson(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	liveProfile(t, e.db, "team-b", "other", "66666666-6666-4666-8666-666666666666", "Read")
	base := nsBase + "team-a/agentjobs"
	body := jobJSON("team-a", "first", studioRef)

	e.want(404, "POST", base, person("B444444"), body)
	e.want(404, "GET", base, person("B444444"), "")
	e.want(400, "POST", base, person("A111111"), strings.Replace(body, `"type"`, `"bogus":1,"type"`, 1))
	e.wantReason(422, ReasonInvalid, "POST", base, person("A111111"), jobJSON("team-a", "job-7", studioRef))
	e.wantReason(422, ReasonInvalid, "POST", base, person("A111111"), jobJSON("team-a", "first", ""))
	e.wantReason(422, ReasonInvalid, "POST", base, person("A111111"), jobJSON("team-a", "first", `,"agentProfile":{"namespace":"team-b","name":"other"}`))
	e.wantReason(422, ReasonInvalid, "POST", base, person("A111111"), jobJSON("team-a", "first", `,"agentProfile":{"namespace":"team-a","name":"nope"}`))
	e.wantReason(422, ReasonInvalid, "POST", base, person("A111111"), jobJSON("team-a", "first", studioRef+`,"maxAttempts":11`))

	j := decodeJob(t, e.want(201, "POST", base, person("A111111"), body))
	if j.Spec.MaxAttempts != 3 || j.Spec.OnExpiry != "Requeue" || !createdByTeam(j, adminID) || j.Status.Orderer != nil ||
		j.Status.AgentProfile == nil || j.Status.AgentProfile.Generation != 1 || condOfV1(j.Status.Conditions, "Running").Reason != "Queued" {
		t.Fatalf("created: %+v", j)
	}
	// Defaults written out give the same job; another spec is 409.
	e.want(200, "POST", base, person("A222222"), jobJSON("team-a", "first", studioRef+`,"maxAttempts":3,"onExpiry":"Requeue"`))
	e.wantReason(409, ReasonAlreadyExists, "POST", base, person("A111111"), jobJSON("team-a", "first", studioRef+`,"maxAttempts":2`))

	// The name check comes before the kill switch.
	if _, err := e.db.pool.Exec(context.Background(), `INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('team:team-a', 'x', 'A111111')`); err != nil {
		t.Fatal(err)
	}
	e.want(200, "POST", base, person("A111111"), body)
	e.want(503, "POST", base, person("A111111"), jobJSON("team-a", "second", studioRef))
	if _, err := e.db.pool.Exec(context.Background(), `DELETE FROM runtime_kill_switches`); err != nil {
		t.Fatal(err)
	}

	got := decodeJob(t, e.want(200, "GET", base+"/first", person("A222222"), ""))
	if got.Metadata.ResourceVersion != j.Metadata.ResourceVersion {
		t.Fatalf("get: %+v", got)
	}
	if list := e.want(200, "GET", base, person("A111111"), ""); !strings.Contains(list, `"first"`) {
		t.Fatalf("list: %s", list)
	}
	e.want(400, "POST", base+"/first/termination", person("A111111"), `{"mode":"Stop"}`)
	e.want(404, "POST", base+"/nope/termination", person("A111111"), `{"mode":"Cancel"}`)
	done := decodeJob(t, e.want(200, "POST", base+"/first/termination", person("A111111"), `{"mode":"Cancel","reason":"test"}`))
	if condOfV1(done.Status.Conditions, "Failed").Status != "True" || done.Status.CompletionTime == nil || done.Metadata.ResourceVersion == j.Metadata.ResourceVersion {
		t.Fatalf("cancelled: %+v", done)
	}
	if c := condOfV1(done.Status.Conditions, "Failed"); c.Reason != "Cancelled" || c.Message != "test" {
		t.Errorf("cancelled condition: %+v", c)
	}
	if by := done.Status.StoppedBy; by == nil || by.Kind != "User" || by.Team != "team-a" || by.Name != "" {
		t.Errorf("stoppedBy: %+v", by)
	}
	noIdentInActor(t, done.Status.StoppedBy)
	e.wantReason(409, ReasonJobNotActive, "POST", base+"/first/termination", person("A111111"), `{"mode":"Kill"}`)
	// Both job actions keep the oid next to the NAVident (#2763).
	var missing int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE action IN ('job_created', 'job_cancel') AND (actor_oid IS NULL OR actor_kind IS NULL)`).Scan(&missing); err != nil || missing != 0 {
		t.Fatalf("job audit rows without oid: %d, %v", missing, err)
	}
	e.noOidLeak()
}

// The person behind a my-copilot job is recorded from the token, the team
// still sees and stops it, and the stopper is audited (#3646).
func TestRealPostgresAgentJobOwnerPerPerson(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	base := nsBase + "team-a/agentjobs"
	// A status.createdBy in the body is ignored: the person comes from the token.
	forged := strings.Replace(jobJSON("team-a", "own", studioRef), `"spec"`, `"status":{"createdBy":{"name":"A222222","clientID":"forged"}},"spec"`, 1)
	if j := decodeJob(t, e.want(201, "POST", base, person("A111111"), forged)); !createdByTeam(j, adminID) {
		t.Fatalf("createdBy from the body: %+v", j.Status.CreatedBy)
	}
	var team, azp, oid string
	if err := e.db.pool.QueryRow(ctx, `SELECT team, COALESCE(created_by_client_id, ''), COALESCE(created_by_oid::text, '') FROM runtime_jobs WHERE name = 'own'`).Scan(&team, &azp, &oid); err != nil {
		t.Fatal(err)
	}
	if team != "team-a" || azp != adminID || oid != testOid("A111111") {
		t.Fatalf("owner (team, azp, oid) = (%q, %q, %q)", team, azp, oid)
	}
	// A colleague sees and stops it; the audit names the colleague.
	if got := decodeJob(t, e.want(200, "GET", base+"/own", person("A222222"), "")); !createdByTeam(got, adminID) {
		t.Fatalf("colleague sees: %+v", got.Status.CreatedBy)
	}
	e.want(200, "POST", base+"/own/termination", person("A222222"), `{"mode":"Cancel","reason":"gått hjem"}`)
	var stopper string
	var created int
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action = 'job_created' AND actor = 'A111111' AND actor_oid::text = $2 AND actor_client_id = $1`, adminID, testOid("A111111")).Scan(&created); err != nil || created != 1 {
		t.Fatalf("create audit with azp: %d, %v", created, err)
	}
	if err := e.db.pool.QueryRow(ctx, `SELECT actor FROM audit_events WHERE action = 'job_cancel' AND actor_oid::text = $2 AND actor_client_id = $1`, adminID, testOid("A222222")).Scan(&stopper); err != nil || stopper != "A222222" {
		t.Fatalf("stopper audit: %q, %v", stopper, err)
	}
	// An old job with no recorded person has no createdBy and the team stops it.
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO runtime_jobs (team, kind, params, created_by, name) VALUES ('team-a', 'kodeprototype', '{}', 'A333333', 'old')`); err != nil {
		t.Fatal(err)
	}
	if got := decodeJob(t, e.want(200, "GET", base+"/old", person("A222222"), "")); got.Status.CreatedBy != nil {
		t.Fatalf("old job createdBy: %+v", got.Status.CreatedBy)
	}
	e.want(200, "POST", base+"/old/termination", person("A222222"), `{"mode":"Kill"}`)
	// A row backfilled with an oid but no actor kind (009) still has none.
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO runtime_jobs (team, kind, params, created_by, created_by_oid, name) VALUES ('team-a', 'kodeprototype', '{}', 'A333333', $1::uuid, 'backfilled')`, testOid("A333333")); err != nil {
		t.Fatal(err)
	}
	if got := decodeJob(t, e.want(200, "GET", base+"/backfilled", person("A222222"), "")); got.Status.CreatedBy != nil {
		t.Fatalf("backfilled job createdBy: %+v", got.Status.CreatedBy)
	}
	e.noOidLeak()
}

func TestRealPostgresAgentJobWriteProfile(t *testing.T) {
	for _, risk := range []string{"Write", "Propose"} {
		t.Run(risk, func(t *testing.T) {
			e := newApisEnv(t)
			liveProfile(t, e.db, "team-a", "studio", appClientID, risk)
			base := nsBase + "team-a/agentjobs"
			e.wantReason(422, ReasonInvalid, "POST", base, person("A111111"), jobJSON("team-a", "w", studioRef+`,"maxAttempts":2`))
			if j := decodeJob(t, e.want(201, "POST", base, person("A111111"), jobJSON("team-a", "w", studioRef))); j.Spec.MaxAttempts != 1 {
				t.Fatalf("%s profile defaults to %d attempts, want 1", risk, j.Spec.MaxAttempts)
			}
			e.want(200, "POST", base, person("A111111"), jobJSON("team-a", "w", studioRef+`,"maxAttempts":1`))
		})
	}
}

func TestRealPostgresAgentJobDelegated(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/agentjobs"
	// No published profile for the app: 401, also before it is published.
	e.wantReason(401, ReasonUnknownClient, "POST", base, delegated("A333333"), jobJSON("team-a", "first", ""))
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	// Delegated tokens reach only agentjobs.
	e.want(401, "GET", nsBase+"team-a/mcpservers", delegated("A333333"), "")
	e.want(401, "GET", apisPrefix+"/whoami", delegated("A333333"), "")
	// The app's profile is in team-a, not team-b.
	e.want(404, "GET", nsBase+"team-b/agentjobs", delegated("A333333"), "")
	e.wantReason(422, ReasonInvalid, "POST", base, delegated("A333333"), jobJSON("team-a", "first", `,"agentProfile":{"namespace":"team-a","name":"other"}`))

	// A person outside the profile's team may not order through the app (F148).
	e.wantReason(403, ReasonNotTeamMember, "POST", base, delegated("B444444"), jobJSON("team-a", "first", ""))
	// A member of the team orders through the app.
	j := decodeJob(t, e.want(201, "POST", base, delegated("A333333"), jobJSON("team-a", "first", "")))
	if j.Status.Orderer == nil || j.Status.Orderer.ClientID != appClientID || j.Status.Orderer.Kind != "Application" || j.Status.Orderer.Team != "team-a" || !createdByTeam(j, appClientID) || j.Spec.AgentProfile == nil {
		t.Fatalf("delegated: %+v", j.Status)
	}
	e.want(200, "POST", base, delegated("A333333"), jobJSON("team-a", "first", studioRef))
	// Same name from another orderer is another job, and neither sees the other's.
	e.want(201, "POST", base, person("A111111"), jobJSON("team-a", "first", studioRef+`,"maxAttempts":2`))
	e.want(201, "POST", base, delegated("A222222"), jobJSON("team-a", "first", ""))
	if got := decodeJob(t, e.want(200, "GET", base+"/first", person("A111111"), "")); got.Status.Orderer != nil || got.Spec.MaxAttempts != 2 {
		t.Fatalf("person sees a delegated job: %+v", got)
	}
	e.want(404, "GET", base+"/second", delegated("A333333"), "")
	if list := e.want(200, "GET", base, delegated("A333333"), ""); strings.Count(list, `"first"`) != 1 || strings.Contains(list, "A222222") {
		t.Fatalf("list: %s", list)
	}
	e.want(200, "POST", base+"/first/termination", delegated("A222222"), `{"mode":"Kill"}`)
	if got := decodeJob(t, e.want(200, "GET", base+"/first", delegated("A333333"), "")); condOfV1(got.Status.Conditions, "Running").Reason != "Queued" {
		t.Fatalf("another person's kill reached this job: %+v", got.Status)
	}
	// Revoking the workload binding shuts the app out.
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE workload_binding_resources SET revoked = true`); err != nil {
		t.Fatal(err)
	}
	e.want(401, "GET", base, delegated("A333333"), "")
	e.noOidLeak()
}

func TestRuntimeContractOrderer(t *testing.T) {
	const otherApp = "66666666-6666-4666-8666-666666666666"
	for name, other := range map[string]string{
		"wrong_app":     "user:" + otherApp + ":A333333",
		"wrong_subject": delegated("A222222"),
	} {
		t.Run(name, func(t *testing.T) {
			e := newApisEnv(t)
			liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
			liveProfile(t, e.db, "team-a", "other", "", "Read")
			liveBinding(t, e.db, "team-a", "other", "other", "other-api", otherApp)
			e.apps.set("dev-gcp:team-a:other-api", otherApp, nil)
			base := nsBase + "team-a/agentjobs"
			owner := delegated("A333333")
			e.want(201, "POST", base, owner, jobJSON("team-a", "first", ""))
			e.want(200, "GET", base+"/first", owner, "")
			e.want(200, "GET", base, other, "")
			e.wantReason(404, ReasonNotFound, "GET", base+"/first", other, "")
		})
	}
}

// Rows an image from before 007 inserts show up for persons as job-<id>.
// Migration of a pre-007 row is covered in internal/store.
func TestRealPostgresMigration007OldImage(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	oldInsert := `INSERT INTO runtime_jobs (team, kind, params, on_expiry, max_attempts, created_by) VALUES ('team-a', 'k', '{}', 'requeue', 3, 'A111111')`
	for range 2 {
		if _, err := e.db.pool.Exec(ctx, oldInsert); err != nil {
			t.Fatalf("old-image insert after 007: %v", err)
		}
	}
	if _, err := createTestJob(ctx, e.db, "A111111", "team-a", CreateJobRequest{Kind: "k", Params: json.RawMessage("{}"), OnExpiry: "requeue", MaxAttempts: 3}); err != nil {
		t.Fatal(err)
	}
	j := decodeJob(t, e.want(200, "GET", nsBase+"team-a/agentjobs/job-1", person("A111111"), ""))
	if j.Spec.Type != "k" || j.Spec.OnExpiry != "Requeue" || j.Status.CreatedBy != nil {
		t.Fatalf("old row: %+v", j)
	}
	if list := e.want(200, "GET", nsBase+"team-a/agentjobs", person("A111111"), ""); strings.Count(list, `"name":"job-`) != 3 {
		t.Fatalf("list: %s", list)
	}
}

// An expired profile takes neither its app's order nor a person's.
func TestRealPostgresAgentJobExpiredProfile(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_generations SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	base := nsBase + "team-a/agentjobs"
	e.wantReason(403, ReasonBindingNotReady, "POST", base, delegated("A333333"), jobJSON("team-a", "first", ""))
	e.wantReason(422, ReasonInvalid, "POST", base, person("A111111"), jobJSON("team-a", "first", studioRef))
}

// Threat 13: the Nais app is recreated with a new client id. The token
// still carries the approved one, but the lookup on every order decides
// (00 del 9 S6), and nothing is written.
func TestOrder_ClientIDChanged_403UnknownClient(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.apps.set("dev-gcp:team-a:studio-api", "66666666-6666-4666-8666-666666666666", nil)
	e.wantReason(403, ReasonUnknownClient, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "first", ""))
	var jobs, audits int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM runtime_jobs), (SELECT count(*) FROM audit_events WHERE action = 'job_created')`).Scan(&jobs, &audits); err != nil || jobs+audits != 0 {
		t.Fatalf("mismatched client wrote %d jobs, %d audit rows: %v", jobs, audits, err)
	}
	// Taken out of accessPolicy.inbound: 403 AppNotPreAuthorized on the next order.
	e.apps.set("dev-gcp:team-a:studio-api", "", nil)
	e.wantReason(403, ReasonAppNotPreAuthorized, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "first", ""))
}

// createJobV1 refuses a caller without oid or azp even if the auth layer let
// one through: the person is never recorded half.
func TestRealPostgresAgentJobRequiresOidAndAzp(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	for _, c := range []caller{
		{Ident: "A111111", Oid: testOid("A111111"), Teams: []string{"team-a"}},
		{Ident: "A111111", Azp: adminID, Teams: []string{"team-a"}},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(jobJSON("team-a", "half", studioRef)))
		r.SetPathValue("namespace", "team-a")
		if err := e.srv.createJobV1(httptest.NewRecorder(), r, c, e.db); !hasReason(err, ReasonOrdererUnknown) {
			t.Fatalf("caller %+v: %v", c, err)
		}
	}
	var jobs int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM runtime_jobs`).Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("%d jobs without a whole person: %v", jobs, err)
	}
}

// The status reads expiry by DB time, as enforcement does (#3077).
func TestRealPostgresProfileStatusExpiredByDBTime(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	ready := func() Condition {
		return condOfV1(decodeProfile(t, e.want(200, "GET", nsBase+"team-a/agentprofiles/studio", person("A111111"), "")).Status.Conditions, "Ready")
	}
	if c := ready(); c.Reason == "ApprovalExpired" {
		t.Fatalf("live profile shows %+v", c)
	}
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_generations SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if c := ready(); c.Reason != "ApprovalExpired" {
		t.Errorf("expired profile shows %+v, want ApprovalExpired", c)
	}
	// A DB clock a day ahead of the pod: only the DB-time path calls an hour-away expiry ApprovalExpired.
	ctx := context.Background()
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET expires_at = now() + interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	row, err := scanProfileRow(e.db.pool.QueryRow(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r WHERE r.name = 'studio'`))
	if err != nil {
		t.Fatal(err)
	}
	row.Now = row.Now.Add(24 * time.Hour)
	obj, err := e.db.buildProfile(ctx, row)
	if err != nil {
		t.Fatal(err)
	}
	if c := condOfV1(obj.Status.Conditions, "Ready"); c.Reason != "ApprovalExpired" {
		t.Errorf("status ignores the DB clock: %+v, want ApprovalExpired", c)
	}
}

// A revoked grant, revoked/unpublished MCP server, or server version revoked
// after the grant blocks job creation (person and delegated app) while reads
// and termination of existing jobs keep working (#3115).
func TestRealPostgresCreateJobBlockedByRevokedGrantOrServer(t *testing.T) {
	cases := []struct {
		name    string
		breakFn func(t *testing.T, db *DB)
	}{
		{
			name: "grant revoked",
			breakFn: func(t *testing.T, db *DB) {
				if _, err := db.pool.Exec(context.Background(), `UPDATE agent_profile_grants SET revoked_at = clock_timestamp() WHERE server = 'copilot/dolly'`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "server revoked",
			breakFn: func(t *testing.T, db *DB) {
				if _, err := db.pool.Exec(context.Background(), `UPDATE servers SET status = 'revoked' WHERE namespace = 'copilot' AND name = 'dolly'`); err != nil {
					t.Fatal(err)
				}
				if _, err := db.pool.Exec(context.Background(), `UPDATE server_versions SET revoked_at = clock_timestamp() WHERE namespace = 'copilot' AND name = 'dolly' AND version = 1`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "server unpublished draft",
			breakFn: func(t *testing.T, db *DB) {
				if _, err := db.pool.Exec(context.Background(), `UPDATE servers SET status = 'draft', published_version = NULL WHERE namespace = 'copilot' AND name = 'dolly'`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "server revoked after grant then republished",
			breakFn: func(t *testing.T, db *DB) {
				ctx := context.Background()
				if _, err := db.pool.Exec(ctx, `UPDATE server_versions SET revoked_at = clock_timestamp() WHERE namespace = 'copilot' AND name = 'dolly' AND version = 1`); err != nil {
					t.Fatal(err)
				}
				if _, err := db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, route_path, target, upstream_url, enabled, tools, submitted_by, published_at, approved_via)
					VALUES ('copilot', 'dolly', 2, '/mcp/copilot/dolly', 'http://dolly', 'http://dolly', true, ARRAY['hent'], 'seed', now(), 'seed')`); err != nil {
					t.Fatal(err)
				}
				if _, err := db.pool.Exec(ctx, `UPDATE servers SET status = 'published', published_version = 2 WHERE namespace = 'copilot' AND name = 'dolly'`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "published server version blocked",
			breakFn: func(t *testing.T, db *DB) {
				if _, err := db.pool.Exec(context.Background(), `UPDATE server_versions SET blocked = true WHERE namespace = 'copilot' AND name = 'dolly' AND version = 1`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "published server version has no route",
			breakFn: func(t *testing.T, db *DB) {
				if _, err := db.pool.Exec(context.Background(), `UPDATE server_versions SET registry = '{"name":"no.nav.copilot/dolly"}'::jsonb, route_path = NULL, target = NULL, upstream_url = NULL, tools = NULL WHERE namespace = 'copilot' AND name = 'dolly' AND version = 1`); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newApisEnv(t)
			liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
			base := nsBase + "team-a/agentjobs"

			// Create one job per orderer while live.
			e.want(201, "POST", base, person("A111111"), jobJSON("team-a", "person-job", studioRef))
			e.want(201, "POST", base, delegated("A333333"), jobJSON("team-a", "app-job", ""))

			tc.breakFn(t, e.db)

			// New job creation is blocked for both person and delegated app.
			e.wantReason(422, ReasonInvalid, "POST", base, person("A111111"), jobJSON("team-a", "person-new", studioRef))
			e.wantReason(403, ReasonBindingNotReady, "POST", base, delegated("A333333"), jobJSON("team-a", "app-new", ""))

			// Reading and terminating existing jobs still work for both.
			e.want(200, "GET", base, person("A111111"), "")
			e.want(200, "GET", base+"/person-job", person("A111111"), "")
			e.want(200, "POST", base+"/person-job/termination", person("A111111"), `{"mode":"Cancel","reason":"stop"}`)

			e.want(200, "GET", base, delegated("A333333"), "")
			e.want(200, "GET", base+"/app-job", delegated("A333333"), "")
			e.want(200, "POST", base+"/app-job/termination", delegated("A333333"), `{"mode":"Cancel","reason":"stop"}`)
		})
	}
}

// A server version revoked strictly before the grant does not block jobs
// once a newer version is published (#3115).
func TestRealPostgresCreateJobAllowsPriorServerRevoke(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	ctx := context.Background()
	if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET revoked_at = now() - interval '1 hour' WHERE namespace = 'copilot' AND name = 'dolly' AND version = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, route_path, target, upstream_url, enabled, tools, submitted_by, published_at, approved_via)
		VALUES ('copilot', 'dolly', 2, '/mcp/copilot/dolly', 'http://dolly', 'http://dolly', true, ARRAY['hent'], 'seed', now(), 'seed')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE servers SET status = 'published', published_version = 2 WHERE namespace = 'copilot' AND name = 'dolly'`); err != nil {
		t.Fatal(err)
	}
	base := nsBase + "team-a/agentjobs"
	e.want(201, "POST", base, person("A111111"), jobJSON("team-a", "ok-person", studioRef))
	e.want(201, "POST", base, delegated("A333333"), jobJSON("team-a", "ok-app", ""))
}

// Rows written by older versions (empty/malformed grant_hashes or spec.grants,
// missing agent_profile_grants, mismatched hash) fail closed (#3115).
func TestRealPostgresCreateJobFailsClosedOnMalformedRows(t *testing.T) {
	cases := []struct {
		name string
		sql  string
	}{
		{"empty grant_hashes", `UPDATE agent_profile_generations SET grant_hashes = '{}'::jsonb`},
		{"non-object grant_hashes", `UPDATE agent_profile_generations SET grant_hashes = '[]'::jsonb`},
		{"null json grant_hashes", `UPDATE agent_profile_generations SET grant_hashes = 'null'::jsonb`},
		{"empty spec grants", `UPDATE agent_profile_generations SET spec = jsonb_set(spec, '{grants}', '[]'::jsonb)`},
		{"missing spec grants", `UPDATE agent_profile_generations SET spec = spec - 'grants'`},
		{"spec grant missing from grant_hashes", `UPDATE agent_profile_generations SET spec = jsonb_set(spec, '{grants}', spec->'grants' || '[{"serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"copilot","name":"other"},"allowedTools":["x"],"maxRisk":"Read"}]'::jsonb)`},
		{"missing agent_profile_grants row", `DELETE FROM agent_profile_grants`},
		{"mismatched grant content_hash", `UPDATE agent_profile_grants SET content_hash = 'v1:other'`},
		{"empty grant_hashes value", `UPDATE agent_profile_generations SET grant_hashes = '{"copilot/dolly":""}'::jsonb`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newApisEnv(t)
			liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
			if _, err := e.db.pool.Exec(context.Background(), tc.sql); err != nil {
				t.Fatal(err)
			}
			base := nsBase + "team-a/agentjobs"
			e.wantReason(422, ReasonInvalid, "POST", base, person("A111111"), jobJSON("team-a", "p", studioRef))
			e.wantReason(403, ReasonBindingNotReady, "POST", base, delegated("A333333"), jobJSON("team-a", "a", ""))
		})
	}
}

// Each stored state shows exactly one true condition from the design's set (#3581).
func TestRealPostgresAgentJobConditions(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	base := nsBase + "team-a/agentjobs"
	e.want(201, "POST", base, person("A111111"), jobJSON("team-a", "first", studioRef))
	for _, c := range []struct{ state, want, reason string }{
		{"queued", "Queued", "Queued"},
		{"leased", "Running", "Leased"},
		{"succeeded", "Succeeded", "Succeeded"},
		{"failed", "Failed", "Failed"},
		{"cancelled", "Failed", "Cancelled"},
		{"killed", "Killed", "Killed"},
	} {
		if _, err := e.db.pool.Exec(t.Context(), `UPDATE runtime_jobs SET state = $1`, c.state); err != nil {
			t.Fatal(err)
		}
		j := decodeJob(t, e.want(200, "GET", base+"/first", person("A111111"), ""))
		var trues []string
		for _, cd := range j.Status.Conditions {
			if cd.Status == "True" {
				trues = append(trues, cd.Type)
			}
		}
		if len(j.Status.Conditions) != 5 || len(trues) != 1 || trues[0] != c.want || condOfV1(j.Status.Conditions, c.want).Reason != c.reason {
			t.Fatalf("%s: true %v, conditions %+v", c.state, trues, j.Status.Conditions)
		}
	}
}

// Revoking a profile stops new jobs at once; profiles cannot be deleted (#3581).
func TestRealPostgresAgentJobStopsAfterProfileRevocation(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	base := nsBase + "team-a/agentjobs"
	e.want(201, "POST", base, person("A111111"), jobJSON("team-a", "first", studioRef))
	e.want(200, "POST", nsBase+"team-a/agentprofiles/studio/revocation", person("A111111"), `{"reason":"test"}`)
	e.wantReason(422, ReasonInvalid, "POST", base, person("A111111"), jobJSON("team-a", "second", studioRef))
	e.want(405, "DELETE", nsBase+"team-a/agentprofiles/studio", person("A111111"), "")
}

// F148: a delegated order needs the person's teams; a failed lookup is 503, never an order.
func TestRealPostgresAgentJobDelegatedTeamLookupFailsClosed(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	h := e.srv.routes(testAuthz(t), adminID, failingTeams{}, nil)
	if rec := do(t, h, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "first", "")); rec.Code != 503 {
		t.Fatalf("team lookup down: want 503, got %d %s", rec.Code, rec.Body)
	}
}

// W3 (#3760): the team in /fleet sees and stops jobs ordered through its app.
func TestRealPostgresTeamSeesAndStopsAppJobs(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/agentjobs"
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.want(201, "POST", base, delegated("A333333"), jobJSON("team-a", "app", ""))
	if list := e.want(200, "GET", base, person("A222222"), ""); !strings.Contains(list, `"app"`) {
		t.Fatalf("team list misses the app's job: %s", list)
	}
	e.want(200, "GET", base+"/app", person("A222222"), "")
	e.want(200, "POST", base+"/app/termination", person("A222222"), `{"mode":"Kill","reason":"gått hjem"}`)
	// Two app jobs with one name and none of the person's own: 409, never a guess; job-<id> names one.
	e.want(201, "POST", base, delegated("A111111"), jobJSON("team-a", "app", ""))
	e.wantReason(409, ReasonJobNameAmbiguous, "POST", base+"/app/termination", person("A222222"), `{"mode":"Kill"}`)
	// metadata.uid from the list names each one, for the team and for the app's own orderer.
	var list struct{ Items []AgentJob }
	if err := json.Unmarshal([]byte(e.want(200, "GET", base, person("A222222"), "")), &list); err != nil {
		t.Fatal(err)
	}
	for _, j := range list.Items {
		if j.Metadata.UID == "" {
			t.Fatalf("job without metadata.uid: %+v", j.Metadata)
		}
		if j.Status.StoppedBy == nil {
			e.want(200, "GET", base+"/"+j.Metadata.UID, delegated("A111111"), "")
			e.want(200, "POST", base+"/"+j.Metadata.UID+"/termination", person("A222222"), `{"mode":"Kill"}`)
		}
	}
	// The person's own job wins over the app's.
	e.want(201, "POST", base, person("A222222"), jobJSON("team-a", "app", studioRef+`,"maxAttempts":2`))
	if got := decodeJob(t, e.want(200, "GET", base+"/app", person("A222222"), "")); got.Status.Orderer != nil {
		t.Fatalf("an app job won over the person's own: %+v", got.Status)
	}
}

// W3 (#3760, F148): a member removed from the team no longer lists, reads or stops jobs through the app.
func TestRealPostgresRemovedMemberLosesAppJobs(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/agentjobs"
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.want(201, "POST", base, delegated("A333333"), jobJSON("team-a", "mine", ""))
	members := apisTeams["team-a"]
	apisTeams["team-a"] = slices.DeleteFunc(slices.Clone(members), func(m string) bool { return m == "A333333" })
	t.Cleanup(func() { apisTeams["team-a"] = members })
	e.wantReason(403, ReasonNotTeamMember, "GET", base, delegated("A333333"), "")
	e.wantReason(403, ReasonNotTeamMember, "GET", base+"/mine", delegated("A333333"), "")
	e.wantReason(403, ReasonNotTeamMember, "POST", base+"/mine/termination", delegated("A333333"), `{"mode":"Kill"}`)
}

// createdByTeam: the creator is a User in team-a with the given azp, and no Actor field holds an ident or oid (#3717).
func createdByTeam(j AgentJob, azp string) bool {
	a := j.Status.CreatedBy
	if a == nil || a.Kind != "User" || a.Team != "team-a" || a.ClientID != azp {
		return false
	}
	b, _ := json.Marshal(a)
	return !identLike.Match(b)
}
