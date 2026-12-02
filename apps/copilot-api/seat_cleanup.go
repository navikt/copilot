package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/config"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
	"github.com/navikt/copilot/apps/copilot-api/internal/seatcleanup"
)

// runSeatCleanup is the --seat-cleanup NaisJob. It removes seats only when
// SEAT_CLEANUP_REMOVE is exactly "true"; anything else is a dry run.
func runSeatCleanup(cfg *config.Config) int {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	remove := os.Getenv("SEAT_CLEANUP_REMOVE") == "true"

	gh, err := github.New(cfg.GitHubOrg, cfg.GitHubAppID, cfg.GitHubAppPrivateKey, cfg.GitHubInstallationID)
	if err != nil {
		slog.Error("Seat cleanup aborted: GitHub client", "error", err)
		return 1
	}
	if cfg.GCPProjectID == "" {
		slog.Error("Seat cleanup aborted: GCP_TEAM_PROJECT_ID not set")
		return 1
	}
	bq, err := bqstore.NewBigQueryClient(bqstore.Config{GCPProjectID: cfg.GCPProjectID, CopilotMetricsDataset: cfg.CopilotMetricsDataset})
	if err != nil {
		slog.Error("Seat cleanup aborted: BigQuery client", "error", err)
		return 1
	}
	defer func() { _ = bq.Close() }()

	seats, err := gh.ListCopilotSeats(ctx)
	if err != nil {
		slog.Error("Seat cleanup aborted: list seats", "error", err)
		return 1
	}
	latest, last, err := bq.GetSeatActivity(ctx)
	if err != nil {
		slog.Error("Seat cleanup aborted: read activity", "error", err)
		return 1
	}
	return seatCleanup(ctx, time.Now(), seats, seatcleanup.Activity{LatestDay: latest, LastActive: last}, remove,
		func(ctx context.Context, login string) error {
			res, err := gh.UnassignUserFromCopilot(ctx, login)
			if err == nil && res.SeatsCancelled != 1 {
				err = errors.New("GitHub cancelled no seat")
			}
			return err
		})
}

func seatCleanup(ctx context.Context, now time.Time, seats []github.SeatListing, act seatcleanup.Activity, remove bool,
	unassign func(context.Context, string) error) int {
	plan, err := seatcleanup.Select(now, seats, act)
	if err != nil {
		slog.Error("Seat cleanup aborted, no seats removed", "error", err)
		return 1
	}
	slog.Info("Seat cleanup plan", "dry_run", !remove, "seats", plan.Total, "unused", len(plan.Remove),
		"active", plan.Active, "new", plan.New, "team_assigned_skipped", plan.Team, "pending_cancellation", plan.Pending,
		"activity_latest_day", act.LatestDay)
	for _, login := range plan.Remove {
		slog.Debug("Seat cleanup: unused seat", "login", login)
	}
	if !remove {
		return 0
	}
	n, err := seatcleanup.Remove(ctx, plan.Remove, unassign)
	if err != nil {
		slog.Error("Seat cleanup stopped on error", "removed", n, "planned", len(plan.Remove), "error", err)
		return 1
	}
	slog.Info("Seat cleanup done", "removed", n)
	return 0
}
