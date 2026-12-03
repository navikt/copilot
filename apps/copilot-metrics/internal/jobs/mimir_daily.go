package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/navikt/copilot/apps/copilot-metrics/internal/fetchers"
	"github.com/navikt/copilot/apps/copilot-metrics/internal/storage"
)

// mimirRange resolves --mimir-from/--mimir-to/--mimir-backfill to closed UTC days.
// Mimir keeps 90 days. A normal run may reach 60 days back: further back, a day's
// 28-day reach window is cut by retention, and its rows would replace complete
// ones. --mimir-backfill accepts that to save days before they expire.
func mimirRange(now time.Time, fromStr, toStr string, backfill bool) (time.Time, time.Time, error) {
	yesterday := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	maxBack := 60
	from, to := yesterday, yesterday
	if backfill {
		maxBack = 88 // 89 days including yesterday
		from = yesterday.AddDate(0, 0, -maxBack)
	}
	var err error
	if fromStr != "" {
		if from, err = time.Parse("2006-01-02", fromStr); err != nil {
			return from, to, fmt.Errorf("--mimir-from: %w", err)
		}
	}
	if toStr != "" {
		if to, err = time.Parse("2006-01-02", toStr); err != nil {
			return from, to, fmt.Errorf("--mimir-to: %w", err)
		}
	}
	if from.Before(yesterday.AddDate(0, 0, -maxBack)) {
		return from, to, fmt.Errorf("--mimir-from %s is too close to Mimir retention; max %d days back", from.Format("2006-01-02"), maxBack)
	}
	if to.After(yesterday) || from.After(to) {
		return from, to, fmt.Errorf("range must be closed days with from <= to (from %s, to %s)", from.Format("2006-01-02"), to.Format("2006-01-02"))
	}
	return from, to, nil
}

// runMimirDaily copies each day in [from, to] and replaces any earlier copy.
// A day with no rows is an error and leaves BigQuery untouched, so a rerun
// past Mimir's retention never wipes history.
func runMimirDaily(ctx context.Context, m *fetchers.MimirClient, bq *storage.BigQueryClient, from, to time.Time) error {
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		rows, err := fetchers.CollectMimirDay(ctx, m, day)
		if err != nil {
			return fmt.Errorf("%s: %w", day.Format("2006-01-02"), err)
		}
		if len(rows) == 0 {
			return fmt.Errorf("%s: Mimir returned no rows", day.Format("2006-01-02"))
		}
		if err := bq.ReplaceMimirDay(ctx, day, rows); err != nil {
			return fmt.Errorf("%s: %w", day.Format("2006-01-02"), err)
		}
		slog.Info("Copied Mimir aggregates", "day", day.Format("2006-01-02"), "rows", len(rows))
	}
	return nil
}
