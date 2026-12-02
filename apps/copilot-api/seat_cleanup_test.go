package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/github"
	"github.com/navikt/copilot/apps/copilot-api/internal/seatcleanup"
)

func TestSeatCleanupDryRunAndErrors(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	var seats []github.SeatListing
	for _, l := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q", "r", "s", "t"} {
		s := github.SeatListing{CreatedAt: now.AddDate(-1, 0, 0)}
		s.Assignee.Login = l
		if l > "b" {
			recent := now.AddDate(0, 0, -1)
			s.LastActivityAt = &recent
		}
		seats = append(seats, s)
	}
	act := seatcleanup.Activity{LatestDay: "2026-12-01"}
	var calls int
	unassign := func(context.Context, string) error { calls++; return errors.New("boom") }

	if code := seatCleanup(context.Background(), now, seats, act, false, unassign); code != 0 || calls != 0 {
		t.Fatalf("dry run: code=%d calls=%d", code, calls)
	}
	if code := seatCleanup(context.Background(), now, seats, act, true, unassign); code != 1 || calls != 1 {
		t.Fatalf("failing removal: code=%d calls=%d", code, calls)
	}
	calls = 0
	if code := seatCleanup(context.Background(), now, seats, seatcleanup.Activity{}, true, unassign); code != 1 || calls != 0 {
		t.Fatalf("missing data: code=%d calls=%d", code, calls)
	}
}
