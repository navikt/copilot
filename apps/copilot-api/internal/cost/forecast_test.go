package cost

import (
	"math"
	"testing"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
)

// synthDays builds last month and this month up to upTo: weekday gross g on
// day k is base+k, weekends 10 % of base. The allowance pool is used up on the
// first days of each month (prevPool last month, pool this month); after that
// 2 % of gross stays free.
func synthDays(until int, prevPool, pool float64) []bqstore.CostDay {
	pools := []float64{prevPool, pool}
	var out []bqstore.CostDay
	for i, m := range []time.Time{time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)} {
		left := pools[i]
		for d := m; d.Month() == m.Month(); d = d.AddDate(0, 0, 1) {
			if d.Month() == 10 && d.Day() > until {
				break
			}
			g := 100.0 + float64(d.YearDay())
			if bqstore.IsWeekend(d) {
				g = 10
			}
			free := math.Min(left, g)
			left -= free
			net := (g - free) * 0.98
			out = append(out, bqstore.CostDay{Day: d.Format("2006-01-02"), Gross: g, Net: net})
		}
	}
	return out
}

var oct = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

func trendForecast(t *testing.T, days []bqstore.CostDay) ModelForecast {
	t.Helper()
	last, ok := lastDayIn(days, oct)
	if !ok {
		t.Fatal("no days")
	}
	f, _ := forecastModels(days, nil, nil, oct, last, last)
	m, ok := f[ModelTrend]
	if !ok {
		t.Fatal("no trend forecast")
	}
	return m
}

func TestTrendWithPool(t *testing.T) {
	var actual float64
	for _, d := range synthDays(31, 1000, 1000) {
		if d.Day[:7] == "2026-10" {
			actual += d.Net
		}
	}

	t.Run("allowance used up", func(t *testing.T) {
		f := trendForecast(t, synthDays(15, 1000, 1000))
		if math.Abs(f.NetMidUSD-actual)/actual > 0.01 {
			t.Fatalf("mid %.1f, actual %.1f", f.NetMidUSD, actual)
		}
		if f.AllowanceRunsOut != "2026-10-06" { // first day mostly billed in synthDays
			t.Fatalf("runs out %q", f.AllowanceRunsOut)
		}
	})

	t.Run("allowance left is subtracted and its end projected", func(t *testing.T) {
		f := trendForecast(t, synthDays(10, 4000, 4000))
		// Allowance left is last month's free gross (pool plus trickle) minus
		// what is used so far, so net lands just under 98 % of gross over pool.
		want := 0.98 * (f.GrossMidUSD - 4000)
		if math.Abs(f.NetMidUSD-want)/want > 0.03 {
			t.Fatalf("mid %.1f, want %.1f", f.NetMidUSD, want)
		}
		if f.AllowanceRunsOut <= "2026-10-10" {
			t.Fatalf("runs out %q, want a projected day after the 10th", f.AllowanceRunsOut)
		}
	})
}

func TestProjectUsersCapsAtLimitKnownAtForecastDate(t *testing.T) {
	sep := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	var users []bqstore.UserDay
	for d := 1; d <= 31; d++ {
		users = append(users, bqstore.UserDay{UserID: "heavy", Day: dayOf(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), d).Format("2006-01-02"), Gross: 30})
		users = append(users, bqstore.UserDay{UserID: "light", Day: dayOf(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), d).Format("2006-01-02"), Gross: 1})
	}
	for d := 1; d <= 10; d++ {
		users = append(users, bqstore.UserDay{UserID: "heavy", Day: dayOf(sep, d).Format("2006-01-02"), Gross: 30})
		users = append(users, bqstore.UserDay{UserID: "light", Day: dayOf(sep, d).Format("2006-01-02"), Gross: 1})
	}
	last := dayOf(sep, 10)
	snaps := []bqstore.LimitChange{{Date: "2026-09-01", USD: 400}, {Date: "2026-09-22", USD: 800}}
	proj, daily, _ := projectUsers(users, snaps, sep, last, last)
	got := map[string]UserProjection{}
	for _, p := range proj {
		got[p.UserID] = p
	}
	if h := got["heavy"]; math.Abs(h.Projected-400) > 1e-6 || h.MTD != 300 || h.Limit != 400 {
		t.Fatalf("heavy %+v", h)
	}
	if l := got["light"]; math.Abs(l.Projected-30) > 1e-6 {
		t.Fatalf("light %+v", l)
	}
	var sum float64
	for _, v := range daily {
		sum += v
	}
	if math.Abs(sum-120) > 1e-6 {
		t.Fatalf("daily sum %.1f", sum)
	}
	raised := 750.0
	users = append(users, bqstore.UserDay{UserID: "heavy", Day: "2026-09-11", UsageMissing: true, LimitUSD: &raised})
	proj, _, _ = projectUsers(users, snaps, sep, last, dayOf(sep, 11))
	if h := proj[0]; h.Projected != raised || h.MTD != 300 || h.Limit != raised {
		t.Fatalf("snapshot newer than billing data: %+v", h)
	}
}

func TestProjectUsersSkipsJulyReference(t *testing.T) {
	aug := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	users := []bqstore.UserDay{{UserID: "u", Day: "2026-07-15", Gross: 100}}
	for d := 1; d <= 10; d++ {
		if !bqstore.IsWeekend(dayOf(aug, d)) {
			users = append(users, bqstore.UserDay{UserID: "u", Day: dayOf(aug, d).Format("2006-01-02"), Gross: 2})
		}
	}
	last := dayOf(aug, 10)
	proj, _, _ := projectUsers(users, nil, aug, last, last)
	// Own weekday mean (2) on the 15 weekdays left, weekends 0.
	if len(proj) != 1 || math.Abs(proj[0].Projected-(proj[0].MTD+2*15)) > 1e-6 {
		t.Fatalf("got %+v", proj)
	}
}

func TestBuildCostForecastBudget(t *testing.T) {
	days := synthDays(15, 1000, 1000)
	f := BuildCostForecast(days, nil, nil, oct, dayOf(oct, 15), 0, BudgetMissing)
	if len(f.Models) != 1 || f.Models[0].OverBudget || f.BudgetUSD != 0 {
		t.Fatalf("no budget must give no A4: %+v", f)
	}
	m := f.Models[0]
	if f.NetToDateUSD <= 0 || f.AllowanceRunOutDate != m.AllowanceRunsOut {
		t.Fatalf("to date %v run out %q", f.NetToDateUSD, f.AllowanceRunOutDate)
	}
	if m.RangePct != rangeFloorPct || math.Abs(m.NetHighUSD-m.NetMidUSD*1.15) > 1e-6 {
		t.Fatalf("range %+v", m)
	}
	mid := m.NetMidUSD
	if g := BuildCostForecast(days, nil, nil, oct, dayOf(oct, 15), mid*2, BudgetSet).Models[0]; math.Abs(g.BudgetPct-50) > 1e-9 || g.OverBudget {
		t.Fatalf("under budget %+v", g)
	}
	// The high end over budget is not enough: A4 follows the midpoint.
	if BuildCostForecast(days, nil, nil, oct, dayOf(oct, 15), mid*1.1, BudgetSet).Models[0].OverBudget {
		t.Fatal("A4 must follow the midpoint")
	}
	if !BuildCostForecast(days, nil, nil, oct, dayOf(oct, 15), mid*0.9, BudgetSet).Models[0].OverBudget {
		t.Fatal("want A4")
	}
}

func TestBuildCostForecastDays(t *testing.T) {
	f := BuildCostForecast(synthDays(15, 1000, 1000), nil, nil, oct, dayOf(oct, 15), 0, BudgetMissing)
	if len(f.Days) != 31 || f.Days[14].Forecast || !f.Days[15].Forecast || f.Days[30].Day != "2026-10-31" {
		t.Fatalf("days %+v", f.Days)
	}
	if math.Abs(f.Days[14].NetUSD-f.NetToDateUSD) > 1e-9 || math.Abs(f.Days[30].NetUSD-f.Models[0].NetMidUSD) > 1e-6 {
		t.Fatalf("to date %v mid %v days %+v", f.NetToDateUSD, f.Models[0].NetMidUSD, f.Days)
	}
	for i := 1; i < len(f.Days); i++ {
		if f.Days[i].NetUSD < f.Days[i-1].NetUSD {
			t.Fatalf("not cumulative at %d: %+v", i, f.Days)
		}
	}
}

func TestBuildCostForecastDaysWithoutTrend(t *testing.T) {
	// October only: no history, so neither model can run.
	oct2 := upTo(synthDays(2, 1000, 1000), func(d bqstore.CostDay) string { return d.Day }, "2026-10-31")[30:]
	f := BuildCostForecast(oct2, nil, nil, oct, dayOf(oct, 2), 0, BudgetMissing)
	if len(f.Models) != 0 || len(f.Days) != 2 || f.Days[1].Forecast {
		t.Fatalf("actual days must come without a trend: %+v", f)
	}
}

func TestBuildCostForecastNeedsWeekdayDemand(t *testing.T) {
	for _, tc := range []struct {
		name, date, referenceDay string
		last                     int
	}{
		{name: "first day is a Sunday", date: "2026-11-01", last: 1},
		{name: "first day is a holiday", date: "2027-01-01", last: 1},
		{name: "only two billed weekdays", date: "2026-11-01", last: 3},
		{name: "reference profile has Sunday usage only", date: "2026-11-01", referenceDay: "2026-10-04", last: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			month, err := time.Parse(time.DateOnly, tc.date)
			if err != nil {
				t.Fatal(err)
			}
			var days []bqstore.CostDay
			for d := month.AddDate(0, -1, 0); d.Before(month); d = d.AddDate(0, 0, 1) {
				days = append(days, bqstore.CostDay{Day: d.Format(time.DateOnly), Gross: 100, Net: 100})
			}
			var users []bqstore.UserDay
			if tc.referenceDay != "" {
				users = append(users, bqstore.UserDay{UserID: "u", Day: tc.referenceDay, Gross: 10})
			}
			for k := 1; k <= tc.last; k++ {
				date := dayOf(month, k).Format(time.DateOnly)
				days = append(days, bqstore.CostDay{Day: date, Gross: 10, Net: 10})
				users = append(users, bqstore.UserDay{UserID: "u", Day: date, Gross: 10})
			}
			f := BuildCostForecast(days, users, nil, month, dayOf(month, tc.last+1), 0, BudgetMissing)
			if f.HeadlineModel != ModelTrend || len(f.Models) != 1 {
				t.Fatalf("headline %q with %d models, want trend only", f.HeadlineModel, len(f.Models))
			}
		})
	}
}

func TestBuildCostForecastRequiresCoverageOnLastBilledDay(t *testing.T) {
	days := synthDays(15, 1000, 1000)
	days[len(days)-1].Gross = 1.10
	days[len(days)-1].Net = 1.10
	var users []bqstore.UserDay
	for _, d := range days {
		users = append(users, bqstore.UserDay{UserID: "u", Day: d.Day, Gross: d.Gross})
	}
	asOf := dayOf(oct, 16)
	users = append(users, bqstore.UserDay{UserID: "u", Day: asOf.Format(time.DateOnly), Gross: 100})
	limit := 800.0
	for _, tc := range []struct {
		name  string
		gross float64
		miss  bool
		want  int
	}{
		{"exactly 90%", 0.99, false, 2},
		{"just below 90%", 0.98, false, 1},
		{"limit only on last day", 0, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			latest := &users[len(days)-1]
			latest.Gross, latest.UsageMissing, latest.LimitUSD = tc.gross, tc.miss, &limit
			if f := BuildCostForecast(days, users, nil, oct, asOf, 0, BudgetMissing); len(f.Models) != tc.want {
				t.Fatalf("got %d models, want %d", len(f.Models), tc.want)
			}
		})
	}
}

func TestBacktestExcludesCutoffUsageButIncludesCutoffLimits(t *testing.T) {
	for _, kind := range []string{"default", "override"} {
		t.Run(kind, func(t *testing.T) {
			var days []bqstore.CostDay
			var users []bqstore.UserDay
			for d := oct.AddDate(0, -2, 0); !d.After(oct); d = d.AddDate(0, 0, 1) {
				date := d.Format(time.DateOnly)
				gross := 100.0
				if date == "2026-09-25" {
					gross = 1000
				}
				days = append(days, bqstore.CostDay{Day: date, Gross: gross, Net: gross})
				users = append(users, bqstore.UserDay{UserID: "u", Day: date, Gross: gross})
			}
			low, high := 600.0, 4000.0
			snaps := []bqstore.LimitChange{{Date: "2026-09-05", USD: low}, {Date: "2026-09-06", USD: high}}
			if kind == "override" {
				snaps = []bqstore.LimitChange{{Date: "2026-09-01", USD: high}}
				users = append(users,
					bqstore.UserDay{UserID: "u", Day: "2026-09-05", UsageMissing: true, LimitUSD: &low},
					bqstore.UserDay{UserID: "u", Day: "2026-09-06", UsageMissing: true, LimitUSD: &high})
			}
			f := BuildCostForecast(days, users, snaps, oct, oct, 0, BudgetMissing)
			// Actual was 3900. Trend predicts 3000 at all five cutoffs; the headline picks the cap on the 5th.
			const wantTrend = 100 * 900.0 / 3900
			const wantHeadline = 100 * (3300.0 + 4*900) / (5 * 3900)
			if s := f.HeadlineBacktest; s == nil || math.Abs(s.ErrorPct-wantHeadline) > 1e-6 || len(s.Months) != 1 || s.Months[0] != "2026-09" {
				t.Fatalf("headline error %+v, want %.4f%% for September", s, wantHeadline)
			}
			if got := f.Models[0].BacktestErrorPct; math.Abs(got-wantTrend) > 1e-6 {
				t.Fatalf("trend error %.4f%%, want %.4f%%", got, wantTrend)
			}
		})
	}
}

func TestTrendRemainingUsesWeekendRateOnHolidays(t *testing.T) {
	for _, tc := range []struct {
		last string
		want []float64
	}{
		{"2026-12-22", []float64{100, 10, 10, 10, 10, 10, 10, 10, 10}},
		{"2027-03-24", []float64{10, 10, 10, 10, 10, 100, 100}},
	} {
		last, err := time.Parse(time.DateOnly, tc.last)
		if err != nil {
			t.Fatal(err)
		}
		var days []bqstore.CostDay
		for d := last.AddDate(0, 0, -28); !d.After(last); d = d.AddDate(0, 0, 1) {
			gross := 100.0
			if bqstore.IsWeekend(d) {
				gross = 10
			}
			days = append(days, bqstore.CostDay{Day: d.Format(time.DateOnly), Gross: gross})
		}
		got, ok := trendRemaining(days, dayOf(last, 1), last)
		if !ok || len(got) != len(tc.want) {
			t.Fatalf("after %s: got %v, want %v", tc.last, got, tc.want)
		}
		for i, want := range tc.want {
			if math.Abs(got[i]-want) > 1e-6 {
				t.Fatalf("after %s: got %v, want %v", tc.last, got, tc.want)
			}
		}
	}
}

func TestBuildCostForecastJanuaryTrendExcludesChristmas(t *testing.T) {
	jan := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)
	last := dayOf(jan, 4)
	var days []bqstore.CostDay
	for d := jan.AddDate(0, -1, 0); !d.After(last); d = d.AddDate(0, 0, 1) {
		gross := 100.0
		if bqstore.IsWeekend(d) || d.Equal(jan) {
			gross = 10
		} else if d.Month() == time.December && d.Day() >= 24 {
			gross = 1
		}
		days = append(days, bqstore.CostDay{Day: d.Format(time.DateOnly), Gross: gross, Net: gross})
	}

	f := BuildCostForecast(days, nil, nil, jan, last.AddDate(0, 0, 1), 0, BudgetMissing)
	if len(f.Models) != 1 || f.Models[0].Model != ModelTrend {
		t.Fatalf("got models %v, want only the trend model", f.Models)
	}
	const want = 20*100 + 11*10 // January has 20 working days, 10 weekend days and New Year's Day.
	if got := f.Models[0].GrossMidUSD; math.Abs(got-want) > 1e-6 {
		t.Fatalf("January trend gross = %.2f, want %.2f", got, float64(want))
	}
}

func TestProjectUsersUsesWeekendProfileAtChristmas(t *testing.T) {
	dec := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	last := dayOf(dec, 22)
	var users []bqstore.UserDay
	for d := dec.AddDate(0, -1, 0); !d.After(last); d = d.AddDate(0, 0, 1) {
		gross := 10.0
		if bqstore.IsWeekend(d) {
			gross = 1
		}
		users = append(users, bqstore.UserDay{UserID: "test-user", Day: d.Format(time.DateOnly), Gross: gross})
	}
	for _, data := range [][]bqstore.UserDay{users, users[len(users)-last.Day():]} {
		_, daily, _ := projectUsers(data, nil, dec, last, last)
		if math.Abs(daily[0]-10) > 1e-6 || math.Abs(daily[1]-1) > 1e-6 {
			t.Fatalf("December 23 and 24: got %v, want [10 1]", daily[:2])
		}
	}
}
