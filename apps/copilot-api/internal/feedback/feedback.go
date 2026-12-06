// Package feedback stores anonymous monthly counters and optional feedback details.
package feedback

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

const (
	loginRatePerMin   = 10
	anonRatePerMin    = 30
	maxBodyBytes      = 16 << 10
	maxFreeTextChars  = 1000
	maxLimiterEntries = 10000
)

var monthPattern = regexp.MustCompile(`^20[0-9]{2}-(0[1-9]|1[0-2])$`)

// PoolGetter returns a ready Postgres pool.
type PoolGetter func(ctx context.Context) (*pgxpool.Pool, error)

// CountRow is one raw counter row for a month.
type CountRow struct {
	Page   string
	Item   string
	Useful bool
	Count  int64
}

// Store persists anonymous feedback counters.
type Store interface {
	Increment(ctx context.Context, month time.Time, page, item string, useful bool, details Details) error
	ListMonth(ctx context.Context, month time.Time) ([]CountRow, error)
	ReactionTotals(ctx context.Context, page string) (map[string]int64, error)
	ToolTotals(ctx context.Context, since time.Time) (map[string]ToolVotes, error)
	ListDetails(ctx context.Context, month time.Time) ([]DetailRow, error)
	ReadDetail(ctx context.Context, cutoff time.Time, id, actor string) (Details, error)
	DeleteExpired(ctx context.Context, cutoff, auditCutoff time.Time) error
}

// PostgresStore backs Store with the feedback_counts table.
type PostgresStore struct {
	pool PoolGetter
}

func (s *PostgresStore) Increment(ctx context.Context, month time.Time, page, item string, useful bool, details Details) error {
	if s == nil || s.pool == nil {
		return errors.New("feedback database unavailable")
	}
	pool, err := s.pool(ctx)
	if err != nil {
		return err
	}
	const increment = `INSERT INTO feedback_counts (month, page, item, useful, count)
		VALUES ($1, $2, $3, $4, 1)
		ON CONFLICT (month, page, item, useful) DO UPDATE SET count = feedback_counts.count + 1`
	if details.FreeText == "" && details.UsageSummary == nil {
		_, err = pool.Exec(ctx, increment, month, page, item, useful)
		return err
	}
	_, err = pool.Exec(ctx, `WITH counted AS (`+increment+` RETURNING month, page, item, useful)
		INSERT INTO feedback_details (month, page, item, useful, free_text, usage_summary)
		SELECT month, page, item, useful, NULLIF($5, ''), $6::jsonb FROM counted`,
		month, page, item, useful, details.FreeText, details.UsageSummary)
	return err
}

func (s *PostgresStore) ListMonth(ctx context.Context, month time.Time) ([]CountRow, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("feedback database unavailable")
	}
	pool, err := s.pool(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT page, item, useful, count
		FROM feedback_counts
		WHERE month = $1::date
		ORDER BY page, item, useful`, month)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CountRow
	for rows.Next() {
		var r CountRow
		if err := rows.Scan(&r.Page, &r.Item, &r.Useful, &r.Count); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// windowLimiter is a fixed-window request counter keyed on an ephemeral hash.
// shortcut: per replica (max 2), and anonymous public traffic arrives through
// the my-copilot BFF pod; move to a shared store if abuse shows up.
type windowLimiter struct {
	mu     sync.Mutex
	salt   [16]byte
	per    int
	window time.Duration
	seen   map[[32]byte]*rateWindow
}

type rateWindow struct {
	start time.Time
	n     int
}

func newWindowLimiter(per int, window time.Duration) *windowLimiter {
	l := &windowLimiter{
		per:    per,
		window: window,
		seen:   map[[32]byte]*rateWindow{},
	}
	_, _ = rand.Read(l.salt[:])
	return l
}

func (l *windowLimiter) allow(rawKey string, now time.Time) bool {
	h := sha256.New()
	h.Write(l.salt[:])
	h.Write([]byte(rawKey))
	var key [32]byte
	h.Sum(key[:0])

	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.seen[key]
	if w == nil || now.Sub(w.start) >= l.window {
		if len(l.seen) >= maxLimiterEntries {
			l.seen = map[[32]byte]*rateWindow{}
		}
		w = &rateWindow{start: now}
		l.seen[key] = w
	}
	w.n++
	return w.n <= l.per
}

type Handlers struct {
	store           Store
	loc             *time.Location
	now             func() time.Time
	loginLimiter    *windowLimiter
	anonLimiter     *windowLimiter
	reactionLimiter *windowLimiter
	reactionCache   map[string]*cachedReactionTotals
	toolLimiter     *windowLimiter
	toolCache       cachedToolTotals
}

// NewHandlers builds feedback handlers backed by Postgres.
func NewHandlers(pool PoolGetter, timeZone string) (*Handlers, error) {
	if pool == nil {
		return nil, nil
	}
	if timeZone == "" {
		timeZone = "Europe/Oslo"
	}
	loc, err := time.LoadLocation(timeZone)
	if err != nil {
		return nil, fmt.Errorf("feedback timezone: %w", err)
	}
	return NewHandlersWithStore(&PostgresStore{pool: pool}, loc), nil
}

// NewHandlersWithStore builds feedback handlers with a custom Store (for tests).
func NewHandlersWithStore(store Store, loc *time.Location) *Handlers {
	if loc == nil {
		loc = time.UTC
	}
	reactionCache := make(map[string]*cachedReactionTotals, len(allowedNewsArticles))
	for _, page := range allowedNewsArticles {
		reactionCache[page] = &cachedReactionTotals{}
	}
	return &Handlers{
		store:           store,
		loc:             loc,
		now:             time.Now,
		loginLimiter:    newWindowLimiter(loginRatePerMin, time.Minute),
		anonLimiter:     newWindowLimiter(anonRatePerMin, time.Minute),
		reactionLimiter: newWindowLimiter(reactionReadRatePerMin, time.Minute),
		reactionCache:   reactionCache,
		toolLimiter:     newWindowLimiter(reactionReadRatePerMin, time.Minute),
	}
}

// AdminRoute is one admin-only feedback route for router.API's adminMux.
type AdminRoute struct {
	Path    string
	Handler http.HandlerFunc
}

// RegisterRoutes mounts the public feedback routes.
func RegisterRoutes(mux *http.ServeMux, h *Handlers) {
	mux.HandleFunc("POST /api/v1/feedback", h.handlePost)
	mux.HandleFunc("GET /api/v1/feedback", h.handlePublicTotals)
}

func (h *Handlers) handlePublicTotals(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("page") == toolPage {
		h.handleToolTotals(w, r)
		return
	}
	h.handleReactionTotals(w, r)
}

// AdminRoutes lists the admin feedback routes behind auth.RequireAdmin.
func AdminRoutes(h *Handlers) []AdminRoute {
	return []AdminRoute{
		{Path: "/api/v1/admin/feedback", Handler: h.handleAdminList},
		{Path: "/api/v1/admin/feedback/entries", Handler: h.handleAdminDetailsList},
		{Path: "/api/v1/admin/feedback/details", Handler: h.handleAdminDetail},
	}
}

// callerKey extracts a rate-limit key from the validated token's oid or sub
// claim without storing or logging it. Returns ("", false) for anonymous requests.
func callerKey(r *http.Request) (string, bool) {
	if user, ok := auth.UserFromContext(r.Context()); ok && user != nil {
		if user.OID != "" {
			return "oid:" + user.OID, true
		}
		if user.Sub != "" {
			return "sub:" + user.Sub, true
		}
	}
	return "", false
}

// anonClientKey keys the anonymous limiter on the peer address.
// copilot-api has no ingress, so X-Forwarded-For is untrusted caller input.
func anonClientKey(r *http.Request) string {
	remoteAddr := strings.TrimSpace(r.RemoteAddr)
	if remoteAddr == "" {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil && host != "" {
		return host
	}
	return remoteAddr
}

func (h *Handlers) currentMonth() time.Time {
	now := h.now().In(h.loc)
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func (h *Handlers) handlePost(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.store == nil {
		problem.Respond(w, "service_unavailable", "Feedback is not configured", http.StatusServiceUnavailable)
		return
	}

	now := h.now()
	if key, loggedIn := callerKey(r); loggedIn {
		if !h.loginLimiter.allow(key, now) {
			problem.Respond(w, "rate_limited", "Too many requests", http.StatusTooManyRequests)
			return
		}
	} else {
		if !h.anonLimiter.allow(anonClientKey(r), now) {
			problem.Respond(w, "rate_limited", "Too many requests", http.StatusTooManyRequests)
			return
		}
	}

	var in struct {
		Page       string `json:"page"`
		Item       string `json:"item"`
		Useful     *bool  `json:"useful"`
		ShareUsage bool   `json:"shareUsage"`
		Details
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		problem.Respond(w, "invalid_request", "Invalid request body", http.StatusBadRequest)
		return
	}
	if in.Useful == nil || !isAllowedFeedback(in.Page, in.Item, *in.Useful) {
		problem.Respond(w, "invalid_request", "Unknown page or item, or missing useful flag", http.StatusBadRequest)
		return
	}
	if utf8.RuneCountInString(in.FreeText) > maxFreeTextChars || strings.ContainsRune(in.FreeText, 0) ||
		(strings.HasPrefix(in.Item, reactionPrefix) && in.FreeText != "") {
		problem.Respond(w, "invalid_request", "Invalid feedback text", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(in.FreeText) == "" {
		in.FreeText = ""
	}
	if !in.ShareUsage {
		in.UsageSummary = nil
	} else if !isBudgetTip(in.Page, in.Item) || !in.UsageSummary.valid() {
		problem.Respond(w, "invalid_request", "Invalid usage summary", http.StatusBadRequest)
		return
	}

	if err := h.store.Increment(r.Context(), h.currentMonth(), in.Page, in.Item, *in.Useful, in.Details); err != nil {
		slog.Warn("Feedback store failed", "op", "increment", "error_type", fmt.Sprintf("%T", err))
		problem.Respond(w, "service_unavailable", "Feedback database unavailable", http.StatusServiceUnavailable)
		return
	}

	problem.NoCache(w)
	httpx.RespondJSON(w, map[string]bool{"ok": true}, http.StatusOK)
}

// AdminFeedbackRow is one aggregated page+item row returned to admins.
type AdminFeedbackRow struct {
	Page      string `json:"page"`
	Item      string `json:"item"`
	TooFew    bool   `json:"tooFew"` // Older web versions require false to display counts.
	Useful    int64  `json:"useful"`
	NotUseful int64  `json:"notUseful"`
	Total     int64  `json:"total"`
	UsefulPct *int   `json:"usefulPct"`
}

func (h *Handlers) parseMonth(r *http.Request) (time.Time, string, bool) {
	raw := r.URL.Query().Get("month")
	if raw == "" {
		m := h.currentMonth()
		return m, m.Format("2006-01"), true
	}
	if !monthPattern.MatchString(raw) {
		return time.Time{}, "", false
	}
	m, err := time.Parse("2006-01", raw)
	if err != nil {
		return time.Time{}, "", false
	}
	return m.UTC(), raw, true
}

func (h *Handlers) handleAdminList(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.store == nil {
		problem.Respond(w, "service_unavailable", "Feedback is not configured", http.StatusServiceUnavailable)
		return
	}
	month, monthLabel, ok := h.parseMonth(r)
	if !ok {
		problem.Respond(w, "invalid_request", "Invalid month filter", http.StatusBadRequest)
		return
	}
	raw, err := h.store.ListMonth(r.Context(), month)
	if err != nil {
		slog.Warn("Feedback store failed", "op", "list", "error", err)
		problem.Respond(w, "service_unavailable", "Feedback database unavailable", http.StatusServiceUnavailable)
		return
	}

	type pair struct{ page, item string }
	type tally struct{ useful, notUseful int64 }
	order := make([]pair, 0)
	byPair := map[pair]*tally{}
	for _, row := range raw {
		p := pair{page: row.Page, item: row.Item}
		t, exists := byPair[p]
		if !exists {
			t = &tally{}
			byPair[p] = t
			order = append(order, p)
		}
		if row.Useful {
			t.useful += row.Count
		} else {
			t.notUseful += row.Count
		}
	}

	out := make([]AdminFeedbackRow, 0, len(order))
	for _, p := range order {
		t := byPair[p]
		total := t.useful + t.notUseful
		var usefulPct *int
		if total > 0 && !strings.HasPrefix(p.item, reactionPrefix) {
			pct := int(math.Round(float64(t.useful) * 100 / float64(total)))
			usefulPct = &pct
		}
		out = append(out, AdminFeedbackRow{
			Page:      p.page,
			Item:      p.item,
			Useful:    t.useful,
			NotUseful: t.notUseful,
			Total:     total,
			UsefulPct: usefulPct,
		})
	}

	problem.NoCache(w)
	httpx.RespondJSON(w, map[string]any{
		"month":       monthLabel,
		"oldestMonth": h.retentionCutoff().Format("2006-01"),
		"rows":        out,
	}, http.StatusOK)
}
