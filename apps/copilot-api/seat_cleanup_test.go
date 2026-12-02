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
	for _, tc := range []struct {
		flag, cluster string
		want          bool
	}{
		{"true", "prod-gcp", true},
		{"true", "dev-gcp", false},
		{"true", "", false},
		{"TRUE", "prod-gcp", false},
		{"1", "prod-gcp", false},
		{"", "prod-gcp", false},
		{"false", "prod-gcp", false},
	} {
		if got, why := removalEnabled(tc.flag, tc.cluster); got != tc.want || why == "" {
			t.Errorf("removalEnabled(%q, %q) = %v, %q", tc.flag, tc.cluster, got, why)
		}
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
