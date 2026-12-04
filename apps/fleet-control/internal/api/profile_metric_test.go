package api

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/navikt/copilot/fleet-control/internal/metrics"
)

func TestLegacyProfileClusters(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	insert := func(ns, spec string) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, `INSERT INTO agent_profile_resources (namespace, name) VALUES ($1, 'a')`, ns); err != nil {
			t.Fatal(err)
		}
		if _, err := db.pool.Exec(ctx, `INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, entra_client_id, submitted_by, submitted_by_kind, grant_hashes)
			VALUES ($1, 'a', 1, $2::jsonb, 'v1:x', '00000000-0000-4000-8000-000000000001', 'A111111', 'User', '{}')`, ns, spec); err != nil {
			t.Fatal(err)
		}
	}
	insert("own", `{"identity":{"cluster":"dev-gcp"}}`)
	insert("prod", `{"identity":{"cluster":"prod-gcp"}}`)
	insert("prod2", `{"identity":{"cluster":"prod-gcp"}}`)
	insert("none", `{"identity":{}}`)
	insert("blank", `{"identity":{"cluster":""}}`)
	insert("odd", `{"identity":{"cluster":"team-x-secret"}}`)
	got, err := db.LegacyProfileClusters(ctx, "dev-gcp")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"dev-gcp": 0, "prod-gcp": 2, "missing": 2, "other": 1}
	for c, n := range want {
		if got[c] != n {
			t.Errorf("%s: got %d, want %d (all: %v)", c, got[c], n, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("labels %v, want exactly %v", got, want)
	}

	ctx2, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { legacyProfileLoop(ctx2, db, "dev-gcp", time.Hour); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for testutil.ToFloat64(metrics.LegacyProfiles.WithLabelValues("prod-gcp")) != 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if v := testutil.ToFloat64(metrics.LegacyProfiles.WithLabelValues("prod-gcp")); v != 2 {
		t.Errorf("gauge prod-gcp = %v, want 2 at startup", v)
	}
}
