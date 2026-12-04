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

// LegacyProfileClusters counts agent profile generations whose
// spec.identity.cluster is not own, by identity cluster (see identityClusters).
// Every label is present, with 0 when none match.
func (d *DB) LegacyProfileClusters(ctx context.Context, own string) (map[string]int, error) {
	rows, err := d.pool.Query(ctx, `SELECT CASE WHEN c IS NULL OR c = '' THEN 'missing' WHEN c IN ('dev-gcp', 'prod-gcp') THEN c ELSE 'other' END, count(*)
		FROM (SELECT spec->'identity'->>'cluster' AS c FROM agent_profile_generations) g
		WHERE c IS DISTINCT FROM $1 GROUP BY 1`, own)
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
	return counts, rows.Err()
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
		}
		for c, n := range counts {
			metrics.LegacyProfiles.WithLabelValues(c).Set(float64(n))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
