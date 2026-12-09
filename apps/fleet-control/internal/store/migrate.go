package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Migrate applies the embedded migrations once each, under an advisory lock.
func (d *Store) Migrate(ctx context.Context) error { return d.migrateTo(ctx, "") }

// migrateTo applies migrations up to and including last ("" for all), so a
// test can stand where an older image left the schema.
func (d *Store) migrateTo(ctx context.Context, last string) error {
	if _, err := d.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		if last != "" && name > last {
			break
		}
		if strings.HasSuffix(name, ".notx.sql") {
			if err := d.migrateNoTx(ctx, name); err != nil {
				return fmt.Errorf("migration %s: %w", name, err)
			}
			continue
		}
		err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", LockKey); err != nil {
				return err
			}
			var done bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)", name).Scan(&done); err != nil || done {
				return err
			}
			sql, err := migrationFS.ReadFile("migrations/" + name)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, string(sql)); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", name)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	return nil
}

// notxLockKey serialises *.notx.sql migrations across replicas.
const notxLockKey = LockKey + 3

const breakGlassLockKey = LockKey + 4

// breakGlassUnlockSQL is a var so a test can make the unlock fail.
var breakGlassUnlockSQL = "SELECT pg_advisory_unlock($1)"

// migrateNoTx runs a *.notx.sql migration statement by statement outside a
// transaction, for CREATE INDEX CONCURRENTLY. It polls pg_try_advisory_lock:
// a replica blocked in pg_advisory_lock would hold a snapshot the concurrent
// build waits for. The file must be safe to run again from the start, since
// it is recorded only after it succeeds. Statements are split on ";", so a
// notx file must not have one inside a literal or comment.
func (d *Store) migrateNoTx(ctx context.Context, name string) error {
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	for {
		var got bool
		if lerr := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", notxLockKey).Scan(&got); lerr != nil {
			return lerr
		}
		if got {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", notxLockKey) //nolint:errcheck // the lock also ends with the session
	var done bool
	if qerr := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)", name).Scan(&done); qerr != nil || done {
		return qerr
	}
	sql, err := migrationFS.ReadFile("migrations/" + name)
	if err != nil {
		return err
	}
	for _, stmt := range strings.Split(string(sql), ";") {
		if !hasSQL(stmt) {
			continue
		}
		if _, xerr := conn.Exec(ctx, stmt); xerr != nil {
			return xerr
		}
	}
	_, err = conn.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", name)
	return err
}

// hasSQL reports whether s holds more than blanks and -- comments.
func hasSQL(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "--") {
			return true
		}
	}
	return false
}

// RevokeAuditChange re-runs 006 so a later re-grant to the runtime role is
// removed before CheckAuditLocked runs. Needs the owner pool.
func (d *Store) RevokeAuditChange(ctx context.Context) error {
	sql, err := migrationFS.ReadFile("migrations/006_audit_revoke.sql")
	if err != nil {
		return err
	}
	if _, err := d.pool.Exec(ctx, string(sql)); err != nil {
		return fmt.Errorf("revoke audit_events rights: %w", err)
	}
	if _, err := d.pool.Exec(ctx, revokeResourceStatus); err != nil {
		return fmt.Errorf("revoke resource_status rights: %w", err)
	}
	return nil
}

// revokeResourceStatus leaves only SELECT on resource_status to non-owners:
// the definer trigger on audit_events is its only writer, and a runtime
// write could forge or clear a platform revocation (009).
const revokeResourceStatus = `REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON resource_status FROM PUBLIC;
DO $$
DECLARE r record;
BEGIN
    FOR r IN SELECT DISTINCT a.grantee::regrole AS grantee
             FROM pg_class c, aclexplode(c.relacl) a
             WHERE c.oid = 'resource_status'::regclass AND a.grantee <> 0 AND a.grantee <> c.relowner
               AND a.privilege_type <> 'SELECT'
             UNION
             SELECT a.grantee::regrole
             FROM pg_attribute att, aclexplode(att.attacl) a
             WHERE att.attrelid = 'resource_status'::regclass AND a.grantee <> 0
               AND a.privilege_type <> 'SELECT'
    LOOP
        EXECUTE format('REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON resource_status FROM %s', r.grantee);
    END LOOP;
END $$;`

// CheckAuditLocked fails unless the connected role is not the owner of
// audit_events and holds none of the rights to change it (#2631), nor to
// write resource_status (009).
func (d *Store) CheckAuditLocked(ctx context.Context) error { return checkAuditLocked(ctx, d.pool) }

func checkAuditLocked(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) error {
	var owner, canChange bool
	err := q.QueryRow(ctx, `SELECT pg_has_role(current_user, c.relowner, 'USAGE'),
		has_table_privilege(c.oid, 'UPDATE') OR has_table_privilege(c.oid, 'DELETE')
		OR has_table_privilege(c.oid, 'TRUNCATE') OR has_table_privilege(c.oid, 'TRIGGER')
		OR has_any_column_privilege(c.oid, 'UPDATE')
		OR has_sequence_privilege('audit_events_id_seq', 'UPDATE')
		OR has_table_privilege('resource_status', 'INSERT') OR has_table_privilege('resource_status', 'UPDATE')
		OR has_table_privilege('resource_status', 'DELETE') OR has_table_privilege('resource_status', 'TRUNCATE')
		OR has_table_privilege('resource_status', 'TRIGGER')
		OR has_any_column_privilege('resource_status', 'INSERT') OR has_any_column_privilege('resource_status', 'UPDATE')
		FROM pg_class c WHERE c.oid = 'audit_events'::regclass`).Scan(&owner, &canChange)
	if err != nil {
		return fmt.Errorf("check audit_events rights: %w", err)
	}
	if owner || canChange {
		return fmt.Errorf("runtime role can change audit_events (owner=%t, change rights=%t); refusing to start", owner, canChange)
	}
	return nil
}

// PruneAudit deletes audit rows older than 90 days (#2762). Needs the owner
// pool: the runtime role has no DELETE right, and the trigger refuses
// younger rows and sessions without fleet.audit_retention.
// shortcut: deletes without export; the export target is not decided (#2762).
func (d *Store) PruneAudit(ctx context.Context) (int64, error) {
	var n int64
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL fleet.audit_retention = 'on'`); err != nil {
			return err
		}
		// Status reads resource_status, not these rows (009).
		tag, err := tx.Exec(ctx, `DELETE FROM audit_events WHERE at < now() - interval '90 days'`)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// revokeBreakGlassSQL takes EXECUTE on the break-glass function from every
// role but the owner and a NOLOGIN, non-superuser fleet_break_glass. It runs first and on its own, so
// a failure to make the role never leaves another grant in place.
const revokeBreakGlassSQL = `REVOKE ALL ON FUNCTION public.fleet_break_glass_engage(text, text, text) FROM PUBLIC;
DO $$
DECLARE r record;
BEGIN
    -- fleet_break_glass is skipped below, so take any grant option from it
    -- and, with CASCADE, every grant it made onward.
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'fleet_break_glass') THEN
        REVOKE GRANT OPTION FOR EXECUTE ON FUNCTION public.fleet_break_glass_engage(text, text, text) FROM fleet_break_glass CASCADE;
    END IF;
    FOR r IN SELECT DISTINCT a.grantee
             FROM pg_proc p, aclexplode(p.proacl) a
             WHERE p.oid = 'public.fleet_break_glass_engage(text, text, text)'::regprocedure
               AND a.grantee <> 0 AND a.grantee <> p.proowner
               AND NOT (pg_get_userbyid(a.grantee) = 'fleet_break_glass'
                        AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'fleet_break_glass' AND NOT rolcanlogin AND NOT rolsuper))
    LOOP
        EXECUTE format('REVOKE EXECUTE ON FUNCTION public.fleet_break_glass_engage(text, text, text) FROM %I CASCADE', pg_get_userbyid(r.grantee));
    END LOOP;
END $$`

// ErrBreakGlassRoleMissing means fleet_break_glass does not exist. The app
// never creates it: the owner lacks CREATEROLE in Cloud SQL, so a person with
// CREATEROLE makes it once (README, Break-glass role).
var ErrBreakGlassRoleMissing = errors.New("role fleet_break_glass does not exist; create it once: CREATE ROLE fleet_break_glass NOLOGIN")

// ensureBreakGlassSQL refuses a fleet_break_glass that can log in and grants
// it only EXECUTE on the function. It runs only when the role exists.
const ensureBreakGlassSQL = `DO $$
BEGIN
    -- revokeBreakGlassSQL has already taken EXECUTE from such a role.
    IF (SELECT rolcanlogin OR rolsuper FROM pg_roles WHERE rolname = 'fleet_break_glass') THEN
        RAISE EXCEPTION 'fleet_break_glass must be a NOLOGIN, non-superuser role';
    END IF;
    GRANT USAGE ON SCHEMA public TO fleet_break_glass;
    GRANT EXECUTE ON FUNCTION public.fleet_break_glass_engage(text, text, text) TO fleet_break_glass;
END $$`

// EnsureBreakGlass runs at every start with the owner pool. It takes EXECUTE
// from every other role first, so a missing role leaves the function callable
// by the owner only, and returns ErrBreakGlassRoleMissing.
func (d *Store) EnsureBreakGlass(ctx context.Context) error {
	// Replicas starting together would race on the function's ACL ("tuple
	// concurrently updated"); one lock per start keeps them in line.
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err = conn.Exec(ctx, "SELECT pg_advisory_lock($1)", breakGlassLockKey); err != nil {
		return err
	}
	defer func() {
		// A session that kept the lock must never go back to the pool: close it.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, uerr := conn.Exec(cctx, breakGlassUnlockSQL, breakGlassLockKey); uerr != nil {
			closeCtx, closeCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer closeCancel()
			_ = conn.Hijack().Close(closeCtx)
		}
	}()
	if _, err = conn.Exec(ctx, revokeBreakGlassSQL); err != nil {
		return err
	}
	var exists bool
	if err = conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'fleet_break_glass')`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrBreakGlassRoleMissing
	}
	_, err = conn.Exec(ctx, ensureBreakGlassSQL)
	return err
}
