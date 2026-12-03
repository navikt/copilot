package budget

import (
	"encoding/json"
	"testing"
	"time"
)

func TestGlobalBudgetEnterpriseAICredits(t *testing.T) {
	amount := 5.0
	// A fresh cache stands in for the GitHub API.
	c := NewBudgetClient(staticToken("token"), "nav")
	c.cachedAt = time.Now()
	c.cachedData = []BudgetEntry{
		{BudgetScope: "enterprise", BudgetProductSKU: "actions", BudgetAmount: new(99.0)},
		{BudgetScope: "enterprise", BudgetProductSKU: "ai_credits", BudgetAmount: new(1234.0)},
		{BudgetScope: "multi_user_customer", BudgetProductSKU: "ai_credits", BudgetAmount: new(400.0)},
		{BudgetScope: "user", BudgetProductSKU: "ai_credits", BudgetAmount: new(400.0), ConsumedAmount: &amount},
	}

	b, err := c.GetGlobalBudget(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if b.EnterpriseBudget != 1234 || b.PerUserBudget != 400 {
		t.Fatalf("got %+v", b)
	}
	raw, _ := json.Marshal(b)
	if string(raw) != `{"totalConsumed":5,"perUserBudget":400,"activeUsers":1}` {
		t.Fatalf("enterprise budget leaked into public JSON: %s", raw)
	}
}
