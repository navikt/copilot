package bigquery

import (
	"cloud.google.com/go/civil"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"time"

	"cloud.google.com/go/bigquery"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
)

// TeamSpend is a display-ready team row. Amounts are rounded to cents, and only
// teams with at least minTeamContributors contributors are ever built. Rows
// overlap: a person in several teams counts in each, so rows never sum to a total.
type TeamSpend struct {
	TeamID     string   `json:"team_id"`
	TeamSlug   string   `json:"team_slug"`
	Users      int64    `json:"users"`
	AmountUSD  float64  `json:"amount_usd"`
	PerUserUSD float64  `json:"per_user_usd"`
	ChangeUSD  *float64 `json:"change_usd"`
	Highlight  bool     `json:"highlight"`

	raw float64 // unrounded amount, so change is not computed from rounded values
}

// Comparison states the page explains in words.
const (
	ComparisonOK              = "ok"
	comparisonCurrentMonth    = "current_month"
	ComparisonPreviousNetMiss = "previous_net_missing"
	ComparisonIncomplete      = "incomplete"
)

// The overviews expose no totals or hidden-team sums: with overlapping rows and
// only a count of hidden teams, nothing can be subtracted to recover a hidden team.
type TeamGrossOverview struct {
	Usage        map[string]TeamUsageComposition `json:"usage"`
	Month        string                          `json:"month"`
	Teams        []TeamSpend                     `json:"teams"`
	SmallTeams   int64                           `json:"small_teams"`
	LastUsageDay string                          `json:"last_usage_day"`
	Comparison   string                          `json:"comparison"`

	DaysWithUsage    int64   `json:"-"`
	DistinctGrossUSD float64 `json:"-"`
}

type TeamNetOverview struct {
	Month      string      `json:"month"`
	Teams      []TeamSpend `json:"teams"`
	SmallTeams int64       `json:"small_teams"`
	LoadedAt   string      `json:"loaded_at"`
	Comparison string      `json:"comparison"`

	KnownNetUSD      float64 `json:"-"`
	EnterpriseNetUSD float64 `json:"-"`
	ResidualNetUSD   float64 `json:"-"`
}

func roundCents(v float64) float64 { return math.Round(v*100) / 100 }

func NewTeamSpend(id, slug string, users int64, amount float64) TeamSpend {
	return TeamSpend{TeamID: id, TeamSlug: slug, Users: users, AmountUSD: roundCents(amount), PerUserUSD: roundCents(amount / float64(users)), raw: amount}
}

// WithChanges returns a copy of teams with month-over-month change from prev.
// A change is shown only when the team has n >= 5 in both months. Highlight
// marks a change of at least 10 USD and 10 % of the previous amount.
func WithChanges(teams, prev []TeamSpend) []TeamSpend {
	old := map[string]TeamSpend{}
	for _, t := range prev {
		old[t.TeamID] = t
	}
	out := make([]TeamSpend, len(teams))
	for i, t := range teams {
		t.ChangeUSD, t.Highlight = nil, false
		if p, ok := old[t.TeamID]; ok && t.Users >= MinTeamContributors && p.Users >= MinTeamContributors {
			diff := t.raw - p.raw
			change := roundCents(diff)
			t.ChangeUSD = &change
			t.Highlight = math.Abs(diff) >= 10 && (p.raw == 0 || math.Abs(diff)/math.Abs(p.raw) >= 0.1)
		}
		out[i] = t
	}
	return out
}

// TeamComparison decides whether month can be compared with the month before.
// Both months must be finished and have gross usage for every day.
func TeamComparison(month string, now time.Time, grossDays int64, prevGross *TeamGrossOverview, net, prevNet bool) string {
	first, _ := time.Parse("2006-01", month)
	prev := first.AddDate(0, -1, 0)
	full := month < now.UTC().Format("2006-01") &&
		grossDays == int64(first.AddDate(0, 1, -1).Day()) &&
		prevGross != nil && prevGross.DaysWithUsage == int64(prev.AddDate(0, 1, -1).Day())
	switch {
	case full && (!net || prevNet):
		return ComparisonOK
	case month == now.UTC().Format("2006-01"):
		return comparisonCurrentMonth
	case net && prevGross != nil && prevGross.LastUsageDay != "" && !prevNet:
		return ComparisonPreviousNetMiss
	default:
		return ComparisonIncomplete
	}
}

type teamNetRow struct {
	TeamID        string  `bigquery:"team_id"`
	TeamSlug      string  `bigquery:"team_slug"`
	Users         int64   `bigquery:"users"`
	Net           float64 `bigquery:"net"`
	SmallTeams    int64   `bigquery:"small_teams"`
	SmallUsers    int64   `bigquery:"small_users"`
	SmallNet      float64 `bigquery:"small_net"`
	KnownNet      float64 `bigquery:"known_net"`
	UnassignedNet float64 `bigquery:"unassigned_net"`
	NoUsageNet    float64 `bigquery:"no_usage_net"`
	EnterpriseNet float64 `bigquery:"enterprise_net"`
	LoadedAt      string  `bigquery:"loaded_at"`
}

func teamNetOverview(month string, rows []teamNetRow) *TeamNetOverview {
	if len(rows) == 0 {
		return nil
	}
	result := &TeamNetOverview{Month: month, Teams: []TeamSpend{}}
	for _, row := range rows {
		if row.TeamID != "" && row.Users >= MinTeamContributors {
			result.Teams = append(result.Teams, NewTeamSpend(row.TeamID, row.TeamSlug, row.Users, row.Net))
		}
		result.SmallTeams, result.KnownNetUSD, result.EnterpriseNetUSD = row.SmallTeams, row.KnownNet, row.EnterpriseNet
		result.LoadedAt = row.LoadedAt
	}
	result.ResidualNetUSD = result.EnterpriseNetUSD - result.KnownNetUSD
	return result
}

// GetTeamNetOverview only serves a month after the ingestion completion marker
// exists. Team rows overlap; only the distinct-user organization totals reconcile.
func (bq *BigQueryClient) GetTeamNetOverview(ctx context.Context, month string) (*TeamNetOverview, error) {
	if !IsValidYearMonth(month) {
		return nil, fmt.Errorf("invalid month %q", month)
	}
	first, _ := time.Parse("2006-01", month)
	now := time.Now().UTC()
	if !first.Before(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)) {
		return nil, nil
	}
	query := bq.client.Query(fmt.Sprintf(`
WITH completed AS (
 SELECT CAST(MAX(loaded_at) AS STRING) loaded_at
 FROM %s WHERE month=DATE(@month) AND scope_id='nav' AND status='complete'
), `+bq.teamUsageCTEs()+`, `+bq.teamNetCTEs()+`, exposure AS (
 SELECT m.day,m.user_id,m.team_id,m.team_slug,w.net
 FROM memberships m JOIN daily w USING(day,user_id)
), eligible_teams AS (
 SELECT m.team_id, COUNT(DISTINCT IF(w.net>0,m.user_id,NULL)) users
 FROM memberships m JOIN daily w USING(day,user_id)
 GROUP BY m.team_id
), team_counts AS (
 SELECT e.team_id,ANY_VALUE(e.team_slug) team_slug,MAX(k.users) users,SUM(e.net) net
 FROM exposure e JOIN eligible_teams k USING(team_id) GROUP BY e.team_id
), small_days AS (
 SELECT DISTINCT e.day,e.user_id,e.net FROM exposure e JOIN team_counts t USING(team_id)
 WHERE t.users<@minUsers
), small_contributors AS (
 SELECT COUNT(DISTINCT w.user_id) users FROM daily w JOIN memberships m USING(day,user_id)
 JOIN eligible_teams k USING(team_id) WHERE k.users<@minUsers AND w.net>0
), small AS (
 SELECT COALESCE(SUM(net),0) net FROM small_days
), assigned AS (
 SELECT COALESCE(SUM(net),0) net FROM daily w
 WHERE EXISTS (
 SELECT 1 FROM memberships m WHERE m.day=w.day AND m.user_id=w.user_id)
), totals AS (
 SELECT COALESCE(SUM(net),0) net FROM billed
), no_usage AS (
 SELECT COALESCE(SUM(net),0) net FROM unspread
), enterprise_snapshot AS (
 SELECT COUNTIF(sku='done') markers,COALESCE(SUM(IF(sku IN (`+billedSKUs+`),net_amount,0)),0) net
 FROM %s WHERE month=DATE(@month) AND scope_id='nav' AND user_id=''
), enterprise AS (
 SELECT COALESCE(SUM(net_amount),0) net FROM %s
 WHERE day>=DATE(@month) AND day<DATE_ADD(DATE(@month),INTERVAL 1 MONTH)
 AND scope_id='nav' AND product='Copilot' AND sku IN (`+billedSKUs+`)
)
SELECT IFNULL(t.team_id,'') team_id,IFNULL(t.team_slug,'') team_slug,
 IFNULL(t.users,0) users,IFNULL(t.net,0) net,
 (SELECT COUNTIF(users<@minUsers) FROM team_counts) small_teams,
  sc.users small_users,s.net small_net,o.net known_net,
  o.net-a.net unassigned_net,z.net no_usage_net,IF(es.markers>0,es.net,e.net) enterprise_net,c.loaded_at
FROM completed c CROSS JOIN small s CROSS JOIN small_contributors sc CROSS JOIN assigned a CROSS JOIN totals o CROSS JOIN no_usage z CROSS JOIN enterprise e CROSS JOIN enterprise_snapshot es
LEFT JOIN team_counts t ON t.users>=@minUsers
WHERE c.loaded_at IS NOT NULL ORDER BY t.team_slug`,
		bq.tableRef(bq.metricsDataset, "billing_user_monthly_runs"),
		bq.billingUserLatest(),
		bq.tableRef(bq.metricsDataset, "billing_usage_daily_model")))
	query.Parameters = append(monthRange(first, 1), bigquery.QueryParameter{Name: "month", Value: month + "-01"}, bigquery.QueryParameter{Name: "minUsers", Value: MinTeamContributors})
	// The billing table is only created when an operator starts a backfill.
	if _, err := bq.client.Dataset(bq.metricsDataset).Table("billing_user_monthly_runs").Metadata(ctx); err != nil {
		var apiErr *googleapi.Error
		if errors.As(err, &apiErr) && apiErr.Code == 404 {
			return nil, ErrTeamNetNotReady
		}
		return nil, fmt.Errorf("read billing run metadata: %w", err)
	}
	it, err := query.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read team net usage: %w", err)
	}
	rows, err := ReadAllRows[teamNetRow](it)
	if err != nil {
		return nil, err
	}
	return teamNetOverview(month, rows), nil
}

// teamUsageCTEs is shared by every team spend query, so the month and year
// views cannot drift apart: usage_days (gross AI credits per user and day) and
// memberships (teams per user and day), for days in [@from, @to).
func (bq *BigQueryClient) teamUsageCTEs() string {
	return fmt.Sprintf(`usage_days AS (
 SELECT day,DATE_TRUNC(day,MONTH) month,JSON_VALUE(raw_record,'$.user_id') user_id,
   COALESCE(SAFE_CAST(JSON_VALUE(raw_record,'$.ai_credits_used') AS FLOAT64),0) gross
 FROM %[1]s WHERE day>=DATE(@from) AND day<DATE(@to)
   AND scope='enterprise' AND scope_id='nav'
), memberships AS (
 SELECT DISTINCT day,DATE_TRUNC(day,MONTH) month,JSON_VALUE(raw_record,'$.user_id') user_id,
 JSON_VALUE(raw_record,'$.team_id') team_id,JSON_VALUE(raw_record,'$.slug') team_slug
 FROM %[2]s WHERE day>=DATE(@from) AND day<DATE(@to)
 AND scope='enterprise' AND scope_id='nav' AND JSON_VALUE(raw_record,'$.slug')!='nav-it-github-users'
 UNION DISTINCT
 -- user_teams starts 2026-05-06. Every day before the first snapshot uses
 -- each user's earliest known teams (all teams on their first snapshot day),
 -- usage or not, so billed members without usage count for their team too.
 SELECT d day,DATE_TRUNC(d,MONTH) month,f.user_id,f.team_id,f.team_slug FROM (
  SELECT user_id,team_id,team_slug FROM (
   SELECT day,JSON_VALUE(raw_record,'$.user_id') user_id,JSON_VALUE(raw_record,'$.team_id') team_id,
    JSON_VALUE(raw_record,'$.slug') team_slug,MIN(day) OVER(PARTITION BY JSON_VALUE(raw_record,'$.user_id')) first_day
   FROM %[2]s WHERE scope='enterprise' AND scope_id='nav')
  WHERE day=first_day AND team_slug!='nav-it-github-users') f
 CROSS JOIN UNNEST(GENERATE_DATE_ARRAY(DATE(@from),LEAST(DATE_SUB(DATE(@to),INTERVAL 1 DAY),
  (SELECT DATE_SUB(MIN(day),INTERVAL 1 DAY) FROM %[2]s WHERE scope='enterprise' AND scope_id='nav')))) d
)`, bq.tableRef(bq.metricsDataset, "user_metrics"), bq.tableRef(bq.metricsDataset, "user_teams"))
}

// teamNetCTEs builds on teamUsageCTEs: billed (net per user and month),
// daily (net spread over the user's usage days in the month) and unspread
// (billed net of users with no usage day in the month, «netto uten bruk»).
// This is the one place net is split over days; every view uses it.
func (bq *BigQueryClient) teamNetCTEs() string {
	return fmt.Sprintf(`billed AS (
 SELECT month,user_id,SUM(net_amount) net
 FROM %s WHERE month>=DATE(@from) AND month<DATE(@to) AND scope_id='nav' AND user_id!='' AND sku IN (`+billedSKUs+`)
 GROUP BY month,user_id
), weighted AS (
 -- Net is weighted by gross when the user has gross in the month. Otherwise
 -- it is spread evenly over the usage days: premium months have no
 -- ai_credits_used, and it only exists from 2026-06-19.
 SELECT u.day,u.user_id,b.net * IF(SUM(u.gross) OVER w>0,
   u.gross/SUM(u.gross) OVER w, 1/COUNT(*) OVER w) net
 FROM usage_days u JOIN billed b USING(month,user_id)
 WINDOW w AS (PARTITION BY u.month,u.user_id)
), daily AS (
 SELECT day,user_id,net FROM weighted
), unspread AS (
 SELECT b.month,b.user_id,b.net FROM billed b
 WHERE NOT EXISTS (SELECT 1 FROM usage_days u WHERE u.user_id=b.user_id AND u.month=b.month)
)`, bq.billingUserLatest())
}

// billingUserLatest is billing_user_monthly with one row per month, user and
// SKU: the latest load. A rerun that appends instead of replacing a user's
// rows must not count them twice.
//
// ponytail: per SKU, not per load: rows in one load differ in loaded_at by
// microseconds, so there is no load id to match. A SKU that vanishes in a
// rerun keeps its old row; the rerun's DELETE removes it today.
func (bq *BigQueryClient) billingUserLatest() string {
	return "(SELECT * FROM " + bq.tableRef(bq.metricsDataset, "billing_user_monthly") +
		" WHERE TRUE QUALIFY ROW_NUMBER() OVER(PARTITION BY month,scope_id,user_id,sku ORDER BY loaded_at DESC)=1)"
}

// monthRange sets @from and @to to cover months whole months from first.
func monthRange(first time.Time, months int) []bigquery.QueryParameter {
	return []bigquery.QueryParameter{
		{Name: "from", Value: first.Format("2006-01-02")},
		{Name: "to", Value: first.AddDate(0, months, 0).Format("2006-01-02")},
	}
}

func (c *CachedBigQueryClient) GetTeamNetOverview(ctx context.Context, month string) (*TeamNetOverview, error) {
	ctx, cancel := withQueryTimeout(ctx)
	defer cancel()
	return getCachedValue(c, "team_net_"+month, func() (*TeamNetOverview, error) {
		return c.client.GetTeamNetOverview(ctx, month)
	})
}

// billedSKUs are the per-user Copilot SKUs every net query counts: AI credits
// from June 2026, premium requests before that.
const billedSKUs = "'Copilot AI Credits','Copilot Cloud Agent','Copilot Premium Request','Coding Agent Premium Request'"

const MinTeamContributors = 5

// GetUserTeams reads the caller's teams from the latest team_members roster
// snapshot. user_teams only holds users active that day, so it is only the
// fallback (last 30 days) for logins absent from the roster, or when the
// roster table does not exist yet.
func (bq *BigQueryClient) GetUserTeams(ctx context.Context, userLogin string) ([]string, error) {
	roster, err := bq.tableExists(ctx, "team_members")
	if err != nil {
		return nil, err
	}
	recent := fmt.Sprintf(`SELECT DISTINCT JSON_VALUE(raw_record,'$.slug') team_slug FROM %s
WHERE day>=DATE_SUB(CURRENT_DATE(),INTERVAL 30 DAY)
AND scope='enterprise' AND scope_id='nav' AND JSON_VALUE(raw_record,'$.slug') IS NOT NULL
AND LOWER(JSON_VALUE(raw_record,'$.user_login'))=LOWER(@login)`, bq.tableRef(bq.metricsDataset, "user_teams"))
	sql := recent
	if roster {
		members := bq.tableRef(bq.metricsDataset, "team_members")
		sql = fmt.Sprintf(`WITH roster AS (SELECT DISTINCT team_slug FROM %s
WHERE date=(SELECT MAX(date) FROM %s) AND LOWER(login)=LOWER(@login)),
recent AS (%s)
SELECT team_slug FROM roster
UNION DISTINCT
SELECT team_slug FROM recent WHERE NOT EXISTS (SELECT 1 FROM roster)`, members, members, recent)
	}
	query := bq.client.Query(sql)
	query.Parameters = []bigquery.QueryParameter{{Name: "login", Value: userLogin}}
	it, err := query.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read caller teams: %w", err)
	}
	var slugs []string
	for {
		var row struct {
			TeamSlug string `bigquery:"team_slug"`
		}
		if err := it.Next(&row); err != nil {
			if err == iterator.Done {
				return userTeamSlugs(slugs), nil
			}
			return nil, err
		}
		slugs = append(slugs, row.TeamSlug)
	}
}

// userTeamSlugs dedupes and sorts slugs and drops the all-users team.
func userTeamSlugs(slugs []string) []string {
	teams := []string{}
	for _, s := range slugs {
		if s != "" && s != "nav-it-github-users" && !slices.Contains(teams, s) {
			teams = append(teams, s)
		}
	}
	slices.Sort(teams)
	return teams
}

// GetRosterTeams reads the caller's teams from the latest team_members roster
// only, with no activity fallback: budget team choices must reflect current
// membership. A missing roster table is an error (membership unknown).
func (bq *BigQueryClient) GetRosterTeams(ctx context.Context, userLogin string) ([]string, error) {
	rows, err := bq.readRoster(ctx, userLogin)
	if err != nil {
		return nil, err
	}
	return rosterTeams(rows, time.Now())
}

// readRoster returns the raw roster rows, snapshot date included, so a cached
// copy can be checked for age again on every hit.
func (bq *BigQueryClient) readRoster(ctx context.Context, userLogin string) ([]rosterRow, error) {
	members := bq.tableRef(bq.metricsDataset, "team_members")
	// Always one row: snapshot_date tells "no snapshot" from "not in it".
	query := bq.client.Query(fmt.Sprintf(`WITH snap AS (SELECT MAX(date) d FROM %s)
SELECT snap.d snapshot_date, t.team_slug FROM snap
LEFT JOIN %s t ON t.date = snap.d AND LOWER(t.login) = LOWER(@login)`, members, members))
	query.Parameters = []bigquery.QueryParameter{{Name: "login", Value: userLogin}}
	it, err := query.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read roster teams: %w", err)
	}
	var rows []rosterRow
	for {
		var row rosterRow
		if err := it.Next(&row); err != nil {
			if err == iterator.Done {
				return rows, nil
			}
			return nil, err
		}
		rows = append(rows, row)
	}
}

type rosterRow struct {
	SnapshotDate bigquery.NullDate   `bigquery:"snapshot_date"`
	TeamSlug     bigquery.NullString `bigquery:"team_slug"`
}

var errNoRosterSnapshot = errors.New("team roster has no recent snapshot")

// rosterMaxAgeDays is how old the latest team_members snapshot may be (in
// days) before budget team membership counts as unknown. Ingestion is daily.
const rosterMaxAgeDays = 2

// rosterTeams turns roster rows into slugs. No snapshot means membership is
// unknown (an error), not that the user is in no team.
func rosterTeams(rows []rosterRow, now time.Time) ([]string, error) {
	if len(rows) == 0 || !rows[0].SnapshotDate.Valid {
		return nil, errNoRosterSnapshot
	}
	// A failed ingestion leaves old rows behind; an old snapshot would keep
	// accepting people who have left, so it counts as unknown too.
	if d := rows[0].SnapshotDate.Date; d.DaysSince(civil.DateOf(now)) < -rosterMaxAgeDays {
		return nil, errNoRosterSnapshot
	}
	var slugs []string
	for _, r := range rows {
		if r.TeamSlug.Valid {
			slugs = append(slugs, r.TeamSlug.StringVal)
		}
	}
	return userTeamSlugs(slugs), nil
}

func (c *CachedBigQueryClient) GetRosterTeams(ctx context.Context, login string) ([]string, error) {
	ctx, cancel := withQueryTimeout(ctx)
	defer cancel()
	rows, err := getCachedValue(c, "roster_rows_"+login, func() ([]rosterRow, error) {
		return c.client.readRoster(ctx, login)
	})
	if err != nil {
		return nil, err
	}
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	return rosterTeams(rows, now()) // age is checked on every hit, not only on load
}

func (c *CachedBigQueryClient) GetUserTeams(ctx context.Context, login string) ([]string, error) {
	ctx, cancel := withQueryTimeout(ctx)
	defer cancel()
	return getCachedValue(c, "user_teams_"+login, func() ([]string, error) {
		return c.client.GetUserTeams(ctx, login)
	})
}

var ErrTeamNetNotReady = errors.New("team net billing not ready")

type TeamGrossRow struct {
	TeamID          string  `bigquery:"team_id"`
	TeamSlug        string  `bigquery:"team_slug"`
	Users           int64   `bigquery:"users"`
	Gross           float64 `bigquery:"gross"`
	SmallTeams      int64   `bigquery:"small_teams"`
	SmallUsers      int64   `bigquery:"small_users"`
	SmallGross      float64 `bigquery:"small_gross"`
	DistinctGross   float64 `bigquery:"distinct_gross"`
	LastDay         string  `bigquery:"last_day"`
	DaysWithUsage   int64   `bigquery:"days_with_usage"`
	UnassignedGross float64 `bigquery:"unassigned_gross"`
}

// The small-team bucket counts distinct user-days, even when the same person
// belongs to several hidden teams. It can also overlap visible teams.
func (bq *BigQueryClient) GetTeamGrossOverview(ctx context.Context, month string) (*TeamGrossOverview, error) {
	if !IsValidYearMonth(month) {
		return nil, fmt.Errorf("invalid month %q", month)
	}
	query := bq.client.Query(`
WITH ` + bq.teamUsageCTEs() + `, users AS (
  SELECT day, user_id, gross * 0.01 gross FROM usage_days
), teams AS (
  SELECT day, user_id, team_id, team_slug FROM memberships
), exposure AS (
  SELECT t.day, t.user_id, t.team_id, t.team_slug, u.gross
  FROM teams t JOIN users u USING (day, user_id)
), team_counts AS (
  SELECT team_id, ANY_VALUE(team_slug) team_slug, COUNT(DISTINCT IF(gross > 0,user_id,NULL)) users, SUM(gross) gross
  FROM exposure GROUP BY team_id
), hidden_days AS (
  SELECT DISTINCT e.day, e.user_id, e.gross
  FROM exposure e JOIN team_counts c USING (team_id) WHERE c.users < @minUsers
), summary AS (
  SELECT COUNTIF(users < @minUsers) small_teams FROM team_counts
), hidden AS (
  SELECT COUNT(DISTINCT IF(gross>0,user_id,NULL)) users, COALESCE(SUM(gross), 0) gross FROM hidden_days
), totals AS (
  SELECT COALESCE(SUM(gross), 0) gross, IFNULL(CAST(MAX(day) AS STRING), '') last_day,
    COUNT(DISTINCT day) days_with_usage FROM users
), unassigned AS (
  SELECT COALESCE(SUM(u.gross), 0) gross
  FROM users u LEFT JOIN teams t USING (day, user_id) WHERE t.user_id IS NULL
)
SELECT IFNULL(c.team_id, '') team_id, IFNULL(c.team_slug, '') team_slug,
  IFNULL(c.users, 0) users, IFNULL(c.gross, 0) gross,
  s.small_teams, h.users small_users, h.gross small_gross,
  o.gross distinct_gross, o.last_day, o.days_with_usage, a.gross unassigned_gross
FROM summary s CROSS JOIN hidden h
CROSS JOIN totals o CROSS JOIN unassigned a
LEFT JOIN team_counts c ON c.users >= @minUsers ORDER BY c.team_slug`)
	first, _ := time.Parse("2006-01", month)
	query.Parameters = append(monthRange(first, 1), bigquery.QueryParameter{Name: "minUsers", Value: MinTeamContributors})
	it, err := query.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read team gross usage: %w", err)
	}
	rows, err := ReadAllRows[TeamGrossRow](it)
	if err != nil {
		return nil, err
	}
	usage, usageErr := bq.getTeamUsageComposition(ctx, month)
	return BuildTeamGrossOverview(month, rows, usage, usageErr), nil
}

func BuildTeamGrossOverview(month string, rows []TeamGrossRow, usage map[string]TeamUsageComposition, usageErr error) *TeamGrossOverview {
	result := &TeamGrossOverview{Month: month, Teams: []TeamSpend{}}
	for _, row := range rows {
		if row.TeamID != "" && row.Users >= MinTeamContributors {
			result.Teams = append(result.Teams, NewTeamSpend(row.TeamID, row.TeamSlug, row.Users, row.Gross))
		}
		result.SmallTeams, result.DistinctGrossUSD, result.LastUsageDay = row.SmallTeams, row.DistinctGross, row.LastDay
		result.DaysWithUsage = row.DaysWithUsage
	}
	if usageErr != nil {
		slog.Warn("Team usage composition unavailable")
		return result
	}
	result.Usage = map[string]TeamUsageComposition{}
	for _, team := range result.Teams {
		composition := usage[team.TeamID]
		if len(composition.Providers) == 0 {
			composition.Providers = []string{}
		}
		if len(composition.Categories) == 0 {
			composition.Categories = []string{}
		}
		result.Usage[team.TeamID] = composition
	}
	return result
}

func (c *CachedBigQueryClient) GetTeamGrossOverview(ctx context.Context, month string) (*TeamGrossOverview, error) {
	ctx, cancel := withQueryTimeout(ctx)
	defer cancel()
	return getCachedValue(c, "team_gross_"+month, func() (*TeamGrossOverview, error) {
		return c.client.GetTeamGrossOverview(ctx, month)
	})
}

// GitHubTeam is one org team a raise can be charged to (statistics only).
type GitHubTeam struct {
	Slug string `bigquery:"slug" json:"id"`
	Name string `bigquery:"name" json:"name"`
}

// GetGitHubTeams lists the org's teams from the latest team_members roster,
// named from user_teams where a member was active in the last 30 days.
func (bq *BigQueryClient) GetGitHubTeams(ctx context.Context) ([]GitHubTeam, error) {
	members := bq.tableRef(bq.metricsDataset, "team_members")
	sql := fmt.Sprintf(`WITH names AS (SELECT JSON_VALUE(raw_record,'$.slug') slug, ANY_VALUE(JSON_VALUE(raw_record,'$.name')) name FROM %s
WHERE day>=DATE_SUB(CURRENT_DATE(),INTERVAL 30 DAY) AND scope='enterprise' AND scope_id='nav' GROUP BY slug)
SELECT DISTINCT m.team_slug slug, IFNULL(n.name, m.team_slug) name FROM %s m LEFT JOIN names n ON n.slug=m.team_slug
WHERE m.date=(SELECT MAX(date) FROM %s) AND m.team_slug!='nav-it-github-users' ORDER BY slug`,
		bq.tableRef(bq.metricsDataset, "user_teams"), members, members)
	it, err := bq.client.Query(sql).Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read github teams: %w", err)
	}
	return ReadAllRows[GitHubTeam](it)
}

func (c *CachedBigQueryClient) GetGitHubTeams(ctx context.Context) ([]GitHubTeam, error) {
	ctx, cancel := withQueryTimeout(ctx)
	defer cancel()
	return getCachedValue(c, "github_teams", func() ([]GitHubTeam, error) {
		return c.client.GetGitHubTeams(ctx)
	})
}

// GetSeatActivity returns the newest day in user_metrics and, per lower-cased
// login, the last day with a row in the past 60 days (YYYY-MM-DD). Any row
// counts as activity, the widest reading, so the seat cleanup keeps more seats.
func (bq *BigQueryClient) GetSeatActivity(ctx context.Context) (string, map[string]string, error) {
	q := bq.client.Query(fmt.Sprintf(`WITH u AS (
SELECT day, LOWER(JSON_VALUE(raw_record,'$.user_login')) login FROM %s
WHERE scope IN ('enterprise','organization') AND day >= DATE_SUB(CURRENT_DATE(), INTERVAL 60 DAY))
SELECT login, FORMAT_DATE('%%Y-%%m-%%d', MAX(day)) last_day, FORMAT_DATE('%%Y-%%m-%%d', (SELECT MAX(day) FROM u)) latest
FROM u WHERE login IS NOT NULL GROUP BY login`, bq.tableRef(bq.metricsDataset, "user_metrics")))
	it, err := q.Read(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("read seat activity: %w", err)
	}
	latest, last := "", map[string]string{}
	for {
		var row struct {
			Login   string `bigquery:"login"`
			LastDay string `bigquery:"last_day"`
			Latest  string `bigquery:"latest"`
		}
		err := it.Next(&row)
		if errors.Is(err, iterator.Done) {
			return latest, last, nil
		}
		if err != nil {
			return "", nil, fmt.Errorf("read seat activity: %w", err)
		}
		latest, last[row.Login] = row.Latest, row.LastDay
	}
}
