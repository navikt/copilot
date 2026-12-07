package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/config"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
	"github.com/navikt/copilot/apps/copilot-api/internal/seatcleanup"
)

// removalEnabled is true only for SEAT_CLEANUP_REMOVE exactly "true" in
// prod-gcp; everything else is a dry run, and why says which.
func removalEnabled(flag, cluster string) (ok bool, why string) {
	switch {
	case flag != "true":
		return false, "SEAT_CLEANUP_REMOVE is not \"true\""
	case cluster != "prod-gcp":
		return false, "removal only runs in prod-gcp"
	}
	return true, "SEAT_CLEANUP_REMOVE is \"true\" in prod-gcp"
}

// unassignResult accepts a removal only when GitHub cancelled exactly one seat.
func unassignResult(res *github.UnassignResult, err error) error {
	if err != nil {
		return err
	}
	if res == nil || res.SeatsCancelled != 1 {
		return fmt.Errorf("GitHub cancelled %v seats, want 1", res)
	}
	return nil
}

// runSeatCleanup is the --seat-cleanup NaisJob.
func runSeatCleanup(cfg *config.Config) int {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	remove, why := removalEnabled(os.Getenv("SEAT_CLEANUP_REMOVE"), os.Getenv("NAIS_CLUSTER_NAME"))
	slog.Info("Seat cleanup mode", "dry_run", !remove, "why", why)

	gh, err := github.New(cfg.GitHubOrg, cfg.GitHubAppID, cfg.GitHubAppPrivateKey, cfg.GitHubInstallationID)
	if err != nil {
		slog.Error("Seat cleanup aborted: GitHub client", "error", err, "secret", "copilot-seat-cleanup")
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
	act, err := bq.GetSeatActivity(ctx)
	if err != nil {
		slog.Error("Seat cleanup aborted: read activity", "error", err)
		return 1
	}
	return seatCleanup(ctx, time.Now(), seats, *act, remove,
		func(ctx context.Context, login string) error {
			return unassignResult(gh.UnassignUserFromCopilot(ctx, login))
		})
}

func seatCleanup(ctx context.Context, now time.Time, seats []github.SeatListing, act bqstore.SeatActivity, remove bool,
	unassign func(context.Context, string) error) int {
	plan, err := seatcleanup.Select(now, seats, act)
	if err != nil {
		slog.Error("Seat cleanup aborted, no seats removed", "error", err)
		return 1
	}
	slog.Info("Seat cleanup plan", "dry_run", !remove, "seats", plan.Total, "unused", len(plan.Remove),
		"active", plan.Active, "new", plan.New, "team_assigned_skipped", plan.Team, "pending_cancellation", plan.Pending,
		"activity_days", len(act.Days))
	if !remove {
		for _, login := range plan.Remove {
			slog.Debug("Seat cleanup: would remove", "login", login)
		}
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
