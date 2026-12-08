package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
	rec := do(e.t, e.h, http.MethodPost, bindingsPath, opTok(ident), `{"metadata":{"name":"`+name+`"},"spec":{"clientID":"`+client+`","teams":`+teams+`}}`)
	var b runtimeBinding
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	return rec.Code, b
}

func (e *jobEnv) decide(ident, name, verb, body string) int {
	e.t.Helper()
	return do(e.t, e.h, http.MethodPost, bindingsPath+"/"+name+"/"+verb, opTok(ident), body).Code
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
		e.exec(`INSERT INTO audit_events (actor, actor_kind, action, namespace, name, at) VALUES ($1, 'Application', 'run_claimed', $2, 'x', now() - $3::interval)`, actor, team, ago)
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

// The issue's done criterion: a worker in the manifest without a binding gets 403.
func TestRealPostgresClaimWithoutBindingIs403(t *testing.T) {
	e := newBindingEnv(t)
	e.queueRun("team-a", "s1", time.Hour)
	if code, _ := e.claim(tok(1)); code != http.StatusForbidden {
		t.Fatalf("claim without binding: %d, want 403", code)
	}
	// The route check and Claim's own check are separate guards: Claim refuses on its own.
	_, err := e.db.Claim(context.Background(), runtimeID, tok(2), time.Minute)
	if ae, ok := errors.AsType[*apiError](err); !ok || ae.code != http.StatusForbidden {
		t.Fatalf("db.Claim without binding: %v, want 403", err)
	}
}
