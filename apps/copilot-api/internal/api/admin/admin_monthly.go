package admin

import (
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

// HandleAdminMonthly serves the whole Nav bill per month for the admin cost page.
func (h *Handlers) HandleAdminMonthly(w http.ResponseWriter, r *http.Request) {
	h.handleAdminMonthly(w, r, time.Now().UTC())
}

func (h *Handlers) handleAdminMonthly(w http.ResponseWriter, r *http.Request, now time.Time) {
	thisYear := now.Year()
	defaultYear, minYear, maxYear := thisYear, 2026, thisYear
	yearError := fmt.Sprintf("year must be between 2026 and %d", thisYear)
	if r.URL.Query().Get("month") != "" {
		month, ok := billingMonth(w, r, now)
		if !ok {
			return
		}
		defaultYear, minYear, maxYear = month.Year(), month.Year(), month.Year()
		yearError = "year must match month"
		now = now.In(bqstore.Oslo)
	}
	year, ok := httpx.OptionalIntParam(r, "year", defaultYear, minYear, maxYear)
	if !ok {
		problem.Respond(w, "invalid_parameter", yearError, http.StatusBadRequest)
		return
	}
	overview, err := h.bqClient.GetAdminMonthlyOverview(r.Context(), year, now)
	if err != nil {
		slog.Error("Failed to fetch admin monthly usage", "error", err)
		problem.Respond(w, "internal_error", "Failed to fetch admin monthly usage", http.StatusInternalServerError)
		return
	}
	httpx.CacheControl(w, 3600, false)
	httpx.RespondJSON(w, overview, http.StatusOK)
}
