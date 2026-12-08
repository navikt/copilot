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

func applyBody(ns, name string) string {
	return `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","spec":{"repositoryID":123,"sha":"0123456789abcdef0123456789abcdef01234567",
		"declaration":{"apiVersion":"fleet.nav.no/v1alpha1","kind":"RepositoryBinding","metadata":{"namespace":"` + ns + `","name":"` + name + `"},
		"source":{"path":".nais/fleet/repositorybinding.yaml","blob":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},"objects":[]}}`
}

var jtiSeq atomic.Int64

// postApply sends body as fleet-ci with a fresh GitHub token changed by mut; returns code and reason.
func (e *apisEnv) postApply(body string, mut func(map[string]any)) (int, string) {
	e.t.Helper()
	jti := fmt.Sprintf("apply-%d", jtiSeq.Add(1))
	req, _ := http.NewRequest(http.MethodPost, e.url+applySetsPath, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+ciEntra)
	req.Header.Set("X-Fleet-GitHub-Token", ciToken(jti, mut))
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // httptest server URL
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var st struct{ Reason string }
	_ = json.Unmarshal(raw, &st)
	return resp.StatusCode, st.Reason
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
	e.wantApply(http.StatusForbidden, ReasonDeclarationMissing, `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","spec":{"objects":[]}}`, nil)
	e.wantApply(http.StatusForbidden, ReasonDeclarationMismatch, applyBody("team-a", "nope"), nil)

	// Every check passes: still 404 until #3599, and nothing is kept.
	e.wantApply(http.StatusNotFound, ReasonNotFound, applyBody("team-a", "app"), nil)
	if at := e.verifiedAt("team-a", "app"); at != nil {
		t.Errorf("an apply that stored nothing kept the slot: %v", at)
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
	e.wantApply(http.StatusNotFound, ReasonNotFound, body, nil)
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
	if err := e.db.applyBinding(ctx, ciCaller, gh, b.Metadata.UID, commit); !errors.As(err, &se) || se.reason != ReasonBranchNotProtected {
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
	e.wantApply(http.StatusNotFound, ReasonNotFound, applyBody("team-a", "rel"), rel)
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
	if err := e.db.applyBinding(ctx, ciCaller, gh, b.Metadata.UID, func(context.Context, pgx.Tx, bindingRow) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("failing apply: %v", err)
	}
	var audits int
	_ = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action = 'binding_declaration_verified'`).Scan(&audits)
	if e.verifiedAt("team-b", "app") != nil || audits != 0 {
		t.Fatalf("failing apply kept the slot or its audit (%d)", audits)
	}
	if err := e.db.applyBinding(ctx, ciCaller, gh, b.Metadata.UID, commit); err != nil {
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
			errs[i] = e.db.applyBinding(ctx, ciCaller, gh, b.Metadata.UID, func(context.Context, pgx.Tx, bindingRow) error {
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
