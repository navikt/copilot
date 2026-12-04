package admin

import (
	"log/slog"
	"net/http"
	"slices"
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

const minSmallGroup = 5

func reportSeatCounts(counts seatcleanup.Counts) map[string]seatCount {
	classes := []struct {
		name  string
		count int
	}{
		{"active", counts.Active}, {"stale", counts.Stale}, {"never_used", counts.NeverUsed}, {"unknown", counts.Unknown},
	}
	total, small := 0, false
	for _, c := range classes {
		total += c.count
		small = small || suppressSmallCount(c.count) == nil
	}
	// Billing publishes the total, so the hidden classes must together hold at
	// least two classes and minSmallGroup seats, or a hidden count can be derived.
	hidden := map[string]bool{}
	if small {
		order := slices.Clone(classes)
		slices.SortStableFunc(order, func(a, b struct {
			name  string
			count int
		}) int {
			return a.count - b.count
		})
		sum := 0
		for _, c := range order {
			if suppressSmallCount(c.count) == nil {
				hidden[c.name], sum = true, sum+c.count
			}
		}
		for _, c := range order {
			if len(hidden) >= 2 && sum >= minSmallGroup {
				break
			}
			if c.count > 0 && !hidden[c.name] {
				hidden[c.name], sum = true, sum+c.count
			}
		}
		if len(hidden) < 2 || sum < minSmallGroup {
			for _, c := range classes {
				hidden[c.name] = true
			}
		}
	}
	result := make(map[string]seatCount, len(classes)+1)
	for _, c := range classes {
		if hidden[c.name] {
			result[c.name] = seatCount{Suppressed: true}
		} else {
			n := c.count
			result[c.name] = seatCount{Count: &n}
		}
	}
	if len(hidden) > 0 {
		result["total"] = seatCount{Suppressed: true}
	} else {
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
	if activity == nil || !seatcleanup.HasReportCoverage(now, *activity) {
		problem.Respond(w, "service_unavailable", "Not enough recent activity data for the inactive seat report", http.StatusServiceUnavailable)
		return
	}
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
