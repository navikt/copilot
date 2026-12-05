package feedback

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"
)

var retentionLastSuccess atomic.Int64

func RetentionMetrics() string {
	return fmt.Sprintf(`# HELP copilot_api_feedback_retention_last_success_timestamp_seconds Unix time of the last successful feedback retention pass
# TYPE copilot_api_feedback_retention_last_success_timestamp_seconds gauge
copilot_api_feedback_retention_last_success_timestamp_seconds %d
`, retentionLastSuccess.Load())
}

func (h *Handlers) retentionCutoff() time.Time {
	return h.currentMonth().AddDate(0, -11, 0)
}

func (h *Handlers) auditCutoff() time.Time {
	// As with budget free-text reads, keep audit entries for at least a year.
	return h.now().In(h.loc).AddDate(-1, 0, 0)
}

func (s *PostgresStore) DeleteExpired(ctx context.Context, cutoff, auditCutoff time.Time) error {
	pool, err := s.pool(ctx)
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `WITH expired_details AS (DELETE FROM feedback_details WHERE month < $1)
		DELETE FROM feedback_audit WHERE created_at < $2`, cutoff, auditCutoff)
	return err
}

// RunRetention deletes expired feedback details and audit entries until shutdown.
func (h *Handlers) RunRetention(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		pass, cancel := context.WithTimeout(ctx, time.Minute)
		var err error
		if h != nil && h.store != nil {
			err = h.store.DeleteExpired(pass, h.retentionCutoff(), h.auditCutoff())
		}
		cancel()
		if err == nil {
			retentionLastSuccess.Store(time.Now().Unix())
		} else if ctx.Err() == nil {
			slog.Error("Feedback retention pass failed", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
