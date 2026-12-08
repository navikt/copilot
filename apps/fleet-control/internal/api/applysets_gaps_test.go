package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Contract §1/§3: dryRun=All on applysets is accepted and ignored; a push token still applies.
func TestRealPostgresApplySetDryRunIgnored(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	if code, _, raw, _ := e.postApplyQuery("?dryRun=All", applyBody("team-a", "app"), nil); code != http.StatusCreated {
		t.Fatalf("dryRun=All: %d %s", code, raw)
	}
	if e.count(`SELECT count(*) FROM servers`) != 1 {
		t.Error("dryRun=All changed the mode")
	}
	if code, _, _, _ := e.postApplyQuery("?dryRun=Some", applyBody("team-a", "app"), nil); code != http.StatusBadRequest {
		t.Errorf("dryRun=Some: %d", code)
	}
}

// Contract §4: 201 only when the transaction stored a generation or a deletion proposal.
func TestRealPostgresApplySetCodeFollowsWrites(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.applyAt(http.StatusCreated, "", shaN(1), "v1")
	// Same content as the pending generation: nothing new.
	e.applyAt(http.StatusOK, "", shaN(2), "v1")
	a, b := readServerJSON("team-a", "a", "", "", "t1"), readServerJSON("team-a", "b", "", "", "t1")
	e.applyAt(http.StatusCreated, "", shaN(3), "", a, b)
	gen, hash := e.pending("a")
	e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/a/approval", person("P999999"), approval(gen, hash))
	// a unchanged and published, b dropped: the deletion proposal is the only write.
	e.applyAt(http.StatusCreated, "", shaN(4), "", a)
	if e.count(`SELECT count(*) FROM deletion_proposals WHERE name = 'b' AND invalidated_at IS NULL`) != 1 {
		t.Fatal("no deletion proposal for b")
	}
	e.applyAt(http.StatusOK, "", shaN(5), "", a)
	// Re-adding b invalidates its proposal: stored.
	e.applyAt(http.StatusCreated, "", shaN(6), "", a, b)
	// A CI draft for a, then a revert to the published content supersedes it: stored.
	a2 := readServerJSON("team-a", "a", "", "", "t1", "t2")
	e.applyAt(http.StatusCreated, "", shaN(7), "", a2, b)
	e.applyAt(http.StatusCreated, "", shaN(8), "", a, b)
	if e.count(`SELECT count(*) FROM servers WHERE name = 'a' AND pending_version IS NULL`) != 1 {
		t.Fatal("revert left a's draft pending")
	}
}

// Ownership first: a server this binding never managed is ExistsOutsideGit, also when revoked or with a person draft.
func TestRealPostgresApplySetExistsOutsideGitFirst(t *testing.T) {
	for name, q := range map[string]string{
		"person draft": ``,
		"revoked":      `UPDATE servers SET status = 'revoked', published_version = 1, pending_version = NULL`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newApplySetEnv(t)
			e.boundBinding("team-a", "app", ciRepo)
			e.want(http.StatusCreated, "POST", nsBase+"team-a/mcpservers", person("A111111"), readServerJSON("team-a", "svc", "", "", "t1"))
			if q != "" {
				e.exec(q)
			}
			if code, _, raw := e.postApplyRaw(applyBody("team-a", "app"), nil); code != http.StatusConflict || !strings.Contains(raw, ReasonExistsOutsideGit) {
				t.Fatalf("%d %s", code, raw)
			}
		})
	}
}

func (e *apisEnv) waitForLockWaiters(n int) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for e.count(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock'`) < n {
		if time.Now().After(deadline) {
			e.t.Fatalf("fewer than %d backends waited on a lock", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A revoke committed while a fresh apply waits for the binding wins: nothing is applied.
func TestRealPostgresApplySetFreshApplyAfterRevoke(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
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
		code, reason := e.postApply(applyBody("team-a", "app"), nil)
		got <- [2]any{code, reason}
	}()
	e.waitForLockWait()
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r[0] != http.StatusForbidden || e.count(`SELECT count(*) FROM servers`) != 0 {
		t.Fatalf("fresh apply after revoke: %v", r)
	}
}

// An apply holding the binding lock finishes first; the revoke waits for it, then later applies are refused.
func TestRealPostgresApplySetRevokeWaitsForApply(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.applyAt(http.StatusCreated, "", shaN(1), "v1")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Holds the server row, so the apply stops after it has locked the binding.
	if _, err = tx.Exec(ctx, `SELECT 1 FROM servers WHERE name = 'svc' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	applied := make(chan int, 1)
	go func() {
		code, _, _ := e.postApplyRaw(applySetJSON(shaN(2), "team-a", "app", readServerJSON("team-a", "svc", "", "v2", "t1")), withSHA(shaN(2)))
		applied <- code
	}()
	e.waitForLockWait()
	revoked := make(chan int, 1)
	go func() {
		code, _ := e.do("POST", nsBase+"team-a/repositorybindings/app/revocation", person("A111111"), `{"reason":"gone"}`)
		revoked <- code
	}()
	e.waitForLockWaiters(2)
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if a, r := <-applied, <-revoked; a != http.StatusCreated || r != http.StatusOK {
		t.Fatalf("apply %d, revoke %d", a, r)
	}
	e.applyAt(http.StatusForbidden, "", shaN(3), "v3")
}

// A stored operation is replayed only while the binding still allows the token: another default branch or an
// unprotected ref refuses the replay.
func TestRealPostgresApplySetReplayRechecksBranch(t *testing.T) {
	for name, tc := range map[string]struct {
		q   string
		mut func(map[string]any)
	}{
		"default branch": {q: `UPDATE repository_bindings SET default_branch = 'release'`},
		"ref_protected":  {mut: func(c map[string]any) { c["ref_protected"] = "false" }},
	} {
		t.Run(name, func(t *testing.T) {
			e := newApplySetEnv(t)
			e.boundBinding("team-a", "app", ciRepo)
			body := applyBody("team-a", "app")
			e.wantApply(http.StatusCreated, "", body, nil)
			if tc.q != "" {
				e.exec(tc.q)
			}
			e.wantApply(http.StatusForbidden, ReasonBranchNotProtected, body, tc.mut)
		})
	}
}

// One repository, a verified binding in team-a and an approved, unverified one in team-b: a pull request
// declaring team-b gets validation only, even with live servers that would conflict.
func TestRealPostgresApplySetPreviewUnverifiedOtherNamespace(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.wantApply(http.StatusCreated, "", applyBody("team-a", "app"), nil)
	e.boundBinding("team-b", "app", ciRepo)
	e.want(http.StatusCreated, "POST", nsBase+"team-b/mcpservers", person("B444444"), readServerJSON("team-b", "svc", "", "", "t1"))
	pr := func(c map[string]any) { c["event_name"], c["ref"] = "pull_request", "refs/pull/1/merge" }
	code, _, raw := e.postApplyRaw(applyBody("team-b", "app"), pr)
	if code != http.StatusOK || strings.TrimSpace(raw) != `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"ApplySet","status":{"causes":[]}}` {
		t.Fatalf("preview against unverified team-b: %d %s", code, raw)
	}
	if e.verifiedAt("team-b", "app") != nil {
		t.Error("preview verified team-b")
	}
}

// Revert to the published generation through applysets supersedes the CI draft; approval before or after.
func TestRealPostgresApplySetRevertVersusApproval(t *testing.T) {
	setup := func(t *testing.T) (*apisEnv, int, string) {
		e := newApplySetEnv(t)
		e.boundBinding("team-a", "app", ciRepo)
		e.applyAt(http.StatusCreated, "", shaN(1), "v1")
		gen, hash := e.pending("svc")
		e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(gen, hash))
		// A new tool needs approval, so v2 stays a CI draft.
		e.applyAt(http.StatusCreated, "", shaN(2), "", readServerJSON("team-a", "svc", "", "v1", "t1", "t2"))
		gen, hash = e.pending("svc")
		return e, gen, hash
	}
	t.Run("revert first", func(t *testing.T) {
		e, gen, hash := setup(t)
		e.applyAt(http.StatusCreated, "", shaN(3), "v1")
		if e.count(`SELECT count(*) FROM servers WHERE pending_version IS NULL AND published_version = 1`) != 1 {
			t.Fatal("revert left the draft pending")
		}
		if code, _ := e.do("POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(gen, hash)); code != http.StatusConflict {
			t.Errorf("approval of the superseded draft: %d", code)
		}
	})
	t.Run("approval first", func(t *testing.T) {
		e, gen, hash := setup(t)
		e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(gen, hash))
		e.applyAt(http.StatusCreated, "", shaN(3), "v1")
		if e.count(`SELECT count(*) FROM server_versions`) != 3 {
			t.Error("revert after approval did not make a new generation")
		}
	})
}

// A server this binding manages, with a live person draft of other content: PersonDraftPending.
func TestRealPostgresApplySetPersonDraftPending(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.applyAt(http.StatusCreated, "", shaN(1), "v1")
	gen, hash := e.pending("svc")
	e.want(http.StatusOK, "POST", nsBase+"team-a/mcpservers/svc/approval", person("P999999"), approval(gen, hash))
	m := decodeServer(t, e.want(http.StatusOK, "GET", nsBase+"team-a/mcpservers/svc", person("A111111"), ""))
	e.want(http.StatusOK, "PUT", nsBase+"team-a/mcpservers/svc", person("A111111"), readServerJSON("team-a", "svc", m.Metadata.ResourceVersion, "fleet", "t1", "t2"))
	e.applyAt(http.StatusConflict, ReasonPersonDraftPending, shaN(2), "git")
	// The same set as a preview against the verified binding: 200 with the cause.
	pr := func(c map[string]any) {
		c["event_name"], c["ref"], c["sha"] = "pull_request", "refs/pull/1/merge", shaN(3)
	}
	if code, _, raw := e.postApplyRaw(applySetJSON(shaN(3), "team-a", "app", readServerJSON("team-a", "svc", "", "git", "t1")), pr); code != http.StatusOK || !strings.Contains(raw, ReasonPersonDraftPending) {
		t.Fatalf("preview: %d %s", code, raw)
	}
}
