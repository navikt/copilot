package store

import (
	"context"
	"testing"
	"time"
)

func TestMigrationDeadlineBackfill(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.migrateTo(ctx, "20261204T1400_idempotency_request_hash.sql"); err != nil {
		t.Fatal(err)
	}
	job := func(state string, attempts int) int64 {
		var id int64
		if err := db.pool.QueryRow(ctx, `INSERT INTO runtime_jobs (team, kind, created_by, state, attempts) VALUES ('team-a', 'k', 'A111111', $1, $2) RETURNING id`, state, attempts).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	lease := func(job int64, token, created, expires string, ended bool) {
		if _, err := db.pool.Exec(ctx, `INSERT INTO runtime_leases (job_id, runtime, claim_token, created_at, expires_at, ended_at)
			VALUES ($1, 'rt', $2, now() - $3::interval, now() + $4::interval, CASE WHEN $5 THEN now() END)`, job, token, created, expires, ended); err != nil {
			t.Fatal(err)
		}
	}
	// Retried: first lease 2 h ago, so its deadline has passed and the live lease is cut to it.
	old := job("leased", 2)
	lease(old, "tok-old-1", "2 hours", "-1 hour", true)
	lease(old, "tok-old-2", "10 minutes", "1 minute", false)
	// Claimed 10 minutes ago: deadline 50 minutes ahead, lease untouched.
	recent := job("leased", 1)
	lease(recent, "tok-recent", "10 minutes", "1 minute", false)
	fresh := job("queued", 0)

	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	read := func(id int64) (deadline *time.Time, expires *time.Time) {
		if err := db.pool.QueryRow(ctx, `SELECT j.deadline_at, (SELECT max(expires_at) FROM runtime_leases WHERE job_id = j.id AND ended_at IS NULL)
			FROM runtime_jobs j WHERE j.id = $1`, id).Scan(&deadline, &expires); err != nil {
			t.Fatal(err)
		}
		return
	}
	d, e := read(old)
	if d == nil || time.Since(*d) < 59*time.Minute || time.Since(*d) > 61*time.Minute || e == nil || !e.Equal(*d) {
		t.Errorf("retried job: deadline %v, lease %v", d, e)
	}
	d, e = read(recent)
	if d == nil || time.Until(*d) < 49*time.Minute || time.Until(*d) > 51*time.Minute || e == nil || time.Until(*e) > 2*time.Minute {
		t.Errorf("recent job: deadline %v, lease %v", d, e)
	}
	if d, _ = read(fresh); d != nil {
		t.Errorf("never-claimed job got a deadline: %v", d)
	}
}
