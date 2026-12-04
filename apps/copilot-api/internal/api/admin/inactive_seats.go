package admin

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
	"github.com/navikt/copilot/apps/copilot-api/internal/seatcleanup"
)

const InactiveSeatsOrg = "navikt"

type seatCount struct {
	Count      *int `json:"count"`
	Suppressed bool `json:"suppressed"`
}

func reportSeatCounts(counts seatcleanup.Counts) map[string]seatCount {
	result := make(map[string]seatCount, 5)
	totalSuppressed := false
	for class, n := range map[string]int{
		"active": counts.Active, "stale": counts.Stale, "never_used": counts.NeverUsed, "unknown": counts.Unknown,
	} {
		count := suppressSmallCount(n)
		result[class] = seatCount{Count: count, Suppressed: count == nil}
		totalSuppressed = totalSuppressed || count == nil
	}
	// An exact total could reveal a suppressed class by subtraction.
	if totalSuppressed {
		result["total"] = seatCount{Suppressed: true}
	} else {
		total := counts.Active + counts.Stale + counts.NeverUsed + counts.Unknown
		result["total"] = seatCount{Count: &total}
	}
	return result
}

func (h *Handlers) HandleInactiveSeats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	source := h.seatReport
	if source == nil {
		problem.Respond(w, "service_unavailable", "Inactive seat report unavailable", http.StatusServiceUnavailable)
		return
	}
	const key = "inactive-seats"
	if report, ok := source.Cache.Get(key); ok {
		httpx.RespondJSON(w, report, http.StatusOK)
		return
	}
	seats, err := source.ListSeats(r.Context())
	if err != nil {
		slog.ErrorContext(r.Context(), "Failed to list seats for inactive seat report")
		problem.Respond(w, "internal_error", "Failed to fetch seat report", http.StatusInternalServerError)
		return
	}
	activity, err := source.GetActivity(r.Context())
	if err != nil {
		slog.ErrorContext(r.Context(), "Failed to read activity for inactive seat report")
		problem.Respond(w, "internal_error", "Failed to fetch seat report", http.StatusInternalServerError)
		return
	}
	now := time.Now().UTC()
	report := struct {
		Org                string               `json:"org"`
		GeneratedAt        time.Time            `json:"generatedAt"`
		ActivityWindowDays int                  `json:"activityWindowDays"`
		Counts             map[string]seatCount `json:"counts"`
		NeverUsedNote      string               `json:"never_used_note"`
		Coverage           map[string]any       `json:"coverage"`
	}{
		Org:                InactiveSeatsOrg,
		GeneratedAt:        now,
		ActivityWindowDays: bqstore.SeatActivityWindowDays,
		Counts:             reportSeatCounts(seatcleanup.Classify(now, seats, *activity)),
		NeverUsedNote:      "«Aldri brukt» betyr at ingen aktivitet er registrert i Copilot-data eller hos GitHub i perioden.",
		Coverage: map[string]any{
			"covered":          []string{InactiveSeatsOrg},
			"not_covered_note": "Seter i andre organisasjoner i enterprise er ikke med",
		},
	}
	source.Cache.Set(key, report)
	httpx.RespondJSON(w, report, http.StatusOK)
}
