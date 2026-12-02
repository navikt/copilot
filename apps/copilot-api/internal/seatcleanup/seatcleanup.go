// Package seatcleanup picks and removes unused Copilot seats (issue #3218).
//
// A seat is unused when it is older than InactiveDays and neither GitHub's
// last_activity_at nor BigQuery's user_metrics shows activity in the last
// InactiveDays. Both sources must agree: either one showing activity keeps
// the seat, so a gap in one source cannot remove an active user.
package seatcleanup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

const (
	InactiveDays = 30
	// BigQuery's newest day may lag a few days; older than this means the metrics job is broken.
	MaxStaleDays = 3
	// MaxSharePercent caps removals per run. Monthly churn after the manual
	// cleanups is a few percent; more than this points to a data fault.
	MaxSharePercent = 10
)

// Activity is BigQuery's view: newest day and last active day per lower-cased login (YYYY-MM-DD).
type Activity struct {
	LatestDay  string
	LastActive map[string]string
}

// Plan is what Select decided. Remove holds logins; the rest are counts.
type Plan struct {
	Total, Active, New, Team, Pending int
	Remove                            []string
}

// Select returns the seats to remove, or an error (and no plan) when the data
// is missing or stale or the removals exceed the cap.
func Select(now time.Time, seats []github.SeatListing, act Activity) (Plan, error) {
	latest, err := time.Parse(time.DateOnly, act.LatestDay)
	if err != nil {
		return Plan{}, fmt.Errorf("activity data missing: no newest day in user_metrics")
	}
	today := now.UTC().Truncate(24 * time.Hour)
	if latest.Before(today.AddDate(0, 0, -MaxStaleDays)) {
		return Plan{}, fmt.Errorf("activity data stale: newest day %s is more than %d days old", act.LatestDay, MaxStaleDays)
	}
	cutoff := now.AddDate(0, 0, -InactiveDays)
	cutoffDay := cutoff.UTC().Format(time.DateOnly)

	p := Plan{Total: len(seats)}
	for _, s := range seats {
		login := strings.ToLower(s.Assignee.Login)
		switch {
		case s.PendingCancellationDate != nil:
			p.Pending++
		case !s.CreatedAt.Before(cutoff):
			p.New++
		case s.LastActivityAt != nil && !s.LastActivityAt.Before(cutoff),
			act.LastActive[login] >= cutoffDay: // empty string sorts before any date
			p.Active++
		case s.AssigningTeam != nil:
			p.Team++
		case login == "":
			return Plan{}, errors.New("seat without assignee login")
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
			slog.Debug("Seat cleanup: removal failed", "login", login)
			return i, fmt.Errorf("remove seat %d of %d: %w", i+1, len(logins), err)
		}
		slog.Debug("Seat cleanup: removed seat", "login", login)
	}
	return len(logins), nil
}
