package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/admin"
	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/config"
)

// The route must sit behind requireAdmin: Nav's bill is for admins only.
func TestAdminMonthlyRouteRequiresAdmin(t *testing.T) {
	const group = "11111111-2222-3333-4444-555555555555"
	t.Setenv(auth.AdminGroupEnv, group)
	for _, tc := range []struct {
		groups []string
		query  string
		want   int
		zone   *time.Location
	}{
		{[]string{group}, "", http.StatusOK, time.UTC},
		{[]string{group}, "?year=2026&month=2026-01", http.StatusOK, bqstore.Oslo},
		{[]string{"other"}, "", http.StatusNotFound, nil},
	} {
		bq := &adminQuerier{}
		router := API(&config.Config{}, nil, admin.New(admin.Deps{BQ: bq}), nil, nil, auth.NewIdentityResolverChain(), nil, nil)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/billing/monthly"+tc.query, nil)
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Groups: tc.groups}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("query %q, groups %v: got %d, want %d", tc.query, tc.groups, rec.Code, tc.want)
		}
		if tc.zone != nil && (bq.monthlyCutoff.IsZero() || bq.monthlyCutoff.Location() != tc.zone) {
			t.Errorf("query %q: cutoff = %s, want a time in %s", tc.query, bq.monthlyCutoff, tc.zone)
		}
	}
}
