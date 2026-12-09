package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/navikt/copilot/fleet-control/internal/model"
)

// Store holds the server and snapshot queries on a pool.
type Store struct {
	pool *pgxpool.Pool
	// Cluster is NAIS_CLUSTER_NAME, the first part of every route target.
	Cluster string
}

// New wraps pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// LockKey serialises migrations across replicas ("fleetc").
const LockKey int64 = 0x666c65657463

// Servers returns every server at its published version, revoked ones included.
func (d *Store) Servers(ctx context.Context) ([]model.Server, error) {
	if d.Cluster == "" {
		return nil, errNoCluster
	}
	return QueryServers(ctx, d.pool, d.Cluster)
}

// errNoCluster keeps targets without a cluster out of every snapshot.
var errNoCluster = errors.New("NAIS_CLUSTER_NAME is not set; route targets need a cluster")

// Querier is a pool or a transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// QueryServers returns every server at its published version through q. The
// route comes from spec alone: path /mcp/<ns>/<name>, target
// <cluster>:<ns>:<spec.upstream.app>. A published version without spec is
// an error, never a server without a route.
func QueryServers(ctx context.Context, q Querier, cluster string) ([]model.Server, error) {
	rows, err := q.Query(ctx, `
		SELECT s.namespace, s.name, COALESCE(s.registry_name, ''), s.status, v.version, v.registry::text, v.spec IS NOT NULL,
		       v.spec->'upstream'->>'app', COALESCE(v.spec->'upstream'->>'url', ''),
		       ARRAY(SELECT jsonb_array_elements_text(COALESCE(v.spec->'allowedTools', '[]'::jsonb))),
		       COALESCE(v.spec->>'dataCategory', ''), (v.spec->'toolRisk')::text, COALESCE(v.spec->>'defaultRisk', '')
		FROM servers s JOIN server_versions v
		  ON v.namespace = s.namespace AND v.name = s.name AND v.version = s.published_version
		ORDER BY s.namespace, s.name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Server, error) {
		var s model.Server
		var version int
		var registry, app, toolRisk *string
		var hasSpec bool
		var url, defaultRisk string
		var tools []string
		if err := row.Scan(&s.Namespace, &s.Name, &s.RegistryName, &s.Status, &version, &registry, &hasSpec, &app, &url, &tools, &s.DataClass, &toolRisk, &defaultRisk); err != nil {
			return s, err
		}
		if !hasSpec {
			return s, fmt.Errorf("%s/%s: published version %d has no spec; BackfillSpecs fills it from the legacy columns at startup; if that failed, fix the row by hand", s.Namespace, s.Name, version)
		}
		if registry != nil {
			s.Registry = json.RawMessage(*registry)
		}
		if app != nil {
			s.Route = &model.Route{Path: "/mcp/" + s.Namespace + "/" + s.Name, Target: cluster + ":" + s.Namespace + ":" + *app, UpstreamURL: url, Enabled: true, Tools: tools}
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
	if kind == "routes" && d.Cluster == "" {
		return nil, errNoCluster
	}
	var out *model.Snapshot
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", SnapshotLockKey(kind)); err != nil {
			return err
		}
		servers, err := QueryServers(ctx, tx, d.Cluster)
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
