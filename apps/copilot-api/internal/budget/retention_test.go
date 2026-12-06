package budget

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// F22/F23: at 00:30 on 1 January 2027 (Oslo) free text from 2026 is gone, the
// category stays, rows of 2027 are untouched, and 400-day-old rows are deleted.
func TestBudgetRetention(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	oslo, _ := time.LoadLocation("Europe/Oslo")
	now := time.Date(2027, 1, 1, 0, 30, 0, 0, oslo)
	e.h.now = func() time.Time { return now }
	if _, err := e.h.store.get(context.Background()); err != nil {
		t.Fatal(err)
	}
	ins := `INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, free_text, status, created_at)
		VALUES ($1, $1, '2026-12-01', 150, 300, 'testing', 'annet', 'spare_tid', 'hemmelig', $2, $3)`
	e.exec(ins, "lastyear", "applied", now.Add(-time.Hour))       // 23:30 on 31 Dec 2026
	e.exec(ins, "thisyear", "applied", now.Add(-time.Minute))     // 00:29 on 1 Jan 2027
	e.exec(ins, "old", "failed", now.AddDate(0, 0, -401))         // past 400 days
	e.exec(ins, "oldpending", "pending", now.AddDate(0, 0, -401)) // in flight: kept
	e.exec(`INSERT INTO budget_audit (raise_id, actor, action, dry_run) SELECT id, 'system', 'raise', false FROM budget_raises WHERE github_login = 'old'`)
	e.exec(`INSERT INTO budget_profiles (github_login, team_id, role, updated_at) VALUES ('stale', 'a', 'annet', $1), ('active', 'a', 'annet', $2)`,
		now.AddDate(0, 0, -401), now.AddDate(0, 0, -399))

	for range 2 { // idempotent
		if err := e.h.runRetention(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	checks := map[string]int{
		"SELECT count(*) FROM budget_raises WHERE github_login = 'lastyear' AND free_text IS NULL AND category = 'testing'": 1,
		"SELECT count(*) FROM budget_raises WHERE github_login = 'thisyear' AND free_text = 'hemmelig'":                     1,
		"SELECT count(*) FROM budget_raises WHERE github_login = 'old'":                                                     0,
		"SELECT count(*) FROM budget_raises WHERE github_login = 'oldpending'":                                              1,
		"SELECT count(*) FROM budget_audit WHERE raise_id IS NULL":                                                          1,
		"SELECT count(*) FROM budget_profiles WHERE github_login = 'stale'":                                                 0,
		"SELECT count(*) FROM budget_profiles WHERE github_login = 'active'":                                                1,
	}
	for q, want := range checks {
		if got := e.count(q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	// The pending row is still past its limit, so the alert gauge fires.
	if got := budgetRetentionOverdue.Load(); got != 1 {
		t.Errorf("overdue = %d, want 1", got)
	}
	if got := budgetOldestFreeTextDays.Load(); got != 0 {
		t.Errorf("oldest free text = %d days, want 0", got)
	}
	if m := BudgetRetentionMetrics(); !strings.Contains(m, "copilot_api_budget_oldest_row_days 401") {
		t.Errorf("metrics: %s", m)
	}
}

func TestBudgetAuditRetention(t *testing.T) {
	oslo, err := time.LoadLocation("Europe/Oslo")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		now, cutoff  time.Time
		insideOffset time.Duration
	}{
		{"daylight saving", time.Date(2027, 3, 28, 12, 0, 0, 0, oslo), time.Date(2025, 3, 28, 12, 0, 0, 0, oslo), time.Microsecond},
		{"daylight saving gap", time.Date(2027, 3, 30, 2, 30, 0, 0, oslo), time.Date(2025, 3, 30, 3, 0, 0, 0, oslo), 15 * time.Minute},
		{"daylight saving fold", time.Date(2027, 10, 26, 2, 30, 0, 0, oslo), time.Date(2025, 10, 26, 0, 30, 0, 0, time.UTC), 15 * time.Minute},
		{"leap day", time.Date(2028, 2, 29, 12, 0, 0, 0, oslo), time.Date(2026, 2, 28, 12, 0, 0, 0, oslo), time.Microsecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBudgetEnv(t, openBudgetTestDB(t))
			e.h.now = func() time.Time { return tc.now.UTC() }
			e.exec(`INSERT INTO budget_audit (actor, action, dry_run, at) VALUES
				('older', 'free_text_read', false, $1), ('boundary', 'raise', false, $2), ('inside', 'retry', false, $3)`,
				tc.cutoff.Add(-time.Microsecond), tc.cutoff, tc.cutoff.Add(tc.insideOffset))

			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			if err := e.h.runRetention(t.Context()); err != nil {
				t.Fatal(err)
			}
			for actor, want := range map[string]int{"older": 0, "boundary": 1, "inside": 1} {
				if got := e.count(`SELECT count(*) FROM budget_audit WHERE actor = $1`, actor); got != want {
					t.Errorf("%s audit rows = %d, want %d", actor, got, want)
				}
			}
			if !strings.Contains(logs.String(), " audit_deleted=1\n") {
				t.Error("retention log missing audit_deleted=1")
			}
		})
	}
}

func TestBudgetAuditRetentionRejectsInvalidCutoff(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	now := e.h.now()
	e.exec(`INSERT INTO budget_audit (actor, action, dry_run, at) VALUES ('system', 'raise', false, $1)`, now)
	pool, err := e.h.store.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for name, cutoff := range map[string]time.Time{"zero": {}, "future": now.Add(time.Microsecond)} {
		t.Run(name, func(t *testing.T) {
			if deleted, err := deleteBudgetAuditBefore(t.Context(), pool, now, cutoff); deleted != 0 || err == nil {
				t.Errorf("invalid cutoff: deleted %d rows, error = %v; want 0 and an error", deleted, err)
			}
			if got := e.count(`SELECT count(*) FROM budget_audit`); got != 1 {
				t.Errorf("audit rows after invalid cutoff = %d, want 1", got)
			}
		})
	}
}

// A failing step still measures, so the overdue alert fires when the job breaks.
func TestBudgetRetentionFailureStillMeasures(t *testing.T) {
	e := newBudgetEnv(t, openBudgetTestDB(t))
	oslo, _ := time.LoadLocation("Europe/Oslo")
	now := time.Date(2027, 1, 1, 0, 30, 0, 0, oslo)
	e.h.now = func() time.Time { return now }
	e.exec(`INSERT INTO budget_raises (github_login, idempotency_key, month, amount_usd, budget_set_usd, category, team_id, expected_value, free_text, status, created_at)
		VALUES ('ola', 'k', '2026-12-01', 150, 300, 'testing', 'annet', 'spare_tid', 'hemmelig', 'applied', $1)`, now.Add(-time.Hour))
	e.exec(`CREATE FUNCTION fail_update() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'forced'; END $$`)
	e.exec(`CREATE TRIGGER fail_update BEFORE UPDATE ON budget_raises FOR EACH ROW EXECUTE FUNCTION fail_update()`)
	budgetRetentionOverdue.Store(0)
	budgetRetentionLastOK.Store(0)
	if err := e.h.runRetention(context.Background()); err == nil || !strings.Contains(err.Error(), "clear free text") {
		t.Fatalf("want clear free text error, got %v", err)
	}
	if got := budgetRetentionOverdue.Load(); got != 1 {
		t.Errorf("overdue = %d, want 1", got)
	}
	if got := budgetRetentionLastOK.Load(); got != 0 {
		t.Errorf("a failed pass must not count as success: %d", got)
	}
	e.exec(`DROP TRIGGER fail_update ON budget_raises`)
	if err := e.h.runRetention(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := budgetRetentionLastOK.Load(); time.Since(time.Unix(got, 0)) > time.Minute {
		t.Errorf("a clean pass must set last success: %d", got)
	}
	if !strings.Contains(BudgetRetentionMetrics(), "copilot_api_budget_retention_last_success_timestamp_seconds ") {
		t.Error("metrics missing last success gauge")
	}
}
