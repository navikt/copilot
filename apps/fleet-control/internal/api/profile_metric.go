package api

import (
	"context"
	"log/slog"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/metrics"
)

// identityClusters are the values the metric label can take. A profile's own
// cluster string is user input, so anything else folds into "other".
var identityClusters = []string{"dev-gcp", "prod-gcp", "missing", "other"}

// LegacyProfileClusters counts agent profiles whose newest, unrevoked
// generation has a spec.identity.cluster other than own, by identity cluster
// (see identityClusters). Every label is present, with 0 when none match.
func (d *DB) LegacyProfileClusters(ctx context.Context, own string) (map[string]int, error) {
	rows, err := d.pool.Query(ctx, `SELECT CASE WHEN c IS NULL THEN 'missing' WHEN c IN ('dev-gcp', 'prod-gcp') THEN c ELSE 'other' END, count(*)
		FROM (SELECT NULLIF(spec->'identity'->>'cluster', '') AS c FROM (
			SELECT DISTINCT ON (namespace, name) spec, revoked_at FROM agent_profile_generations ORDER BY namespace, name, generation DESC
		) newest WHERE revoked_at IS NULL) g
		WHERE c IS DISTINCT FROM NULLIF($1::text, '') GROUP BY 1`, own)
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
