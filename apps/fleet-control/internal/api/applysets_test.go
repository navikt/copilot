package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

// Fake numbers: the repo is public. ciToken mints repository_id 123 under owner 11848947.
const (
	ciRepo    = 123
	ciOrg     = 11848947
	otherRepo = 999
)

// newApplySetEnv is newApisEnv with fleet-ci configured, so applysets is mounted over a real database.
func newApplySetEnv(t *testing.T) *apisEnv {
	t.Helper()
	db := openTestDB(t)
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := newServer()
	s.cluster, s.operatorTeam = "dev-gcp", "platform"
	s.githubOrgID = ciOrg
	s.ci, _ = testCIVerifier(t)
	s.store.Store(&storeBox{db})
	a := testAuthz(t)
	if err := a.WithFleetCI(fleetCIID); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.routes(a, adminID, apisTeams, nil))
	t.Cleanup(ts.Close)
	return &apisEnv{t: t, db: db, srv: s, url: ts.URL}
}

// boundBinding proposes ns/name for repo and has a second team member approve it.
func (e *apisEnv) boundBinding(ns, name string, repo int64) {
	e.t.Helper()
	pair := map[string][2]string{"team-a": {"A111111", "A222222"}, "team-b": {"B444444", "B555555"}}[ns]
	e.want(http.StatusCreated, "POST", nsBase+ns+"/repositorybindings", person(pair[0]), bindingJSON(ns, name, repo, ciOrg))
	e.want(http.StatusOK, "POST", nsBase+ns+"/repositorybindings/"+name+"/approval", person(pair[1]), `{"generation":1}`)
}

const ciSHA = "0123456789abcdef0123456789abcdef01234567"

// applyBody declares ns/name and sends one MCPServer, svc, in ns.
func applyBody(ns, name string) string {
	return applySetJSON(ciSHA, ns, name, readServerJSON(ns, "svc", "", "", "t1"))
}

func applySetJSON(sha, ns, name string, objs ...string) string {
	return `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","spec":{"repositoryID":123,"sha":"` + sha + `",
		"declaration":{"apiVersion":"fleet.nav.no/v1alpha1","kind":"RepositoryBinding","metadata":{"namespace":"` + ns + `","name":"` + name + `"},
		"source":{"path":".nais/fleet/repositorybinding.yaml","blob":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},"objects":[` + strings.Join(objs, ",") + `]}}`
}

// applyBinding is the #3597 part of the apply transaction (lock, re-authorise, first verification) with
// effects in place of the objects, for tests that probe it alone.
func (d *DB) applyBinding(ctx context.Context, c caller, gh *auth.GitHubClaims, uid, requestID string,
	effects func(context.Context, pgx.Tx, bindingRow) error) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if err := startApplyTx(ctx, tx); err != nil {
			return err
		}
		b, err := lockBindingForApply(ctx, tx, gh, uid)
		if err != nil {
			return err
		}
		if err := verifyDeclaration(ctx, tx, c, gh, b, requestID); err != nil {
			return err
		}
		return effects(ctx, tx, b)
	})
}

var iatSeq sync.Map // *apisEnv -> *atomic.Int64

// nextIAT gives each token of one env a strictly larger iat, inside the verifier's window.
func (e *apisEnv) nextIAT() int64 {
	v, _ := iatSeq.LoadOrStore(e, new(atomic.Int64))
	n := v.(*atomic.Int64)
	n.CompareAndSwap(0, time.Now().Unix()-240)
	return n.Add(1)
}

var jtiSeq atomic.Int64

// postApply sends body as fleet-ci with a fresh GitHub token changed by mut; returns code and reason.
func (e *apisEnv) postApply(body string, mut func(map[string]any)) (code int, reason string) {
	code, reason, _ = e.postApplyRaw(body, mut)
	return code, reason
}

func (e *apisEnv) postApplyRaw(body string, mut func(map[string]any)) (int, string, string) {
	e.t.Helper()
	code, reason, raw, _ := e.postApplyResp(body, mut)
	return code, reason, raw
}

func (e *apisEnv) postApplyResp(body string, mut func(map[string]any)) (int, string, string, http.Header) {
	e.t.Helper()
	return e.postApplyQuery("", body, mut)
}

// postApplyQuery is postApplyResp with a raw query string appended to the path.
func (e *apisEnv) postApplyQuery(query, body string, mut func(map[string]any)) (int, string, string, http.Header) {
	e.t.Helper()
	jti := fmt.Sprintf("apply-%d", jtiSeq.Add(1))
	req, _ := http.NewRequest(http.MethodPost, e.url+applySetsPath+query, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+ciEntra)
	iat := e.nextIAT()
	req.Header.Set("X-Fleet-GitHub-Token", ciToken(jti, func(c map[string]any) {
		c["iat"] = iat
		if mut != nil {
			mut(c)
		}
	}))
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // httptest server URL
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var st struct{ Reason string }
	_ = json.Unmarshal(raw, &st)
	return resp.StatusCode, st.Reason, string(raw), resp.Header
}

func (e *apisEnv) wantApply(code int, reason, body string, mut func(map[string]any)) {
	e.t.Helper()
	if gotCode, gotReason := e.postApply(body, mut); gotCode != code || gotReason != reason {
		e.t.Errorf("apply: %d %s, want %d %s", gotCode, gotReason, code, reason)
	}
}

func (e *apisEnv) verifiedAt(ns, name string) *time.Time {
	e.t.Helper()
	var at *time.Time
	if err := e.db.pool.QueryRow(context.Background(), `SELECT declaration_verified_at FROM repository_bindings WHERE namespace = $1 AND name = $2`, ns, name).Scan(&at); err != nil {
		e.t.Fatal(err)
	}
	return at
}

func ciClaims(mut func(*auth.GitHubClaims)) *auth.GitHubClaims {
	c := &auth.GitHubClaims{RepositoryID: ciRepo, RepositoryOwnerID: ciOrg, Ref: "refs/heads/main", RefProtected: true, EventName: "push",
		SHA: "0123456789abcdef0123456789abcdef01234567", RunID: "1", ActorID: 4242}
	if mut != nil {
		mut(c)
	}
	return c
}

var ciCaller = caller{Kind: "Application", Ident: "fleet-ci", Azp: fleetCIID, CI: true}

func commit(context.Context, pgx.Tx, bindingRow) error { return nil }

func decl(ns, name string) *declaration {
	d := &declaration{APIVersion: apiGroupVersion, Kind: bindingKind}
	d.Metadata.Namespace, d.Metadata.Name = ns, name
	return d
}

// A4: the token's ids pick the bindings, the declaration only chooses among them.
func TestRealPostgresApplySetResolution(t *testing.T) {
	e := newApplySetEnv(t)

	// No binding at all: 404.
	e.wantApply(http.StatusNotFound, ReasonNotFound, applyBody("team-a", "app"), nil)

	// Guard 1: the declaration names team-b's binding of another repository; the token's repository decides.
	e.boundBinding("team-a", "app", ciRepo)
	e.boundBinding("team-b", "other", otherRepo)
	e.wantApply(http.StatusForbidden, ReasonDeclarationMismatch, applyBody("team-b", "other"), nil)

	// A4b and A4c.
	e.wantApply(http.StatusForbidden, ReasonDeclarationMissing, declBody("null"), nil)
	e.wantApply(http.StatusForbidden, ReasonDeclarationMismatch, applyBody("team-a", "nope"), nil)

	// Every check passes: the object is stored and the binding verified.
	e.wantApply(http.StatusCreated, "", applyBody("team-a", "app"), nil)
	if e.verifiedAt("team-a", "app") == nil {
		t.Error("a committed apply did not verify the binding")
	}

	// Revoked only: 403, not 404.
	e.want(http.StatusOK, "POST", nsBase+"team-a/repositorybindings/app/revocation", person("A111111"), `{"reason":"moved"}`)
	e.wantApply(http.StatusForbidden, ReasonForbidden, applyBody("team-a", "app"), nil)
}

// Q2: the default branch, protected; else 403 BranchNotProtected.
func TestRealPostgresApplySetBranch(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	body := applyBody("team-a", "app")
	e.wantApply(http.StatusForbidden, ReasonBranchNotProtected, body, func(c map[string]any) { c["ref_protected"] = "false" })
	e.wantApply(http.StatusForbidden, ReasonBranchNotProtected, body, func(c map[string]any) { c["ref"] = "refs/heads/feature" })
	e.wantApply(http.StatusCreated, "", body, nil)
}

// B2 reads the branch from the locked row: a change after resolution is refused.
func TestRealPostgresApplySetBranchFromLockedRow(t *testing.T) {
	e := newApplySetEnv(t)
	ctx := context.Background()
	e.boundBinding("team-a", "app", ciRepo)
	gh := ciClaims(nil)
	b, err := e.db.resolveBinding(ctx, gh, decl("team-a", "app"))
	if err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE repository_bindings SET default_branch = 'release' WHERE namespace = 'team-a' AND name = 'app'`)
	var se *statusError
	if err := e.db.applyBinding(ctx, ciCaller, gh, b.Metadata.UID, "req-1", commit); !errors.As(err, &se) || se.reason != ReasonBranchNotProtected {
		t.Fatalf("branch changed after resolution: %v", err)
	}
	if e.verifiedAt("team-a", "app") != nil {
		t.Error("refused apply verified the binding")
	}
}

// A binding is never edited, so another default branch is a new proposal: unapproved, it selects nothing.
func TestRealPostgresApplySetDefaultBranchNeedsApproval(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	rel := func(c map[string]any) { c["ref"] = "refs/heads/release" }
	e.wantApply(http.StatusForbidden, ReasonBranchNotProtected, applyBody("team-a", "app"), rel)
	e.want(http.StatusOK, "POST", nsBase+"team-a/repositorybindings/app/revocation", person("A111111"), `{"reason":"branch"}`)
	e.want(http.StatusCreated, "POST", nsBase+"team-a/repositorybindings", person("A111111"),
		strings.Replace(bindingJSON("team-a", "rel", ciRepo, ciOrg), `"namespace":"team-a"}}`, `"namespace":"team-a","defaultBranch":"release"}}`, 1))
	e.wantApply(http.StatusForbidden, ReasonDeclarationMismatch, applyBody("team-a", "rel"), rel)
	e.want(http.StatusOK, "POST", nsBase+"team-a/repositorybindings/rel/approval", person("A222222"), `{"generation":1}`)
	e.wantApply(http.StatusCreated, "", applyBody("team-a", "rel"), rel)
	e.wantReason(http.StatusMethodNotAllowed, ReasonMethodNotAllowed, "PUT", nsBase+"team-a/repositorybindings/rel", person("A111111"), "{}")
	b := decodeBinding(t, e.want(http.StatusOK, "GET", nsBase+"team-a/repositorybindings/app", person("A111111"), ""))
	if b.Spec.DefaultBranch != "main" {
		t.Errorf("default branch when not given: %q", b.Spec.DefaultBranch)
	}
	e.wantReason(http.StatusUnprocessableEntity, ReasonInvalid, "POST", nsBase+"team-b/repositorybindings", person("B444444"),
		strings.Replace(bindingJSON("team-b", "bad", ciRepo, ciOrg), `"namespace":"team-b"}}`, `"namespace":"team-b","defaultBranch":"a/../b"}}`, 1))
}

// Two approved, unverified bindings for one repository: the declared one verifies, the other is untouched.
// A failing apply keeps nothing.
func TestRealPostgresApplySetDeclaredBindingVerifies(t *testing.T) {
	e := newApplySetEnv(t)
	ctx := context.Background()
	e.boundBinding("team-a", "app", ciRepo)
	e.boundBinding("team-b", "app", ciRepo)
	gh := ciClaims(nil)
	b, err := e.db.resolveBinding(ctx, gh, decl("team-b", "app"))
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("third object refused")
	if err := e.db.applyBinding(ctx, ciCaller, gh, b.Metadata.UID, "req-1", func(context.Context, pgx.Tx, bindingRow) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("failing apply: %v", err)
	}
	var audits int
	_ = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action = 'binding_declaration_verified'`).Scan(&audits)
	if e.verifiedAt("team-b", "app") != nil || audits != 0 {
		t.Fatalf("failing apply kept the slot or its audit (%d)", audits)
	}
	if err := e.db.applyBinding(ctx, ciCaller, gh, b.Metadata.UID, "req-1", commit); err != nil {
		t.Fatal(err)
	}
	if e.verifiedAt("team-b", "app") == nil || e.verifiedAt("team-a", "app") != nil {
		t.Fatal("the declared binding must verify and the other stay unverified")
	}
	_ = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action = 'binding_declaration_verified' AND detail->>'ci_actor_id' = '4242'`).Scan(&audits)
	if audits != 1 {
		t.Errorf("verification audits: %d", audits)
	}
}

// Two teams' first applies at once: one takes the slot, the other gets 409 and keeps nothing.
func TestRealPostgresApplySetSlotRace(t *testing.T) {
	e := newApplySetEnv(t)
	ctx := context.Background()
	e.boundBinding("team-a", "app", ciRepo)
	e.boundBinding("team-b", "app", ciRepo)
	gh := ciClaims(nil)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, ns := range []string{"team-a", "team-b"} {
		b, err := e.db.resolveBinding(ctx, gh, decl(ns, "app"))
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			errs[i] = e.db.applyBinding(ctx, ciCaller, gh, b.Metadata.UID, "req-1", func(context.Context, pgx.Tx, bindingRow) error {
				time.Sleep(200 * time.Millisecond)
				return nil
			})
		})
	}
	wg.Wait()
	ok, lost := 0, 0
	for _, err := range errs {
		var se *statusError
		switch {
		case err == nil:
			ok++
		case errors.As(err, &se) && se.reason == ReasonRepositoryAlreadyBound && se.code == http.StatusConflict:
			lost++
		default:
			t.Fatalf("race: %v", err)
		}
	}
	var verified int
	_ = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM repository_bindings WHERE declaration_verified_at IS NOT NULL`).Scan(&verified)
	if ok != 1 || lost != 1 || verified != 1 {
		t.Fatalf("race: %d won, %d lost, %d verified", ok, lost, verified)
	}
}

func declBody(d string) string {
	return `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","spec":{"repositoryID":123,"sha":"` + ciSHA + `","declaration":` + d + `,"objects":[` + readServerJSON("team-a", "svc", "", "", "t1") + `]}}`
}

// A null declaration is missing (403); one that is there but malformed is 422.
func TestRealPostgresApplySetDeclarationShape(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.wantApply(http.StatusForbidden, ReasonDeclarationMissing, declBody("null"), nil)
	for _, d := range []string{
		`{"apiVersion":"v1","kind":"RepositoryBinding","metadata":{"namespace":"team-a","name":"app"}}`,
		`{"apiVersion":"fleet.nav.no/v1alpha1","kind":"MCPServer","metadata":{"namespace":"team-a","name":"app"}}`,
		`{"apiVersion":"fleet.nav.no/v1alpha1","kind":"RepositoryBinding","metadata":{"namespace":"","name":"app"}}`,
		`{"apiVersion":"fleet.nav.no/v1alpha1","kind":"RepositoryBinding","metadata":{"namespace":"team-a"}}`,
	} {
		e.wantApply(http.StatusUnprocessableEntity, ReasonInvalid, declBody(d), nil)
	}
}

// A binding of the same repository id under another owner is not this repository: 404, and the answer is the
// same whether the declaration names that binding or an invented one.
func TestRealPostgresApplySetOtherOwner404(t *testing.T) {
	e := newApplySetEnv(t)
	e.exec(`INSERT INTO repository_bindings (namespace, name, repository_id, repository_owner_id, proposed_by, proposed_by_oid,
		approved_by, approved_by_oid, approved_generation, approved_at)
		VALUES ('team-b', 'app', 123, 5555, 'B444444', '00000000-0000-4000-8000-000000000001', 'B555555', '00000000-0000-4000-8000-000000000002', 1, now())`)
	c1, r1, b1 := e.postApplyRaw(applyBody("team-b", "app"), nil)
	c2, _, b2 := e.postApplyRaw(applyBody("team-x", "invented"), nil)
	if c1 != http.StatusNotFound || r1 != ReasonNotFound || c1 != c2 || b1 != b2 {
		t.Fatalf("foreign binding %d %s, invented %d %s", c1, b1, c2, b2)
	}
}

// The audit row names the binding, the run and fleet-ci's request id.
func TestRealPostgresApplySetAuditDetail(t *testing.T) {
	e := newApplySetEnv(t)
	ctx := context.Background()
	e.boundBinding("team-a", "app", ciRepo)
	gh := ciClaims(func(c *auth.GitHubClaims) { c.RunAttempt = "2" })
	b, err := e.db.resolveBinding(ctx, gh, decl("team-a", "app"))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.applyBinding(ctx, ciCaller, gh, b.Metadata.UID, "req-1", commit); err != nil {
		t.Fatal(err)
	}
	var uid, req, attempt string
	if err := e.db.pool.QueryRow(ctx, `SELECT detail->>'binding_uid', detail->>'request_id', detail->>'run_attempt' FROM audit_events
		WHERE action = 'binding_declaration_verified'`).Scan(&uid, &req, &attempt); err != nil {
		t.Fatal(err)
	}
	if uid != b.Metadata.UID || req != "req-1" || attempt != "2" {
		t.Errorf("audit detail: %q %q %q", uid, req, attempt)
	}
}

// The verification must update exactly the locked row; anything else rolls back without an audit row.
func TestRealPostgresVerifyDeclarationRowsAffected(t *testing.T) {
	e := newApplySetEnv(t)
	ctx := context.Background()
	var b bindingRow
	b.Metadata.UID = "00000000-0000-4000-8000-0000000000ff"
	err := pgx.BeginFunc(ctx, e.db.pool, func(tx pgx.Tx) error { return verifyDeclaration(ctx, tx, ciCaller, ciClaims(nil), b, "") })
	var n int
	_ = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action = 'binding_declaration_verified'`).Scan(&n)
	if err == nil || n != 0 {
		t.Fatalf("verify of no row: %v, %d audit rows", err, n)
	}
}

// verifiedBinding binds team-a/app and takes its slot, so later applies only lock the row.
func verifiedBinding(t *testing.T, e *apisEnv) string {
	t.Helper()
	e.boundBinding("team-a", "app", ciRepo)
	b, err := e.db.resolveBinding(context.Background(), ciClaims(nil), decl("team-a", "app"))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.applyBinding(context.Background(), ciCaller, ciClaims(nil), b.Metadata.UID, "", commit); err != nil {
		t.Fatal(err)
	}
	return b.Metadata.UID
}

// FOR UPDATE holds the binding for the whole apply: another transaction cannot lock it until the apply ends.
func TestRealPostgresApplySetHoldsBindingLock(t *testing.T) {
	e := newApplySetEnv(t)
	ctx := context.Background()
	uid := verifiedBinding(t, e)
	inside, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	done := func() { once.Do(func() { close(release) }) }
	defer done()
	applied := make(chan error, 1)
	go func() {
		applied <- e.db.applyBinding(ctx, ciCaller, ciClaims(nil), uid, "", func(context.Context, pgx.Tx, bindingRow) error {
			close(inside)
			<-release
			return nil
		})
	}()
	select {
	case <-inside:
	case err := <-applied:
		t.Fatalf("apply ended before its effects: %v", err)
	}
	probe := func() error {
		return pgx.BeginFunc(ctx, e.db.pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `SELECT 1 FROM repository_bindings WHERE uid = $1::uuid FOR UPDATE NOWAIT`, uid)
			return err
		})
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](probe()); !ok || pgErr.Code != "55P03" {
		t.Fatal("the binding was not locked while the apply ran")
	}
	done()
	if err := <-applied; err != nil {
		t.Fatal(err)
	}
	if err := probe(); err != nil {
		t.Fatalf("lock after the apply: %v", err)
	}
}

// A binding held longer than the lock timeout answers 503, not a hung request.
func TestRealPostgresApplySetLockTimeout(t *testing.T) {
	e := newApplySetEnv(t)
	ctx := context.Background()
	uid := verifiedBinding(t, e)
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT 1 FROM repository_bindings WHERE uid = $1::uuid FOR UPDATE`, uid); err != nil {
		t.Fatal(err)
	}
	var se *statusError
	actx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err = e.db.applyBinding(actx, ciCaller, ciClaims(nil), uid, "", commit)
	if !errors.As(err, &se) || se.code != http.StatusServiceUnavailable {
		t.Fatalf("held binding: %v", err)
	}
}
