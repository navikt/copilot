package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/navikt/copilot/fleet-control/internal/model"
)

// Store holds the server and snapshot queries on a pool.
type Store struct{ pool *pgxpool.Pool }

// New wraps pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// LockKey serialises migrations and seeding across replicas ("fleetc").
const LockKey int64 = 0x666c65657463

// Seed imports servers as published version 1 in one audited transaction. It
// only runs on an empty servers table, so a second run, or a run after the
// database has become the source of truth, changes nothing. It reports
// whether it imported.
func (d *Store) Seed(ctx context.Context, servers []model.Server, source string) (bool, error) {
	seeded := false
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", LockKey); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM servers)").Scan(&exists); err != nil || exists {
			return err
		}
		for _, s := range servers {
			if err := insertSeeded(ctx, tx, s); err != nil {
				return err
			}
		}
		detail, err := json.Marshal(map[string]any{"source": source, "servers": len(servers)})
		if err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, AuditRow{Actor: "seed", Action: "seed_published", Detail: json.RawMessage(detail)}); err != nil {
			return err
		}
		seeded = true
		return nil
	})
	return seeded, err
}

// ImportMissing adds catalogue entries from allowlist.json that are not in
// the database yet, as published version 1 (owner decision 2026-12-03). It
// never touches an existing server: a row with the same namespace and name,
// or the same registry name in any case, is skipped, whatever its status.
// Routed servers are skipped too, since routes go through approval in
// /fleet. An existing published server with no registry data gets its
// allowlist entry as a new published version (see fillRegistry). It returns
// the registry names it added as new servers.
func (d *Store) ImportMissing(ctx context.Context, servers []model.Server, source string, withRegistry SpecWithRegistry) ([]string, error) {
	var imported []string
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		imported = nil
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", LockKey); err != nil {
			return err
		}
		var filled []string
		for _, s := range servers {
			if s.RegistryName == "" || s.Registry == nil {
				continue
			}
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM servers WHERE namespace = $1 AND name = $2)`, s.Namespace, s.Name).Scan(&exists); err != nil {
				return err
			}
			if exists {
				ok, err := fillRegistry(ctx, tx, s, withRegistry)
				if err != nil {
					return err
				}
				if ok {
					filled = append(filled, s.RegistryName)
				}
				continue
			}
			if s.Route != nil {
				continue
			}
			var taken bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM servers WHERE lower(registry_name) = lower($1))`, s.RegistryName).Scan(&taken); err != nil {
				return err
			}
			if taken {
				continue
			}
			if err := insertSeeded(ctx, tx, s); err != nil {
				return err
			}
			imported = append(imported, s.RegistryName)
		}
		if len(imported) == 0 && len(filled) == 0 {
			return nil
		}
		detail := map[string]any{"source": source, "imported": imported}
		if len(filled) > 0 {
			detail["registryFilled"] = filled
		}
		return InsertAudit(ctx, tx, AuditRow{Actor: "seed", Action: "seed_published", Detail: detail})
	})
	return imported, err
}

// SpecWithRegistry returns spec with its registry entry replaced, and the
// content hash of the result. It lives in the api package, which owns the
// spec type.
type SpecWithRegistry func(spec, registry json.RawMessage) (json.RawMessage, string, error)

// fillRegistry gives a published server that has no registry data a new
// published version carrying s's registry entry. The route fields and the
// spec are copied from the version it replaces, so history and audit stay
// intact. It does nothing when the server is not published, has a pending
// change, has a registry name or registry data already, was never approved,
// has a route other than the one s's gateway remote names, or when another
// server holds the registry name in any case (also if it claims the name
// during the fill), the new content was blocked or revoked before, or a
// blocked or revoked version has no hash yet: team
// data always wins.
func fillRegistry(ctx context.Context, tx pgx.Tx, s model.Server, withRegistry SpecWithRegistry) (bool, error) {
	path := s.GatewayPath
	if s.Route != nil {
		path = s.Route.Path
	}
	if path == "" {
		return false, nil
	}
	// A savepoint, so a lost race on the registry name skips this entry only.
	sp, err := tx.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = sp.Rollback(ctx) }()
	var cur, next int
	var spec *string
	err = sp.QueryRow(ctx, `SELECT s.published_version, (SELECT max(version) + 1 FROM server_versions WHERE namespace = s.namespace AND name = s.name), v.spec::text
		FROM servers s JOIN server_versions v ON v.namespace = s.namespace AND v.name = s.name AND v.version = s.published_version
		WHERE s.namespace = $1 AND s.name = $2 AND s.status = 'published' AND s.pending_version IS NULL
		  AND s.registry_name IS NULL AND v.registry IS NULL AND v.approved_via IS NOT NULL AND v.route_path = $4
		  AND NOT EXISTS (SELECT 1 FROM servers o WHERE lower(o.registry_name) = lower($3))
		  AND NOT EXISTS (SELECT 1 FROM server_versions r WHERE r.namespace = s.namespace AND r.name = s.name AND (r.revoked_at IS NOT NULL OR r.blocked) AND r.spec_hash IS NULL)
		FOR UPDATE OF s`, s.Namespace, s.Name, s.RegistryName, path).Scan(&cur, &next, &spec)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A version without spec is not hashed yet, so it cannot be checked
	// against blocked content: skip it, the next start tries again.
	if spec == nil {
		return false, nil
	}
	raw, h, err := withRegistry(json.RawMessage(*spec), s.Registry)
	if err != nil {
		return false, fmt.Errorf("spec of %s: %w", s.Key(), err)
	}
	newSpec, hash := string(raw), h
	var refused bool
	if err := sp.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM server_versions WHERE namespace = $1 AND name = $2 AND (revoked_at IS NOT NULL OR blocked) AND spec_hash = $3)`,
		s.Namespace, s.Name, hash).Scan(&refused); err != nil {
		return false, err
	}
	if refused {
		return false, nil
	}
	if _, err := sp.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, registry, route_path, target, upstream_url, enabled, tools, submitted_by, published_at, approved_via, spec, spec_hash)
		SELECT namespace, name, $3, $4::jsonb, route_path, target, upstream_url, enabled, tools, 'seed', now(), 'seed', $6::jsonb, $7
		FROM server_versions WHERE namespace = $1 AND name = $2 AND version = $5`, s.Namespace, s.Name, next, string(s.Registry), cur, newSpec, hash); err != nil {
		return false, fmt.Errorf("insert version %s: %w", s.Key(), err)
	}
	if _, err := sp.Exec(ctx, `UPDATE servers SET published_version = $3, registry_name = $4, updated_at = now() WHERE namespace = $1 AND name = $2`,
		s.Namespace, s.Name, next, s.RegistryName); err != nil {
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
			return false, nil
		}
		return false, fmt.Errorf("publish %s: %w", s.Key(), err)
	}
	return true, sp.Commit(ctx)
}

// insertSeeded writes s as published version 1, submitted and approved by the seed.
func insertSeeded(ctx context.Context, tx pgx.Tx, s model.Server) error {
	var regName *string
	if s.RegistryName != "" {
		regName = &s.RegistryName
	}
	if _, err := tx.Exec(ctx, `INSERT INTO servers (namespace, name, registry_name, published_version, status) VALUES ($1, $2, $3, 1, 'published')`, s.Namespace, s.Name, regName); err != nil {
		return fmt.Errorf("insert %s: %w", s.Key(), err)
	}
	var registry *string
	if s.Registry != nil {
		r := string(s.Registry)
		registry = &r
	}
	var path, target, upstream *string
	var tools []string
	enabled := true
	if r := s.Route; r != nil {
		path, target, upstream, tools, enabled = &r.Path, &r.Target, &r.UpstreamURL, r.Tools, r.Enabled
	}
	if _, err := tx.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, registry, route_path, target, upstream_url, enabled, tools, submitted_by, published_at, approved_via)
		VALUES ($1, $2, 1, $3::jsonb, $4, $5, $6, $7, $8, 'seed', now(), 'seed')`, s.Namespace, s.Name, registry, path, target, upstream, enabled, tools); err != nil {
		return fmt.Errorf("insert version %s: %w", s.Key(), err)
	}
	return nil
}

// Servers returns every server at its published version, revoked ones included.
func (d *Store) Servers(ctx context.Context) ([]model.Server, error) {
	return QueryServers(ctx, d.pool)
}

// Querier is a pool or a transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// QueryServers returns every server at its published version through q.
func QueryServers(ctx context.Context, q Querier) ([]model.Server, error) {
	rows, err := q.Query(ctx, `
		SELECT s.namespace, s.name, COALESCE(s.registry_name, ''), s.status,
		       v.registry::text, v.route_path, v.target, v.upstream_url, v.enabled, v.tools,
		       COALESCE(v.spec->>'dataCategory', ''), (v.spec->'toolRisk')::text, COALESCE(v.spec->>'defaultRisk', '')
		FROM servers s JOIN server_versions v
		  ON v.namespace = s.namespace AND v.name = s.name AND v.version = s.published_version
		ORDER BY s.namespace, s.name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Server, error) {
		var s model.Server
		var registry, path, target, upstream *string
		var enabled bool
		var tools []string
		var toolRisk *string
		var defaultRisk string
		if err := row.Scan(&s.Namespace, &s.Name, &s.RegistryName, &s.Status, &registry, &path, &target, &upstream, &enabled, &tools, &s.DataClass, &toolRisk, &defaultRisk); err != nil {
			return s, err
		}
		if registry != nil {
			s.Registry = json.RawMessage(*registry)
		}
		if path != nil {
			s.Route = &model.Route{Path: *path, Target: *target, UpstreamURL: *upstream, Enabled: enabled, Tools: tools}
			if toolRisk != nil {
				if err := json.Unmarshal([]byte(*toolRisk), &s.Route.ToolRisk); err != nil {
					return s, fmt.Errorf("%s/%s: spec.toolRisk: %w", s.Namespace, s.Name, err)
				}
			}
			s.Route.ToolRisk = model.ResolveToolRisk(tools, s.Route.ToolRisk, defaultRisk)
		}
		return s, nil
	})
}

// LatestSnapshot returns the newest stored snapshot of kind, or nil.
func (d *Store) LatestSnapshot(ctx context.Context, kind string) (*model.Snapshot, error) {
	return latestSnapshot(ctx, d.pool, kind)
}

func latestSnapshot(ctx context.Context, q Querier, kind string) (*model.Snapshot, error) {
	s := model.Snapshot{Kind: kind}
	var body string
	err := q.QueryRow(ctx, `SELECT generation, etag, body::text FROM snapshots WHERE kind = $1 ORDER BY generation DESC LIMIT 1`, kind).Scan(&s.Generation, &s.ETag, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.Items = json.RawMessage(body)
	return &s, nil
}

// HasServers reports whether any server exists.
func (d *Store) HasServers(ctx context.Context) (bool, error) {
	var exists bool
	err := d.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM servers)").Scan(&exists)
	return exists, err
}

// SnapshotLockKey is the advisory lock per snapshot kind: concurrent
// requests and replicas build one at a time, so a delayed request cannot
// store stale servers as a newer generation.
func SnapshotLockKey(kind string) int64 {
	if kind == "routes" {
		return LockKey + 1
	}
	return LockKey + 2
}

// Publish builds and stores the next snapshot of kind under its advisory lock.
func (d *Store) Publish(ctx context.Context, kind string, build func(string, []model.Server, *model.Snapshot) (*model.Snapshot, error)) (*model.Snapshot, error) {
	var out *model.Snapshot
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", SnapshotLockKey(kind)); err != nil {
			return err
		}
		servers, err := QueryServers(ctx, tx)
		if err != nil {
			return err
		}
		prev, err := latestSnapshot(ctx, tx, kind)
		if err != nil {
			return err
		}
		next, err := build(kind, servers, prev)
		if err != nil {
			return err
		}
		if next != prev {
			if _, err := tx.Exec(ctx, `INSERT INTO snapshots (kind, generation, etag, body) VALUES ($1, $2, $3, $4::jsonb)`, next.Kind, next.Generation, next.ETag, string(next.Items)); err != nil {
				return err
			}
		}
		out = next
		return nil
	})
	return out, err
}
