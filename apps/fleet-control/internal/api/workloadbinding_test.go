package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The threat list in the WorkloadBinding design (#3756, part 8): one test
// per threat, each red when its guard is reverted.

const wbBase = nsBase + "aksel-studio/workloadbindings"

func wbJSON(name, rv, profile string, workloads ...string) string {
	ws := []map[string]any{}
	for _, w := range workloads {
		p := strings.Split(w, ":")
		ws = append(ws, map[string]any{"cluster": p[0], "namespace": p[1], "app": p[2]})
	}
	meta := map[string]any{"name": name, "namespace": "aksel-studio"}
	if rv != "" {
		meta["resourceVersion"] = rv
	}
	raw, _ := json.Marshal(map[string]any{"apiVersion": apiGroupVersion, "kind": "WorkloadBinding", "metadata": meta,
		"spec": map[string]any{"profileRef": map[string]any{"name": profile}, "workloads": ws}})
	return string(raw)
}

func decodeWB(t *testing.T, body string) WorkloadBindingV1 {
	t.Helper()
	var b WorkloadBindingV1
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return b
}

// newBindingEnv has a live profile aksel-studio/assistant to bind to.
func newWBEnv(t *testing.T) *apisEnv {
	t.Helper()
	e := newApisEnv(t)
	liveProfile(t, e.db, "aksel-studio", "assistant", "", "Read")
	liveProfile(t, e.db, "aksel-studio", "other", "", "Read")
	e.apps.set("dev-gcp:aksel-studio:twin-api", "88888888-8888-4888-8888-888888888888", nil)
	return e
}

const studioWL = "dev-gcp:aksel-studio:studio-api"

// submitBinding POSTs or PUTs as A111111 and returns the binding.
func (e *apisEnv) submitBinding(code int, name, rv, profile string, workloads ...string) WorkloadBindingV1 {
	e.t.Helper()
	method, path := "POST", wbBase
	if rv != "" {
		method, path = "PUT", wbBase+"/"+name
	}
	return decodeWB(e.t, e.want(code, method, path, person("A111111"), wbJSON(name, rv, profile, workloads...)))
}

// publishBinding submits a new binding and approves it as the team (A555555) and the operator group.
func (e *apisEnv) publishBinding(name string, workloads ...string) WorkloadBindingV1 {
	e.t.Helper()
	b := e.submitBinding(201, name, "", "assistant", workloads...)
	e.want(200, "POST", wbBase+"/"+name+"/approval", person("A555555"), teamBody(b.Status.Pending.Generation, b.Status.Pending.ContentHash))
	b = decodeWB(e.t, e.want(200, "POST", wbBase+"/"+name+"/operatorapproval", appOpTok, teamBody(b.Status.Pending.Generation, b.Status.Pending.ContentHash)))
	if b.Status.PublishedGeneration == 0 {
		e.t.Fatalf("binding %s not published: %+v", name, b.Status)
	}
	return b
}

// Threat 1: a team binds another team's app.
func TestWB_WorkloadOtherNamespace_422(t *testing.T) {
	e := newWBEnv(t)
	e.wantReason(422, ReasonInvalid, "POST", wbBase, person("A111111"), wbJSON("b", "", "assistant", "dev-gcp:team-a:studio-api"))
	e.wantReason(422, ReasonInvalid, "POST", wbBase, person("A111111"), wbJSON("b", "", "assistant", studioWL, "dev-gcp:team-a:studio-api"))
}

// Threat 2: profileRef to another namespace.
func TestWB_CrossNamespaceProfileRef_422(t *testing.T) {
	e := newWBEnv(t)
	body := strings.Replace(wbJSON("b", "", "assistant", studioWL), `"profileRef":{"name":"assistant"}`, `"profileRef":{"name":"assistant","namespace":"team-a"}`, 1)
	e.wantReason(422, ReasonInvalid, "POST", wbBase, person("A111111"), body)
}

// Threat 3: the same workload in two live bindings.
func TestWB_DuplicateWorkloadKey_409(t *testing.T) {
	e := newWBEnv(t)
	e.publishBinding("first", studioWL)
	e.wantReason(409, ReasonWorkloadInUse, "POST", wbBase, person("A111111"), wbJSON("second", "", "assistant", studioWL))
}

// Threat 3, race: two first bindings for one workload, both approved; one publishes.
func TestWB_ParallelFirstBinding_OneWins(t *testing.T) {
	e := newWBEnv(t)
	a := e.submitBinding(201, "a", "", "assistant", studioWL)
	b := e.submitBinding(201, "b", "", "assistant", studioWL)
	codes := approveRace(e, map[string]*Pending[WorkloadBindingSpec]{"a": a.Status.Pending, "b": b.Status.Pending})
	if codes[200] != 1 || codes[409] != 1 {
		t.Fatalf("want one publish and one 409: %v", codes)
	}
	var live int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM workload_binding_workloads WHERE live`).Scan(&live); err != nil || live != 1 {
		t.Fatalf("live rows: %d %v", live, err)
	}
}

// approveRace gives every pending binding the operator group's approval,
// then the team's approvals at once, so the publishes race.
func approveRace(e *apisEnv, pending map[string]*Pending[WorkloadBindingSpec]) map[int]int {
	for name, p := range pending {
		e.want(200, "POST", wbBase+"/"+name+"/operatorapproval", appOpTok, teamBody(p.Generation, p.ContentHash))
	}
	codes := map[int]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, p := range pending {
		wg.Go(func() {
			code, _ := e.do("POST", wbBase+"/"+name+"/approval", person("A555555"), teamBody(p.Generation, p.ContentHash))
			mu.Lock()
			codes[code]++
			mu.Unlock()
		})
	}
	wg.Wait()
	return codes
}

// Threat 4: widening never publishes without approval; narrowing publishes at once.
func TestWB_Classify_WideningPends(t *testing.T) {
	w := func(app, id string) BoundWorkload {
		return BoundWorkload{WorkloadRef: WorkloadRef{Cluster: "dev-gcp", Namespace: "ns", App: app}, ClientID: id}
	}
	spec := func(profile string) WorkloadBindingSpec {
		return WorkloadBindingSpec{ProfileRef: LocalProfileRef{Name: profile}}
	}
	prev := spec("p")
	old := []BoundWorkload{w("a", "1"), w("b", "2")}
	for _, tc := range []struct {
		name    string
		prev    *WorkloadBindingSpec
		next    WorkloadBindingSpec
		resolve []BoundWorkload
		want    bool
	}{
		{"first", nil, prev, old, true},
		{"same", &prev, prev, old, false},
		{"remove", &prev, prev, old[:1], false},
		{"add", &prev, prev, append(old[:2:2], w("c", "3")), true},
		{"mixed add and remove", &prev, prev, []BoundWorkload{w("a", "1"), w("c", "3")}, true},
		{"new client id", &prev, prev, []BoundWorkload{w("a", "9")}, true},
		{"other profile", &prev, spec("q"), old, true},
	} {
		if got := widens(tc.prev, old, tc.next, tc.resolve); got != tc.want {
			t.Errorf("%s: widens = %v, want %v", tc.name, got, tc.want)
		}
	}

	// End to end: another profile or an added workload pends; removing publishes.
	e := newWBEnv(t)
	e.apps.set("dev-gcp:aksel-studio:other-api", otherClientID, nil)
	b := e.publishBinding("b", studioWL, "dev-gcp:aksel-studio:other-api")
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "other", studioWL, "dev-gcp:aksel-studio:other-api")
	if b.Status.Pending == nil || b.Status.PublishedGeneration != 1 {
		t.Fatalf("another profile published without approval: %+v", b.Status)
	}
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "assistant", studioWL)
	if b.Status.Pending != nil || b.Status.PublishedGeneration != 3 || len(b.Status.Workloads) != 1 {
		t.Fatalf("narrowing must publish at once: %+v", b.Status)
	}
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "assistant", studioWL, "dev-gcp:aksel-studio:other-api")
	if b.Status.Pending == nil || b.Status.PublishedGeneration != 3 {
		t.Fatalf("adding a workload published without approval: %+v", b.Status)
	}
}

// Threat 5: a new workload needs the operator group, not only the team.
func TestWB_NewKey_NeedsOperator(t *testing.T) {
	e := newWBEnv(t)
	b := e.submitBinding(201, "b", "", "assistant", studioWL)
	p := b.Status.Pending
	b = decodeWB(t, e.want(200, "POST", wbBase+"/b/approval", person("A555555"), teamBody(p.Generation, p.ContentHash)))
	if b.Status.PublishedGeneration != 0 || condOfV1(b.Status.Conditions, "PendingApproval").Reason != "AwaitingOperatorApproval" {
		t.Fatalf("a new workload published on the team's approval alone: %+v", b.Status)
	}
	if list := e.want(200, "GET", apisPrefix+"/workloadbindings", appOpTok, ""); !strings.Contains(list, `"name":"b"`) {
		t.Fatalf("operator queue lacks the binding: %s", list)
	}
	b = decodeWB(t, e.want(200, "POST", wbBase+"/b/operatorapproval", appOpTok, teamBody(p.Generation, p.ContentHash)))
	if b.Status.PublishedGeneration != 1 || b.Status.OperatorApprovedBy != nil {
		t.Fatalf("operator approval must publish: %+v", b.Status)
	}
}

// Threat 5: a known workload with a new client id is a new app for the operator group.
func TestWB_NewClientIDKnownKey_NeedsOperator(t *testing.T) {
	e := newWBEnv(t)
	b := e.publishBinding("b", studioWL)
	e.apps.set(studioWL, otherClientID, nil)
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "assistant", studioWL)
	p := b.Status.Pending
	if p == nil || b.Status.PendingWorkloads[0].ClientID != otherClientID {
		t.Fatalf("new client id did not pend: %+v", b.Status)
	}
	b = decodeWB(t, e.want(200, "POST", wbBase+"/b/approval", person("A555555"), teamBody(p.Generation, p.ContentHash)))
	if b.Status.PublishedGeneration != 1 || condOfV1(b.Status.Conditions, "PendingApproval").Reason != "AwaitingOperatorApproval" {
		t.Fatalf("a new client id published without the operator group: %+v", b.Status)
	}
	// Revoke and recreate: the operator group again, even for the same client id.
	e.publishBinding("c", "dev-gcp:aksel-studio:twin-api")
	e.want(200, "POST", wbBase+"/c/revocation", person("A555555"), `{"reason":"test"}`)
	c := decodeWB(t, e.want(200, "GET", wbBase+"/c", person("A555555"), ""))
	c = e.submitBinding(200, "c", c.Metadata.ResourceVersion, "assistant", "dev-gcp:aksel-studio:twin-api")
	e.want(200, "POST", wbBase+"/c/approval", person("A555555"), teamBody(c.Status.Pending.Generation, c.Status.Pending.ContentHash))
	if c = decodeWB(t, e.want(200, "GET", wbBase+"/c", person("A555555"), "")); condOfV1(c.Status.Conditions, "PendingApproval").Reason != "AwaitingOperatorApproval" {
		t.Fatalf("recreate after revoke skipped the operator group: %+v", c.Status)
	}
}

// Threat 5, backstop: a publish by any path without the operator group is refused by the database.
func TestWB_Trigger_BlocksOldReplicaPublish(t *testing.T) {
	e := newWBEnv(t)
	b := e.submitBinding(201, "b", "", "assistant", studioWL)
	p := b.Status.Pending
	e.want(200, "POST", wbBase+"/b/approval", person("A555555"), teamBody(p.Generation, p.ContentHash))
	publish := `UPDATE workload_binding_resources SET published_generation = 1, pending_generation = NULL WHERE name = 'b'`
	if _, err := e.db.pool.Exec(context.Background(), publish); err == nil || !strings.Contains(err.Error(), "without operator approval") {
		t.Fatalf("publish without the operator group: %v", err)
	}
	// An operator row by the submitter, or for other content, does not count.
	for _, ins := range []string{
		`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid) VALUES ('aksel-studio', 'b', 1, 'operator', '` + p.ContentHash + `', 'O777777', '` + testOid("A111111") + `')`,
		`UPDATE workload_binding_approvals SET approved_by = 'A111111', approved_by_oid = '` + testOid("O777777") + `' WHERE role = 'operator'`,
		`UPDATE workload_binding_approvals SET approved_by = 'O777777', content_hash = 'v1:sha256:00' WHERE role = 'operator'`,
	} {
		e.exec(ins)
		if _, err := e.db.pool.Exec(context.Background(), publish); err == nil {
			t.Fatalf("a bad operator row let the database publish after %q", ins)
		}
	}
	// Without the team's approval the database refuses too.
	e.exec(`DELETE FROM workload_binding_approvals`)
	e.exec(`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid) VALUES ('aksel-studio', 'b', 1, 'operator', '` + p.ContentHash + `', 'O777777', '` + testOid("O777777") + `')`)
	if _, err := e.db.pool.Exec(context.Background(), publish); err == nil || !strings.Contains(err.Error(), "no team approval") {
		t.Fatalf("publish without the team: %v", err)
	}
}

// Threat 6: the submitter never approves.
func TestWB_SubmitterCannotApprove(t *testing.T) {
	e := newWBEnv(t)
	p := e.submitBinding(201, "b", "", "assistant", studioWL).Status.Pending
	e.wantReason(403, ReasonSelfApproval, "POST", wbBase+"/b/approval", person("A111111"), teamBody(p.Generation, p.ContentHash))
	e.wantReason(403, ReasonSelfApproval, "POST", wbBase+"/b/approval", person("A555555")+":A555555:"+testOid("A111111"), teamBody(p.Generation, p.ContentHash))
	e.wantReason(403, ReasonSelfApproval, "POST", wbBase+"/b/operatorapproval", claimsTok(map[string]any{"oid": testOid("A111111")}, adminID, "O777777", operatorGroupID), teamBody(p.Generation, p.ContentHash))
	e.wantReason(403, ReasonSelfApproval, "POST", wbBase+"/b/operatorapproval", groupTok(adminID, "A111111", operatorGroupID), teamBody(p.Generation, p.ContentHash))
	// Only the binding's team approves as the team.
	e.want(404, "POST", wbBase+"/b/approval", person("B444444"), teamBody(p.Generation, p.ContentHash))
	e.wantReason(409, ReasonContentHashMismatch, "POST", wbBase+"/b/approval", person("A555555"), teamBody(p.Generation, "v1:sha256:00"))
}

// Threat 6: one person fills one role.
func TestWB_OnePersonOneRole(t *testing.T) {
	e := newWBEnv(t)
	p := e.submitBinding(201, "b", "", "assistant", studioWL).Status.Pending
	e.want(200, "POST", wbBase+"/b/approval", person("A555555"), teamBody(p.Generation, p.ContentHash))
	e.wantReason(403, ReasonSelfApproval, "POST", wbBase+"/b/operatorapproval", groupTok(adminID, "A555555", operatorGroupID), teamBody(p.Generation, p.ContentHash))
	e.wantReason(403, ReasonSelfApproval, "POST", wbBase+"/b/operatorapproval", claimsTok(map[string]any{"oid": testOid("A555555")}, adminID, "O777777", operatorGroupID), teamBody(p.Generation, p.ContentHash))
	if b := decodeWB(t, e.want(200, "GET", wbBase+"/b", person("A555555"), "")); b.Status.PublishedGeneration != 0 {
		t.Fatalf("one person published alone: %+v", b.Status)
	}
}

// Threat 7: the team never writes a client id.
func TestWB_StatusFieldsInBody_400(t *testing.T) {
	e := newWBEnv(t)
	body := wbJSON("b", "", "assistant", studioWL)
	withStatus := strings.TrimSuffix(body, "}") + `,"status":{"workloads":[{"cluster":"dev-gcp","namespace":"aksel-studio","app":"studio-api","clientID":"` + otherClientID + `"}]}}`
	e.wantReason(400, ReasonBadRequest, "POST", wbBase, person("A111111"), withStatus)
	inSpec := strings.Replace(body, `"app":"studio-api"`, `"app":"studio-api","clientID":"`+otherClientID+`"`, 1)
	e.wantReason(400, ReasonBadRequest, "POST", wbBase, person("A111111"), inSpec)
	if b := e.submitBinding(201, "b", "", "assistant", studioWL); b.Status.PendingWorkloads[0].ClientID != seedClientID {
		t.Fatalf("client id not from the lookup: %+v", b.Status.PendingWorkloads)
	}
}

// Threat 8: an app token (M2M) is refused while M2M is not built (#3707).
func TestM2M_AppToken_401(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.want(401, "POST", nsBase+"team-a/agentjobs", appClientID, jobJSON("team-a", "m2m", ""))
}

// Threat 8: a binding revoked between the checks and the insert stops the
// order in its transaction. The M2M path from #3707 reuses this recheck.
func TestM2M_BindingRevokedInTx_Refused(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	orderHook = func() {
		if err := e.db.revokeWB(context.Background(), caller{Ident: "A222222"}, "owner", "team-a", "studio", "test"); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { orderHook = func() {} })
	e.wantReason(403, ReasonBindingNotReady, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "late", ""))
	var jobs int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM runtime_jobs`).Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("%d jobs after revocation: %v", jobs, err)
	}
}

// Threat 9 (F148): a person outside the binding's team cannot order through its app.
func TestOrder_NotTeamMember_403(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.wantReason(403, ReasonNotTeamMember, "POST", nsBase+"team-a/agentjobs", delegated("B444444"), jobJSON("team-a", "x", ""))
	e.want(201, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "x", ""))
}

// Threat 10: what inbound generation (#3703) reads, status.workloads with
// Ready, comes only from a published, unrevoked binding.
func TestInbound_OnlyReadyBindings(t *testing.T) {
	e := newWBEnv(t)
	b := e.submitBinding(201, "b", "", "assistant", studioWL)
	if len(b.Status.Workloads) != 0 || condOfV1(b.Status.Conditions, "Ready").Status != "False" {
		t.Fatalf("pending binding shows workloads: %+v", b.Status)
	}
	b = e.publishBinding("c", "dev-gcp:aksel-studio:twin-api")
	if len(b.Status.Workloads) != 1 || condOfV1(b.Status.Conditions, "Ready").Status != "True" {
		t.Fatalf("published binding: %+v", b.Status)
	}
	b = decodeWB(t, e.want(200, "POST", wbBase+"/c/revocation", person("A555555"), `{"reason":"test"}`))
	if len(b.Status.Workloads) != 0 || condOfV1(b.Status.Conditions, "Ready").Status != "False" || condOfV1(b.Status.Conditions, "Revoked").Status != "True" {
		t.Fatalf("revoked binding shows workloads: %+v", b.Status)
	}
}

func appLease(t *testing.T, change string) (*jobEnv, int) {
	t.Helper()
	e, l, _ := claimedLeaseForLookup(t)
	if change != "" {
		e.exec(change)
	}
	return e, lookupLease(t, e.h, l.JobID, runtimeGatewayID).Code
}

// Threat 11: a revoked binding ends its app's leases.
func TestLease_RevokedBinding_404(t *testing.T) {
	if _, code := appLease(t, `UPDATE workload_binding_resources SET revoked = true`); code != http.StatusNotFound {
		t.Fatalf("lease after revocation: %d", code)
	}
}

// Threat 11: narrowing a workload out of the binding ends its leases.
func TestLease_WorkloadRemoved_404(t *testing.T) {
	if _, code := appLease(t, `UPDATE workload_binding_workloads SET live = false`); code != http.StatusNotFound {
		t.Fatalf("lease after the workload was removed: %d", code)
	}
}

// Threat 11: the client id in the lease answer is the job row's, null for a person's job.
func TestLease_ProfileFromJobRow(t *testing.T) {
	e, code := appLease(t, "")
	if code != http.StatusOK {
		t.Fatalf("app lease: %d", code)
	}
	var id int64
	if err := e.db.pool.QueryRow(context.Background(), `SELECT id FROM runtime_jobs`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var l ActiveLease
	if err := json.Unmarshal(lookupLease(t, e.h, id, runtimeGatewayID).Body.Bytes(), &l); err != nil || l.WorkloadClientID == nil || *l.WorkloadClientID != appClientID {
		t.Fatalf("app lease client: %v %v", l.WorkloadClientID, err)
	}
	e.exec(`UPDATE runtime_jobs SET workload_binding_uid = NULL, workload_binding_generation = NULL, workload_client_id = NULL`)
	r := lookupLease(t, e.h, id, runtimeGatewayID)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"workload_client_id":null`) {
		t.Fatalf("person lease: %d %s", r.Code, r.Body)
	}
}

// Threat 12: a binding whose profile is gone is not Ready, and its app's orders are 403.
func TestWB_ProfileGone_NotReady(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.exec(`UPDATE agent_profile_resources SET revoked = true`)
	b := decodeWB(t, e.want(200, "GET", nsBase+"team-a/workloadbindings/studio", person("A111111"), ""))
	if c := condOfV1(b.Status.Conditions, "Ready"); c.Status != "False" || c.Reason != "AgentProfileNotReady" {
		t.Fatalf("Ready with the profile revoked: %+v", c)
	}
	e.wantReason(403, ReasonBindingNotReady, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "x", ""))
}

// Threat 14: no application token reaches a binding route.
func TestRouteTable_ApplicationDeniedOnBindings(t *testing.T) {
	e := newWBEnv(t)
	for _, rt := range []struct{ method, path string }{
		{"GET", wbBase}, {"POST", wbBase}, {"GET", wbBase + "/b"}, {"PUT", wbBase + "/b"},
		{"POST", wbBase + "/b/approval"}, {"POST", wbBase + "/b/revocation"}, {"GET", wbBase + "/b/history"},
		{"GET", apisPrefix + "/workloadbindings"}, {"GET", wbBase + "/b/operatorapproval"}, {"POST", wbBase + "/b/operatorapproval"},
	} {
		for _, tok := range []string{appClientID, seedClientID, adminID} {
			if code, out := e.do(rt.method, rt.path, tok, "{}"); code != http.StatusUnauthorized {
				t.Errorf("%s %s with an app token: %d %s", rt.method, rt.path, code, out)
			}
		}
	}
}

// Threat 15: two workloads with one client id would make an azp ambiguous.
func TestWB_DuplicateClientID_409(t *testing.T) {
	e := newWBEnv(t)
	e.publishBinding("first", studioWL)
	e.apps.set("dev-gcp:aksel-studio:twin-api", seedClientID, nil)
	e.wantReason(409, ReasonClientIDInUse, "POST", wbBase, person("A111111"), wbJSON("second", "", "assistant", "dev-gcp:aksel-studio:twin-api"))
	// Raced past the submit check, the live index still refuses it at publish.
	e.apps.set("dev-gcp:aksel-studio:twin-api", "88888888-8888-4888-8888-888888888888", nil)
	p := e.submitBinding(201, "second", "", "assistant", "dev-gcp:aksel-studio:twin-api").Status.Pending
	e.exec(`UPDATE workload_binding_workloads SET client_id = '` + seedClientID + `' WHERE name = 'second'`)
	e.exec(`UPDATE workload_binding_generations SET spec_hash = 'v1:sha256:` + strings.Repeat("1", 64) + `' WHERE name = 'second'`)
	hash := "v1:sha256:" + strings.Repeat("1", 64)
	e.apps.set("dev-gcp:aksel-studio:twin-api", seedClientID, nil)
	e.want(200, "POST", wbBase+"/second/approval", person("A555555"), teamBody(p.Generation, hash))
	e.wantReason(409, ReasonClientIDInUse, "POST", wbBase+"/second/operatorapproval", appOpTok, teamBody(p.Generation, hash))
}

// Threat 16: the client id changes between approval and publish; the binding stays pending.
func TestWB_ClientIDChangedBeforePublish_Pends(t *testing.T) {
	e := newWBEnv(t)
	p := e.submitBinding(201, "b", "", "assistant", studioWL).Status.Pending
	e.want(200, "POST", wbBase+"/b/approval", person("A555555"), teamBody(p.Generation, p.ContentHash))
	e.apps.set(studioWL, otherClientID, nil)
	e.wantReason(409, ReasonClientIDChanged, "POST", wbBase+"/b/operatorapproval", appOpTok, teamBody(p.Generation, p.ContentHash))
	b := decodeWB(t, e.want(200, "GET", wbBase+"/b", person("A555555"), ""))
	if b.Status.PublishedGeneration != 0 || b.Status.Pending == nil {
		t.Fatalf("published with a changed client id: %+v", b.Status)
	}
}

// Threat 17: overlapping multi-workload applies approved at once do not deadlock.
func TestWB_ParallelOverlappingKeys_NoDeadlock(t *testing.T) {
	e := newWBEnv(t)
	apps := []string{"x-api", "y-api", "z-api"}
	for i, a := range apps {
		e.apps.set("dev-gcp:aksel-studio:"+a, fmt.Sprintf("9999999%d-9999-4999-8999-999999999999", i), nil)
	}
	for round := range 10 {
		x, y, z := "dev-gcp:aksel-studio:x-api", "dev-gcp:aksel-studio:y-api", "dev-gcp:aksel-studio:z-api"
		a := e.submitBinding(201, fmt.Sprintf("a%d", round), "", "assistant", x, y)
		b := e.submitBinding(201, fmt.Sprintf("b%d", round), "", "assistant", z, y, x)
		codes := approveRace(e, map[string]*Pending[WorkloadBindingSpec]{a.Metadata.Name: a.Status.Pending, b.Metadata.Name: b.Status.Pending})
		if codes[200] != 1 || codes[409] != 1 {
			t.Fatalf("round %d: want one publish and one 409, no deadlock: %v", round, codes)
		}
		e.exec(`UPDATE workload_binding_resources SET revoked = true; UPDATE workload_binding_workloads SET live = false`)
	}
}

// A revocation is final for jobs ordered under it, even when the binding is
// later published again with the same workload and client id.
func TestLease_RevokedThenRepublished_404(t *testing.T) {
	// Generation 1 revoked, then generation 2 with the same workload published (trigger off: approvals are not the point).
	sql := `SET session_replication_role = replica;
		UPDATE workload_binding_generations SET revoked_at = now();
		INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind)
			SELECT namespace, name, generation + 1, spec, spec_hash, true, submitted_by, submitted_by_kind FROM workload_binding_generations;
		UPDATE workload_binding_workloads SET live = false;
		INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at, live)
			SELECT namespace, name, generation + 1, cluster, workload_namespace, app, client_id, verified_at, true FROM workload_binding_workloads;
		UPDATE workload_binding_resources SET published_generation = published_generation + 1, revoked = false;
		SET session_replication_role = DEFAULT`
	if _, code := appLease(t, sql); code != http.StatusNotFound {
		t.Fatalf("lease of a job ordered under a revoked generation: %d", code)
	}
}

func TestWB_OperatorGetOnlyWhileAwaiting(t *testing.T) {
	e := newWBEnv(t)
	e.publishBinding("a", studioWL)
	e.want(404, "GET", wbBase+"/a/operatorapproval", appOpTok, "")
	c := e.submitBinding(201, "c", "", "assistant", "dev-gcp:aksel-studio:twin-api")
	e.want(200, "POST", wbBase+"/c/approval", person("A555555"), teamBody(c.Status.Pending.Generation, c.Status.Pending.ContentHash))
	e.want(200, "GET", wbBase+"/c/operatorapproval", appOpTok, "")
	e.exec(`UPDATE workload_binding_generations SET created_at = now() - interval '31 days' WHERE name = 'c'`)
	e.want(404, "GET", wbBase+"/c/operatorapproval", appOpTok, "")
	e.want(200, "GET", wbBase+"/a/history", person("A555555"), "")
}

func TestWB_ReapplyPublishedWithdrawsPending(t *testing.T) {
	e := newWBEnv(t)
	a := e.publishBinding("a", studioWL)
	a = e.submitBinding(200, "a", a.Metadata.ResourceVersion, "other", studioWL)
	if a.Status.Pending == nil {
		t.Fatal("another profile did not pend")
	}
	a = e.submitBinding(200, "a", a.Metadata.ResourceVersion, "assistant", studioWL)
	if a.Status.Pending != nil {
		t.Fatalf("re-applying the published spec left the widening pending: %+v", a.Status.Pending)
	}
}

// Delegated reads end once the binding's profile is revoked.
func TestOrder_DelegatedReadAfterProfileRevoked_404(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	base := nsBase + "team-a/agentjobs"
	e.want(201, "POST", base, delegated("A333333"), jobJSON("team-a", "app-job", ""))
	e.exec(`UPDATE agent_profile_resources SET revoked = true`)
	e.want(404, "GET", base, delegated("A333333"), "")
	e.want(404, "GET", base+"/app-job", delegated("A333333"), "")
	e.want(200, "GET", base, person("A111111"), "")
}

// narrowedGen adds generation published+1 to the job's binding: a copy of the
// published one, with its workloads only when keep is set.
func narrowedGen(keep bool) string {
	sql := `INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind)
		SELECT g.namespace, g.name, g.generation + 1, g.spec, g.spec_hash, false, g.submitted_by, g.submitted_by_kind
		FROM workload_binding_generations g JOIN workload_binding_resources r ON r.namespace = g.namespace AND r.name = g.name AND r.published_generation = g.generation;`
	if keep {
		sql += `INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at)
			SELECT w.namespace, w.name, w.generation + 1, w.cluster, w.workload_namespace, w.app, w.client_id, w.verified_at
			FROM workload_binding_workloads w WHERE w.live;`
	}
	return sql
}

// Threat 3 (round 3): a published generation without the job's workload
// cancels the job (BindingNarrowed), and adding the workload back later does
// not revive it.
func TestLease_NarrowedThenAddedBack_Cancelled(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	ctx := context.Background()
	publish := func() {
		t.Helper()
		var ns, name string
		var gen int
		if err := e.db.pool.QueryRow(ctx, `SELECT namespace, name, max(generation) FROM workload_binding_generations GROUP BY namespace, name`).Scan(&ns, &name, &gen); err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, e.db.pool, func(tx pgx.Tx) error { return publishBinding(ctx, tx, caller{}, ns, name, gen) }); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(narrowedGen(false))
	publish()
	var state, command string
	if err := e.db.pool.QueryRow(ctx, `SELECT state, command FROM runtime_jobs WHERE id = $1`, l.JobID).Scan(&state, &command); err != nil {
		t.Fatal(err)
	}
	if command != "cancel" {
		t.Fatalf("narrowed binding left the job running: state %s command %s", state, command)
	}
	e.exec(`UPDATE runtime_jobs SET state = 'cancelled' WHERE id = $1`, l.JobID)
	wantStopped(t, e.db, l.JobID, "Failed", ReasonBindingNarrowed, "System", "")
	e.exec(`UPDATE runtime_jobs SET state = $2 WHERE id = $1`, l.JobID, state)
	// Add it back, and undo the cancellation, so only the liveness check stands between.
	e.exec(narrowedGen(false) + `UPDATE runtime_jobs SET command = 'continue'`)
	e.exec(`INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at)
		SELECT w.namespace, w.name, (SELECT max(generation) FROM workload_binding_generations), w.cluster, w.workload_namespace, w.app, w.client_id, w.verified_at
		FROM workload_binding_workloads w WHERE w.generation = 1`)
	e.exec(`SET session_replication_role = replica; UPDATE workload_binding_resources SET published_generation = published_generation + 1;
		UPDATE workload_binding_workloads SET live = (generation = (SELECT max(generation) FROM workload_binding_generations)); SET session_replication_role = DEFAULT`)
	if code := lookupLease(t, e.h, l.JobID, runtimeGatewayID).Code; code != http.StatusNotFound {
		t.Fatalf("workload added back revived the job's lease: %d", code)
	}
}

// Threat 17 (round 3): two bindings that swap workloads take the locks in one
// sorted pass over old and new together, so their approvals never deadlock.
func TestWB_SwapWorkloads_NoDeadlock(t *testing.T) {
	e := newWBEnv(t)
	x, y := "dev-gcp:aksel-studio:x-api", "dev-gcp:aksel-studio:y-api"
	e.apps.set(x, "99999990-9999-4999-8999-999999999999", nil)
	e.apps.set(y, "99999991-9999-4999-8999-999999999999", nil)
	for round := range 10 {
		an, bn := fmt.Sprintf("a%d", round), fmt.Sprintf("b%d", round)
		a := e.publishBinding(an, x)
		b := e.publishBinding(bn, y)
		// Pending generations that swap the workloads; submit refuses a live workload, so swap the rows in SQL.
		a = e.submitBinding(200, an, a.Metadata.ResourceVersion, "other", x)
		b = e.submitBinding(200, bn, b.Metadata.ResourceVersion, "other", y)
		e.exec(fmt.Sprintf(`UPDATE workload_binding_workloads SET app = CASE app WHEN 'x-api' THEN 'y-api' ELSE 'x-api' END,
			client_id = CASE app WHEN 'x-api' THEN '99999991-9999-4999-8999-999999999999'::uuid ELSE '99999990-9999-4999-8999-999999999999'::uuid END
			WHERE NOT live AND name IN ('%s', '%s') AND generation = 2`, an, bn))
		// Both workloads are known with the same client id, so the team approval alone publishes.
		codes := map[int]int{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		for name, p := range map[string]*Pending[WorkloadBindingSpec]{an: a.Status.Pending, bn: b.Status.Pending} {
			wg.Go(func() {
				code, _ := e.do("POST", wbBase+"/"+name+"/approval", person("A555555"), teamBody(p.Generation, p.ContentHash))
				mu.Lock()
				codes[code]++
				mu.Unlock()
			})
		}
		wg.Wait()
		if codes[500] != 0 || codes[200]+codes[409] != 2 {
			t.Fatalf("round %d: deadlock or error: %v", round, codes)
		}
		e.exec(`UPDATE workload_binding_resources SET revoked = true, pending_generation = NULL; UPDATE workload_binding_workloads SET live = false`)
	}
}

// The trigger decides widening itself: a writer that marks another profile
// as a narrowing cannot publish it without the team.
func TestWB_Trigger_ComputesWidening(t *testing.T) {
	e := newWBEnv(t)
	a := e.publishBinding("a", studioWL)
	a = e.submitBinding(200, "a", a.Metadata.ResourceVersion, "other", studioWL)
	_, err := e.db.pool.Exec(context.Background(), `UPDATE workload_binding_generations SET widening = false WHERE generation = 2;
		UPDATE workload_binding_resources SET published_generation = 2 WHERE name = 'a'`)
	if err == nil || !strings.Contains(err.Error(), "no team approval") {
		t.Fatalf("trigger published a widening marked as narrowing: %v", err)
	}
}

// Revoking a binding cancels its app's jobs at once (BindingRevoked).
// Revoking never turns a pending kill into a cancel.
func TestWB_RevokeKeepsKill(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	ctx := context.Background()
	var ns, name string
	if err := e.db.pool.QueryRow(ctx, `SELECT namespace, name FROM workload_binding_resources`).Scan(&ns, &name); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetJobCommand(ctx, caller{Ident: "A111111"}, l.Team, l.JobID, cmdKill, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.db.revokeWB(ctx, caller{}, "owner", ns, name, "test"); err != nil {
		t.Fatal(err)
	}
	var command string
	if err := e.db.pool.QueryRow(ctx, `SELECT command FROM runtime_jobs WHERE id = $1`, l.JobID).Scan(&command); err != nil || command != "kill" {
		t.Fatalf("revoke turned the kill into %q %v", command, err)
	}
}

func TestWB_RevokeCancelsJobs(t *testing.T) {
	e, l, _ := claimedLeaseForLookup(t)
	ctx := context.Background()
	var ns, name string
	if err := e.db.pool.QueryRow(ctx, `SELECT namespace, name FROM workload_binding_resources`).Scan(&ns, &name); err != nil {
		t.Fatal(err)
	}
	if err := e.db.revokeWB(ctx, caller{}, "owner", ns, name, "test"); err != nil {
		t.Fatal(err)
	}
	var command string
	if err := e.db.pool.QueryRow(ctx, `SELECT command FROM runtime_jobs WHERE id = $1`, l.JobID).Scan(&command); err != nil || command != "cancel" {
		t.Fatalf("revoked binding left the job running: %q %v", command, err)
	}
	e.exec(`UPDATE runtime_jobs SET state = 'cancelled' WHERE id = $1`, l.JobID)
	wantStopped(t, e.db, l.JobID, "Failed", ReasonBindingRevoked, "System", "")
}

// F146: allowApplicationTokens is gone from WorkloadBinding; it is an unknown field.
func TestWB_AllowApplicationTokens_400(t *testing.T) {
	e := newWBEnv(t)
	body := strings.Replace(wbJSON("b", "", "assistant", studioWL), `"workloads"`, `"allowApplicationTokens":true,"workloads"`, 1)
	e.want(400, "POST", wbBase, person("A111111"), body)
}
