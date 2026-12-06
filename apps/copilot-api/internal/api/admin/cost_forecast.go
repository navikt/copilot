package admin

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/budget"
	"github.com/navikt/copilot/apps/copilot-api/internal/cost"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

func billingMonth(w http.ResponseWriter, r *http.Request, now time.Time) (time.Time, bool) {
	const layout = "2006-01"
	value := r.URL.Query().Get("month")
	if value == "" {
		value = now.UTC().Format(layout)
	}
	month, err := time.Parse(layout, value)
	if err != nil || month.Format(layout) != value {
		problem.Respond(w, "invalid_parameter", "month must be YYYY-MM", http.StatusBadRequest)
		return time.Time{}, false
	}
	osloNow := now.In(bqstore.Oslo)
	nextMonth := time.Date(osloNow.Year(), osloNow.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	if month.Year() < 2024 || month.After(nextMonth) {
		problem.Respond(w, "invalid_parameter", "month must be between 2024-01 and "+nextMonth.Format(layout), http.StatusBadRequest)
		return time.Time{}, false
	}
	return month, true
}

// HandleCostForecast handles GET /api/v1/admin/billing/cost-forecast?month=YYYY-MM.
func (h *Handlers) HandleCostForecast(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	month, ok := billingMonth(w, r, now)
	if !ok {
		return
	}
	days, err := h.bqClient.GetCostDays(r.Context(), month.Format("2006-01"))
	if err != nil {
		slog.Error("Failed to fetch cost days", "error", err)
		problem.Respond(w, "internal_error", "Failed to fetch cost forecast", http.StatusInternalServerError)
		return
	}
	users, err := h.bqClient.GetCostUserDays(r.Context(), month.Format("2006-01"))
	if err != nil {
		slog.Error("Failed to fetch cost user days", "error", err)
		problem.Respond(w, "internal_error", "Failed to fetch cost forecast", http.StatusInternalServerError)
		return
	}

	status, budgetUSD := cost.BudgetError, 0.0
	if h.budgetClient != nil {
		b, err := h.budgetClient.GetGlobalBudget(r.Context())
		switch {
		case errors.Is(err, budget.ErrBudgetNotFound):
			status = cost.BudgetMissing
		case err != nil:
			slog.Warn("Failed to fetch enterprise budget for cost forecast", "error", err)
		case b != nil && b.EnterpriseBudget > 0:
			status, budgetUSD = cost.BudgetSet, b.EnterpriseBudget
		default:
			status = cost.BudgetMissing
		}
	}

	snaps, err := h.bqClient.GetLimitSnapshots(r.Context())
	if err != nil {
		slog.Warn("Failed to fetch limit snapshots", "error", err)
	}
	out := cost.BuildCostForecast(days, users, snaps, month, now, budgetUSD, status)
	out.YearForecast = []cost.YearForecastPoint{}
	if i := slices.IndexFunc(out.Models, func(m cost.ModelForecast) bool { return m.Model == out.HeadlineModel }); i >= 0 {
		// The year chart is a nicety too: without it the month forecast still stands.
		var months []bqstore.AdminMonth
		var err error
		// Early in the year the fit needs last year's closed months too.
		for _, y := range []int{month.Year() - 1, month.Year()} {
			if y < month.Year() && int(month.Month()) > cost.YearFitMonths {
				continue
			}
			overview, oerr := h.bqClient.GetAdminMonthlyOverview(r.Context(), y, now)
			if oerr != nil {
				err = errors.Join(err, oerr)
				continue
			}
			months = append(months, overview.Months...)
		}
		users, uerr := h.bqClient.GetActiveUsersMonthly(r.Context())
		if err != nil || uerr != nil {
			slog.Warn("Failed to fetch year forecast data", "error", errors.Join(err, uerr))
		} else {
			out.YearForecast, out.YearEnd = cost.YearForecast(months, users, out.Models[i], month)
		}
	}
	httpx.CacheControl(w, 900, false)
	httpx.RespondJSON(w, out, http.StatusOK)
}
