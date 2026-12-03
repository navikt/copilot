package bigquery

import (
	"context"
	"time"
)

type BudgetPressure struct {
	AsOf      string `bigquery:"as_of"`
	Total     int    `bigquery:"total"`
	Near      int    `bigquery:"near"`
	AtOrOver  int    `bigquery:"at_or_over"`
	Estimated bool   `bigquery:"estimated"`
}

func (bq *BigQueryClient) GetBudgetPressure(ctx context.Context) (BudgetPressure, error) {
	it, err := bq.client.Query(`WITH ` + bq.budgetShareCTE() + `,
  daily AS (
    SELECT day, amt AS limit_usd, SAFE_DIVIDE(used, amt) AS share, FALSE AS estimated FROM budget_snap
    UNION ALL
    SELECT day, limit_usd, share, TRUE AS estimated FROM budget_share WHERE source = 'estimate'
  ),
  latest AS (
    SELECT * FROM daily
    WHERE day BETWEEN DATE_TRUNC(CURRENT_DATE(), MONTH) AND CURRENT_DATE()
    QUALIFY day = MAX(day) OVER ()
  )
SELECT COALESCE(CAST(MAX(day) AS STRING), '') AS as_of,
  COUNTIF(limit_usd > 0) AS total,
  COUNTIF(limit_usd > 0 AND share >= 0.8 AND share < 1) AS near,
  COUNTIF(limit_usd > 0 AND share >= 1) AS at_or_over,
  COUNTIF(limit_usd > 0 AND estimated) > 0 AS estimated
FROM latest`).Read(ctx)
	if err != nil {
		return BudgetPressure{}, err
	}
	row, err := ReadSingleRow[BudgetPressure](it)
	if row == nil {
		return BudgetPressure{}, err
	}
	return *row, err
}

func (c *CachedBigQueryClient) GetBudgetPressure(ctx context.Context) (BudgetPressure, error) {
	ctx, cancel := withQueryTimeout(ctx)
	defer cancel()
	return getCachedValue(c, "admin_budget_pressure_"+time.Now().UTC().Format("2006-01"), func() (BudgetPressure, error) {
		return c.client.GetBudgetPressure(ctx)
	})
}
