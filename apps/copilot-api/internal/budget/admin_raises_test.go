package budget

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
)

func (e *budgetEnv) get(path, login string, groups ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Email: login + "@nav.no", Groups: groups}))
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func TestBudgetAdminViews(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	t.Setenv(auth.AdminGroupEnv, "admins")
	e.profile("ola")
	e.profile("kari")
	e.raise("ola", "k1")
	e.raiseAmount("ola", "k2", 300)
	e.h.mode = "dry_run"
	e.raise("kari", "k3")
	e.h.mode = "on"
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, category, team_id, expected_value, status)
		VALUES ('kari', 'k4', '2026-12-01', 150, 'koding', 'team-b', 'spare_tid', 'failed'),
		       ('per', 'k5', '2026-12-01', 150, 'koding', 'team-b', 'spare_tid', 'expired')`)
	// Stuck past the alert age, and reconciling past the stale age. Same
	// month as the fixed clock (December 2026).
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, created_at, month, amount_usd, category, team_id, expected_value, status)
		VALUES ('per', 's1', now() - interval '2 hours', '2026-12-01', 150, 'testing', 'team-b', 'laere', 'pending')`)
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, created_at, month, amount_usd, category, team_id, expected_value, status)
		VALUES ('pal', 's2', now() - interval '10 minutes', '2026-12-01', 150, 'testing', 'team-b', 'laere', 'pending')`)

	paths := []string{"/api/v1/admin/budget/raises", "/api/v1/admin/budget/users", "/api/v1/admin/budget/raises/00000000-0000-0000-0000-000000000000/free-text"}
	for _, p := range paths {
		if rec := e.get(p, "ola"); rec.Code != 404 {
			t.Errorf("non-admin %s: %d", p, rec.Code)
		}
	}

	rec := e.get("/api/v1/admin/budget/raises?month=2026-12", "boss", "admins")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("list: %d %s %s", rec.Code, rec.Header().Get("Cache-Control"), body)
	}
	if strings.Contains(body, "HEMMELIG") {
		t.Errorf("list must not carry free text: %s", body)
	}
	for _, want := range []string{`"appliedSumUsd":600`, `"appliedUsers":2`, `"dry_run":1`, `"expired":1`, `"failed":1`, `"pending":2`, `"total":7`, `"flag":"stuck"`, `"flag":"reconciling"`, `"hasFreeText":true`, `"amountUsd":300`} {
		if !strings.Contains(body, want) {
			t.Errorf("list lacks %s: %s", want, body)
		}
	}
	// Failed and stuck come first.
	if f, s, o := strings.Index(body, `"flag":"failed"`), strings.Index(body, `"flag":"stuck"`), strings.Index(body, `"githubLogin":"ola"`); f > o || s > o {
		t.Errorf("failed/stuck not first: %s", body)
	}
	if rec := e.get("/api/v1/admin/budget/raises?login=OLA&status=applied", "boss", "admins"); !strings.Contains(rec.Body.String(), `"total":2`) {
		t.Errorf("filter: %s", rec.Body.String())
	}
	for _, q := range []string{"month=2026-13", "month=2026-1", "login=a/b", "status=x", "category=x", "team=../x", "page=0", "page=x"} {
		if rec := e.get("/api/v1/admin/budget/raises?"+q, "boss", "admins"); rec.Code != 400 {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}

	rec = e.get("/api/v1/admin/budget/users", "boss", "admins")
	body = rec.Body.String()
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("users: %d %s", rec.Code, body)
	}
	// Ola added 450 over two attempts. Kari has a failed attempt but added nothing.
	for _, want := range []string{`{"githubLogin":"ola","budgetUsd":600,"raises":2,"raisesLeft":1,"adminOverride":false}`, `{"githubLogin":"kari","budgetUsd":150,"raises":1,"raisesLeft":4,"adminOverride":false}`} {
		if !strings.Contains(body, want) {
			t.Errorf("users lacks %s: %s", want, body)
		}
	}
	if strings.Contains(body, "HEMMELIG") || strings.Contains(body, "spend") {
		t.Errorf("users must carry neither free text nor consumption: %s", body)
	}
}

func TestBudgetAdminFreeTextAudited(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	t.Setenv(auth.AdminGroupEnv, "admins")
	e.profile("ola")
	_, out := e.raise("ola", "k1")
	id := out["raise"].(map[string]any)["id"].(string)
	path := "/api/v1/admin/budget/raises/" + id + "/free-text"

	if rec := e.get(path, "ola"); rec.Code != 404 {
		t.Fatalf("non-admin: %d", rec.Code)
	}
	if n := e.count("SELECT count(*) FROM budget_audit WHERE action = 'free_text_read'"); n != 0 {
		t.Fatalf("non-admin wrote audit: %d", n)
	}
	// Unresolved identity: 401, no text, no audit row.
	if rec := e.get(path, "", "admins"); rec.Code != 401 || strings.Contains(rec.Body.String(), "HEMMELIG") {
		t.Fatalf("unresolved identity: %d %s", rec.Code, rec.Body.String())
	}
	// The fallback would hide a missing snapshot in the handler.
	e.exec("ALTER TABLE budget_audit DISABLE TRIGGER budget_audit_snapshot_subject")
	rec := e.get(path, "boss", "admins")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "HEMMELIG-TEKST") || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("admin read: %d %s", rec.Code, rec.Body.String())
	}
	ctx := context.Background()
	pool, err := e.h.store.get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var auditID int64
	if err := pool.QueryRow(ctx, `SELECT (SELECT id FROM budget_audit
		WHERE action = 'free_text_read' AND actor = 'boss' AND raise_id = $1 AND NOT dry_run)`, id).Scan(&auditID); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/v1/admin/budget/raises/00000000-0000-0000-0000-000000000000/free-text", "/api/v1/admin/budget/raises/not-a-uuid/free-text"} {
		if rec := e.get(p, "boss", "admins"); rec.Code != 404 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}

	// The audit row cannot be written: 503 and no text.
	e.exec(`CREATE FUNCTION deny_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit down'; END $$`)
	e.exec(`CREATE TRIGGER deny_audit BEFORE INSERT ON budget_audit FOR EACH ROW EXECUTE FUNCTION deny_audit()`)
	if rec := e.get(path, "boss", "admins"); rec.Code != 503 || strings.Contains(rec.Body.String(), "HEMMELIG") {
		t.Fatalf("audit failure must hide the text: %d %s", rec.Code, rec.Body.String())
	}

	e.exec("DELETE FROM budget_raises WHERE id = $1", id)
	if n := e.count(`SELECT count(*) FROM budget_audit WHERE id = $1 AND raise_id IS NULL
		AND action = 'free_text_read' AND actor = 'boss' AND subject_login = 'ola'`, auditID); n != 1 {
		t.Fatalf("audit row %d lost the subject after raise deletion", auditID)
	}
	if n := e.count("SELECT count(*) FROM budget_audit a WHERE row_to_json(a)::text LIKE '%HEMMELIG%'"); n != 0 {
		t.Errorf("free text in audit: %d", n)
	}
}
