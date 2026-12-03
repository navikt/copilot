package cost

import (
	"math"
	"slices"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
)

// CostForecast is the month-end forecast on the admin cost page (F4) and its
// comparison with the enterprise ai_credits budget (F5, anomaly A4).
// Spend and budget are internal: serve it only to admins and never log the amounts.
type CostForecast struct {
	Month       string `json:"month"`
	DaysElapsed int    `json:"days_elapsed"`
	DaysInMonth int    `json:"days_in_month"`
	// AllowanceUsedUp is true once the enterprise's included credits for the month are spent.
	AllowanceUsedUp bool `json:"allowance_used_up"`
	// AllowanceRunOutDate is the headline model's run-out day, actual or projected (F9).
	AllowanceRunOutDate string `json:"allowance_run_out_date,omitempty"`
	// NetToDateUSD is billed net so far this month.
	NetToDateUSD float64 `json:"net_to_date_usd"`
	// BudgetStatus is "set", "missing" (no budget in GitHub) or "error".
	BudgetStatus string          `json:"budget_status"`
	BudgetUSD    float64         `json:"budget_usd,omitempty"`
	Models       []ModelForecast `json:"models"`
	// HeadlineModel identifies the eligible model with the lower month-end midpoint.
	HeadlineModel    string          `json:"headline_model,omitempty"`
	HeadlineBacktest *BacktestResult `json:"headline_backtest,omitempty"`
	// UncertaintyLabel is earlyLabel in the first earlyDays days of the month.
	UncertaintyLabel string `json:"uncertainty_label,omitempty"`
	// Days is billed net accumulated per day this month: actual up to the
	// last day with data, then the headline model's midpoint.
	Days []CostForecastDay `json:"days"`
	// DailyForecast is the cumulative billed net per remaining day from the
	// headline model, for the month chart.
	DailyForecast []DailyForecastPoint `json:"daily_forecast"`
	// LimitChanges are the days the default personal limit changed, for chart markers.
	LimitChanges []bqstore.LimitChange `json:"limit_changes"`
	// YearForecast is cumulative fakturert per month to 31 December; YearEnd its last point.
	YearForecast []YearForecastPoint `json:"year_forecast"`
	YearEnd      *YearEnd            `json:"year_end,omitempty"`
}

// CostForecastDay is cumulative enterprise net on one day of the month.
type CostForecastDay struct {
	Day      string  `json:"day"`
	NetUSD   float64 `json:"net_usd"`
	Forecast bool    `json:"forecast"`
}

// DailyForecastPoint is the projected cumulative net at the end of one day.
// Low and high widen from net to date to the model's range at month end.
type DailyForecastPoint struct {
	Date             string  `json:"date"`
	CumulativeNetUSD float64 `json:"cumulative_net_usd"`
	Low              float64 `json:"low"`
	High             float64 `json:"high"`
}

// ModelForecast is one model's forecast of billed net at month end.
type ModelForecast struct {
	Model       string  `json:"model"` // ModelTrend or modelPerUser
	GrossMidUSD float64 `json:"gross_mid_usd"`
	NetLowUSD   float64 `json:"net_low_usd"`
	NetMidUSD   float64 `json:"net_mid_usd"`
	NetHighUSD  float64 `json:"net_high_usd"`
	// RangePct is the half-width of the range: the backtest error, at least rangeFloorPct.
	RangePct float64 `json:"range_pct"`
	// AllowanceRunsOut is the day the included credits ran out, or are projected to.
	AllowanceRunsOut string `json:"allowance_runs_out,omitempty"`
	// BacktestErrorPct is the mean absolute midpoint error on backtestDays
	// of BacktestMonths, the closed months in the data. 0 without any.
	BacktestErrorPct float64  `json:"backtest_error_pct"`
	BacktestMonths   []string `json:"backtest_months"`
	BudgetPct        float64  `json:"budget_pct"`
	// OverBudget is anomaly A4: the net midpoint is above the budget.
	OverBudget bool `json:"over_budget"`
	// cumNet is the projected cumulative net per remaining day.
	cumNet []float64
}

type BacktestResult struct {
	ErrorPct float64  `json:"backtest_error_pct"`
	Months   []string `json:"backtest_months"`
}

const (
	BudgetSet     = "set"
	BudgetMissing = "missing"
	BudgetError   = "error"

	ModelTrend        = "trend"
	modelPerUser      = "per_user"
	headline          = "headline"
	minCoverage       = 0.90
	minBilledWeekdays = 3

	// rangeFloorPct is the smallest range around the midpoint. The largest
	// backtest error in Aug and Sep 2026 was 9.7 %; the owner set 15 %.
	rangeFloorPct = 15.0
	// earlyRangePct replaces rangeFloorPct in the first earlyDays days of the
	// month, when the backtest errs most (owner decision 2026-10-12).
	earlyRangePct = 35.0
	earlyDays     = 7
	earlyLabel    = "tidlig i måneden, stor usikkerhet"
	// trendWeekdays is how many recent weekdays the gross trend is fitted on.
	trendWeekdays = 20
)

var backtestDays = []int{5, 10, 15, 20, 25}

// UserProjection is one user's gross this month: so far, projected to month
// end and the personal limit at month end. For aggregates only (F7): never
// send per-user rows to a client.
type UserProjection struct {
	UserID    string
	MTD       float64
	Projected float64
	Limit     float64
}

func monthDays(month time.Time) int { return month.AddDate(0, 1, -1).Day() }

func dayOf(month time.Time, d int) time.Time {
	return time.Date(month.Year(), month.Month(), d, 0, 0, 0, 0, time.UTC)
}

func isDemandWeekday(day time.Time) bool {
	return !bqstore.IsWeekend(day) && !isReducedActivityHoliday(day)
}

// trendRemaining projects enterprise gross for each day after last: a linear
// trend over the last trendWeekdays weekdays (usage grows within the month)
// and the mean of the last eight weekend days for weekends and holidays.
func trendRemaining(days []bqstore.CostDay, month, last time.Time) ([]float64, bool) {
	type pt struct{ x, y float64 }
	var weekdays []pt
	var weekend []float64
	for i := len(days) - 1; i >= 0; i-- {
		t, err := time.Parse("2006-01-02", days[i].Day)
		if err != nil || t.After(last) {
			continue
		}
		if bqstore.IsWeekend(t) {
			if len(weekend) < 8 {
				weekend = append(weekend, days[i].Gross)
			}
		} else if len(weekdays) < trendWeekdays {
			weekdays = append(weekdays, pt{t.Sub(last).Hours() / 24, days[i].Gross})
		}
	}
	n := float64(len(weekdays))
	if n < 5 {
		return nil, false
	}
	var mx, my float64
	for _, p := range weekdays {
		mx += p.x / n
		my += p.y / n
	}
	var sxx, sxy float64
	for _, p := range weekdays {
		sxx += (p.x - mx) * (p.x - mx)
		sxy += (p.x - mx) * (p.y - my)
	}
	slope := 0.0
	if sxx > 0 {
		slope = sxy / sxx
	}
	intercept := my - slope*mx
	we := bqstore.SimpleAverage(weekend)
	rem := make([]float64, 0, monthDays(month)-last.Day())
	for k := last.Day() + 1; k <= monthDays(month); k++ {
		t := dayOf(month, k)
		if bqstore.IsWeekend(t) || isReducedActivityHoliday(t) {
			rem = append(rem, we)
		} else {
			rem = append(rem, math.Max(0, intercept+slope*t.Sub(last).Hours()/24))
		}
	}
	return rem, true
}

// projectUsers projects each user's gross to month end. A user's remaining
// days follow their own profile in the reference month (last month, aligned on
// weekday), scaled by this month so far against the same days there. Users
// without a reference, and everyone when last month was July (holiday month,
// and June has no AI credits), use their own weekday and weekend means so
// far. The latest effective limit known as of the forecast date caps each
// user's remaining days. Weekday profile eligibility is checked before those
// limits, so users who have already reached their limits still count.
func projectUsers(users []bqstore.UserDay, snaps []bqstore.LimitChange, month, last, asOf time.Time) (proj []UserProjection, daily []float64, hasWeekdayProfile bool) {
	ref := month.AddDate(0, -1, 0)
	useRef := ref.Month() != time.July
	cur, refKey := month.Format("2006-01"), ref.Format("2006-01")
	cutoff := asOf.Format(time.DateOnly)
	limits := bqstore.LimitChanges(upTo(snaps, func(s bqstore.LimitChange) string { return s.Date }, cutoff))
	var defaultLimit float64
	for _, limit := range limits {
		if limit.Date <= cutoff {
			defaultLimit = limit.USD
		}
	}
	type hist struct {
		cur, ref   map[int]float64
		limit      *float64
		limitDay   string
		refWeekday bool
	}
	byUser := map[string]*hist{}
	var order []string
	start := ref.Format(time.DateOnly)
	for _, u := range users {
		if u.Day < start || u.Day > cutoff {
			continue
		}
		t, err := time.Parse("2006-01-02", u.Day)
		if err != nil {
			continue
		}
		h := byUser[u.UserID]
		if h == nil {
			h = &hist{cur: map[int]float64{}, ref: map[int]float64{}}
			byUser[u.UserID] = h
			order = append(order, u.UserID)
		}
		if u.Day[:7] == cur && u.LimitUSD != nil && u.Day >= h.limitDay {
			h.limit, h.limitDay = u.LimitUSD, u.Day
		}
		if u.UsageMissing || t.After(last) {
			continue
		}
		switch u.Day[:7] {
		case cur:
			h.cur[t.Day()] += u.Gross
		case refKey:
			h.ref[t.Day()] += u.Gross
			h.refWeekday = h.refWeekday || (u.Gross > 0 && isDemandWeekday(t))
		}
	}
	// align maps each day this month to the day in ref with the same weekday,
	// nearest in day of month. Future weekday holidays use the Sunday profile.
	align := map[int]int{}
	daysInMonth := monthDays(month)
	reduced := make([]bool, daysInMonth+1)
	for d := 1; d <= daysInMonth; d++ {
		day := dayOf(month, d)
		weekday := day.Weekday()
		reduced[d] = !isDemandWeekday(day)
		if d > last.Day() && reduced[d] && !bqstore.IsWeekend(day) {
			weekday = time.Sunday
		}
		best := 0
		for k := 1; k <= monthDays(ref); k++ {
			if dayOf(ref, k).Weekday() == weekday && (best == 0 || absInt(k-d) < absInt(best-d)) {
				best = k
			}
		}
		align[d] = best
	}
	rest := daysInMonth - last.Day()
	daily = make([]float64, rest)
	for _, id := range order {
		h := byUser[id]
		var mtd, expected, wdSum, weSum float64
		var wdN, weN int
		for k := 1; k <= last.Day(); k++ {
			mtd += h.cur[k]
			expected += h.ref[align[k]]
			if reduced[k] {
				weSum += h.cur[k]
				weN++
			} else {
				wdSum += h.cur[k]
				wdN++
			}
		}
		if mtd == 0 {
			continue
		}
		useProfile := useRef && expected > 0
		hasWeekdayProfile = hasWeekdayProfile || (useProfile && h.refWeekday) || (!useProfile && wdSum > 0)
		limit := defaultLimit
		if h.limit != nil {
			limit = *h.limit
		}
		acc := mtd
		for i := 0; i < rest; i++ {
			k := last.Day() + 1 + i
			var v float64
			switch {
			case useProfile:
				v = h.ref[align[k]] * mtd / expected
			case reduced[k] && weN > 0:
				v = weSum / float64(weN)
			case !reduced[k] && wdN > 0:
				v = wdSum / float64(wdN)
			}
			v = math.Max(0, math.Min(v, limit-acc))
			acc += v
			daily[i] += v
		}
		proj = append(proj, UserProjection{UserID: id, MTD: mtd, Projected: acc, Limit: limit})
	}
	return proj, daily, hasWeekdayProfile
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// poolNet turns projected gross per remaining day into billed net. GitHub
// bills against a pooled enterprise allowance: every credit is free until the
// month's included credits are spent, then almost every credit is billed. So
//
//	net = net so far + max(0, remaining gross - allowance left) * (1 - trickle)
//
// While the allowance is not used up, allowance left is last month's
// allowance minus what is used so far (a change in seats shifts it). trickle
// is the small share still free after the allowance is used up (seats added
// during the month), from days 20+ of last month once its allowance was used.
func poolNet(days []bqstore.CostDay, month, last time.Time, rem []float64) (gross, net float64, usedUp bool, runsOut string, cum []float64, ok bool) {
	cur, prev := month.Format("2006-01"), month.AddDate(0, -1, 0).Format("2006-01")
	var gm, nm, prevGross, prevNet, tailGross, tailNet float64
	for _, d := range days {
		t, err := time.Parse("2006-01-02", d.Day)
		if err != nil || t.After(last) {
			continue
		}
		switch d.Day[:7] {
		case cur:
			gm += d.Gross
			nm += d.Net
			if runsOut == "" && d.Net > 0.5*d.Gross {
				runsOut = d.Day
			}
		case prev:
			prevGross += d.Gross
			prevNet += d.Net
			if t.Day() >= 20 && d.Net > 0.5*d.Gross {
				tailGross += d.Gross
				tailNet += d.Net
			}
		}
	}
	if prevGross == 0 {
		return 0, 0, false, "", nil, false
	}
	usedUp = runsOut != ""
	left := 0.0
	if !usedUp {
		left = math.Max(0, (prevGross-prevNet)-(gm-nm))
	}
	trickle := 0.0 // no billed tail last month: assume none stays free
	if tailGross > 0 {
		trickle = 1 - tailNet/tailGross
	}
	var r float64
	cum = make([]float64, len(rem))
	for i, v := range rem {
		r += v
		if runsOut == "" && r >= left {
			runsOut = dayOf(month, last.Day()+1+i).Format("2006-01-02")
		}
		cum[i] = nm + math.Max(0, r-left)*(1-trickle)
	}
	return gm + r, nm + math.Max(0, r-left)*(1-trickle), usedUp, runsOut, cum, true
}

// lastDayIn returns the last day of month in days.
func lastDayIn(days []bqstore.CostDay, month time.Time) (time.Time, bool) {
	var last time.Time
	key := month.Format("2006-01")
	for _, d := range days {
		if d.Day[:7] == key {
			if t, err := time.Parse("2006-01-02", d.Day); err == nil && t.After(last) {
				last = t
			}
		}
	}
	return last, !last.IsZero()
}

// forecastModels runs all models for month with data up to last. usedUp
// says whether the included credits are spent by last.
func forecastModels(days []bqstore.CostDay, users []bqstore.UserDay, snaps []bqstore.LimitChange, month, last, asOf time.Time) (out map[string]ModelForecast, usedUp bool) {
	out = map[string]ModelForecast{}
	add := func(name string, rem []float64) {
		if g, n, u, runs, cum, ok := poolNet(days, month, last, rem); ok {
			out[name] = ModelForecast{Model: name, GrossMidUSD: g, NetMidUSD: n, AllowanceRunsOut: runs, cumNet: cum}
			usedUp = u
		}
	}
	if rem, ok := trendRemaining(days, month, last); ok {
		add(ModelTrend, shapeByWeekday(days, month, last, rem))
	}
	if hasEnoughUserUsage(days, users, month, last) {
		if _, rem, hasWeekdayProfile := projectUsers(users, snaps, month, last, asOf); hasWeekdayProfile {
			add(modelPerUser, rem)
		}
	}
	return out, usedUp
}

func hasEnoughUserUsage(days []bqstore.CostDay, users []bqstore.UserDay, month, last time.Time) bool {
	start, end := month.Format(time.DateOnly), last.Format(time.DateOnly)
	grossByDay := make(map[string]float64)
	for _, u := range users {
		if u.UsageMissing || u.Day < start || u.Day > end {
			continue
		}
		grossByDay[u.Day] += u.Gross
	}
	var total, covered, lastGross float64
	var weekdays int
	for _, d := range days {
		if d.Day >= start && d.Day <= end {
			total += d.Gross
			covered += math.Min(d.Gross, grossByDay[d.Day])
			if d.Day == end {
				lastGross = d.Gross
			}
			if day, err := time.Parse(time.DateOnly, d.Day); err == nil && d.Gross > 0 && isDemandWeekday(day) {
				weekdays++
			}
		}
	}
	return weekdays >= minBilledWeekdays && meetsCoverage(covered, total) && meetsCoverage(grossByDay[end], lastGross)
}

func meetsCoverage(covered, billed float64) bool {
	// Allow for rounding in the sums without rounding sub-cent usage to cents.
	const epsilon = 1e-12
	return billed > 0 && covered >= (minCoverage-epsilon)*billed
}

func selectHeadline(models map[string]ModelForecast) ModelForecast {
	trend, hasTrend := models[ModelTrend]
	// Compare gross to break ties when both models predict zero billed net.
	if perUser, ok := models[modelPerUser]; ok && (!hasTrend || perUser.GrossMidUSD <= trend.GrossMidUSD) {
		return perUser
	}
	return trend
}

// upTo keeps the rows on or before day.
func upTo[T any](rows []T, dayOfRow func(T) string, day string) []T {
	var out []T
	for _, r := range rows {
		if dayOfRow(r) <= day {
			out = append(out, r)
		}
	}
	return out
}

// backtest scores each model and the headline selection rule against billed net.
func backtest(days []bqstore.CostDay, users []bqstore.UserDay, snaps []bqstore.LimitChange, month time.Time) map[string]BacktestResult {
	type tally struct {
		sum    float64
		n      int
		months []string
	}
	scores := map[string]tally{}
	for m := month.AddDate(0, -1, 0); ; m = m.AddDate(0, -1, 0) {
		if _, ok := lastDayIn(days, m.AddDate(0, -1, 0)); !ok {
			break
		}
		key := m.Format("2006-01")
		var actual float64
		for _, d := range days {
			if d.Day[:7] == key {
				actual += d.Net
			}
		}
		if actual <= 0 {
			continue
		}
		for _, cut := range backtestDays {
			asOf := dayOf(m, cut)
			yesterday := asOf.AddDate(0, 0, -1).Format(time.DateOnly)
			observed := upTo(days, func(d bqstore.CostDay) string { return d.Day }, yesterday)
			last, ok := lastDayIn(observed, m)
			if !ok {
				continue
			}
			f, _ := forecastModels(observed, users, snaps, m, last, asOf)
			// Use the same cutoffs for the headline and its trend baseline.
			if _, ok := f[ModelTrend]; ok {
				f[headline] = selectHeadline(f)
			}
			for k, v := range f {
				s := scores[k]
				s.sum += math.Abs(v.NetMidUSD-actual) / actual * 100
				s.n++
				if len(s.months) == 0 || s.months[len(s.months)-1] != key {
					s.months = append(s.months, key)
				}
				scores[k] = s
			}
		}
	}
	out := map[string]BacktestResult{}
	for k, s := range scores {
		slices.Reverse(s.months)
		out[k] = BacktestResult{ErrorPct: s.sum / float64(s.n), Months: s.months}
	}
	return out
}

// BuildCostForecast runs the models for month, sets each range from its
// backtest error (at least rangeFloorPct) and compares with the budget.
func BuildCostForecast(days []bqstore.CostDay, users []bqstore.UserDay, snaps []bqstore.LimitChange, month, asOf time.Time, budget float64, status string) CostForecast {
	out := CostForecast{Month: month.Format("2006-01"), DaysInMonth: monthDays(month), BudgetStatus: status, Models: []ModelForecast{}, Days: []CostForecastDay{}, DailyForecast: []DailyForecastPoint{}}
	out.LimitChanges = bqstore.LimitChanges(snaps)
	if status == BudgetSet && budget > 0 {
		out.BudgetUSD = budget
	}
	last, ok := lastDayIn(days, month)
	if !ok {
		return out
	}
	// Actual days first: the chart shows them before there is enough data for a forecast.
	for _, d := range days {
		if d.Day[:7] == out.Month {
			out.NetToDateUSD += d.Net
			out.Days = append(out.Days, CostForecastDay{Day: d.Day, NetUSD: out.NetToDateUSD})
		}
	}
	if monthEnd := dayOf(month, out.DaysInMonth); monthEnd.Before(asOf) {
		asOf = monthEnd
	}
	models, usedUp := forecastModels(days, users, snaps, month, last, asOf)
	if len(models) == 0 {
		return out
	}
	out.DaysElapsed, out.AllowanceUsedUp = last.Day(), usedUp
	scores := backtest(days, users, snaps, month)
	out.HeadlineModel = selectHeadline(models).Model
	if score, ok := scores[headline]; ok {
		out.HeadlineBacktest = &score
	}
	floor := rangeFloorPct
	if last.Day() <= earlyDays {
		floor, out.UncertaintyLabel = earlyRangePct, earlyLabel
	}
	for _, name := range []string{ModelTrend, modelPerUser} {
		f, ok := models[name]
		if !ok {
			continue
		}
		f.BacktestErrorPct, f.BacktestMonths = scores[name].ErrorPct, scores[name].Months
		f.RangePct = math.Max(floor, f.BacktestErrorPct)
		f.NetLowUSD = f.NetMidUSD * (1 - f.RangePct/100)
		f.NetHighUSD = f.NetMidUSD * (1 + f.RangePct/100)
		if out.BudgetUSD > 0 {
			f.BudgetPct = f.NetMidUSD / out.BudgetUSD * 100
			f.OverBudget = f.NetMidUSD > out.BudgetUSD
		}
		out.Models = append(out.Models, f)
		if name == out.HeadlineModel {
			out.AllowanceRunOutDate = f.AllowanceRunsOut
			out.DailyForecast = dailySeries(f, out.NetToDateUSD, month, last)
			for _, p := range out.DailyForecast {
				out.Days = append(out.Days, CostForecastDay{Day: p.Date, NetUSD: p.CumulativeNetUSD, Forecast: true})
			}
		}
	}
	return out
}

// dailySeries turns f's cumulative net per remaining day into points whose
// range grows in step with the projected net, reaching f's low and high at
// month end.
func dailySeries(f ModelForecast, netToDate float64, month, last time.Time) []DailyForecastPoint {
	out := make([]DailyForecastPoint, 0, len(f.cumNet))
	for i, c := range f.cumNet {
		// Share of the way to month end: by projected net, or by day when
		// nothing more is billed (the allowance lasts the month).
		share := float64(i+1) / float64(len(f.cumNet))
		if f.NetMidUSD > netToDate {
			share = (c - netToDate) / (f.NetMidUSD - netToDate)
		}
		half := share * f.NetMidUSD * f.RangePct / 100
		out = append(out, DailyForecastPoint{
			Date:             dayOf(month, last.Day()+1+i).Format("2006-01-02"),
			CumulativeNetUSD: c, Low: c - half, High: c + half,
		})
	}
	return out
}
