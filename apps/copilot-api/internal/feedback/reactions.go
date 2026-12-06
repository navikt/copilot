package feedback

import (
	"context"
	_ "embed"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

const (
	reactionPrefix         = "reaction:"
	reactionReadRatePerMin = 600
	reactionCacheTTL       = 30 * time.Second
)

type cachedReactionTotals struct {
	mu        sync.Mutex
	totals    map[string]int64
	expiresAt time.Time
}

var reactionKeys = []string{"thumbs-up", "celebration", "thinking", "heart"}

//go:embed news-article-paths.txt
var newsArticlePaths string

var allowedNewsArticles = strings.Fields(newsArticlePaths)

func isAllowedFeedback(page, item string, useful bool) bool {
	if page == toolPage {
		return item == "" || slices.Contains(allowedToolItems, item)
	}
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
	if h == nil || h.store == nil {
		problem.Respond(w, "service_unavailable", "Feedback is not configured", http.StatusServiceUnavailable)
		return
	}
	if !h.reactionLimiter.allow(anonClientKey(r), h.now()) {
		problem.Respond(w, "rate_limited", "Too many requests", http.StatusTooManyRequests)
		return
	}
	page := r.URL.Query().Get("page")
	cache, ok := h.reactionCache[page]
	if !ok {
		problem.Respond(w, "invalid_request", "Unknown news article", http.StatusBadRequest)
		return
	}
	totals, err := h.loadReactionTotals(r.Context(), page, cache)
	if err != nil {
		slog.Warn("Feedback store failed", "op", "reaction_totals", "error", err)
		problem.Respond(w, "service_unavailable", "Feedback database unavailable", http.StatusServiceUnavailable)
		return
	}
	problem.NoCache(w)
	httpx.RespondJSON(w, totals, http.StatusOK)
}

func (h *Handlers) loadReactionTotals(ctx context.Context, page string, cache *cachedReactionTotals) (map[string]int64, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if h.now().Before(cache.expiresAt) {
		return cache.totals, nil
	}
	totals, err := h.store.ReactionTotals(ctx, page)
	if err != nil {
		return nil, err
	}
	for _, key := range reactionKeys {
		totals[key] += 0
	}
	cache.totals = totals
	cache.expiresAt = h.now().Add(reactionCacheTTL)
	return totals, nil
}
