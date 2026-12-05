package budget

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/config"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

// budgetWriter writes individual user budgets on the enterprise budgets
// endpoint. It never decides which budget to touch: the raise flow only hands
// it IDs read back from budget_github (PRD chapter 7).
type budgetWriter struct {
	httpClient *http.Client
	baseURL    string
	enterprise string
	token      func(context.Context) (string, error)
	budgetType string // BUDGET_GITHUB_BUDGET_TYPE; P1 verifies the write
	// owns reports whether an ID is in budget_github. PATCH refuses any ID it
	// does not confirm (PRD chapter 7), whoever the caller is. nil refuses all.
	owns func(ctx context.Context, id string) (bool, error)
}

// ghBudget is one entry in the enterprise budgets list. Only the list and
// create responses carry expires_at.
type ghBudget struct {
	ID          string          `json:"id"`
	BudgetScope string          `json:"budget_scope"`
	BudgetType  string          `json:"budget_type,omitempty"`
	SKU         string          `json:"budget_product_sku,omitempty"`
	Amount      float64         `json:"budget_amount"`
	ExpiresAt   string          `json:"expires_at,omitempty"`
	User        string          `json:"user,omitempty"`
	Consumed    json.RawMessage `json:"consumed_amount,omitempty"`
	amountJSON  json.RawMessage
}

func (b *ghBudget) UnmarshalJSON(data []byte) error {
	type Budget ghBudget
	fields := struct {
		*Budget
		Amount json.RawMessage `json:"budget_amount"`
	}{Budget: (*Budget)(b)}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	b.amountJSON = fields.Amount
	if len(fields.Amount) == 0 {
		return nil
	}
	return json.Unmarshal(fields.Amount, &b.Amount)
}

type ghUserBudgets struct {
	Budgets     []ghBudget         `json:"budgets"`
	Effective   *ghEffectiveBudget `json:"effective_budget"`
	HasNextPage *bool              `json:"has_next_page"`
	User        string             `json:"user"`
}

type ghEffectiveBudget struct {
	ID             string          `json:"id"`
	BudgetAmount   json.RawMessage `json:"budget_amount"`
	ConsumedAmount json.RawMessage `json:"consumed_amount"`
	ExpiresAt      string          `json:"expires_at"`
	User           string          `json:"user"`
}

func billingCents(amount json.RawMessage, roundUp bool) (int64, bool) {
	decimal := string(amount)
	if len(decimal) >= 2 && decimal[0] == '"' && decimal[len(decimal)-1] == '"' {
		decimal = decimal[1 : len(decimal)-1]
	}
	dollars, fraction, _ := strings.Cut(decimal, ".")
	if dollars == "" || strings.Trim(dollars, "0123456789") != "" ||
		strings.Trim(fraction, "0123456789") != "" {
		return 0, false
	}
	var roundBy int64
	if len(fraction) > 2 {
		if !roundUp {
			return 0, false
		}
		if strings.Trim(fraction[2:], "0") != "" {
			roundBy = 1
		}
		fraction = fraction[:2]
	}
	cents, err := strconv.ParseInt(dollars+fraction+strings.Repeat("0", 2-len(fraction)), 10, 64)
	if err != nil || cents > math.MaxInt64-roundBy {
		return 0, false
	}
	return cents + roundBy, true
}

func validEffectiveExpiry(expiry string, month time.Time) bool {
	if expiry == "" {
		return true
	}
	end, err := time.ParseInLocation(time.DateOnly, expiry, month.Location())
	if err != nil {
		end, err = time.Parse(time.RFC3339, expiry)
	}
	return err == nil && !end.Before(month)
}

func (list *ghUserBudgets) verifiedAmounts(month time.Time, ownID, budgetType string) (int, int64, bool) {
	if list == nil || list.Effective == nil || !validEffectiveExpiry(list.Effective.ExpiresAt, month) {
		return 0, 0, false
	}
	budget, budgetOK := billingCents(list.Effective.BudgetAmount, false)
	consumed, consumedOK := billingCents(list.Effective.ConsumedAmount, true)
	// The GitHub write and our stored absolute target are whole dollars.
	if !budgetOK || !consumedOK || budget%100 != 0 || budget/100 > math.MaxInt32/2 {
		return 0, 0, false
	}
	expires := month.AddDate(0, 1, 0)
	var matches int
	for _, b := range list.Budgets {
		if b.ID != "" && b.ID == ownID {
			end, err := time.ParseInLocation(time.DateOnly, b.ExpiresAt, month.Location())
			if err != nil || !matchesBudget(b, budgetType, end) {
				return 0, 0, false
			}
			// An active override must be the effective budget and expire with the billing month.
			if end.After(month) && (b.ID != list.Effective.ID || !end.Equal(expires)) {
				return 0, 0, false
			}
		}
		if b.ID != list.Effective.ID {
			continue
		}
		listedBudget, listedOK := billingCents(b.amountJSON, false)
		if b.ID == "" || b.SKU != "ai_credits" || (budgetType != "" && b.BudgetType != budgetType) || !listedOK || listedBudget != budget {
			return 0, 0, false
		}
		if !validEffectiveExpiry(b.ExpiresAt, month) {
			return 0, 0, false
		}
		if len(b.Consumed) != 0 {
			if listedConsumed, ok := billingCents(b.Consumed, true); !ok || listedConsumed != consumed {
				return 0, 0, false
			}
		}
		switch b.BudgetScope {
		case "user":
			if b.ID != ownID || b.ExpiresAt != expires.Format(time.DateOnly) {
				return 0, 0, false
			}
		case "multi_user_customer":
		default:
			return 0, 0, false
		}
		matches++
	}
	return int(budget / 100), budget - consumed, matches == 1
}

var errNotOwnBudget = errors.New("refusing to write a budget ID not in budget_github")

var errNoWriteToken = errors.New("budget write token not configured")

var errBudgetLoginMismatch = errors.New("GitHub budget list login does not match the requested user")

// newBudgetTokenSource uses copilot-metrics' enterprise GitHub App (owner
// decision 2026-11-23; a dedicated app replaces it after New Year). The values
// come from a separate Nais secret with BUDGET_ prefixed names, because
// copilot-api's GITHUB_APP_* already hold the org app. Unset: nil, raises 503.
func newBudgetTokenSource(cfg *config.Config) (func(context.Context) (string, error), error) {
	if cfg.BudgetAppID == "" && cfg.BudgetAppPrivateKey == "" && cfg.BudgetAppInstallationID == "" {
		return nil, nil
	}
	app, err := github.New("", cfg.BudgetAppID, cfg.BudgetAppPrivateKey, cfg.BudgetAppInstallationID)
	if err != nil {
		return nil, fmt.Errorf("budget app: %w", err)
	}
	return app.InstallationToken, nil
}

func (b *budgetWriter) do(ctx context.Context, method, path string, body any, out any) (int, error) {
	if b == nil || b.token == nil {
		return 0, errNoWriteToken
	}
	tok, err := b.token(ctx)
	if err != nil {
		return 0, fmt.Errorf("budget token: %w", err)
	}
	var rd io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.baseURL+path, rd)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	// Budget create/update docs name 2026-03-10; the list keeps 2022-11-28 (verify in P1).
	version := "2022-11-28"
	if method == http.MethodGet {
		req.Header.Set("Cache-Control", "no-cache, no-store")
	} else {
		version = "2026-03-10"
	}
	req.Header.Set("X-GitHub-Api-Version", version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("budget %s: %T", method, err) // *url.Error names the URL, and so the login
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, fmt.Errorf("budget %s returned %d", method, resp.StatusCode)
	}
	if out != nil {
		dec := json.NewDecoder(io.LimitReader(resp.Body, (4<<20)+1))
		if err := dec.Decode(out); err != nil {
			return resp.StatusCode, fmt.Errorf("decode budget %s: %w", method, err)
		}
		if dec.Decode(&struct{}{}) != io.EOF || dec.InputOffset() > 4<<20 {
			return resp.StatusCode, fmt.Errorf("invalid budget %s response", method)
		}
	}
	return resp.StatusCode, nil
}

func (b *budgetWriter) path(suffix string) string {
	return "/enterprises/" + url.PathEscape(b.enterprise) + "/settings/billing/budgets" + suffix
}

func matchesBudgetLogin(returned, login string) bool {
	return githubLoginPattern.MatchString(returned) && strings.EqualFold(returned, login)
}

func (b *budgetWriter) listUser(ctx context.Context, login string) (*ghUserBudgets, int, error) {
	var out ghUserBudgets
	status, err := b.do(ctx, http.MethodGet, b.path("?per_page=100&user="+url.QueryEscape(login)), nil, &out)
	if err != nil {
		return nil, status, err
	}
	if status != http.StatusOK || out.Budgets == nil || out.HasNextPage == nil || *out.HasNextPage {
		// shortcut: require a complete single page; implement pagination if GitHub returns more.
		return nil, status, errors.New("incomplete budget list for user")
	}
	if !matchesBudgetLogin(out.User, login) || (out.Effective != nil && out.Effective.User != "" && !matchesBudgetLogin(out.Effective.User, login)) {
		return nil, status, errBudgetLoginMismatch
	}
	for _, budget := range out.Budgets {
		if budget.User != "" && !matchesBudgetLogin(budget.User, login) {
			return nil, status, errBudgetLoginMismatch
		}
	}
	return &out, status, nil
}

// createUserBudget only ever creates budget_scope=user for the given login.
func (b *budgetWriter) createUserBudget(ctx context.Context, login string, amount int, expires time.Time) (string, int, error) {
	body := map[string]any{
		"budget_scope":          "user",
		"user":                  login,
		"budget_entity_name":    "", // required even when empty
		"budget_amount":         amount,
		"prevent_further_usage": true,
		"budget_type":           b.budgetType,
		"budget_product_sku":    "ai_credits",
		"expires_at":            expires.Format(time.DateOnly),
	}
	// The enterprise endpoint answers {"message": ..., "budget": {"id": ...}}
	// (docs, and seen in dev 2026-11-23). A flat {"id": ...} is accepted too.
	var out struct {
		Budget ghBudget `json:"budget"`
		ID     string   `json:"id"`
	}
	status, err := b.do(ctx, http.MethodPost, b.path(""), body, &out)
	id := out.Budget.ID
	if id == "" {
		id = out.ID
	}
	if err == nil && id == "" {
		err = errors.New("budget create returned no id") // unknown outcome: reconciled by listing
	}
	return id, status, err
}

// patchOwnBudget changes amount and expiry on one of our budgets.
func (b *budgetWriter) patchOwnBudget(ctx context.Context, id string, amount int, expires time.Time) (int, error) {
	if b == nil || b.owns == nil {
		return 0, errNotOwnBudget
	}
	if ok, err := b.owns(ctx, id); err != nil || !ok {
		return 0, errors.Join(errNotOwnBudget, err)
	}
	body := map[string]any{
		"budget_amount":         amount,
		"prevent_further_usage": true,
		"expires_at":            expires.Format(time.DateOnly),
	}
	return b.do(ctx, http.MethodPatch, b.path("/"+url.PathEscape(id)), body, nil)
}
