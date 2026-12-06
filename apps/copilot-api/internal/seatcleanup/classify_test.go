package seatcleanup

import (
	"strconv"
	"testing"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

func TestClassify(t *testing.T) {
	cutoff := daysAgo(60)
	older := cutoff.Add(-time.Second)
	pending := "2026-12-31"
	for _, tc := range []struct {
		name    string
		created time.Time
		last    *time.Time
		row     string
		pending *string
		noID    bool
		team    bool
		want    Counts
	}{
		{name: "missing ID despite recent GitHub activity", created: older, last: &cutoff, noID: true, want: Counts{Unknown: 1}},
		{name: "new at the cutoff despite BigQuery activity", created: cutoff, row: cutoff.Format(time.DateOnly), want: Counts{Unknown: 1}},
		{name: "pending despite recent GitHub activity", created: older, last: &cutoff, pending: &pending, want: Counts{Unknown: 1}},
		{name: "GitHub activity at cutoff on team seat", created: older, last: &cutoff, team: true, want: Counts{Active: 1}},
		{name: "BigQuery day at cutoff outweighs stale GitHub", created: older, last: &older, row: cutoff.Format(time.DateOnly), want: Counts{Active: 1}},
		{name: "both sources older than cutoff", created: older, last: &older, row: older.AddDate(0, 0, -1).Format(time.DateOnly), want: Counts{Stale: 1}},
		{name: "no recorded activity on team seat", created: older, team: true, want: Counts{NeverUsed: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := seat("", tc.created, tc.last)
			s.PendingCancellationDate = tc.pending
			if tc.noID {
				s.Assignee.ID = 0
			}
			if tc.team {
				s.AssigningTeam = &struct {
					Slug string `json:"slug"`
				}{Slug: "team"}
			}
			activity := bqstore.SeatActivity{LastActive: map[string]string{strconv.FormatInt(s.Assignee.ID, 10): tc.row}}
			if got := Classify(now, []github.SeatListing{s}, activity); got != tc.want {
				t.Errorf("Classify = %+v, want %+v", got, tc.want)
			}
		})
	}
}
