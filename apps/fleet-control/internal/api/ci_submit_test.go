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
	spec, sv, err := validateServerSpec(e.srv.cluster, e.srv.operatorTeam, ns, name, in.Spec)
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
		res, serr = submitServerTx(context.Background(), tx, ciSubmitter(), row, in.Metadata, spec, sv, tag.RowsAffected() == 1, false)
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

// Both constraints on real PostgreSQL: CI needs no oid and a binding; User still needs an oid.
func TestRealPostgresCIConstraints(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO servers (namespace, name, status) VALUES ('team-b', 'c', 'draft')`); err != nil {
		t.Fatal(err)
	}
	insert := func(v int, kind string, oid, binding, actor any, origin string) error {
		_, err := e.db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, registry, enabled, submitted_by, submitted_by_kind, submitted_by_oid, binding_uid, ci_actor_id, origin, spec, spec_hash)
			VALUES ('team-b', 'c', $1, '{}', true, 'x', $2, $3::uuid, $4::uuid, $5, $6, '{}', 'v1:sha256:00')`, v, kind, oid, binding, actor, origin)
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
		{"CI as person origin", "CI", nil, testBindingUID, 1, "person", false},
		{"User without oid", "User", nil, nil, nil, "person", false},
		{"User with binding", "User", oid, testBindingUID, nil, "person", false},
		{"User", "User", oid, nil, nil, "person", true},
	} {
		if err := insert(10+i, tc.kind, tc.oid, tc.binding, tc.actor, tc.origin); (err == nil) != tc.ok {
			t.Errorf("%s: ok=%v, err=%v", tc.name, tc.ok, err)
		}
	}
	// A person approves the CI generation; that person's oid is required.
	if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET approved_by = 'C222222', approved_by_oid = NULL, approved_via = 'platform', approved_at = now() WHERE name = 'c' AND version = 10`); err == nil {
		t.Error("a CI generation approved without an approver oid was accepted")
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET approved_by = 'C222222', approved_by_oid = $1::uuid, approved_via = 'platform', approved_at = now() WHERE name = 'c' AND version = 10`, testOid("C222222")); err != nil {
		t.Errorf("a person approving a CI generation: %v", err)
	}
}
