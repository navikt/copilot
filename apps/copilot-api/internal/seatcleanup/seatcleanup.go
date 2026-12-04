// Package seatcleanup picks and removes unused Copilot seats (issue #3218).
//
// A seat is unused when it is older than InactiveDays and neither GitHub's
// last_activity_at nor BigQuery's user_metrics shows activity in the last
// InactiveDays. Both sources must agree: either one showing activity keeps
// the seat, so a gap in one source cannot remove an active user. The sources
// are joined on the GitHub user ID, so renamed users still match.
package seatcleanup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

const (
	InactiveDays = 30
	// BigQuery's newest day may lag a few days; older than this means the metrics job is broken.
	MaxStaleDays = 3
	// MaxSharePercent caps removals per run; more than this points to a data fault.
	MaxSharePercent = 10
	reason          = "no activity in 30 days, seat older than 30 days"
)

// Plan is what Select decided. Remove holds logins; the rest are counts.
type Plan struct {
	Total, Active, New, Team, Pending int
	Remove                            []string
}

func latestActivityDay(now time.Time, days []string) (time.Time, error) {
	if len(days) == 0 {
		return time.Time{}, errors.New("activity data missing: no days in user_metrics")
	}
	latestDay := slices.Max(days)
	latest, err := time.Parse(time.DateOnly, latestDay)
	if err != nil {
		return time.Time{}, fmt.Errorf("activity data invalid: day %q", latestDay)
	}
	today := now.UTC().Truncate(24 * time.Hour)
	if latest.Before(today.AddDate(0, 0, -MaxStaleDays)) {
		return time.Time{}, fmt.Errorf("activity data stale: newest day %s is more than %d days old", latestDay, MaxStaleDays)
	}
	return latest, nil
}

// Select returns the seats to remove, or an error (and no plan) when the
// activity data is stale or has a missing day in the window, or the removals
// exceed the cap.
func Select(now time.Time, seats []github.SeatListing, act bqstore.SeatActivity) (Plan, error) {
	latest, err := latestActivityDay(now, act.Days)
	if err != nil {
		return Plan{}, err
	}
	cutoff := now.AddDate(0, 0, -InactiveDays)
	cutoffDay := cutoff.UTC().Truncate(24 * time.Hour)
	for d := cutoffDay; !d.After(latest); d = d.AddDate(0, 0, 1) {
		if !slices.Contains(act.Days, d.Format(time.DateOnly)) {
			return Plan{}, fmt.Errorf("activity data incomplete: no rows for %s", d.Format(time.DateOnly))
		}
	}
	cutoffStr := cutoffDay.Format(time.DateOnly)

	p := Plan{Total: len(seats)}
	for _, s := range seats {
		switch {
		case s.Assignee.Login == "" || s.Assignee.ID == 0:
			return Plan{}, errors.New("seat without assignee login or ID")
		case s.PendingCancellationDate != nil:
			p.Pending++
		case !s.CreatedAt.Before(cutoff):
			p.New++
		case activeSince(s, act, cutoff, cutoffStr):
			p.Active++
		case s.AssigningTeam != nil:
			p.Team++
		default:
			p.Remove = append(p.Remove, s.Assignee.Login)
		}
	}
	if limit := p.Total * MaxSharePercent / 100; len(p.Remove) > limit {
		return Plan{}, fmt.Errorf("%d removals exceed the cap of %d (%d%% of %d seats)", len(p.Remove), limit, MaxSharePercent, p.Total)
	}
	return p, nil
}

// Remove unassigns each login in turn and stops at the first error. It
// returns how many it removed, so the caller can report a partial run.
func Remove(ctx context.Context, logins []string, unassign func(context.Context, string) error) (int, error) {
	for i, login := range logins {
		if err := unassign(ctx, login); err != nil {
			slog.Error("Seat cleanup: removal failed", "login", login)
			return i, fmt.Errorf("remove seat %d of %d: %w", i+1, len(logins), err)
		}
		slog.Info("Seat cleanup: removed seat", "login", login, "reason", reason)
	}
	return len(logins), nil
}
