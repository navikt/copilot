package router_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/router"
	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/budget"
	"github.com/navikt/copilot/apps/copilot-api/internal/config"
)

type stubTeams struct{}

func (stubTeams) GetGitHubTeams(context.Context) ([]bqstore.GitHubTeam, error) {
	return []bqstore.GitHubTeam{{Slug: "team-b", Name: "Team B"}}, nil
}

func (stubTeams) GetRosterTeams(context.Context, string) ([]string, error) {
	return []string{"team-b"}, nil
}

type stubEmailResolver struct{}

func (stubEmailResolver) CanResolve(u *auth.User, _ *http.Request) bool { return u != nil }
func (stubEmailResolver) Resolve(_ context.Context, u *auth.User, _ *http.Request) (*auth.ResolvedIdentity, error) {
	return &auth.ResolvedIdentity{GitHubUsername: strings.TrimSuffix(u.Email, "@nav.no"), Source: "test"}, nil
}

func TestProfileAndBudgetAliasRoutesReachHandlers(t *testing.T) {
	cfg := &config.Config{BudgetTimeZone: "Europe/Oslo", BudgetDefaultUSD: 150}
	raise, err := budget.NewBudgetRaiseHandlersFromConfig(cfg, nil, stubTeams{})
	if err != nil {
		t.Fatal(err)
	}
	chain := auth.NewIdentityResolverChain(stubEmailResolver{})
	h := router.API(cfg, nil, nil, nil, nil, chain, raise, nil)

	do := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Email: "ola@nav.no"}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Options endpoints return 200 without Postgres; both expose roles and teams.
	for _, path := range []string{"/api/v1/copilot/profile/options", "/api/v1/copilot/budget/options"} {
		code, out := do(http.MethodGet, path, "")
		if code != http.StatusOK {
			t.Fatalf("GET %s: got %d, want 200 (%v)", path, code, out)
		}
		if out["roles"] == nil || out["teams"] == nil {
			t.Errorf("GET %s: missing roles or teams: %v", path, out)
		}
	}

	// GET profile routes reach HandleGet (503 budget_writes_unavailable without DB, not 404).
	for _, path := range []string{"/api/v1/copilot/profile", "/api/v1/copilot/budget/profile"} {
		code, out := do(http.MethodGet, path, "")
		if code != http.StatusServiceUnavailable || !strings.HasSuffix(out["type"].(string), "budget_writes_unavailable") {
			t.Errorf("GET %s: got %d %v, want 503 budget_writes_unavailable", path, code, out)
		}
	}

	// PUT profile routes reach HandlePut (400 invalid_request on malformed JSON before touching DB).
	for _, path := range []string{"/api/v1/copilot/profile", "/api/v1/copilot/budget/profile"} {
		code, out := do(http.MethodPut, path, "{bad")
		if code != http.StatusBadRequest || !strings.HasSuffix(out["type"].(string), "invalid_request") {
			t.Errorf("PUT %s: got %d %v, want 400 invalid_request", path, code, out)
		}
	}

	// Unauthenticated requests are rejected by perUser identity middleware on both paths.
	for _, path := range []string{"/api/v1/copilot/profile", "/api/v1/copilot/profile/options", "/api/v1/copilot/budget/profile", "/api/v1/copilot/budget/options"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without user: got %d, want 401", path, rec.Code)
		}
	}
}

func TestProfileRoutesNilRaiseReturns503(t *testing.T) {
	cfg := &config.Config{BudgetTimeZone: "Europe/Oslo", BudgetDefaultUSD: 150}
	chain := auth.NewIdentityResolverChain(stubEmailResolver{})
	h := router.API(cfg, nil, nil, nil, nil, chain, nil, nil)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/copilot/profile"},
		{http.MethodPut, "/api/v1/copilot/profile"},
		{http.MethodGet, "/api/v1/copilot/profile/options"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Email: "ola@nav.no"}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		typ, _ := out["type"].(string)
		if rec.Code != http.StatusServiceUnavailable || !strings.HasSuffix(typ, "budget_writes_unavailable") {
			t.Errorf("%s %s with nil raise: got %d %v, want 503 budget_writes_unavailable", tc.method, tc.path, rec.Code, out)
		}
	}
}
