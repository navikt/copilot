package seatcleanup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

var now = time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)

func daysAgo(n int) time.Time { return now.AddDate(0, 0, -n) }

func seat(login string, created time.Time, last *time.Time) github.SeatListing {
	s := github.SeatListing{CreatedAt: created, LastActivityAt: last}
	s.Assignee.Login = login
	return s
}

// padded adds active seats so the 10 % cap does not trip.
func padded(seats ...github.SeatListing) []github.SeatListing {
	recent := daysAgo(1)
	for i := 0; i < 50; i++ {
		seats = append(seats, seat(fmt.Sprintf("pad%d", i), daysAgo(400), &recent))
	}
	return seats
}

func fresh() Activity {
	return Activity{LatestDay: daysAgo(1).Format(time.DateOnly), LastActive: map[string]string{}}
}

func TestSelectGitHubActivityBoundaries(t *testing.T) {
	for _, tc := range []struct {
		days   int
		remove bool
	}{{29, false}, {30, false}, {31, true}} {
		last := daysAgo(tc.days)
		p, err := Select(now, padded(seat("u", daysAgo(400), &last)), fresh())
		if err != nil {
			t.Fatal(err)
		}
		if got := len(p.Remove) == 1; got != tc.remove {
			t.Errorf("last activity %d days ago: remove=%v, want %v", tc.days, got, tc.remove)
		}
	}
}

func TestSelectBigQueryActivityBoundaries(t *testing.T) {
	for _, tc := range []struct {
		days   int
		remove bool
	}{{29, false}, {30, false}, {31, true}} {
		act := fresh()
		act.LastActive["u"] = daysAgo(tc.days).Format(time.DateOnly)
		p, err := Select(now, padded(seat("U", daysAgo(400), nil)), act) // login case differs
		if err != nil {
			t.Fatal(err)
		}
		if got := len(p.Remove) == 1; got != tc.remove {
			t.Errorf("BigQuery activity %d days ago: remove=%v, want %v", tc.days, got, tc.remove)
		}
	}
}

func TestSelectSeatAgeBoundaries(t *testing.T) {
	for _, tc := range []struct {
		days   int
		remove bool
	}{{0, false}, {29, false}, {30, false}, {31, true}} {
		p, err := Select(now, padded(seat("u", daysAgo(tc.days), nil)), fresh())
		if err != nil {
			t.Fatal(err)
		}
		if got := len(p.Remove) == 1; got != tc.remove {
			t.Errorf("seat %d days old: remove=%v, want %v", tc.days, got, tc.remove)
		}
	}
}

func TestSelectSkipsTeamAndPending(t *testing.T) {
	team := seat("team", daysAgo(400), nil)
	team.AssigningTeam = &struct {
		Slug string `json:"slug"`
	}{"x"}
	pending := seat("pending", daysAgo(400), nil)
	d := "2026-12-31"
	pending.PendingCancellationDate = &d
	p, err := Select(now, padded(team, pending), fresh())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Remove) != 0 || p.Team != 1 || p.Pending != 1 {
		t.Fatalf("plan = %+v", p)
	}
}

func TestSelectAbortsOnMissingOrStaleData(t *testing.T) {
	seats := padded(seat("u", daysAgo(400), nil))
	for name, latest := range map[string]string{
		"missing": "", "garbage": "x", "4 days old": daysAgo(4).Format(time.DateOnly),
	} {
		if _, err := Select(now, seats, Activity{LatestDay: latest}); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := Select(now, seats, Activity{LatestDay: daysAgo(3).Format(time.DateOnly)}); err != nil {
		t.Errorf("3 days old: %v", err)
	}
}

func TestSelectAbortsOverCap(t *testing.T) {
	seats := padded() // 50 active
	for i := 0; i < 6; i++ {
		seats = append(seats, seat(fmt.Sprintf("u%d", i), daysAgo(400), nil))
	}
	// 56 seats: cap 5, 6 unused.
	p, err := Select(now, seats, fresh())
	if err == nil || !strings.Contains(err.Error(), "cap") || p.Remove != nil {
		t.Fatalf("want cap error and no plan, got %+v, %v", p, err)
	}
	p, err = Select(now, seats[:55], fresh())
	if err != nil || len(p.Remove) != 5 {
		t.Fatalf("at cap: %+v, %v", p, err)
	}
}

func TestRemoveStopsAndReportsOnError(t *testing.T) {
	var calls []string
	n, err := Remove(context.Background(), []string{"a", "b", "c"}, func(_ context.Context, l string) error {
		calls = append(calls, l)
		if l == "b" {
			return errors.New("boom")
		}
		return nil
	})
	if n != 1 || err == nil || len(calls) != 2 {
		t.Fatalf("n=%d err=%v calls=%v", n, err, calls)
	}
}
