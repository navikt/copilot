package api

import (
	"context"
	"log/slog"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/metrics"
)

// identityClusters are the values the metric label can take. A workload's
// cluster string is user input, so anything else folds into "other".
var identityClusters = []string{"dev-gcp", "prod-gcp", "missing", "other"}

// LegacyProfileClusters counts workload bindings whose newest, unrevoked
// generation has a workload in another cluster than own, once per binding
// and cluster (see identityClusters). Every label is present, with 0 when
// none match. Since #3756 the app lives on the binding, not the profile.
func (d *DB) LegacyProfileClusters(ctx context.Context, own string) (map[string]int, error) {
	rows, err := d.pool.Query(ctx, `SELECT c, count(*) FROM (
		SELECT DISTINCT newest.namespace, newest.name, CASE WHEN w.cluster IN ('dev-gcp', 'prod-gcp') THEN w.cluster ELSE 'other' END AS c
		FROM (SELECT DISTINCT ON (namespace, name) namespace, name, generation, revoked_at FROM workload_binding_generations ORDER BY namespace, name, generation DESC) newest
		JOIN workload_binding_resources r ON r.namespace = newest.namespace AND r.name = newest.name
		JOIN workload_binding_workloads w ON w.namespace = newest.namespace AND w.name = newest.name AND w.generation = newest.generation
		WHERE newest.revoked_at IS NULL AND NOT r.revoked AND w.cluster IS DISTINCT FROM NULLIF($1::text, '')) b GROUP BY c`, own)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int, len(identityClusters))
	for _, c := range identityClusters {
		counts[c] = 0
	}
	for rows.Next() {
		var c string
		var n int
		if err := rows.Scan(&c, &n); err != nil {
			return nil, err
		}
		counts[c] = n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}

// legacyProfileLoop sets the gauge now and every interval until ctx ends. A
// failed count keeps the last value: unknown is not 0.
func legacyProfileLoop(ctx context.Context, d *DB, own string, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		counts, err := d.LegacyProfileClusters(qctx, own)
		cancel()
		if err != nil {
			slog.Error("legacy profile count failed", "error", err)
		} else {
			for c, n := range counts {
				metrics.LegacyProfiles.WithLabelValues(c).Set(float64(n))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
