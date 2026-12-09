package budget

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"
	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/navikt/copilot/apps/copilot-api/internal/auth"

	"github.com/navikt/copilot/apps/copilot-api/internal/config"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

const testTeam = "team-b" // the caller's own team in newBudgetEnv

type fakeTeams struct {
	err      error
	mine     []string      // current roster
	activity []string      // GetUserTeams' 30-day fallback, used when the roster is empty
	delay    time.Duration // per lookup, like a cold BigQuery cache
}

func (f fakeTeams) GetGitHubTeams(context.Context) ([]bqstore.GitHubTeam, error) {
	time.Sleep(f.delay)
	return []bqstore.GitHubTeam{{Slug: "team-a", Name: "Team A"}, {Slug: "team-b", Name: "Team B"}}, f.err
}

// GetUserTeams mimics the activity fallback; budget code must not use it.
func (f fakeTeams) GetUserTeams(context.Context, string) ([]string, error) {
	if len(f.mine) == 0 {
		return f.activity, f.err
	}
	return f.mine, f.err
}
func (f fakeTeams) GetRosterTeams(context.Context, string) ([]string, error) {
	time.Sleep(f.delay)
	return f.mine, f.err
}

// openBudgetTestDB returns a DSN on a clean schema. Skips without
// TEST_DATABASE_URL unless COPILOT_API_REQUIRE_PG=1 (CI).
func openBudgetTestDB(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" && os.Getenv("COPILOT_API_REQUIRE_PG") == "1" {
		t.Fatal("COPILOT_API_REQUIRE_PG=1 needs TEST_DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(context.Background(), "DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	return dsn
}

// fakeGitHub is the enterprise budgets endpoint for one enterprise.
type fakeGitHub struct {
	mu            sync.Mutex
	budgets       map[string][]ghBudget // login -> user-scope budgets
	lists         int
	writes        []string // "POST" / "PATCH id"
	failNext      int      // status for the next write, 0 = ok
	defaultUSD    int
	consumed      json.RawMessage
	editList      func(*ghUserBudgets)
	nextID        int
	nextPage      bool            // list claims another page
	dropPOST      bool            // create, then drop the connection
	postWait      chan struct{}   // POST blocks until closed
	noExpiry      bool            // ignore expires_at like a GitHub that drops it
	failList      int             // fail the next N list calls
	hideLists     int             // omit stored budgets from the next N lists that would show them
	staleLists    int             // the next N lists after a PATCH show the budget as it was before it
	failListUsers map[string]bool // always fail list calls for these logins
	skew          float64         // stored amount differs from the one sent
	noSKU         bool            // list without budget_product_sku
	truncate      bool            // create, then answer 201 with a cut-off body

	beforePatch map[string]ghBudget // what staleLists shows, by ID
}

func (f *fakeGitHub) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		base := "/enterprises/nav/settings/billing/budgets"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base:
			f.lists++
			if f.failList > 0 {
				f.failList--
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			u := r.URL.Query().Get("user")
			if f.failListUsers[u] {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			shared := ghBudget{ID: "shared", BudgetScope: "multi_user_customer", BudgetType: "BundlePricing", SKU: "ai_credits", Amount: float64(f.defaultUSD)}
			billed := shared
			for _, b := range f.budgets[u] {
				billed = b
			}
			amount, _ := json.Marshal(billed.Amount)
			consumed := f.consumed
			if consumed == nil {
				consumed = amount
			}
			eff := &ghEffectiveBudget{ID: billed.ID, BudgetAmount: amount, ConsumedAmount: consumed}
			budgets := f.budgets[u]
			if len(budgets) > 0 && f.hideLists > 0 {
				f.hideLists--
				budgets = nil
			}
			if len(f.beforePatch) > 0 && f.staleLists > 0 {
				f.staleLists--
				budgets = slices.Clone(budgets)
				for i, b := range budgets {
					if old, ok := f.beforePatch[b.ID]; ok {
						budgets[i] = old
					}
				}
			}
			out := ghUserBudgets{User: u, Budgets: append([]ghBudget{shared}, budgets...), Effective: eff, HasNextPage: new(f.nextPage)}
			if f.editList != nil {
				f.editList(&out)
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodPost && r.URL.Path == base:
			if f.postWait != nil {
				f.mu.Unlock()
				<-f.postWait
				f.mu.Lock()
			}
			f.writes = append(f.writes, "POST")
			if f.failNext != 0 {
				w.WriteHeader(f.failNext)
				f.failNext = 0
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["budget_scope"] != "user" || body["budget_entity_name"] != "" || body["prevent_further_usage"] != true ||
				body["budget_type"] != "BundlePricing" || body["budget_product_sku"] != "ai_credits" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.nextID++
			b := ghBudget{ID: fmt.Sprintf("b%d", f.nextID), BudgetScope: "user", BudgetType: "BundlePricing", SKU: "ai_credits", Amount: body["budget_amount"].(float64), ExpiresAt: body["expires_at"].(string)}
			if f.noExpiry {
				b.ExpiresAt = ""
			}
			b.Amount += f.skew
			if f.noSKU {
				b.SKU = ""
			}
			login := body["user"].(string)
			f.budgets[login] = append(f.budgets[login], b)
			if f.truncate {
				f.truncate = false
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":`))
				return
			}
			if f.dropPOST {
				f.dropPOST = false
				conn, _, _ := w.(http.Hijacker).Hijack()
				_ = conn.Close()
				return
			}
			w.WriteHeader(http.StatusCreated)
			// The real shape: the budget is nested (seen in dev 2026-11-23).
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Budget successfully created.", "budget": b})
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, base+"/"):
			id := strings.TrimPrefix(r.URL.Path, base+"/")
			f.writes = append(f.writes, "PATCH "+id)
			if f.failNext != 0 {
				w.WriteHeader(f.failNext)
				f.failNext = 0
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			for login, bs := range f.budgets {
				for i := range bs {
					if bs[i].ID == id {
						if f.staleLists > 0 {
							if f.beforePatch == nil {
								f.beforePatch = map[string]ghBudget{}
							}
							f.beforePatch[id] = bs[i]
						}
						f.budgets[login][i].Amount = body["budget_amount"].(float64) + f.skew
						f.budgets[login][i].ExpiresAt = body["expires_at"].(string)
						w.WriteHeader(http.StatusOK)
						return
					}
				}
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

type fakeSeats struct {
	err  error
	none bool
}

func (s fakeSeats) GetCopilotSeat(context.Context, string) (*github.CopilotSeat, error) {
	if s.none {
		return nil, s.err
	}
	return &github.CopilotSeat{}, s.err
}

// emailResolver maps the token's e-mail to a login: identity only ever
// comes from the authenticated user, as with the real resolvers.
type emailResolver struct{}

func (emailResolver) CanResolve(u *auth.User, _ *http.Request) bool { return u != nil }
func (emailResolver) Resolve(_ context.Context, u *auth.User, _ *http.Request) (*auth.ResolvedIdentity, error) {
	return &auth.ResolvedIdentity{GitHubUsername: strings.TrimSuffix(u.Email, "@nav.no"), Source: "saml"}, nil
}

// newRaiseRouter registers the raise routes as router.API does: perUser
// identity resolution, admin override behind auth.RequireAdmin.
func newRaiseRouter(chain *auth.IdentityResolverChain, raise *BudgetRaiseHandlers) http.Handler {
	mux := http.NewServeMux()
	perUser := func(h http.HandlerFunc) http.HandlerFunc { return auth.RequireResolvedIdentity(chain, h) }
	RegisterRaiseRoutes(mux, raise, perUser)
	adminMux := http.NewServeMux()
	for _, r := range AdminRoutes(raise, perUser) {
		adminMux.HandleFunc("GET "+r.Path, r.Handler)
	}
	mux.Handle("/api/v1/admin/", auth.RequireAdmin(adminMux))
	return mux
}

type budgetEnv struct {
	t      *testing.T
	gh     *fakeGitHub
	h      *BudgetRaiseHandlers
	router http.Handler
	dsn    string
}

func newBudgetEnv(t *testing.T, dsn string) *budgetEnv {
	t.Helper()
	policy, err := loadRaisePolicy()
	if err != nil {
		t.Fatal(err)
	}
	gh := &fakeGitHub{budgets: map[string][]ghBudget{}, defaultUSD: 150}
	srv := httptest.NewServer(gh.handler())
	t.Cleanup(srv.Close)
	h, err := newBudgetRaiseHandlers(&config.Config{BudgetDatabaseURL: dsn, BudgetWrites: "on", BudgetDefaultUSD: 150, BudgetTimeZone: "Europe/Oslo", BudgetRaisesOpen: true},
		policy,
		&budgetWriter{httpClient: srv.Client(), baseURL: srv.URL, enterprise: "nav", budgetType: "BundlePricing", token: func(context.Context) (string, error) { return "test-token", nil }},
		fakeSeats{})
	if err != nil {
		t.Fatal(err)
	}
	h.limiter.per = 1000
	h.profiles.SetTeams(fakeTeams{mine: []string{"team-b"}})
	h.now = func() time.Time { return time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC) }
	t.Cleanup(func() {
		if h.store.pool != nil {
			h.store.pool.Close()
		}
	})
	env := &budgetEnv{t: t, gh: gh, h: h, dsn: dsn}
	env.router = newRaiseRouter(auth.NewIdentityResolverChain(emailResolver{}), h)
	return env
}

func (e *budgetEnv) do(method, path, login, key, body string, groups ...string) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Email: login + "@nav.no", Groups: groups}))
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func (e *budgetEnv) profile(login string) {
	e.t.Helper()
	if code, _ := e.do("PUT", "/api/v1/copilot/budget/profile", login, "", `{"teamId":"`+testTeam+`","role":"utvikler"}`); code != 200 {
		e.t.Fatalf("profile: %d", code)
	}
}

func (e *budgetEnv) raise(login, key string) (int, map[string]any) {
	return e.raiseAmount(login, key, 150)
}

func (e *budgetEnv) raiseAmount(login, key string, amount int) (int, map[string]any) {
	return e.do("POST", "/api/v1/copilot/budget/raises", login, key, fmt.Sprintf(`{"amountUsd":%d,"category":"koding","expectedValue":"spare_tid","freeText":"HEMMELIG-TEKST"}`, amount))
}

func (e *budgetEnv) count(sql string, args ...any) int {
	e.t.Helper()
	pool, err := e.h.store.get(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestBudgetRaiseFlow(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))

	if code, out := e.do("GET", "/api/v1/copilot/budget/profile", "ola", "", ""); code != 200 || out["exists"] != false || out["role"] != "" || out["suggestedTeamId"] != "team-b" {
		t.Fatalf("missing profile must give defaults: %d %v", code, out)
	}
	if code, out := e.raise("ola", "k0"); code != 409 || !strings.HasSuffix(out["type"].(string), "profile_required") {
		t.Fatalf("raise without profile: %d %v", code, out)
	}
	e.profile("ola")

	code, out := e.raise("ola", "k1")
	if code != 201 || out["budgetUsd"] != float64(300) || out["expiresAt"] != "2027-01-01" || out["raise"].(map[string]any)["status"] != "applied" {
		t.Fatalf("first raise: %d %v", code, out)
	}
	if code, out = e.raise("ola", "k1"); code != 200 || out["replayed"] != true {
		t.Fatalf("replay: %d %v", code, out)
	}
	for i, want := range []float64{450, 600, 750} {
		if code, out = e.raise("ola", fmt.Sprint("k", i+2)); code != 201 || out["budgetUsd"] != want {
			t.Fatalf("raise %d: %d %v", i+2, code, out)
		}
	}
	if code, out = e.raise("ola", "k9"); code != 409 || !strings.HasSuffix(out["type"].(string), "cap_reached") {
		t.Fatalf("over cap: %d %v", code, out)
	}
	if got := strings.Join(e.gh.writes, ","); got != "POST,PATCH b1,PATCH b1,PATCH b1" {
		t.Errorf("GitHub writes: %s", got)
	}
	if b := e.gh.budgets["ola"][0]; b.Amount != 750 || b.ExpiresAt != "2027-01-01" {
		t.Errorf("GitHub budget: %+v", b)
	}
	if n := e.count("SELECT count(*) FROM budget_audit WHERE action = 'raise' AND github_status IS NOT NULL AND NOT dry_run"); n != 4 {
		t.Errorf("audit rows: %d", n)
	}
	if n := e.count("SELECT count(*) FROM budget_github WHERE github_budget_id = 'b1' AND amount_usd = 750"); n != 1 {
		t.Errorf("budget_github: %d", n)
	}
	auditRows := e.count("SELECT count(*) FROM budget_audit")
	if code, out = e.do("GET", "/api/v1/copilot/budget/raises", "ola", "", ""); code != 200 || len(out["raises"].([]any)) != 4 {
		t.Fatalf("history: %d %v", code, out)
	}
	wantBudgets := []float64{750, 600, 450, 300}
	for i, row := range out["raises"].([]any) {
		if got, want := row.(map[string]any)["budgetSetUsd"], wantBudgets[i]; got != want {
			t.Errorf("history row %d budgetSetUsd = %v, want %v", i, got, want)
		}
	}
	if got := e.count("SELECT count(*) FROM budget_audit"); got != auditRows {
		t.Errorf("reading own history changed the audit row count from %d to %d", auditRows, got)
	}
	if code, out = e.do("GET", "/api/v1/copilot/budget/raises", "kari", "", ""); code != 200 || len(out["raises"].([]any)) != 0 {
		t.Errorf("another user's history must be empty: %d %v", code, out)
	}
}

func TestBudgetRaiseConfiguredAmount(t *testing.T) {
	t.Setenv("BUDGET_RAISE_AMOUNTS_USD", "200,300")
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	if code, out := e.raiseAmount("ola", "k1", 150); code != 400 || !strings.HasSuffix(fmt.Sprint(out["type"]), "/invalid_amount") {
		t.Fatalf("unlisted amount: %d %v", code, out)
	}
	if code, out := e.do("GET", "/api/v1/copilot/budget/options", "ola", "", ""); code != 200 || fmt.Sprint(out["allowedAmountsUsd"]) != "[200 300]" || out["stepUsd"] != float64(200) || out["capUsd"] != float64(750) {
		t.Fatalf("options: %d %v", code, out)
	}
	if code, out := e.raiseAmount("ola", "k2", 200); code != 201 || out["budgetUsd"] != float64(350) {
		t.Fatalf("configured amount: %d %v", code, out)
	}
}

func TestBudgetRaiseDisplayName(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	t.Setenv(auth.AdminGroupEnv, "admins")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		publicKey := auth.JWK{Kid: "test", Kty: "RSA", Use: "sig",
			N: base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}
		respondJSON(w, auth.JWKS{Keys: []auth.JWK{publicKey}}, http.StatusOK)
	}))
	t.Cleanup(jwks.Close)
	handler := auth.Middleware(auth.Config{
		AzureIssuer: "test-issuer", AzureClientID: "copilot-api", AzureJWKSURI: jwks.URL,
		PreAuthorizedApps: `[{"clientId":"my-copilot"}]`,
	})(e.router)
	const navIdent = "Z123456"
	const validBody = `"amountUsd":150,"category":"koding","expectedValue":"spare_tid"`
	t.Setenv("DEV_USER_EMAIL", "local@nav.no")
	localHandler := auth.Middleware(auth.Config{Environment: "local"})(e.router)
	for _, tc := range []struct {
		name, claim, extraBody, tokenType, want, login string
		local, rolesOnly                               bool
	}{
		{name: "token name", claim: "  Ola Test  ", want: "Ola Test"},
		{name: "ignore supplied name", claim: "Ola Test", extraBody: `,"displayName":"Body Name"`, want: "Ola Test"},
		{name: "no NAVident fallback"},
		{name: "no app name", claim: "App Name", tokenType: "app"},
		{name: "no local name", login: "local", local: true},
		{name: "no roles-only app name", login: "roles-app", claim: "App Name", rolesOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			login := tc.login
			if login == "" {
				login = "ola"
			} else {
				e.profile(login)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/copilot/budget/raises", strings.NewReader("{"+validBody+tc.extraBody+"}"))
			requestHandler := handler
			if tc.local {
				requestHandler = localHandler
			} else {
				claims := jwt.MapClaims{
					"iss": "test-issuer", "aud": "copilot-api", "azp": "my-copilot",
					"exp": time.Now().Add(time.Minute).Unix(), "email": login + "@nav.no",
					"name": tc.claim, "NAVident": navIdent, "idtyp": tc.tokenType,
				}
				if tc.rolesOnly {
					claims["roles"] = []string{"Budget.Write"}
				} else if tc.tokenType == "" {
					claims["scp"] = "access_as_user"
				}
				token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
				token.Header["kid"] = "test"
				signed, err := token.SignedString(key)
				if err != nil {
					t.Fatal("could not sign test token")
				}
				req.Header.Set("Authorization", "Bearer "+signed)
			}
			req.Header.Set("Idempotency-Key", tc.name)
			req.Header.Set("X-Display-Name", "Header Name")
			rec := httptest.NewRecorder()
			requestHandler.ServeHTTP(rec, req)
			if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "displayName") {
				t.Fatalf("self-service raise returned %d or exposed displayName", rec.Code)
			}
			if n := e.count(`SELECT count(*) FROM budget_raises r WHERE idempotency_key = $1 AND github_login = $4
				AND display_name IS NOT DISTINCT FROM NULLIF($2, '')
				AND NOT EXISTS (SELECT 1 FROM jsonb_each_text(to_jsonb(r)) WHERE value = $3)`, tc.name, tc.want, navIdent, login); n != 1 {
				t.Fatal("raise row did not match the expected login and nullable name, or stored NAVident")
			}
		})
	}
	rec := e.get("/api/v1/admin/budget/raises?month=2026-12", "admin", "admins")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"githubLogin":"ola","displayName":"Ola Test"`) ||
		!strings.Contains(rec.Body.String(), `"githubLogin":"ola","displayName":null`) {
		t.Fatal("admin raises should include both stored and null display names")
	}
}

func TestBudgetRaiseLegacyAmount(t *testing.T) {
	t.Setenv("BUDGET_RAISE_AMOUNTS_USD", "200,300")
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	const path = "/api/v1/copilot/budget/raises"
	for _, amount := range []string{"null", "0", "150", `"200"`, "200.5"} {
		body := `{"category":"koding","expectedValue":"spare_tid","amountUsd":` + amount + `}`
		if code, out := e.do("POST", path, "ola", "legacy", body); code != 400 {
			t.Fatalf("explicit %s: %d %v, want 400", amount, code, out)
		}
	}
	const legacy = `{"category":"koding","expectedValue":"spare_tid"}`
	e.gh.defaultUSD = 250
	e.gh.consumed = json.RawMessage(`50`)
	if code, out := e.do("POST", path, "ola", "legacy", legacy); code != 409 || !strings.HasSuffix(fmt.Sprint(out["type"]), "/remaining_too_high") {
		t.Fatalf("legacy request must obey the remaining budget check: %d %v", code, out)
	}
	e.gh.consumed = nil
	if code, out := e.do("POST", path, "ola", "legacy", legacy); code != 201 || out["budgetUsd"] != float64(450) {
		t.Fatalf("legacy request must use the configured 200 USD step: %d %v", code, out)
	}
	if code, out := e.raiseAmount("ola", "legacy", 200); code != 200 || out["replayed"] != true {
		t.Fatalf("explicit step should replay the legacy request: %d %v", code, out)
	}
}

func TestBudgetRaiseRemainingThreshold(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.gh.defaultUSD = 450
	for _, amount := range []int{150, 300} {
		for _, tt := range []struct {
			name     string
			consumed string
			want     int
		}{
			{"below", fmt.Sprintf("%d.01", 450-amount), 201},
			{"equal", fmt.Sprint(450 - amount), 409},
			{"above", fmt.Sprintf("%d.99", 449-amount), 409},
			{"negative", "450.01", 201},
		} {
			t.Run(fmt.Sprintf("%d/%s", amount, tt.name), func(t *testing.T) {
				login := fmt.Sprintf("u%d-%s", amount, tt.name)
				e.profile(login)
				e.gh.consumed = json.RawMessage(tt.consumed)
				code, out := e.raiseAmount(login, "k1", amount)
				if code != tt.want || (code == 409 && !strings.HasSuffix(fmt.Sprint(out["type"]), "/remaining_too_high")) ||
					(code == 201 && (out["budgetUsd"] != float64(450+amount) || e.count("SELECT count(*) FROM budget_raises WHERE github_login = $1 AND amount_usd = $2", login, amount) != 1)) {
					t.Fatalf("consumed %s: %d %v, want %d", tt.consumed, code, out, tt.want)
				}
			})
		}
	}
}

func TestBudgetRaiseFractionalConsumption(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	for _, tt := range []struct {
		name       string
		budgetUSD  int
		consumed   string
		remaining  int64
		wantStatus int
	}{
		{"fractional", 300, "123.4567", 17654, 201},
		{"quoted-fractional", 300, `"123.4567"`, 17654, 201},
		{"below", 450, "150.001", 29999, 201},
		{"equal", 450, "150.00", 30000, 409},
		{"equal-trailing-zero", 450, "150.000", 30000, 409},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e.profile(tt.name)
			e.gh.defaultUSD = tt.budgetUSD
			e.gh.consumed = json.RawMessage(tt.consumed)
			e.gh.editList = func(l *ghUserBudgets) { l.Budgets[0].Consumed = l.Effective.ConsumedAmount }
			got := e.h.eligibility(t.Context(), tt.name, e.h.budgetMonth())
			if got.Reason != "" || got.BudgetUSD != tt.budgetUSD || got.RemainingCents != tt.remaining {
				t.Errorf("eligibility = %+v, want budget %d and %d cents remaining", got, tt.budgetUSD, tt.remaining)
			}
			code, out := e.raiseAmount(tt.name, "k1", 300)
			if code != tt.wantStatus || (code == 409 && !strings.HasSuffix(fmt.Sprint(out["type"]), "/remaining_too_high")) ||
				(code == 201 && out["budgetUsd"] != float64(tt.budgetUSD+300)) {
				t.Errorf("raise: %d %v, want %d", code, out, tt.wantStatus)
			}
		})
	}
}

func TestBillingCentsOverflow(t *testing.T) {
	if cents, ok := billingCents(json.RawMessage(`92233720368547758.070`), true); !ok || cents != 9223372036854775807 {
		t.Errorf("max int64 cents: got (%d, %t), want (9223372036854775807, true)", cents, ok)
	}
	if cents, ok := billingCents(json.RawMessage(`92233720368547758.071`), true); ok {
		t.Errorf("rounding past max int64: got %d cents, want refusal", cents)
	}
}

func TestBudgetRaiseFullAmountMustFitCeiling(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.gh.defaultUSD = 600
	e.profile("ola")
	if code, out := e.raiseAmount("ola", "k1", 300); code != 409 || !strings.HasSuffix(fmt.Sprint(out["type"]), "/cap_reached") || len(e.gh.writes) != 0 {
		t.Fatalf("crossing cap: %d %v; writes %v", code, out, e.gh.writes)
	}
	if code, out := e.raiseAmount("ola", "k2", 150); code != 201 || out["budgetUsd"] != float64(750) {
		t.Fatalf("exact fit: %d %v", code, out)
	}
}

func TestBudgetRaiseRefusesUnverifiedBilling(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.defaultUSD = 100
	for _, tt := range []struct {
		name string
		edit func(*ghUserBudgets)
	}{
		{name: "no effective budget", edit: func(l *ghUserBudgets) { l.Effective = nil }},
		{name: "missing consumption", edit: func(l *ghUserBudgets) { l.Effective.ConsumedAmount = nil }},
		{name: "unparseable consumption", edit: func(l *ghUserBudgets) { l.Effective.ConsumedAmount = json.RawMessage(`"unknown"`) }},
		{name: "negative consumption", edit: func(l *ghUserBudgets) { l.Effective.ConsumedAmount = json.RawMessage(`-0.001`) }},
		{name: "quoted negative consumption", edit: func(l *ghUserBudgets) { l.Effective.ConsumedAmount = json.RawMessage(`"-0.001"`) }},
		{name: "missing limit", edit: func(l *ghUserBudgets) { l.Effective.BudgetAmount = nil }},
		{name: "different login", edit: func(l *ghUserBudgets) { l.User = "kari" }},
		{name: "conflicting limit", edit: func(l *ghUserBudgets) { l.Effective.BudgetAmount = json.RawMessage(`99`) }},
		{name: "conflicting consumption", edit: func(l *ghUserBudgets) { l.Budgets[0].Consumed = json.RawMessage(`99`) }},
		{name: "incomplete list", edit: func(l *ghUserBudgets) { l.HasNextPage = nil }},
		{name: "next page", edit: func(l *ghUserBudgets) { l.HasNextPage = new(true) }},
		{name: "ambiguous ID", edit: func(l *ghUserBudgets) { l.Budgets = append(l.Budgets, l.Budgets[0]) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e.gh.editList = tt.edit
			if code, out := e.raise("ola", "k1"); code != 409 || !strings.HasSuffix(fmt.Sprint(out["type"]), "/billing_unverified") || len(e.gh.writes) != 0 {
				t.Fatalf("unverified read: %d %v; writes %v", code, out, e.gh.writes)
			}
		})
	}
	e.gh.editList = nil
	e.h.afterList = func() { e.h.now = func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) } }
	if code, out := e.raise("ola", "k1"); code != 409 || !strings.HasSuffix(fmt.Sprint(out["type"]), "/billing_unverified") || len(e.gh.writes) != 0 {
		t.Fatalf("month rolled over: %d %v; writes %v", code, out, e.gh.writes)
	}
}

func TestBudgetRaiseSameKeyRejectsDifferentAmount(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	if code, out := e.raiseAmount("ola", "same", 300); code != 201 || out["budgetUsd"] != float64(450) {
		t.Fatalf("initial raise: %d %v", code, out)
	}
	lists := e.gh.lists
	if code, out := e.raiseAmount("ola", "same", 150); code != 409 || !strings.HasSuffix(fmt.Sprint(out["type"]), "/idempotency_conflict") {
		t.Fatalf("same key with different amount: %d %v", code, out)
	}
	if code, out := e.raiseAmount("ola", "same", 300); code != 200 || out["replayed"] != true || e.gh.lists != lists || len(e.gh.writes) != 1 {
		t.Fatalf("replay: %d %v; lists %d, writes %v", code, out, e.gh.lists, e.gh.writes)
	}
}

func TestBudgetRaiseRefusesExpiredEffectiveBudget(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	for _, edit := range []func(*ghUserBudgets){
		func(l *ghUserBudgets) { l.Budgets[0].ExpiresAt = "2026-11-30" },
		func(l *ghUserBudgets) { l.Effective.ExpiresAt = "2026-11-30T22:59:59Z" },
	} {
		e.gh.editList = edit
		if code, out := e.raise("ola", "expired"); code != 409 || !strings.HasSuffix(fmt.Sprint(out["type"]), "/billing_unverified") {
			t.Fatalf("expired effective budget: %d %v", code, out)
		}
		if len(e.gh.writes) != 0 || e.count("SELECT count(*) FROM budget_raises") != 0 {
			t.Fatal("an expired effective budget must not be reserved or written")
		}
	}
}

func TestBudgetRaiseRejectsWrongLoginOnReadBack(t *testing.T) {
	for _, test := range []struct {
		name     string
		edit     func(*ghUserBudgets)
		lostPOST bool
		want     int
	}{
		{"response", func(l *ghUserBudgets) { l.User = "kari" }, false, 502},
		{"entry", func(l *ghUserBudgets) { l.Budgets[1].User = "kari" }, false, 502},
		{"recovery after lost response", func(l *ghUserBudgets) { l.Budgets[1].User = "kari" }, true, 502},
		{"case insensitive", func(l *ghUserBudgets) { l.User, l.Budgets[1].User = "OLA", "oLa" }, false, 201},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.profile("ola")
			e.gh.dropPOST = test.lostPOST
			e.gh.editList = func(l *ghUserBudgets) {
				if len(l.Budgets) > 1 {
					test.edit(l)
				}
			}
			code, out := e.raise("ola", "read-back")
			if test.want == 201 {
				if code != test.want || out["raise"].(map[string]any)["status"] != "applied" {
					t.Fatalf("case-insensitive login: %d %v", code, out)
				}
				return
			}
			if code != test.want || out["raise"].(map[string]any)["status"] != "pending" || out["detail"] != "GitHub budget list login does not match the requested user" {
				t.Fatalf("wrong login read-back: %d %v", code, out)
			}
			if test.lostPOST && e.count("SELECT count(*) FROM budget_github") != 0 {
				t.Fatal("recovery must not adopt a budget returned for another login")
			}
		})
	}
}

func TestBudgetRaiseInvalidPolicyAtStartup(t *testing.T) {
	t.Setenv("BUDGET_RAISE_AMOUNTS_USD", "150,150")
	if h, err := NewBudgetRaiseHandlersFromConfig(&config.Config{BudgetTimeZone: "Europe/Oslo"}, nil, nil); h != nil || !errors.Is(err, ErrInvalidRaisePolicy) {
		t.Fatalf("started with duplicate amounts: handlers present %t, error %v", h != nil, err)
	}
}

func TestBudgetHistoryUsesOnBehalfOfIdentity(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	for _, login := range []string{"ola", "kari"} {
		e.profile(login)
		if code, out := e.raise(login, login); code != 201 {
			t.Fatalf("seed raise: %d %v", code, out)
		}
	}
	e.exec(`UPDATE budget_raises SET category = 'testing' WHERE github_login = 'kari'`)
	chain := auth.NewIdentityResolverChain(auth.NewOnBehalfOfIdentityResolver(map[string]bool{"copilot-cli": true}))
	mux := newRaiseRouter(chain, e.h)
	const historyPath = "/api/v1/copilot/budget/raises"
	for _, tt := range []struct {
		path string
		code int
	}{
		{historyPath + "?username=kari&githubLogin=kari", 200},
		{historyPath + "/kari", 404},
	} {
		req := httptest.NewRequest(http.MethodGet, tt.path, nil)
		req.SetPathValue("username", "kari")
		req.Header.Set("X-On-Behalf-Of", "ola")
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{AZP: "copilot-cli", Idtyp: "app"}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != tt.code {
			t.Fatalf("%s: %d %s", tt.path, rec.Code, rec.Body)
		}
		if tt.code == http.StatusOK {
			var out struct{ Raises []raiseView }
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Raises) != 1 || out.Raises[0].Category != "koding" {
				t.Fatalf("expected only the raise belonging to the header identity: %s (%v)", rec.Body, err)
			}
		}
	}
}

func TestBudgetReadRoutesByIdentity(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	for _, status := range []string{"pending", "applied", "failed", "dry_run", "expired"} {
		e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, category, team_id, expected_value, status)
			VALUES ('ola', $1, '2026-12-01', 150, 'koding', 'team-b', 'spare_tid', $1)`, status)
	}
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, category, team_id, expected_value, status)
		VALUES ('kari', 'other-user', '2026-12-01', 150, 'koding', 'team-b', 'spare_tid', 'applied'),
		       ('ola', 'other-month', '2026-11-01', 150, 'koding', 'team-b', 'spare_tid', 'applied')`)
	e.exec(`UPDATE budget_raises SET free_text = 'test note' WHERE github_login = 'ola'`)
	client := &BudgetClient{token: staticToken("test-token"), enterprise: "nav", httpClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got := r.URL.Query().Get("user"); got != "ola" {
			t.Errorf("billing user = %q, want ola", got)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"user":"OLA","effective_budget":{"budget_amount":300,"consumed_amount":50}}`))}, nil
	})}}
	h := NewBudgetHandlers(client, nil)
	h.SetRaises(e.h)
	chain := auth.NewIdentityResolverChain(auth.NewOnBehalfOfIdentityResolver(map[string]bool{"copilot-cli": true}), emailResolver{})
	mux := http.NewServeMux()
	perUser := func(h http.HandlerFunc) http.HandlerFunc { return auth.RequireResolvedIdentity(chain, h) }
	const summaryPath = "/api/v1/copilot/budget"
	mux.HandleFunc("GET "+summaryPath, perUser(h.HandleGetBudget))
	RegisterRaiseRoutes(mux, e.h, perUser)
	for _, tt := range []struct {
		path  string
		count int
	}{{summaryPath, 5}, {summaryPath + "/raises", 6}} {
		for _, delegated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/delegated=%t", tt.path, delegated), func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, tt.path+"?user=kari", nil)
				user := &auth.User{Email: "ola@nav.no"}
				if delegated {
					req.Header.Set("X-On-Behalf-Of", "ola")
					user = &auth.User{AZP: "copilot-cli", Idtyp: "app"}
				}
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, user)))
				var out struct {
					Raises     []map[string]any
					RaisesLeft *int
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || len(out.Raises) != tt.count {
					t.Fatalf("expected %d raises, got %d %s (%v)", tt.count, rec.Code, rec.Body, err)
				}
				if tt.path == summaryPath && out.RaisesLeft != nil {
					t.Errorf("wanted unknown capacity while a raise is pending, got %s", rec.Body)
				}
				allowed := []string{"createdAt", "month", "amountUsd", "category", "status", "adminOverride"}
				for _, raise := range out.Raises {
					for _, key := range allowed {
						if _, present := raise[key]; !present {
							t.Errorf("missing allowed field %s in %v", key, raise)
						}
					}
					if delegated {
						if len(raise) != len(allowed) {
							t.Errorf("unexpected fields in delegated raise: %v", raise)
						}
					} else if raise["freeText"] != "test note" || raise["teamId"] != "team-b" || raise["expectedValue"] != "spare_tid" || raise["id"] == nil || raise["id"] == "" {
						t.Errorf("missing SAML raise details: %v", raise)
					}
				}
			})
		}
	}
}

func TestBudgetGetAndPostAgreeOnRaisesLeft(t *testing.T) {
	for _, tt := range []struct{ defaultUSD, before, after int }{{600, 1, 0}, {450, 2, 1}} {
		t.Run(fmt.Sprint(tt.defaultUSD), func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.gh.defaultUSD = tt.defaultUSD
			e.profile("ola")
			client := NewBudgetClient(staticToken("test-token"), "nav")
			client.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"user":"OLA","effective_budget":{}}`))}, nil
			})}
			h := NewBudgetHandlers(client, nil)
			h.SetRaises(e.h)
			get := func(want int) {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/budget", nil)
				req = req.WithContext(context.WithValue(req.Context(), auth.ResolvedIdentityContextKey, &auth.ResolvedIdentity{GitHubUsername: "ola"}))
				rec := httptest.NewRecorder()
				h.HandleGetBudget(rec, req)
				var out struct{ RaisesLeft *int }
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || out.RaisesLeft == nil || *out.RaisesLeft != want {
					t.Fatalf("GET: got %d %s (%v), want raisesLeft %d", rec.Code, rec.Body, err, want)
				}
			}
			get(tt.before)
			if code, out := e.raise("ola", "k1"); code != http.StatusCreated || out["raisesLeft"] != float64(tt.after) {
				t.Fatalf("POST: got %d %v, want raisesLeft %d", code, out, tt.after)
			}
			get(tt.after)
		})
	}
}

func TestMonthRaisesKeepsHistoryWhenIneligible(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, category, team_id, expected_value, status)
		VALUES ('ola', 'k1', '2026-12-01', 150, 'koding', 'team-b', 'spare_tid', 'applied')`)
	for _, tt := range []struct {
		name    string
		mode    string
		seats   fakeSeats
		budgets []ghBudget
	}{
		{name: "writes off", mode: "off"},
		{name: "foreign budget", mode: "on", budgets: []ghBudget{{ID: "theirs", BudgetScope: "user"}}},
		{name: "no licence", mode: "on", seats: fakeSeats{none: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e.h.mode = tt.mode
			e.h.seats = tt.seats
			e.gh.mu.Lock()
			e.gh.budgets["ola"] = tt.budgets
			e.gh.mu.Unlock()
			raises, left, err := e.h.monthRaises(t.Context(), "ola", e.h.budgetMonth())
			if err != nil || left.Reason == "" || len(raises) != 1 {
				t.Fatalf("want history and unknown count, got %v, %v, %v", raises, left, err)
			}
		})
	}
}

func TestBudgetRaiseOwnBudgetUntouched(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.budgets["ola"] = []ghBudget{{ID: "theirs", BudgetScope: "user", Amount: 1000}}
	if code, out := e.raise("ola", "k1"); code != 409 || !strings.HasSuffix(out["type"].(string), "own_budget") {
		t.Fatalf("own budget: %d %v", code, out)
	}
	t.Setenv(auth.AdminGroupEnv, "admins")
	if code, _ := e.do("POST", "/api/v1/copilot/budget/admin/override", "boss", "a1", `{"githubLogin":"ola"}`, "admins"); code != 409 {
		t.Fatalf("admin override must not touch a foreign budget either: %d", code)
	}
	if len(e.gh.writes) != 0 || e.count("SELECT count(*) FROM budget_raises") != 0 {
		t.Errorf("nothing may be written: %v", e.gh.writes)
	}
}

func TestBudgetRaiseDryRunNotCounted(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.h.mode = "dry_run"
	e.profile("ola")
	for i := range 6 {
		if code, out := e.raise("ola", fmt.Sprint("k", i)); code != 201 || out["dryRun"] != true {
			t.Fatalf("dry run %d: %d %v", i, code, out)
		}
	}
	if len(e.gh.writes) != 0 {
		t.Errorf("dry run wrote to GitHub: %v", e.gh.writes)
	}
	if n := e.count("SELECT count(*) FROM budget_audit WHERE dry_run AND github_status IS NULL"); n != 6 {
		t.Errorf("dry-run audit rows: %d", n)
	}
}

func TestBudgetRaiseGitHubFailureIsVisible(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.failNext = 422 // a refusal: GitHub did not create anything
	code, out := e.raise("ola", "k1")
	if code != 502 || out["raise"].(map[string]any)["status"] != "failed" {
		t.Fatalf("failed write: %d %v", code, out)
	}
	if n := e.count("SELECT count(*) FROM budget_audit WHERE github_status = 422"); n != 1 {
		t.Errorf("audit of failed call: %d", n)
	}
	// A failed attempt is recorded but does not add money.
	if code, out = e.raise("ola", "k2"); code != 201 || out["budgetUsd"] != float64(300) {
		t.Fatalf("raise after failure: %d %v", code, out)
	}
}

func TestBudgetRaiseConcurrentGivesOneStepEach(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	var wg sync.WaitGroup
	codes := make(chan int, 8)
	for i := range 8 {
		key := fmt.Sprint("k", i%4) // every key sent twice
		wg.Go(func() { c, _ := e.raise("ola", key); codes <- c })
	}
	wg.Wait()
	close(codes)
	created := 0
	for c := range codes {
		if c == 201 {
			created++
		}
	}
	if created != 4 || e.count("SELECT count(*) FROM budget_raises") != 4 || e.gh.budgets["ola"][0].Amount != 750 || len(e.gh.budgets["ola"]) != 1 {
		t.Errorf("created=%d budgets=%+v", created, e.gh.budgets["ola"])
	}
}

func TestBudgetAdminOverride(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	for i := range 4 {
		e.raise("ola", fmt.Sprint("k", i))
	}
	t.Setenv(auth.AdminGroupEnv, "")
	if code, _ := e.do("POST", "/api/v1/copilot/budget/admin/override", "boss", "a1", `{"githubLogin":"ola"}`, "admins"); code != 404 {
		t.Fatalf("unset admin group must fail closed: %d", code)
	}
	t.Setenv(auth.AdminGroupEnv, "admins")
	if code, _ := e.do("POST", "/api/v1/copilot/budget/admin/override", "ola", "a1", `{"githubLogin":"ola"}`); code != 404 {
		t.Fatalf("non-admin: %d", code)
	}
	code, out := e.do("POST", "/api/v1/copilot/budget/admin/override", "boss", "a1", `{"githubLogin":"ola"}`, "admins")
	if code != 201 || out["budgetUsd"] != float64(900) {
		t.Fatalf("override: %d %v", code, out)
	}
	if n := e.count("SELECT count(*) FROM budget_audit WHERE action = 'admin_override' AND actor = 'boss'"); n != 1 {
		t.Errorf("override audit: %d", n)
	}
}

func TestBudgetRaiseTrustBoundaries(t *testing.T) {
	dsn := openBudgetTestDB(t)
	e := newBudgetEnv(t, dsn)
	e.profile("ola")

	// Only amountUsd is accepted; remaining always comes from GitHub.
	if code, _ := e.do("POST", "/api/v1/copilot/budget/raises", "ola", "k1", `{"amountUsd":150,"category":"koding","expectedValue":"spare_tid","remainingCents":0}`); code != 400 {
		t.Errorf("client amount: %d", code)
	}
	for _, body := range []string{
		`{"amountUsd":150.5,"category":"koding","expectedValue":"spare_tid"}`,
		`{"amountUsd":"150","category":"koding","expectedValue":"spare_tid"}`,
	} {
		if code, _ := e.do("POST", "/api/v1/copilot/budget/raises", "ola", "invalid-amount", body); code != 400 {
			t.Errorf("invalid amount body %s: %d", body, code)
		}
	}
	// Identity never from body or query.
	if code, _ := e.do("POST", "/api/v1/copilot/budget/raises?user=kari", "ola", "k2", `{"amountUsd":150,"category":"koding","expectedValue":"spare_tid","githubLogin":"kari"}`); code != 400 {
		t.Errorf("login in body: %d", code)
	}
	if code, _ := e.do("POST", "/api/v1/copilot/budget/raises?user=kari", "ola", "k3", `{"amountUsd":150,"category":"koding","expectedValue":"spare_tid"}`); code != 201 || len(e.gh.budgets["kari"]) != 0 {
		t.Errorf("query user must be ignored: %d %v", code, e.gh.budgets)
	}
	// Missing idempotency key, unknown category, unknown team, long free text.
	for _, c := range []struct{ key, body string }{
		{"", `{"amountUsd":150,"category":"koding","expectedValue":"spare_tid"}`},
		{"k4", `{"amountUsd":150,"category":"x","expectedValue":"spare_tid"}`},
		{"k4b", `{"amountUsd":150,"category":"koding","expectedValue":"spare_tid","teamId":"nope"}`},
		{"k5", `{"amountUsd":150,"category":"koding","expectedValue":"spare_tid","freeText":"` + strings.Repeat("ø", 501) + `"}`},
	} {
		if code, _ := e.do("POST", "/api/v1/copilot/budget/raises", "ola", c.key, c.body); code != 400 {
			t.Errorf("%s: %d", c.body[:30], code)
		}
	}

	// Free text never logged.
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	e.raise("ola", "k6")
	e.h.mode = "dry_run"
	e.raise("ola", "k7")
	e.gh.failNext = 500
	e.h.mode = "on"
	e.raise("ola", "k8")
	slog.SetDefault(prev)
	if strings.Contains(buf.String(), "HEMMELIG") {
		t.Errorf("free text reached the log: %s", buf.String())
	}

	// Rate limit.
	e.h.limiter = &loginLimiter{per: budgetRatePerMin, window: time.Minute, seen: map[string]*loginWindow{}}
	for range budgetRatePerMin + 5 {
		if code, _ := e.do("GET", "/api/v1/copilot/budget/options", "ola", "", ""); code != 200 {
			t.Fatalf("reads must not be rate limited: %d", code)
		}
	}
	last := 0
	for range budgetRatePerMin + 1 {
		last, _ = e.do("PUT", "/api/v1/copilot/budget/profile", "ola", "", `{"teamId":"annet","role":"utvikler"}`)
	}
	if last != 429 {
		t.Errorf("rate limit on writes: %d", last)
	}
	// Control characters in free text: 400, not a database error.
	e.h.limiter = &loginLimiter{per: 1000, window: time.Minute, seen: map[string]*loginWindow{}}
	for _, ft := range []string{`a\u0000b`, `a\u0007b`} {
		if code, _ := e.do("POST", "/api/v1/copilot/budget/raises", "ola", "kz"+ft, `{"amountUsd":150,"category":"koding","expectedValue":"spare_tid","freeText":"`+ft+`"}`); code != 400 {
			t.Errorf("free text %q: %d", ft, code)
		}
	}
}

func TestBudgetRaiseLicenceAndOpen(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.h.seats = fakeSeats{none: true}
	if code, _ := e.raise("ola", "k1"); code != 403 {
		t.Errorf("no licence: %d", code)
	}
	e.h.seats = fakeSeats{err: fmt.Errorf("down")}
	if code, _ := e.raise("ola", "k1"); code != 503 {
		t.Errorf("licence lookup down: %d", code)
	}
	e.h.seats = fakeSeats{}
	e.h.open = false
	if code, _ := e.raise("ola", "k1"); code != 409 {
		t.Errorf("not open: %d", code)
	}
	e.h.testUsers = map[string]bool{"ola": true}
	if code, _ := e.raise("ola", "k1"); code != 201 {
		t.Errorf("test user while closed: %d", code)
	}

	// With a working database: no token or unknown BUDGET_WRITES writes nothing.
	rows, writes := e.count("SELECT count(*) FROM budget_raises"), len(e.gh.writes)
	w := e.h.writer
	e.h.writer = nil
	if code, _ := e.raise("ola", "k2"); code != 503 {
		t.Errorf("raise without token: %d", code)
	}
	e.h.writer = w
	e.h.mode = config.ParseBudgetWrites("yes")
	if code, _ := e.raise("ola", "k3"); code != 503 {
		t.Errorf("unknown BUDGET_WRITES must be off: %d", code)
	}
	if e.count("SELECT count(*) FROM budget_raises") != rows || len(e.gh.writes) != writes {
		t.Errorf("503 paths wrote something")
	}
}

// Runs without Postgres: these must fail closed with 503 and write nothing.
func TestBudgetRaiseUnavailable(t *testing.T) {
	e := newBudgetEnv(t, "postgres://x:y@127.0.0.1:1/none?sslmode=disable&connect_timeout=1")
	if code, _ := e.do("GET", "/api/v1/copilot/budget/profile", "ola", "", ""); code != 503 {
		t.Errorf("profile with Postgres down: %d", code)
	}
	if code, _ := e.do("GET", "/api/v1/copilot/budget/options", "ola", "", ""); code != 200 {
		t.Errorf("options need no database: %d", code)
	}
	if code, _ := e.raise("ola", "k1"); code != 503 {
		t.Errorf("raise with Postgres down: %d", code)
	}
	e.h.mode = config.ParseBudgetWrites("yes")
	if code, _ := e.raise("ola", "k1"); code != 503 {
		t.Errorf("unknown BUDGET_WRITES must be off: %d", code)
	}
	if len(e.gh.writes) != 0 {
		t.Errorf("GitHub written: %v", e.gh.writes)
	}
	// Not configured at all: own 503, the router still builds.
	r := newRaiseRouter(auth.NewIdentityResolverChain(emailResolver{}), nil)
	req := httptest.NewRequest("GET", "/api/v1/copilot/budget/profile", nil)
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Email: "ola@nav.no"}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 503 {
		t.Errorf("unconfigured: %d", rec.Code)
	}
}

func TestBudgetMonthBoundaryOslo(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.h.now = func() time.Time { return time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC) } // 00:30 1 Dec in Oslo
	if code, out := e.raise("ola", "k1"); code != 201 || out["expiresAt"] != "2027-01-01" || out["raise"].(map[string]any)["month"] != "2026-12-01" {
		t.Fatalf("boundary: %d %v", code, out)
	}
}

func TestBudgetRaiseOrphanReplaced(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	if code, _ := e.raise("ola", "k1"); code != 201 {
		t.Fatal(code)
	}
	e.gh.budgets["ola"] = nil // an admin deleted our budget in GitHub
	if code, out := e.raise("ola", "k2"); code != 201 || out["budgetUsd"] != float64(300) {
		t.Fatalf("raise after our budget vanished: %d %v", code, out)
	}
	if code, out := e.raise("ola", "k3"); code != 201 {
		t.Fatalf("next raise must patch the new budget, not see own_budget: %d %v", code, out)
	}
	if got := strings.Join(e.gh.writes, ","); got != "POST,POST,PATCH b2" {
		t.Errorf("writes: %s", got)
	}
	if n := e.count("SELECT count(*) FROM budget_audit WHERE action = 'expire_delete' AND github_budget_id = 'b1'"); n != 1 {
		t.Errorf("gone budget audited: %d", n)
	}
}

func TestBudgetRaiseClientDisconnectStillRecorded(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.postWait = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/api/v1/copilot/budget/raises", strings.NewReader(`{"amountUsd":150,"category":"koding","expectedValue":"spare_tid"}`))
	req.Header.Set("Idempotency-Key", "k1")
	req = req.WithContext(context.WithValue(ctx, auth.UserContextKey, &auth.User{Email: "ola@nav.no"}))
	done := make(chan struct{})
	go func() { e.router.ServeHTTP(httptest.NewRecorder(), req); close(done) }()
	for e.count("SELECT count(*) FROM budget_raises") == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	cancel() // the client hangs up while GitHub is creating the budget
	time.Sleep(20 * time.Millisecond)
	close(e.gh.postWait)
	<-done
	if n := e.count("SELECT count(*) FROM budget_raises WHERE status = 'applied'"); n != 1 {
		t.Errorf("raise must finish after a disconnect: applied=%d", n)
	}
	if n := e.count("SELECT count(*) FROM budget_github WHERE github_budget_id = 'b1'"); n != 1 {
		t.Errorf("budget ID must be recorded: %d", n)
	}
}

func TestBudgetRaiseLostResponseAdopted(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.dropPOST = true
	if code, out := e.raise("ola", "k1"); code != 201 {
		t.Fatalf("lost create response must adopt the matching budget: %d %v", code, out)
	}
	if code, _ := e.raise("ola", "k2"); code != 201 {
		t.Fatalf("next raise: %d", code)
	}
}

func TestBudgetRaisePendingRows(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	pool, _ := e.h.store.get(context.Background())
	ins := `INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
		VALUES ('ola', $1, '2026-12-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - $2::interval)`
	if _, err := pool.Exec(context.Background(), ins, "fresh", "0s"); err != nil {
		t.Fatal(err)
	}
	if code, out := e.raise("ola", "k1"); code != 409 || !strings.HasSuffix(out["type"].(string), "raise_in_progress") {
		t.Fatalf("fresh pending: %d %v", code, out)
	}
	// The process died after GitHub created the budget: stale pending row,
	// unrecorded budget with exactly our amount and expiry. Adopt, do not lock out.
	if _, err := pool.Exec(context.Background(), "UPDATE budget_raises SET created_at = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	e.gh.budgets["ola"] = []ghBudget{{ID: "lost", BudgetScope: "user", BudgetType: "BundlePricing", SKU: "ai_credits", Amount: 300, ExpiresAt: "2027-01-01"}}
	if code, out := e.raise("ola", "k2"); code != 201 || out["budgetUsd"] != float64(450) {
		t.Fatalf("stale pending: %d %v", code, out)
	}
	if got := strings.Join(e.gh.writes, ","); got != "PATCH lost" {
		t.Errorf("writes: %s", got)
	}
	if n := e.count("SELECT count(*) FROM budget_raises WHERE idempotency_key = 'fresh' AND status = 'failed'"); n != 1 {
		t.Errorf("stale row reconciled: %d", n)
	}
}

func TestBudgetRaiseVerifyExpiry(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.noExpiry = true
	if code, out := e.raise("ola", "k1"); code != 502 || out["raise"].(map[string]any)["status"] != "failed" {
		t.Fatalf("budget without our expiry must not be applied: %d %v", code, out)
	}
}

func TestBudgetRaiseListGuards(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.nextPage = true
	if code, _ := e.raise("ola", "k1"); code != 409 {
		t.Errorf("multi-page list: %d", code)
	}
	e.gh.nextPage = false
	e.gh.budgets["ola"] = []ghBudget{{ID: "org", BudgetScope: "organization", Amount: 900}}
	if code, _ := e.raise("ola", "k2"); code != 409 {
		t.Errorf("unknown scope must count as foreign: %d", code)
	}
	// The writer itself refuses an ID that is not in budget_github.
	if _, err := e.h.writer.patchOwnBudget(context.Background(), "org", 1, time.Now()); err == nil {
		t.Error("PATCH on a foreign ID must be refused")
	}
	if len(e.gh.writes) != 0 {
		t.Errorf("writes: %v", e.gh.writes)
	}
}

func TestBudgetRaiseDryRunWithoutBillingRead(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.h.writer, e.h.mode = nil, "dry_run"
	e.profile("kari")
	if code, out := e.raise("kari", "d1"); code != 409 || !strings.HasSuffix(out["type"].(string), "billing_unverified") {
		t.Fatalf("dry run without a billing read: %d %v", code, out)
	}
	if e.count("SELECT count(*) FROM budget_audit WHERE dry_run AND reason = 'billing_unverified'") != 1 || e.count("SELECT count(*) FROM budget_raises") != 0 || len(e.gh.writes) != 0 {
		t.Fatal("unverified dry run must audit without reserving or writing")
	}
}

// A Postgres that accepts TCP and never answers must not slow GET /budget.
func TestBudgetStoreHangingPostgres(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		var held []net.Conn // accepted, never answered
		for {
			c, err := ln.Accept()
			if err != nil {
				for _, c := range held {
					_ = c.Close()
				}
				return
			}
			held = append(held, c)
		}
	}()
	h, err := newBudgetRaiseHandlers(&config.Config{BudgetDatabaseURL: "postgres://x:y@" + ln.Addr().String() + "/db?sslmode=disable", BudgetTimeZone: "Europe/Oslo"}, raisePolicy{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { _, _, _ = h.monthRaises(context.Background(), "ola", time.Now()) })
	}
	wg.Wait()
	if d := time.Since(start); d > 2*budgetGetRaisesTimeout {
		t.Errorf("4 concurrent lookups took %v", d)
	}
	start = time.Now()
	if _, _, err := h.monthRaises(context.Background(), "ola", time.Now()); err == nil || time.Since(start) > 100*time.Millisecond {
		t.Errorf("a recent failure must fail fast: %v %v", err, time.Since(start))
	}
}

func TestBudgetWriteBudgetTypeDefault(t *testing.T) {
	t.Setenv("BUDGET_GITHUB_BUDGET_TYPE", "")
	t.Setenv("BUDGET_GITHUB_APP_ID", "")
	if got := config.Load().BudgetGitHubBudgetType; got != "BundlePricing" {
		t.Errorf("default budget_type: %q (every live AI-credit budget lists BundlePricing)", got)
	}
}

// Two replicas share Postgres but not their in-process locks: the advisory
// lock and the pending-row check must still give one step per raise.
func TestBudgetRaiseAcrossReplicas(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	h2, err := newBudgetRaiseHandlers(&config.Config{BudgetDatabaseURL: e.dsn, BudgetWrites: "on", BudgetDefaultUSD: 150, BudgetTimeZone: "Europe/Oslo", BudgetRaisesOpen: true}, e.h.policy, e.h.writer, fakeSeats{})
	if err != nil {
		t.Fatal(err)
	}
	h2.now, h2.limiter.per = e.h.now, 1000
	h2.profiles.SetTeams(e.h.profiles.TeamSource())
	t.Cleanup(func() {
		if h2.store.pool != nil {
			h2.store.pool.Close()
		}
	})
	r2 := newRaiseRouter(auth.NewIdentityResolverChain(emailResolver{}), h2)
	for i := range 20 {
		login := fmt.Sprint("user", i)
		e.profile(login)
		var wg sync.WaitGroup
		for j, router := range []http.Handler{e.router, r2} {
			wg.Go(func() {
				req := httptest.NewRequest("POST", "/api/v1/copilot/budget/raises", strings.NewReader(`{"amountUsd":150,"category":"koding","expectedValue":"spare_tid"}`))
				req.Header.Set("Idempotency-Key", fmt.Sprint("k", j))
				req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Email: login + "@nav.no"}))
				router.ServeHTTP(httptest.NewRecorder(), req)
			})
		}
		wg.Wait()
		applied := e.count("SELECT count(*) FROM budget_raises WHERE github_login = $1 AND status = 'applied'", login)
		e.gh.mu.Lock()
		bs := e.gh.budgets[login]
		e.gh.mu.Unlock()
		if len(bs) != 1 || int(bs[0].Amount) != 150+150*applied {
			t.Fatalf("%s: %d applied but GitHub has %+v", login, applied, bs)
		}
	}
}

func (e *budgetEnv) exec(sql string, args ...any) {
	e.t.Helper()
	pool, err := e.h.store.get(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

// GitHub created the budget but we could not store its ID: the raise stays
// pending, and once the database is back the next raise adopts it.
func TestBudgetRaiseUnknownOutcomeStaysPending(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.exec(`CREATE FUNCTION fail_insert() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'down'; END $$ LANGUAGE plpgsql`)
	e.exec(`CREATE TRIGGER fail_budget_github BEFORE INSERT ON budget_github FOR EACH ROW EXECUTE FUNCTION fail_insert()`)
	if code, out := e.raise("ola", "k1"); code != 502 || out["raise"].(map[string]any)["status"] != "pending" {
		t.Fatalf("unrecorded create: %d %v", code, out)
	}
	e.exec("DROP TRIGGER fail_budget_github ON budget_github")
	e.exec("UPDATE budget_raises SET created_at = now() - interval '1 hour'")
	if code, out := e.raise("ola", "k2"); code != 201 || out["budgetUsd"] != float64(450) {
		t.Fatalf("after recovery: %d %v", code, out)
	}
	if got := strings.Join(e.gh.writes, ","); got != "POST,PATCH b1" {
		t.Errorf("writes: %s", got)
	}
}

func TestBudgetRaiseLostResponseListDown(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.dropPOST = true
	// The pre-raise list works; the reconciliation list after the lost POST fails.
	e.h.afterList = func() { e.gh.mu.Lock(); e.gh.failList = 1; e.gh.mu.Unlock() }
	if code, out := e.raise("ola", "k1"); code != 502 || out["raise"].(map[string]any)["status"] != "pending" {
		t.Fatalf("lost response, lookup down: %d %v", code, out)
	}
	e.h.afterList = nil
	e.exec("UPDATE budget_raises SET created_at = now() - interval '1 hour'")
	if code, _ := e.raise("ola", "k2"); code != 201 {
		t.Fatalf("next raise must adopt: %d", code)
	}
}

// Replica B lists GitHub, then replica A completes a raise, then B reserves.
// B must notice its list is stale and not treat A's budget as gone.
func TestBudgetRaiseStaleListAcrossReplicas(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.consumed = json.RawMessage(`1`)
	h2, err := newBudgetRaiseHandlers(&config.Config{BudgetDatabaseURL: e.dsn, BudgetWrites: "on", BudgetDefaultUSD: 150, BudgetTimeZone: "Europe/Oslo", BudgetRaisesOpen: true}, e.h.policy, e.h.writer, fakeSeats{})
	if err != nil {
		t.Fatal(err)
	}
	h2.now = e.h.now
	h2.profiles.SetTeams(e.h.profiles.TeamSource())
	t.Cleanup(func() {
		if h2.store.pool != nil {
			h2.store.pool.Close()
		}
	})
	reached, release := make(chan struct{}), make(chan struct{})
	h2.afterList = func() {
		h2.afterList = nil // only the first attempt waits
		close(reached)
		<-release
	}
	r2 := newRaiseRouter(auth.NewIdentityResolverChain(emailResolver{}), h2)
	done := make(chan int)
	go func() {
		req := httptest.NewRequest("POST", "/api/v1/copilot/budget/raises", strings.NewReader(`{"amountUsd":150,"category":"koding","expectedValue":"spare_tid"}`))
		req.Header.Set("Idempotency-Key", "b")
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Email: "ola@nav.no"}))
		rec := httptest.NewRecorder()
		r2.ServeHTTP(rec, req)
		done <- rec.Code
	}()
	<-reached
	if code, _ := e.raise("ola", "a"); code != 201 {
		t.Fatalf("replica A: %d", code)
	}
	close(release)
	if code := <-done; code != 409 {
		t.Fatalf("replica B: %d", code)
	}
	if got := strings.Join(e.gh.writes, ","); got != "POST" || len(e.gh.budgets["ola"]) != 1 {
		t.Errorf("writes %s, budgets %+v", got, e.gh.budgets["ola"])
	}
}

func TestBudgetRaiseAdoptionIsStrict(t *testing.T) {
	for name, b := range map[string]ghBudget{
		"organization scope": {ID: "x", BudgetScope: "organization", BudgetType: "BundlePricing", SKU: "ai_credits", Amount: 300, ExpiresAt: "2027-01-01"},
		"other type":         {ID: "x", BudgetScope: "user", BudgetType: "SkuPricing", SKU: "ai_credits", Amount: 300, ExpiresAt: "2027-01-01"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.profile("ola")
			e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
				VALUES ('ola', 'old', '2026-12-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - interval '1 hour')`)
			e.gh.budgets["ola"] = []ghBudget{b}
			if code, _ := e.raise("ola", "k1"); code != 409 || len(e.gh.writes) != 0 {
				t.Errorf("must not adopt: %d %v", code, e.gh.writes)
			}
		})
	}
}

func TestBudgetRaiseStalePendingFromLastMonth(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
		VALUES ('ola', 'nov', '2026-11-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - interval '1 hour')`)
	e.gh.budgets["ola"] = []ghBudget{{ID: "nov", BudgetScope: "user", BudgetType: "BundlePricing", SKU: "ai_credits", Amount: 300, ExpiresAt: "2026-12-01"}}
	e.gh.editList = func(l *ghUserBudgets) {
		if l.Budgets[1].ExpiresAt == "2026-12-01" {
			l.Effective = &ghEffectiveBudget{ID: "shared", BudgetAmount: json.RawMessage(`150`), ConsumedAmount: json.RawMessage(`150`)}
		}
	}
	if code, out := e.raise("ola", "k1"); code != 201 {
		t.Fatalf("last month's stale create must be adopted: %d %v", code, out)
	}
	if got := strings.Join(e.gh.writes, ","); got != "PATCH nov" {
		t.Errorf("writes: %s", got)
	}
}

func TestBudgetRaiseReadBackExact(t *testing.T) {
	for name, set := range map[string]func(*fakeGitHub){
		"amount 300.9": func(f *fakeGitHub) { f.skew = 0.9 },
		"no SKU":       func(f *fakeGitHub) { f.noSKU = true },
	} {
		t.Run(name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.profile("ola")
			set(e.gh)
			if code, out := e.raise("ola", "k1"); code != 502 || out["raise"].(map[string]any)["status"] != "failed" {
				t.Errorf("must not be applied: %d %v", code, out)
			}
		})
	}
}

func TestBudgetRaiseVerifyRetrySchedule(t *testing.T) {
	h, err := newBudgetRaiseHandlers(&config.Config{BudgetTimeZone: "Europe/Oslo"}, raisePolicy{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	if !slices.Equal(h.verifyRetryDelays, want) {
		t.Fatalf("verify retry delays = %v, want %v", h.verifyRetryDelays, want)
	}
}

func TestBudgetRaiseReadBackMissing(t *testing.T) {
	for _, tc := range []struct {
		name      string
		hideLists int
		code      int
		status    string
	}{
		{"listed on second attempt", 1, http.StatusCreated, "applied"},
		{"missing through retries", 4, http.StatusBadGateway, "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.profile("ola")
			e.h.verifyRetryDelays = []time.Duration{0, 0, 0}
			e.gh.hideLists = tc.hideLists
			code, out := e.raise("ola", "k1")
			raise, _ := out["raise"].(map[string]any)
			if code != tc.code || raise["status"] != tc.status {
				t.Fatalf("want %d %s, got %d %v", tc.code, tc.status, code, out)
			}
			e.gh.mu.Lock()
			remaining, writes := e.gh.hideLists, len(e.gh.writes)
			e.gh.mu.Unlock()
			if remaining != 0 || writes != 1 {
				t.Errorf("remaining hidden lists = %d, writes = %d; want 0, 1", remaining, writes)
			}
			if n := e.count("SELECT count(*) FROM budget_raises WHERE status = $1", tc.status); n != 1 {
				t.Errorf("want one %s raise, got %d", tc.status, n)
			}
			if tc.status == "pending" {
				e.exec("UPDATE budget_raises SET created_at = now() - interval '3 minutes'")
				if code, out := e.raise("ola", "k1"); code != 200 || out["raise"].(map[string]any)["status"] != "failed" {
					t.Errorf("a later list cannot confirm the write, got %d %v", code, out)
				}
			}
		})
	}
}

// TestBudgetRaiseReadBackLagging: GitHub's list can still show the budget as it
// was before a PATCH that returned 200. That is retried like a missing ID and
// ends unknown, never failed or applied. Any other value fails at once.
func TestBudgetRaiseReadBackLagging(t *testing.T) {
	for _, tc := range []struct {
		name       string
		staleLists int
		skew       float64
		code       int
		status     string
		lists      int // list calls in the read-back
	}{
		{"old amount, then new", 1, 0, http.StatusCreated, "applied", 2},
		{"old amount through retries", 4, 0, http.StatusBadGateway, "pending", 4},
		{"neither old nor new", 0, 0.9, http.StatusBadGateway, "failed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.profile("ola")
			e.h.verifyRetryDelays = []time.Duration{0, 0, 0}
			e.gh.defaultUSD = 100
			if code, out := e.raise("ola", "k1"); code != http.StatusCreated {
				t.Fatalf("first raise: %d %v", code, out)
			}
			e.gh.mu.Lock()
			before := e.gh.budgets["ola"][0]
			e.gh.staleLists, e.gh.skew = tc.staleLists, tc.skew
			listsBefore := e.gh.lists
			e.gh.mu.Unlock()

			code, out := e.raise("ola", "k2")
			raise, _ := out["raise"].(map[string]any)
			if code != tc.code || raise["status"] != tc.status {
				t.Fatalf("want %d %s, got %d %v", tc.code, tc.status, code, out)
			}
			e.gh.mu.Lock()
			writes, lists, left := strings.Join(e.gh.writes, ","), e.gh.lists-listsBefore, e.gh.staleLists
			e.gh.mu.Unlock()
			if writes != "POST,PATCH "+before.ID {
				t.Errorf("writes = %s", writes)
			}
			// One list before the write, the rest are read-back attempts.
			if lists-1 != tc.lists || left != 0 {
				t.Errorf("read-back lists = %d, stale lists left = %d; want %d, 0", lists-1, left, tc.lists)
			}
			if n := e.count(`SELECT count(*) FROM budget_audit a JOIN budget_raises r ON r.id = a.raise_id
				WHERE r.idempotency_key = 'k2' AND r.status = $1 AND a.github_status = 200 AND a.github_budget_id = $2`, tc.status, before.ID); n != 1 {
				t.Errorf("want the raise %s with an audit row for PATCH 200 on %s, got %d", tc.status, before.ID, n)
			}
			if tc.status == "pending" {
				// Reconciliation settles it; a later list never credits it.
				e.exec("UPDATE budget_raises SET created_at = now() - interval '2 hours' WHERE idempotency_key = 'k2'")
				if n, err := e.h.reconcileStuck(context.Background()); err != nil || n != 1 {
					t.Fatalf("reconcileStuck = %d, %v; want 1, nil", n, err)
				}
				if n := e.count("SELECT count(*) FROM budget_raises WHERE idempotency_key = 'k2' AND status = 'failed'"); n != 1 {
					t.Error("reconciled raise must be failed, not applied")
				}
			}
		})
	}
}

func TestBudgetRaiseAuditSurvivesReadBackTimeout(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	if code, out := e.raise("ola", "k1"); code != http.StatusCreated {
		t.Fatalf("first raise: %d %v", code, out)
	}

	e.h.writeTimeout = 500 * time.Millisecond
	e.h.verifyRetryDelays = []time.Duration{time.Hour}
	e.gh.mu.Lock()
	id := e.gh.budgets["ola"][0].ID
	e.gh.staleLists = 2
	e.gh.mu.Unlock()

	code, out := e.raise("ola", "k2")
	raise, _ := out["raise"].(map[string]any)
	if code != http.StatusBadGateway || raise["status"] != "pending" {
		t.Fatalf("want 502 pending, got %d %v", code, out)
	}
	e.gh.mu.Lock()
	left := e.gh.staleLists
	e.gh.mu.Unlock()
	if left != 1 {
		t.Fatalf("stale lists left = %d, want 1 after the first read-back", left)
	}
	if n := e.count(`SELECT count(*) FROM budget_audit a JOIN budget_raises r ON r.id = a.raise_id
		WHERE r.idempotency_key = 'k2' AND r.status = 'pending' AND a.github_status = 200 AND a.github_budget_id = $1`, id); n != 1 {
		t.Errorf("want a pending raise with an audit row for PATCH 200 on %s, got %d", id, n)
	}
}

func TestBudgetReconcileMissingWrittenIDDoesNotAdopt(t *testing.T) {
	for _, tc := range []struct {
		name      string
		removeID  string
		wantOwned int
	}{
		{"ownership ID only", "UPDATE budget_audit SET github_budget_id = NULL WHERE action = 'raise'", 1},
		{"audit ID only", "DELETE FROM budget_github WHERE github_budget_id = 'b1'", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.profile("ola")
			e.h.verifyRetryDelays = []time.Duration{0, 0, 0}
			e.gh.hideLists = 4
			if code, out := e.raise("ola", "k1"); code != 502 || out["raise"].(map[string]any)["status"] != "pending" {
				t.Fatalf("want pending write, got %d %v", code, out)
			}
			e.exec(tc.removeID)
			e.gh.budgets["ola"][0].ID = "foreign"
			e.exec("UPDATE budget_raises SET created_at = now() - interval '3 minutes'")
			if n, err := e.h.reconcileStuck(context.Background()); err != nil || n != 0 {
				t.Errorf("reconcileStuck = %d, %v; want 0, nil", n, err)
			}
			if code, out := e.raise("ola", "k1"); code != 200 || out["raise"].(map[string]any)["status"] != "pending" {
				t.Errorf("same-key retry should remain pending, got %d %v", code, out)
			}
			if code, out := e.raise("ola", "k2"); code != http.StatusConflict || out["type"] != "https://copilot-api.nav.no/errors/raise_in_progress" || len(e.gh.writes) != 1 {
				t.Errorf("want 409 raise_in_progress without another write, got %d %v and writes %v", code, out, e.gh.writes)
			}
			e.exec("UPDATE budget_raises SET created_at = now() - interval '2 hours'")
			if n, err := e.h.reconcileStuck(context.Background()); err != nil || n != 1 {
				t.Errorf("reconcileStuck after cutoff = %d, %v; want 1, nil", n, err)
			}
			if n := e.count("SELECT count(*) FROM budget_raises WHERE status = 'failed'"); n != 1 {
				t.Errorf("failed raises = %d, want 1", n)
			}
			if n := e.count("SELECT count(*) FROM budget_github WHERE github_budget_id = 'b1' AND deleted_at IS NULL"); n != tc.wantOwned {
				t.Errorf("owned budgets with the written ID = %d, want %d", n, tc.wantOwned)
			}
			if n := e.count("SELECT count(*) FROM budget_github WHERE github_budget_id = 'foreign'"); n != 0 {
				t.Error("the matching foreign budget must not be adopted")
			}
		})
	}
}

func TestBudgetRaiseReadBackCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		gh := &fakeGitHub{}
		lists := 0
		h := &BudgetRaiseHandlers{
			verifyRetryDelays: []time.Duration{time.Hour},
			writer: &budgetWriter{
				baseURL:    "https://example.com",
				enterprise: "nav",
				token:      func(context.Context) (string, error) { return "test-token", nil },
				httpClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					lists++
					w := httptest.NewRecorder()
					gh.handler().ServeHTTP(w, r)
					return w.Result(), nil
				})},
			},
		}
		result := make(chan error, 1)
		go func() { result <- h.verify(ctx, "ola", "b1", ghBudget{}, 300, time.Time{}) }()
		synctest.Wait()
		cancel()
		if err := <-result; !errors.Is(err, errReadBackUnavailable) || !errors.Is(err, context.Canceled) {
			t.Fatalf("want canceled read-back to be unknown, got %v", err)
		}
		if lists != 1 {
			t.Errorf("want one list call before cancellation, got %d", lists)
		}
	})
}

func TestBudgetRaiseProfileTeamRevalidated(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")                                               // team-b
	e.h.profiles.SetTeams(fakeTeams{activity: []string{"team-b"}}) // ola is in no team now, team-b only in recent activity
	if code, out := e.do("GET", "/api/v1/copilot/budget/profile", "ola", "", ""); code != 200 || out["teamId"] != "annet" || out["leftTeamId"] != "team-b" {
		t.Errorf("left team must read as annet: %d %v", code, out)
	}
	if code, _ := e.raise("ola", "k1"); code != 201 || e.count("SELECT count(*) FROM budget_raises WHERE team_id = 'annet'") != 1 {
		t.Errorf("left team must raise as annet: %d", code)
	}
}

func TestBudgetRaiseReplayBeforeTeamCheck(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	body := `{"amountUsd":150,"category":"koding","expectedValue":"spare_tid","teamId":"team-b"}`
	if code, _ := e.do("POST", "/api/v1/copilot/budget/raises", "ola", "k1", body); code != 201 {
		t.Fatalf("first raise: %d", code)
	}
	e.h.profiles.SetTeams(fakeTeams{mine: []string{"team-a"}}) // left team-b, then the client retries
	if code, out := e.do("POST", "/api/v1/copilot/budget/raises", "ola", "k1", body); code != 200 || out["replayed"] != true || len(e.gh.writes) != 1 {
		t.Errorf("retry must replay, not fail on team: %d %v writes=%d", code, out, len(e.gh.writes))
	}
}

func TestBudgetRaiseTruncatedCreateIsUnknown(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.truncate = true
	if code, out := e.raise("ola", "k1"); code != 201 {
		t.Fatalf("a 2xx with a cut-off body must be reconciled by listing: %d %v", code, out)
	}
	if code, _ := e.raise("ola", "k2"); code != 201 {
		t.Fatalf("next raise: %d", code)
	}
}

func TestBudgetRaiseAuditIsDurable(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.exec(`CREATE FUNCTION fail_audit() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'down'; END $$ LANGUAGE plpgsql`)
	e.exec(`CREATE TRIGGER fail_audit_insert BEFORE INSERT ON budget_audit FOR EACH ROW EXECUTE FUNCTION fail_audit()`)
	if code, _ := e.raise("ola", "k1"); code != 503 || len(e.gh.writes) != 0 || e.count("SELECT count(*) FROM budget_raises") != 0 {
		t.Fatalf("no audit intent, no write: %d %v", code, e.gh.writes)
	}
	e.exec("DROP TRIGGER fail_audit_insert ON budget_audit")
	e.exec(`CREATE TRIGGER fail_audit_update BEFORE UPDATE ON budget_audit FOR EACH ROW EXECUTE FUNCTION fail_audit()`)
	if code, out := e.raise("ola", "k2"); code != 502 || out["raise"].(map[string]any)["status"] != "pending" {
		t.Fatalf("result not audited must not be applied: %d %v", code, out)
	}
	if n := e.count("SELECT count(*) FROM budget_audit"); n != 1 {
		t.Errorf("the intent row must stay: %d", n)
	}
	// Ownership is recorded, but no durable confirmation survived.
	e.exec("DROP TRIGGER fail_audit_update ON budget_audit")
	e.exec("UPDATE budget_raises SET created_at = now() - interval '1 hour'")
	if code, out := e.raise("ola", "k3"); code != 201 || out["budgetUsd"] != float64(450) {
		t.Fatalf("raise after recovery: %d %v", code, out)
	}
	if n := e.count("SELECT count(*) FROM budget_raises WHERE idempotency_key = 'k2' AND status = 'failed'"); n != 1 {
		t.Error("the raise without a recorded confirmation must not be counted")
	}
	if n := e.count("SELECT count(*) FROM budget_audit WHERE action = 'retry' AND github_budget_id = 'b1'"); n != 1 {
		t.Errorf("recovered outcome audited: %d", n)
	}
}

// A 5xx on create or patch may still have taken effect: pending, then reconciled.
func TestBudgetRaiseServerErrorIsUnknown(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.raise("ola", "k1")
	e.gh.mu.Lock()
	e.gh.failNext = 503
	e.gh.mu.Unlock()
	if code, out := e.raise("ola", "k2"); code != 502 || out["raise"].(map[string]any)["status"] != "pending" {
		t.Fatalf("patch 5xx: %d %v", code, out)
	}
	e.gh.failNext = 0
	e.exec("UPDATE budget_raises SET created_at = now() - interval '1 hour'")
	// GitHub did not apply it (fake left 300): reconciled as failed, counted.
	if code, out := e.raise("ola", "k3"); code != 201 || out["budgetUsd"] != float64(450) {
		t.Fatalf("after reconcile: %d %v", code, out)
	}
	// Read-back unavailable after a successful write: pending, then failed.
	e2 := newBudgetEnv(t, openBudgetTestDB(t))
	e2.profile("kari")
	e2.h.afterList = func() { e2.gh.mu.Lock(); e2.gh.failList = 1; e2.gh.mu.Unlock() }
	if code, out := e2.raise("kari", "k1"); code != 502 || out["raise"].(map[string]any)["status"] != "pending" {
		t.Fatalf("read-back down: %d %v", code, out)
	}
	e2.h.afterList = nil
	e2.exec("UPDATE budget_raises SET created_at = now() - interval '1 hour'")
	e2.raise("kari", "k2")
	if n := e2.count("SELECT count(*) FROM budget_raises WHERE idempotency_key = 'k1' AND status = 'failed'"); n != 1 {
		t.Error("written but unverified raise must reconcile as failed")
	}
}

func TestBudgetRaiseCreateServerErrorIsUnknown(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.failNext = 500
	if code, out := e.raise("ola", "k1"); code != 502 || out["raise"].(map[string]any)["status"] != "pending" {
		t.Fatalf("create 5xx may have created the budget: %d %v", code, out)
	}
}

// #2715: replica A has reserved and is writing; replica B lists GitHub before
// A's create and reserves while A finishes. A's bookkeeping must not slip in
// between B's reads, or B counts A's raise but misses A's budget and creates
// a second one.
func TestBudgetRaiseWriteSerialisedWithReserve(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	h2, err := newBudgetRaiseHandlers(&config.Config{BudgetDatabaseURL: e.dsn, BudgetWrites: "on", BudgetDefaultUSD: 150, BudgetTimeZone: "Europe/Oslo", BudgetRaisesOpen: true}, e.h.policy, e.h.writer, fakeSeats{})
	if err != nil {
		t.Fatal(err)
	}
	h2.now = e.h.now
	h2.profiles.SetTeams(e.h.profiles.TeamSource())
	t.Cleanup(func() {
		if h2.store.pool != nil {
			h2.store.pool.Close()
		}
	})
	r2 := newRaiseRouter(auth.NewIdentityResolverChain(emailResolver{}), h2)
	post := func(router http.Handler, key string) int {
		req := httptest.NewRequest("POST", "/api/v1/copilot/budget/raises", strings.NewReader(`{"amountUsd":150,"category":"koding","expectedValue":"spare_tid"}`))
		req.Header.Set("Idempotency-Key", key)
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Email: "ola@nav.no"}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code
	}

	e.gh.postWait = make(chan struct{}) // A's create waits in GitHub
	aDone := make(chan int)
	go func() { aDone <- post(e.router, "a") }()
	for e.count("SELECT count(*) FROM budget_raises") == 0 {
		time.Sleep(5 * time.Millisecond)
	}

	inReserve, releaseB := make(chan struct{}), make(chan struct{})
	h2.midReserve = func() {
		h2.midReserve = nil
		close(inReserve)
		<-releaseB
	}
	bDone := make(chan int)
	go func() { bDone <- post(r2, "b") }()
	<-inReserve
	close(e.gh.postWait) // A creates, records and finishes, if nothing stops it
	// Release B once A has either finished (broken code) or is waiting on
	// B's advisory lock (fixed code); no timing involved.
	a, aGot := 0, false
	for !aGot && e.waiters("wait_event = 'advisory'") == 0 {
		select {
		case a = <-aDone:
			aGot = true
		case <-time.After(2 * time.Millisecond):
		}
	}
	close(releaseB)
	if !aGot {
		a = <-aDone
	}
	b := <-bDone
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	if len(e.gh.budgets["ola"]) != 1 || a != 201 || b != 409 {
		t.Fatalf("A=%d B=%d (want 201, 409), GitHub has %+v", a, b, e.gh.budgets["ola"])
	}
}

// waiters counts sessions blocked on a heavyweight lock matching cond.
func (e *budgetEnv) waiters(cond string) int {
	return e.count("SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND " + cond)
}

func (e *budgetEnv) secondReplica() (*BudgetRaiseHandlers, func(key string) int) {
	e.t.Helper()
	h2, err := newBudgetRaiseHandlers(&config.Config{BudgetDatabaseURL: e.dsn, BudgetWrites: "on", BudgetDefaultUSD: 150, BudgetTimeZone: "Europe/Oslo", BudgetRaisesOpen: true}, e.h.policy, e.h.writer, fakeSeats{})
	if err != nil {
		e.t.Fatal(err)
	}
	h2.now = e.h.now
	h2.profiles.SetTeams(e.h.profiles.TeamSource())
	e.t.Cleanup(func() {
		if h2.store.pool != nil {
			h2.store.pool.Close()
		}
	})
	r2 := newRaiseRouter(auth.NewIdentityResolverChain(emailResolver{}), h2)
	return h2, func(key string) int {
		req := httptest.NewRequest("POST", "/api/v1/copilot/budget/raises", strings.NewReader(`{"amountUsd":150,"category":"koding","expectedValue":"spare_tid"}`))
		req.Header.Set("Idempotency-Key", key)
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Email: "ola@nav.no"}))
		rec := httptest.NewRecorder()
		r2.ServeHTTP(rec, req)
		return rec.Code
	}
}

func (e *budgetEnv) waitFor(sql string, args ...any) {
	e.t.Helper()
	for e.count(sql, args...) == 0 {
		time.Sleep(2 * time.Millisecond)
	}
}

// Review of #2716: without the lock on the final step, B can read A's
// recorded ID (missing from B's older list, so "gone"), then see A already
// applied, and create a second budget.
func TestBudgetRaiseFinalStepLocked(t *testing.T) {
	var sawLockWait atomic.Bool
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	h2, postB := e.secondReplica()

	e.gh.postWait = make(chan struct{})
	aDone := make(chan int)
	go func() { c, _ := e.raise("ola", "a"); aDone <- c }()
	e.waitFor("SELECT count(*) FROM budget_raises")

	// Hold A's final status update on a row lock, without the advisory lock.
	pool, _ := e.h.store.get(context.Background())
	hold, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hold.Exec(context.Background(), "SELECT 1 FROM budget_raises FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	commit := func() { once.Do(func() { _ = hold.Commit(context.Background()) }) }
	t.Cleanup(commit)

	h2.afterList = func() {
		h2.afterList = nil
		close(e.gh.postWait)
		e.waitFor("SELECT count(*) FROM budget_github")
		e.waitFor("SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND wait_event <> 'advisory'") // A at its final step
	}
	h2.midReserve = func() { // reached first only when the final step is unlocked
		h2.midReserve = nil
		commit()
		e.waitFor("SELECT count(*) FROM budget_raises WHERE status = 'applied'")
	}
	bDone, bFinished := make(chan int, 1), make(chan struct{})
	go func() { bDone <- postB("b"); close(bFinished) }()
	go func() { // fixed code: B waits on A's advisory lock instead
		for {
			select {
			case <-bFinished:
				return
			default:
			}
			if e.waiters("wait_event = 'advisory'") > 0 {
				sawLockWait.Store(true)
				commit()
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	a := <-aDone
	b := 0
	select {
	case b = <-bDone:
	case <-time.After(20 * time.Second):
		t.Fatal("B did not finish")
	}
	e.gh.mu.Lock()
	n := len(e.gh.budgets["ola"])
	e.gh.mu.Unlock()
	if n != 1 || e.count("SELECT count(*) FROM budget_github WHERE deleted_at IS NULL") != 1 {
		t.Fatalf("A=%d B=%d: GitHub has %d budgets", a, b, n)
	}
	// The version alone would also save B (it re-lists); prove the lock did.
	if !sawLockWait.Load() {
		t.Fatal("B must wait on A's advisory lock at A's final step")
	}
}

func TestBudgetRaiseFinalUpdateOnlyFromPending(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.postWait = make(chan struct{})
	done := make(chan map[string]any)
	go func() { _, out := e.raise("ola", "a"); done <- out }()
	e.waitFor("SELECT count(*) FROM budget_raises")
	e.exec("UPDATE budget_raises SET status = 'failed'") // another replica reconciled it
	close(e.gh.postWait)
	out := <-done
	if out["raise"].(map[string]any)["status"] != "failed" || e.count("SELECT count(*) FROM budget_raises WHERE status = 'failed'") != 1 {
		t.Fatalf("the final step must not overwrite a reconciliation: %v", out)
	}
}

// #2706 thread: retrying a stuck pending raise with the same key must
// reconcile it, not replay pending forever.
func TestBudgetRaiseSameKeyRetryReconcilesStuck(t *testing.T) {
	for name, tc := range map[string]struct {
		budget ghBudget
		want   string
	}{
		"budget exists": {ghBudget{ID: "lost", BudgetScope: "user", BudgetType: "BundlePricing", SKU: "ai_credits", Amount: 300, ExpiresAt: "2027-01-01"}, "failed"},
		"no budget":     {ghBudget{}, "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.profile("ola")
			e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
				VALUES ('ola', 'k1', '2026-12-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - interval '1 hour')`)
			if tc.budget.ID != "" {
				e.gh.budgets["ola"] = []ghBudget{tc.budget}
			}
			code, out := e.raise("ola", "k1")
			if code != 200 || out["replayed"] != true || out["raise"].(map[string]any)["status"] != tc.want {
				t.Fatalf("same-key retry: %d %v", code, out)
			}
			if e.count("SELECT count(*) FROM budget_raises") != 1 || len(e.gh.writes) != 0 {
				t.Errorf("a retry must not start a new raise: writes %v", e.gh.writes)
			}
		})
	}
}

// Without a GitHub list (dry run, no write key) a stuck raise cannot be
// verified: a same-key retry replays pending instead of marking it failed.
func TestBudgetRaiseStuckWithoutListStaysPending(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
		VALUES ('ola', 'k1', '2026-12-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - interval '1 hour')`)
	e.h.writer, e.h.mode = nil, "dry_run"
	if code, out := e.raise("ola", "k1"); code != 200 || out["raise"].(map[string]any)["status"] != "pending" {
		t.Fatalf("same-key retry without a list: %d %v", code, out)
	}
	if e.count("SELECT count(*) FROM budget_raises WHERE status = 'pending'") != 1 {
		t.Error("the stuck raise must stay pending")
	}
}

// A PATCH that GitHub took, followed by a failed bookkeeping step, is an
// unknown outcome (pending), not failed.
func TestBudgetRaisePatchBookkeepingFailureIsUnknown(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	if code, _ := e.raise("ola", "k1"); code != 201 {
		t.Fatal(code)
	}
	e.exec(`CREATE FUNCTION fail_record() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'down'; END $$ LANGUAGE plpgsql`)
	e.exec(`CREATE TRIGGER fail_record BEFORE INSERT OR UPDATE ON budget_github FOR EACH ROW EXECUTE FUNCTION fail_record()`)
	if code, out := e.raise("ola", "k2"); code != 502 || out["raise"].(map[string]any)["status"] != "pending" {
		t.Fatalf("patched but not recorded: %d %v", code, out)
	}
}

func TestBudgetDisplayNameMigrationKeepsExistingRaise(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, openBudgetTestDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	migration, err := budgetMigrations.ReadFile("migrations/001_budget.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(migration)+`
		CREATE TABLE schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());
		INSERT INTO schema_migrations (version) VALUES ('001_budget.sql');
		INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, category, team_id, expected_value, status)
		VALUES ('ola', 'existing', '2026-12-01', 150, 'koding', 'annet', 'spare_tid', 'applied');`); err != nil {
		t.Fatal(err)
	}
	if err := migrateBudget(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var name *string
	if err := pool.QueryRow(ctx, `SELECT display_name FROM budget_raises WHERE github_login = 'ola' AND idempotency_key = 'existing'`).Scan(&name); err != nil || name != nil {
		t.Fatalf("existing raise should still have a NULL name: %v", err)
	}
}

// The schema allows at most one pending raise per user, even if two writers
// skip the application lock entirely.
func TestBudgetOnePendingPerUserInSchema(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	pool, err := e.h.store.get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ins := `INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, category, team_id, expected_value, status)
		VALUES ('ola', $1, '2026-12-01', 150, 'koding', 'annet', 'spare_tid', $2)`
	ctx := context.Background()
	// Two writers, no advisory lock: the second pending insert must fail.
	if _, err := pool.Exec(ctx, ins, "a", "pending"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, ins, "b", "pending"); err == nil || !strings.Contains(err.Error(), "budget_raises_one_pending") {
		t.Fatalf("second pending raise must be rejected by the schema: %v", err)
	}
	if _, err := pool.Exec(ctx, ins, "c", "failed"); err != nil {
		t.Errorf("other statuses are not limited: %v", err)
	}
}

// A row count stops being a version once retention deletes rows: A's raise
// (+2) and deleting one old applied row (-2) cancel out. The version does not.
func TestBudgetRaiseVersionSurvivesRetention(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	for _, k := range []string{"old1", "old2"} {
		e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, category, team_id, expected_value, status)
			VALUES ('ola', $1, '2025-01-01', 150, 'koding', 'annet', 'spare_tid', 'applied')`, k)
	}
	h2, postB := e.secondReplica()
	h2.afterList = func() { // B's list is taken; now A raises and retention runs
		h2.afterList = nil
		if code, _ := e.raise("ola", "a"); code != 201 {
			t.Errorf("A: %d", code)
		}
		e.exec("DELETE FROM budget_raises WHERE idempotency_key = 'old1'")
	}
	b := postB("b")
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	if b != 201 || len(e.gh.budgets["ola"]) != 1 || e.gh.budgets["ola"][0].Amount != 450 || strings.Join(e.gh.writes, ",") != "POST,PATCH b1" {
		t.Fatalf("B=%d must re-list and PATCH to 450: writes %v, GitHub %+v", b, e.gh.writes, e.gh.budgets["ola"])
	}
}

// A replay reads only: it must not bump the version, or harmless retries
// could make another request's list stale until it gives up with 409.
func TestBudgetRaiseReadOnlyDoesNotBumpVersion(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	if code, _ := e.raise("ola", "k1"); code != 201 {
		t.Fatal(code)
	}
	v := e.count(raiseFingerprintSQL, "ola")
	for range 3 {
		if code, _ := e.raise("ola", "k1"); code != 200 {
			t.Fatal(code)
		}
	}
	if got := e.count(raiseFingerprintSQL, "ola"); got != v {
		t.Errorf("replays bumped the version from %d to %d", v, got)
	}
}

// #2720: before opening, admin override only works for test users.
func TestBudgetAdminOverrideRespectsNotOpen(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	t.Setenv(auth.AdminGroupEnv, "admins")
	e.h.open, e.h.testUsers = false, map[string]bool{"tester": true}
	if code, out := e.do("POST", "/api/v1/copilot/budget/admin/override", "boss", "a1", `{"githubLogin":"ola"}`, "admins"); code != 409 || !strings.HasSuffix(out["type"].(string), "not_open") {
		t.Fatalf("override for a non-test user while closed: %d %v", code, out)
	}
	if len(e.gh.writes) != 0 || e.count("SELECT count(*) FROM budget_raises") != 0 {
		t.Fatalf("nothing may be written: %v", e.gh.writes)
	}
	if n := e.count("SELECT count(*) FROM budget_audit WHERE action = 'admin_override' AND actor = 'boss' AND raise_id IS NULL"); n != 1 {
		t.Errorf("refused override audited: %d", n)
	}
	if code, out := e.do("POST", "/api/v1/copilot/budget/admin/override", "boss", "a2", `{"githubLogin":"tester"}`, "admins"); code != 201 {
		t.Fatalf("override for a test user while closed: %d %v", code, out)
	}
}

// P1 in dev: a raise whose create answer was not understood stayed pending.
// A same-key retry adopts the identical budget GitHub created.
func TestBudgetRaiseStuckFromP1IsAdopted(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
		VALUES ('ola', 'k1', '2026-11-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - interval '1 hour')`)
	id := "c876d725-0000-4000-8000-000000000000"
	e.gh.budgets["ola"] = []ghBudget{{ID: id, BudgetScope: "user", BudgetType: "BundlePricing", SKU: "ai_credits", Amount: 300, ExpiresAt: "2026-12-01"}}
	if code, out := e.raise("ola", "k1"); code != 200 || out["raise"].(map[string]any)["status"] != "failed" {
		t.Fatalf("retry of the stuck raise: %d %v", code, out)
	}
	if e.count("SELECT count(*) FROM budget_github WHERE github_budget_id = $1 AND deleted_at IS NULL", id) != 1 || len(e.gh.writes) != 0 {
		t.Errorf("budget must be adopted without a write: %v", e.gh.writes)
	}
}

// The create answer nests the budget: {"message": ..., "budget": {"id": ...}}.
func TestBudgetCreateReadsNestedID(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	id, status, err := e.h.writer.createUserBudget(context.Background(), "ola", 300, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || id != "b1" || status != 201 {
		t.Fatalf("create: id %q status %d err %v", id, status, err)
	}
}

// #2718: periodic reconciler settles stale pending raises without waiting for
// the user's next raise, leaves fresh pending rows alone, and never writes to GitHub.
func TestBudgetReconcileSettlesStaleWithoutNextRaise(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	ins := `INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
		VALUES ($1, $2, '2026-12-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - $3::interval)`

	// Fresh pending row (< budgetPendingStale): must not be touched.
	e.exec(ins, "fresh", "k1", "10 seconds")
	// A matching budget can restore ownership without confirming the raise.
	e.exec(ins, "adopted", "k2", "10 minutes")
	e.gh.budgets["adopted"] = []ghBudget{{ID: "gh-1", BudgetScope: "user", BudgetType: "BundlePricing", SKU: "ai_credits", Amount: 300, ExpiresAt: "2027-01-01"}}
	// Stale pending row with no matching budget in GitHub: -> failed.
	e.exec(ins, "missing", "k3", "10 minutes")

	n, err := e.h.reconcileStuck(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("reconcileStuck: n=%d err=%v (want 2, nil)", n, err)
	}
	if len(e.gh.writes) != 0 {
		t.Errorf("reconciler must never write to GitHub: %v", e.gh.writes)
	}
	if e.count("SELECT count(*) FROM budget_raises WHERE github_login = 'fresh' AND status = 'pending'") != 1 {
		t.Error("fresh pending row must stay pending")
	}
	if e.count("SELECT count(*) FROM budget_raises WHERE github_login = 'adopted' AND status = 'failed'") != 1 {
		t.Error("adopted stale row must not be credited")
	}
	if e.count("SELECT count(*) FROM budget_github WHERE github_login = 'adopted' AND github_budget_id = 'gh-1' AND deleted_at IS NULL") != 1 {
		t.Error("adopted budget ID must be recorded in budget_github")
	}
	if e.count("SELECT count(*) FROM budget_raises WHERE github_login = 'missing' AND status = 'failed'") != 1 {
		t.Error("missing stale row must become failed")
	}
	if e.count("SELECT count(*) FROM budget_audit WHERE action = 'retry' AND actor = 'system'") != 2 {
		t.Errorf("audit rows: %d (want 2)", e.count("SELECT count(*) FROM budget_audit WHERE action = 'retry' AND actor = 'system'"))
	}
	for _, login := range []string{"adopted", "missing"} {
		if v := e.count(raiseFingerprintSQL, login); v != 1 {
			t.Errorf("%s version = %d, want 1", login, v)
		}
	}
	if v := e.count(raiseFingerprintSQL, "fresh"); v != 0 {
		t.Errorf("fresh version = %d, want 0", v)
	}
}

func TestBudgetReconcileLeavesRejectedPatchFailed(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	if code, out := e.raise("ola", "k1"); code != http.StatusCreated {
		t.Fatalf("initial raise: %d %v", code, out)
	}
	e.gh.failNext = http.StatusUnprocessableEntity
	if code, out := e.raise("ola", "k2"); code != http.StatusBadGateway || out["raise"].(map[string]any)["status"] != "failed" {
		t.Fatalf("rejected raise: %d %v", code, out)
	}
	if code, out := e.raise("ola", "k3"); code != http.StatusCreated || out["budgetUsd"] != float64(450) {
		t.Fatalf("higher raise: %d %v", code, out)
	}
	if want := []string{"POST", "PATCH b1", "PATCH b1"}; !slices.Equal(e.gh.writes, want) {
		t.Fatalf("writes = %v, want %v", e.gh.writes, want)
	}
	if n, err := e.h.reconcileStuck(context.Background()); n != 0 || err != nil {
		t.Fatalf("reconcileStuck: n=%d err=%v (want 0, nil)", n, err)
	}
	if code, out := e.raise("ola", "k2"); code != http.StatusOK || out["raise"].(map[string]any)["status"] != "failed" {
		t.Errorf("replay of rejected raise: %d %v", code, out)
	}
}

func TestBudgetReconcileDoesNotCreditUnconfirmedRaise(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	t.Setenv(auth.AdminGroupEnv, "admins")
	e.profile("ola")
	e.gh.skew = -1
	if code, out := e.raise("ola", "unconfirmed"); code != 502 || out["raise"].(map[string]any)["status"] != "failed" {
		t.Fatalf("first raise must fail read-back: %d %v", code, out)
	}
	e.gh.skew = 0
	if code, out := e.raise("ola", "confirmed"); code != 201 || out["raise"].(map[string]any)["status"] != "applied" {
		t.Fatalf("second raise must succeed: %d %v", code, out)
	}
	if _, err := e.h.reconcileStuck(context.Background()); err != nil {
		t.Fatal(err)
	}
	if code, out := e.raise("ola", "unconfirmed"); code != 200 || out["raise"].(map[string]any)["status"] != "failed" {
		t.Errorf("a later balance must not change the first raise's status: %d %v", code, out)
	}
	rec := e.get("/api/v1/admin/budget/raises?month=2026-12", "boss", "admins")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"appliedSumUsd":150`) {
		t.Fatalf("admin total must count only the confirmed raise: %d %s", rec.Code, rec.Body.String())
	}
}

// #2718: reconciler does nothing unless BUDGET_WRITES is on and writer is configured.
func TestBudgetReconcileSkipsWhenNotOn(t *testing.T) {
	for name, setup := range map[string]func(*BudgetRaiseHandlers){
		"off":       func(h *BudgetRaiseHandlers) { h.mode = "off" },
		"dry_run":   func(h *BudgetRaiseHandlers) { h.mode = "dry_run" },
		"no writer": func(h *BudgetRaiseHandlers) { h.writer = nil },
	} {
		t.Run(name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
				VALUES ('ola', 'k1', '2026-12-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - interval '10 minutes')`)
			setup(e.h)
			n, err := e.h.reconcileStuck(context.Background())
			if err != nil || n != 0 {
				t.Fatalf("reconcileStuck(%s): n=%d err=%v (want 0, nil)", name, n, err)
			}
			if e.count("SELECT count(*) FROM budget_raises WHERE status = 'pending'") != 1 {
				t.Error("row must remain pending")
			}
		})
	}
}

// #2718: two replicas running reconcileStuck concurrently on the same user
// settle the stale pending raise exactly once (one audit row, one version bump),
// serialised by the per-user advisory lock.
func TestBudgetReconcileConcurrentReplicasSettleOnce(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	h2, _ := e.secondReplica()
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
		VALUES ('ola', 'k1', '2026-12-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - interval '10 minutes')`)
	e.gh.budgets["ola"] = []ghBudget{{ID: "gh-race", BudgetScope: "user", BudgetType: "BundlePricing", SKU: "ai_credits", Amount: 300, ExpiresAt: "2027-01-01"}}

	// Hold replica 1 inside lockedTx (after the advisory lock and version check)
	// while replica 2 runs, so replica 2 must block on the advisory lock.
	r1InTx := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)

	e.h.midReconcile = func() {
		close(r1InTx)
		<-release
	}
	// Reached only when the advisory lock is missing: release replica 1 so both
	// race through settlement without timing out.
	h2.midReconcile = unblock

	results := make(chan int, 2)
	errs := make(chan error, 2)
	r1Done := make(chan struct{})
	go func() {
		defer close(r1Done)
		n, err := e.h.reconcileStuck(context.Background())
		results <- n
		errs <- err
	}()
	select {
	case <-r1InTx:
	case <-r1Done:
		t.Fatal("replica 1 exited before entering reconcileUser transaction")
	}

	var sawLockWait atomic.Bool
	r2Done := make(chan struct{})
	go func() {
		defer func() { close(r2Done); unblock() }()
		n, err := h2.reconcileStuck(context.Background())
		results <- n
		errs <- err
	}()
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		for {
			select {
			case <-r2Done:
				return
			default:
			}
			if e.waiters("wait_event = 'advisory'") > 0 {
				sawLockWait.Store(true)
				unblock()
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()

	<-r1Done
	<-r2Done
	<-watcherDone
	close(results)
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("reconcileStuck err: %v", err)
		}
	}
	if !sawLockWait.Load() {
		t.Fatal("second replica must wait on the first replica's advisory lock")
	}
	total := 0
	for n := range results {
		total += n
	}
	if total != 1 {
		t.Fatalf("total settled across 2 replicas = %d, want 1", total)
	}
	if e.count("SELECT count(*) FROM budget_raises WHERE status = 'failed'") != 1 {
		t.Error("unconfirmed raise must be failed")
	}
	if e.count("SELECT count(*) FROM budget_audit WHERE action = 'retry'") != 1 {
		t.Errorf("retry audit rows = %d, want 1", e.count("SELECT count(*) FROM budget_audit WHERE action = 'retry'"))
	}
	if e.count("SELECT count(*) FROM budget_github WHERE github_budget_id = 'gh-race'") != 1 {
		t.Error("budget_github must record the adopted ID once")
	}
	if v := e.count(raiseFingerprintSQL, "ola"); v != 1 {
		t.Errorf("version = %d, want 1 (second replica must not bump)", v)
	}
	if len(e.gh.writes) != 0 {
		t.Errorf("unexpected GitHub writes: %v", e.gh.writes)
	}
}

// #2718: a raise still pending past one hour sets the Prometheus gauge and logs an error,
// then clears the gauge once reconciled.
func TestBudgetReconcileAlertsWhenStuckOverAnHour(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	budgetRaisesStuckPending.Store(0)
	t.Cleanup(func() { budgetRaisesStuckPending.Store(0) })

	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
		VALUES ('ola', 'k1', '2026-12-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - interval '2 hours')`)
	e.gh.failList = 1

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelError})))
	_, err := e.h.reconcileStuck(context.Background())
	slog.SetDefault(prev)
	if err != nil {
		t.Fatalf("reconcileStuck: %v", err)
	}
	if got := budgetRaisesStuckPending.Load(); got != 1 {
		t.Fatalf("stuck gauge = %d, want 1", got)
	}
	if !strings.Contains(buf.String(), "stuck in pending for over an hour") || strings.Contains(buf.String(), "ola") {
		t.Errorf("unexpected error log: %s", buf.String())
	}
	if m := BudgetReconcileMetrics(); !strings.Contains(m, "copilot_api_budget_raises_stuck_pending 1") {
		t.Errorf("/metrics missing stuck gauge: %s", m)
	}

	// Next pass with GitHub reachable: settles and clears the gauge.
	n, err := e.h.reconcileStuck(context.Background())
	if err != nil || n != 1 || budgetRaisesStuckPending.Load() != 0 {
		t.Fatalf("after recovery: n=%d err=%v gauge=%d", n, err, budgetRaisesStuckPending.Load())
	}
}

// #2718: RunReconciler ticks, settles stale rows, and exits cleanly when ctx is cancelled.
func TestBudgetRunReconcilerStopsOnCancel(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
		VALUES ('ola', 'k1', '2026-12-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - interval '10 minutes')`)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.h.RunReconciler(ctx, 10*time.Millisecond)
		close(done)
	}()
	e.waitFor("SELECT count(*) FROM budget_raises WHERE status = 'failed'")
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunReconciler did not stop on context cancel")
	}
}

// #2718: 50 persistently failing users must not starve a 51st reconcilable user.
func TestBudgetReconcileFailingUsersDoNotStarveOthers(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.gh.failListUsers = make(map[string]bool, budgetReconcileBatch)
	ins := `INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, status, created_at)
		VALUES ($1, $2, '2026-12-01', 150, 300, 'koding', 'annet', 'spare_tid', 'pending', now() - interval '10 minutes')`
	for i := range budgetReconcileBatch {
		login := fmt.Sprintf("aaa-fail-%02d", i)
		e.gh.failListUsers[login] = true
		e.exec(ins, login, fmt.Sprintf("k-fail-%02d", i))
	}
	e.exec(ins, "zzz-ok", "k-ok")
	e.gh.budgets["zzz-ok"] = []ghBudget{{ID: "gh-ok", BudgetScope: "user", BudgetType: "BundlePricing", SKU: "ai_credits", Amount: 300, ExpiresAt: "2027-01-01"}}

	// With random sampling over 51 users and batch size 50, missing zzz-ok on every
	// pass for 10 passes has probability (1/51)^10 (< 1e-17).
	const maxPasses = 10
	settled := false
	for range maxPasses {
		n, err := e.h.reconcileStuck(context.Background())
		if err != nil {
			t.Fatalf("reconcileStuck: %v", err)
		}
		if n > 0 {
			settled = true
			break
		}
	}
	if !settled || e.count("SELECT count(*) FROM budget_raises WHERE github_login = 'zzz-ok' AND status = 'failed'") != 1 {
		t.Fatalf("51st user zzz-ok was not settled within %d passes", maxPasses)
	}
	if e.count("SELECT count(*) FROM budget_raises WHERE status = 'pending'") != budgetReconcileBatch {
		t.Errorf("failing users still pending = %d, want %d", e.count("SELECT count(*) FROM budget_raises WHERE status = 'pending'"), budgetReconcileBatch)
	}
}

// userLocks is a fixed stripe array: the same login always maps to the same
// mutex, and memory stays bounded however many logins pass through.
func TestBudgetRaiseUserLockStriped(t *testing.T) {
	h := &BudgetRaiseHandlers{}
	a, b := h.userLock("ola"), h.userLock("ola")
	if a != b {
		t.Fatal("same login must map to the same mutex")
	}
	seen := map[*sync.Mutex]bool{}
	for i := range 10000 {
		seen[h.userLock(fmt.Sprintf("user%d", i))] = true
	}
	if len(seen) < len(h.userLocks)/2 {
		t.Fatalf("logins spread over only %d of %d stripes", len(seen), len(h.userLocks))
	}
}

// #3525: a list that still shows the budget before an applied raise this month
// must not be built on, or two raises are credited for one increase.
func TestBudgetRaiseStaleListAfterAppliedRaise(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stale  int // lists that show the old budget
		code   int
		writes string
	}{
		{"stale once, then fresh", 1, http.StatusCreated, "POST,PATCH b1,PATCH b1"},
		{"stale throughout", 99, http.StatusConflict, "POST,PATCH b1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.profile("ola")
			for _, k := range []string{"k1", "k2"} {
				if code, out := e.raise("ola", k); code != http.StatusCreated {
					t.Fatalf("raise %s: %d %v", k, code, out)
				}
			}
			e.gh.mu.Lock()
			stale := tc.stale
			e.gh.editList = func(l *ghUserBudgets) {
				if stale == 0 {
					return
				}
				stale--
				for i := range l.Budgets {
					if l.Budgets[i].ID == "b1" {
						l.Budgets[i].Amount = 300
					}
				}
				l.Effective.BudgetAmount, l.Effective.ConsumedAmount = json.RawMessage("300"), json.RawMessage("300")
			}
			e.gh.mu.Unlock()

			code, out := e.raise("ola", "k3")
			if code != tc.code {
				t.Fatalf("third raise: want %d, got %d %v", tc.code, code, out)
			}
			e.gh.mu.Lock()
			writes, amount := strings.Join(e.gh.writes, ","), e.gh.budgets["ola"][0].Amount
			e.gh.mu.Unlock()
			if writes != tc.writes {
				t.Errorf("writes = %s, want %s", writes, tc.writes)
			}
			want := 450.0
			if tc.code == http.StatusCreated {
				want = 600
			}
			if amount != want {
				t.Errorf("GitHub amount = %v, want %v", amount, want)
			}
			if n := e.count("SELECT count(*) FROM budget_raises WHERE status = 'applied'"); n != int(want-150)/150 {
				t.Errorf("applied raises = %d for a %v budget", n, want)
			}
		})
	}
}

// #3525: the written budget must also be GitHub's effective budget at our
// amount, or the user's limit may not have moved.
func TestBudgetRaiseEffectiveBudgetMustMatch(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*ghEffectiveBudget)
	}{
		{"other ID", func(e *ghEffectiveBudget) { e.ID = "shared" }},
		{"other amount", func(e *ghEffectiveBudget) { e.BudgetAmount = json.RawMessage("300") }},
		{"missing", nil},
		{"old expiry", func(e *ghEffectiveBudget) { e.ExpiresAt = "2026-12-01" }},
		{"wrong once, then right", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.profile("ola")
			e.h.verifyRetryDelays = []time.Duration{0, 0}
			if code, out := e.raise("ola", "k1"); code != http.StatusCreated {
				t.Fatalf("first raise: %d %v", code, out)
			}
			e.gh.mu.Lock()
			skip := 1 // the list reserve reads stays correct
			once, wrong := tc.name == "wrong once, then right", true
			e.gh.editList = func(l *ghUserBudgets) {
				if skip > 0 {
					skip--
					return
				}
				if once {
					if !wrong {
						return
					}
					wrong = false
				}
				if tc.edit == nil {
					l.Effective = nil
					return
				}
				tc.edit(l.Effective)
			}
			listsBefore := e.gh.lists
			e.gh.mu.Unlock()

			code, out := e.raise("ola", "k2")
			raise, _ := out["raise"].(map[string]any)
			e.gh.mu.Lock()
			lists := e.gh.lists - listsBefore
			e.gh.mu.Unlock()
			if once {
				if code != http.StatusCreated || raise["status"] != "applied" || lists != 3 {
					t.Fatalf("want 201 applied after one retry (3 lists), got %d %v, %d lists", code, out, lists)
				}
				return
			}
			// One list for reserve, then every read-back attempt.
			if code != http.StatusBadGateway || raise["status"] != "pending" || lists != 1+3 {
				t.Fatalf("want 502 pending after 3 read-backs, got %d %v, %d lists", code, out, lists)
			}
		})
	}
}

func TestBudgetRaiseReadBackListError(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	e.gh.mu.Lock()
	skip := 1
	e.gh.editList = func(*ghUserBudgets) {
		if skip > 0 {
			skip--
			e.gh.failList = 1 // the next list, the read-back, fails
		}
	}
	e.gh.mu.Unlock()
	code, out := e.raise("ola", "k1")
	raise, _ := out["raise"].(map[string]any)
	if code != http.StatusBadGateway || raise["status"] != "pending" {
		t.Fatalf("want 502 pending, got %d %v", code, out)
	}
}

// #3557: an admin override skips the stale-list 409 but builds on the
// confirmed target, so it never lowers the limit. Self-service gets 409.
func TestBudgetAdminOverrideOnStaleList(t *testing.T) {
	for _, tc := range []struct {
		name    string
		amounts []float64 // what successive lists show for b1 (and effective)
	}{
		// 3 stale lists: without the bypass all reserve attempts are stale.
		{"stale through reserve and read-back", []float64{300, 300, 300}},
		// The read-back first shows the real budget before our PATCH.
		{"read-back shows the confirmed amount", []float64{300, 450}},
		// Above the confirmed target, below ours: still lag, never failed.
		{"read-back between confirmed and target", []float64{300, 525}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.profile("ola")
			e.h.verifyRetryDelays = []time.Duration{0, 0, 0, 0}
			for _, k := range []string{"k1", "k2"} {
				if code, out := e.raise("ola", k); code != http.StatusCreated {
					t.Fatalf("raise %s: %d %v", k, code, out)
				}
			}
			var seq []float64
			e.gh.mu.Lock()
			e.gh.editList = func(l *ghUserBudgets) {
				if len(seq) == 0 {
					return
				}
				amount := seq[0]
				seq = seq[1:]
				for i := range l.Budgets {
					if l.Budgets[i].ID == "b1" {
						l.Budgets[i].Amount = amount
					}
				}
				raw := json.RawMessage(fmt.Sprint(amount))
				l.Effective.BudgetAmount, l.Effective.ConsumedAmount = raw, raw
			}
			seq = []float64{300, 300, 300, 300, 300, 300, 300, 300}
			e.gh.mu.Unlock()
			if code, out := e.raise("ola", "k3"); code != http.StatusConflict || !strings.HasSuffix(out["type"].(string), "raise_in_progress") {
				t.Fatalf("self-service on a stale list: want 409 raise_in_progress, got %d %v", code, out)
			}

			t.Setenv(auth.AdminGroupEnv, "admins")
			e.gh.mu.Lock()
			seq = slices.Clone(tc.amounts)
			e.gh.mu.Unlock()
			code, out := e.do("POST", "/api/v1/copilot/budget/admin/override", "boss", "a1", `{"githubLogin":"ola"}`, "admins")
			raise, _ := out["raise"].(map[string]any)
			// From the confirmed 450, never from the listed 300.
			if code != http.StatusCreated || out["budgetUsd"] != float64(600) || raise["status"] != "applied" {
				t.Fatalf("override on a stale list: want 201 applied at 600, got %d %v", code, out)
			}
			e.gh.mu.Lock()
			amount := e.gh.budgets["ola"][0].Amount
			e.gh.mu.Unlock()
			if amount != 600 {
				t.Errorf("GitHub amount = %v, want 600", amount)
			}
			if n := e.count("SELECT count(*) FROM budget_audit WHERE action = 'admin_override' AND actor = 'boss' AND budget_before_usd = 300 AND budget_set_usd = 600"); n != 1 {
				t.Errorf("override audit with the listed amount: %d", n)
			}
		})
	}
}

// Rows that are not this month's applied targets must not trigger the guard.
func TestBudgetRaiseStaleGuardIgnoresOtherRows(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.profile("ola")
	if code, out := e.raise("ola", "k1"); code != http.StatusCreated {
		t.Fatalf("first raise: %d %v", code, out)
	}
	for _, row := range []struct{ key, month, status, set string }{
		{"last-month", "month - interval '1 month'", "'applied'", "900"},
		{"failed", "month", "'failed'", "900"},
		{"dry", "month", "'dry_run'", "900"},
		{"legacy", "month", "'applied'", "NULL"},
	} {
		e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, free_text, status, admin_override)
			SELECT github_login, '` + row.key + `', ` + row.month + `, amount_usd, ` + row.set + `, category, team_id, expected_value, free_text, ` + row.status + `, admin_override
			FROM budget_raises WHERE idempotency_key = 'k1'`)
	}
	if code, out := e.raise("ola", "k2"); code != http.StatusCreated || out["budgetUsd"] != float64(450) {
		t.Fatalf("raise must ignore other rows: %d %v", code, out)
	}
}

func TestEffectiveIs(t *testing.T) {
	expires := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		eff  *ghEffectiveBudget
		id   string
		want bool
	}{
		{"match", &ghEffectiveBudget{ID: "b1", BudgetAmount: json.RawMessage("300")}, "b1", true},
		{"match with expiry", &ghEffectiveBudget{ID: "b1", BudgetAmount: json.RawMessage("300"), ExpiresAt: "2027-01-01"}, "b1", true},
		{"empty ID", &ghEffectiveBudget{BudgetAmount: json.RawMessage("300")}, "", false},
		{"old expiry", &ghEffectiveBudget{ID: "b1", BudgetAmount: json.RawMessage("300"), ExpiresAt: "2026-12-01"}, "b1", false},
		{"other amount", &ghEffectiveBudget{ID: "b1", BudgetAmount: json.RawMessage("150")}, "b1", false},
		{"nil", nil, "b1", false},
	} {
		if got := effectiveIs(tc.eff, tc.id, 300, expires); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
}

// A fail-closed refusal must leave a trace, without the login.
func TestEligibilityLogsBillingUnverified(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	e.gh.failListUsers = map[string]bool{"ola": true}
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	got := e.h.eligibility(context.Background(), "ola", e.h.budgetMonth())
	slog.SetDefault(prev)
	if got.Reason != "billing_unverified" {
		t.Fatalf("reason %q, want billing_unverified", got.Reason)
	}
	if !strings.Contains(buf.String(), "GitHub budget list failed") || !strings.Contains(buf.String(), "status=502") {
		t.Errorf("no warning for the refusal: %q", buf.String())
	}
	if strings.Contains(buf.String(), "ola") {
		t.Errorf("login reached the log: %s", buf.String())
	}
}
