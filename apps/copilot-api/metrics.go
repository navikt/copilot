package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/service"
	"github.com/navikt/copilot/apps/copilot-api/internal/budget"
	"github.com/navikt/copilot/apps/copilot-api/internal/config"
	"github.com/navikt/copilot/apps/copilot-api/internal/feedback"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

// MetricsCollector manages Prometheus metrics
type MetricsCollector struct {
	mu                      sync.RWMutex
	lastCollectionTimestamp int64
	githubSeatsTotal        int64
	githubSeatsActive       int64
	githubSeatsInactive     int64
	githubSeatsAdded        int64
	githubSeatsPending      int64
	githubSeatsCancelling   int64
}

var metricsCollector = &MetricsCollector{}

// metricsHandler returns Prometheus metrics
func metricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		metricsCollector.mu.RLock()
		defer metricsCollector.mu.RUnlock()

		// Return metrics in Prometheus text format
		metrics := fmt.Sprintf(`# HELP github_metrics_last_success_timestamp Unix timestamp of last successful GitHub metrics collection
# TYPE github_metrics_last_success_timestamp gauge
github_metrics_last_success_timestamp %d

# HELP copilot_seats_total Total number of Copilot seats
# TYPE copilot_seats_total gauge
copilot_seats_total %d

# HELP copilot_seats_active_this_cycle Number of active Copilot seats this cycle
# TYPE copilot_seats_active_this_cycle gauge
copilot_seats_active_this_cycle %d

# HELP copilot_seats_inactive_this_cycle Number of inactive Copilot seats this cycle
# TYPE copilot_seats_inactive_this_cycle gauge
copilot_seats_inactive_this_cycle %d

# HELP copilot_seats_added_this_cycle Number of Copilot seats added this cycle
# TYPE copilot_seats_added_this_cycle gauge
copilot_seats_added_this_cycle %d

# HELP copilot_seats_pending_invitation Number of Copilot seats pending invitation
# TYPE copilot_seats_pending_invitation gauge
copilot_seats_pending_invitation %d

# HELP copilot_seats_pending_cancellation Number of Copilot seats pending cancellation
# TYPE copilot_seats_pending_cancellation gauge
copilot_seats_pending_cancellation %d
`,
			metricsCollector.lastCollectionTimestamp,
			metricsCollector.githubSeatsTotal,
			metricsCollector.githubSeatsActive,
			metricsCollector.githubSeatsInactive,
			metricsCollector.githubSeatsAdded,
			metricsCollector.githubSeatsPending,
			metricsCollector.githubSeatsCancelling,
		)

		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(metrics + service.SAMLNameIDMetrics() + budget.BudgetReconcileMetrics() + budget.BudgetRetentionMetrics() + feedback.RetentionMetrics() + httpMetricsText()))
	})
}

// startMetricsCollector starts the background metrics collection
func startMetricsCollector(config *config.Config, client *github.Client) {
	// Collect immediately on startup (if configured)
	if client != nil {
		slog.Info("Running initial GitHub metrics collection")
		collectGitHubMetrics(client)
	}

	// Start background collection every 5 minutes
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()

		for range ticker.C {
			if client != nil {
				collectGitHubMetrics(client)
			}
		}
	}()

	slog.Info("GitHub metrics collector started", "interval", "5m")
}

// collectGitHubMetrics fetches GitHub billing data and updates metrics
func collectGitHubMetrics(client *github.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	billing, err := client.GetCopilotBilling(ctx)
	if err != nil {
		slog.Error("Failed to collect GitHub metrics", "error", err)
		return
	}

	metricsCollector.mu.Lock()
	defer metricsCollector.mu.Unlock()

	metricsCollector.githubSeatsTotal = int64(billing.SeatBreakdown.Total)
	metricsCollector.githubSeatsActive = int64(billing.SeatBreakdown.ActiveThisCycle)
	metricsCollector.githubSeatsInactive = int64(billing.SeatBreakdown.InactiveThisCycle)
	metricsCollector.githubSeatsAdded = int64(billing.SeatBreakdown.AddedThisCycle)
	metricsCollector.githubSeatsPending = int64(billing.SeatBreakdown.PendingInvitation)
	metricsCollector.githubSeatsCancelling = int64(billing.SeatBreakdown.PendingCancellation)
	metricsCollector.lastCollectionTimestamp = time.Now().Unix()

	slog.Info("GitHub metrics collected",
		"total", billing.SeatBreakdown.Total,
		"active", billing.SeatBreakdown.ActiveThisCycle,
		"inactive", billing.SeatBreakdown.InactiveThisCycle,
	)
}
