package bigquery

import (
	"context"

	"cloud.google.com/go/bigquery"
)

type BudgetPressure struct {
	AsOf      string `bigquery:"as_of"`
	Total     int    `bigquery:"total"`
	Near      int    `bigquery:"near"`
	AtOrOver  int    `bigquery:"at_or_over"`
	Estimated bool   `bigquery:"estimated"`
}

func (bq *BigQueryClient) GetBudgetPressure(ctx context.Context, month string) (BudgetPressure, error) {
	// The snapshot table has no census completeness marker. Anchor to telemetry
	// so a newer snapshot with only a few seats cannot replace the denominator.
	q := bq.client.Query(`WITH ` + bq.budgetShareCTE() + `,
  telemetry_day AS (
    SELECT MAX(day) AS day FROM budget_user_days
    WHERE day >= DATE(@month || '-01')
      AND day < DATE_ADD(DATE(@month || '-01'), INTERVAL 1 MONTH)
      AND day <= CURRENT_DATE()
  ),
  latest AS (
    SELECT day, amt AS limit_usd, SAFE_DIVIDE(used, amt) AS share
    FROM budget_snap JOIN telemetry_day USING (day)
    UNION ALL
    SELECT day, limit_usd, share
    FROM budget_share JOIN telemetry_day USING (day) WHERE source = 'estimate'
  )
SELECT COALESCE(CAST(MAX(day) AS STRING), '') AS as_of,
  COUNTIF(limit_usd > 0) AS total,
  COUNTIF(limit_usd > 0 AND share >= 0.8 AND share < 1) AS near,
  COUNTIF(limit_usd > 0 AND share >= 1) AS at_or_over,
  COUNT(*) > 0 AS estimated
FROM latest`)
	q.Parameters = []bigquery.QueryParameter{{Name: "month", Value: month}}
	it, err := q.Read(ctx)
	if err != nil {
		return BudgetPressure{}, err
	}
	row, err := ReadSingleRow[BudgetPressure](it)
	if row == nil {
		return BudgetPressure{}, err
	}
	return *row, err
}

func (c *CachedBigQueryClient) GetBudgetPressure(ctx context.Context, month string) (BudgetPressure, error) {
	ctx, cancel := withQueryTimeout(ctx)
	defer cancel()
	return getCachedValue(c, "admin_budget_pressure_"+month, func() (BudgetPressure, error) {
		return c.client.GetBudgetPressure(ctx, month)
	})
}
