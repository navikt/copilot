package feedback

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
)

type memKey struct {
	month  string
	page   string
	item   string
	useful bool
}

type memStore struct {
	Store
	mu     sync.Mutex
	counts map[memKey]int64
	calls  []memKey
}

func newMemStore() *memStore {
	return &memStore{counts: map[memKey]int64{}}
}

func (m *memStore) Increment(_ context.Context, month time.Time, page, item string, useful bool, _ Details) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memKey{month: month.Format(time.DateOnly), page: page, item: item, useful: useful}
	m.counts[k]++
	m.calls = append(m.calls, k)
	return nil
}

func (m *memStore) ListMonth(_ context.Context, month time.Time) ([]CountRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := month.Format(time.DateOnly)
	var out []CountRow
	for k, c := range m.counts {
		if k.month == want {
			out = append(out, CountRow{Page: k.page, Item: k.item, Useful: k.useful, Count: c})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Page != out[j].Page {
			return out[i].Page < out[j].Page
		}
		if out[i].Item != out[j].Item {
			return out[i].Item < out[j].Item
		}
		return !out[i].Useful && out[j].Useful
	})
	return out, nil
}

func (m *memStore) ReactionTotals(_ context.Context, page string) (map[string]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	totals := map[string]int64{}
	for k, count := range m.counts {
		if key, ok := strings.CutPrefix(k.item, reactionPrefix); ok && k.page == page && k.useful {
			totals[key] += count
		}
	}
	return totals, nil
}

func newTestRouter(h *Handlers) http.Handler {
	mux := http.NewServeMux()
	RegisterRoutes(mux, h)
	adminMux := http.NewServeMux()
	for _, r := range AdminRoutes(h) {
		adminMux.HandleFunc("GET "+r.Path, r.Handler)
	}
	mux.Handle("/api/v1/admin/", auth.RequireAdmin(adminMux))
	return mux
}

func postFeedback(router http.Handler, body, remoteAddr string, user *auth.User) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	if user != nil {
		ctx := context.WithValue(req.Context(), auth.UserContextKey, user)
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestNewsReactions(t *testing.T) {
	const article = "/nyheter/gpt-6-sol-luna-opus-5-5"
	store := newMemStore()
	h := NewHandlersWithStore(store, time.UTC)
	h.now = func() time.Time { return time.Date(2026, 12, 5, 8, 20, 3, 0, time.UTC) }
	router := newTestRouter(h)
	user := &auth.User{OID: "private-oid", Sub: "private-sub"}
	for _, key := range []string{"thumbs-up", "celebration", "thinking", "heart"} {
		item := "reaction:" + key
		body := fmt.Sprintf(`{"page":%q,"item":%q,"useful":true}`, article, item)
		if rec := postFeedback(router, body, "192.0.2.4:1234", user); rec.Code != http.StatusOK {
			t.Fatalf("%s: got %d, want 200", key, rec.Code)
		}
		if got := store.calls[len(store.calls)-1]; got != (memKey{"2026-12-01", article, item, true}) {
			t.Fatalf("stored %+v; expected only month, page, item and useful flag", got)
		}
	}
	for _, body := range []string{
		`{"page":"/nyheter/gpt-6-sol-luna-opus-5-5","item":"reaction:unknown","useful":true}`,
		`{"page":"/nyheter/no-such-article","item":"reaction:heart","useful":true}`,
		`{"page":"/nyheter/juli-2026","item":"reaction:heart","useful":true}`,
		`{"page":"/nyheter/[slug]","item":"reaction:heart","useful":true}`,
		`{"page":"/retningslinjer","item":"reaction:heart","useful":true}`,
		`{"page":"/nyheter/gpt-6-sol-luna-opus-5-5","item":"reaction:heart","useful":false}`,
		`{"page":"/nyheter/gpt-6-sol-luna-opus-5-5","item":"reaction:heart","useful":true,"identity":"private-oid"}`,
		`{"page":"/nyheter/gpt-6-sol-luna-opus-5-5","item":"reaction:heart","useful":true,"ip":"192.0.2.4"}`,
	} {
		if rec := postFeedback(router, body, "192.0.2.4:1234", nil); rec.Code != http.StatusBadRequest {
			t.Errorf("got %d, want 400 for %s", rec.Code, body)
		}
	}
	if len(store.calls) != 4 {
		t.Fatalf("stored %d reactions, want 4", len(store.calls))
	}

	_ = store.Increment(t.Context(), h.currentMonth().AddDate(0, -1, 0), article, "reaction:heart", true, Details{})
	_ = store.Increment(t.Context(), h.currentMonth(), "/nyheter/april-2026", "reaction:heart", true, Details{})
	_ = store.Increment(t.Context(), h.currentMonth(), article, "", true, Details{})
	_ = store.Increment(t.Context(), h.currentMonth(), article, "kom-i-gang", true, Details{})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/feedback?page="+url.QueryEscape(article), nil))
	var totals map[string]int64
	if err := json.Unmarshal(rec.Body.Bytes(), &totals); err != nil || rec.Code != http.StatusOK ||
		!maps.Equal(totals, map[string]int64{"thumbs-up": 1, "celebration": 1, "thinking": 1, "heart": 2}) {
		t.Fatalf("totals: status %d, got %s (%v)", rec.Code, rec.Body, err)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/feedback?page=/nyheter/no-such-article", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown article GET: got %d, want 400", rec.Code)
	}
}

func TestReactionTotalsCacheAndRateLimit(t *testing.T) {
	const article = "/nyheter/gpt-6-sol-luna-opus-5-5"
	store := newMemStore()
	h := NewHandlersWithStore(store, time.UTC)
	now := time.Date(2026, 12, 5, 8, 20, 3, 0, time.UTC)
	h.now = func() time.Time { return now }
	h.reactionLimiter.per = 4
	router := newTestRouter(h)
	get := func(page string, wantStatus int, wantHeart int64) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/feedback?page="+url.QueryEscape(page), nil))
		if rec.Code != wantStatus {
			t.Fatalf("%s: got status %d, want %d", page, rec.Code, wantStatus)
		}
		if wantStatus == http.StatusOK {
			var totals map[string]int64
			if err := json.Unmarshal(rec.Body.Bytes(), &totals); err != nil || totals["heart"] != wantHeart {
				t.Fatalf("%s: got %s (%v), want heart: %d", page, rec.Body, err, wantHeart)
			}
		}
	}
	post := func() {
		t.Helper()
		body := fmt.Sprintf(`{"page":%q,"item":"reaction:heart","useful":true}`, article)
		if rec := postFeedback(router, body, "192.0.2.1:4321", nil); rec.Code != http.StatusOK {
			t.Fatalf("POST: got %d, want 200", rec.Code)
		}
	}

	post()
	get(article, http.StatusOK, 1)
	post()
	get(article, http.StatusOK, 1)
	get("/nyheter/april-2026", http.StatusOK, 0)
	now = now.Add(reactionCacheTTL)
	get(article, http.StatusOK, 2)
	get(article, http.StatusTooManyRequests, 0)
	post()
}

func TestPostFeedbackValidation(t *testing.T) {
	store := newMemStore()
	h := NewHandlersWithStore(store, time.UTC)
	h.now = func() time.Time { return time.Date(2026, 12, 3, 14, 30, 0, 0, time.UTC) }
	h.anonLimiter.per = 100
	router := newTestRouter(h)

	badBodies := []struct {
		name string
		body string
	}{
		{"unknown page", `{"page":"/ukjent","useful":true}`},
		{"raw URL", `{"page":"https://ki-utvikling.nav.no/praksis","useful":true}`},
		{"query string on valid page", `{"page":"/min-side/budsjett?tab=1","useful":true}`},
		{"concrete news slug instead of template", `{"page":"/nyheter/min-artikkel","useful":true}`},
		{"concrete guide slug instead of template", `{"page":"/praksis/guide/kom-i-gang","useful":true}`},
		{"admin page not allowlisted", `{"page":"/admin/kostnad","useful":true}`},
		{"unknown item", `{"page":"/min-side/budsjett","item":"ukjent-rad","useful":true}`},
		{"missing useful", `{"page":"/praksis","item":""}`},
		{"user field rejected", `{"page":"/praksis","useful":true,"user":"ola"}`},
		{"trailing garbage", `{"page":"/praksis","useful":true}{}`},
	}

	for _, tc := range badBodies {
		t.Run(tc.name, func(t *testing.T) {
			rec := postFeedback(router, tc.body, "203.0.113.10:1234", nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("body %s: got %d (%s), want 400", tc.body, rec.Code, rec.Body.String())
			}
		})
	}
	if len(store.calls) != 0 {
		t.Fatalf("invalid requests must not write to store, got %d writes", len(store.calls))
	}

	// Valid page-level feedback (omitted item) and tip-level feedback (with item) upsert count+1.
	for _, body := range []string{
		`{"page":"/nav-pilot/guider/kom-i-gang","useful":true}`,
		`{"page":"/nav-pilot/guider/kom-i-gang","useful":true}`,
		`{"page":"/min-side/budsjett","item":"opus","useful":false}`,
		`{"page":"/praksis/guide/[slug]","item":"kom-i-gang","useful":true}`,
	} {
		rec := postFeedback(router, body, "203.0.113.10:1234", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("valid body %s: got %d (%s), want 200", body, rec.Code, rec.Body.String())
		}
	}
	if got := store.counts[memKey{month: "2026-12-01", page: "/nav-pilot/guider/kom-i-gang", item: "", useful: true}]; got != 2 {
		t.Errorf("page count = %d, want 2", got)
	}
	if got := store.counts[memKey{month: "2026-12-01", page: "/min-side/budsjett", item: "opus", useful: false}]; got != 1 {
		t.Errorf("tip count = %d, want 1", got)
	}
}

func TestAllowlistContainsOnlyCleanTemplates(t *testing.T) {
	if len(allowedPages) == 0 {
		t.Fatal("allowedPages must not be empty")
	}
	for p := range allowedPages {
		if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "?# ") || (p != "/" && strings.HasSuffix(p, "/")) {
			t.Errorf("invalid page template %q", p)
		}
		if strings.HasPrefix(p, "/admin") {
			t.Errorf("admin route %q must not be in allowedPages", p)
		}
	}
}

func TestNoIdentityStored(t *testing.T) {
	// 1. Verify the migration schema has only the 5 anonymous columns and no identity/timestamp fields.
	sqlBytes, err := os.ReadFile(filepath.Join("..", "budget", "migrations", "005_feedback.sql"))
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	sqlText := strings.ToLower(string(sqlBytes))
	for _, forbidden := range []string{"github_login", "navident", "email", "user_id", "ip_addr", "client_ip", "remote_addr", "created_at", "updated_at", "timestamptz", "free_text"} {
		if strings.Contains(sqlText, forbidden) {
			t.Errorf("005_feedback.sql must not contain %q", forbidden)
		}
	}
	for _, required := range []string{"create table feedback_counts", "month  date", "page   text", "item   text", "useful bool", "count  bigint", "primary key (month, page, item, useful)"} {
		if !strings.Contains(sqlText, required) {
			t.Errorf("005_feedback.sql missing %q", required)
		}
	}

	// 2. Verify a logged-in request stores only (YYYY-MM-01, page, item, useful).
	store := newMemStore()
	oslo, err := time.LoadLocation("Europe/Oslo")
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandlersWithStore(store, oslo)
	// 2026-12-31T23:30:00Z is 2027-01-01 in Oslo: stored month is 2027-01-01, no time-of-day.
	h.now = func() time.Time { return time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC) }
	router := newTestRouter(h)

	rec := postFeedback(router, `{"page":"/min-side/budsjett","item":"opus","useful":true}`, "198.51.100.77:5555", &auth.User{OID: "oid-hemlig"})
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 1 {
		t.Fatalf("got %d store writes, want 1", len(store.calls))
	}
	got := store.calls[0]
	if got != (memKey{month: "2027-01-01", page: "/min-side/budsjett", item: "opus", useful: true}) {
		t.Fatalf("stored %+v, want month-only anonymous key", got)
	}
}

func TestRateLimitingLoggedInAndAnonymous(t *testing.T) {
	store := newMemStore()
	h := NewHandlersWithStore(store, time.UTC)
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	h.loginLimiter = newWindowLimiter(2, time.Minute)
	h.anonLimiter = newWindowLimiter(2, time.Minute)
	router := newTestRouter(h)

	body := `{"page":"/praksis","useful":true}`
	ola := &auth.User{OID: "oid-ola", Email: "ola@nav.no", NAVident: "Z000001"}
	kari := &auth.User{Sub: "sub-kari", Email: "kari@nav.no", NAVident: "Z000002"}

	// Logged-in user (oid): 2 allowed, 3rd returns 429; another logged-in user (sub) is unaffected.
	for i := 1; i <= 2; i++ {
		if rec := postFeedback(router, body, "10.0.0.1:1000", ola); rec.Code != http.StatusOK {
			t.Fatalf("ola call %d: got %d, want 200", i, rec.Code)
		}
	}
	if rec := postFeedback(router, body, "10.0.0.1:1001", ola); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("ola 3rd call: got %d, want 429", rec.Code)
	}
	if rec := postFeedback(router, body, "10.0.0.1:1002", kari); rec.Code != http.StatusOK {
		t.Fatalf("kari call: got %d, want 200", rec.Code)
	}

	// Anonymous client: 2 allowed, 3rd returns 429; different peer IP is unaffected.
	for i := 1; i <= 2; i++ {
		if rec := postFeedback(router, body, "203.0.113.10:1234", nil); rec.Code != http.StatusOK {
			t.Fatalf("anon A call %d: got %d, want 200", i, rec.Code)
		}
	}
	if rec := postFeedback(router, body, "203.0.113.10:5678", nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("anon A 3rd call: got %d, want 429", rec.Code)
	}
	if rec := postFeedback(router, body, "203.0.113.11:1234", nil); rec.Code != http.StatusOK {
		t.Fatalf("anon B call: got %d, want 200", rec.Code)
	}

	// After the window elapses, both are allowed again.
	now = now.Add(time.Minute)
	if rec := postFeedback(router, body, "10.0.0.1:1003", ola); rec.Code != http.StatusOK {
		t.Fatalf("ola after window: got %d, want 200", rec.Code)
	}
	if rec := postFeedback(router, body, "203.0.113.10:9999", nil); rec.Code != http.StatusOK {
		t.Fatalf("anon A after window: got %d, want 200", rec.Code)
	}
}

func TestCallerKeyUsesOnlyOIDOrSub(t *testing.T) {
	// Token with only email/NAVident/resolved identity (no oid/sub) does not produce a login key.
	reqNoClaims := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", nil)
	ctx := context.WithValue(reqNoClaims.Context(), auth.UserContextKey, &auth.User{
		Email:             "ola@nav.no",
		NAVident:          "Z000001",
		PreferredUsername: "ola@nav.no",
	})
	ctx = context.WithValue(ctx, auth.ResolvedIdentityContextKey, &auth.ResolvedIdentity{GitHubUsername: "ola", Source: "saml"})
	if key, ok := callerKey(reqNoClaims.WithContext(ctx)); ok || key != "" {
		t.Fatalf("callerKey without oid/sub = (%q, %v), want (\"\", false)", key, ok)
	}

	// OID takes precedence and ignores resolved identity.
	reqOID := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", nil)
	ctxOID := context.WithValue(reqOID.Context(), auth.UserContextKey, &auth.User{OID: "oid-1", Sub: "sub-1", Email: "ola@nav.no"})
	ctxOID = context.WithValue(ctxOID, auth.ResolvedIdentityContextKey, &auth.ResolvedIdentity{GitHubUsername: "ola", Source: "saml"})
	if key, ok := callerKey(reqOID.WithContext(ctxOID)); !ok || key != "oid:oid-1" {
		t.Fatalf("callerKey with oid = (%q, %v), want (\"oid:oid-1\", true)", key, ok)
	}

	// Sub works when OID is absent.
	reqSub := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", nil)
	ctxSub := context.WithValue(reqSub.Context(), auth.UserContextKey, &auth.User{Sub: "sub-2"})
	if key, ok := callerKey(reqSub.WithContext(ctxSub)); !ok || key != "sub:sub-2" {
		t.Fatalf("callerKey with sub = (%q, %v), want (\"sub:sub-2\", true)", key, ok)
	}
}

func TestAdminFeedbackCountsAndGate(t *testing.T) {
	const group = "11111111-2222-3333-4444-555555555555"
	t.Setenv(auth.AdminGroupEnv, group)

	store := newMemStore()
	h := NewHandlersWithStore(store, time.UTC)
	h.now = func() time.Time { return time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC) }
	router := newTestRouter(h)

	dec := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	for range 3 {
		_ = store.Increment(context.Background(), dec, "/retningslinjer", "", true, Details{})
	}
	_ = store.Increment(context.Background(), dec, "/retningslinjer", "", false, Details{})

	for range 4 {
		_ = store.Increment(context.Background(), dec, "/min-side/budsjett", "opus", true, Details{})
	}
	_ = store.Increment(context.Background(), dec, "/min-side/budsjett", "opus", false, Details{})
	store.counts[memKey{month: dec.Format(time.DateOnly), page: "/tips", useful: true}] = 0

	// Different month: must not leak into 2026-12.
	for range 10 {
		_ = store.Increment(context.Background(), nov, "/praksis", "", true, Details{})
	}

	// Non-admin gets 404.
	reqNonAdmin := httptest.NewRequest(http.MethodGet, "/api/v1/admin/feedback?month=2026-12", nil)
	reqNonAdmin = reqNonAdmin.WithContext(context.WithValue(reqNonAdmin.Context(), auth.UserContextKey, &auth.User{Groups: []string{"other"}}))
	recNonAdmin := httptest.NewRecorder()
	router.ServeHTTP(recNonAdmin, reqNonAdmin)
	if recNonAdmin.Code != http.StatusNotFound {
		t.Fatalf("non-admin: got %d, want 404", recNonAdmin.Code)
	}

	// Invalid month gets 400 for admin.
	reqBadMonth := httptest.NewRequest(http.MethodGet, "/api/v1/admin/feedback?month=2026-13", nil)
	reqBadMonth = reqBadMonth.WithContext(context.WithValue(reqBadMonth.Context(), auth.UserContextKey, &auth.User{Groups: []string{group}}))
	recBadMonth := httptest.NewRecorder()
	router.ServeHTTP(recBadMonth, reqBadMonth)
	if recBadMonth.Code != http.StatusBadRequest {
		t.Fatalf("bad month: got %d, want 400", recBadMonth.Code)
	}

	reqAdmin := httptest.NewRequest(http.MethodGet, "/api/v1/admin/feedback?month=2026-12", nil)
	reqAdmin = reqAdmin.WithContext(context.WithValue(reqAdmin.Context(), auth.UserContextKey, &auth.User{Groups: []string{group}}))
	recAdmin := httptest.NewRecorder()
	router.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK {
		t.Fatalf("admin: got %d (%s), want 200", recAdmin.Code, recAdmin.Body.String())
	}
	if !strings.Contains(recAdmin.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected no-store Cache-Control, got %q", recAdmin.Header().Get("Cache-Control"))
	}

	var resp struct {
		Month       string             `json:"month"`
		OldestMonth string             `json:"oldestMonth"`
		Rows        []AdminFeedbackRow `json:"rows"`
	}
	if err := json.Unmarshal(recAdmin.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Month != "2026-12" || resp.OldestMonth != "2026-01" || len(resp.Rows) != 3 {
		t.Fatalf("got month=%q oldestMonth=%q rows=%+v, want 2026-12 and 2026-01 with 3 rows", resp.Month, resp.OldestMonth, resp.Rows)
	}

	// Rows are sorted by (page, item): /min-side/budsjett comes before /retningslinjer.
	tipRow := resp.Rows[0]
	if tipRow.Page != "/min-side/budsjett" || tipRow.Item != "opus" || tipRow.TooFew {
		t.Fatalf("tip row = %+v, want visible /min-side/budsjett opus", tipRow)
	}
	if tipRow.Useful != 4 || tipRow.NotUseful != 1 || tipRow.Total != 5 || tipRow.UsefulPct == nil || *tipRow.UsefulPct != 80 {
		t.Fatalf("tip row counts = %+v, want 4/1/5/80%%", tipRow)
	}

	t.Run("four answers are returned with exact counts", func(t *testing.T) {
		row := resp.Rows[1]
		if row.Page != "/retningslinjer" || row.Item != "" || row.TooFew {
			t.Fatalf("row = %+v, want visible /retningslinjer", row)
		}
		if row.Useful != 3 || row.NotUseful != 1 || row.Total != 4 || row.UsefulPct == nil || *row.UsefulPct != 75 {
			t.Fatalf("row counts = %+v, want 3/1/4/75%%", row)
		}
	})
	if row := resp.Rows[2]; row != (AdminFeedbackRow{Page: "/tips"}) {
		t.Fatalf("row = %+v, want zero counts and no percentage for /tips", row)
	}
}

func feedbackTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" && os.Getenv("COPILOT_API_REQUIRE_PG") == "1" {
		t.Fatal("COPILOT_API_REQUIRE_PG=1 needs TEST_DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("feedback_test_%x", suffix)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ident := pgx.Identifier{schema}.Sanitize()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
		pool.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+ident+" CASCADE")
		pool.Close()
	})

	for _, migration := range []string{"005_feedback.sql", "006_feedback_details.sql"} {
		sqlBytes, err := os.ReadFile(filepath.Join("..", "budget", "migrations", migration))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(sqlBytes)); err != nil {
			t.Fatalf("apply %s: %v", migration, err)
		}
	}
	return pool
}

func TestFeedbackPostgresIntegration(t *testing.T) {
	pool := feedbackTestPool(t)
	ctx := context.Background()
	store := &PostgresStore{pool: func(context.Context) (*pgxpool.Pool, error) { return pool, nil }}
	month := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := store.Increment(ctx, month, "/min-side/budsjett", "opus", true, Details{}); err != nil {
		t.Fatal(err)
	}
	if err := store.Increment(ctx, month, "/min-side/budsjett", "opus", true, Details{}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ListMonth(ctx, month)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Count != 2 || !rows[0].Useful {
		t.Fatalf("got rows %+v, want 1 row with count 2", rows)
	}
	const article = "/nyheter/gpt-6-sol-luna-opus-5-5"
	for _, m := range []time.Time{month, month.AddDate(0, -1, 0)} {
		if err := store.Increment(ctx, m, article, "reaction:heart", true, Details{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []string{"", "kom-i-gang"} {
		if err := store.Increment(ctx, month, article, item, true, Details{}); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	newTestRouter(NewHandlersWithStore(store, time.UTC)).ServeHTTP(rec,
		httptest.NewRequest(http.MethodGet, "/api/v1/feedback?page="+url.QueryEscape(article), nil))
	var totals map[string]int64
	if err := json.Unmarshal(rec.Body.Bytes(), &totals); err != nil || rec.Code != http.StatusOK ||
		!maps.Equal(totals, map[string]int64{"thumbs-up": 0, "celebration": 0, "thinking": 0, "heart": 2}) {
		t.Fatalf("totals: status %d, got %s (%v)", rec.Code, rec.Body, err)
	}
}

func TestAllowlistHasAppTilgangRoutes(t *testing.T) {
	for _, p := range []string{
		"/fleet/app-tilgang",
		"/fleet/app-tilgang/[namespace]/ny",
		"/fleet/app-tilgang/[namespace]/[name]",
		"/fleet/app-tilgang/[namespace]/[name]/endre",
	} {
		if _, ok := allowedPages[p]; !ok {
			t.Errorf("allowedPages is missing %q (see apps/my-copilot/src/lib/feedback-routes.ts)", p)
		}
	}
}
