package feedback

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const testTool = "agent:accessibility-agent"

func TestToolAllowlistMatchesManifest(t *testing.T) {
	data, err := os.ReadFile("../../../my-copilot/src/lib/copilot-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Items []struct{ Type, ID string }
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, item := range manifest.Items {
		switch item.Type {
		case "agent", "skill", "instruction":
			keys = append(keys, item.Type+":"+item.ID)
		}
	}
	slices.Sort(keys)
	if want := strings.Join(slices.Compact(keys), "\n") + "\n"; toolItemKeys != want {
		t.Fatal("tool allowlist differs from the manifest; run mise run generate")
	}
}

func TestRejectUnknownToolKey(t *testing.T) {
	store := newMemStore()
	router := newTestRouter(NewHandlersWithStore(store, time.UTC))
	for _, tc := range []struct{ page, item string }{
		{toolPage, "unknown:accessibility-agent"},
		{toolPage, "agent:no-such-agent"},
		{toolPage, "skill:accessibility-agent"},
		{toolPage, "tip:copilot-bruk:ny-variant"},
		{toolPage, "opus"},
		{"/praksis", testTool},
	} {
		body := fmt.Sprintf(`{"page":%q,"item":%q,"useful":true}`, tc.page, tc.item)
		if rec := postFeedback(router, body, "", nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", body, rec.Code)
		}
	}
	if len(store.calls) != 0 {
		t.Fatalf("invalid feedback reached the store: %v", store.calls)
	}
}

func TestAcceptToolVotesAndLegacyPageFeedback(t *testing.T) {
	store := newMemStore()
	router := newTestRouter(NewHandlersWithStore(store, time.UTC))
	for _, body := range []string{
		`{"page":"/verktoy","item":"agent:accessibility-agent","useful":false}`,
		`{"page":"/verktoy","item":"skill:klarsprak","useful":true}`,
		`{"page":"/verktoy","item":"instruction:kotlin","useful":true}`,
		`{"page":"/verktoy","useful":true}`,
	} {
		if rec := postFeedback(router, body, "", nil); rec.Code != http.StatusOK {
			t.Errorf("%s: got %d, want 200", body, rec.Code)
		}
	}
}

type toolTotalsStore struct {
	*memStore
	reads int
}

func (s *toolTotalsStore) ToolTotals(context.Context) (map[string]ToolVotes, error) {
	s.reads++
	return map[string]ToolVotes{testTool: {Useful: int64(s.reads)}}, nil
}

func getToolTotals(router http.Handler) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/feedback?page=/verktoy", nil))
	return rec
}

func TestToolTotalsCache(t *testing.T) {
	store := &toolTotalsStore{memStore: newMemStore()}
	h := NewHandlersWithStore(store, time.UTC)
	now := time.Now()
	h.now = func() time.Time { return now }
	router := newTestRouter(h)
	first, second := getToolTotals(router), getToolTotals(router)
	if first.Code != http.StatusOK || second.Code != http.StatusOK || first.Body.String() != second.Body.String() || store.reads != 1 {
		t.Fatalf("expected two identical responses from one read; got %d, %d and %d reads", first.Code, second.Code, store.reads)
	}
	now = now.Add(reactionCacheTTL)
	if rec := getToolTotals(router); rec.Code != http.StatusOK || rec.Body.String() == first.Body.String() || store.reads != 2 {
		t.Fatalf("expected fresh counts after expiry; got %d and %d reads", rec.Code, store.reads)
	}
}

func TestToolTotalsHaveOwnRateLimit(t *testing.T) {
	h := NewHandlersWithStore(&toolTotalsStore{memStore: newMemStore()}, time.UTC)
	h.toolLimiter.per = 1
	h.reactionLimiter.per = 1
	router := newTestRouter(h)
	if rec := getToolTotals(router); rec.Code != http.StatusOK {
		t.Fatalf("first GET: got %d, want 200", rec.Code)
	}
	if rec := getToolTotals(router); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second GET: got %d, want 429", rec.Code)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/feedback?page=/nyheter/april-2026", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("news GET: got %d, want 200", rec.Code)
	}
	if rec := postFeedback(router, `{"page":"/verktoy","item":"agent:accessibility-agent","useful":false}`, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST: got %d, want 200", rec.Code)
	}
}

func TestPublicToolTotalsContainOnlyCounts(t *testing.T) {
	pool := feedbackTestPool(t)
	store := &PostgresStore{pool: func(context.Context) (*pgxpool.Pool, error) { return pool, nil }}
	h := NewHandlersWithStore(store, time.UTC)
	month := h.currentMonth()
	for _, row := range []struct {
		month      time.Time
		page, item string
		useful     bool
	}{
		{month, toolPage, testTool, true},
		{month.AddDate(0, -12, 0), toolPage, testTool, true},
		{month, toolPage, testTool, false},
		{month, toolPage, "", true},
		{month, toolPage, "agent:retired", true},
		{month, "/praksis", testTool, true},
	} {
		if err := store.Increment(t.Context(), row.month, row.page, row.item, row.useful, Details{FreeText: "private feedback"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.DeleteExpired(t.Context(), h.retentionCutoff(), h.auditCutoff()); err != nil {
		t.Fatal(err)
	}
	rec := getToolTotals(newTestRouter(h))
	var totals map[string]map[string]int64
	if err := json.Unmarshal(rec.Body.Bytes(), &totals); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s (%v)", rec.Code, rec.Body, err)
	}
	if len(totals) != len(allowedToolItems) {
		t.Fatalf("got %d entries, want %d", len(totals), len(allowedToolItems))
	}
	for _, key := range allowedToolItems {
		var useful, notUseful int64
		if key == testTool {
			useful, notUseful = 2, 1
		}
		votes := totals[key]
		up, hasUp := votes["useful"]
		down, hasDown := votes["notUseful"]
		if len(votes) != 2 || !hasUp || !hasDown || up != useful || down != notUseful {
			t.Fatalf("%s: got %v, want only useful=%d and notUseful=%d", key, votes, useful, notUseful)
		}
	}
}
