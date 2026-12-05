package feedback

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

type Details struct {
	FreeText     string        `json:"freeText,omitempty"`
	UsageSummary *UsageSummary `json:"usageSummary,omitempty"`
}

type UsageSummary struct {
	Models          []string `json:"models"`
	ExpensiveShare  *int     `json:"expensiveShare"`
	RaisesThisMonth *int     `json:"raisesThisMonth"`
}

func (s *UsageSummary) valid() bool {
	if s == nil || len(s.Models) == 0 || len(s.Models) > 9 ||
		s.ExpensiveShare == nil || *s.ExpensiveShare < 0 || *s.ExpensiveShare > 100 || *s.ExpensiveShare%10 != 0 ||
		s.RaisesThisMonth == nil || *s.RaisesThisMonth < 0 || *s.RaisesThisMonth > 100 {
		return false
	}
	seen := make(map[string]bool, len(s.Models))
	for _, model := range s.Models {
		switch model {
		case "claude_opus", "claude_sonnet", "claude_haiku", "claude_fable", "gpt", "gpt_mini", "gemini", "auto", "andre":
		default:
			return false
		}
		if seen[model] {
			return false
		}
		seen[model] = true
	}
	return true
}

type DetailRow struct {
	ID     string `json:"id"`
	Page   string `json:"page"`
	Item   string `json:"item"`
	Useful bool   `json:"useful"`
}

func (s *PostgresStore) ListDetails(ctx context.Context, month time.Time) ([]DetailRow, error) {
	pool, err := s.pool(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT id::text, page, item, useful FROM feedback_details
		WHERE month = $1 ORDER BY page, item, id`, month)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[DetailRow])
}

func (s *PostgresStore) ReadDetail(ctx context.Context, cutoff time.Time, id, actor string) (Details, error) {
	pool, err := s.pool(ctx)
	if err != nil {
		return Details{}, err
	}
	var details Details
	// As with budget free text, commit the audit entry before sending the content.
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT COALESCE(free_text, ''), usage_summary FROM feedback_details
			WHERE id = $1 AND month >= $2 FOR SHARE`, id, cutoff).Scan(&details.FreeText, &details.UsageSummary); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO feedback_audit (feedback_id, actor, action) VALUES ($1, $2, 'feedback_detail_read')`, id, actor)
		return err
	})
	return details, err
}

func (h *Handlers) handleAdminDetailsList(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.store == nil {
		feedbackDetailsUnavailable(w, nil)
		return
	}
	month, _, ok := h.parseMonth(r)
	if !ok {
		problem.Respond(w, "invalid_request", "Invalid month filter", http.StatusBadRequest)
		return
	}
	rows := []DetailRow{}
	if !month.Before(h.retentionCutoff()) {
		found, err := h.store.ListDetails(r.Context(), month)
		if err != nil {
			feedbackDetailsUnavailable(w, err)
			return
		}
		rows = append(rows, found...)
	}
	problem.NoCache(w)
	httpx.RespondJSON(w, rows, http.StatusOK)
}

var detailID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (h *Handlers) handleAdminDetail(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.store == nil {
		feedbackDetailsUnavailable(w, nil)
		return
	}
	problem.NoCache(w)
	id := r.URL.Query().Get("id")
	if !detailID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	identity, ok := auth.GetResolvedIdentity(r.Context())
	if !ok || identity.GitHubUsername == "" {
		problem.Respond(w, "unauthorized", "Caller identity could not be determined", http.StatusUnauthorized)
		return
	}
	details, err := h.store.ReadDetail(r.Context(), h.retentionCutoff(), id, identity.GitHubUsername)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		http.NotFound(w, r)
	case err != nil:
		feedbackDetailsUnavailable(w, err)
	default:
		httpx.RespondJSON(w, details, http.StatusOK)
	}
}

func feedbackDetailsUnavailable(w http.ResponseWriter, err error) {
	if err != nil {
		slog.Warn("Feedback details unavailable", "error_type", fmt.Sprintf("%T", err))
	}
	problem.Respond(w, "service_unavailable", "Feedback details unavailable", http.StatusServiceUnavailable)
}
