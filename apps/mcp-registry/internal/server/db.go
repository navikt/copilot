package server

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB is the pool the retention purge runs on.
type DB struct {
	pool *pgxpool.Pool
}

// OpenDB connects to Postgres and pings it.
func OpenDB(ctx context.Context, dbURL string) (*DB, error) {
	config, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		return nil, fmt.Errorf("parsing db config: %w", err)
	}
	// Simple protocol avoids prepared statements incompatible with PgBouncer transaction mode.
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("creating pgx connection pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("pinging database: %w", err)
	}

	return &DB{pool: pool}, nil
}

// PGEnvDSN builds a DSN from the Nais env vars that share the given prefix.
func PGEnvDSN(prefix string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `'`, `\'`)

	vars := []struct {
		env string
		key string
	}{
		{"PGHOST", "host"},
		{"PGPORT", "port"},
		{"PGDATABASE", "dbname"},
		{"PGUSER", "user"},
		{"PGSSLMODE", "sslmode"},
		{"PGSSLCERT", "sslcert"},
		{"PGSSLKEY", "sslkey"},
		{"PGSSLROOTCERT", "sslrootcert"},
	}
	var parts []string
	for _, v := range vars {
		if val := os.Getenv(prefix + v.env); val != "" {
			parts = append(parts, fmt.Sprintf("%s='%s'", v.key, replacer.Replace(val)))
		}
	}
	return strings.Join(parts, " ")
}

// Close closes the connection pool.
func (s *DB) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

const auditRetention = 90 * 24 * time.Hour

// PurgeExpired deletes audit rows older than auditRetention (#2092) and clears
// the submitter on older version rows. Version rows stay.
func (s *DB) PurgeExpired(ctx context.Context) error {
	cutoff := time.Now().Add(-auditRetention)
	if _, err := s.pool.Exec(ctx, `DELETE FROM registry_audit WHERE at < $1`, cutoff); err != nil {
		return fmt.Errorf("purging audit rows: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE registry_entry_versions SET submitted_by = NULL
		WHERE submitted_at < $1 AND submitted_by IS NOT NULL
	`, cutoff); err != nil {
		return fmt.Errorf("purging version submitters: %w", err)
	}
	return nil
}

// RunRetention calls purge now and on every tick until ctx is done. Failures only log.
func RunRetention(ctx context.Context, purge func(context.Context) error, ticks <-chan time.Time) {
	for {
		if err := purge(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("Retention purge failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok || ctx.Err() != nil {
				return
			}
		}
	}
}
