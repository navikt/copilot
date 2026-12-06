package feedback

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

const toolPage = "/verktoy"

//go:embed tool-item-keys.txt
var toolItemKeys string

var allowedToolItems = strings.Fields(toolItemKeys)

type ToolVotes struct {
	Useful    int64 `json:"useful"`
	NotUseful int64 `json:"notUseful"`
}

type cachedToolTotals struct {
	mu        sync.Mutex
	totals    map[string]ToolVotes
	expiresAt time.Time
}

func (s *PostgresStore) ToolTotals(ctx context.Context, since time.Time) (map[string]ToolVotes, error) {
	pool, err := s.pool(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT item,
		COALESCE(SUM(count) FILTER (WHERE useful), 0)::bigint,
		COALESCE(SUM(count) FILTER (WHERE NOT useful), 0)::bigint
		FROM feedback_counts
		WHERE page = $1 AND item = ANY($2::text[]) AND month >= $3
		GROUP BY item`, toolPage, allowedToolItems, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	totals := make(map[string]ToolVotes, len(allowedToolItems))
	for rows.Next() {
		var item string
		var votes ToolVotes
		if err := rows.Scan(&item, &votes.Useful, &votes.NotUseful); err != nil {
			return nil, err
		}
		totals[item] = votes
	}
	return totals, rows.Err()
}

func (h *Handlers) handleToolTotals(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.store == nil {
		problem.Respond(w, "service_unavailable", "Feedback is not configured", http.StatusServiceUnavailable)
		return
	}
	if !h.toolLimiter.allow(anonClientKey(r), h.now()) {
		problem.Respond(w, "rate_limited", "Too many requests", http.StatusTooManyRequests)
		return
	}
	totals, err := h.loadToolTotals(r.Context())
	if err != nil {
		slog.Warn("Feedback store failed", "op", "tool_totals", "error_type", fmt.Sprintf("%T", err))
		problem.Respond(w, "service_unavailable", "Feedback database unavailable", http.StatusServiceUnavailable)
		return
	}
	problem.NoCache(w)
	httpx.RespondJSON(w, totals, http.StatusOK)
}

func (h *Handlers) loadToolTotals(ctx context.Context) (map[string]ToolVotes, error) {
	cache := &h.toolCache
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if h.now().Before(cache.expiresAt) {
		return cache.totals, nil
	}
	totals, err := h.store.ToolTotals(ctx, h.retentionCutoff())
	if err != nil {
		return nil, err
	}
	for _, item := range allowedToolItems {
		if _, ok := totals[item]; !ok {
			totals[item] = ToolVotes{}
		}
	}
	cache.totals = totals
	cache.expiresAt = h.now().Add(reactionCacheTTL)
	return totals, nil
}
