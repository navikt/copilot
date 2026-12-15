package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/auth"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

func prToken(c map[string]any) { c["event_name"], c["ref"] = "pull_request", "refs/pull/1/merge" }

func driftOf(t *testing.T, raw string) []driftOut {
	t.Helper()
	var o applySetOut
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return o.Status.Drift
}

// Missing: in the repo, not live. Changed: live with other content, with its generation and hash.
func TestRealPostgresApplySetDriftMissingChanged(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	d := driftOf(t, e.applyAt(http.StatusCreated, "", shaN(1), "v1"))
	if len(d) != 1 || d[0].Type != "Missing" || d[0].Name != "svc" || d[0].LiveGeneration != nil || d[0].LiveContentHash != nil {
		t.Fatalf("new object awaiting approval: %+v", d)
	}
	gen, hash := e.pending("svc")
	e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(gen, hash))
	if d = driftOf(t, e.applyAt(http.StatusOK, "", shaN(2), "v1")); len(d) != 0 {
		t.Fatalf("in sync: %+v", d)
	}
	d = driftOf(t, e.applyAt(http.StatusCreated, "", shaN(3), "", readServerJSON("team-a", "svc", "", "v1", "t1", "t2")))
	if len(d) != 1 || d[0].Type != "Changed" || d[0].LiveGeneration == nil || *d[0].LiveGeneration != gen || d[0].LiveContentHash == nil || *d[0].LiveContentHash != hash {
		t.Fatalf("changed object awaiting approval: %+v", d)
	}
}

// The live content hash is part of the expected state: content under the same pointer that is not what the
// apply left is a change outside Git.
func TestRealPostgresApplySetContentHashChecked(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.applyAt(http.StatusCreated, "", shaN(1), "v1")
	e.exec(`UPDATE server_versions SET spec_hash = 'v1:sha256:other'`)
	e.applyAt(http.StatusConflict, ReasonChangedOutsideGit, shaN(2), "v2")
}

func (e *apisEnv) openProposals() int {
	return e.count(`SELECT count(*) FROM deletion_proposals WHERE invalidated_at IS NULL`)
}

// Decision 4: an object this binding created and last wrote, then dropped from the repo, is Extra with one open
// proposal on its uid and generation; having it again invalidates the proposal.
func TestRealPostgresApplySetExtraAndReAdd(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	a, b := readServerJSON("team-a", "a", "", "", "t1"), readServerJSON("team-a", "b", "", "", "t1")
	e.applyAt(http.StatusCreated, "", shaN(1), "", a, b)
	d := driftOf(t, e.applyAt(http.StatusCreated, "", shaN(2), "", a))
	if len(d) != 2 || d[1].Type != "Extra" || d[1].Name != "b" || d[1].LiveGeneration != nil {
		t.Fatalf("dropped object: %+v", d)
	}
	e.applyAt(http.StatusOK, "", shaN(3), "", a)
	if e.openProposals() != 1 || e.count(`SELECT count(*) FROM deletion_proposals p JOIN servers s ON s.uid = p.object_uid
		WHERE s.name = 'b' AND p.observed_generation = 1 AND p.sha = '`+shaN(2)+`'`) != 1 {
		t.Fatal("want one open proposal on b's uid, generation 1, from the first apply without it")
	}
	if e.count(`SELECT count(*) FROM audit_events WHERE action = 'deletion_proposed'`) != 1 {
		t.Error("deletion_proposed audited more than once")
	}
	e.applyAt(http.StatusCreated, "", shaN(4), "", a, b)
	if e.openProposals() != 0 || e.count(`SELECT count(*) FROM audit_events WHERE action = 'deletion_proposal_invalidated'`) != 1 {
		t.Error("re-adding b did not invalidate its proposal")
	}
}

// Never proposed: an object whose latest generation is a person's, one recreated under the same name (other uid),
// and one this binding did not create.
func TestRealPostgresApplySetExtraOnlyOwnCI(t *testing.T) {
	sql := func(q string) func(*apisEnv) { return func(e *apisEnv) { e.exec(q) } }
	for name, change := range map[string]func(*apisEnv){
		"person generation": func(e *apisEnv) {
			gen, hash := e.pending("b")
			e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/b/approval", person("P999999"), approval(gen, hash))
			m := decodeServer(t, e.want(http.StatusOK, "GET", nsBase+"team-a/mcpservers/b", person("A111111"), ""))
			e.want(http.StatusOK, "PUT", nsBase+"team-a/mcpservers/b", person("A111111"), readServerJSON("team-a", "b", m.Metadata.ResourceVersion, "fleet", "t1"))
		},
		"other binding": sql(`UPDATE server_versions SET binding_uid = gen_random_uuid() WHERE name = 'b'`),
		"revoked":       sql(`UPDATE servers SET status = 'revoked', published_version = 1, pending_version = NULL WHERE name = 'b'`),
		"recreated":     sql(`UPDATE servers SET uid = gen_random_uuid() WHERE name = 'b'`),
		"not created":   sql(`UPDATE binding_objects SET created_by_binding = false WHERE name = 'b'`),
	} {
		t.Run(name, func(t *testing.T) {
			e := newApplySetEnv(t)
			e.boundBinding("team-a", "app", ciRepo)
			a, b := readServerJSON("team-a", "a", "", "", "t1"), readServerJSON("team-a", "b", "", "", "t1")
			e.applyAt(http.StatusCreated, "", shaN(1), "", a, b)
			change(e)
			if d := driftOf(t, e.applyAt(http.StatusOK, "", shaN(2), "", a)); len(d) != 1 || e.openProposals() != 0 {
				t.Fatalf("proposed: %+v", d)
			}
		})
	}
}

// The pull_request answer against a verified binding: decideSubmit's verdict, nothing written, and only the
// allowlisted keys. fleet-deploy-action's TestDryRunPreview renders the same fixture.
func TestRealPostgresApplySetPreview(t *testing.T) {
	e := newApplySetEnv(t)
	verifiedBinding(t, e)
	code, _, raw := e.postApplyRaw(applyBody("team-a", "app"), prToken)
	fixture, err := os.ReadFile("testdata/applyset-preview.json")
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	_ = json.Unmarshal([]byte(raw), &got)
	_ = json.Unmarshal(fixture, &want)
	if code != http.StatusOK || !reflect.DeepEqual(got, want) {
		t.Fatalf("preview: %d %s", code, raw)
	}
	allowed := map[string]bool{"apiVersion": true, "kind": true, "status": true, "results": true, "causes": true,
		"namespace": true, "name": true, "result": true, "contentHash": true, "requiresApproval": true, "approvals": true, "field": true, "reason": true}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				if !allowed[k] {
					t.Errorf("key %q is not in the pull_request allowlist", k)
				}
				walk(x)
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(got)
	if n := e.count(`SELECT (SELECT count(*) FROM servers) + (SELECT count(*) FROM applyset_operations) + (SELECT count(*) FROM binding_objects)
		+ (SELECT count(*) FROM binding_apply_state) + (SELECT count(*) FROM audit_events WHERE action NOT LIKE 'repository_binding%' AND action <> 'binding_declaration_verified')`); n != 0 {
		t.Errorf("a preview wrote %d rows", n)
	}
}

// A refusal from decideSubmit is a cause with the reason only; the other objects still get a result.
func TestRealPostgresApplySetPreviewCause(t *testing.T) {
	e := newApplySetEnv(t)
	verifiedBinding(t, e)
	e.applyAt(http.StatusCreated, "", shaN(2), "v1")
	e.exec(`UPDATE server_versions SET blocked = true, created_at = now() - interval '40 days'`)
	other := readServerJSON("team-a", "other", "", "", "t1")
	code, _, raw := e.postApplyRaw(applySetJSON(ciSHA, "team-a", "app", readServerJSON("team-a", "svc", "", "v1", "t1"), other), prToken)
	var o previewOut
	if err := json.Unmarshal([]byte(raw), &o); err != nil || code != http.StatusOK || o.Status.Results == nil || len(*o.Status.Results) != 1 ||
		len(o.Status.Causes) != 1 || o.Status.Causes[0] != (previewCause{Field: "spec.objects[0]", Reason: ReasonContentBlocked}) {
		t.Fatalf("preview with blocked content: %d %s", code, raw)
	}
	if strings.Contains(raw, "message") {
		t.Error("server prose in a pull_request answer")
	}
}

// A row from before content_hash existed (NULL) is not a conflict on its own; the next apply fills it.
func TestRealPostgresApplySetNullContentHash(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.applyAt(http.StatusCreated, "", shaN(1), "v1")
	e.exec(`UPDATE binding_objects SET content_hash = NULL`)
	e.applyAt(http.StatusCreated, "", shaN(2), "v2")
	if e.count(`SELECT count(*) FROM binding_objects WHERE content_hash LIKE 'v1:sha256:%'`) != 1 {
		t.Error("the apply did not fill content_hash")
	}
}

// The preview re-checks the binding in its own snapshot: revoked after resolution, it answers 403.
func TestRealPostgresApplySetPreviewRevokedAfterResolution(t *testing.T) {
	e := newApplySetEnv(t)
	uid := verifiedBinding(t, e)
	gh := ciClaims(func(c *auth.GitHubClaims) { c.EventName, c.Ref = "pull_request", "refs/pull/1/merge" })
	if _, err := e.db.previewApply(context.Background(), ciCaller, e.srv.operatorTeam, gh, uid, nil); err != nil {
		t.Fatalf("live binding: %v", err)
	}
	e.exec(`UPDATE repository_bindings SET revoked_at = now()`)
	_, err := e.db.previewApply(context.Background(), ciCaller, e.srv.operatorTeam, gh, uid, nil)
	if se, ok := err.(*statusError); !ok || se.code != http.StatusForbidden {
		t.Fatalf("revoked binding previewed: %v", err)
	}
}

// #3818: the preview runs the write path in the dry-run transaction. It changes no row in any table (the
// rate count is its own, earlier transaction), sends no notice, and never commits.
func TestRealPostgresApplySetPreviewRollsBack(t *testing.T) {
	e := newApplySetEnv(t)
	verifiedBinding(t, e)
	// svc publishes on a real apply (a readme change after approval), the one path that sends a Slack notice.
	e.applyAt(http.StatusCreated, "", shaN(1), "", readServerJSON("team-a", "svc", "", "", "t1"))
	e.approveCI("svc")
	f := &fakeSlack{code: 200}
	n, wg := f.start(t)
	e.srv.notifier = n
	var dry bool
	previewTxHook = func(_ context.Context, tx pgx.Tx) error {
		_, dry = tx.(rollbackOnly)
		return nil
	}
	t.Cleanup(func() { previewTxHook = nil })
	commits := dryRunCommits.Load()
	before := dbFingerprint(t, e)
	code, _, raw := e.postApplyRaw(applySetJSON(ciSHA, "team-a", "app", readServerJSON("team-a", "svc", "", "v2", "t1"),
		readServerJSON("team-a", "zz", "", "", "t1")), prToken)
	if code != http.StatusOK || strings.Count(raw, `"result":"published"`) != 1 {
		t.Fatalf("preview: %d %s", code, raw)
	}
	after := dbFingerprint(t, e)
	for tb := range before {
		if tb != "ci_rate" && tb != "ci_token_jti" && before[tb] != after[tb] {
			t.Errorf("the preview changed table %s", tb)
		}
	}
	if !dry {
		t.Error("the preview did not run in the rollback-only transaction")
	}
	if got := dryRunCommits.Load() - commits; got != 0 {
		t.Errorf("the preview transaction was committed %d times", got)
	}
	wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.texts) != 0 {
		t.Errorf("the preview sent notices: %q", f.texts)
	}
}

// #3818: the preview's requiresApproval and approvals are what DecideWrite reads after the real apply of
// the same input.
func TestRealPostgresApplySetPreviewApprovalMatchesApply(t *testing.T) {
	for _, tc := range []struct {
		name      string
		published bool
		requires  bool
		approvals []string
	}{
		{"new server waits for team copilot", false, true, []string{"Operator"}},
		{"published server", true, false, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newApplySetEnv(t)
			verifiedBinding(t, e)
			if tc.published {
				e.applyAt(http.StatusCreated, "", shaN(1), "")
				e.approveCI("svc")
			}
			code, _, raw := e.postApplyRaw(applyBody("team-a", "app"), prToken)
			var o previewOut
			if err := json.Unmarshal([]byte(raw), &o); err != nil || code != http.StatusOK || o.Status.Results == nil || len(*o.Status.Results) != 1 {
				t.Fatalf("preview: %d %s", code, raw)
			}
			p := (*o.Status.Results)[0]
			e.applyAt(map[bool]int{false: http.StatusCreated, true: http.StatusOK}[tc.published], "", shaN(2), "")
			d, err := DecideWrite(context.Background(), e.db.pool, "mcpservers", "team-a", "svc")
			if err != nil {
				t.Fatal(err)
			}
			if d.Approvals == nil {
				d.Approvals = []string{}
			}
			if p.RequiresApproval != tc.requires || !reflect.DeepEqual(p.Approvals, tc.approvals) ||
				d.RequiresApproval != p.RequiresApproval || !reflect.DeepEqual(d.Approvals, p.Approvals) {
				t.Fatalf("preview %v %q, apply %v %q, want %v %q", p.RequiresApproval, p.Approvals, d.RequiresApproval, d.Approvals, tc.requires, tc.approvals)
			}
		})
	}
}

// The preview runs the expected-state guard: a server made in /fleet is ExistsOutsideGit, with no live value.
func TestRealPostgresApplySetPreviewExpectedState(t *testing.T) {
	e := newApplySetEnv(t)
	verifiedBinding(t, e)
	e.want(http.StatusCreated, "POST", nsBase+"team-a/mcpservers", person("A111111"), readServerJSON("team-a", "svc", "", "", "t1"))
	code, _, raw := e.postApplyRaw(applyBody("team-a", "app"), prToken)
	var o previewOut
	if err := json.Unmarshal([]byte(raw), &o); err != nil || code != http.StatusOK || len(*o.Status.Results) != 0 ||
		len(o.Status.Causes) != 1 || o.Status.Causes[0].Reason != ReasonExistsOutsideGit {
		t.Fatalf("preview of a /fleet server: %d %s", code, raw)
	}
}

// A person's generation committed while the apply waits on the server lock is seen: no deletion proposal.
func TestRealPostgresApplySetExtraSeesGenerationAfterWait(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	a, b := readServerJSON("team-a", "a", "", "", "t1"), readServerJSON("team-a", "b", "", "", "t1")
	e.applyAt(http.StatusCreated, "", shaN(1), "", a, b)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, q := range []string{
		`SELECT 1 FROM servers WHERE name = 'b' FOR UPDATE`,
		`CREATE TEMP TABLE pv ON COMMIT DROP AS SELECT * FROM server_versions WHERE name = 'b'`,
		`UPDATE pv SET version = 2, origin = 'person', submitted_by = 'A111111', submitted_by_kind = 'User',
			submitted_by_oid = '00000000-0000-4000-8000-000041111111', binding_uid = NULL, ci_actor_id = NULL`,
		`INSERT INTO server_versions SELECT * FROM pv`,
	} {
		if _, err = tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan string, 1)
	go func() {
		_, _, raw := e.postApplyRaw(applySetJSON(shaN(2), "team-a", "app", a), withSHA(shaN(2)))
		done <- raw
	}()
	e.waitForLockWait()
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case raw := <-done:
		if e.openProposals() != 0 {
			t.Fatalf("proposed a person's generation: %s", raw)
		}
	case <-ctx.Done():
		t.Fatal("apply did not finish")
	}
}

// Candidates come back in Go's byte order whatever the column's collation, so the one sorted lock pass holds.
func TestRealPostgresExtraCandidatesByteOrder(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	objs := []string{}
	for _, n := range []string{"ab", "a-c", "a0", "aa-z"} {
		objs = append(objs, readServerJSON("team-a", n, "", "", "t1"))
	}
	e.applyAt(http.StatusCreated, "", shaN(1), "", objs...)
	// Punctuation ignorable: "ab" sorts before "a-c" here, after it in byte order.
	e.exec(`CREATE COLLATION shifted (provider = icu, locale = 'und-u-ka-shifted')`)
	e.exec(`ALTER TABLE binding_objects ALTER COLUMN name TYPE text COLLATE shifted`)
	ctx := context.Background()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var uid string
	if err = tx.QueryRow(ctx, `SELECT uid::text FROM repository_bindings`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	cands, err := extraCandidates(ctx, tx, uid, nil)
	if err != nil || len(cands) != 4 || !slices.IsSortedFunc(cands, func(x, y extraCandidate) int { return strings.Compare(x.name, y.name) }) {
		t.Fatalf("candidates not in byte order: %v %+v", err, cands)
	}
}

// #3818: the preview locks rows like an apply. Behind a running apply it answers 503 with Retry-After once
// the lock timeout passes, never a partial result.
func TestRealPostgresApplySetPreviewBusyBehindApply(t *testing.T) {
	e := newApplySetEnv(t)
	verifiedBinding(t, e)
	e.applyAt(http.StatusCreated, "", shaN(1), "")
	ctx := context.Background()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// What an apply holds on the server row until it commits.
	if _, err = tx.Exec(ctx, `SELECT 1 FROM servers WHERE namespace = 'team-a' AND name = 'svc' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	code, reason, raw, h := e.postApplyResp(applySetJSON(ciSHA, "team-a", "app", readServerJSON("team-a", "svc", "", "v2", "t1")), prToken)
	if code != http.StatusServiceUnavailable || reason != ReasonServiceUnavailable || h.Get("Retry-After") == "" || strings.Contains(raw, "results") {
		t.Fatalf("preview behind an apply: %d %s %q %s", code, reason, h.Get("Retry-After"), raw)
	}
}

// previewAsync runs a preview in the background; fin is closed once it has answered.
func (e *apisEnv) previewAsync(body string) (chan [3]string, chan struct{}) {
	done, fin := make(chan [3]string, 1), make(chan struct{})
	go func() {
		code, reason, raw, h := e.postApplyResp(body, prToken)
		done <- [3]string{strconv.Itoa(code) + " " + reason, h.Get("Retry-After"), raw}
		close(fin)
	}()
	return done, fin
}

// #3818 review: the preview locks every server row before the first submit takes the routes lock. A writer
// holding the second row and then the routes lock (what an approval does) never deadlocks with it.
func TestRealPostgresApplySetPreviewLockOrder(t *testing.T) {
	e := newApplySetEnv(t)
	verifiedBinding(t, e)
	e.applyAt(http.StatusCreated, "", shaN(1), "", readServerJSON("team-a", "a", "", "", "t1"), readServerJSON("team-a", "b", "", "", "t1"))
	e.approveCI("a")
	e.approveCI("b")
	ctx := context.Background()
	w, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Rollback(ctx) }()
	if _, err = w.Exec(ctx, `SELECT 1 FROM servers WHERE name = 'b' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	done, fin := e.previewAsync(applySetJSON(ciSHA, "team-a", "app", readServerJSON("team-a", "a", "", "v2", "t1"), readServerJSON("team-a", "b", "", "v2", "t1")))
	if waitForBlockedBackend(t, e.db, w.Conn().PgConn().PID(), fin) == 0 {
		t.Fatalf("the preview did not wait for the writer: %v", <-done)
	}
	if _, err = w.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, store.SnapshotLockKey("routes")); err != nil {
		t.Fatalf("the writer: %v", err)
	}
	_ = w.Rollback(ctx)
	if got := <-done; got[0] != "200 " || strings.Count(got[2], `"result":"published"`) != 2 {
		t.Fatalf("preview: %v", got)
	}
}

// #3818 review: the binding is read FOR SHARE. A revocation that commits while the preview waits gives the
// revocation answer.
func TestRealPostgresApplySetPreviewSeesRevocation(t *testing.T) {
	e := newApplySetEnv(t)
	verifiedBinding(t, e)
	ctx := context.Background()
	r, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Rollback(ctx) }()
	if _, err = r.Exec(ctx, `UPDATE repository_bindings SET revoked_at = now()`); err != nil {
		t.Fatal(err)
	}
	done, fin := e.previewAsync(applyBody("team-a", "app"))
	// Without FOR SHARE the preview never waits; the answer below then shows it.
	waitForBlockedBackend(t, e.db, r.Conn().PgConn().PID(), fin)
	if err = r.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got[0] != "403 "+ReasonForbidden {
		t.Fatalf("preview across a revocation: %v", got)
	}
}

// #3818 review: a lock timeout on the routes lock is 503 with Retry-After, never a 500.
func TestRealPostgresApplySetPreviewRoutesBusy(t *testing.T) {
	e := newApplySetEnv(t)
	verifiedBinding(t, e)
	e.applyAt(http.StatusCreated, "", shaN(1), "")
	e.approveCI("svc")
	ctx := context.Background()
	w, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Rollback(ctx) }()
	if _, err = w.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, store.SnapshotLockKey("routes")); err != nil {
		t.Fatal(err)
	}
	code, reason, raw, h := e.postApplyResp(applySetJSON(ciSHA, "team-a", "app", readServerJSON("team-a", "svc", "", "v2", "t1")), prToken)
	if code != http.StatusServiceUnavailable || reason != ReasonServiceUnavailable || h.Get("Retry-After") == "" {
		t.Fatalf("preview behind the routes lock: %d %s %s", code, reason, raw)
	}
}

// lockServerRow reads Latest after the lock: a version committed while it waited counts.
func TestRealPostgresLockServerRowLatestAfterWait(t *testing.T) {
	e := newApplySetEnv(t)
	verifiedBinding(t, e)
	e.applyAt(http.StatusCreated, "", shaN(1), "")
	ctx := context.Background()
	a, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Rollback(ctx) }()
	if _, err = a.Exec(ctx, `SELECT 1 FROM servers WHERE name = 'svc' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Exec(ctx, `INSERT INTO server_versions SELECT (jsonb_populate_record(NULL::server_versions, to_jsonb(v) || jsonb_build_object('version', v.version + 1))).*
		FROM server_versions v WHERE v.name = 'svc' ORDER BY v.version DESC LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	got, fin := make(chan int, 1), make(chan struct{})
	go func() {
		defer close(fin)
		_ = pgx.BeginFunc(ctx, e.db.pool, func(tx pgx.Tx) error {
			row, lerr := lockServerRow(ctx, tx, "team-a", "svc")
			if lerr != nil {
				t.Error(lerr)
			}
			got <- row.Latest
			return nil
		})
	}()
	if waitForBlockedBackend(t, e.db, a.Conn().PgConn().PID(), fin) == 0 {
		t.Fatal("lockServerRow did not wait for the lock")
	}
	if err = a.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if l := <-got; l != 2 {
		t.Fatalf("Latest %d after a version committed during the wait, want 2", l)
	}
}

// approveCI has team copilot approve the pending generation of team-a/name.
func (e *apisEnv) approveCI(name string) {
	e.t.Helper()
	gen, hash := e.pending(name)
	e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/"+name+"/approval", person("P999999"), approval(gen, hash))
}

// waitForBlockedBackend returns the backend waiting on blocker's lock, or 0 once done is closed.
func waitForBlockedBackend(t *testing.T, db *DB, blocker uint32, done <-chan struct{}) uint32 {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var pid uint32
		if err := db.pool.QueryRow(ctx, `SELECT COALESCE(min(pid), 0) FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND $1::bigint = ANY(pg_blocking_pids(pid))`, int64(blocker)).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		if pid != 0 {
			return pid
		}
		select {
		case <-done:
			return 0
		case <-ctx.Done():
			t.Fatal("request never reached the expected PostgreSQL lock")
		case <-ticker.C:
		}
	}
}
