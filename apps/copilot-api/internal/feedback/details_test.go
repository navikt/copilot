package feedback

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
)

func TestFeedbackTextLimit(t *testing.T) {
	store := newMemStore()
	router := newTestRouter(NewHandlersWithStore(store, time.UTC))
	for _, target := range []string{`"page":"/praksis"`, `"page":"/verktoy","item":"agent:accessibility-agent"`} {
		for _, tc := range []struct{ n, want int }{{1000, http.StatusOK}, {1001, http.StatusBadRequest}} {
			body := `{` + target + `,"useful":true,"freeText":"` + strings.Repeat("👍", tc.n) + `"}`
			if rec := postFeedback(router, body, "", nil); rec.Code != tc.want {
				t.Fatalf("%s, %d characters: got %d, want %d", target, tc.n, rec.Code, tc.want)
			}
		}
	}
	if len(store.calls) != 2 {
		t.Fatalf("got %d writes, want two", len(store.calls))
	}
}

func TestRetentionWithoutDatabase(t *testing.T) {
	previous := retentionLastSuccess.Swap(0)
	t.Cleanup(func() { retentionLastSuccess.Store(previous) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var h *Handlers
	h.RunRetention(ctx, time.Minute)
	if retentionLastSuccess.Load() == 0 {
		t.Fatal("retention without a database did not mark success")
	}
}

func TestFeedbackDetailsPostgres(t *testing.T) {
	pool := feedbackTestPool(t)
	ctx := context.Background()
	store := &PostgresStore{pool: func(context.Context) (*pgxpool.Pool, error) { return pool, nil }}
	h := NewHandlersWithStore(store, time.UTC)
	h.now = func() time.Time { return time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) }
	router := newTestRouter(h)
	const summary = `"usageSummary":{"models":["claude_opus"],"expensiveShare":100,"raisesThisMonth":1}`
	const budget = `{"page":"/min-side/budsjett","item":"opus","useful":true,`

	t.Run("summary requires opt-in", func(t *testing.T) {
		for _, tc := range []struct {
			body string
			want int
		}{
			{budget + `"freeText":"råd",` + summary + `}`, http.StatusOK},
			{`{"page":"/min-side/budsjett","useful":true,"shareUsage":true,` + summary + `}`, http.StatusBadRequest},
			{budget + `"shareUsage":true,` + summary + `}`, http.StatusOK},
		} {
			if rec := postFeedback(router, tc.body, "", nil); rec.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		}
		var unauthorized, optedIn int
		if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE free_text IS NOT NULL AND usage_summary IS NOT NULL),
			count(*) FILTER (WHERE free_text IS NULL AND usage_summary IS NOT NULL) FROM feedback_details`).Scan(&unauthorized, &optedIn); err != nil {
			t.Fatal(err)
		}
		if unauthorized != 0 || optedIn != 1 {
			t.Fatalf("summary stored with no consent %d times and with consent %d times", unauthorized, optedIn)
		}
		var sharedID string
		if err := pool.QueryRow(ctx, `SELECT id::text FROM feedback_details WHERE usage_summary IS NOT NULL`).Scan(&sharedID); err != nil {
			t.Fatal(err)
		}
		details, err := store.ReadDetail(ctx, h.retentionCutoff(), sharedID, "admin-reader")
		if err != nil || !details.UsageSummary.valid() || *details.UsageSummary.RaisesThisMonth != 1 {
			t.Fatalf("could not read the opted-in summary: %+v (%v)", details, err)
		}
	})
	if rec := postFeedback(router, `{"page":"/verktoy","item":"agent:accessibility-agent","useful":true,"freeText":"revisjon"}`, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("store tool feedback: %d %s", rec.Code, rec.Body)
	}
	var id string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM feedback_details WHERE free_text = 'revisjon'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	const group = "admin-group"
	t.Setenv(auth.AdminGroupEnv, group)
	read := func(id string, groups ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/feedback/details?id="+id, nil)
		ctx := context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Groups: groups})
		ctx = context.WithValue(ctx, auth.ResolvedIdentityContextKey, &auth.ResolvedIdentity{GitHubUsername: "admin-reader"})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req.WithContext(ctx))
		return rec
	}
	t.Run("non-admin cannot read", func(t *testing.T) {
		if rec := read(id, "other"); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "revisjon") {
			t.Fatalf("non-admin got %d: %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("expired detail still in the database returns not found", func(t *testing.T) {
		month := h.currentMonth().AddDate(0, -12, 0)
		if err := store.Increment(ctx, month, toolPage, "agent:accessibility-agent", true, Details{FreeText: "utløpt"}); err != nil {
			t.Fatal(err)
		}
		rows, err := store.ListDetails(ctx, month)
		if err != nil || len(rows) != 1 {
			t.Fatalf("expected one expired detail before cleanup, got %d (%v)", len(rows), err)
		}
		if rec := read(rows[0].ID, group); rec.Code != http.StatusNotFound {
			t.Fatalf("expired detail: got %d, want 404", rec.Code)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/feedback/entries?month="+month.Format("2006-01"), nil)
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Groups: []string{group}}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
			t.Fatalf("expired month: got %d and %q, want 200 and []", rec.Code, rec.Body.String())
		}
	})
	t.Run("each read requires a committed audit entry", func(t *testing.T) {
		for want := 1; want <= 2; want++ {
			rec := read(id, group)
			var details Details
			if err := json.Unmarshal(rec.Body.Bytes(), &details); rec.Code != http.StatusOK || err != nil || details.FreeText != "revisjon" {
				t.Fatalf("read: %d %s (%v)", rec.Code, rec.Body.String(), err)
			}
			var count int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM feedback_audit
				WHERE feedback_id = $1 AND actor = 'admin-reader' AND action = 'feedback_detail_read'`, id).Scan(&count); err != nil || count != want {
				t.Fatalf("got %d audit rows, want %d (%v)", count, want, err)
			}
		}
		if _, err := pool.Exec(ctx, `CREATE TABLE audit_actors_for_test (actor text PRIMARY KEY);
			ALTER TABLE feedback_audit ADD FOREIGN KEY (actor) REFERENCES audit_actors_for_test(actor)
			DEFERRABLE INITIALLY DEFERRED NOT VALID`); err != nil {
			t.Fatal(err)
		}
		if rec := read(id, group); rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "revisjon") {
			t.Fatalf("failed audit commit returned %d: %s", rec.Code, rec.Body.String())
		}
		if _, err := pool.Exec(ctx, `ALTER TABLE feedback_audit DROP CONSTRAINT feedback_audit_actor_fkey`); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("retention expires details and audit rows without changing counts", func(t *testing.T) {
		if err := store.Increment(ctx, h.currentMonth().AddDate(0, -11, 0), "/praksis", "", true, Details{FreeText: "tekst"}); err != nil {
			t.Fatal(err)
		}
		yearAgo := h.now().AddDate(-1, 0, 0)
		if _, err := pool.Exec(ctx, `INSERT INTO feedback_audit (feedback_id, actor, action, created_at)
			VALUES ($1, 'older-reader', 'feedback_detail_read', $2), ($1, 'recent-reader', 'feedback_detail_read', $3)`,
			id, yearAgo.Add(-time.Second), yearAgo); err != nil {
			t.Fatal(err)
		}
		if err := store.DeleteExpired(ctx, h.retentionCutoff(), h.auditCutoff()); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ months, count int }{{-12, 0}, {-11, 1}} {
			month := h.currentMonth().AddDate(0, tc.months, 0)
			rows, err := store.ListDetails(ctx, month)
			if err != nil || len(rows) != tc.count {
				t.Fatalf("%s: got %d details, want %d (%v)", month, len(rows), tc.count, err)
			}
			counts, err := store.ListMonth(ctx, month)
			if err != nil || len(counts) != 1 || counts[0].Count != 1 {
				t.Fatalf("%s: counter changed: %v (%v)", month, counts, err)
			}
		}
		var expired, kept int
		if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE actor = 'older-reader'),
			count(*) FILTER (WHERE actor = 'recent-reader') FROM feedback_audit`).Scan(&expired, &kept); err != nil || expired != 0 || kept != 1 {
			t.Fatalf("audit rows after cleanup: expired = %d, kept = %d (%v)", expired, kept, err)
		}
	})
	t.Run("detail schema contains no identity, IP or precise timestamp", func(t *testing.T) {
		rows, err := pool.Query(ctx, `SELECT column_name FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'feedback_details' ORDER BY column_name`)
		if err != nil {
			t.Fatal(err)
		}
		columns, err := pgx.CollectRows(rows, pgx.RowTo[string])
		want := []string{"free_text", "id", "item", "month", "page", "usage_summary", "useful"}
		if err != nil || !slices.Equal(columns, want) {
			t.Fatalf("got %v, want %v (%v)", columns, want, err)
		}
	})
}
