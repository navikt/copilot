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
