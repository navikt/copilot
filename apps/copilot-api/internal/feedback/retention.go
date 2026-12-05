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
	return h.currentMonth().AddDate(0, -12, 0)
}

func (s *PostgresStore) DeleteExpired(ctx context.Context, cutoff time.Time) error {
	pool, err := s.pool(ctx)
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `DELETE FROM feedback_details WHERE month < $1`, cutoff)
	return err
}

// RunRetention deletes expired feedback details until shutdown.
func (h *Handlers) RunRetention(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		pass, cancel := context.WithTimeout(ctx, time.Minute)
		err := h.store.DeleteExpired(pass, h.retentionCutoff())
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
