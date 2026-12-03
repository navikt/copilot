package jobs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/navikt/copilot/apps/copilot-metrics/internal/fetchers"
)

type fakeSeries struct {
	labels map[string]string
	value  string
}

// fakeMimir answers each query with the series registered for the first
// matching substring, and records every query and its time.
func fakeMimir(t *testing.T, answers map[string][]fakeSeries) (*fetchers.MimirClient, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Scope-OrgID") != "nais" {
			http.Error(w, "no org", http.StatusUnauthorized)
			return
		}
		q := r.URL.Query().Get("query")
		seen = append(seen, q+" @"+r.URL.Query().Get("time"))
		var res []map[string]any
		for sub, series := range answers {
			if strings.Contains(q, sub) {
				for _, s := range series {
					res = append(res, map[string]any{"metric": s.labels, "value": []any{0, s.value}})
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": res}})
	}))
	t.Cleanup(srv.Close)
	return &fetchers.MimirClient{BaseURL: srv.URL, HTTP: srv.Client()}, &seen
}

func TestRunMimirDailyEmptyDayFailsWithoutWipe(t *testing.T) {
	m, _ := fakeMimir(t, map[string][]fakeSeries{})
	d := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	// A nil BigQueryClient proves ReplaceMimirDay was not called, as any write attempt panics.
	err := runMimirDaily(context.Background(), m, nil, d, d)
	if err == nil || !strings.Contains(err.Error(), "Mimir returned no rows") {
		t.Fatalf("expected 'Mimir returned no rows' error, got %v", err)
	}
}

func TestMimirRange(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	day := func(s string) time.Time { d, _ := time.Parse("2006-01-02", s); return d }
	for _, c := range []struct {
		name, from, to string
		backfill       bool
		wantFrom       string
		wantTo         string
		wantErr        bool
	}{
		{name: "default yesterday", wantFrom: "2026-12-02", wantTo: "2026-12-02"},
		{name: "backfill 89 days", backfill: true, wantFrom: "2026-09-05", wantTo: "2026-12-02"},
		{name: "backfill resume", backfill: true, from: "2026-10-01", wantFrom: "2026-10-01", wantTo: "2026-12-02"},
		{name: "backfill past retention", backfill: true, from: "2026-09-04", wantErr: true},
		{name: "normal run capped at 60 days", from: "2026-09-05", wantErr: true},
		{name: "future", to: "2026-12-03", wantErr: true},
	} {
		from, to, err := mimirRange(now, c.from, c.to, c.backfill)
		if c.wantErr {
			if err == nil {
				t.Errorf("%s: want error, got %s..%s", c.name, from, to)
			}
			continue
		}
		if err != nil || !from.Equal(day(c.wantFrom)) || !to.Equal(day(c.wantTo)) {
			t.Errorf("%s: got %s..%s, %v", c.name, from.Format("2006-01-02"), to.Format("2006-01-02"), err)
		}
	}
}
