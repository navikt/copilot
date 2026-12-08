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

const ciSHA2 = "1111111111111111111111111111111111111111"

func (e *apisEnv) count(sql string) int {
	e.t.Helper()
	var n int
	if err := e.db.pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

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
		"65 KiB object":  applySetJSON(ciSHA, "team-a", "app", readServerJSON("team-a", "big", "", strings.Repeat("x", 65<<10-300), "t1")),
		"binding object": applySetJSON(ciSHA, "team-a", "app", `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"RepositoryBinding","metadata":{"namespace":"team-a","name":"app"}}`),
		"other kind":     applySetJSON(ciSHA, "team-a", "app", `{"apiVersion":"fleet.nav.no/v1alpha1","kind":"AgentProfile","metadata":{"namespace":"team-a","name":"p"}}`),
		"unknown field":  applySetJSON(ciSHA, "team-a", "app", strings.Replace(srv, `"spec":{`, `"spec":{"extra":1,`, 1)),
		"unknown top":    strings.Replace(applyBody("team-a", "app"), `"spec":{`, `"extra":1,"spec":{`, 1),
		"source field":   applySetJSON(ciSHA, "team-a", "app", strings.Replace(srv, `"spec":{`, `"source":{"path":"a","x":1},"spec":{`, 1)),
		"duplicate":      applySetJSON(ciSHA, "team-a", "app", srv, srv),
		"other sha":      applySetJSON(ciSHA2, "team-a", "app", srv),
		"other repo":     strings.Replace(applyBody("team-a", "app"), `"repositoryID":123`, `"repositoryID":999`, 1),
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
	if code != http.StatusOK || strings.Contains(raw, "generation") {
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
	if code != http.StatusConflict || !strings.Contains(raw, ReasonPersonDraftPending) {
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
	e.want(http.StatusOK, "POST", nsBase+"team-a/repositorybindings/app/revocation", person("A111111"), `{"reason":"gone"}`)
	e.wantApply(http.StatusForbidden, ReasonForbidden, body, nil)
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
func TestRealPostgresApplySetKillSwitch(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	e.exec(`INSERT INTO runtime_kill_switches (scope, reason, set_by) VALUES ('global', 'test', 'op')`)
	e.wantApply(http.StatusServiceUnavailable, ReasonKillSwitchOn, applyBody("team-a", "app"), nil)
	if n := e.count(`SELECT (SELECT count(*) FROM ci_rate) + (SELECT count(*) FROM servers)`); n != 0 {
		t.Errorf("kill switch on, %d rows written", n)
	}
}

// Per binding per hour, shared in Postgres: over the limit 429 with Retry-After.
func TestRealPostgresApplySetRateLimit(t *testing.T) {
	e := newApplySetEnv(t)
	uid := verifiedBinding(t, e)
	e.exec(fmt.Sprintf(`INSERT INTO ci_rate VALUES ('%s', date_trunc('hour', now()), %d)`, uid, ciRatePerHour))
	e.wantApply(http.StatusTooManyRequests, ReasonRateLimited, applyBody("team-a", "app"), nil)
	if e.count(`SELECT count(*) FROM servers`) != 0 {
		t.Error("a rate-limited apply stored a server")
	}
}

// Sources are stored with the operation; the apply audit names the run.
func TestRealPostgresApplySetSourcesAndAudit(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	srv := strings.Replace(readServerJSON("team-a", "svc", "", "", "t1"), `"spec":{`, `"source":{"path":".nais/fleet/svc.yaml","blob":"bbbb"},"spec":{`, 1)
	e.wantApply(http.StatusCreated, "", applySetJSON(ciSHA, "team-a", "app", srv), nil)
	if e.count(`SELECT count(*) FROM applyset_operations WHERE sources->0->'source'->>'blob' = 'bbbb'`) != 1 {
		t.Error("source not stored")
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
}
