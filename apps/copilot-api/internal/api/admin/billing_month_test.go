package admin

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBillingMonthBoundsAtOsloRollover(t *testing.T) {
	now := time.Date(2026, 12, 31, 23, 5, 0, 0, time.UTC)
	for _, tc := range []struct {
		input string
		want  string
	}{
		{"", "2026-12"},
		{"2024-01", "2024-01"},
		{"2027-02", "2027-02"},
		{"2027-03", ""},
	} {
		req := httptest.NewRequest(http.MethodGet, "/?month="+tc.input, nil)
		month, ok := billingMonth(httptest.NewRecorder(), req, now)
		got := ""
		if ok {
			got = month.Format("2006-01")
		}
		if got != tc.want {
			t.Errorf("month %q = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestAdminMonthlyRejectsNextUTCYearWithoutMonth(t *testing.T) {
	h := &Handlers{} // A query would panic because no BigQuery client is configured.
	now := time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/billing/monthly?year=2027", nil)
	rec := httptest.NewRecorder()
	h.handleAdminMonthly(rec, req, now)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestBillingHandlersRejectUnsupportedMonths(t *testing.T) {
	h := &Handlers{} // A query would panic because no BigQuery client is configured.
	for path, handler := range map[string]http.HandlerFunc{
		"cost-forecast":   h.HandleCostForecast,
		"budget-pressure": h.HandleAdminBudgetPressure,
		"monthly":         h.HandleAdminMonthly,
	} {
		for _, month := range []string{"9999-12", "0000-01", "2023-12"} {
			t.Run(path+"/"+month, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/billing/"+path+"?month="+month, nil)
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusBadRequest {
					t.Errorf("status = %d, want 400", rec.Code)
				}
			})
		}
	}
}
