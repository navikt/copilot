package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

const ciSHA2 = "1111111111111111111111111111111111111111"

func withSHA(sha string) func(map[string]any) { return func(c map[string]any) { c["sha"] = sha } }

// A2 and the core limits: each refusal is 422 before any binding is read.
func TestRealPostgresApplySetLimits(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	srv := readServerJSON("team-a", "svc", "", "", "t1")
	many := make([]string, applySetMaxObjects+1)
	for i := range many {
		many[i] = readServerJSON("team-a", fmt.Sprintf("s%d", i), "", "", "t1")
	}
	for name, body := range map[string]string{
		"empty":          applySetJSON(ciSHA, "team-a", "app"),
		"51 objects":     applySetJSON(ciSHA, "team-a", "app", many...),
		"65 KiB object":  applySetJSON(ciSHA, "team-a", "app", "{"+strings.Repeat(" ", 65<<10)+srv[1:]),
		"binding object": applySetJSON(ciSHA, "team-a", "app", `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"RepositoryBinding","metadata":{"namespace":"team-a","name":"app"}}`),
		"other kind":     applySetJSON(ciSHA, "team-a", "app", `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"AgentProfile","metadata":{"namespace":"team-a","name":"p"}}`),
		"unknown field":  applySetJSON(ciSHA, "team-a", "app", strings.Replace(srv, `"spec":{`, `"spec":{"extra":1,`, 1)),
		"unknown top":    strings.Replace(applyBody("team-a", "app"), `"spec":{`, `"extra":1,"spec":{`, 1),
		"source field":   applySetJSON(ciSHA, "team-a", "app", strings.Replace(srv, `"spec":{`, `"source":{"path":"a","x":1},"spec":{`, 1)),
		"duplicate":      applySetJSON(ciSHA, "team-a", "app", srv, srv),
		"other sha":      applySetJSON(ciSHA2, "team-a", "app", srv),
		"other repo":     strings.Replace(applyBody("team-a", "app"), `"repositoryID":123`, `"repositoryID":999`, 1),
		"reserved label": applySetJSON(ciSHA, "team-a", "app", strings.Replace(srv, `"namespace":"team-a"`, `"namespace":"team-a","labels":{"fleet.nav.no/x":"y"}`, 1)),
		"bad name":       applySetJSON(ciSHA, "team-a", "app", readServerJSON("team-a", "Bad_Name", "", "", "t1")),
	} {
		if code, reason := e.postApply(body, nil); code != http.StatusUnprocessableEntity || reason != ReasonInvalid {
			t.Errorf("%s: %d %s", name, code, reason)
		}
	}
	if n := e.count(`SELECT count(*) FROM servers`); n != 0 {
		t.Errorf("refused sets stored %d servers", n)
	}
}

// Mode comes from event_name: a pull_request token validates and writes nothing but its rate count.
func TestRealPostgresApplySetPullRequestWritesNothing(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	code, _, raw := e.postApplyRaw(applyBody("team-a", "app"), func(c map[string]any) { c["event_name"], c["ref"] = "pull_request", "refs/pull/1/merge" })
	// fleet-deploy-action's TestValidationOnlyDryRun renders the same fixture.
	fixture, err := os.ReadFile("testdata/applyset-validated.json")
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	_ = json.Unmarshal([]byte(raw), &got)
	_ = json.Unmarshal(fixture, &want)
	if code != http.StatusOK || !reflect.DeepEqual(got, want) {
		t.Fatalf("pull_request: %d %s", code, raw)
	}
	if n := e.count(`SELECT (SELECT count(*) FROM servers) + (SELECT count(*) FROM applyset_operations) + (SELECT count(*) FROM binding_apply_state)`); n != 0 || e.verifiedAt("team-a", "app") != nil {
		t.Errorf("a dry run wrote %d rows or verified the binding", n)
	}
}

// One transaction: an object refused under lock leaves no version, no slot and no state.
func TestRealPostgresApplySetAllOrNothing(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.want(http.StatusCreated, "POST", nsBase+"team-a/mcpservers", person("A111111"), readServerJSON("team-a", "zz", "", "", "t1"))
	code, _, raw := e.postApplyRaw(applySetJSON(ciSHA, "team-a", "app",
		readServerJSON("team-a", "a", "", "", "t1"), readServerJSON("team-a", "b", "", "", "t1"), readServerJSON("team-a", "zz", "", "changed", "t1")), nil)
	if code != http.StatusConflict || !strings.Contains(raw, ReasonExistsOutsideGit) {
		t.Fatalf("set with a /fleet draft: %d %s", code, raw)
	}
	if n := e.count(`SELECT count(*) FROM server_versions WHERE origin = 'ci'`); n != 0 || e.verifiedAt("team-a", "app") != nil ||
		e.count(`SELECT count(*) FROM binding_apply_state`) != 0 {
		t.Errorf("partial apply kept %d versions or the slot", n)
	}
}

// Q3: a server made in /fleet is never adopted, also once its draft has expired.
func TestRealPostgresApplySetExistsOutsideGit(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.want(http.StatusCreated, "POST", nsBase+"team-a/mcpservers", person("A111111"), readServerJSON("team-a", "svc", "", "", "t1"))
	e.exec(`UPDATE server_versions SET created_at = now() - interval '40 days'`)
	if code, _, raw := e.postApplyRaw(applyBody("team-a", "app"), nil); code != http.StatusConflict || !strings.Contains(raw, ReasonExistsOutsideGit) {
		t.Fatalf("adoption: %d %s", code, raw)
	}
}

// A person's change after the last apply is never overwritten.
func TestRealPostgresApplySetChangedOutsideGit(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.wantApply(http.StatusCreated, "", applyBody("team-a", "app"), nil)
	e.exec(`UPDATE server_versions SET created_at = now() - interval '40 days'`)
	m := decodeServer(t, e.want(http.StatusOK, "GET", nsBase+"team-a/mcpservers/svc", person("A111111"), ""))
	e.want(http.StatusOK, "PUT", nsBase+"team-a/mcpservers/svc", person("A111111"), readServerJSON("team-a", "svc", m.Metadata.ResourceVersion, "edited in fleet", "t1"))
	e.exec(`UPDATE server_versions SET created_at = now() - interval '40 days'`)
	body := applySetJSON(ciSHA2, "team-a", "app", readServerJSON("team-a", "svc", "", "new readme", "t1"))
	if code, _, raw := e.postApplyRaw(body, withSHA(ciSHA2)); code != http.StatusConflict || !strings.Contains(raw, ReasonChangedOutsideGit) {
		t.Fatalf("person change: %d %s", code, raw)
	}
}

// Idempotency: an identical retry replays, a different body under the same sha is 409, a revoked binding
// refuses the replay.
func TestRealPostgresApplySetReplay(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	body := applyBody("team-a", "app")
	c1, _, first := e.postApplyRaw(body, nil)
	c2, _, again := e.postApplyRaw(body, nil)
	var o applySetOut
	_ = json.Unmarshal([]byte(again), &o)
	if c1 != http.StatusCreated || c2 != c1 || !o.Status.Replayed || strings.TrimSpace(strings.Replace(again, `"replayed":true`, `"replayed":false`, 1)) != strings.TrimSpace(first) {
		t.Fatalf("replay: %d %s / %d %s", c1, first, c2, again)
	}
	if n := e.count(`SELECT count(*) FROM server_versions`); n != 1 {
		t.Errorf("replay made %d versions", n)
	}
	e.wantApply(http.StatusConflict, ReasonOperationConflict, applySetJSON(ciSHA, "team-a", "app", readServerJSON("team-a", "svc", "", "other", "t1")), nil)
}

// Same key at once: the advisory lock makes one apply and one replay.
func TestRealPostgresApplySetSameKeyConcurrent(t *testing.T) {
	e := newApplySetEnv(t)
	uid := verifiedBinding(t, e)
	_ = uid
	body := applyBody("team-a", "app")
	var wg sync.WaitGroup
	raws := make([]string, 2)
	codes := make([]int, 2)
	for i := range 2 {
		wg.Go(func() { codes[i], _, raws[i] = e.postApplyRaw(body, nil) })
	}
	wg.Wait()
	replays := strings.Count(raws[0]+raws[1], `"replayed":true`)
	if codes[0] != http.StatusCreated || codes[1] != http.StatusCreated || replays != 1 || e.count(`SELECT count(*) FROM server_versions`) != 1 {
		t.Fatalf("concurrent: %v %v", codes, raws)
	}
}

// iat strictly increases per binding: an older token after a newer apply is StaleRun.
func TestRealPostgresApplySetStaleRun(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	old := e.nextIAT()
	e.wantApply(http.StatusCreated, "", applyBody("team-a", "app"), nil)
	e.wantApply(http.StatusConflict, ReasonStaleRun, applySetJSON(ciSHA2, "team-a", "app", readServerJSON("team-a", "svc", "", "", "t1")),
		func(c map[string]any) { c["sha"], c["iat"] = ciSHA2, old })
}

// The kill switch is checked first: 503, and nothing but the jti is written.
// Scope ci (#3601) stops it like global, the pull_request preview included; a team switch does not.
func TestRealPostgresApplySetKillSwitch(t *testing.T) {
	for _, scope := range []string{"global", "ci"} {
		for name, mod := range map[string]func(map[string]any){"apply": nil, "preview": prToken} {
			t.Run(scope+"/"+name, func(t *testing.T) {
				e := newApplySetEnv(t)
				e.boundBinding("team-a", "app", ciRepo)
				e.exec(`INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('` + scope + `', 'test', 'op'), ('team:team-a', 'test', 'op')`)
				e.wantApply(http.StatusServiceUnavailable, ReasonKillSwitchOn, applyBody("team-a", "app"), mod)
				if n := e.count(`SELECT (SELECT count(*) FROM ci_rate) + (SELECT count(*) FROM servers)`); n != 0 {
					t.Errorf("kill switch on, %d rows written", n)
				}
				// Checked before the body is read: even a broken body gets 503.
				if code, reason := e.postApply("{", mod); code != http.StatusServiceUnavailable || reason != ReasonKillSwitchOn {
					t.Errorf("broken body with the switch on: %d %s", code, reason)
				}
				e.exec(`DELETE FROM runtime_kill_switches WHERE scope = '` + scope + `'`)
				if code, reason := e.postApply(applyBody("team-a", "app"), mod); code == http.StatusServiceUnavailable {
					t.Errorf("a team switch alone stopped applysets: %d %s", code, reason)
				}
			})
		}
	}
}

// Per binding per hour, shared in Postgres: over the limit 429 with Retry-After.
func TestRealPostgresApplySetRateLimit(t *testing.T) {
	e := newApplySetEnv(t)
	uid := verifiedBinding(t, e)
	e.exec(fmt.Sprintf(`INSERT INTO ci_rate VALUES ('%s', date_trunc('hour', now()), %d)`, uid, ciRatePerHour))
	code, reason, _, hdr := e.postApplyResp(applyBody("team-a", "app"), nil)
	if secs, err := strconv.Atoi(hdr.Get("Retry-After")); code != http.StatusTooManyRequests || reason != ReasonRateLimited || err != nil || secs < 1 || secs > 3601 {
		t.Fatalf("rate limited: %d %s Retry-After %q", code, reason, hdr.Get("Retry-After"))
	}
	if e.count(`SELECT count(*) FROM servers`) != 0 {
		t.Error("a rate-limited apply stored a server")
	}
}

// M1: a refused branch spends no quota, and previews have their own bucket, so neither blocks the real apply.
func TestRealPostgresApplySetQuotaOnlyForAllowedApplies(t *testing.T) {
	e := newApplySetEnv(t)
	uid := verifiedBinding(t, e)
	for range ciRatePerHour + 1 {
		e.wantApply(http.StatusForbidden, ReasonBranchNotProtected, applyBody("team-a", "app"), func(c map[string]any) { c["ref"] = "refs/heads/feature" })
	}
	e.wantApply(http.StatusForbidden, ReasonNamespaceMismatch, applySetJSON(ciSHA, "team-a", "app", readServerJSON("team-b", "svc", "", "", "t1")), nil)
	if n := e.count(`SELECT count(*) FROM ci_rate`); n != 0 {
		t.Fatalf("refused branch or namespace counted: %d rows", n)
	}
	e.exec(fmt.Sprintf(`INSERT INTO ci_rate VALUES (md5('preview:%s')::uuid, date_trunc('hour', now()), %d)`, uid, ciRatePerHour))
	e.wantApply(http.StatusTooManyRequests, ReasonRateLimited, applyBody("team-a", "app"), func(c map[string]any) { c["event_name"], c["ref"] = "pull_request", "refs/pull/1/merge" })
	e.wantApply(http.StatusCreated, "", applyBody("team-a", "app"), nil)
}

// Sources are stored with the operation; the apply audit names the run.
func TestRealPostgresApplySetSourcesAndAudit(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	srv := strings.Replace(readServerJSON("team-a", "svc", "", "", "t1"), `"spec":{`, `"source":{"path":".nais/fleet/svc.yaml","blob":"bbbb"},"spec":{`, 1)
	e.wantApply(http.StatusCreated, "", applySetJSON(ciSHA, "team-a", "app", srv), nil)
	if e.count(`SELECT count(*) FROM applyset_operations WHERE sources->1->'source'->>'blob' = 'bbbb'
		AND sources->0->>'kind' = 'RepositoryBinding' AND sources->0->'source'->>'path' = '.nais/fleet/repositorybinding.yaml'`) != 1 {
		t.Error("object or declaration source not stored")
	}
	if e.count(`SELECT count(*) FROM audit_events WHERE action = 'applyset_applied' AND detail->>'ci_actor_id' = '4242'`) != 1 {
		t.Error("no applyset_applied audit")
	}
}

// Decision 5: S7 holds for a generation that came through applysets: its submitter cannot approve it.
func TestRealPostgresApplySetSelfApproval(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	_, _, raw := e.postApplyRaw(applyBody("team-a", "app"), nil)
	var o applySetOut
	if err := json.Unmarshal([]byte(raw), &o); err != nil || len(o.Status.Results) != 1 || o.Status.Results[0].Result != outcomeAwaitingApproval {
		t.Fatalf("apply: %s", raw)
	}
	r := o.Status.Results[0]
	var by string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT submitted_by FROM server_versions`).Scan(&by); err != nil {
		t.Fatal(err)
	}
	c := caller{Ident: by, Oid: "00000000-0000-4000-8000-000000000009", Teams: []string{"platform"}}
	err := e.db.approveServer(context.Background(), c, "platform", "team-a", "svc", r.Generation, r.ContentHash)
	if se, ok := err.(*statusError); !ok || se.reason != ReasonSelfApproval {
		t.Fatalf("self-approval through applysets: %v", err)
	}
	// Q1: any eligible person in its real form approves it. Whether that person is the committer is not
	// knowable (no GitHub-to-Entra link): the accepted limit in the PR body.
	e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(r.Generation, r.ContentHash))
}

// waitForLockWait returns once another backend waits on a lock, or fails after 10 s.
func (e *apisEnv) waitForLockWait() {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for e.count(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock'`) == 0 {
		if time.Now().After(deadline) {
			e.t.Fatal("no backend waited on a lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func shaN(i int) string { return fmt.Sprintf("%040d", i) }

func (e *apisEnv) applyAt(code int, reason, sha, readme string, objs ...string) string {
	e.t.Helper()
	if objs == nil {
		objs = []string{readServerJSON("team-a", "svc", "", readme, "t1")}
	}
	gotCode, gotReason, raw := e.postApplyRaw(applySetJSON(sha, "team-a", "app", objs...), withSHA(sha))
	if gotCode != code || reason != "" && !strings.Contains(raw, reason) {
		e.t.Fatalf("apply %s: %d %s %s, want %d %s", sha[:4], gotCode, gotReason, raw, code, reason)
	}
	return raw
}

func (e *apisEnv) pending(name string) (int, string) {
	e.t.Helper()
	var gen int
	var hash string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT v.version, v.spec_hash FROM servers s JOIN server_versions v
		ON v.namespace = s.namespace AND v.name = s.name AND v.version = s.pending_version WHERE s.namespace = 'team-a' AND s.name = $1`, name).Scan(&gen, &hash); err != nil {
		e.t.Fatal(err)
	}
	return gen, hash
}

// A revoked server, or a published pointer moved in /fleet without a new generation, is a change outside Git.
// Approval of this binding's own draft is expected.
func TestRealPostgresApplySetRevokedOrRolledBack(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.applyAt(http.StatusCreated, "", shaN(1), "v1")
	gen, hash := e.pending("svc")
	e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(gen, hash))
	e.applyAt(http.StatusCreated, "", shaN(2), "v2")
	e.exec(`UPDATE servers SET published_version = 1, pending_version = NULL`)
	e.applyAt(http.StatusConflict, ReasonChangedOutsideGit, shaN(3), "v3")
	e.exec(`UPDATE servers SET status = 'revoked'`)
	e.applyAt(http.StatusConflict, ReasonChangedOutsideGit, shaN(4), "v1")
}

// CI never writes labels or annotations: a /fleet label edit survives the next apply.
func TestRealPostgresApplySetKeepsLabels(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.applyAt(http.StatusCreated, "", shaN(1), "v1")
	e.exec(`UPDATE servers SET labels = '{"owner":"person"}'`)
	srv := strings.Replace(readServerJSON("team-a", "svc", "", "v2", "t1"), `"namespace":"team-a"`, `"namespace":"team-a","labels":{"owner":"ci"}`, 1)
	e.applyAt(http.StatusCreated, "", shaN(2), "", srv)
	if e.count(`SELECT count(*) FROM servers WHERE labels = '{"owner":"person"}'`) != 1 {
		t.Error("CI overwrote a person's labels")
	}
}

// Recovery: the repo made equal to a person's published edit applies, and the next Git change is not stopped.
func TestRealPostgresApplySetRecoveryThenChange(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.applyAt(http.StatusCreated, "", shaN(1), "v1")
	e.exec(`UPDATE server_versions SET created_at = now() - interval '40 days'`)
	m := decodeServer(t, e.want(http.StatusOK, "GET", nsBase+"team-a/mcpservers/svc", person("A111111"), ""))
	e.want(http.StatusOK, "PUT", nsBase+"team-a/mcpservers/svc", person("A111111"), readServerJSON("team-a", "svc", m.Metadata.ResourceVersion, "fleet edit", "t1"))
	gen, hash := e.pending("svc")
	e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(gen, hash))
	e.applyAt(http.StatusConflict, ReasonChangedOutsideGit, shaN(2), "other")
	e.applyAt(http.StatusOK, "", shaN(3), "fleet edit")
	e.applyAt(http.StatusCreated, "", shaN(4), "next git change")
}

// Replay re-checks the binding under its lock: a revoke that holds the lock while the retry waits wins.
func TestRealPostgresApplySetReplayRevokedWhileWaiting(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	body := applyBody("team-a", "app")
	e.wantApply(http.StatusCreated, "", body, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `UPDATE repository_bindings SET revoked_at = now(), revoked_by = 'A111111', revoked_reason = 'gone' WHERE namespace = 'team-a' AND name = 'app'`); err != nil {
		t.Fatal(err)
	}
	got := make(chan [2]any, 1)
	go func() {
		code, reason := e.postApply(body, nil)
		got <- [2]any{code, reason}
	}()
	e.waitForLockWait()
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r[0] != http.StatusForbidden || r[1] != ReasonForbidden {
		t.Fatalf("replay after revoke: %v", r)
	}
}

// The kill switch is re-read under the shared lock: engaged while an apply waits, the apply is refused.
func TestRealPostgresApplySetKillSwitchWhileWaiting(t *testing.T) {
	for _, scope := range []string{"global", "ci"} {
		t.Run(scope, func(t *testing.T) { applySetKillSwitchWhileWaiting(t, scope) })
	}
}

func applySetKillSwitchWhileWaiting(t *testing.T, scope string) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ($1, 'test', 'op')`, scope); err != nil {
		t.Fatal(err)
	}
	got := make(chan [2]any, 1)
	go func() {
		code, reason := e.postApply(applyBody("team-a", "app"), nil)
		got <- [2]any{code, reason}
	}()
	e.waitForLockWait()
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// The request waited in ciRate, so it is not counted either.
	if r := <-got; r[0] != http.StatusServiceUnavailable || r[1] != ReasonKillSwitchOn || e.count(`SELECT (SELECT count(*) FROM servers) + (SELECT count(*) FROM ci_rate)`) != 0 {
		t.Fatalf("apply after the switch: %v", r)
	}
}

// A replay is refused once the token's workflow SHA has left the allow-list.
func TestRealPostgresApplySetReplayRechecksWorkflow(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	ctx := context.Background()
	body := applyBody("team-a", "app")
	run := func(ok bool) error {
		gh := ciClaims(func(c *auth.GitHubClaims) { c.IssuedAt = time.Now() })
		in, objs, err := parseApplySet([]byte(body), gh)
		if err != nil {
			t.Fatal(err)
		}
		b, err := e.db.resolveBinding(ctx, gh, in.Spec.Declaration)
		if err != nil {
			t.Fatal(err)
		}
		for i := range objs {
			if err = e.srv.validateApplyObject(b, &objs[i]); err != nil {
				t.Fatal(err)
			}
		}
		c := caller{Kind: "Application", Ident: "fleet-ci", CI: true, BindingUID: b.Metadata.UID, CIActorID: gh.ActorID}
		_, err = e.db.applyObjects(ctx, c, e.srv.operatorTeam, gh, b.Metadata.UID, "h", in.Spec.Declaration, objs, "", func() bool { return ok })
		return err
	}
	if err := run(true); err != nil {
		t.Fatal(err)
	}
	if err := run(false); !errors.Is(err, auth.ErrWorkflowNotAllowed) {
		t.Fatalf("replay with an expired workflow SHA: %v", err)
	}
}

// A batch against approvals of its own drafts: no deadlock, every request ends within the lock timeout.
func TestRealPostgresApplySetBatchVersusApproval(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	set := func(v int) []string {
		// A new tool each round escalates, so b always has a draft to approve.
		tool := fmt.Sprintf("t%d", v)
		return []string{readServerJSON("team-a", "a", "", "", tool), readServerJSON("team-a", "b", "", "", tool)}
	}
	e.applyAt(http.StatusCreated, "", shaN(0), "", set(0)...)
	for i := 1; i <= 10; i++ {
		gen, hash := e.pending("b")
		var wg sync.WaitGroup
		var applyCode, approveCode int
		wg.Go(func() {
			applyCode, _, _ = e.postApplyRaw(applySetJSON(shaN(i), "team-a", "app", set(i)...), withSHA(shaN(i)))
		})
		wg.Go(func() {
			approveCode, _ = e.do("POST", nsBase+"team-a/mcpservers/b/approval", person("P999999"), approval(gen, hash))
		})
		wg.Wait()
		if applyCode/100 != 2 || approveCode != http.StatusOK && approveCode != http.StatusConflict {
			t.Fatalf("round %d: apply %d, approve %d", i, applyCode, approveCode)
		}
	}
}

// A failure on the last insert rolls the whole set back, and no notice goes out; without it, one does.
func TestRealPostgresApplySetAuditFailureRollsBack(t *testing.T) {
	e := newApplySetEnv(t)
	var sent atomic.Int32
	slack := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	t.Cleanup(slack.Close)
	done := make(chan struct{}, 4)
	e.boundBinding("team-a", "app", ciRepo)
	e.srv.notifier = &slackNotifier{url: slack.URL, client: slack.Client(), done: func() { done <- struct{}{} }}
	wait := func(what string) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("no notice after " + what)
		}
	}
	// F181: a first version waits for the platform team in dev too; its approval is the first notice.
	e.wantApply(http.StatusCreated, "", applyBody("team-a", "app"), nil)
	srv := decodeServer(t, e.want(http.StatusOK, "GET", nsBase+"team-a/mcpservers/svc", person("A111111"), ""))
	e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(srv.Status.Pending.Generation, srv.Status.Pending.ContentHash))
	wait("the approval")
	readme := applySetJSON(ciSHA2, "team-a", "app", readServerJSON("team-a", "svc", "", "ny", "t1"))
	e.exec(`CREATE FUNCTION fail_applyset_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected'; END $$`)
	e.exec(`CREATE TRIGGER fail_applyset_audit BEFORE INSERT ON audit_events FOR EACH ROW WHEN (NEW.action = 'applyset_applied') EXECUTE FUNCTION fail_applyset_audit()`)
	e.wantApply(http.StatusServiceUnavailable, ReasonServiceUnavailable, readme, withSHA(ciSHA2))
	if n := e.count(`SELECT count(*) FROM server_versions WHERE namespace = 'team-a' AND name = 'svc'`); n != 1 {
		t.Fatalf("failed apply kept a generation: %d", n)
	}
	time.Sleep(200 * time.Millisecond)
	if sent.Load() != 1 {
		t.Fatal("a rolled-back apply sent a notice")
	}
	e.exec(`DROP TRIGGER fail_applyset_audit ON audit_events`)
	e.wantApply(http.StatusCreated, "", readme, withSHA(ciSHA2))
	wait("a committed publish")
	if sent.Load() != 2 {
		t.Fatalf("notices: %d", sent.Load())
	}
}

// Phase A refusals: another namespace 403, an oversized body 413, broken JSON 400.
func TestRealPostgresApplySetPhaseARefusals(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.wantApply(http.StatusForbidden, ReasonNamespaceMismatch, applySetJSON(ciSHA, "team-a", "app", readServerJSON("team-b", "svc", "", "", "t1")), nil)
	e.wantApply(http.StatusRequestEntityTooLarge, ReasonRequestTooLarge, applyBody("team-a", "app")+strings.Repeat(" ", applySetMaxBody), nil)
	e.wantApply(http.StatusBadRequest, ReasonBadRequest, `{"apiVersion":`, nil)
}

// Fleet-wide refusals reach CI with a fixed text; the detail, which can name another team, stays in the log.
func TestCISafeFleetWideErrors(t *testing.T) {
	err := ciSafe(stErr(http.StatusUnprocessableEntity, ReasonInvalidSnapshot, "route /x is used by team-b/secret"))
	se, ok := errors.AsType[*statusError](err)
	if !ok || se.reason != ReasonInvalidSnapshot || strings.Contains(se.msg, "team-b") {
		t.Fatalf("fleet-wide error: %v", err)
	}
	// The real path: routesFit refuses with an apiError.
	defer func(n int) { maxRoutesSnapshotBytes = n }(maxRoutesSnapshotBytes)
	maxRoutesSnapshotBytes = 1
	fit := routesFit(nil, testServers(1), "team-a")
	se, ok = errors.AsType[*statusError](ciSafe(fit))
	if fit == nil || !ok || se.reason != ReasonOverSnapshotBudget || se.msg == fit.Error() {
		t.Fatalf("routesFit error towards CI: %v", ciSafe(fit))
	}
	if other := invalid("spec", "x"); ciSafe(other) != error(other) {
		t.Error("a team's own validation error was rewritten")
	}
}

// Recovery needs the same object: a server recreated in /fleet with equal content is not taken over.
func TestRealPostgresApplySetRecreatedNotRecovered(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.applyAt(http.StatusCreated, "", shaN(1), "v1")
	gen, hash := e.pending("svc")
	e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(gen, hash))
	e.exec(`UPDATE servers SET uid = gen_random_uuid()`)
	e.applyAt(http.StatusConflict, ReasonChangedOutsideGit, shaN(2), "v1")
}

// Replay comes before the expected-state check: after a /fleet edit, an identical retry gets the stored
// result and writes nothing.
func TestRealPostgresApplySetReplayAfterFleetEdit(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	body := applyBody("team-a", "app")
	code, _, first := e.postApplyRaw(body, nil)
	e.exec(`UPDATE servers SET pending_version = NULL`)
	before := e.count(`SELECT (SELECT count(*) FROM server_versions) * 1000 + (SELECT count(*) FROM audit_events)`)
	again, _, raw := e.postApplyRaw(body, nil)
	if again != code || !strings.Contains(raw, `"replayed":true`) ||
		strings.TrimSpace(strings.Replace(raw, `"replayed":true`, `"replayed":false`, 1)) != strings.TrimSpace(first) {
		t.Fatalf("replay after a /fleet edit: %d %s", again, raw)
	}
	if after := e.count(`SELECT (SELECT count(*) FROM server_versions) * 1000 + (SELECT count(*) FROM audit_events)`); after != before ||
		e.count(`SELECT count(*) FROM binding_objects WHERE pending_generation = 1`) != 1 {
		t.Errorf("replay wrote: %d -> %d", before, after)
	}
}
