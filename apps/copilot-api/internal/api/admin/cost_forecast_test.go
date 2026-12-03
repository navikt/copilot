package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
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
	return []bqstore.LimitChange{{Date: "2026-12-01", USD: 100}, {Date: "2026-12-02", USD: 40}}, nil
}

func (costForecastBQ) GetAdminMonthlyOverview(context.Context, int, time.Time) (*bqstore.AdminMonthlyOverview, error) {
	return &bqstore.AdminMonthlyOverview{}, nil
}

func (costForecastBQ) GetActiveUsersMonthly(context.Context) ([]bqstore.ActiveUsersMonth, error) {
	return nil, nil
}

func TestCostForecastHeadline(t *testing.T) {
	bq := costForecastBQ{}
	for d := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC); d.Before(time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)); d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		bq.days = append(bq.days, bqstore.CostDay{Day: date, Gross: 100, Net: 100})
		bq.users = append(bq.users, bqstore.UserDay{UserID: "test-user", Day: date, Gross: 10})
	}
	for _, tc := range []struct {
		model string
		users []bqstore.UserDay
		mid   float64
	}{{"per_user", bq.users, 310}, {"trend", nil, 3100}} {
		t.Run(tc.model, func(t *testing.T) {
			bq.users = tc.users
			h := Handlers{bqClient: bq}
			w := httptest.NewRecorder()
			h.HandleCostForecast(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/billing/cost-forecast?month=2026-12", nil))
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			var out struct {
				HeadlineModel string `json:"headline_model"`
				DailyForecast []struct {
					Net float64 `json:"cumulative_net_usd"`
				} `json:"daily_forecast"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if out.HeadlineModel != tc.model || len(out.DailyForecast) != 28 {
				t.Fatalf("model %q, got %d projected days", out.HeadlineModel, len(out.DailyForecast))
			}
			if end := out.DailyForecast[27].Net; end < tc.mid-1e-6 || end > tc.mid+1e-6 {
				t.Fatalf("month-end net %v, want %v", end, tc.mid)
			}
		})
	}
}
