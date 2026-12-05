package budget

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
)

// TestBudgetHandlersHandleGetBudget verifies HandleGetBudget relies on
// IdentityMiddleware having already resolved the caller's GitHub username
// (Phase 3 of the auth architecture migration — see identity_middleware.go),
// rather than doing its own SAML lookup.
func TestBudgetHandlersHandleGetBudget(t *testing.T) {
	t.Run("missing resolved identity is rejected", func(t *testing.T) {
		h := NewBudgetHandlers(nil, nil)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/budget", nil)
		rec := httptest.NewRecorder()

		h.HandleGetBudget(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("status: got %d, want %d", rec.Code, http.StatusUnauthorized)
		}
	})

	t.Run("resolved identity is used to fetch the user's budget", func(t *testing.T) {
		budgetClient := NewBudgetClient(staticToken("fake-token"), "nav")
		h := NewBudgetHandlers(budgetClient, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/budget", nil)
		ctx := context.WithValue(req.Context(), auth.ResolvedIdentityContextKey, &auth.ResolvedIdentity{GitHubUsername: "hans", Source: "test"})
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()

		// No real GitHub API available in this unit test, so we just assert
		// that HandleGetBudget got past the identity check (it will fail
		// later trying to reach the real budget API — any status other than
		// 401 confirms requireOwnership/GetResolvedIdentity was satisfied).
		h.HandleGetBudget(rec, req)

		if rec.Code == http.StatusUnauthorized {
			t.Errorf("expected identity check to pass with a resolved identity in context, got 401")
		}
	})
}

func TestBudgetSummaryRejectsWrongLogin(t *testing.T) {
	for _, tt := range []struct{ name, billing string }{
		{"response", `{"user":"kari","effective_budget":{"budget_amount":300,"consumed_amount":50}}`},
		{"effective budget", `{"user":"ola","effective_budget":{"user":"kari","budget_amount":300,"consumed_amount":50}}`},
		{"budget entry", `{"user":"ola","effective_budget":{"budget_amount":300,"consumed_amount":50},"budgets":[{"user":"kari"}]}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := NewBudgetClient(staticToken("test-token"), "nav")
			client.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tt.billing))}, nil
			})}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/budget", nil)
			req = req.WithContext(context.WithValue(req.Context(), auth.ResolvedIdentityContextKey, &auth.ResolvedIdentity{GitHubUsername: "ola"}))
			rec := httptest.NewRecorder()
			NewBudgetHandlers(client, nil).HandleGetBudget(rec, req)
			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `/errors/budget_error"`) {
				t.Fatalf("expected budget_error, got %d %s", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), `"budgetAmount"`) || strings.Contains(rec.Body.String(), `"consumedAmount"`) {
				t.Fatalf("error response exposed budget amounts: %s", rec.Body)
			}
		})
	}
}

func TestBudgetSummaryUnknownAndZeroAmounts(t *testing.T) {
	for _, tt := range []struct{ name, billing, budgetKnown, consumedKnown string }{
		{"missing", `{}`, `false`, `false`},
		{"null", `{"budget_amount":null,"consumed_amount":null}`, `false`, `false`},
		{"zero", `{"budget_amount":0,"consumed_amount":0}`, `true`, `true`},
		{"only budget known", `{"budget_amount":0,"consumed_amount":null}`, `true`, `false`},
		{"only consumption known", `{"consumed_amount":0}`, `false`, `true`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := NewBudgetClient(staticToken("test-token"), "nav")
			client.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				body := `{"user":"OLA","effective_budget":` + tt.billing + `}`
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/budget", nil)
			req = req.WithContext(context.WithValue(req.Context(), auth.ResolvedIdentityContextKey, &auth.ResolvedIdentity{GitHubUsername: "ola"}))
			rec := httptest.NewRecorder()
			NewBudgetHandlers(client, nil).HandleGetBudget(rec, req)
			var out map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
				t.Fatalf("budget response: %d %s (%v)", rec.Code, rec.Body, err)
			}
			for key, want := range map[string]string{
				"budgetAmount": "0", "consumedAmount": "0", "defaultBudget": "0",
				"budgetKnown": tt.budgetKnown, "consumedKnown": tt.consumedKnown,
			} {
				if got := string(out[key]); got != want {
					t.Errorf("%s = %q, want %s", key, got, want)
				}
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestFetchAllBudgetPagesExceedsMaxPages(t *testing.T) {
	var pages int
	client := NewBudgetClient(staticToken("fake-token"), "nav")
	client.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			pages++
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			_, _ = rec.WriteString(`{"budgets":[{"id":"b1","budget_product_sku":"ai_credits","budget_amount":100}],"has_next_page":true}`)
			return rec.Result(), nil
		}),
	}

	entries, err := client.getEnterpriseBudgets(context.Background())
	if err == nil {
		t.Fatalf("expected error when HasNextPage remains true at maxPages, got %d entries", len(entries))
	}
	if pages != maxPages {
		t.Errorf("pages fetched = %d, want %d", pages, maxPages)
	}
	if !client.cachedAt.IsZero() {
		t.Error("truncated budget list must not be cached")
	}
}
