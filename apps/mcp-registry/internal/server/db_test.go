package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRunRetention_PurgesOnStartAndEachTickAndSurvivesErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ticks := make(chan time.Time, 1)
	calls := make(chan int)
	done := make(chan struct{})
	go func() {
		defer close(done)
		count := 0
		RunRetention(ctx, func(ctx context.Context) error {
			count++
			select {
			case calls <- count:
			case <-ctx.Done():
			}
			if count == 1 {
				return errors.New("purge failed")
			}
			return nil
		}, ticks)
	}()
	for want := 1; want <= 3; want++ {
		if want > 1 {
			ticks <- time.Now()
		}
		select {
		case got := <-calls:
			if got != want {
				t.Fatalf("purge call = %d, want %d", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("waiting for purge call %d: %v", want, ctx.Err())
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("retention did not stop after cancellation")
	}
}

func TestPurgeExpired_RetentionKeepsRecent(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := OpenDB(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("retention_%d", time.Now().UnixNano())
	if _, err = admin.pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, dropErr := admin.pool.Exec(cleanupCtx, "DROP SCHEMA "+schema+" CASCADE"); dropErr != nil {
			t.Error(dropErr)
		}
	}()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	db := &DB{pool: pool}
	defer db.Close()
	for _, query := range []string{
		`CREATE TABLE registry_entry_versions (name text, version integer, entry jsonb, submitted_by text NULL, submitted_at timestamptz DEFAULT now())`,
		`CREATE TABLE registry_audit (id bigserial, at timestamptz DEFAULT now(), actor text, action text, name text)`,
		`INSERT INTO registry_entry_versions (name, version, entry, submitted_by, submitted_at) VALUES
    ('example', 1, '{}', 'old', now() - interval '91 days'), ('example', 2, '{}', 'fresh', DEFAULT)`,
		`INSERT INTO registry_audit (actor, action, name, at) VALUES
    ('old', 'submit', 'example', now() - interval '91 days'), ('fresh', 'submit', 'example', DEFAULT)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	var auditCount, freshAudit, versionCount, oldCleared, freshKept int
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE actor = 'fresh') FROM registry_audit`).Scan(&auditCount, &freshAudit); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 || freshAudit != 1 {
		t.Fatalf("audit rows = %d, fresh = %d; want 1 each", auditCount, freshAudit)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE version = 1 AND submitted_by IS NULL),
   count(*) FILTER (WHERE version = 2 AND submitted_by = 'fresh') FROM registry_entry_versions`).Scan(&versionCount, &oldCleared, &freshKept); err != nil {
		t.Fatal(err)
	}
	if versionCount != 2 || oldCleared != 1 || freshKept != 1 {
		t.Fatalf("version rows = %d, old cleared = %d, fresh kept = %d; want 2, 1, 1", versionCount, oldCleared, freshKept)
	}
}
