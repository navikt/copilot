package seatcleanup

import (
	"strconv"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

type Counts struct {
	Active, Stale, NeverUsed, Unknown int
}

// HasReportCoverage requires recent activity and tolerates small gaps in the reporting window.
func HasReportCoverage(now time.Time, activity bqstore.SeatActivity) bool {
	const minDays = bqstore.SeatActivityWindowDays - 3
	today := now.UTC().Truncate(24 * time.Hour)
	latest, err := latestActivityDay(today, activity.Days)
	if err != nil || latest.After(today) {
		return false
	}
	cutoff := today.AddDate(0, 0, -bqstore.SeatActivityWindowDays).Format(time.DateOnly)
	days := make(map[string]struct{}, len(activity.Days))
	for _, day := range activity.Days {
		if day >= cutoff {
			days[day] = struct{}{}
		}
	}
	return len(days) >= minDays
}

// Classify counts each seat in the reporting window, including seats assigned by teams.
func Classify(now time.Time, seats []github.SeatListing, activity bqstore.SeatActivity) Counts {
	cutoff := now.UTC().AddDate(0, 0, -bqstore.SeatActivityWindowDays)
	cutoffDay := cutoff.Format(time.DateOnly)
	var counts Counts
	for _, seat := range seats {
		switch {
		case seat.Assignee.ID <= 0, seat.PendingCancellationDate != nil, !seat.CreatedAt.Before(cutoff):
			counts.Unknown++
		case activeSince(seat, activity, cutoff, cutoffDay):
			counts.Active++
		case seat.LastActivityAt != nil:
			counts.Stale++
		default:
			counts.NeverUsed++
		}
	}
	return counts
}

func activeSince(seat github.SeatListing, activity bqstore.SeatActivity, cutoff time.Time, cutoffDay string) bool {
	return (seat.LastActivityAt != nil && !seat.LastActivityAt.Before(cutoff)) ||
		activity.LastActive[strconv.FormatInt(seat.Assignee.ID, 10)] >= cutoffDay
}
