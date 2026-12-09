package budget

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/navikt/copilot/apps/copilot-api/internal/auth"

	"github.com/navikt/copilot/apps/copilot-api/internal/config"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
	"github.com/navikt/copilot/apps/copilot-api/internal/profile"
)

// Personal budget and self-service raises. Design: copilot-intern
// kostnadsinnsikt/prd-budsjett-og-paafyll.md; F-numbers refer to it.
// Not here yet (after 1 December): F2, F13, F14, F16 retry job, F21.
// F22/F23 retention: retention.go.

const (
	budgetFreeTextMax = 500 // F10
	budgetRatePerMin  = 10  // chapter 6: 429 rate_limited
)

var (
	budgetCategories     = []string{"koding", "feilsoking", "testing", "dokumentasjon", "analyse_data", "laering", "annet"}
	budgetExpectedValues = []string{"spare_tid", "levere_raskere", "bedre_kvalitet", "laere", "utforske", "annet"}
	githubLoginPattern   = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	errBudgetDBDown      = errors.New("budget database unavailable")
)

//go:embed migrations/*.sql
var budgetMigrations embed.FS

// budgetStore connects and migrates on first use, so copilot-api starts and
// serves everything else while Postgres is down. The mutex only guards state:
// one caller connects, the others fail fast, and a failure is remembered for
// budgetDBRetry so a hanging Postgres does not queue requests behind it.
type budgetStore struct {
	dsn        string
	mu         sync.Mutex
	pool       *pgxpool.Pool
	connecting bool
	failedAt   time.Time
}

const (
	budgetDBConnectTimeout = 3 * time.Second
	budgetDBRetry          = 15 * time.Second
	budgetDBMaxConns       = 10 // db-f1-micro allows 25; the pool is the only user
)

func (s *budgetStore) get(ctx context.Context) (*pgxpool.Pool, error) {
	if s == nil || s.dsn == "" {
		return nil, errBudgetDBDown
	}
	s.mu.Lock()
	if s.pool != nil {
		defer s.mu.Unlock()
		return s.pool, nil
	}
	if s.connecting || time.Since(s.failedAt) < budgetDBRetry {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: connecting or recently failed", errBudgetDBDown)
	}
	s.connecting = true
	s.mu.Unlock()

	pool, err := openBudgetPool(ctx, s.dsn)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.connecting = false
	if err != nil {
		s.failedAt = time.Now()
		return nil, fmt.Errorf("%w: %w", errBudgetDBDown, err)
	}
	s.pool = pool
	return pool, nil
}

func openBudgetPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(ctx, budgetDBConnectTimeout)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("parse config")
	}
	cfg.MaxConns = budgetDBMaxConns
	cfg.ConnConfig.ConnectTimeout = budgetDBConnectTimeout
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "5000"
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "3000"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := migrateBudget(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// budgetMigrationLock serialises migrations across replicas ("budget").
const budgetMigrationLock int64 = 0x627564676574

func migrateBudget(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	entries, err := fs.ReadDir(budgetMigrations, "migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", budgetMigrationLock); err != nil {
				return err
			}
			var done bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)", name).Scan(&done); err != nil || done {
				return err
			}
			sql, err := budgetMigrations.ReadFile("migrations/" + name)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, string(sql)); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", name)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	return nil
}

type SeatLookup interface {
	GetCopilotSeat(ctx context.Context, username string) (*github.CopilotSeat, error)
}

type BudgetRaiseHandlers struct {
	store        *budgetStore
	writer       *budgetWriter     // nil: no write token, raises answer 503
	seats        SeatLookup        // nil: licence check impossible, raises answer 503
	profiles     *profile.Handlers // user profile and team options
	mode         string            // off | dry_run | on (F18)
	policy       raisePolicy
	defaultUSD   int
	loc          *time.Location
	open         bool
	testUsers    map[string]bool
	now          func() time.Time
	limiter      *loginLimiter
	userLocks    [64]sync.Mutex // striped by login (userLock): one raise at a time per user on this replica, bounded memory
	afterList    func()         // test hook: runs between the GitHub list and the reservation
	midReserve   func()         // test hook: runs inside reserve, after budget_github is read
	midReconcile func()         // test hook: runs inside reconcileUser's tx, after the version check

	writeTimeout      time.Duration
	verifyRetryDelays []time.Duration
}

func newBudgetRaiseHandlers(cfg *config.Config, policy raisePolicy, writer *budgetWriter, seats SeatLookup) (*BudgetRaiseHandlers, error) {
	loc, err := time.LoadLocation(cfg.BudgetTimeZone)
	if err != nil {
		return nil, fmt.Errorf("BUDGET_TIME_ZONE: %w", err)
	}
	h := &BudgetRaiseHandlers{
		store: &budgetStore{dsn: cfg.BudgetDatabaseURL}, writer: writer, seats: seats,
		mode: config.ParseBudgetWrites(cfg.BudgetWrites), defaultUSD: cfg.BudgetDefaultUSD, loc: loc,
		policy: policy,
		open:   cfg.BudgetRaisesOpen, testUsers: cfg.BudgetTestUsers, now: time.Now,
		limiter:           &loginLimiter{per: budgetRatePerMin, window: time.Minute, seen: map[string]*loginWindow{}},
		writeTimeout:      budgetWriteTimeout,
		verifyRetryDelays: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second},
	}
	h.profiles = profile.NewHandlers(h.store.get, nil, func(login string) bool { return h.limiter.allow(login, h.now()) })
	if writer != nil {
		writer.owns = h.ownsBudget
	}
	return h, nil
}

// Profile returns the shared profile handlers, or nil when raises are unconfigured.
func (h *BudgetRaiseHandlers) Profile() *profile.Handlers {
	if h == nil {
		return nil
	}
	return h.profiles
}

// Pool returns the shared Postgres pool getter, or nil when unconfigured.
func (h *BudgetRaiseHandlers) Pool() func(context.Context) (*pgxpool.Pool, error) {
	if h == nil || h.store == nil || h.store.dsn == "" {
		return nil
	}
	return h.store.get
}

// loginLimiter is a fixed-window request counter per GitHub login.
// shortcut: per replica (max 2), so the real limit is up to 2x; move to
// Postgres if abuse shows up.
type loginLimiter struct {
	mu     sync.Mutex
	per    int
	window time.Duration
	seen   map[string]*loginWindow
}

type loginWindow struct {
	start time.Time
	n     int
}

func (l *loginLimiter) allow(login string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.seen[login]
	if w == nil || now.Sub(w.start) >= l.window {
		if len(l.seen) > 10000 { // bound memory: drop everything rather than grow
			l.seen = map[string]*loginWindow{}
		}
		w = &loginWindow{start: now}
		l.seen[login] = w
	}
	w.n++
	return w.n <= l.per
}

// callerLogin is the only source of identity: the auth and identity
// middleware. Body and query never name the caller.
func callerLogin(r *http.Request) (string, bool) {
	id, ok := auth.GetResolvedIdentity(r.Context())
	if !ok || id.GitHubUsername == "" {
		return "", false
	}
	return strings.ToLower(id.GitHubUsername), true
}

// wrap answers 503 when the feature is not configured and applies the rate limit.
func (h *BudgetRaiseHandlers) wrap(next func(*BudgetRaiseHandlers, http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h == nil {
			respondError(w, "budget_writes_unavailable", "Budget raises are not configured", http.StatusServiceUnavailable)
			return
		}
		login, ok := callerLogin(r)
		if !ok {
			respondError(w, "unauthorized", "Caller identity could not be determined", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet && !h.limiter.allow(login, h.now()) {
			respondError(w, "rate_limited", "Too many requests", http.StatusTooManyRequests)
			return
		}
		next(h, w, r, login)
	}
}

func dbUnavailable(w http.ResponseWriter, err error) {
	slog.Error("Budget database unavailable", "error", err)
	respondError(w, "budget_writes_unavailable", "Budget database unavailable", http.StatusServiceUnavailable)
}

func decodeStrict(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	// One JSON value and nothing after it; the trailing read also enforces the size limit.
	if err := dec.Decode(v); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		respondError(w, "invalid_request", "Invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

// TeamSource aliases profile.TeamSource for callers wiring budget raises.
type TeamSource = profile.TeamSource

func (h *BudgetRaiseHandlers) handleOptions(w http.ResponseWriter, r *http.Request, login string) {
	teams, _ := h.profiles.Teams(r.Context(), login)
	noCacheControl(w)
	respondJSON(w, map[string]any{
		"roles": profile.Roles, "categories": budgetCategories, "expectedValues": budgetExpectedValues,
		"teams":   teams,
		"stepUsd": h.policy.StepUSD, "capUsd": h.policy.CapUSD, "allowedAmountsUsd": h.policy.AllowedAmountsUSD,
		"defaultUsd": h.defaultUSD, "freeTextMax": budgetFreeTextMax,
	}, http.StatusOK)
}

type raiseView struct {
	ID            string    `json:"id"`
	CreatedAt     time.Time `json:"createdAt"`
	Month         string    `json:"month"`
	AmountUSD     int       `json:"amountUsd"`
	BudgetSetUSD  *int      `json:"budgetSetUsd"`
	Category      string    `json:"category"`
	TeamID        string    `json:"teamId"`
	ExpectedValue string    `json:"expectedValue"`
	FreeText      *string   `json:"freeText"`
	Status        string    `json:"status"`
	AdminOverride bool      `json:"adminOverride"`
}

type delegatedRaiseView struct {
	CreatedAt     time.Time `json:"createdAt"`
	Month         string    `json:"month"`
	AmountUSD     int       `json:"amountUsd"`
	Category      string    `json:"category"`
	Status        string    `json:"status"`
	AdminOverride bool      `json:"adminOverride"`
}

func raisesForCaller(ctx context.Context, raises []raiseView) any {
	identity, ok := auth.GetResolvedIdentity(ctx)
	if !ok || identity.Source != "on-behalf-of" || raises == nil {
		return raises
	}
	out := make([]delegatedRaiseView, 0, len(raises))
	for _, r := range raises {
		out = append(out, delegatedRaiseView{
			CreatedAt: r.CreatedAt, Month: r.Month, AmountUSD: r.AmountUSD,
			Category: r.Category, Status: r.Status, AdminOverride: r.AdminOverride,
		})
	}
	return out
}

const raiseColumns = "id::text, created_at, to_char(month, 'YYYY-MM-DD'), amount_usd, budget_set_usd, category, team_id, expected_value, free_text, status, admin_override"

func scanRaise(row pgx.Row) (raiseView, error) {
	var v raiseView
	err := row.Scan(&v.ID, &v.CreatedAt, &v.Month, &v.AmountUSD, &v.BudgetSetUSD, &v.Category, &v.TeamID, &v.ExpectedValue, &v.FreeText, &v.Status, &v.AdminOverride)
	return v, err
}

func (h *BudgetRaiseHandlers) listRaises(ctx context.Context, login string, month *time.Time) ([]raiseView, error) {
	pool, err := h.store.get(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, "SELECT "+raiseColumns+" FROM budget_raises WHERE github_login = $1 AND ($2::date IS NULL OR month = $2) ORDER BY created_at DESC LIMIT 200", login, month)
	if err != nil {
		return nil, err
	}
	out := []raiseView{}
	defer rows.Close()
	for rows.Next() {
		v, err := scanRaise(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// budgetGetRaisesTimeout caps what Postgres and the two GitHub calls in
// eligibility can add to GET /budget, which nav-pilot and my-copilot already
// call. At 1 s, GitHub latency alone could refuse a valid top-up.
const budgetGetRaisesTimeout = 3 * time.Second

func (h *BudgetRaiseHandlers) monthRaises(ctx context.Context, login string, month time.Time) ([]raiseView, raiseEligibility, error) {
	ctx, cancel := context.WithTimeout(ctx, budgetGetRaisesTimeout)
	defer cancel()
	raises, err := h.listRaises(ctx, login, &month)
	if err != nil {
		return nil, raiseEligibility{}, err
	}
	return raises, h.eligibility(ctx, login, month), nil
}

func (h *BudgetRaiseHandlers) writesAvailable() bool {
	return h.seats != nil && (h.mode == "dry_run" || (h.mode == "on" && h.writer != nil))
}

type raiseEligibility struct {
	Reason         string `json:"reason,omitempty"`
	BudgetUSD      int    `json:"budgetUsd"`
	RemainingCents int64  `json:"remainingCents"`
}

func (h *BudgetRaiseHandlers) eligibility(ctx context.Context, login string, month time.Time) raiseEligibility {
	if !h.open && !h.testUsers[login] {
		return raiseEligibility{Reason: "not_open"}
	}
	if !h.writesAvailable() {
		return raiseEligibility{Reason: "budget_writes_unavailable"}
	}
	pool, err := h.store.get(ctx)
	if err != nil {
		return raiseEligibility{Reason: "budget_writes_unavailable"}
	}
	seat, err := h.seats.GetCopilotSeat(ctx, login)
	if err != nil {
		return raiseEligibility{Reason: "budget_writes_unavailable"}
	}
	if seat == nil {
		return raiseEligibility{Reason: "forbidden"}
	}
	var pending bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM budget_raises WHERE github_login = $1 AND status = 'pending')`, login).Scan(&pending); err != nil {
		return raiseEligibility{Reason: "budget_writes_unavailable"}
	}
	if pending {
		return raiseEligibility{Reason: "raise_in_progress"}
	}
	if h.writer == nil {
		return raiseEligibility{Reason: "billing_unverified"}
	}
	list, status, err := h.writer.listUser(ctx, login)
	if err != nil {
		// No error text: a *url.Error carries the login in the query string.
		slog.Warn("Budget raise eligibility: GitHub budget list failed", "status", status, "timeout", errors.Is(err, context.DeadlineExceeded), "login_mismatch", errors.Is(err, errBudgetLoginMismatch))
		return raiseEligibility{Reason: "billing_unverified"}
	}
	own, err := h.readOwnership(ctx, pool.Query, login, list)
	if err != nil {
		return raiseEligibility{Reason: "budget_writes_unavailable"}
	}
	if len(own.foreign) > 0 {
		return raiseEligibility{Reason: "own_budget"}
	}
	current, remaining, ok := list.verifiedAmounts(month, own.ownID, h.writer.budgetType)
	if !ok || !month.Equal(h.budgetMonth()) || len(own.owned) > 1 {
		slog.Warn("Budget raise eligibility: GitHub billing data not verified", "amounts_verified", ok, "owned", len(own.owned))
		return raiseEligibility{Reason: "billing_unverified"}
	}
	return raiseEligibility{BudgetUSD: current, RemainingCents: remaining}
}

func (h *BudgetRaiseHandlers) handleListRaises(w http.ResponseWriter, r *http.Request, login string) {
	out, err := h.listRaises(r.Context(), login, nil)
	if err != nil {
		dbUnavailable(w, err)
		return
	}
	noCacheControl(w)
	respondJSON(w, map[string]any{"raises": raisesForCaller(r.Context(), out)}, http.StatusOK)
}

type raiseInput struct {
	AmountUSD     int     `json:"amountUsd"`
	Category      string  `json:"category"`
	TeamID        string  `json:"teamId"`
	ExpectedValue string  `json:"expectedValue"`
	FreeText      *string `json:"freeText"`
}

func idempotencyKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" || len(key) > 200 {
		respondError(w, "invalid_request", "Idempotency-Key header is required (max 200 characters)", http.StatusBadRequest)
		return "", false
	}
	return key, true
}

func (h *BudgetRaiseHandlers) handleRaise(w http.ResponseWriter, r *http.Request, login string) {
	key, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	var in raiseInput
	body := struct {
		*raiseInput
		AmountUSD          *int            `json:"amountUsd"`
		IgnoredDisplayName json.RawMessage `json:"displayName"`
	}{raiseInput: &in, AmountUSD: new(h.policy.StepUSD)}
	if !decodeStrict(w, r, &body) {
		return
	}
	if body.AmountUSD == nil {
		respondError(w, "invalid_amount", "Choose a configured top-up amount", http.StatusBadRequest)
		return
	}
	in.AmountUSD = *body.AmountUSD
	// Replay a known key before any membership check, so a retry after a lost
	// response returns the first raise even if the team has changed since.
	// A stale pending row is not replayed here: reserve reconciles it under the
	// per-user lock. Clearing the team skips the membership check for it too.
	if pool, err := h.store.get(r.Context()); err == nil {
		if prev, err := scanRaise(pool.QueryRow(r.Context(), "SELECT "+raiseColumns+" FROM budget_raises WHERE github_login = $1 AND idempotency_key = $2", login, key)); err == nil {
			if !sameRaise(prev.AmountUSD, prev.AdminOverride, in.AmountUSD, false) {
				respondError(w, "idempotency_conflict", "The key belongs to a different raise", http.StatusConflict)
				return
			}
			if prev.Status != "pending" || time.Since(prev.CreatedAt) < budgetPendingStale || !slices.Contains(h.policy.AllowedAmountsUSD, in.AmountUSD) {
				respondJSON(w, map[string]any{"raise": prev, "replayed": true}, http.StatusOK)
				return
			}
			in.TeamID = ""
		}
	}
	if !slices.Contains(h.policy.AllowedAmountsUSD, in.AmountUSD) {
		respondError(w, "invalid_amount", "Choose a configured top-up amount", http.StatusBadRequest)
		return
	}
	if !slices.Contains(budgetCategories, in.Category) || !slices.Contains(budgetExpectedValues, in.ExpectedValue) ||
		(in.TeamID != "" && !h.profiles.IsValidTeam(r.Context(), login, in.TeamID)) || (in.FreeText != nil && !validFreeText(*in.FreeText)) {
		respondError(w, "invalid_request", "Unknown category, team or expected value, or free text too long", http.StatusBadRequest)
		return
	}
	if in.FreeText != nil && strings.TrimSpace(*in.FreeText) == "" {
		in.FreeText = nil
	}
	h.raise(w, r, login, login, in, key, false)
}

// validFreeText: at most 500 characters of valid UTF-8, no control
// characters except line breaks and tabs (Postgres rejects NUL).
func validFreeText(s string) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > budgetFreeTextMax {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' })
}

func (h *BudgetRaiseHandlers) handleAdminOverride(w http.ResponseWriter, r *http.Request, actor string) {
	key, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	// The one place a login comes from the body: the target, admins only (PRD review B5).
	var in struct {
		GitHubLogin string `json:"githubLogin"`
	}
	if !decodeStrict(w, r, &in) {
		return
	}
	if !githubLoginPattern.MatchString(in.GitHubLogin) {
		respondError(w, "invalid_request", "Invalid githubLogin", http.StatusBadRequest)
		return
	}
	target := strings.ToLower(in.GitHubLogin)
	h.raise(w, r, actor, target, raiseInput{AmountUSD: h.policy.StepUSD, Category: "annet", ExpectedValue: "annet"}, key, true)
}

func sameRaise(storedAmount int, storedAdmin bool, requestedAmount int, admin bool) bool {
	return storedAdmin == admin && (admin || storedAmount == requestedAmount)
}

type raiseResult struct {
	Raise      raiseView `json:"raise"`
	BudgetUSD  int       `json:"budgetUsd"`
	ExpiresAt  string    `json:"expiresAt"`
	RaisesLeft int       `json:"raisesLeft"`
	DryRun     bool      `json:"dryRun"`
}

// budgetPendingStale is how long a pending raise may stay pending before the
// next request for the same user reconciles it (process died mid-write).
const budgetPendingStale = 2 * time.Minute

const budgetWriteTimeout = 45 * time.Second

func (h *BudgetRaiseHandlers) budgetMonth() time.Time {
	now := h.now().In(h.loc)
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, h.loc)
}

// raise runs one raise for target. Every step fails closed: nothing is
// written to GitHub before the raise row exists, and only budget IDs from
// budget_github are ever patched (F6, F8). No pool connection is held across
// a GitHub call.
func (h *BudgetRaiseHandlers) raise(w http.ResponseWriter, r *http.Request, actor, target string, in raiseInput, key string, admin bool) {
	ctx := r.Context()
	var displayName *string
	if user, ok := auth.UserFromContext(ctx); !admin && ok && user.HasValidatedDelegatedToken() {
		if name := strings.TrimSpace(user.Name); name != "" {
			displayName = &name
		}
	}
	dry := h.mode == "dry_run"
	// Before opening, only test users get a budget written, admin override
	// included: an override must not hard-stop someone outside the test.
	if !h.open && !h.testUsers[target] {
		if admin {
			slog.Warn("Budget admin override refused: raises not open and target is not a test user")
			if pool, err := h.store.get(ctx); err == nil {
				if _, err := pool.Exec(ctx, `INSERT INTO budget_audit (actor, action, dry_run) VALUES ($1, 'admin_override', $2)`, actor, dry); err != nil {
					slog.Error("Budget audit insert failed for refused override", "error", err)
				}
			}
		}
		respondError(w, "not_open", "Raises are not open yet", http.StatusConflict)
		return
	}
	if !h.writesAvailable() {
		respondError(w, "budget_writes_unavailable", "Budget writes are not available", http.StatusServiceUnavailable)
		return
	}
	pool, err := h.store.get(ctx)
	if err != nil {
		dbUnavailable(w, err)
		return
	}
	p, err := profile.Read(ctx, pool, target)
	if err != nil {
		dbUnavailable(w, err)
		return
	}
	if !p.Exists && !admin {
		respondError(w, "profile_required", "Fill in your profile first", http.StatusConflict)
		return
	}
	if in.TeamID == "" {
		in.TeamID = profile.TeamOther
		// A saved team the user has since left counts as «annet».
		if p.Exists && h.profiles.IsValidTeam(ctx, target, p.TeamID) {
			in.TeamID = p.TeamID
		}
	} else if !h.profiles.IsValidTeam(ctx, target, in.TeamID) {
		respondError(w, "invalid_request", "Team is not one of yours", http.StatusBadRequest)
		return
	}

	// F12: active licence. A failed lookup is 503, never a guess. A seat with a
	// pending_cancellation_date is still active until that date, so it counts.
	seat, err := h.seats.GetCopilotSeat(ctx, target)
	if err != nil {
		slog.Error("Copilot seat lookup failed for budget raise", "error", err)
		respondError(w, "budget_writes_unavailable", "Could not verify Copilot licence", http.StatusServiceUnavailable)
		return
	}
	if seat == nil {
		respondError(w, "forbidden", "No active Copilot licence", http.StatusForbidden)
		return
	}

	mu := h.userLock(target)
	mu.Lock()
	defer mu.Unlock()

	month := h.budgetMonth()
	expires := month.AddDate(0, 1, 0) // F5: first day of next month, always in the future
	action := "raise"
	if admin {
		action = "admin_override"
	}

	// Read GitHub before taking the database lock (F8 needs the list). Another
	// replica may change things between the two, so reserve checks the user's
	// raise state is what it was before the list, and otherwise we list again.
	var plan raisePlan
	var failCode string
	for attempt := 0; ; attempt++ {
		var fp int64
		if err = pool.QueryRow(ctx, raiseFingerprintSQL, target).Scan(&fp); err != nil {
			dbUnavailable(w, err)
			return
		}
		var list *ghUserBudgets
		if h.writer != nil {
			if list, _, err = h.writer.listUser(ctx, target); err != nil {
				if errors.Is(err, errBudgetLoginMismatch) {
					respondError(w, "billing_unverified", errBudgetLoginMismatch.Error(), http.StatusConflict)
					return
				}
				slog.Error("Budget list failed before raise", "error", err)
				list = nil
			}
		}
		if h.afterList != nil {
			h.afterList()
		}
		plan, failCode, err = h.reserve(ctx, pool, reservation{actor: actor, target: target, key: key, admin: admin, dry: dry, in: in, month: month, expires: expires, list: list, action: action, fingerprint: fp, displayName: displayName})
		if failCode != "stale" || err != nil {
			break
		}
		if attempt == 2 {
			failCode = "raise_in_progress"
			break
		}
	}
	switch {
	case err != nil:
		dbUnavailable(w, err)
		return
	case plan.replay != nil:
		respondJSON(w, map[string]any{"raise": *plan.replay, "replayed": true}, http.StatusOK)
		return
	case failCode != "":
		msg := map[string]string{
			"cap_reached":          "The full top-up would exceed the monthly ceiling",
			"remaining_too_high":   "The remaining monthly budget must be less than the top-up",
			"billing_unverified":   "Could not confirm the user's budget and consumption from a complete, unambiguous GitHub response for this top-up",
			"idempotency_conflict": "The key belongs to a different raise",
			"own_budget":           "You have a separate budget and cannot use self-service top-ups",
			"raise_in_progress":    "Another raise is in progress, try again shortly",
		}[failCode]
		respondError(w, failCode, msg, http.StatusConflict)
		return
	}

	result := raiseResult{BudgetUSD: plan.amount, ExpiresAt: expires.Format(time.DateOnly), RaisesLeft: h.policy.remainingRaises(plan.amount)}
	// The audit row was written with the reservation; this records the result.
	audit := func(c context.Context, githubStatus int, id string) error {
		_, err := pool.Exec(c, "UPDATE budget_audit SET github_status = NULLIF($2, 0), github_budget_id = NULLIF($3, '') WHERE id = $1", plan.auditID, githubStatus, id)
		if err != nil {
			slog.Error("Budget audit update failed", "error", err)
		}
		return err
	}

	if dry { // F17: everything except the GitHub write
		op := "create"
		if plan.ownID != "" {
			op = "patch"
		}
		slog.Info("Budget dry run: would write GitHub budget", "op", op, "budget_amount", plan.amount, "expires_at", result.ExpiresAt, "admin_override", admin)
		_ = audit(ctx, 0, plan.ownID) // the intent row already says dry run
		result.Raise, result.DryRun = plan.raise, true
		respondJSON(w, result, http.StatusCreated)
		return
	}

	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.writeTimeout)
	defer cancel()
	ownID, ghStatus, unknown, err := h.write(wctx, pool, target, plan, month, expires)
	final := "applied"
	switch {
	case err != nil && unknown:
		// GitHub may hold the budget even if we could not verify it or store its
		// ID. Leave the raise pending so reconciliation can settle it later.
		final = "pending"
		slog.Error("Budget write outcome unknown, left pending", "github_status", ghStatus, "error", err)
	case err != nil:
		final = "failed"
		slog.Error("Budget write failed", "github_status", ghStatus, "error", err)
	}
	var settled string // set when a reconciliation settled the raise first
	// Read-back retries can exhaust wctx after GitHub has accepted the write.
	resultCtx, cancelResult := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancelResult()
	// Result audit and status in one transaction under the user's lock. If it
	// fails, the raise stays pending and the next raise reconciles it.
	if dbErr := lockedTx(resultCtx, pool, target, writes(func(tx pgx.Tx) error {
		if _, err := tx.Exec(resultCtx, "UPDATE budget_audit SET github_status = NULLIF($2, 0), github_budget_id = NULLIF($3, '') WHERE id = $1", plan.auditID, ghStatus, ownID); err != nil {
			return err
		}
		// Only from pending: a reconciliation that already settled this raise
		// (another replica, after budgetPendingStale) wins.
		tag, err := tx.Exec(resultCtx, "UPDATE budget_raises SET status = $2 WHERE id = $1 AND status = 'pending'", plan.raise.ID, final)
		if err == nil && tag.RowsAffected() == 0 {
			err = tx.QueryRow(resultCtx, "SELECT status FROM budget_raises WHERE id = $1", plan.raise.ID).Scan(&settled)
		}
		return err
	})); dbErr != nil {
		slog.Error("Budget raise result not recorded, left pending", "error", dbErr)
		final = "pending"
		if err == nil {
			err = dbErr
		}
	}
	if settled != "" {
		slog.Warn("Budget raise already settled by reconciliation", "status", settled)
		final = settled
		if settled == "applied" {
			err = nil
		} else if err == nil {
			err = fmt.Errorf("raise settled as %s by reconciliation", settled)
		}
	}
	plan.raise.Status = final
	result.Raise = plan.raise
	if err != nil {
		problem := map[string]any{"type": "https://copilot-api.nav.no/errors/github_error", "status": http.StatusBadGateway, "raise": plan.raise}
		if errors.Is(err, errBudgetLoginMismatch) {
			problem["detail"] = errBudgetLoginMismatch.Error()
		}
		respondJSON(w, problem, http.StatusBadGateway)
		return
	}
	respondJSON(w, result, http.StatusCreated)
}

type reservation struct {
	actor, target, key, action string
	admin, dry                 bool
	in                         raiseInput
	displayName                *string
	month, expires             time.Time
	list                       *ghUserBudgets // nil when the GitHub read failed or was unavailable
	fingerprint                int64          // raiseFingerprintSQL before the list was read
}

// raiseFingerprintSQL reads the user's version, which lockedTx bumps on every
// locked write, so it changes whenever budget_github or a raise may have.
const raiseFingerprintSQL = "SELECT COALESCE((SELECT version FROM budget_user_versions WHERE github_login = $1), 0)"

type raisePlan struct {
	replay  *raiseView
	raise   raiseView
	amount  int
	before  *int
	ownID   string   // our budget to PATCH; empty means POST
	prev    ghBudget // ownID as listed before the write
	gone    []string // our recorded IDs GitHub no longer lists
	auditID int64    // audit intent row written with the reservation
}

// reserve does every database check and inserts the raise row in one short
// transaction under a per-user advisory lock (F9 across replicas).
func (h *BudgetRaiseHandlers) reserve(ctx context.Context, pool *pgxpool.Pool, rv reservation) (raisePlan, string, error) {
	var plan raisePlan
	var code string
	var wrote bool // only a reservation that changed rows bumps the version
	reserveIn := func(tx pgx.Tx) error {
		plan, code, wrote = raisePlan{}, "", false
		// F9: the same key gives the same raise. A same-key retry of a stuck
		// (stale) pending raise reconciles it first, or it would replay
		// pending forever.
		var replayID string
		var stuck, storedAdmin bool
		var storedAmount int
		if err := tx.QueryRow(ctx, "SELECT id::text, status = 'pending' AND created_at < now() - $3::interval, amount_usd, admin_override FROM budget_raises WHERE github_login = $1 AND idempotency_key = $2",
			rv.target, rv.key, budgetPendingStale.String()).Scan(&replayID, &stuck, &storedAmount, &storedAdmin); err == nil {
			if !sameRaise(storedAmount, storedAdmin, rv.in.AmountUSD, rv.admin) {
				code = "idempotency_conflict"
				return nil
			}
			if !stuck {
				prev, err := scanRaise(tx.QueryRow(ctx, "SELECT "+raiseColumns+" FROM budget_raises WHERE id = $1", replayID))
				plan.replay = &prev
				return err
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var fp int64
		if err := tx.QueryRow(ctx, raiseFingerprintSQL, rv.target).Scan(&fp); err != nil {
			return err
		}
		if fp != rv.fingerprint {
			code = "stale" // the GitHub list predates another replica's raise
			return nil
		}

		own, err := h.readOwnership(ctx, tx.Query, rv.target, rv.list)
		if err != nil {
			return err
		}
		plan.ownID, plan.gone = own.ownID, own.gone

		// A pending row younger than budgetPendingStale is a raise in flight on
		// another replica. Older ones died mid-write: reconcile them now.
		var stale []staleRow
		if h.midReserve != nil {
			h.midReserve()
		}
		pend, err := tx.Query(ctx, "SELECT id::text, COALESCE(budget_set_usd, 0), month, created_at < now() - $2::interval FROM budget_raises WHERE github_login = $1 AND status = 'pending'", rv.target, budgetPendingStale.String())
		if err != nil {
			return err
		}
		for pend.Next() {
			var id string
			var amount int
			var m time.Time
			var old bool
			if err := pend.Scan(&id, &amount, &m, &old); err != nil {
				pend.Close()
				return err
			}
			if !old {
				code = "raise_in_progress"
			}
			// month is a date: rebuild it in our zone, as the raise computed it.
			stale = append(stale, staleRow{id, amount, time.Date(m.Year(), m.Month(), 1, 0, 0, 0, 0, h.loc)})
		}
		pend.Close()
		if err := pend.Err(); err != nil || code != "" {
			return err
		}
		if rv.list == nil {
			// Without a GitHub list there is no evidence to settle a stuck raise.
			stale = nil
		}
		if len(stale) > 0 {
			settled, err := h.settleStale(ctx, tx, rv.target, stale, &own)
			if err != nil {
				return err
			}
			wrote = settled > 0
			plan.ownID = own.ownID
			if settled > 0 && replayID == "" {
				code = "stale" // Re-read both billing amounts after reconciliation changed the user version.
				return nil
			}
			if settled < len(stale) && replayID == "" {
				code = "raise_in_progress"
				return nil
			}
		}
		foreign := own.foreign

		if replayID != "" { // the stuck raise is reconciled now: answer with it
			prev, err := scanRaise(tx.QueryRow(ctx, "SELECT "+raiseColumns+" FROM budget_raises WHERE id = $1", replayID))
			plan.replay = &prev
			return err
		}

		if len(foreign) > 0 { // F8: a budget we did not create means hands off
			code = "own_budget"
			return nil
		}

		var current int
		var remaining int64
		var verified bool
		if h.writer != nil && len(own.owned) <= 1 {
			current, remaining, verified = rv.list.verifiedAmounts(rv.month, own.ownID, h.writer.budgetType)
		}
		if !verified || !rv.month.Equal(h.budgetMonth()) {
			code = "billing_unverified"
			if rv.dry {
				_, err := tx.Exec(ctx, `INSERT INTO budget_audit (actor, action, dry_run, reason) VALUES ($1, $2, true, $3)`, rv.actor, rv.action, code)
				return err
			}
			return nil
		}
		// GitHub's list can lag a raise this month that we already confirmed
		// (#3525). Building on it would write the same target twice and credit
		// both, so treat it as stale and read again. Only while our budget is
		// listed: one deleted in GitHub is replaced, as before. An admin
		// override skips the 409 (owner decision, #3557) but builds on the
		// confirmed target, so it never lowers a limit. Its audit row keeps
		// the listed amount as budget_before_usd.
		var confirmed int
		if err := tx.QueryRow(ctx, "SELECT COALESCE(max(budget_set_usd), 0) FROM budget_raises WHERE github_login = $1 AND month = $2 AND status = 'applied'", rv.target, rv.month).Scan(&confirmed); err != nil {
			return err
		}
		base := current
		if own.ownID != "" && current < confirmed {
			if !rv.admin {
				slog.Warn("Budget list is below the last confirmed target this month, reading again", "budget_usd", current, "confirmed_usd", confirmed)
				code = "stale"
				return nil
			}
			base = confirmed
		}
		if !rv.admin {
			code = h.policy.refusal(current, remaining, rv.in.AmountUSD)
			if code != "" {
				return nil
			}
		}
		plan.before = new(current)
		plan.amount = base + rv.in.AmountUSD
		for _, b := range own.owned {
			if b.ID == plan.ownID {
				plan.prev = b
			}
		}

		status := "pending"
		if rv.dry {
			status = "dry_run"
		}
		wrote = true
		v, err := scanRaise(tx.QueryRow(ctx, `INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, free_text, status, admin_override, display_name)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING `+raiseColumns,
			rv.target, rv.key, rv.month, rv.in.AmountUSD, plan.amount, rv.in.Category, rv.in.TeamID, rv.in.ExpectedValue, rv.in.FreeText, status, rv.admin, rv.displayName))
		plan.raise = v
		if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.ConstraintName == "budget_raises_one_pending" {
			code = "raise_in_progress" // the schema caught a second raise in flight
			return errRollback
		}
		if err != nil {
			return err
		}
		// Audit intent in the same transaction: no GitHub write or dry run
		// without its audit row (F15).
		return tx.QueryRow(ctx, `INSERT INTO budget_audit (raise_id, actor, action, budget_before_usd, budget_set_usd, expires_at, github_budget_id, dry_run)
			VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), $8) RETURNING id`, v.ID, rv.actor, rv.action, plan.before, plan.amount, rv.expires, plan.ownID, rv.dry).Scan(&plan.auditID)
	}
	err := lockedTx(ctx, pool, rv.target, func(tx pgx.Tx) (bool, error) { err := reserveIn(tx); return wrote, err })
	if errors.Is(err, errRollback) {
		err = nil
	}
	return plan, code, err
}

// errRollback ends a transaction without it counting as a failure.
var errRollback = errors.New("rollback")

// lockedTx runs fn in a transaction holding the user's advisory lock. Every
// change to a user's raises or budget_github goes through it, so reserve on
// another replica sees either all of a write's bookkeeping or none (#2715).
// The guards that carry this are reserve and the final step (result audit and
// status); TestBudgetRaiseFinalStepLocked and TestBudgetRaiseAcrossReplicas
// fail without them. The locks on recordOwnBudget and on gone-marking are
// defence in depth: no known interleaving depends on them, so no test does.
// writes adapts a transaction body that always writes.
func writes(fn func(pgx.Tx) error) func(pgx.Tx) (bool, error) {
	return func(tx pgx.Tx) (bool, error) { return true, fn(tx) }
}

// fn reports whether it wrote; only then is the user's version bumped, so a
// read-only pass (a replay, a stale-list retry) cannot make another
// request's list look stale.
func lockedTx(ctx context.Context, pool *pgxpool.Pool, login string, fn func(pgx.Tx) (bool, error)) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "budget:"+login); err != nil {
			return err
		}
		wrote, err := fn(tx)
		if err != nil || !wrote {
			return err
		}
		// Bump after fn, so reserve compares the version it saw before its list.
		_, err = tx.Exec(ctx, `INSERT INTO budget_user_versions (github_login, version) VALUES ($1, 1)
			ON CONFLICT (github_login) DO UPDATE SET version = budget_user_versions.version + 1`, login)
		return err
	})
}

// recordOwnBudget stores id as the user's budget for month. An ID moves with
// the month it is reused in (B4); a replaced ID for the same month is
// overwritten, its history stays in budget_audit.
func recordOwnBudget(ctx context.Context, tx pgx.Tx, login string, month time.Time, id string, amount int, expires time.Time) error {
	if _, err := tx.Exec(ctx, "DELETE FROM budget_github WHERE github_budget_id = $1 AND month <> $2 AND github_login = $3", id, month, login); err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `INSERT INTO budget_github (github_login, month, github_budget_id, amount_usd, expires_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (github_login, month) DO UPDATE SET github_budget_id = EXCLUDED.github_budget_id, amount_usd = EXCLUDED.amount_usd, expires_at = EXCLUDED.expires_at, deleted_at = NULL`,
		login, month, id, amount, expires)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return errors.New("budget ownership was not recorded")
	}
	return nil
}

// write PATCHes our budget or POSTs a new one, records it and reads it back.
// ctx is detached from the request.
func (h *BudgetRaiseHandlers) write(ctx context.Context, pool *pgxpool.Pool, target string, plan raisePlan, month, expires time.Time) (ownID string, status int, unknown bool, err error) {
	for _, id := range plan.gone { // ours, but GitHub no longer lists it: gone
		if err := lockedTx(ctx, pool, target, writes(func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "UPDATE budget_github SET deleted_at = now() WHERE github_budget_id = $1", id); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO budget_audit (raise_id, actor, action, github_budget_id, dry_run) VALUES ($1, 'system', 'expire_delete', $2, false)`, plan.raise.ID, id)
			return err
		})); err != nil {
			return "", 0, false, err
		}
	}
	if !month.Equal(h.budgetMonth()) {
		return "", 0, false, errors.New("billing month changed before GitHub write")
	}
	writeCtx, cancel := context.WithTimeout(ctx, expires.Sub(h.now()))
	defer cancel()
	ownID = plan.ownID
	if ownID != "" {
		status, err = h.writer.patchOwnBudget(writeCtx, ownID, plan.amount, expires)
		// No answer or a 5xx: GitHub may have applied it. Our ID is recorded,
		// so pending lets the next raise reconcile instead of saying failed.
		unknown = err != nil && (status == 0 || status/100 == 5)
	} else {
		ownID, status, err = h.writer.createUserBudget(writeCtx, target, plan.amount, expires)
		// No response, a 2xx we could not read, or a 5xx: GitHub may have created it.
		unknown = err != nil && (status == 0 || status/100 == 2 || status/100 == 5)
		if unknown {
			// Result unknown (connection lost). Adopt the one new user budget
			// only if it is exactly what we sent.
			if list, _, lerr := h.writer.listUser(ctx, target); lerr == nil {
				var match []string
				for _, b := range list.Budgets {
					if matchesWrite(b, h.writer.budgetType, plan.amount, expires) {
						match = append(match, b.ID)
					}
				}
				if len(match) == 1 {
					ownID, err, unknown = match[0], nil, false
					status = http.StatusCreated
				}
			} else {
				err = errors.Join(err, lerr)
			}
		}
	}
	if err != nil {
		return ownID, status, unknown, err
	}
	if err := lockedTx(ctx, pool, target, writes(func(tx pgx.Tx) error {
		return recordOwnBudget(ctx, tx, target, month, ownID, plan.amount, expires)
	})); err != nil {
		// The budget exists in GitHub but its ID is not stored: the next raise
		// reconciles it as a stale pending row. Loud, so an admin can check.
		slog.Error("Budget written in GitHub but its ID was not stored", "github_budget_id", ownID, "error", err)
		// GitHub took the write (POST or PATCH) but we could not record it:
		// unknown, so reconciliation verifies it instead of a false failed.
		return ownID, status, true, err
	}
	err = h.verify(ctx, target, ownID, plan.prev, plan.amount, expires)
	// Read-back detects out-of-band edits that leave different values in GitHub.
	// An unavailable read-back leaves the outcome unknown for reconciliation.
	return ownID, status, errors.Is(err, errReadBackUnavailable), err
}

// matchesWrite: the listed budget is exactly what we sent: user scope, amount,
// expiry, SKU, and the configured type when there is one.
func matchesWrite(b ghBudget, budgetType string, amount int, expires time.Time) bool {
	return b.Amount == float64(amount) && matchesBudget(b, budgetType, expires)
}

func matchesBudget(b ghBudget, budgetType string, expires time.Time) bool {
	return b.BudgetScope == "user" && strings.HasPrefix(b.ExpiresAt, expires.Format(time.DateOnly)) &&
		b.SKU == "ai_credits" && (budgetType == "" || b.BudgetType == budgetType)
}

var errReadBackUnavailable = errors.New("budget read-back unavailable")

func effectiveIs(eff *ghEffectiveBudget, id string, amount int, expires time.Time) bool {
	if eff == nil || id == "" || eff.ID != id || (eff.ExpiresAt != "" && !strings.HasPrefix(eff.ExpiresAt, expires.Format(time.DateOnly))) {
		return false
	}
	cents, ok := billingCents(eff.BudgetAmount, false)
	return ok && cents == int64(amount)*100
}

// sameBudget: b is listed exactly as prev was. Consumption is left out, it
// moves on its own.
func sameBudget(b, prev ghBudget) bool {
	return prev.ID != "" && b.ID == prev.ID && b.BudgetScope == prev.BudgetScope && b.BudgetType == prev.BudgetType &&
		b.SKU == prev.SKU && b.Amount == prev.Amount && b.ExpiresAt == prev.ExpiresAt
}

// verify reads the budget back (chapter 7 step 5). The list is the only place
// with expires_at, and a raise without our expiry would never end (R1).
// GitHub's list can lag a successful write: the ID is missing, or still shows
// prev, the budget as it was before our PATCH. Retry both within ctx, then
// leave the outcome unknown for reconciliation. Any other value is a real
// mismatch and fails at once.
// A read-back from prev's amount up to below ours is lag too: an admin
// override on a stale list builds above what prev showed.
func (h *BudgetRaiseHandlers) verify(ctx context.Context, login, id string, prev ghBudget, amount int, expires time.Time) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return errors.Join(errReadBackUnavailable, err)
		}
		list, _, err := h.writer.listUser(ctx, login)
		if err != nil {
			return errors.Join(errReadBackUnavailable, err)
		}
		var lagging error
		for _, b := range list.Budgets {
			if b.ID != id {
				continue
			}
			if matchesWrite(b, h.writer.budgetType, amount, expires) {
				// The budget alone is not the user's limit (#3525): credit only
				// when GitHub reports it as the effective budget, at our amount.
				// Otherwise retry, then leave the outcome unknown.
				if effectiveIs(list.Effective, id, amount, expires) {
					return nil
				}
				lagging = fmt.Errorf("budget %s is not the effective budget at amount %d", id, amount)
				break
			}
			mismatch := fmt.Errorf("budget %s read back as amount %v, expires %q, type %q, sku %q", id, b.Amount, b.ExpiresAt, b.BudgetType, b.SKU)
			lag := b
			if b.Amount >= prev.Amount && b.Amount < float64(amount) {
				lag.Amount = prev.Amount
			}
			if !sameBudget(lag, prev) {
				return mismatch
			}
			lagging = mismatch
			break
		}
		if attempt == len(h.verifyRetryDelays) {
			if lagging != nil {
				return fmt.Errorf("%w, unchanged since before the write: %w", lagging, errReadBackUnavailable)
			}
			return fmt.Errorf("budget %s not listed after write: %w", id, errReadBackUnavailable)
		}
		select {
		case <-ctx.Done():
			return errors.Join(errReadBackUnavailable, ctx.Err())
		case <-time.After(h.verifyRetryDelays[attempt]):
		}
	}
}

// NewBudgetRaiseHandlersFromConfig builds the raise handlers. A missing token
// leaves writer nil (raises 503); a broken token config is an error.
func NewBudgetRaiseHandlersFromConfig(cfg *config.Config, seats SeatLookup, teams TeamSource) (*BudgetRaiseHandlers, error) {
	policy, err := loadRaisePolicy()
	if err != nil {
		return nil, err
	}
	tok, err := newBudgetTokenSource(cfg)
	if err != nil {
		return nil, err
	}
	var writer *budgetWriter
	if tok != nil {
		writer = &budgetWriter{httpClient: &http.Client{Timeout: 15 * time.Second}, baseURL: "https://api.github.com", enterprise: cfg.GitHubEnterprise, token: tok, budgetType: cfg.BudgetGitHubBudgetType}
	}
	slog.Info("Budget raises configured", "writes", config.ParseBudgetWrites(cfg.BudgetWrites), "write_token", tok != nil, "database", cfg.BudgetDatabaseURL != "")
	h, err := newBudgetRaiseHandlers(cfg, policy, writer, seats)
	if h != nil {
		h.profiles.SetTeams(teams)
	}
	return h, err
}

// ownsBudget backs budgetWriter.owns: an ID is ours only if budget_github has it.
func (h *BudgetRaiseHandlers) ownsBudget(ctx context.Context, id string) (bool, error) {
	pool, err := h.store.get(ctx)
	if err != nil {
		return false, err
	}
	var ok bool
	err = pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM budget_github WHERE github_budget_id = $1 AND deleted_at IS NULL)", id).Scan(&ok)
	return ok, err
}

// staleRow is a raise left pending past budgetPendingStale.
type staleRow struct {
	id     string
	amount int
	month  time.Time
}

// ownership is how the user's GitHub budgets relate to budget_github.
type ownership struct {
	ownID   string     // our budget GitHub lists; empty means none
	owned   []ghBudget // listed budgets that are ours
	foreign []ghBudget // listed user budgets that are not
	gone    []string   // our recorded IDs GitHub no longer lists
}

func (h *BudgetRaiseHandlers) readOwnership(ctx context.Context, query func(context.Context, string, ...any) (pgx.Rows, error), login string, list *ghUserBudgets) (ownership, error) {
	var own ownership
	ours := map[string]bool{}
	rows, err := query(ctx, "SELECT github_budget_id FROM budget_github WHERE github_login = $1 AND deleted_at IS NULL", login)
	if err != nil {
		return own, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return own, err
		}
		ours[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil || list == nil {
		return own, err
	}
	listed := map[string]bool{}
	for _, b := range list.Budgets {
		listed[b.ID] = true
		switch {
		case b.BudgetScope == "multi_user_customer" || b.BudgetScope == "enterprise":
		case ours[b.ID]:
			own.ownID = b.ID // review B4: reuse ours, also last month's
			own.owned = append(own.owned, b)
		default:
			own.foreign = append(own.foreign, b)
		}
	}
	for id := range ours {
		if !listed[id] {
			own.gone = append(own.gone, id)
		}
	}
	return own, nil
}

const budgetPendingWrittenCutoff = time.Hour

// Ownership is stored before verification; the audit can have the ID even
// if storing ownership failed, or if the write was a PATCH.
const recordedBudgetIDSQL = `COALESCE(
	(SELECT a.github_budget_id FROM budget_audit a WHERE a.raise_id = r.id AND a.action IN ('raise', 'admin_override') AND NOT a.dry_run ORDER BY a.id DESC LIMIT 1),
	g.github_budget_id, '')`

const raiseOwnershipSQL = `FROM budget_raises r LEFT JOIN budget_github g
	ON g.github_login = r.github_login AND g.month = r.month AND g.amount_usd = r.budget_set_usd AND g.deleted_at IS NULL`

// settleStale recovers budget ownership under the caller's lock. A later list
// cannot confirm which request set the amount, so stale raises are not credited.
func (h *BudgetRaiseHandlers) settleStale(ctx context.Context, tx pgx.Tx, login string, stale []staleRow, own *ownership) (int, error) {
	settled := 0
	for _, p := range stale {
		var writtenID string
		var pastCutoff bool
		if err := tx.QueryRow(ctx, `SELECT `+recordedBudgetIDSQL+`, r.created_at <= now() - $2::interval `+
			raiseOwnershipSQL+` WHERE r.id = $1`, p.id, budgetPendingWrittenCutoff.String()).Scan(&writtenID, &pastCutoff); err != nil {
			return 0, err
		}
		matched := false
		// Its own month and expiry, not this request's: it may be last month's.
		pExpires := p.month.AddDate(0, 1, 0)
		budgetID := writtenID
		for _, b := range own.owned {
			if (writtenID == "" || b.ID == writtenID) && h.writer != nil && b.Amount >= float64(p.amount) && matchesBudget(b, h.writer.budgetType, pExpires) {
				budgetID, matched = b.ID, true
				break
			}
		}
		if !matched && h.writer != nil {
			for i, b := range own.foreign {
				knownMatch := writtenID != "" && b.ID == writtenID && b.Amount >= float64(p.amount) && matchesBudget(b, h.writer.budgetType, pExpires)
				unrecordedMatch := writtenID == "" && len(own.foreign) == 1 && own.ownID == "" && matchesWrite(b, h.writer.budgetType, p.amount, pExpires)
				if !knownMatch && !unrecordedMatch {
					continue
				}
				if err := recordOwnBudget(ctx, tx, login, p.month, b.ID, p.amount, pExpires); err != nil {
					return 0, err
				}
				own.ownID, own.owned = b.ID, append(own.owned, b)
				own.foreign = slices.Delete(own.foreign, i, i+1)
				budgetID, matched = b.ID, true
				break
			}
		}
		if !matched && writtenID != "" && !pastCutoff {
			continue
		}
		// Audit the recovered outcome first, in the same transaction.
		if _, err := tx.Exec(ctx, `INSERT INTO budget_audit (raise_id, actor, action, budget_set_usd, github_budget_id, dry_run) VALUES ($1, 'system', 'retry', $2, NULLIF($3, ''), false)`, p.id, p.amount, budgetID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, "UPDATE budget_raises SET status = 'failed' WHERE id = $1 AND status = 'pending'", p.id); err != nil {
			return 0, err
		}
		settled++
	}
	return settled, nil
}

// budgetReconcileBatch bounds the users one reconcile pass handles.
const budgetReconcileBatch = 50

// budgetPendingAlertAge is how long a raise may stay pending before alerting admins (#2718).
const budgetPendingAlertAge = time.Hour

// budgetRaisesStuckPending holds the count of budget raises still pending past
// budgetPendingAlertAge as of the last reconcile pass (#2718).
var budgetRaisesStuckPending atomic.Int64

func BudgetReconcileMetrics() string {
	return fmt.Sprintf("\n# HELP copilot_api_budget_raises_stuck_pending Number of budget raises stuck in pending for more than one hour\n# TYPE copilot_api_budget_raises_stuck_pending gauge\ncopilot_api_budget_raises_stuck_pending %d\n",
		budgetRaisesStuckPending.Load())
}

// reconcileStuck settles stale pending raises under the same advisory lock as a raise.
func (h *BudgetRaiseHandlers) reconcileStuck(ctx context.Context) (int, error) {
	if h.mode != "on" || h.writer == nil {
		return 0, nil
	}
	pool, err := h.store.get(ctx)
	if err != nil {
		return 0, err
	}
	// Order randomly rather than alphabetically so persistently failing users
	// cannot fill the batch and starve later logins, and concurrent replicas
	// spread their work across eligible users.
	rows, err := pool.Query(ctx, `SELECT github_login FROM budget_raises
		WHERE status = 'pending' AND created_at < now() - $1::interval
		ORDER BY random() LIMIT $2`, budgetPendingStale.String(), budgetReconcileBatch)
	if err != nil {
		return 0, err
	}
	logins, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	settled := 0
	for _, login := range logins {
		if ctx.Err() != nil {
			return settled, ctx.Err()
		}
		n, err := h.reconcileUser(ctx, pool, login)
		if err != nil {
			slog.Warn("Budget reconcile could not check a user's raises", "error", err) // retried next pass
			continue
		}
		settled += n
	}
	var stuck int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM budget_raises WHERE status = 'pending' AND created_at < now() - $1::interval`,
		budgetPendingAlertAge.String()).Scan(&stuck); err != nil {
		slog.Warn("Budget reconcile could not count raises stuck over an hour", "error", err)
	} else {
		budgetRaisesStuckPending.Store(stuck)
		if stuck > 0 {
			slog.Error("Budget raises stuck in pending for over an hour", "count", stuck)
		}
	}
	return settled, nil
}

// userLock returns the stripe for login. Two logins may share a stripe and
// then wait on each other briefly; the Postgres advisory lock serialises
// across replicas anyway.
func (h *BudgetRaiseHandlers) userLock(login string) *sync.Mutex {
	f := fnv.New32a()
	f.Write([]byte(login))
	return &h.userLocks[f.Sum32()%uint32(len(h.userLocks))]
}

func (h *BudgetRaiseHandlers) reconcileUser(ctx context.Context, pool *pgxpool.Pool, login string) (int, error) {
	mu := h.userLock(login)
	mu.Lock()
	defer mu.Unlock()

	var fp int64
	if err := pool.QueryRow(ctx, raiseFingerprintSQL, login).Scan(&fp); err != nil {
		return 0, err
	}
	list, _, err := h.writer.listUser(ctx, login)
	if err != nil {
		return 0, err // No list to reconcile against; retry next pass.
	}
	settled := 0
	err = lockedTx(ctx, pool, login, func(tx pgx.Tx) (bool, error) {
		var now int64
		if err := tx.QueryRow(ctx, raiseFingerprintSQL, login).Scan(&now); err != nil || now != fp {
			return false, err // changed since the list: next pass
		}
		if h.midReconcile != nil {
			h.midReconcile()
		}
		pend, err := tx.Query(ctx, "SELECT id::text, COALESCE(budget_set_usd, 0), month FROM budget_raises WHERE github_login = $1 AND status = 'pending' AND created_at < now() - $2::interval",
			login, budgetPendingStale.String())
		if err != nil {
			return false, err
		}
		var stale []staleRow
		for pend.Next() {
			var p staleRow
			var m time.Time
			if err := pend.Scan(&p.id, &p.amount, &m); err != nil {
				pend.Close()
				return false, err
			}
			p.month = time.Date(m.Year(), m.Month(), 1, 0, 0, 0, 0, h.loc)
			stale = append(stale, p)
		}
		pend.Close()
		if err := pend.Err(); err != nil || len(stale) == 0 {
			return false, err
		}
		own, err := h.readOwnership(ctx, tx.Query, login, list)
		if err != nil {
			return false, err
		}
		n, err := h.settleStale(ctx, tx, login, stale, &own)
		settled += n
		return n > 0, err
	})
	if err != nil {
		return 0, err
	}
	return settled, nil
}

// RunReconciler runs reconcileStuck and runRetention every interval until ctx ends.
func (h *BudgetRaiseHandlers) RunReconciler(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := h.reconcileStuck(ctx); err != nil {
				slog.Warn("Budget reconcile pass failed", "error", err)
			} else if n > 0 {
				slog.Info("Budget reconcile settled raises", "count", n)
			}
			if err := h.runRetention(ctx); err != nil {
				slog.Warn("Budget retention pass failed", "error", err)
			}
		}
	}
}
