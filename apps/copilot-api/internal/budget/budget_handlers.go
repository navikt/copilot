package budget

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
)

// BudgetHandlers handles the enterprise AI credit budget endpoint.
type BudgetHandlers struct {
	budgetClient *BudgetClient
	raises       *BudgetRaiseHandlers // optional: adds this month's raises
	activeSeats  func() int64         // background-collected licensed seats (metrics collector)
}

func NewBudgetHandlers(budgetClient *BudgetClient, activeSeats func() int64) *BudgetHandlers {
	return &BudgetHandlers{
		budgetClient: budgetClient,
		activeSeats:  activeSeats,
	}
}

// HandleGetBudget handles GET /api/v1/copilot/budget.
// Uses the resolved caller identity and limits raise details for X-On-Behalf-Of.
func (h *BudgetHandlers) HandleGetBudget(w http.ResponseWriter, r *http.Request) {
	identity, ok := auth.GetResolvedIdentity(r.Context())
	if !ok {
		respondError(w, "unauthorized", "Caller identity could not be determined", http.StatusUnauthorized)
		return
	}

	budget, err := h.budgetClient.getUserBudget(r.Context(), identity.GitHubUsername)
	if err != nil {
		if errors.Is(err, ErrBudgetNotFound) {
			respondError(w, "not_found", "No budget data found", http.StatusNotFound)
			return
		}
		slog.Error("Failed to fetch user budget", "error", err)
		respondError(w, "budget_error", "Failed to fetch budget data", http.StatusInternalServerError)
		return
	}

	out := struct {
		*UserBudget
		Raises           any               `json:"raises"`
		RaisesLeft       *int              `json:"raisesLeft,omitempty"`
		RaiseEligibility *raiseEligibility `json:"raiseEligibility,omitempty"`
	}{UserBudget: budget}
	if h.raises != nil {
		now := h.raises.now().In(h.raises.loc)
		month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, h.raises.loc)
		login := strings.ToLower(identity.GitHubUsername)
		// Raises are extra: a Postgres outage leaves them out, not the budget.
		if raises, eligibility, err := h.raises.monthRaises(r.Context(), login, month); err == nil {
			out.Raises = raisesForCaller(r.Context(), raises)
			out.RaiseEligibility = &eligibility
			if eligibility.Reason == "" {
				out.RaisesLeft = new(h.raises.policy.remainingRaises(eligibility.BudgetUSD))
			}
		} else {
			slog.Warn("Budget raises unavailable for GET budget", "error", err)
		}
		noCacheControl(w) // changes right after a raise
	} else {
		cacheControl(w, 30*60, false)
	}
	respondJSON(w, out, http.StatusOK)
}

// HandleGetGlobalBudget handles GET /api/v1/copilot/budget/global.
// Returns the enterprise-wide default AI credit budget (no identity resolution required).
func (h *BudgetHandlers) HandleGetGlobalBudget(w http.ResponseWriter, r *http.Request) {
	budget, err := h.budgetClient.GetGlobalBudget(r.Context())
	if err != nil {
		if errors.Is(err, ErrBudgetNotFound) {
			respondError(w, "not_found", "No global budget data found", http.StatusNotFound)
			return
		}
		slog.Error("Failed to fetch global budget", "error", err)
		respondError(w, "budget_error", "Failed to fetch budget data", http.StatusInternalServerError)
		return
	}

	// The enterprise budget alone is internal: answer as before, not found.
	if budget.PerUserBudget == 0 && budget.TotalConsumed == 0 {
		respondError(w, "not_found", "No global budget data found", http.StatusNotFound)
		return
	}

	// Use the background-collected seat count for an accurate active user total.
	// The budget API only lists override users, not all licensed seats.
	var activeSeats int64
	if h.activeSeats != nil {
		activeSeats = h.activeSeats()
	}
	if activeSeats > 0 {
		budget.ActiveUsers = int(activeSeats)
	}

	cacheControl(w, 30*60, true) // public — same for all users
	respondJSON(w, budget, http.StatusOK)
}

// SetRaises adds this month's raises to the budget response.
func (h *BudgetHandlers) SetRaises(raises *BudgetRaiseHandlers) {
	h.raises = raises
}
