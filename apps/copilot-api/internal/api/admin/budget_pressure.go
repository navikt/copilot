package admin

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

// HandleAdminBudgetPressure serves GET /api/v1/admin/billing/budget-pressure?month=YYYY-MM.
// Estimated is true when the seat census cannot be verified or usage is estimated from telemetry.
func (h *Handlers) HandleAdminBudgetPressure(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	month, ok := billingMonth(w, r, time.Now())
	if !ok {
		return
	}
	pressure, err := h.bqClient.GetBudgetPressure(r.Context(), month.Format("2006-01"))
	if err != nil {
		slog.Error("Failed to fetch budget pressure", "error", err)
		problem.Respond(w, "internal_error", "Failed to fetch budget pressure", http.StatusInternalServerError)
		return
	}
	var asOf *string
	if pressure.AsOf != "" {
		asOf = &pressure.AsOf
	}
	httpx.RespondJSON(w, struct {
		AsOf      *string `json:"asOf"`
		Total     int     `json:"total"`
		Near      int     `json:"near"`
		AtOrOver  int     `json:"atOrOver"`
		Estimated bool    `json:"estimated"`
	}{
		AsOf:      asOf,
		Total:     pressure.Total,
		Near:      pressure.Near,
		AtOrOver:  pressure.AtOrOver,
		Estimated: pressure.Estimated,
	}, http.StatusOK)
}
