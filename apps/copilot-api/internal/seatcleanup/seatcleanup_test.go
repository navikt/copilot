package seatcleanup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

var now = time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)

func daysAgo(n int) time.Time { return now.AddDate(0, 0, -n) }

var nextID int64 = 1000

func seat(login string, created time.Time, last *time.Time) github.SeatListing {
	s := github.SeatListing{CreatedAt: created, LastActivityAt: last}
	s.Assignee.Login = login
	nextID++
	s.Assignee.ID = nextID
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

// days returns every day from 40 to newest days ago.
func days(newest int) []string {
	var d []string
	for i := 40; i >= newest; i-- {
		d = append(d, daysAgo(i).Format(time.DateOnly))
	}
	return d
}

func fresh() bqstore.SeatActivity {
	return bqstore.SeatActivity{Days: days(1), LastActive: map[string]string{}}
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
		s := seat("renamed", daysAgo(400), nil)
		act.LastActive[fmt.Sprint(s.Assignee.ID)] = daysAgo(tc.days).Format(time.DateOnly) // joined on ID, not login
		p, err := Select(now, padded(s), act)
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

func TestSelectAbortsOnMissingStaleOrIncompleteData(t *testing.T) {
	seats := padded(seat("u", daysAgo(400), nil))
	hole := days(1)
	hole = append(hole[:20], hole[21:]...) // drops 20 days ago, inside the window
	for name, d := range map[string][]string{
		"missing": nil, "garbage": {"x"}, "4 days old": days(4), "hole in window": hole,
	} {
		if _, err := Select(now, seats, bqstore.SeatActivity{Days: d}); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := Select(now, seats, bqstore.SeatActivity{Days: days(3)}); err != nil {
		t.Errorf("3 days old: %v", err)
	}
	early := append([]string{daysAgo(50).Format(time.DateOnly)}, days(1)...) // hole before the window is fine
	early = append(early[:2], early[3:]...)
	if _, err := Select(now, seats, bqstore.SeatActivity{Days: early}); err != nil {
		t.Errorf("hole before window: %v", err)
	}
}

func TestSelectAbortsOnSeatWithoutLogin(t *testing.T) {
	s := seat("", daysAgo(400), nil)
	if _, err := Select(now, padded(s), fresh()); err == nil {
		t.Fatal("want error for seat without login")
	}
	noID := seat("someone", daysAgo(400), nil)
	noID.Assignee.ID = 0
	if _, err := Select(now, padded(noID), fresh()); err == nil {
		t.Fatal("want error for seat without ID")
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
