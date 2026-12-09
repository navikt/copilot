package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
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

// publishBinding submits a new binding and has the operator group approve it when it waits for them.
func (e *apisEnv) publishBinding(name string, workloads ...string) WorkloadBindingV1 {
	e.t.Helper()
	b := e.submitBinding(201, name, "", "assistant", workloads...)
	if b.Status.Pending == nil {
		return b
	}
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

// approveRace gives every pending binding the operator group's approval at once, so the publishes race.
func approveRace(e *apisEnv, pending map[string]*Pending[WorkloadBindingSpec]) map[int]int {
	codes := map[int]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, p := range pending {
		wg.Go(func() {
			code, _ := e.do("POST", wbBase+"/"+name+"/operatorapproval", appOpTok, teamBody(p.Generation, p.ContentHash))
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

	// End to end (F180): the team publishes alone what needs no team copilot, and a widening queues a notice.
	e := newWBEnv(t)
	e.apps.set("dev-gcp:aksel-studio:other-api", otherClientID, nil)
	b := e.publishBinding("b", studioWL, "dev-gcp:aksel-studio:other-api")
	before := len(e.outbox())
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "other", studioWL, "dev-gcp:aksel-studio:other-api")
	if b.Status.Pending != nil || b.Status.PublishedGeneration != 2 {
		t.Fatalf("another profile on known workloads must publish at once: %+v", b.Status)
	}
	if got := e.outbox(); len(got) != before+1 || got[before] != "WorkloadBinding aksel-studio/b 2 widened team-self" {
		t.Fatalf("outbox after the team's widening: %q", got)
	}
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "other", studioWL)
	if b.Status.Pending != nil || b.Status.PublishedGeneration != 3 || len(b.Status.Workloads) != 1 {
		t.Fatalf("narrowing must publish at once: %+v", b.Status)
	}
	if got := e.outbox(); len(got) != before+1 {
		t.Fatalf("a narrowing queued a notice: %q", got)
	}
	// other-api is no longer live anywhere: adding it back waits for team copilot.
	b = e.submitBinding(200, "b", b.Metadata.ResourceVersion, "other", studioWL, "dev-gcp:aksel-studio:other-api")
	if b.Status.Pending == nil || b.Status.PublishedGeneration != 3 {
		t.Fatalf("a workload no longer live published without team copilot: %+v", b.Status)
	}
}

// Threat 5: a new workload needs the operator group, not only the team.
func TestWB_NewKey_NeedsOperator(t *testing.T) {
	e := newWBEnv(t)
	b := e.submitBinding(201, "b", "", "assistant", studioWL)
	p := b.Status.Pending
	if b.Status.PublishedGeneration != 0 || condOfV1(b.Status.Conditions, "PendingApproval").Reason != "AwaitingOperatorApproval" {
		t.Fatalf("a new workload published by the team alone: %+v", b.Status)
	}
	if got := e.outbox(); len(got) != 0 {
		t.Fatalf("a pending binding queued a notice: %q", got)
	}
	if list := e.want(200, "GET", apisPrefix+"/workloadbindings", appOpTok, ""); !strings.Contains(list, `"name":"b"`) {
		t.Fatalf("operator queue lacks the binding: %s", list)
	}
	b = decodeWB(t, e.want(200, "POST", wbBase+"/b/operatorapproval", appOpTok, teamBody(p.Generation, p.ContentHash)))
	if b.Status.PublishedGeneration != 1 || b.Status.OperatorApprovedBy != nil {
		t.Fatalf("operator approval must publish: %+v", b.Status)
	}
	if got := e.outbox(); len(got) != 1 || got[0] != "WorkloadBinding aksel-studio/b 1 widened operator" {
		t.Fatalf("outbox after the operator's publish: %q", got)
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
	if b.Status.PublishedGeneration != 1 || condOfV1(b.Status.Conditions, "PendingApproval").Reason != "AwaitingOperatorApproval" {
		t.Fatalf("a new client id published without the operator group: %+v", b.Status)
	}
	// Revoke and recreate: the operator group again, even for the same client id.
	e.publishBinding("c", "dev-gcp:aksel-studio:twin-api")
	e.want(200, "POST", wbBase+"/c/revocation", person("A555555"), `{"reason":"test"}`)
	c := decodeWB(t, e.want(200, "GET", wbBase+"/c", person("A555555"), ""))
	e.submitBinding(200, "c", c.Metadata.ResourceVersion, "assistant", "dev-gcp:aksel-studio:twin-api")
	if c = decodeWB(t, e.want(200, "GET", wbBase+"/c", person("A555555"), "")); condOfV1(c.Status.Conditions, "PendingApproval").Reason != "AwaitingOperatorApproval" {
		t.Fatalf("recreate after revoke skipped the operator group: %+v", c.Status)
	}
}

// Threat 5, backstop: a publish by any path without the operator group is refused by the database.
func TestWB_Trigger_BlocksOldReplicaPublish(t *testing.T) {
	e := newWBEnv(t)
	b := e.submitBinding(201, "b", "", "assistant", studioWL)
	p := b.Status.Pending
	publish := `UPDATE workload_binding_resources SET published_generation = 1, pending_generation = NULL WHERE name = 'b'`
	if _, err := e.db.pool.Exec(context.Background(), publish); err == nil || !strings.Contains(err.Error(), "needs operator approval") {
		t.Fatalf("publish without the operator group: %v", err)
	}
	// An operator row by the submitter, or for other content, does not count. The insert trigger is off
	// here to test the publish trigger as the second line.
	e.exec(`ALTER TABLE workload_binding_approvals DISABLE TRIGGER workload_binding_approvals_not_submitter`)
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
	// A valid operator row is all it needs (F180).
	e.exec(`DELETE FROM workload_binding_approvals`)
	e.exec(`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid) VALUES ('aksel-studio', 'b', 1, 'operator', '` + p.ContentHash + `', 'O777777', '` + testOid("O777777") + `')`)
	if _, err := e.db.pool.Exec(context.Background(), publish); err != nil {
		t.Fatalf("publish with team copilot: %v", err)
	}
}

// Threat 6: the submitter never approves.
func TestWB_SubmitterCannotApprove(t *testing.T) {
	e := newWBEnv(t)
	p := e.submitBinding(201, "b", "", "assistant", studioWL).Status.Pending
	e.wantReason(403, ReasonSelfApproval, "POST", wbBase+"/b/operatorapproval", claimsTok(map[string]any{"oid": testOid("A111111")}, adminID, "O777777", operatorGroupID), teamBody(p.Generation, p.ContentHash))
	e.wantReason(403, ReasonSelfApproval, "POST", wbBase+"/b/operatorapproval", groupTok(adminID, "A111111", operatorGroupID), teamBody(p.Generation, p.ContentHash))
	e.wantReason(409, ReasonContentHashMismatch, "POST", wbBase+"/b/operatorapproval", appOpTok, teamBody(p.Generation, "v1:sha256:00"))
}

// F180: the team's own approval route is gone.
func TestWB_NoTeamApprovalRoute(t *testing.T) {
	e := newWBEnv(t)
	p := e.submitBinding(201, "b", "", "assistant", studioWL).Status.Pending
	e.want(404, "POST", wbBase+"/b/approval", person("A555555"), teamBody(p.Generation, p.ContentHash))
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
	e.want(401, "POST", nsBase+"team-a/agentprofiles", appClientID, profileJSON("team-a", "m2m", "", "copilot/dolly=hent"))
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

// Threat 12: a binding whose profile is gone is not Ready.
func TestWB_ProfileGone_NotReady(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.exec(`UPDATE agent_profile_resources SET revoked = true`)
	b := decodeWB(t, e.want(200, "GET", nsBase+"team-a/workloadbindings/studio", person("A111111"), ""))
	if c := condOfV1(b.Status.Conditions, "Ready"); c.Status != "False" || c.Reason != "AgentProfileNotReady" {
		t.Fatalf("Ready with the profile revoked: %+v", c)
	}
}

// Threat 14: no application token reaches a binding route.
func TestRouteTable_ApplicationDeniedOnBindings(t *testing.T) {
	e := newWBEnv(t)
	for _, rt := range []struct{ method, path string }{
		{"GET", wbBase}, {"POST", wbBase}, {"GET", wbBase + "/b"}, {"PUT", wbBase + "/b"},
		{"POST", wbBase + "/b/revocation"}, {"GET", wbBase + "/b/history"},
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
	e.wantReason(409, ReasonClientIDInUse, "POST", wbBase+"/second/operatorapproval", appOpTok, teamBody(p.Generation, hash))
}

// Threat 16: the client id changes between approval and publish; the binding stays pending.
func TestWB_ClientIDChangedBeforePublish_Pends(t *testing.T) {
	e := newWBEnv(t)
	p := e.submitBinding(201, "b", "", "assistant", studioWL).Status.Pending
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

func TestWB_OperatorGetOnlyWhileAwaiting(t *testing.T) {
	e := newWBEnv(t)
	e.publishBinding("a", studioWL)
	e.want(404, "GET", wbBase+"/a/operatorapproval", appOpTok, "")
	e.submitBinding(201, "c", "", "assistant", "dev-gcp:aksel-studio:twin-api")
	e.want(200, "GET", wbBase+"/c/operatorapproval", appOpTok, "")
	e.exec(`UPDATE workload_binding_generations SET created_at = now() - interval '31 days' WHERE name = 'c'`)
	e.want(404, "GET", wbBase+"/c/operatorapproval", appOpTok, "")
	e.want(200, "GET", wbBase+"/a/history", person("A555555"), "")
}

func TestWB_ReapplyPublishedWithdrawsPending(t *testing.T) {
	e := newWBEnv(t)
	a := e.publishBinding("a", studioWL)
	orig := a.Status.Workloads[0].ClientID
	e.apps.set(studioWL, otherClientID, nil) // a new client id waits for team copilot
	a = e.submitBinding(200, "a", a.Metadata.ResourceVersion, "assistant", studioWL)
	if a.Status.Pending == nil {
		t.Fatal("a new client id did not pend")
	}
	e.apps.set(studioWL, orig, nil)
	a = e.submitBinding(200, "a", a.Metadata.ResourceVersion, "assistant", studioWL)
	if a.Status.Pending != nil {
		t.Fatalf("re-applying the published spec left the widening pending: %+v", a.Status.Pending)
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
		// New client ids at submit keep them pending; the swap writes the known ones back.
		e.apps.set(x, "99999992-9999-4999-8999-999999999999", nil)
		e.apps.set(y, "99999993-9999-4999-8999-999999999999", nil)
		a = e.submitBinding(200, an, a.Metadata.ResourceVersion, "other", x)
		b = e.submitBinding(200, bn, b.Metadata.ResourceVersion, "other", y)
		e.apps.set(x, "99999990-9999-4999-8999-999999999999", nil)
		e.apps.set(y, "99999991-9999-4999-8999-999999999999", nil)
		e.exec(fmt.Sprintf(`UPDATE workload_binding_workloads SET app = CASE app WHEN 'x-api' THEN 'y-api' ELSE 'x-api' END,
			client_id = CASE app WHEN 'x-api' THEN '99999991-9999-4999-8999-999999999999'::uuid ELSE '99999990-9999-4999-8999-999999999999'::uuid END
			WHERE NOT live AND name IN ('%s', '%s') AND generation = 2`, an, bn))
		// Both approvals take the workload locks of old and new rows at once.
		codes := approveRace(e, map[string]*Pending[WorkloadBindingSpec]{an: a.Status.Pending, bn: b.Status.Pending})
		if codes[500] != 0 || codes[200]+codes[409] != 2 {
			t.Fatalf("round %d: deadlock or error: %v", round, codes)
		}
		e.exec(`UPDATE workload_binding_resources SET revoked = true, pending_generation = NULL; UPDATE workload_binding_workloads SET live = false`)
	}
}

// F146: allowApplicationTokens is gone from WorkloadBinding; it is an unknown field.
func TestWB_AllowApplicationTokens_400(t *testing.T) {
	e := newWBEnv(t)
	body := strings.Replace(wbJSON("b", "", "assistant", studioWL), `"workloads"`, `"allowApplicationTokens":true,"workloads"`, 1)
	e.want(400, "POST", wbBase, person("A111111"), body)
}

// A pending binding is approvable for 30 days, then refused with 410 PendingExpired and one audit row.
func TestWB_ApprovalAfterExpiry_410(t *testing.T) {
	e := newWBEnv(t)
	p := e.submitBinding(201, "b", "", "assistant", studioWL).Status.Pending
	age(t, e, "workload_binding_generations", "b", 31*24*time.Hour)
	e.wantReason(410, "PendingExpired", "POST", wbBase+"/b/operatorapproval", appOpTok, teamBody(p.Generation, p.ContentHash))
	if got := expiredAudits(t, e, "b"); got != 1 {
		t.Fatalf("want one approval_expired audit row, got %d", got)
	}
}

// Only a person's submission can be approved: one made by an application is refused.
func TestWB_ApplicationSubmitterRefused(t *testing.T) {
	e := newWBEnv(t)
	p := e.submitBinding(201, "b", "", "assistant", studioWL).Status.Pending
	e.exec(`UPDATE workload_binding_generations SET submitted_by_kind = 'Application' WHERE name = 'b'`)
	e.wantReason(403, ReasonSubmitterNotPerson, "POST", wbBase+"/b/operatorapproval", appOpTok, teamBody(p.Generation, p.ContentHash))
}

// The four-eyes check compares oids, so an approver without one is refused before anything is read.
func TestWB_ApproverWithoutOidRefused(t *testing.T) {
	e := newWBEnv(t)
	p := e.submitBinding(201, "b", "", "assistant", studioWL).Status.Pending
	err := e.db.approveWB(context.Background(), caller{Ident: "O777777"}, "aksel-studio", "b", p.Generation, p.ContentHash, nil)
	var se *statusError
	if !errors.As(err, &se) || se.reason != ReasonApproverNoOid {
		t.Fatalf("approveWB without oid = %v, want %s", err, ReasonApproverNoOid)
	}
}

// An Autonomous profile has no grants to check, so its binding is Ready.
func TestWB_AutonomousProfile_Ready(t *testing.T) {
	e := newWBEnv(t)
	e.exec(`UPDATE agent_profile_generations SET spec = jsonb_set(spec - 'grants', '{principal}', '"Autonomous"'), grant_hashes = '{}'::jsonb
		WHERE namespace = 'aksel-studio' AND name = 'assistant'`)
	b := e.publishBinding("c", "dev-gcp:aksel-studio:twin-api")
	if c := condOfV1(b.Status.Conditions, "Ready"); c.Status != "True" {
		t.Fatalf("Autonomous profile without grants is not Ready: %+v", c)
	}
}

// A Delegated profile with a revoked grant is not Ready.
func TestWB_RevokedGrant_NotReady(t *testing.T) {
	e := newWBEnv(t)
	b := e.publishBinding("c", "dev-gcp:aksel-studio:twin-api")
	if c := condOfV1(b.Status.Conditions, "Ready"); c.Status != "True" {
		t.Fatalf("published binding: %+v", c)
	}
	e.exec(`UPDATE agent_profile_grants SET revoked_at = now() WHERE namespace = 'aksel-studio' AND name = 'assistant'`)
	b = decodeWB(t, e.want(200, "GET", wbBase+"/c", person("A111111"), ""))
	if c := condOfV1(b.Status.Conditions, "Ready"); c.Status != "False" {
		t.Fatalf("Ready with the grant revoked: %+v", c)
	}
}
