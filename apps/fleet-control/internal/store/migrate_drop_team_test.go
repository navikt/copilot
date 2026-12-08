package store

import (
	"context"
	"testing"
)

// F180: the migration closes what waited only for the team, decided from the
// rows (approvals, grants, known workloads), and leaves what still waits for
// team copilot or another team's grant, with its own team's grants given.
func TestMigrationDropTeamApprovalSweep(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.migrateTo(ctx, "20261209T1000_ci_submitter.sql"); err != nil {
		t.Fatal(err)
	}
	spec := func(grants ...string) string {
		out := `{"principal":"Delegated","grants":[`
		for i, g := range grants {
			if i > 0 {
				out += ","
			}
			ns, name := g[:1], g[2:]
			out += `{"serverRef":{"namespace":"` + ns + `","name":"` + name + `"}}`
		}
		return out + `]}`
	}
	for _, q := range []string{
		`INSERT INTO repository_bindings (namespace, name, repository_id, repository_owner_id, proposed_by, proposed_by_oid) VALUES ('t', 'pending', 1, 9, 'A111111', '` + oidA + `')`,
		`INSERT INTO repository_bindings (namespace, name, repository_id, repository_owner_id, proposed_by, proposed_by_oid, approved_by, approved_by_oid, approved_generation, approved_at)
			VALUES ('t', 'live', 2, 9, 'A111111', '` + oidA + `', 'B222222', '` + oidB1 + `', 1, now())`,

		// k is live with app1; w1 waits only for the team (app1 is known); w2 waits for team copilot (app2 is new).
		`INSERT INTO workload_binding_resources (namespace, name, published_generation) VALUES ('t', 'k', 1)`,
		`INSERT INTO workload_binding_resources (namespace, name) VALUES ('t', 'w1'), ('t', 'w2')`,
		`INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind, submitted_by_oid)
			SELECT 't', n, 1, '{"profileRef":{"name":"p"}}', 'v1:' || n, true, 'A111111', 'User', '` + oidA + `' FROM unnest(ARRAY['k', 'w1', 'w2']) n`,
		`INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at, live) VALUES
			('t', 'k', 1, 'dev-gcp', 't', 'app1', '11111111-1111-4111-8111-111111111111', now(), true),
			('t', 'w1', 1, 'dev-gcp', 't', 'app1', '11111111-1111-4111-8111-111111111111', now(), false),
			('t', 'w2', 1, 'dev-gcp', 't', 'app2', '22222222-2222-4222-8222-222222222222', now(), false)`,
		`UPDATE workload_binding_resources SET pending_generation = 1 WHERE name IN ('w1', 'w2')`,
		// Left over: a team row, and an operator row by the submitter; both go.
		`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid) VALUES
			('t', 'w2', 1, 'team', 'v1:w2', 'B222222', '` + oidB1 + `'), ('t', 'w2', 1, 'operator', 'v1:w2', 'A111111', '` + oidA + `')`,

		// pteam has every grant; pcross waits for team o, by a person; pmixed too, seeded.
		`INSERT INTO agent_profile_resources (namespace, name) VALUES ('t', 'pteam'), ('t', 'pcross'), ('t', 'pmixed')`,
		`INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, submitted_by, submitted_by_kind, submitted_by_oid, grant_hashes) VALUES
			('t', 'pteam', 1, '` + spec("t/s1") + `', 'v1:a', 'A111111', 'User', '` + oidA + `', '{"t/s1":"h1"}'),
			('t', 'pcross', 1, '` + spec("t/s1", "o/s2") + `', 'v1:b', 'A111111', 'User', '` + oidA + `', '{"t/s1":"h1","o/s2":"h2"}'),
			('t', 'pmixed', 1, '` + spec("t/s1", "o/s2") + `', 'v1:c', 'seed', 'System', NULL, '{"t/s1":"h1","o/s2":"h2"}')`,
		`INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by, granted_by_oid) VALUES ('t', 'pteam', 1, 't/s1', 'h1', 'B222222', '` + oidB1 + `')`,
		`UPDATE agent_profile_resources SET pending_generation = 1`,
		`INSERT INTO agent_profile_operator_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid) VALUES ('t', 'pcross', 1, 'v1:b', 'A111111', '` + oidA + `')`,
	} {
		if _, err := db.pool.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	count := func(q string) int {
		t.Helper()
		var n int
		if err := db.pool.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatal(q, err)
		}
		return n
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM repository_bindings WHERE name = 'pending' AND revoked_at IS NOT NULL AND revoked_reason = 'F162 drop-team-approval'`: 1,
		`SELECT count(*) FROM repository_bindings WHERE name = 'live' AND revoked_at IS NULL`:                                                       1,
		`SELECT count(*) FROM workload_binding_resources WHERE name = 'w1' AND pending_generation IS NULL`:                                          1,
		`SELECT count(*) FROM workload_binding_resources WHERE name = 'w2' AND pending_generation = 1`:                                              1,
		`SELECT count(*) FROM agent_profile_resources WHERE name = 'pteam' AND pending_generation IS NULL`:                                          1,
		`SELECT count(*) FROM agent_profile_grants WHERE name = 'pteam' AND lapsed_at IS NOT NULL`:                                                  1,
		`SELECT count(*) FROM agent_profile_resources WHERE name = 'pcross' AND pending_generation = 1`:                                             1,
		`SELECT count(*) FROM agent_profile_grants WHERE name = 'pcross' AND server = 't/s1' AND granted_by = 'A111111' AND content_hash = 'h1'`:    1,
		`SELECT count(*) FROM agent_profile_grants WHERE name = 'pcross' AND server = 'o/s2'`:                                                       0,
		`SELECT count(*) FROM agent_profile_resources WHERE name = 'pmixed' AND pending_generation IS NULL`:                                         1,
		`SELECT count(*) FROM audit_events WHERE action = 'pending_closed' AND actor_kind = 'System'`:                                               3,
		`SELECT count(*) FROM audit_events WHERE action = 'repository_binding_revoked' AND name = 'pending'`:                                        1,
		`SELECT count(*) FROM workload_binding_approvals`:                                                                                           0,
		`SELECT count(*) FROM agent_profile_operator_approvals`:                                                                                     0,
	} {
		if got := count(q); got != want {
			t.Errorf("%s: got %d, want %d", q, got, want)
		}
	}
	// The four-eyes constraint is gone: the creator is the approver now.
	if _, err := db.pool.Exec(ctx, `INSERT INTO repository_bindings (namespace, name, repository_id, repository_owner_id, proposed_by, proposed_by_oid, approved_by, approved_by_oid, approved_generation, approved_at)
		VALUES ('t', 'self', 3, 9, 'A111111', '`+oidA+`', 'A111111', '`+oidA+`', 1, now())`); err != nil {
		t.Fatalf("a binding approved by its creator: %v", err)
	}
}
