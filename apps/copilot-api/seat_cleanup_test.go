package main

import (
	"context"
	"errors"
	"testing"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

func TestSeatCleanupDryRunAndErrors(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	var seats []github.SeatListing
	for _, l := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q", "r", "s", "t"} {
		s := github.SeatListing{CreatedAt: now.AddDate(-1, 0, 0)}
		s.Assignee.Login = l
		s.Assignee.ID = int64(len(seats) + 1)
		if l > "b" {
			recent := now.AddDate(0, 0, -1)
			s.LastActivityAt = &recent
		}
		seats = append(seats, s)
	}
	var d []string
	for i := 31; i >= 1; i-- {
		d = append(d, now.AddDate(0, 0, -i).Format(time.DateOnly))
	}
	act := bqstore.SeatActivity{Days: d}
	var calls int
	unassign := func(context.Context, string) error { calls++; return errors.New("boom") }

	if code := seatCleanup(context.Background(), now, seats, act, false, unassign); code != 0 || calls != 0 {
		t.Fatalf("dry run: code=%d calls=%d", code, calls)
	}
	if code := seatCleanup(context.Background(), now, seats, act, true, unassign); code != 1 || calls != 1 {
		t.Fatalf("failing removal: code=%d calls=%d", code, calls)
	}
	calls = 0
	if code := seatCleanup(context.Background(), now, seats, bqstore.SeatActivity{}, true, unassign); code != 1 || calls != 0 {
		t.Fatalf("missing data: code=%d calls=%d", code, calls)
	}
}

func TestRemovalEnabled(t *testing.T) {
	lastDay := time.Date(2026, 12, 31, 6, 0, 0, 0, time.UTC)
	otherDay := time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		flag, cluster string
		now           time.Time
		want          bool
	}{
		{"true", "prod-gcp", lastDay, true},
		{"true", "prod-gcp", otherDay, false},
		{"true", "dev-gcp", lastDay, false},
		{"true", "", lastDay, false},
		{"TRUE", "prod-gcp", lastDay, false},
		{"1", "prod-gcp", lastDay, false},
		{"", "prod-gcp", lastDay, false},
		{"false", "prod-gcp", lastDay, false},
	} {
		if got, why := removalEnabled(tc.flag, tc.cluster, tc.now); got != tc.want || why == "" {
			t.Errorf("removalEnabled(%q, %q, %v) = %v, %q", tc.flag, tc.cluster, tc.now, got, why)
		}
	}
}

func TestLastDayOfMonth(t *testing.T) {
	utc := func(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, time.UTC) }
	for _, tc := range []struct {
		now  time.Time
		want bool
	}{
		{utc(2027, 2, 28, 6), true},   // 28 days
		{utc(2028, 2, 28, 6), false},  // leap year
		{utc(2028, 2, 29, 6), true},   // 29 days
		{utc(2026, 11, 30, 6), true},  // 30 days
		{utc(2026, 11, 29, 6), false}, // second to last
		{utc(2026, 12, 31, 6), true},  // 31 days, year change
		{utc(2027, 1, 1, 6), false},
		{utc(2026, 12, 1, 6), false},
		{utc(2026, 12, 30, 23), true},  // 00:00 on the 31st in Oslo
		{utc(2026, 12, 31, 23), false}, // already 1 January in Oslo
		{utc(2027, 3, 31, 6), true},    // after the switch to summer time
	} {
		if got := lastDayOfMonth(tc.now); got != tc.want {
			t.Errorf("lastDayOfMonth(%v) = %v, want %v", tc.now, got, tc.want)
		}
	}
}

func TestUntilMonthEnds(t *testing.T) {
	clock := time.Date(2026, 12, 31, 22, 59, 0, 0, time.UTC) // 23:59 in Oslo
	var removed []string
	unassign := untilMonthEnds(func() time.Time { return clock }, func(_ context.Context, login string) error {
		removed = append(removed, login)
		return nil
	})
	if err := unassign(context.Background(), "a"); err != nil {
		t.Fatalf("before midnight: %v", err)
	}
	clock = clock.Add(2 * time.Minute)
	if err := unassign(context.Background(), "b"); err == nil {
		t.Fatal("after Oslo midnight: removal allowed")
	}
	if len(removed) != 1 || removed[0] != "a" {
		t.Errorf("removed %v, want [a]", removed)
	}
}

func TestUnassignResult(t *testing.T) {
	if err := unassignResult(&github.UnassignResult{SeatsCancelled: 1}, nil); err != nil {
		t.Fatal(err)
	}
	for _, res := range []*github.UnassignResult{nil, {SeatsCancelled: 0}, {SeatsCancelled: 2}} {
		if unassignResult(res, nil) == nil {
			t.Errorf("want error for %+v", res)
		}
	}
	if unassignResult(&github.UnassignResult{SeatsCancelled: 1}, errors.New("boom")) == nil {
		t.Error("want error passed through")
	}
}
