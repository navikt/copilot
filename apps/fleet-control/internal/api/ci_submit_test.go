package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5"
)

const testBindingUID = "00000000-0000-4000-8000-00000000b001"

func ciSubmitter() caller {
	return caller{Kind: "Application", Ident: "fleet-ci", CI: true, BindingUID: testBindingUID, CIActorID: 4242}
}

// ciSubmit runs submitServerTx as applysets will: insert-or-lock the row, then submit as CI.
func ciSubmit(t *testing.T, e *apisEnv, ns, name, body string) (SubmitResult, error) {
	t.Helper()
	var in resourceIn[MCPServerSpec]
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		t.Fatal(err)
	}
	spec, sv, err := validateServerSpec(e.srv.cluster, e.srv.operatorTeam, ns, name, in.Spec, true)
	if err != nil {
		t.Fatal(err)
	}
	var res SubmitResult
	err = pgx.BeginFunc(context.Background(), e.db.pool, func(tx pgx.Tx) error {
		tag, ierr := tx.Exec(context.Background(), `INSERT INTO servers (namespace, name, status, labels, annotations) VALUES ($1, $2, 'draft', '{}', '{}') ON CONFLICT DO NOTHING`, ns, name)
		if ierr != nil {
			return ierr
		}
		row, lerr := lockServerRow(context.Background(), tx, ns, name)
		if lerr != nil {
			return lerr
		}
		var serr error
		res, serr = submitServerTx(context.Background(), tx, e.srv.cluster, e.srv.operatorTeam, ciSubmitter(), row, in.Metadata, spec, sv, tag.RowsAffected() == 1)
		return serr
	})
	return res, err
}

// Q1: a CI generation is kind CI with no oid and no username, a pending match
// returns the same generation, and the platform team approves it.
func TestRealPostgresCISubmitAndApproval(t *testing.T) {
	e := newApisEnv(t)
	e.srv.cluster = "prod-gcp"
	e.srv.operatorTeam = "copilot"
	ctx := context.Background()
	body := registryServerJSON("team-b", "svc", "no.nav.team-b/svc")
	res, err := ciSubmit(t, e, "team-b", "svc", body)
	if err != nil || res.Outcome != outcomeAwaitingApproval || res.Generation != 1 {
		t.Fatalf("first CI submit: %+v %v", res, err)
	}
	var kind, by, origin string
	var oid, binding *string
	var actor *int64
	if err = e.db.pool.QueryRow(ctx, `SELECT submitted_by_kind, submitted_by, submitted_by_oid::text, binding_uid::text, ci_actor_id, origin
		FROM server_versions WHERE namespace = 'team-b' AND name = 'svc'`).Scan(&kind, &by, &oid, &binding, &actor, &origin); err != nil {
		t.Fatal(err)
	}
	if kind != "CI" || by != "ci:"+testBindingUID || oid != nil || deref(binding) != testBindingUID || actor == nil || *actor != 4242 || origin != originCI {
		t.Fatalf("CI row: kind=%s by=%s oid=%v binding=%v actor=%v origin=%s", kind, by, oid, binding, actor, origin)
	}
	again, err := ciSubmit(t, e, "team-b", "svc", body)
	if err != nil || again.Outcome != outcomeAwaitingApproval || again.Generation != 1 || again.ContentHash != res.ContentHash {
		t.Fatalf("resubmitting the pending content: %+v %v", again, err)
	}
	e.want(200, "POST", nsBase+"team-b/mcpservers/svc/approval", person("C222222"), approval(1, res.ContentHash))

	// F129 in prod: a registry description change from CI waits; the same change from /fleet publishes.
	desc := func(d string) string {
		var m map[string]any
		_ = json.Unmarshal([]byte(body), &m)
		m["spec"].(map[string]any)["registry"].(map[string]any)["description"] = d
		raw, _ := json.Marshal(m)
		return string(raw)
	}
	if res, err = ciSubmit(t, e, "team-b", "svc", desc("from ci")); err != nil || res.Outcome != outcomeAwaitingApproval {
		t.Fatalf("CI description change must wait: %+v %v", res, err)
	}
	m := decodeServer(t, e.want(200, "GET", nsBase+"team-b/mcpservers/svc", person("B444444"), ""))
	put := desc("from fleet")
	var pm map[string]any
	_ = json.Unmarshal([]byte(put), &pm)
	pm["metadata"].(map[string]any)["resourceVersion"] = m.Metadata.ResourceVersion
	raw, _ := json.Marshal(pm)
	if m = decodeServer(t, e.want(200, "PUT", nsBase+"team-b/mcpservers/svc", person("B444444"), string(raw))); m.Status.Pending != nil {
		t.Fatalf("/fleet description change must publish: %+v", m.Status)
	}
}

// The CI constraints on real PostgreSQL: CI needs no oid, a binding and an actor; other kinds carry neither.
func TestRealPostgresCIConstraints(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO servers (namespace, name, status) VALUES ('team-b', 'c', 'draft')`); err != nil {
		t.Fatal(err)
	}
	insert := func(v int, kind string, oid, binding, actor any, origin string) error {
		_, err := e.db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, registry, submitted_by, submitted_by_kind, submitted_by_oid, binding_uid, ci_actor_id, origin, spec, spec_hash)
			VALUES ('team-b', 'c', $1, '{}', 'x', $2, $3::uuid, $4::uuid, $5, $6, '{}', 'v1:sha256:00')`, v, kind, oid, binding, actor, origin)
		return err
	}
	oid := testOid("B444444")
	for i, tc := range []struct {
		name                string
		kind                string
		oid, binding, actor any
		origin              string
		ok                  bool
	}{
		{"CI", "CI", nil, testBindingUID, 1, "ci", true},
		{"CI with oid", "CI", oid, testBindingUID, 1, "ci", false},
		{"CI without binding", "CI", nil, nil, 1, "ci", false},
		{"CI without actor", "CI", nil, testBindingUID, nil, "ci", false},
		{"CI as person origin", "CI", nil, testBindingUID, 1, "person", false},
		{"User with actor", "User", oid, nil, 1, "person", false},
		{"User with binding", "User", oid, testBindingUID, nil, "person", false},
		{"User", "User", oid, nil, nil, "person", true},
		{"User without oid", "User", nil, nil, nil, "person", false},
	} {
		if err := insert(10+i, tc.kind, tc.oid, tc.binding, tc.actor, tc.origin); (err == nil) != tc.ok {
			t.Errorf("%s: ok=%v, err=%v", tc.name, tc.ok, err)
		}
	}
	// A person approves the CI generation: name and oid required, never self-approved.
	for _, set := range []string{
		`approved_by = 'C222222', approved_by_oid = NULL`,
		`approved_by = NULL, approved_by_oid = '` + testOid("C222222") + `'`,
		`approved_by = 'C222222', approved_by_oid = '` + testOid("C222222") + `', self_approved = true`,
	} {
		if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET `+set+`, approved_via = 'platform', approved_at = now() WHERE name = 'c' AND version = 10`); err == nil {
			t.Errorf("CI approval accepted with %s", set)
		}
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET approved_by = 'C222222', approved_by_oid = $1::uuid, approved_via = 'platform', approved_at = now() WHERE name = 'c' AND version = 10`, testOid("C222222")); err != nil {
		t.Errorf("a person approving a CI generation: %v", err)
	}
}

// Old User rows without an oid stay revocable and editable: the oid trigger refuses only a write that makes a
// User row without an oid, and the CI constraint does not touch them.
func TestRealPostgresRevokeLegacyUserWithoutOid(t *testing.T) {
	e := newApisEnv(t)
	e.srv.operatorTeam = "copilot"
	ctx := context.Background()
	// The row predates the trigger.
	if _, err := e.db.pool.Exec(ctx, `ALTER TABLE server_versions DISABLE TRIGGER server_versions_user_oid`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO servers (namespace, name, status) VALUES ('team-b', 'old', 'draft')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, registry, submitted_by, submitted_by_kind, origin, spec, spec_hash, approved_by, approved_via, approved_at, published_at)
		VALUES ('team-b', 'old', 1, '{}', 'B444444', 'User', 'person', '{}', 'v1:sha256:00', 'auto', 'auto', now(), now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `ALTER TABLE server_versions ENABLE TRIGGER server_versions_user_oid`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE servers SET status = 'published', published_version = 1 WHERE name = 'old'`); err != nil {
		t.Fatal(err)
	}
	if err := e.db.revokeServer(ctx, caller{Ident: "C222222", Oid: testOid("C222222")}, "platform", "team-b", "old", "x", true, nil); err != nil {
		t.Fatalf("revoke a legacy User row without oid: %v", err)
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET submitted_by = 'B444444' WHERE name = 'old'`); err != nil {
		t.Fatalf("update another field of a legacy row: %v", err)
	}
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, registry, submitted_by, submitted_by_kind, submitted_by_oid, origin, spec, spec_hash)
		VALUES ('team-b', 'old', 2, '{}', 'B444444', 'User', $1::uuid, 'person', '{}', 'v1:sha256:01'),
		       ('team-b', 'old', 3, '{}', 'x', 'System', NULL, 'person', '{}', 'v1:sha256:02')`, testOid("B444444")); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE server_versions SET submitted_by_oid = NULL WHERE name = 'old' AND version = 2`,
		`UPDATE server_versions SET submitted_by_kind = 'User' WHERE name = 'old' AND version = 3`,
	} {
		if _, err := e.db.pool.Exec(ctx, q); err == nil {
			t.Errorf("made a User row without oid: %s", q)
		}
	}
}

// Review round 1: outcomes, supersede, identity at entry, non-platform approval, audit hook.
func TestRealPostgresCISubmitOutcomes(t *testing.T) {
	e := newApisEnv(t)
	e.srv.cluster = "prod-gcp"
	e.srv.operatorTeam = "copilot"
	ctx := context.Background()
	body := registryServerJSON("team-b", "svc", "no.nav.team-b/svc")
	res, err := ciSubmit(t, e, "team-b", "svc", body)
	if err != nil {
		t.Fatal(err)
	}
	e.wantReason(403, ReasonNotPlatformTeam, "POST", nsBase+"team-b/mcpservers/svc/approval", person("B444444"), approval(1, res.ContentHash))
	e.want(200, "POST", nsBase+"team-b/mcpservers/svc/approval", person("C222222"), approval(1, res.ContentHash))

	with := func(f func(m map[string]any)) string {
		var m map[string]any
		_ = json.Unmarshal([]byte(body), &m)
		f(m)
		raw, _ := json.Marshal(m)
		return string(raw)
	}
	state := func() (rv int64, audits int) {
		_ = e.db.pool.QueryRow(ctx, `SELECT resource_version, (SELECT count(*) FROM audit_events) FROM servers WHERE name = 'svc'`).Scan(&rv, &audits)
		return rv, audits
	}
	rv0, a0 := state()
	if res, err = ciSubmit(t, e, "team-b", "svc", body); err != nil || res.Outcome != outcomeUnchanged || res.Generation != 1 {
		t.Fatalf("same content and metadata: %+v %v", res, err)
	}
	if rv1, a1 := state(); rv1 != rv0 || a1 != a0 {
		t.Errorf("identical CI retry wrote: resourceVersion %d -> %d, audit rows %d -> %d", rv0, rv1, a0, a1)
	}
	labelled := with(func(m map[string]any) { m["metadata"].(map[string]any)["labels"] = map[string]string{"a": "b"} })
	if res, err = ciSubmit(t, e, "team-b", "svc", labelled); err != nil || res.Outcome != outcomeMetadataUpdated || res.Generation != 1 {
		t.Fatalf("labels only: %+v %v", res, err)
	}

	// CI draft, then CI reverts to the published content: the draft is dropped and cannot be approved.
	draft := with(func(m map[string]any) {
		m["metadata"].(map[string]any)["labels"] = map[string]string{"a": "b"}
		m["spec"].(map[string]any)["registry"].(map[string]any)["title"] = "new"
	})
	if res, err = ciSubmit(t, e, "team-b", "svc", draft); err != nil || res.Outcome != outcomeAwaitingApproval || res.Generation != 2 {
		t.Fatalf("CI draft: %+v %v", res, err)
	}
	// The revert also drops the labels: still unchanged (design.md:87).
	if res, err = ciSubmit(t, e, "team-b", "svc", body); err != nil || res.Outcome != outcomeUnchanged {
		t.Fatalf("revert to published: %+v %v", res, err)
	}
	var drafts int
	if err = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action = 'draft_superseded' AND name = 'svc'`).Scan(&drafts); err != nil || drafts != 1 {
		t.Errorf("draft_superseded audit rows: %d %v", drafts, err)
	}
	var v2 string
	if err = e.db.pool.QueryRow(ctx, `SELECT spec_hash FROM server_versions WHERE name = 'svc' AND version = 2`).Scan(&v2); err != nil {
		t.Fatal(err)
	}
	e.wantReason(409, ReasonGenerationNotPending, "POST", nsBase+"team-b/mcpservers/svc/approval", person("C222222"), approval(2, v2))

	// A person's draft stays when CI matches the published content.
	m := decodeServer(t, e.want(200, "GET", nsBase+"team-b/mcpservers/svc", person("B444444"), ""))
	pm := with(func(x map[string]any) {
		x["metadata"].(map[string]any)["resourceVersion"] = m.Metadata.ResourceVersion
		x["metadata"].(map[string]any)["labels"] = map[string]string{"a": "b"}
		x["spec"].(map[string]any)["registry"].(map[string]any)["tags"] = []string{"a"}
	})
	if m = decodeServer(t, e.want(200, "PUT", nsBase+"team-b/mcpservers/svc", person("B444444"), pm)); m.Status.Pending == nil {
		t.Fatalf("person draft must wait: %+v", m.Status)
	}
	if _, err = ciSubmit(t, e, "team-b", "svc", labelled); err != nil {
		t.Fatal(err)
	}
	if m = decodeServer(t, e.want(200, "GET", nsBase+"team-b/mcpservers/svc", person("B444444"), "")); m.Status.Pending == nil {
		t.Error("CI dropped a person's draft")
	}

	// CI identity is checked before anything, also when the content matches (a pending CI draft here).
	other := registryServerJSON("team-b", "svc2", "no.nav.team-b/svc2")
	if _, err = ciSubmit(t, e, "team-b", "svc2", other); err != nil {
		t.Fatal(err)
	}
	var in resourceIn[MCPServerSpec]
	_ = json.Unmarshal([]byte(other), &in)
	spec, sv, err := validateServerSpec(e.srv.cluster, e.srv.operatorTeam, "team-b", "svc2", in.Spec, true)
	if err != nil {
		t.Fatal(err)
	}
	in.Metadata.Labels = map[string]string{"x": "y"} // a metadata change, so a missing check would write
	for _, bad := range []caller{
		{Kind: "Application", Ident: "fleet-ci", CI: true},
		{Kind: "Application", Ident: "fleet-ci", CI: true, BindingUID: "not-a-uuid", CIActorID: 1},
		{Kind: "Application", Ident: "fleet-ci", CI: true, BindingUID: testBindingUID, CIActorID: -1},
	} {
		var audits int
		_ = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events`).Scan(&audits)
		var res SubmitResult
		err = pgx.BeginFunc(ctx, e.db.pool, func(tx pgx.Tx) error {
			row, lerr := lockServerRow(ctx, tx, "team-b", "svc2")
			if lerr != nil {
				return lerr
			}
			var serr error
			res, serr = submitServerTx(ctx, tx, e.srv.cluster, e.srv.operatorTeam, bad, row, in.Metadata, spec, sv, false)
			return serr
		})
		var after int
		_ = e.db.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events`).Scan(&after)
		if err == nil || after != audits || res.Outcome != "" {
			t.Errorf("CI %q/%d on a matching pending hash: err=%v, outcome %q, audit rows %d -> %d", bad.BindingUID, bad.CIActorID, err, res.Outcome, audits, after)
		}
	}

	// The CI audit hook adds its detail to every row.
	c := ciSubmitter()
	c.CIAudit = map[string]any{"sha": "abc"}
	if err = pgx.BeginFunc(ctx, e.db.pool, func(tx pgx.Tx) error {
		return auditV1(ctx, tx, c, "metadata_updated", "MCPServer", "team-b", "svc", nil, nil)
	}); err != nil {
		t.Fatal(err)
	}
	var sha string
	if err = e.db.pool.QueryRow(ctx, `SELECT detail->>'sha' FROM audit_events ORDER BY id DESC LIMIT 1`).Scan(&sha); err != nil || sha != "abc" {
		t.Errorf("CI audit detail: %q %v", sha, err)
	}
}
