package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/auth"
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
	e.applyAt(http.StatusCreated, "", shaN(3), "", a)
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
			if d := driftOf(t, e.applyAt(http.StatusCreated, "", shaN(2), "", a)); len(d) != 1 || e.openProposals() != 0 {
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
		"namespace": true, "name": true, "result": true, "contentHash": true, "field": true, "reason": true}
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
	if _, err := e.db.previewApply(context.Background(), ciCaller, gh, uid, nil, false); err != nil {
		t.Fatalf("live binding: %v", err)
	}
	e.exec(`UPDATE repository_bindings SET revoked_at = now()`)
	_, err := e.db.previewApply(context.Background(), ciCaller, gh, uid, nil, false)
	if se, ok := err.(*statusError); !ok || se.code != http.StatusForbidden {
		t.Fatalf("revoked binding previewed: %v", err)
	}
}

// The preview runs in a READ ONLY, REPEATABLE READ transaction, asserted inside it.
func TestRealPostgresApplySetPreviewReadOnly(t *testing.T) {
	e := newApplySetEnv(t)
	verifiedBinding(t, e)
	var ro, iso string
	previewTxHook = func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT current_setting('transaction_read_only'), current_setting('transaction_isolation')`).Scan(&ro, &iso)
	}
	t.Cleanup(func() { previewTxHook = nil })
	if code, _, raw := e.postApplyRaw(applyBody("team-a", "app"), prToken); code != http.StatusOK {
		t.Fatalf("preview: %d %s", code, raw)
	}
	if ro != "on" || iso != "repeatable read" {
		t.Fatalf("preview tx: read_only %q, isolation %q", ro, iso)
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
