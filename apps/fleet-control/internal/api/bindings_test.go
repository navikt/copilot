package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

// Fake numbers: the repo is public.
const testOrgID = 9000001

func bindingJSON(ns, name string, repoID, ownerID int64) string {
	return fmt.Sprintf(`{"apiVersion":%q,"kind":"RepositoryBinding","metadata":{"name":%q,"namespace":%q},
		"spec":{"repositoryID":%d,"repositoryOwnerID":%d,"workflowPath":".github/workflows/fleet.yml","namespace":%q}}`,
		apiGroupVersion, name, ns, repoID, ownerID, ns)
}

func decodeBinding(t *testing.T, body string) RepositoryBinding {
	t.Helper()
	var b RepositoryBinding
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func newBindingEnv(t *testing.T) *apisEnv {
	e := newApisEnv(t)
	e.srv.githubOrgID = testOrgID
	return e
}

func bindingAudits(t *testing.T, e *apisEnv, ns, name string) int {
	t.Helper()
	var n int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE resource_kind = 'RepositoryBinding' AND namespace = $1 AND name = $2`, ns, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRealPostgresRepositoryBindingLifecycle(t *testing.T) {
	e := newBindingEnv(t)
	base := nsBase + "team-a/repositorybindings"
	a1, a2, b4 := person("A111111"), person("A222222"), person("B444444")

	b := decodeBinding(t, e.want(http.StatusCreated, "POST", base, a1, bindingJSON("team-a", "app", 101, testOrgID)))
	if c := condOf(b.Status.Conditions, "Approved"); c.Status != "False" || c.Reason != "AwaitingApproval" || b.Metadata.Generation != 1 || b.Status.DeclarationVerifiedAt != nil {
		t.Fatalf("new binding: %+v", b)
	}

	// Non-members get 404 on every route, before any lookup.
	e.wantReason(http.StatusNotFound, ReasonNotFound, "POST", nsBase+"team-a/repositorybindings", b4, bindingJSON("team-a", "other", 102, testOrgID))
	e.wantReason(http.StatusNotFound, ReasonNotFound, "GET", base, b4, "")
	e.wantReason(http.StatusNotFound, ReasonNotFound, "GET", base+"/app", b4, "")
	e.wantReason(http.StatusNotFound, ReasonNotFound, "POST", base+"/app/approval", b4, `{"generation":1}`)
	e.wantReason(http.StatusNotFound, ReasonNotFound, "POST", base+"/app/revocation", b4, `{"reason":"x"}`)

	// Four eyes by oid: the proposer's oid under another NAVident is still the proposer.
	e.wantReason(http.StatusForbidden, ReasonSelfApproval, "POST", base+"/app/approval", a1, `{"generation":1}`)
	e.wantReason(http.StatusForbidden, ReasonSelfApproval, "POST", base+"/app/approval", "user:"+adminID+":A222222:A222222:"+testOid("A111111"), `{"generation":1}`)
	e.wantReason(http.StatusConflict, ReasonGenerationNotPending, "POST", base+"/app/approval", a2, `{"generation":2}`)

	b = decodeBinding(t, e.want(http.StatusOK, "POST", base+"/app/approval", a2, `{"generation":1}`))
	if c := condOf(b.Status.Conditions, "Approved"); c.Status != "True" || c.ObservedGeneration != 1 {
		t.Fatalf("approved binding: %+v", b)
	}
	e.wantReason(http.StatusConflict, ReasonAlreadyGranted, "POST", base+"/app/approval", a2, `{"generation":1}`)

	// One live binding per repository id, in any namespace.
	e.wantReason(http.StatusConflict, ReasonRepositoryAlreadyBound, "POST", nsBase+"team-b/repositorybindings", b4, bindingJSON("team-b", "app", 101, testOrgID))
	e.wantReason(http.StatusConflict, ReasonRepositoryAlreadyBound, "POST", base, a2, bindingJSON("team-a", "app2", 101, testOrgID))
	e.wantReason(http.StatusConflict, ReasonAlreadyExists, "POST", base, a2, bindingJSON("team-a", "app", 103, testOrgID))

	e.wantReason(http.StatusBadRequest, ReasonReasonRequired, "POST", base+"/app/revocation", a1, `{}`)
	e.want(http.StatusOK, "POST", base+"/app/revocation", a1, `{"reason":"repo moved"}`)
	b = decodeBinding(t, e.want(http.StatusOK, "GET", base+"/app", a2, ""))
	if c := condOf(b.Status.Conditions, "Approved"); c.Status != "False" || c.Reason != "Revoked" || b.Status.RevokedAt == nil {
		t.Fatalf("revoked binding still reads as live: %+v", b)
	}
	e.wantReason(http.StatusConflict, ReasonGenerationRevoked, "POST", base+"/app/approval", a2, `{"generation":1}`)
	e.wantReason(http.StatusConflict, ReasonGenerationRevoked, "POST", base+"/app/revocation", a2, `{"reason":"again"}`)

	// Revoked frees the repository id.
	e.want(http.StatusCreated, "POST", nsBase+"team-b/repositorybindings", b4, bindingJSON("team-b", "app", 101, testOrgID))

	if n := bindingAudits(t, e, "team-a", "app"); n != 3 {
		t.Fatalf("want 3 audit rows (proposed, approved, revoked), got %d", n)
	}
	var list struct{ Items []RepositoryBinding }
	_ = json.Unmarshal([]byte(e.want(http.StatusOK, "GET", base, a2, "")), &list)
	if len(list.Items) != 1 {
		t.Fatalf("list: %+v", list)
	}
	e.noOidLeak()
}

func TestRealPostgresRepositoryBindingOwnerID(t *testing.T) {
	e := newBindingEnv(t)
	base := nsBase + "team-a/repositorybindings"
	e.wantReason(http.StatusBadRequest, ReasonInvalid, "POST", base, person("A111111"), bindingJSON("team-a", "app", 101, 42))
	e.wantReason(http.StatusBadRequest, ReasonInvalid, "POST", base, person("A111111"), `{"apiVersion":"`+apiGroupVersion+`","kind":"RepositoryBinding","metadata":{"name":"app","namespace":"team-a"},
		"spec":{"repositoryID":101,"repositoryOwnerID":9000001,"workflowPath":".github/workflows/fleet.yml","namespace":"team-b"}}`)
	e.srv.githubOrgID = 0
	e.wantReason(http.StatusServiceUnavailable, ReasonServiceUnavailable, "POST", base, person("A111111"), bindingJSON("team-a", "app", 101, testOrgID))
}

func TestRealPostgresRepositoryBindingAppToken403(t *testing.T) {
	e := newBindingEnv(t)
	app := `claims:{"idtyp":"app","azp":"` + adminID + `","oid":"` + testOid("A111111") + `"}`
	base := nsBase + "team-a/repositorybindings"
	for _, rt := range [][2]string{{"GET", base}, {"POST", base}, {"GET", base + "/app"}, {"POST", base + "/app/approval"}, {"POST", base + "/app/revocation"}} {
		e.wantReason(http.StatusForbidden, ReasonPersonTokenRequired, rt[0], rt[1], app, bindingJSON("team-a", "app", 101, testOrgID))
	}
	// Existing routes keep 401 for the same token.
	e.wantReason(http.StatusUnauthorized, ReasonPersonTokenRequired, "GET", nsBase+"team-a/mcpservers", app, "")
}

// The audit row is written in the binding's transaction: when it fails, the
// binding is not there either.
func TestRealPostgresRepositoryBindingAuditInTx(t *testing.T) {
	e := newBindingEnv(t)
	ctx := context.Background()
	if _, err := e.db.pool.Exec(ctx, `CREATE FUNCTION fail_binding_audit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.resource_kind = 'RepositoryBinding' THEN RAISE EXCEPTION 'audit refused'; END IF; RETURN NEW; END $$;
		CREATE TRIGGER fail_binding_audit BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION fail_binding_audit()`); err != nil {
		t.Fatal(err)
	}
	if code, out := e.do("POST", nsBase+"team-a/repositorybindings", person("A111111"), bindingJSON("team-a", "app", 101, testOrgID)); code < 500 {
		t.Fatalf("want a server error, got %d %s", code, out)
	}
	var n int
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM repository_bindings`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("binding written without its audit row: n=%d err=%v", n, err)
	}
}
