package admin

import (
	"log/slog"
	"net/http"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

func (h *Handlers) HandleAdminBudgetPressure(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	pressure, err := h.bqClient.GetBudgetPressure(r.Context())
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
		Total     *int    `json:"total"`
		Near      *int    `json:"near"`
		AtOrOver  *int    `json:"atOrOver"`
		Estimated bool    `json:"estimated"`
	}{
		AsOf:      asOf,
		Total:     suppressSmallCount(pressure.Total),
		Near:      suppressSmallCount(pressure.Near),
		AtOrOver:  suppressSmallCount(pressure.AtOrOver),
		Estimated: pressure.Estimated,
	}, http.StatusOK)
}

func suppressSmallCount(count int) *int {
	if count > 0 && count < 5 {
		return nil
	}
	return &count
}
