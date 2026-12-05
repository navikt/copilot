package feedback

import (
	"context"
	_ "embed"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

const reactionPrefix = "reaction:"

var reactionKeys = []string{"thumbs-up", "celebration", "thinking", "heart"}

//go:embed news-article-paths.txt
var newsArticlePaths string

var allowedNewsArticles = strings.Fields(newsArticlePaths)

func isAllowedFeedback(page, item string, useful bool) bool {
	if key, reaction := strings.CutPrefix(item, reactionPrefix); reaction {
		return useful && slices.Contains(reactionKeys, key) && slices.Contains(allowedNewsArticles, page)
	}
	return IsAllowedPage(page) && IsAllowedItem(item)
}

func (s *PostgresStore) ReactionTotals(ctx context.Context, page string) (map[string]int64, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("feedback database unavailable")
	}
	pool, err := s.pool(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]string, 0, len(reactionKeys))
	for _, key := range reactionKeys {
		items = append(items, reactionPrefix+key)
	}
	rows, err := pool.Query(ctx, `SELECT item, SUM(count)::bigint
		FROM feedback_counts
		WHERE page = $1 AND useful AND item = ANY($2::text[])
		GROUP BY item`, page, items)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	totals := make(map[string]int64, len(reactionKeys))
	for rows.Next() {
		var item string
		var count int64
		if err := rows.Scan(&item, &count); err != nil {
			return nil, err
		}
		totals[strings.TrimPrefix(item, reactionPrefix)] = count
	}
	return totals, rows.Err()
}

func (h *Handlers) handleReactionTotals(w http.ResponseWriter, r *http.Request) {
	page := r.URL.Query().Get("page")
	if !slices.Contains(allowedNewsArticles, page) {
		problem.Respond(w, "invalid_request", "Unknown news article", http.StatusBadRequest)
		return
	}
	if h == nil || h.store == nil {
		problem.Respond(w, "service_unavailable", "Feedback is not configured", http.StatusServiceUnavailable)
		return
	}
	totals, err := h.store.ReactionTotals(r.Context(), page)
	if err != nil {
		slog.Warn("Feedback store failed", "op", "reaction_totals", "error", err)
		problem.Respond(w, "service_unavailable", "Feedback database unavailable", http.StatusServiceUnavailable)
		return
	}
	for _, key := range reactionKeys {
		totals[key] += 0
	}
	problem.NoCache(w)
	httpx.RespondJSON(w, totals, http.StatusOK)
}
