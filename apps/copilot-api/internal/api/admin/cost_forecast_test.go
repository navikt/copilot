package admin

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/cost"
)

type costForecastBQ struct {
	bqstore.BigQueryQuerier
	days  []bqstore.CostDay
	users []bqstore.UserDay
}

func (b costForecastBQ) GetCostDays(context.Context, string) ([]bqstore.CostDay, error) {
	return b.days, nil
}

func (b costForecastBQ) GetCostUserDays(context.Context, string) ([]bqstore.UserDay, error) {
	return b.users, nil
}

func (costForecastBQ) GetLimitSnapshots(context.Context) ([]bqstore.LimitChange, error) {
	return []bqstore.LimitChange{{Date: "2026-12-01", USD: 300}}, nil
}

func (costForecastBQ) GetAdminMonthlyOverview(context.Context, int, time.Time) (*bqstore.AdminMonthlyOverview, error) {
	net := 3000.0
	return &bqstore.AdminMonthlyOverview{Months: []bqstore.AdminMonth{
		{Month: "2026-10", EnterpriseNetUSD: &net},
		{Month: "2026-11", EnterpriseNetUSD: &net},
	}}, nil
}

func (costForecastBQ) GetActiveUsersMonthly(context.Context) ([]bqstore.ActiveUsersMonth, error) {
	return []bqstore.ActiveUsersMonth{{Month: "2026-10", ActiveUsers: 10}, {Month: "2026-11", ActiveUsers: 10}}, nil
}

func TestCostForecastHeadline(t *testing.T) {
	for _, tc := range []struct {
		name, model                         string
		earlierGross, lastGross, limit, mid float64
		models                              int
	}{
		{name: "exactly 90% month to date qualifies", earlierGross: 85, lastGross: 100, limit: 750, model: "per_user", mid: 780, models: 2},
		{name: "just below 90% month to date falls back", earlierGross: 84.99, lastGross: 100, limit: 750, model: "trend", mid: 3100, models: 1},
		{name: "just below 90% on the last day falls back", earlierGross: 100, lastGross: 89.99, limit: 750, model: "trend", mid: 3100, models: 1},
		{name: "complete coverage caps at raised limit", earlierGross: 100, lastGross: 100, limit: 750, model: "per_user", mid: 750, models: 2},
		{name: "trend is lower with both models available", earlierGross: 100, lastGross: 100, limit: 4000, model: "trend", mid: 3100, models: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bq := costForecastBQ{}
			for d := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC); d.Before(time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)); d = d.AddDate(0, 0, 1) {
				date := d.Format(time.DateOnly)
				bq.days = append(bq.days, bqstore.CostDay{Day: date, Gross: 100, Net: 100})
				gross := tc.earlierGross
				if date == "2026-12-03" {
					gross = tc.lastGross
				}
				if date >= "2026-11-03" && date <= "2026-11-05" {
					gross /= 2
				}
				bq.users = append(bq.users, bqstore.UserDay{UserID: "test-user", Day: date, Gross: gross})
			}
			bq.users[len(bq.users)-1].LimitUSD = &tc.limit
			h := Handlers{bqClient: bq}
			w := httptest.NewRecorder()
			h.HandleCostForecast(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/billing/cost-forecast?month=2026-12", nil))
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			var out cost.CostForecast
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if out.HeadlineModel != tc.model || len(out.Models) != tc.models || len(out.DailyForecast) != 28 {
				t.Fatalf("headline %q, %d models, %d projected days", out.HeadlineModel, len(out.Models), len(out.DailyForecast))
			}
			if end := out.DailyForecast[27].CumulativeNetUSD; math.Abs(end-tc.mid) > 1e-6 {
				t.Fatalf("month-end net %v, want %v", end, tc.mid)
			}
			if len(out.Days) != 31 || math.Abs(out.Days[30].NetUSD-tc.mid) > 1e-6 || out.AllowanceRunOutDate != "2026-12-01" {
				t.Fatalf("legacy fields: %d days, run-out date %q", len(out.Days), out.AllowanceRunOutDate)
			}
			if out.YearEnd == nil || math.Abs(out.YearEnd.Mid-(6000+tc.mid)) > 1e-6 {
				t.Fatalf("year end %+v, want closed months plus headline (%v)", out.YearEnd, 6000+tc.mid)
			}
		})
	}
}
