package api

import (
	"context"
	"testing"
)

// New jobs carry {issuer, subject}, and a person's job keeps NULL, not ”
// (#2896). The backfill of rows from before 012 is covered in internal/store.
func TestRealPostgresIdentityIssuerSubject(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	var withOrderer, persons int

	// New writes: refused without an issuer, both forms with one.
	entraIssuer = ""
	e.want(503, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "refused", ""))
	entraIssuer = testIssuer
	e.want(201, "POST", nsBase+"team-a/agentjobs", delegated("A333333"), jobJSON("team-a", "first", ""))
	e.want(201, "POST", nsBase+"team-a/agentjobs", person("A111111"), jobJSON("team-a", "mine", studioRef))
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE name = 'first' AND orderer_issuer = $1 AND orderer_client = orderer_client_id AND orderer_sub = orderer_subject),
		count(*) FILTER (WHERE name = 'mine' AND orderer_issuer IS NULL AND orderer_client IS NULL AND orderer_sub IS NULL) FROM runtime_jobs`, testIssuer).Scan(&withOrderer, &persons); err != nil || withOrderer != 1 || persons != 1 {
		t.Fatalf("new jobs: delegated %d person %d %v", withOrderer, persons, err)
	}
	// The schema refuses a half identity and a verified row with none.
	for _, q := range []string{
		`UPDATE runtime_jobs SET orderer_sub = NULL WHERE name = 'first'`,
		`UPDATE runtime_jobs SET orderer_issuer = 'x' WHERE name = 'mine'`,
	} {
		if _, err := e.db.pool.Exec(ctx, q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
}

const otherClientID = "77777777-7777-4777-8777-777777777777"
