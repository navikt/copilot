package budget

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// F22/F23 retention (PRD kostnadsinnsikt/prd-budsjett-og-paafyll.md). Each
// step is one idempotent statement, so two replicas running it at once is
// harmless.
const budgetRetentionDays = 400

// Last pass: rows past their limit (0 when retention works) and the age in
// days of the oldest free text and the oldest raise or profile row.
var (
	budgetRetentionOverdue   atomic.Int64
	budgetOldestFreeTextDays atomic.Int64
	budgetOldestRowDays      atomic.Int64
	budgetRetentionLastOK    atomic.Int64 // unix seconds of the last pass without errors
)

func BudgetRetentionMetrics() string {
	return fmt.Sprintf(`
# HELP copilot_api_budget_retention_overdue Budget rows past their retention limit after the last retention pass
# TYPE copilot_api_budget_retention_overdue gauge
copilot_api_budget_retention_overdue %d
# HELP copilot_api_budget_oldest_free_text_days Age in days of the oldest stored raise free text
# TYPE copilot_api_budget_oldest_free_text_days gauge
copilot_api_budget_oldest_free_text_days %d
# HELP copilot_api_budget_oldest_row_days Age in days of the oldest raise or profile row
# TYPE copilot_api_budget_oldest_row_days gauge
copilot_api_budget_oldest_row_days %d
# HELP copilot_api_budget_retention_last_success_timestamp_seconds Unix time of the last retention pass without errors
# TYPE copilot_api_budget_retention_last_success_timestamp_seconds gauge
copilot_api_budget_retention_last_success_timestamp_seconds %d
`, budgetRetentionOverdue.Load(), budgetOldestFreeTextDays.Load(), budgetOldestRowDays.Load(), budgetRetentionLastOK.Load())
}

// runRetention clears free text from raises made before the current budget
// year (F22: calendar year in h.loc, category kept), deletes raises older than
// 400 days and profiles unchanged for 400 days (F23), and deletes audit rows
// older than 24 months. Both age limits reach back past 1 January, so rows of
// the current year are never touched.
func (h *BudgetRaiseHandlers) runRetention(ctx context.Context) error {
	if h.store == nil || h.store.dsn == "" {
		budgetRetentionLastOK.Store(time.Now().Unix())
		return nil // no budget database configured: nothing to retain
	}
	pool, err := h.store.get(ctx)
	if err != nil {
		return err
	}
	now := h.now().In(h.loc)
	yearStart := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, h.loc)
	cutoff := now.AddDate(0, 0, -budgetRetentionDays)
	// Audit rows record who read whose free text. Keep 24 months for audit and
	// delete older rows to minimize how long we store those identities (#3272).
	year, month, day := now.Date()
	hour, minute, second := now.Clock()
	wallCutoff := time.Date(year-2, month, day, hour, minute, second, now.Nanosecond(), time.UTC)
	if wallCutoff.Day() != day {
		// Clamp 29 February to 28 February in a non-leap year.
		wallCutoff = wallCutoff.AddDate(0, 0, -1)
	}
	auditCutoff := time.Date(wallCutoff.Year(), wallCutoff.Month(), wallCutoff.Day(), hour, minute, second, now.Nanosecond(), h.loc)
	// Use the transition for a skipped wall time and the earlier instant for a repeated one.
	start, end := auditCutoff.ZoneBounds()
	_, offset := auditCutoff.Zone()
	cutoffAtOffset := wallCutoff.Add(-time.Duration(offset) * time.Second)
	switch {
	case !start.IsZero() && cutoffAtOffset.Before(start):
		auditCutoff = start
	case !end.IsZero() && !cutoffAtOffset.Before(end):
		auditCutoff = end
	case !start.IsZero():
		_, previousOffset := start.Add(-time.Nanosecond).Zone()
		previousCutoff := wallCutoff.Add(-time.Duration(previousOffset) * time.Second)
		if previousCutoff.Before(start) {
			auditCutoff = previousCutoff
		}
	}

	// A failing step must not skip the rest or the measurement below, or the
	// overdue alert would never fire when the job itself breaks.
	var errs []error
	counts := make([]int64, 3)
	for i, step := range []struct {
		name, sql string
		arg       time.Time
	}{
		{"clear free text", `UPDATE budget_raises SET free_text = NULL WHERE free_text IS NOT NULL AND created_at < $1`, yearStart},
		// Pending rows belong to a raise in flight; the reconciler settles them first.
		{"delete raises", `DELETE FROM budget_raises WHERE created_at < $1 AND status <> 'pending'`, cutoff},
		{"delete profiles", `DELETE FROM budget_profiles WHERE updated_at < $1`, cutoff},
	} {
		tag, err := pool.Exec(ctx, step.sql, step.arg)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", step.name, err))
			continue
		}
		counts[i] = tag.RowsAffected()
	}
	auditDeleted, err := deleteBudgetAuditBefore(ctx, pool, now, auditCutoff)
	if err != nil {
		errs = append(errs, fmt.Errorf("delete audit rows: %w", err))
	}
	if counts[0]+counts[1]+counts[2]+auditDeleted > 0 {
		slog.Info("Budget retention pass", "free_text_cleared", counts[0], "raises_deleted", counts[1], "profiles_deleted", counts[2], "audit_deleted", auditDeleted)
	}

	var overdue, oldestText, oldestRow int64
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM budget_raises WHERE free_text IS NOT NULL AND created_at < $1)
		+ (SELECT count(*) FROM budget_raises WHERE created_at < $2)
		+ (SELECT count(*) FROM budget_profiles WHERE updated_at < $2)
		+ (SELECT count(*) FROM budget_audit WHERE at < $4),
		COALESCE((SELECT floor(extract(epoch FROM $3 - min(created_at)) / 86400) FROM budget_raises WHERE free_text IS NOT NULL), 0)::bigint,
		COALESCE(floor(extract(epoch FROM $3 - LEAST((SELECT min(created_at) FROM budget_raises), (SELECT min(updated_at) FROM budget_profiles))) / 86400), 0)::bigint`,
		yearStart, cutoff, now, auditCutoff).Scan(&overdue, &oldestText, &oldestRow); err != nil {
		return errors.Join(append(errs, fmt.Errorf("measure retention: %w", err))...)
	}
	budgetRetentionOverdue.Store(overdue)
	budgetOldestFreeTextDays.Store(oldestText)
	budgetOldestRowDays.Store(oldestRow)
	if overdue > 0 {
		slog.Error("Budget rows past their retention limit", "count", overdue)
	}
	if len(errs) == 0 {
		budgetRetentionLastOK.Store(time.Now().Unix())
	}
	return errors.Join(errs...)
}

func deleteBudgetAuditBefore(ctx context.Context, pool *pgxpool.Pool, now, cutoff time.Time) (int64, error) {
	if cutoff.IsZero() || cutoff.After(now) {
		return 0, errors.New("invalid audit retention cutoff")
	}
	tag, err := pool.Exec(ctx, `DELETE FROM budget_audit WHERE at < $1`, cutoff)
	return tag.RowsAffected(), err
}
