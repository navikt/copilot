package bigquery

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/api/iterator"
)

const SeatActivityWindowDays = 60

// SeatActivity is user_metrics over the activity window:
// every distinct day with data, and the last day with a row per GitHub user ID.
// Any row counts as activity, the widest reading, so the cleanup keeps more seats.
type SeatActivity struct {
	Days       []string          // YYYY-MM-DD, ascending
	LastActive map[string]string // user_id -> YYYY-MM-DD
}

func seatActivitySQL(table string) string {
	return fmt.Sprintf(`WITH u AS (
SELECT day, JSON_VALUE(raw_record,'$.user_id') user_id FROM %s
 WHERE scope IN ('enterprise','organization') AND day >= DATE_SUB(CURRENT_DATE(), INTERVAL %d DAY)
  AND JSON_VALUE(raw_record,'$.user_id') IS NOT NULL)
SELECT 'day' kind, FORMAT_DATE('%%Y-%%m-%%d', day) d, '' user_id FROM u GROUP BY day
UNION ALL
SELECT 'user', FORMAT_DATE('%%Y-%%m-%%d', MAX(day)), user_id FROM u GROUP BY user_id
 ORDER BY kind, d`, table, SeatActivityWindowDays)
}

func (bq *BigQueryClient) GetSeatActivity(ctx context.Context) (*SeatActivity, error) {
	it, err := bq.client.Query(seatActivitySQL(bq.tableRef(bq.metricsDataset, "user_metrics"))).Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read seat activity: %w", err)
	}
	act := &SeatActivity{LastActive: map[string]string{}}
	for {
		var row struct {
			Kind   string `bigquery:"kind"`
			D      string `bigquery:"d"`
			UserID string `bigquery:"user_id"`
		}
		err := it.Next(&row)
		if errors.Is(err, iterator.Done) {
			return act, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read seat activity: %w", err)
		}
		if row.Kind == "day" {
			act.Days = append(act.Days, row.D)
		} else {
			act.LastActive[row.UserID] = row.D
		}
	}
}
