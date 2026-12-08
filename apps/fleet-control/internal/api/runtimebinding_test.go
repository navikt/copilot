package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const bindingsPath = apisPrefix + "/runtimebindings"

func opTok(ident string) string { return groupTok(adminID, ident, operatorGroupID) }

// newBindingEnv is newOperatorEnv with no binding for runtimeID: only the manifest admits it.
func newBindingEnv(t *testing.T) *jobEnv {
	t.Helper()
	e := newOperatorEnv(t)
	e.exec(`DELETE FROM runtime_bindings WHERE client_id = $1`, runtimeID)
	return e
}

func (e *jobEnv) propose(ident, name, client, teams string) (int, runtimeBinding) {
	e.t.Helper()
	rec := do(e.t, e.h, http.MethodPost, bindingsPath, opTok(ident), `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"RuntimeBinding","metadata":{"name":"`+name+`"},"spec":{"clientID":"`+client+`","teams":`+teams+`}}`)
	var b runtimeBinding
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	return rec.Code, b
}

func (e *jobEnv) decide(ident, name, verb, body string) int {
	e.t.Helper()
	return do(e.t, e.h, http.MethodPost, bindingsPath+"/"+name+"/"+verb, opTok(ident), body).Code
}

// The issue's done criterion: a worker in the manifest without a binding gets 403.
func TestRealPostgresClaimWithoutBindingIs403(t *testing.T) {
	e := newBindingEnv(t)
	e.createJob(`{"kind":"review"}`)
	if code, _ := e.claim(tok(1)); code != http.StatusForbidden {
		t.Fatalf("claim without binding: %d, want 403", code)
	}
	// The route check and Claim's own check are separate guards: Claim refuses on its own.
	_, err := e.db.Claim(context.Background(), runtimeID, tok(2), time.Minute)
	if ae, ok := errors.AsType[*apiError](err); !ok || ae.code != http.StatusForbidden {
		t.Fatalf("db.Claim without binding: %v, want 403", err)
	}
}

func TestRealPostgresBindingFourEyes(t *testing.T) {
	e := newBindingEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	if code, _ := e.propose("C111111", "rt", otherRuntimeID, `["team-a"]`); code != http.StatusUnprocessableEntity {
		t.Fatalf("client outside the manifest: %d, want 422", code)
	}
	// The body is a resource: apiVersion and kind are checked, a namespace is refused on a cluster resource.
	// Each case is otherwise valid, so only the field under test can cause the refusal.
	valid := func(meta, head string) string {
		return `{` + head + `"metadata":{"name":"rt"` + meta + `},"spec":{"clientID":"` + runtimeID + `","teams":["team-a"]}}`
	}
	const rb = `"apiVersion":"fleet.nav.no/v1alpha1","kind":"RuntimeBinding",`
	for _, tc := range []struct {
		body, reason string
		code         int
	}{
		{valid("", ""), ReasonKindMismatch, 400},
		{valid("", `"apiVersion":"fleet.nav.no/v1alpha1","kind":"MCPServer",`), ReasonKindMismatch, 400},
		{valid("", `"apiVersion":"v1","kind":"RuntimeBinding",`), ReasonKindMismatch, 400},
		{valid(`,"namespace":"team-a"`, rb), ReasonNamespaceMismatch, 400},
		{valid(`,"labels":{"a":"b"}`, rb), ReasonInvalid, 422},
		{valid(`,"annotations":{"a":"b"}`, rb), ReasonInvalid, 422},
	} {
		if rec := do(t, e.h, http.MethodPost, bindingsPath, opTok("C111111"), tc.body); rec.Code != tc.code || !strings.Contains(rec.Body.String(), `"reason":"`+tc.reason+`"`) {
			t.Errorf("%s: %d %s, want %d %s", tc.body, rec.Code, rec.Body, tc.code, tc.reason)
		}
	}
	code, b := e.propose("C111111", "rt", runtimeID, `["team-a","team-a"]`)
	if code != http.StatusCreated || !hasCond(b.Status.Conditions, "Approved", "False", "AwaitingApproval", 1) || !hasCond(b.Status.Conditions, "Ready", "False", "AwaitingApproval", 1) || len(b.Spec.Teams) != 1 {
		t.Fatalf("propose: %d %+v", code, b)
	}
	if c, _ := e.claim(tok(1)); c != http.StatusForbidden {
		t.Fatalf("claim on a proposal: %d, want 403", c)
	}
	if c := e.decide("C111111", "rt", "approval", `{"generation":1}`); c != http.StatusForbidden {
		t.Fatalf("self-approval: %d, want 403", c)
	}
	// The proposer's NAVident under another oid is still the proposer (W7, #3760).
	if rec := do(t, e.h, http.MethodPost, bindingsPath+"/rt/approval", claimsTok(map[string]any{"oid": testOid("Z999999")}, adminID, "C111111", operatorGroupID), `{"generation":1}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ReasonSelfApproval) {
		t.Fatalf("self-approval under another oid: %d %s", rec.Code, rec.Body.String())
	}
	if c := e.decide("D222222", "rt", "approval", `{"generation":2}`); c != http.StatusConflict {
		t.Fatalf("approval of another generation: %d, want 409", c)
	}
	if c, _ := e.propose("D222222", "rt", runtimeID, `["team-a"]`); c != http.StatusConflict {
		t.Fatalf("propose over a live binding: %d, want 409", c)
	}
	if c := e.decide("D222222", "rt", "approval", `{"generation":1}`); c != http.StatusOK {
		t.Fatalf("approval: %d", c)
	}
	var got runtimeBinding
	_ = json.Unmarshal(do(t, e.h, http.MethodGet, bindingsPath+"/rt", opTok("D222222"), "").Body.Bytes(), &got)
	if !hasCond(got.Status.Conditions, "Approved", "True", "Approved", 1) || !hasCond(got.Status.Conditions, "Revoked", "False", "NotRevoked", 1) || !hasCond(got.Status.Conditions, "Ready", "True", "Serving", 1) {
		t.Fatalf("approved conditions: %+v", got.Status.Conditions)
	}
	// Each condition keeps the time its own status changed: approval moves Approved, not Revoked.
	if r, a := condAt(got.Status.Conditions, "Revoked"), condAt(got.Status.Conditions, "Approved"); !r.Equal(condAt(b.Status.Conditions, "Revoked")) || !a.After(r) {
		t.Fatalf("transition times after approval: revoked %v (was %v), approved %v", r, condAt(b.Status.Conditions, "Revoked"), a)
	}
	approvedAt := condAt(got.Status.Conditions, "Approved")
	code, l := e.claim(tok(1))
	if code != http.StatusOK || l.JobID != id {
		t.Fatalf("claim after approval: %d", code)
	}
	if c := e.decide("D222222", "rt", "revocation", `{}`); c != http.StatusOK {
		t.Fatalf("revocation: %d", c)
	}
	_ = json.Unmarshal(do(t, e.h, http.MethodGet, bindingsPath+"/rt", opTok("D222222"), "").Body.Bytes(), &got)
	if !hasCond(got.Status.Conditions, "Approved", "False", "Revoked", 1) || !hasCond(got.Status.Conditions, "Revoked", "True", "Revoked", 1) || !hasCond(got.Status.Conditions, "Ready", "False", "Revoked", 1) {
		t.Fatalf("revoked conditions: %+v", got.Status.Conditions)
	}
	if r := condAt(got.Status.Conditions, "Revoked"); !r.After(approvedAt) || !condAt(got.Status.Conditions, "Approved").Equal(r) {
		t.Fatalf("transition times after revocation: %+v", got.Status.Conditions)
	}
	// The route refuses every runtime call once the binding is gone, not only claims.
	if code, _ := e.heartbeat(l.LeaseID); code != http.StatusForbidden {
		t.Fatalf("heartbeat after revocation: %d, want 403", code)
	}
	if code, _ := e.claim(tok(2)); code != http.StatusForbidden {
		t.Fatalf("claim after revocation: %d, want 403", code)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action LIKE 'runtime_binding_%' AND actor_oid IS NOT NULL`); n != 3 {
		t.Fatalf("audit rows: %d, want 3", n)
	}
	// A revoked binding may be proposed again; the generation moves on.
	if code, b := e.propose("C111111", "rt", runtimeID, `["team-a"]`); code != http.StatusCreated || b.Metadata.Generation != 2 ||
		!hasCond(b.Status.Conditions, "Approved", "False", "AwaitingApproval", 2) || !hasCond(b.Status.Conditions, "Revoked", "False", "NotRevoked", 2) {
		t.Fatalf("propose again: %d %+v", code, b)
	}
	// The proposer still cannot approve, but may revoke their own proposal.
	if c := e.decide("C111111", "rt", "approval", `{"generation":2}`); c != http.StatusForbidden {
		t.Fatalf("self-approval of generation 2: %d, want 403", c)
	}
	if c := e.decide("C111111", "rt", "revocation", `{}`); c != http.StatusOK {
		t.Fatalf("proposer revocation: %d, want 200", c)
	}
}

// Seeding fills only clients with no row at all: a revocation stays revoked across restarts.
func TestRealPostgresSeedKeepsRevocation(t *testing.T) {
	e := newOperatorEnv(t)
	ctx := context.Background()
	if c := e.decide("C111111", runtimeID, "revocation", `{}`); c != http.StatusOK {
		t.Fatalf("revoke seeded binding: %d", c)
	}
	if err := e.db.SeedRuntimeBindings(ctx, map[string][]string{runtimeID: {"team-a"}}); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.db.RuntimeBound(ctx, runtimeID); err != nil || ok {
		t.Fatalf("seed undid a revocation: %v %v", ok, err)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action = 'runtime_binding_seeded' AND actor = 'FLEET_RUNTIME_CLIENT_IDS' AND actor_kind = 'System' AND actor_oid IS NULL`); n != 2 {
		t.Fatalf("seed audit rows: %d, want 2 (one per env client)", n)
	}
}

// The security_incident criterion reads bindings: a team outside the binding signals,
// a row written before a revocation does not, and a proposal revoked unapproved never covers a row.
func TestRealPostgresNodstoppReadsBindings(t *testing.T) {
	e := newOperatorEnv(t)
	row := func(actor, team string, ago string) {
		e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name, at) VALUES ($1, 'Application', 'job_claimed', $2, 'x', now() - $3::interval)`, actor, team, ago)
	}
	row(runtimeID, "team-a", "1 minute")
	e.exec(`UPDATE runtime_bindings SET state = 'revoked', decided_at = now() WHERE client_id = $1`, runtimeID)
	row(secondRuntimeID, "team-c", "0")
	// A user binding: proposed, never approved, then revoked.
	e.exec(`INSERT INTO runtime_bindings (name, client_id, teams, state, proposed_by, decided_at) VALUES ('p', 'rt-p', '{team-d}', 'revoked', 'C111111', now())`)
	row("rt-p", "team-d", "1 minute")
	// A user binding approved 10 minutes ago: a row from an hour ago is outside its interval.
	e.exec(`INSERT INTO runtime_bindings (name, client_id, teams, state, proposed_by, approved_at) VALUES ('q', 'rt-q', '{team-e}', 'approved', 'C111111', now() - interval '10 minutes')`)
	row("rt-q", "team-e", "50 minutes")
	row("rt-q", "team-e", "5 minutes")
	hits, err := runtimeOutsideTeams{db: e.db}.Check(context.Background(), time.Now().Add(-2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, h := range hits {
		got[h.Team]++
	}
	if len(hits) != 3 || got["team-c"] != 1 || got["team-d"] != 1 || got["team-e"] != 1 {
		t.Fatalf("hits %+v, want one each for team-c, team-d, team-e", hits)
	}
}

// Heartbeat, a claim retry and the lease lookup each recheck the binding against the job's team:
// a narrower binding stops them even though the client still has an approved binding.
func TestRealPostgresNarrowedBindingStopsLease(t *testing.T) {
	e, l, token := claimedLeaseForLookup(t)
	e.exec(`UPDATE runtime_bindings SET teams = '{team-b}' WHERE client_id = $1`, runtimeID)
	if code, _ := e.heartbeat(l.LeaseID); code != http.StatusForbidden {
		t.Fatalf("heartbeat for a team outside the binding: %d, want 403", code)
	}
	if code, _ := e.claim(token); code != http.StatusForbidden {
		t.Fatalf("claim retry for a team outside the binding: %d, want 403", code)
	}
	if r := lookupLease(t, e.h, l.JobID, runtimeGatewayID); r.Code != http.StatusNotFound {
		t.Fatalf("lease lookup for a team outside the binding: %d, want 404", r.Code)
	}
}

// Approval rechecks the manifest: a client dropped from it since the proposal is 422.
func TestRealPostgresApprovalRechecksManifest(t *testing.T) {
	e := newBindingEnv(t)
	e.exec(`INSERT INTO runtime_bindings (name, client_id, teams, state, proposed_by, proposed_by_oid) VALUES ('gone', $1, '{team-a}', 'proposed', 'C111111', $2)`, otherRuntimeID, testOid("C111111"))
	if c := e.decide("D222222", "gone", "approval", `{"generation":1}`); c != http.StatusUnprocessableEntity {
		t.Fatalf("approval of a client outside the manifest: %d, want 422", c)
	}
	if c := e.decide("D222222", "gone", "revocation", `{}`); c != http.StatusOK {
		t.Fatalf("revocation stays open: %d", c)
	}
}

// A client id that cannot be a name is skipped with an error log, not a failed seed for everyone.
func TestRealPostgresSeedSkipsBadClientID(t *testing.T) {
	e := newBindingEnv(t)
	ctx := context.Background()
	if err := e.db.SeedRuntimeBindings(ctx, map[string][]string{"Not-A-Label": {"team-a"}, runtimeID: {"team-a"}}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.db.RuntimeBound(ctx, runtimeID); !ok {
		t.Fatal("a bad entry stopped the good one from being seeded")
	}
}

func hasCond(conds []Condition, typ, status, reason string, gen int64) bool {
	return slices.ContainsFunc(conds, func(c Condition) bool {
		return c.Type == typ && c.Status == status && c.Reason == reason && c.ObservedGeneration == gen && !c.LastTransitionTime.IsZero()
	})
}

func condAt(conds []Condition, typ string) time.Time {
	for _, c := range conds {
		if c.Type == typ {
			return c.LastTransitionTime
		}
	}
	return time.Time{}
}
