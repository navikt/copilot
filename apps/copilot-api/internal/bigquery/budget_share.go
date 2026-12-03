package bigquery

import (
	"fmt"
	"strings"
)

// budgetShareFrom is the first day with ai_credits_used in user_metrics.
const budgetShareFrom = "2026-06-19"

const budgetLimitJoins = `
  LEFT JOIN budget_snap s ON s.day = m.day AND s.login = m.login
  LEFT JOIN ovr o ON o.day = m.day AND o.login = m.login
  LEFT JOIN dflt d ON d.day = m.day`

func effectiveLimitSQL() string {
	return "IF(s.login IS NULL, COALESCE(o.amt, d.amt, " + spendLimitSQL("m.day") + "), s.amt)"
}

func (bq *BigQueryClient) budgetInputsCTEs(userDayFilter, snapshotDateFilter string) string {
	return fmt.Sprintf(`budget_snap AS (
  SELECT snapshot_date day, LOWER(github_login) login, MAX(budget_amount) amt, MAX(consumed_amount) used FROM %s
  WHERE scope_id='nav' AND %[5]s GROUP BY 1, 2
), budget_user_days AS (
  SELECT day, JSON_VALUE(raw_record,'$.user_id') user_id,
    LOWER(JSON_VALUE(raw_record,'$.user_login')) login,
    SAFE_CAST(JSON_VALUE(raw_record,'$.ai_credits_used') AS FLOAT64) * 0.01 gross
  FROM %[2]s
  WHERE %[3]s
), dflt AS (
  SELECT snapshot_date day, MAX(budget_amount) amt FROM %[4]s
  WHERE scope_id='nav' AND budget_scope='multi_user_customer' AND %[5]s GROUP BY 1
), ovr AS (
  SELECT snapshot_date day, LOWER(entity_name) login, MAX(budget_amount) amt FROM %[4]s
  WHERE scope_id='nav' AND budget_scope='user' AND %[5]s GROUP BY 1, 2
)`, bq.tableRef(bq.metricsDataset, "user_budget_snapshots"),
		userDaysFrom(bq.tableRef(bq.metricsDataset, "user_metrics")), userDayFilter,
		bq.tableRef(bq.metricsDataset, "budget_snapshots"), snapshotDateFilter)
}

// budgetShareCTE returns a read-only CTE, budget_share, with one row per user
// and day from budgetShareFrom: the personal limit (enterprise default or
// override), from the user's first day in user_metrics that month, gross usage from the 1st of the month, their ratio, and source.
// source is 'snapshot' where user_budget_snapshots holds GitHub's own figure
// for that user and day, else 'estimate' (cumulative gross from user_metrics).
// Pooled included credits are ignored on purpose: users do not see them.
// Snapshots are taken during the day, estimates use whole days.
// June 2026 starts on the 19th, so its month-to-date is low.
// Callers aggregate; never return rows per person.
func (bq *BigQueryClient) budgetShareCTE() string {
	return fmt.Sprintf(`%s, budget_share AS (
  WITH um AS (
    SELECT DATE_TRUNC(day, MONTH) m, user_id, MIN(day) first_day, ARRAY_AGG(login ORDER BY day DESC LIMIT 1)[OFFSET(0)] login FROM budget_user_days GROUP BY 1, 2
  ),
  spine AS (
    SELECT um.user_id, um.login, d day FROM um,
      UNNEST(GENERATE_DATE_ARRAY(um.first_day,
        LEAST(LAST_DAY(um.m), (SELECT MAX(day) FROM budget_user_days)))) d
  ),
  mtd AS (
    SELECT s.user_id, s.login, s.day,
      SUM(COALESCE(u.gross, 0)) OVER (PARTITION BY s.user_id, DATE_TRUNC(s.day, MONTH) ORDER BY s.day) gross
    FROM spine s LEFT JOIN budget_user_days u USING (user_id, day)
  )
  SELECT m.day, m.user_id,
    %[2]s limit_usd,
    IF(s.login IS NULL, m.gross, s.used) used_usd,
    SAFE_DIVIDE(IF(s.login IS NULL, m.gross, s.used), %[2]s) share,
    IF(s.login IS NULL, 'estimate', 'snapshot') source
  FROM mtd m%[3]s
)`,
		bq.budgetInputsCTEs("day >= DATE '"+budgetShareFrom+"'", "snapshot_date >= DATE '"+budgetShareFrom+"'"), effectiveLimitSQL(), budgetLimitJoins)
}

// spendLimitSQL is the documented default limit on day, for days without a
// budget_snapshots row (before 2026-07-03 and any missed day). Days before
// the first entry give NULL; the CTE starts after it.
func spendLimitSQL(day string) string {
	var b strings.Builder
	b.WriteString("CASE")
	for i := len(spendLimits) - 1; i >= 0; i-- {
		fmt.Fprintf(&b, " WHEN %s >= DATE '%s' THEN %g", day, spendLimits[i].from, spendLimits[i].usd)
	}
	b.WriteString(" END")
	return b.String()
}
