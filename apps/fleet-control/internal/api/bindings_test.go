package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// Fake numbers: the repo is public.
const testOrgID = 9000001

func bindingJSON(ns, name string, repoID, ownerID int64) string {
	return fmt.Sprintf(`{"apiVersion":%q,"kind":"RepositoryBinding","metadata":{"name":%q,"namespace":%q},
		"spec":{"repositoryID":%d,"repositoryOwnerID":%d,"namespace":%q}}`,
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

func newRepoBindingEnv(t *testing.T) *apisEnv {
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
	e := newRepoBindingEnv(t)
	base := nsBase + "team-a/repositorybindings"
	a1, a2, b4 := person("A111111"), person("A222222"), person("B444444")

	b := decodeBinding(t, e.want(http.StatusCreated, "POST", base, a1, bindingJSON("team-a", "app", 101, testOrgID)))
	if c := condOfV1(b.Status.Conditions, "Approved"); c.Status != "False" || c.Reason != "AwaitingApproval" || b.Metadata.Generation != 1 || b.Status.DeclarationVerifiedAt != nil {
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
	if c := condOfV1(b.Status.Conditions, "Approved"); c.Status != "True" || c.ObservedGeneration != 1 {
		t.Fatalf("approved binding: %+v", b)
	}
	e.wantReason(http.StatusConflict, ReasonAlreadyGranted, "POST", base+"/app/approval", a2, `{"generation":1}`)

	// One live binding per repository id and team. Another team may hold its
	// own unverified one, and cannot learn of team-a's.
	e.want(http.StatusCreated, "POST", nsBase+"team-b/repositorybindings", b4, bindingJSON("team-b", "app", 101, testOrgID))
	e.wantReason(http.StatusConflict, ReasonRepositoryAlreadyBound, "POST", base, a2, bindingJSON("team-a", "app2", 101, testOrgID))
	var bl struct{ Items []RepositoryBinding }
	_ = json.Unmarshal([]byte(e.want(http.StatusOK, "GET", nsBase+"team-b/repositorybindings", b4, "")), &bl)
	if len(bl.Items) != 1 || bl.Items[0].Metadata.Namespace != "team-b" {
		t.Fatalf("team-b list shows other namespaces: %+v", bl)
	}
	e.wantReason(http.StatusConflict, ReasonAlreadyExists, "POST", base, a2, bindingJSON("team-a", "app", 103, testOrgID))

	e.wantReason(http.StatusUnprocessableEntity, ReasonInvalid, "POST", base+"/app/revocation", a1, `{}`)
	e.wantReason(http.StatusUnprocessableEntity, ReasonInvalid, "POST", base+"/app/revocation", a1, fmt.Sprintf(`{"reason":%q}`, strings.Repeat("x", 501)))
	e.want(http.StatusOK, "POST", base+"/app/revocation", a1, `{"reason":"repo moved"}`)
	b = decodeBinding(t, e.want(http.StatusOK, "GET", base+"/app", a2, ""))
	if c := condOfV1(b.Status.Conditions, "Approved"); c.Status != "False" || c.Reason != "Revoked" || b.Status.RevokedAt == nil {
		t.Fatalf("revoked binding still reads as live: %+v", b)
	}
	e.wantReason(http.StatusConflict, ReasonGenerationRevoked, "POST", base+"/app/approval", a2, `{"generation":1}`)
	e.wantReason(http.StatusConflict, ReasonGenerationRevoked, "POST", base+"/app/revocation", a2, `{"reason":"again"}`)

	// Revoked frees the repository id for the team.
	e.want(http.StatusCreated, "POST", base, a2, bindingJSON("team-a", "app2", 101, testOrgID))

	if n := bindingAudits(t, e, "team-a", "app"); n != 3 {
		t.Fatalf("want 3 audit rows (proposed, approved, revoked), got %d", n)
	}
	var list struct{ Items []RepositoryBinding }
	_ = json.Unmarshal([]byte(e.want(http.StatusOK, "GET", base, a2, "")), &list)
	if len(list.Items) != 2 {
		t.Fatalf("list: %+v", list)
	}
	e.noOidLeak()
}

func TestRealPostgresRepositoryBindingOwnerID(t *testing.T) {
	e := newRepoBindingEnv(t)
	base := nsBase + "team-a/repositorybindings"
	e.wantReason(http.StatusUnprocessableEntity, ReasonInvalid, "POST", base, person("A111111"), bindingJSON("team-a", "app", 101, 42))
	e.wantReason(http.StatusUnprocessableEntity, ReasonInvalid, "POST", base, person("A111111"), `{"apiVersion":"`+apiGroupVersion+`","kind":"RepositoryBinding","metadata":{"name":"app","namespace":"team-a"},
		"spec":{"repositoryID":101,"repositoryOwnerID":9000001,"namespace":"team-b"}}`)
	e.srv.githubOrgID = 0
	e.wantReason(http.StatusServiceUnavailable, ReasonServiceUnavailable, "POST", base, person("A111111"), bindingJSON("team-a", "app", 101, testOrgID))
}

func TestRealPostgresRepositoryBindingAppToken401(t *testing.T) {
	e := newRepoBindingEnv(t)
	app := `claims:{"idtyp":"app","azp":"` + adminID + `","oid":"` + testOid("A111111") + `"}`
	base := nsBase + "team-a/repositorybindings"
	for _, rt := range [][2]string{{"GET", base}, {"POST", base}, {"GET", base + "/app"}, {"POST", base + "/app/approval"}, {"POST", base + "/app/revocation"}, {"PUT", base + "/app"}, {"DELETE", base + "/app"}} {
		e.wantReason(http.StatusUnauthorized, ReasonPersonTokenRequired, rt[0], rt[1], app, bindingJSON("team-a", "app", 101, testOrgID))
	}
	// The other /apis routes answer the same.
	e.wantReason(http.StatusUnauthorized, ReasonPersonTokenRequired, "GET", nsBase+"team-a/mcpservers", app, "")
}

// The audit row is written in the binding's transaction: when it fails, the
// binding is not there either.
func TestRealPostgresRepositoryBindingAuditInTx(t *testing.T) {
	e := newRepoBindingEnv(t)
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

func TestRealPostgresRepositoryBindingInputs(t *testing.T) {
	e := newRepoBindingEnv(t)
	base := nsBase + "team-a/repositorybindings"
	a1, a2 := person("A111111"), person("A222222")
	e.wantReason(http.StatusBadRequest, ReasonBadRequest, "POST", base, a1, `{not json`)
	for _, body := range []string{
		strings.Replace(bindingJSON("team-a", "app", 101, testOrgID), `"namespace":"team-a"}}`, `"namespace":"team-a","extra":1}}`, 1),
		strings.Replace(bindingJSON("team-a", "app", 101, testOrgID), `"repositoryID":101`, `"repositoryID":"101"`, 1),
		strings.Replace(bindingJSON("team-a", "app", 101, testOrgID), `"kind":"RepositoryBinding"`, `"kind":"MCPServer"`, 1),
		strings.Replace(bindingJSON("team-a", "app", 101, testOrgID), `"name":"app","namespace":"team-a"`, `"name":"app","namespace":"team-b"`, 1),
		bindingJSON("team-a", "app", 0, testOrgID),
		bindingJSON("team-a", "app", -1, testOrgID),
	} {
		e.wantReason(http.StatusUnprocessableEntity, ReasonInvalid, "POST", base, a1, body)
	}
	// A status sent by the client is ignored.
	withStatus := strings.TrimSuffix(bindingJSON("team-a", "app", 101, testOrgID), "}") + `,"status":{"declarationVerifiedAt":"2026-01-01T00:00:00Z"}}`
	wantNullDecl(t, e.want(http.StatusCreated, "POST", base, a1, withStatus))
	for _, g := range []string{`{}`, `{"generation":null}`, `{"generation":0}`, `{"generation":-1}`} {
		e.wantReason(http.StatusUnprocessableEntity, ReasonInvalid, "POST", base+"/app/approval", a2, g)
	}
	e.wantReason(http.StatusMethodNotAllowed, ReasonMethodNotAllowed, "PUT", base+"/app", a1, withStatus)
	wantNullDecl(t, e.want(http.StatusOK, "POST", base+"/app/approval", a2, `{"generation":1}`))
	wantNullDecl(t, e.want(http.StatusOK, "POST", base+"/app/revocation", a1, `{"reason":"done"}`))
	// A person's OBO token from another app is refused.
	if code, _ := e.do("GET", base, "user:55555555-5555-5555-5555-555555555555:A111111", ""); code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("delegated token from another app: %d", code)
	}
}

func wantNullDecl(t *testing.T, body string) {
	t.Helper()
	var raw struct {
		Status map[string]json.RawMessage `json:"status"`
	}
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatal(err)
	}
	if v, ok := raw.Status["declarationVerifiedAt"]; !ok || string(v) != "null" {
		t.Fatalf("declarationVerifiedAt must be null: %s", body)
	}
}

func TestRealPostgresRepositoryBindingApprovalRechecksOrg(t *testing.T) {
	e := newRepoBindingEnv(t)
	base := nsBase + "team-a/repositorybindings"
	e.want(http.StatusCreated, "POST", base, person("A111111"), bindingJSON("team-a", "app", 101, testOrgID))
	e.srv.githubOrgID = 0
	e.wantReason(http.StatusServiceUnavailable, ReasonServiceUnavailable, "POST", base+"/app/approval", person("A222222"), `{"generation":1}`)
	e.srv.githubOrgID = testOrgID + 1
	e.wantReason(http.StatusUnprocessableEntity, ReasonInvalid, "POST", base+"/app/approval", person("A222222"), `{"generation":1}`)
	// Revocation needs no org id.
	e.srv.githubOrgID = 0
	e.want(http.StatusOK, "POST", base+"/app/revocation", person("A111111"), `{"reason":"moved"}`)
}

func failAudit(t *testing.T, e *apisEnv, action string) {
	t.Helper()
	if _, err := e.db.pool.Exec(context.Background(), `CREATE FUNCTION fail_audit_`+action+`() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.action = '`+action+`' THEN RAISE EXCEPTION 'audit refused'; END IF; RETURN NEW; END $$;
		CREATE TRIGGER fail_audit_`+action+` BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION fail_audit_`+action+`()`); err != nil {
		t.Fatal(err)
	}
}

func TestRealPostgresRepositoryBindingAuditFailureLeavesState(t *testing.T) {
	e := newRepoBindingEnv(t)
	base := nsBase + "team-a/repositorybindings"
	before := decodeBinding(t, e.want(http.StatusCreated, "POST", base, person("A111111"), bindingJSON("team-a", "app", 101, testOrgID)))
	failAudit(t, e, "repository_binding_approved")
	failAudit(t, e, "repository_binding_revoked")
	if code, _ := e.do("POST", base+"/app/approval", person("A222222"), `{"generation":1}`); code < 500 {
		t.Fatalf("approval without audit: %d", code)
	}
	if code, _ := e.do("POST", base+"/app/revocation", person("A222222"), `{"reason":"x"}`); code < 500 {
		t.Fatalf("revocation without audit: %d", code)
	}
	after := decodeBinding(t, e.want(http.StatusOK, "GET", base+"/app", person("A222222"), ""))
	if after.Metadata.ResourceVersion != before.Metadata.ResourceVersion || condOfV1(after.Status.Conditions, "Approved").Reason != "AwaitingApproval" {
		t.Fatalf("state changed without audit: before %+v after %+v", before, after)
	}
}

func TestRealPostgresRepositoryBindingConcurrent(t *testing.T) {
	e := newRepoBindingEnv(t)
	base := nsBase + "team-a/repositorybindings"
	race := func(a, b func() int) (int, int) {
		var wg sync.WaitGroup
		var ca, cb int
		wg.Add(2)
		go func() { defer wg.Done(); ca = a() }()
		go func() { defer wg.Done(); cb = b() }()
		wg.Wait()
		return ca, cb
	}
	approve := func(name string) func() int {
		return func() int {
			c, _ := e.do("POST", base+"/"+name+"/approval", person("A222222"), `{"generation":1}`)
			return c
		}
	}
	revoke := func(name string) func() int {
		return func() int {
			c, _ := e.do("POST", base+"/"+name+"/revocation", person("A111111"), `{"reason":"x"}`)
			return c
		}
	}

	e.want(http.StatusCreated, "POST", base, person("A111111"), bindingJSON("team-a", "one", 101, testOrgID))
	x, y := race(approve("one"), approve("one"))
	if (x != 200 || y != 409) && (x != 409 || y != 200) {
		t.Fatalf("approve/approve: %d %d", x, y)
	}
	if n := bindingAudits(t, e, "team-a", "one"); n != 2 {
		t.Fatalf("approve/approve audit rows: %d", n)
	}

	e.want(http.StatusCreated, "POST", base, person("A111111"), bindingJSON("team-a", "two", 102, testOrgID))
	ap, rv := race(approve("two"), revoke("two"))
	if rv != 200 || (ap != 200 && ap != 409) {
		t.Fatalf("approve/revoke: %d %d", ap, rv)
	}
	b := decodeBinding(t, e.want(http.StatusOK, "GET", base+"/two", person("A111111"), ""))
	if condOfV1(b.Status.Conditions, "Approved").Reason != "Revoked" {
		t.Fatalf("approve/revoke final state: %+v", b)
	}
	want := 2
	if ap == 200 {
		want = 3
	}
	if n := bindingAudits(t, e, "team-a", "two"); n != want {
		t.Fatalf("approve/revoke audit rows: %d, want %d", n, want)
	}
}

func TestRealPostgresRepositoryBindingPutDeleteGuarded(t *testing.T) {
	e := newRepoBindingEnv(t)
	path := nsBase + "team-a/repositorybindings/app"
	for _, m := range []string{"PUT", "DELETE"} {
		e.wantReason(http.StatusNotFound, ReasonNotFound, m, path, person("B444444"), "{}")
		e.wantReason(http.StatusMethodNotAllowed, ReasonMethodNotAllowed, m, path, person("A111111"), "{}")
	}
}

// #3597 sets declaration_verified_at; the index already allows one verified
// binding per repository across namespaces.
func TestRealPostgresRepositoryBindingOneVerified(t *testing.T) {
	e := newRepoBindingEnv(t)
	ctx := context.Background()
	e.want(http.StatusCreated, "POST", nsBase+"team-a/repositorybindings", person("A111111"), bindingJSON("team-a", "app", 101, testOrgID))
	e.want(http.StatusCreated, "POST", nsBase+"team-b/repositorybindings", person("B444444"), bindingJSON("team-b", "app", 101, testOrgID))
	verify := func(ns string) error {
		_, err := e.db.pool.Exec(ctx, `UPDATE repository_bindings SET declaration_verified_at = now() WHERE namespace = $1 AND name = 'app'`, ns)
		return err
	}
	if err := verify("team-a"); err != nil {
		t.Fatal(err)
	}
	if err := verify("team-b"); err == nil || !strings.Contains(err.Error(), "repository_bindings_one_verified") {
		t.Fatalf("second verified binding for the same repository: %v", err)
	}
	e.want(http.StatusOK, "POST", nsBase+"team-a/repositorybindings/app/revocation", person("A111111"), `{"reason":"moved"}`)
	if err := verify("team-b"); err != nil {
		t.Fatalf("verify after the first is revoked: %v", err)
	}
}

// Labels and annotations are not stored, so they are refused rather than dropped.
func TestRealPostgresRepositoryBindingRefusesLabels(t *testing.T) {
	e := newRepoBindingEnv(t)
	base := nsBase + "team-a/repositorybindings"
	for _, meta := range []string{`"labels":{"a":"b"}`, `"annotations":{"a":"b"}`} {
		body := strings.Replace(bindingJSON("team-a", "app", 101, testOrgID), `"namespace":"team-a"},`, `"namespace":"team-a",`+meta+`},`, 1)
		e.wantReason(http.StatusUnprocessableEntity, ReasonInvalid, "POST", base, person("A111111"), body)
	}
}

// The limit is 500 characters, as Postgres length() counts them, not bytes.
func TestReasonTextCountsCharacters(t *testing.T) {
	if _, err := reasonText(strings.Repeat("å", 500)); err != nil {
		t.Errorf("500 å refused: %v", err)
	}
	if _, err := reasonText(strings.Repeat("å", 501)); err == nil {
		t.Error("501 å accepted")
	}
}
