package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/admin"
	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/budget"
	"github.com/navikt/copilot/apps/copilot-api/internal/cache"
	"github.com/navikt/copilot/apps/copilot-api/internal/config"
	"github.com/navikt/copilot/apps/copilot-api/internal/feedback"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

// TestAdminRoutesGuarded walks every registered admin route.
// A new admin route that skips requireAdmin fails here.
func TestAdminRoutesGuarded(t *testing.T) {
	const group = "11111111-2222-3333-4444-555555555555"
	// nil BigQuery handlers and nil raise handlers: an admin who gets
	// through sees a 503 stub.
	router := API(&config.Config{}, nil, nil, nil, nil, auth.NewIdentityResolverChain(loginResolver{}), nil, nil)
	cases := []struct {
		name string
		env  string
		user *auth.User
		want int
	}{
		{"admin", group, &auth.User{Groups: []string{group}}, http.StatusServiceUnavailable},
		{"non-admin", group, &auth.User{Groups: []string{"other"}}, http.StatusNotFound},
		{"group unset", "", &auth.User{Groups: []string{group}}, http.StatusNotFound},
	}
	var paths []string
	for _, r := range adminRoutes() {
		if !strings.HasPrefix(r.path, "/api/v1/admin/") {
			t.Errorf("%s is not under /api/v1/admin/", r.path)
		}
		paths = append(paths, r.path)
	}
	budgetPaths := map[string]bool{}
	for _, r := range budget.AdminRoutes(nil, noWrap) {
		if !strings.HasPrefix(r.Path, "/api/v1/admin/") {
			t.Errorf("%s is not under /api/v1/admin/", r.Path)
		}
		p := strings.ReplaceAll(r.Path, "{id}", "00000000-0000-0000-0000-000000000000")
		budgetPaths[p] = true
		paths = append(paths, p)
	}
	if len(budgetPaths) != 3 {
		t.Fatalf("budget admin routes: %v", budgetPaths)
	}
	for _, r := range feedback.AdminRoutes(nil) {
		if !strings.HasPrefix(r.Path, "/api/v1/admin/") {
			t.Errorf("%s is not under /api/v1/admin/", r.Path)
		}
		budgetPaths[r.Path] = true
		paths = append(paths, r.Path)
	}
	for _, tc := range cases {
		for _, p := range paths {
			t.Run(tc.name+" "+p, func(t *testing.T) {
				t.Setenv(auth.AdminGroupEnv, tc.env)
				req := httptest.NewRequest(http.MethodGet, p, nil)
				req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, tc.user))
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != tc.want {
					t.Fatalf("got %d, want %d", rec.Code, tc.want)
				}
				// Budget routes are Postgres only: their 503 is not the BigQuery stub.
				if budgetPaths[p] && strings.Contains(rec.Body.String(), "BigQuery") {
					t.Fatalf("budget admin route depends on BigQuery: %s", rec.Body.String())
				}
			})
		}
	}
}

func TestInactiveSeatsReport(t *testing.T) {
	const group = "11111111-2222-3333-4444-555555555555"
	t.Setenv(auth.AdminGroupEnv, group)
	reportCache := cache.New(time.Hour)
	t.Cleanup(reportCache.Stop)
	var calls int
	var activity bqstore.SeatActivity
	h := admin.New(admin.Deps{SeatReport: &admin.SeatReport{
		ListSeats: func(context.Context) ([]github.SeatListing, error) {
			calls++
			if calls == 1 {
				return nil, errors.New("private-upstream-detail")
			}
			seat := github.SeatListing{CreatedAt: time.Unix(1, 0)}
			seat.Assignee.ID = 123456789
			seat.Assignee.Login = "private-log-in"
			return []github.SeatListing{seat}, nil
		},
		GetActivity: func(context.Context) (*bqstore.SeatActivity, error) { return &activity, nil },
		Cache:       reportCache,
	}})
	router := API(&config.Config{}, nil, h, nil, nil, nil, nil, nil)
	request := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/seats/inactive", nil)
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Groups: []string{group}}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := request(); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "private-upstream-detail") {
		t.Fatalf("expected a generic upstream error, got %d %s", rec.Code, rec.Body)
	}
	today := time.Now().UTC()
	activityDays := func(first, last int) []string {
		var days []string
		for age := first; age >= last; age-- {
			days = append(days, today.AddDate(0, 0, -age).Format(time.DateOnly))
		}
		return days
	}
	for _, tc := range []struct {
		name string
		days []string
	}{
		{"no days", nil},
		{"latest day is too old", activityDays(60, 4)},
		{"too few distinct days", append(activityDays(57, 2), activityDays(2, 2)...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			activity.Days = tc.days
			rec := request()
			if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Content-Type") != "application/problem+json" ||
				!strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
				t.Fatalf("expected an uncached 503 problem, got %d %v", rec.Code, rec.Header())
			}
			var detail problem.Detail
			if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
				t.Fatal(err)
			}
			if detail.Status != http.StatusServiceUnavailable || detail.Detail == "" {
				t.Fatalf("unexpected problem: %+v", detail)
			}
		})
	}
	activity.Days = activityDays(59, 3)
	rec := request()
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected an uncached HTTP response, got %d %v", rec.Code, rec.Header())
	}
	var report struct {
		Org                string
		GeneratedAt        time.Time
		ActivityWindowDays int
		Coverage           struct {
			Covered []string
			Note    string `json:"not_covered_note"`
		}
		NeverUsedNote string `json:"never_used_note"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Org != "navikt" || report.ActivityWindowDays != 60 || report.GeneratedAt.IsZero() ||
		len(report.Coverage.Covered) != 1 || report.Coverage.Covered[0] != "navikt" ||
		report.Coverage.Note != "Seter i andre organisasjoner i enterprise er ikke med" ||
		!strings.Contains(report.NeverUsedNote, "Copilot-data eller hos GitHub") {
		t.Fatalf("unexpected metadata: %+v", report)
	}
	body := rec.Body.String()
	if strings.Contains(body, "private-log-in") || strings.Contains(body, "123456789") {
		t.Fatalf("report exposed assignee data: %s", body)
	}
	if cached := request(); cached.Code != http.StatusOK || cached.Body.String() != body || calls != 5 {
		t.Fatalf("expected cached aggregate, got status %d after %d upstream calls", cached.Code, calls)
	}
}

func TestAdminBudgetPressure(t *testing.T) {
	const group = "11111111-2222-3333-4444-555555555555"
	t.Setenv(auth.AdminGroupEnv, group)
	for _, tc := range []struct {
		name string
		data bqstore.BudgetPressure
		want string
	}{
		{"small bands", bqstore.BudgetPressure{AsOf: "2026-12-03", Total: 5, Near: 4, Estimated: true},
			`{"asOf":"2026-12-03","total":null,"near":null,"atOrOver":0,"estimated":true}`},
		{"small at or over band", bqstore.BudgetPressure{AsOf: "2026-12-03", Total: 6, Near: 5, AtOrOver: 1},
			`{"asOf":"2026-12-03","total":null,"near":5,"atOrOver":null,"estimated":false}`},
		{"small near band", bqstore.BudgetPressure{AsOf: "2026-12-03", Total: 6, Near: 1, AtOrOver: 5},
			`{"asOf":"2026-12-03","total":null,"near":null,"atOrOver":5,"estimated":false}`},
		{"both bands visible", bqstore.BudgetPressure{AsOf: "2026-12-03", Total: 10, Near: 5, AtOrOver: 5},
			`{"asOf":"2026-12-03","total":10,"near":5,"atOrOver":5,"estimated":false}`},
		{"small total", bqstore.BudgetPressure{AsOf: "2026-12-03", Total: 1, AtOrOver: 1},
			`{"asOf":"2026-12-03","total":null,"near":0,"atOrOver":null,"estimated":false}`},
		{"no data", bqstore.BudgetPressure{},
			`{"asOf":null,"total":0,"near":0,"atOrOver":0,"estimated":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bq := &adminQuerier{pressure: tc.data}
			h := admin.New(admin.Deps{BQ: bq})
			router := API(&config.Config{}, nil, h, nil, nil, nil, nil, nil)
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/billing/budget-pressure?month=2026-12", nil)
			req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Groups: []string{group}}))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			body := strings.TrimSpace(rec.Body.String())
			if rec.Code != http.StatusOK || body != tc.want {
				t.Fatalf("got %d %s, want 200 %s", rec.Code, body, tc.want)
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("budget pressure response must be no-store")
			}
			if bq.pressureMonth != "2026-12" {
				t.Fatalf("got query month %q, want 2026-12", bq.pressureMonth)
			}
		})
	}
}

// loginResolver resolves every authenticated user to one login.
type loginResolver struct{}

func (loginResolver) CanResolve(u *auth.User, _ *http.Request) bool { return u != nil }
func (loginResolver) Resolve(context.Context, *auth.User, *http.Request) (*auth.ResolvedIdentity, error) {
	return &auth.ResolvedIdentity{GitHubUsername: "admin", Source: "test"}, nil
}

// TestAdminRoutesIgnoreOnBehalfOf: X-On-Behalf-Of never grants admin access.
// RequireAdmin reads the token's groups, not the resolved identity, and no
// admin route may be an on-behalf-of route.
func TestAdminRoutesIgnoreOnBehalfOf(t *testing.T) {
	const group = "11111111-2222-3333-4444-555555555555"
	t.Setenv(auth.AdminGroupEnv, group)
	obo := auth.NewOnBehalfOfIdentityResolver(map[string]bool{"cli": true})
	router := API(&config.Config{}, nil, nil, nil, nil, auth.NewIdentityResolverChain(obo), nil, nil)
	var paths []string
	for _, r := range adminRoutes() {
		paths = append(paths, r.path)
	}
	for _, r := range budget.AdminRoutes(nil, noWrap) {
		paths = append(paths, strings.ReplaceAll(r.Path, "{id}", "00000000-0000-0000-0000-000000000000"))
	}
	for _, r := range feedback.AdminRoutes(nil) {
		paths = append(paths, r.Path)
	}
	for _, p := range auth.OnBehalfOfRoutePatterns() {
		if strings.Contains(p, "/api/v1/admin/") {
			t.Errorf("admin route in onBehalfOfRoutes: %s", p)
		}
	}
	for _, p := range paths {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("X-On-Behalf-Of", "some-admin")
		// An app token from the trusted intermediary: no groups, no NAVident.
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{AZP: "cli", Roles: []string{"access_as_application"}}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 404", p, rec.Code)
		}
	}
}

func TestRequireAdmin(t *testing.T) {
	const group = "11111111-2222-3333-4444-555555555555"
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	cases := []struct {
		name string
		env  string
		user *auth.User
		want int
	}{
		{"admin", group, &auth.User{Groups: []string{"other", group}}, http.StatusOK},
		{"non-admin", group, &auth.User{Groups: []string{"other"}}, http.StatusNotFound},
		{"no groups", group, &auth.User{}, http.StatusNotFound},
		{"no user", group, nil, http.StatusNotFound},
		{"group unset", "", &auth.User{Groups: []string{""}}, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(auth.AdminGroupEnv, tc.env)
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/x", nil)
			if tc.user != nil {
				req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, tc.user))
			}
			rec := httptest.NewRecorder()
			auth.RequireAdmin(ok).ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

func TestOldAdminPathsGone(t *testing.T) {
	const group = "11111111-2222-3333-4444-555555555555"
	t.Setenv(auth.AdminGroupEnv, group)
	router := API(&config.Config{}, nil, nil, nil, nil, nil, nil, nil)
	for _, p := range []string{
		"/api/v1/copilot/billing/admin-monthly",
		"/api/v1/copilot/billing/admin-active-users",
		"/api/v1/copilot/billing/admin-high-consumers",
		"/api/v1/copilot/billing/admin-budget-days",
		"/api/v1/copilot/billing/anomalies",
		"/api/v1/copilot/admin/cost-forecast",
	} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Groups: []string{group}}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 404", p, rec.Code)
		}
	}
}

// adminQuerier answers the queries behind the admin routes these router
// tests call; any other query panics on the nil embedded interface.
type adminQuerier struct {
	bqstore.BigQueryQuerier
	anomalies     []bqstore.Anomaly
	pressure      bqstore.BudgetPressure
	pressureMonth string
	monthlyCutoff time.Time
}

func (m *adminQuerier) GetBudgetPressure(_ context.Context, month string) (bqstore.BudgetPressure, error) {
	m.pressureMonth = month
	return m.pressure, nil
}

func (m *adminQuerier) GetAdminMonthlyOverview(_ context.Context, year int, now time.Time) (*bqstore.AdminMonthlyOverview, error) {
	m.monthlyCutoff = now
	return &bqstore.AdminMonthlyOverview{Year: year}, nil
}

func (m *adminQuerier) GetCostAnomalies(_ context.Context) ([]bqstore.Anomaly, error) {
	return m.anomalies, nil
}

func (m *adminQuerier) GetActiveUsersMonthly(_ context.Context) ([]bqstore.ActiveUsersMonth, error) {
	return []bqstore.ActiveUsersMonth{{Month: "2026-09", ActiveUsers: 719}}, nil
}

func (m *adminQuerier) GetBudgetDays(_ context.Context) ([]bqstore.BudgetDay, error) {
	return []bqstore.BudgetDay{}, nil
}

func (m *adminQuerier) GetHighConsumers(_ context.Context) ([]bqstore.HighConsumerMonth, error) {
	return []bqstore.HighConsumerMonth{}, nil
}

// noWrap stands in for perUser where only the route paths are read.
func noWrap(h http.HandlerFunc) http.HandlerFunc { return h }
