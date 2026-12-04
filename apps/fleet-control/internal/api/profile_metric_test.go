package api

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/navikt/copilot/fleet-control/internal/metrics"
)

func gaugeOf(c string) float64 { return testutil.ToFloat64(metrics.LegacyProfiles.WithLabelValues(c)) }

func TestLegacyProfileClusters(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	insert := func(ns string, gen int, spec string, revoked bool) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, `INSERT INTO agent_profile_resources (namespace, name) VALUES ($1, 'a') ON CONFLICT DO NOTHING`, ns); err != nil {
			t.Fatal(err)
		}
		if _, err := db.pool.Exec(ctx, `INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, entra_client_id, submitted_by, submitted_by_kind, grant_hashes, revoked_at)
			VALUES ($1, 'a', $2, $3::jsonb, 'v1:x', '00000000-0000-4000-8000-000000000001', 'A111111', 'User', '{}', CASE WHEN $4 THEN now() END)`, ns, gen, spec, revoked); err != nil {
			t.Fatal(err)
		}
	}
	insert("own", 1, `{"identity":{"cluster":"dev-gcp"}}`, false)
	insert("prod", 1, `{"identity":{"cluster":"prod-gcp"}}`, false)
	insert("prod-twice", 1, `{"identity":{"cluster":"prod-gcp"}}`, false)
	insert("prod-twice", 2, `{"identity":{"cluster":"prod-gcp"}}`, false)
	insert("fixed", 1, `{"identity":{"cluster":"prod-gcp"}}`, false)
	insert("fixed", 2, `{"identity":{"cluster":"dev-gcp"}}`, false)
	insert("revoked", 1, `{"identity":{"cluster":"prod-gcp"}}`, true)
	insert("none", 1, `{"identity":{}}`, false)
	insert("blank", 1, `{"identity":{"cluster":""}}`, false)
	insert("odd", 1, `{"identity":{"cluster":"team-x-secret"}}`, false)
	want := map[string]int{"dev-gcp": 0, "prod-gcp": 2, "missing": 2, "other": 1}
	got, err := db.LegacyProfileClusters(ctx, "dev-gcp")
	if err != nil {
		t.Fatal(err)
	}
	for c, n := range want {
		if got[c] != n {
			t.Errorf("%s: got %d, want %d (all: %v)", c, got[c], n, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("labels %v, want exactly %v", got, want)
	}

	metrics.LegacyProfiles.Reset()
	ctx2, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { legacyProfileLoop(ctx2, db, "dev-gcp", 30*time.Millisecond); close(done) }()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("timeout: %s", what)
			}
		}
	}
	waitFor("gauge set at startup", func() bool { return gaugeOf("prod-gcp") == 2 })
	for c, n := range want {
		if v := gaugeOf(c); v != float64(n) {
			t.Errorf("gauge %s = %v, want %d", c, v, n)
		}
	}
	if n := testutil.CollectAndCount(metrics.LegacyProfiles); n != len(want) {
		t.Errorf("%d series, want %d", n, len(want))
	}

	// A later tick picks up a change.
	insert("late", 1, `{"identity":{"cluster":"prod-gcp"}}`, false)
	waitFor("periodic update", func() bool { return gaugeOf("prod-gcp") == 3 })

	// A failed count keeps the last value: unknown is not 0.
	db.pool.Close()
	time.Sleep(150 * time.Millisecond)
	if v := gaugeOf("prod-gcp"); v != 3 {
		t.Errorf("after failed counts prod-gcp = %v, want 3 kept", v)
	}
	cancel()
	<-done
}
