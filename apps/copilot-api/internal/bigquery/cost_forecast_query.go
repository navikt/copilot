package bigquery

import (
	"context"
	"fmt"

	"cloud.google.com/go/bigquery"
)

// costHistoryMonths is how far back the data goes: closed months to backtest,
// each with the month before it.
const costHistoryMonths = 4

const (
	costWindowStart = `DATE_SUB(DATE(@month || '-01'), INTERVAL @back MONTH)`
	costMonthEnd    = `DATE_ADD(DATE(@month || '-01'), INTERVAL 1 MONTH)`
	costUsageEnd    = `LEAST(` + costMonthEnd + `, CURRENT_DATE())`
	costSnapshotEnd = `LEAST(` + costMonthEnd + `, DATE_ADD(CURRENT_DATE(), INTERVAL 1 DAY))`
)

// GetCostDays returns enterprise gross and net per day from costHistoryMonths
// before month up to yesterday (today is still being ingested).
func (bq *BigQueryClient) GetCostDays(ctx context.Context, month string) ([]CostDay, error) {
	q := bq.client.Query(fmt.Sprintf(`
SELECT FORMAT_DATE('%%Y-%%m-%%d', day) day, SUM(net_amount) net, SUM(gross_amount) gross
FROM %s
WHERE day >= %s AND day < %s
  AND LOWER(scope_id) = 'nav' AND product = 'Copilot' AND gross_quantity > 0
GROUP BY day ORDER BY day`, bq.tableRef(bq.metricsDataset, "billing_usage_daily_model"), costWindowStart, costUsageEnd))
	q.Parameters = []bigquery.QueryParameter{{Name: "month", Value: month}, {Name: "back", Value: costHistoryMonths}}
	it, err := q.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read cost days: %w", err)
	}
	return ReadAllRows[CostDay](it)
}

// GetCostUserDays returns usage through yesterday and effective limits through today.
// shortcut: applied raises are visible after the next daily BigQuery snapshot; read Postgres if same-day raises must be reflected sooner.
func (bq *BigQueryClient) GetCostUserDays(ctx context.Context, month string) ([]UserDay, error) {
	q := bq.client.Query(bq.costUserDaysSQL())
	q.Parameters = []bigquery.QueryParameter{{Name: "month", Value: month}, {Name: "back", Value: costHistoryMonths}}
	it, err := q.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read cost user days: %w", err)
	}
	return ReadAllRows[UserDay](it)
}

func (bq *BigQueryClient) costUserDaysSQL() string {
	inputs := bq.budgetInputsCTEs(
		`day >= `+costWindowStart+` AND day < `+costUsageEnd,
		`snapshot_date >= `+costWindowStart+` AND snapshot_date < `+costSnapshotEnd,
	)
	return fmt.Sprintf(`WITH %s,
  user_months AS (
    SELECT DISTINCT user_id, DATE_TRUNC(day, MONTH) month FROM budget_user_days
  ), user_dates AS (
    SELECT user_id, day FROM user_months,
      UNNEST(GENERATE_DATE_ARRAY(month, LEAST(LAST_DAY(month), CURRENT_DATE()))) day
  ), users_by_date AS (
    SELECT user_id, day, u.gross,
      LAST_VALUE(u.login IGNORE NULLS) OVER (PARTITION BY user_id ORDER BY day) login
    FROM user_dates LEFT JOIN budget_user_days u USING (user_id, day)
  )
SELECT m.user_id, FORMAT_DATE('%%Y-%%m-%%d', m.day) day, m.gross, m.gross IS NULL usage_missing,
  IF(s.login IS NOT NULL OR o.amt IS NOT NULL OR d.amt IS NOT NULL, %s, NULL) limit_usd
FROM users_by_date m%s
WHERE m.gross IS NOT NULL OR s.login IS NOT NULL OR o.amt IS NOT NULL OR d.amt IS NOT NULL
ORDER BY day, user_id`, inputs, effectiveLimitSQL(), budgetLimitJoins)
}

func (c *CachedBigQueryClient) GetCostDays(ctx context.Context, month string) ([]CostDay, error) {
	ctx, cancel := withQueryTimeout(ctx)
	defer cancel()
	return getCachedValue(c, "cost_days_"+month, func() ([]CostDay, error) {
		return c.client.GetCostDays(ctx, month)
	})
}

func (c *CachedBigQueryClient) GetCostUserDays(ctx context.Context, month string) ([]UserDay, error) {
	ctx, cancel := withQueryTimeout(ctx)
	defer cancel()
	return getCachedValue(c, "cost_user_days_"+month, func() ([]UserDay, error) {
		return c.client.GetCostUserDays(ctx, month)
	})
}
