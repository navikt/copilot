package budget

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// Admin views of raises (PRD #3254, phase 1). Mounted under /api/v1/admin/
// behind auth.RequireAdmin; Postgres only, never BigQuery. Responses carry
// GitHub logins, so every one is no-store. No per-person consumption here.

const budgetAdminPageSize = 100

var (
	budgetStatuses    = []string{"pending", "applied", "failed", "expired", "dry_run"}
	adminMonthPattern = regexp.MustCompile(`^20[0-9]{2}-(0[1-9]|1[0-2])$`)
	adminTeamPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
	uuidPattern       = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// AdminRoute is one admin-only budget route. Path is a ServeMux pattern
// without the method; every route is GET.
type AdminRoute struct {
	Path    string
	Handler http.HandlerFunc
}

// AdminRoutes lists the admin budget routes for router.API to mount on its
// adminMux, which applies auth.RequireAdmin. perUser must enforce resolved
// identity: the free-text read needs the admin's GitHub login for its audit row.
func AdminRoutes(raise *BudgetRaiseHandlers, perUser func(http.HandlerFunc) http.HandlerFunc) []AdminRoute {
	return []AdminRoute{
		{"/api/v1/admin/budget/raises", raise.adminWrap((*BudgetRaiseHandlers).handleAdminRaises)},
		{"/api/v1/admin/budget/raises/{id}/free-text", perUser(raise.wrap((*BudgetRaiseHandlers).handleAdminFreeText))},
		{"/api/v1/admin/budget/users", raise.adminWrap((*BudgetRaiseHandlers).handleAdminUsers)},
	}
}

// adminWrap is wrap without the caller login: the list routes only need
// RequireAdmin, which the mux applies.
func (h *BudgetRaiseHandlers) adminWrap(next func(*BudgetRaiseHandlers, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h == nil {
			respondError(w, "budget_writes_unavailable", "Budget raises are not configured", http.StatusServiceUnavailable)
			return
		}
		next(h, w, r)
	}
}

// adminMonth reads ?month=YYYY-MM, default the current budget month.
func (h *BudgetRaiseHandlers) adminMonth(r *http.Request) (string, bool) {
	m := r.URL.Query().Get("month")
	if m == "" {
		return h.now().In(h.loc).Format("2006-01") + "-01", true
	}
	return m + "-01", adminMonthPattern.MatchString(m)
}

func badFilter(w http.ResponseWriter) {
	respondError(w, "invalid_request", "Invalid filter", http.StatusBadRequest)
}

type adminRaiseView struct {
	ID            string    `json:"id"`
	CreatedAt     time.Time `json:"createdAt"`
	GitHubLogin   string    `json:"githubLogin"`
	DisplayName   *string   `json:"displayName"`
	AmountUSD     int       `json:"amountUsd"`
	BudgetSetUSD  *int      `json:"budgetSetUsd"`
	Category      string    `json:"category"`
	TeamID        string    `json:"teamId"`
	ExpectedValue string    `json:"expectedValue"`
	Status        string    `json:"status"`
	AdminOverride bool      `json:"adminOverride"`
	HasFreeText   bool      `json:"hasFreeText"`
	// Flag: "failed", "stuck" (pending past budgetPendingAlertAge, as the
	// alert), "reconciling" (pending past budgetPendingStale) or "".
	Flag string `json:"flag"`
}

// handleAdminRaises: GET /api/v1/admin/budget/raises?month=&login=&status=&category=&team=&page=
// Failed and stuck raises come first, then newest first.
func (h *BudgetRaiseHandlers) handleAdminRaises(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	month, ok := h.adminMonth(r)
	login, status, category, team := q.Get("login"), q.Get("status"), q.Get("category"), q.Get("team")
	page := 1
	if p := q.Get("page"); p != "" {
		n, err := strconv.Atoi(p)
		ok = ok && err == nil && n >= 1 && n <= 1000
		page = n
	}
	if !ok || (login != "" && !githubLoginPattern.MatchString(login)) ||
		(status != "" && !slices.Contains(budgetStatuses, status)) ||
		(category != "" && !slices.Contains(budgetCategories, category)) ||
		(team != "" && !adminTeamPattern.MatchString(team)) {
		badFilter(w)
		return
	}
	pool, err := h.store.get(r.Context())
	if err != nil {
		dbUnavailable(w, err)
		return
	}
	stale, alert := budgetPendingStale.String(), budgetPendingAlertAge.String()

	// Key figures cover the whole month, not the filters.
	summary := struct {
		ByStatus      map[string]int `json:"byStatus"`
		AppliedUsers  int            `json:"appliedUsers"`
		AppliedSumUSD int            `json:"appliedSumUsd"`
	}{ByStatus: map[string]int{}}
	for _, s := range budgetStatuses {
		summary.ByStatus[s] = 0
	}
	rows, err := pool.Query(r.Context(), "SELECT status, count(*) FROM budget_raises WHERE month = $1::date GROUP BY status", month)
	if err != nil {
		dbUnavailable(w, err)
		return
	}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			rows.Close()
			dbUnavailable(w, err)
			return
		}
		summary.ByStatus[s] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		dbUnavailable(w, err)
		return
	}
	if err := pool.QueryRow(r.Context(), "SELECT count(DISTINCT github_login), COALESCE(sum(amount_usd), 0) FROM budget_raises WHERE month = $1::date AND status IN ('applied', 'expired')", month).
		Scan(&summary.AppliedUsers, &summary.AppliedSumUSD); err != nil {
		dbUnavailable(w, err)
		return
	}

	const filter = ` FROM budget_raises WHERE month = $1::date
		AND ($2 = '' OR github_login = lower($2)) AND ($3 = '' OR status = $3)
		AND ($4 = '' OR category = $4) AND ($5 = '' OR team_id = $5)`
	args := []any{month, login, status, category, team}
	var total int
	if err := pool.QueryRow(r.Context(), "SELECT count(*)"+filter, args...).Scan(&total); err != nil {
		dbUnavailable(w, err)
		return
	}
	rows, err = pool.Query(r.Context(), `SELECT id::text, created_at, github_login, display_name, amount_usd, budget_set_usd, category, team_id, expected_value, status, admin_override,
		COALESCE(free_text, '') <> '',
		CASE WHEN status = 'failed' THEN 'failed'
		     WHEN status = 'pending' AND created_at < now() - $8::interval THEN 'stuck'
		     WHEN status = 'pending' AND created_at < now() - $9::interval THEN 'reconciling'
		     ELSE '' END AS flag`+filter+`
		ORDER BY (status = 'failed' OR (status = 'pending' AND created_at < now() - $8::interval)) DESC, created_at DESC, id
		LIMIT $6 OFFSET $7`, append(args, budgetAdminPageSize, (page-1)*budgetAdminPageSize, alert, stale)...)
	if err != nil {
		dbUnavailable(w, err)
		return
	}
	defer rows.Close()
	out := []adminRaiseView{}
	for rows.Next() {
		var v adminRaiseView
		if err := rows.Scan(&v.ID, &v.CreatedAt, &v.GitHubLogin, &v.DisplayName, &v.AmountUSD, &v.BudgetSetUSD, &v.Category, &v.TeamID, &v.ExpectedValue, &v.Status, &v.AdminOverride, &v.HasFreeText, &v.Flag); err != nil {
			dbUnavailable(w, err)
			return
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		dbUnavailable(w, err)
		return
	}
	noCacheControl(w)
	respondJSON(w, map[string]any{
		"month": month[:7], "summary": summary, "raises": out,
		"page": page, "pageSize": budgetAdminPageSize, "total": total,
	}, http.StatusOK)
}

// handleAdminFreeText: GET /api/v1/admin/budget/raises/{id}/free-text.
// The audit row (actor = the admin's GitHub login, never the text) commits
// before the text is sent; if it cannot be written, the answer is 503 without text.
func (h *BudgetRaiseHandlers) handleAdminFreeText(w http.ResponseWriter, r *http.Request, actor string) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		respondError(w, "not_found", "Raise not found", http.StatusNotFound)
		return
	}
	pool, err := h.store.get(r.Context())
	if err != nil {
		dbUnavailable(w, err)
		return
	}
	var text *string
	var subjectLogin string
	found := false
	err = pgx.BeginFunc(r.Context(), pool, func(tx pgx.Tx) error {
		// FOR SHARE: retention cannot delete the row between the read and the audit insert.
		if err := tx.QueryRow(r.Context(), "SELECT free_text, github_login FROM budget_raises WHERE id = $1 FOR SHARE", id).Scan(&text, &subjectLogin); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		found = true
		_, err := tx.Exec(r.Context(), `INSERT INTO budget_audit (raise_id, actor, action, dry_run, subject_login)
			VALUES ($1, $2, 'free_text_read', false, $3)`, id, actor, subjectLogin)
		return err
	})
	if err != nil {
		dbUnavailable(w, err)
		return
	}
	if !found {
		respondError(w, "not_found", "Raise not found", http.StatusNotFound)
		return
	}
	noCacheControl(w)
	respondJSON(w, map[string]any{"id": id, "freeText": text}, http.StatusOK)
}

type adminUserView struct {
	GitHubLogin   string `json:"githubLogin"`
	BudgetUSD     int    `json:"budgetUsd"`
	Raises        int    `json:"raises"`
	RaisesLeft    int    `json:"raisesLeft"`
	AdminOverride bool   `json:"adminOverride"`
}

// handleAdminUsers: GET /api/v1/admin/budget/users?month=. People with a
// raise in the month. Count attempts separately from recorded increases.
func (h *BudgetRaiseHandlers) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	month, ok := h.adminMonth(r)
	if !ok {
		badFilter(w)
		return
	}
	pool, err := h.store.get(r.Context())
	if err != nil {
		dbUnavailable(w, err)
		return
	}
	rows, err := pool.Query(r.Context(), `SELECT github_login,
		count(*) FILTER (WHERE status IN ('pending', 'applied', 'failed')),
		COALESCE(sum(amount_usd) FILTER (WHERE status = 'applied'), 0),
		bool_or(admin_override AND status IN ('pending', 'applied', 'failed'))
		FROM budget_raises WHERE month = $1::date AND status <> 'dry_run'
		GROUP BY github_login ORDER BY github_login`, month)
	if err != nil {
		dbUnavailable(w, err)
		return
	}
	defer rows.Close()
	out := []adminUserView{}
	for rows.Next() {
		var v adminUserView
		var addedUSD int
		if err := rows.Scan(&v.GitHubLogin, &v.Raises, &addedUSD, &v.AdminOverride); err != nil {
			dbUnavailable(w, err)
			return
		}
		v.BudgetUSD = h.defaultUSD + addedUSD
		v.RaisesLeft = h.policy.remainingRaises(v.BudgetUSD)
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		dbUnavailable(w, err)
		return
	}
	noCacheControl(w)
	respondJSON(w, map[string]any{"month": month[:7], "users": out}, http.StatusOK)
}
