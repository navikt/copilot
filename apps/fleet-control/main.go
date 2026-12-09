// Command fleet-control is the single source of truth for the MCP registry
// and fleet-gateway routes (#2334). It serves a read-only internal API and a write API for teams.
package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/api"
	"github.com/navikt/copilot/fleet-control/internal/auth"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("fleet-control stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	authz, err := auth.NewAuthzFromEnv()
	if err != nil {
		return err
	}
	cluster := os.Getenv("NAIS_CLUSTER_NAME")
	teams, err := auth.TeamsFromEnv(cluster)
	if err != nil {
		return err
	}
	myCopilotID, err := auth.ClientIDFromEnv("MY_COPILOT_CLIENT_ID", "my-copilot")
	if err != nil {
		return err
	}
	// The whole admin set, the primary included, must differ from the M2M callers.
	admins, err := auth.ExtraAdminClientIDsFromEnv(cluster)
	if err != nil {
		return err
	}
	if myCopilotID != "" {
		admins = append(admins, myCopilotID)
	}
	if err = authz.WithAdmins(admins...); err != nil {
		return err
	}
	runtimeGW, err := auth.ClientIDFromEnv("FLEET_GATEWAY_RUNTIME_CLIENT_ID", "fleet-gateway-runtime")
	if err != nil {
		return err
	}
	if err = authz.WithRuntimeGateway(runtimeGW, cluster); err != nil {
		return err
	}
	orgID, err := githubOrgID(os.Getenv("FLEET_GITHUB_ORG_ID"))
	if err != nil {
		return err
	}
	fleetCI, err := fleetCIFromEnv(authz, orgID)
	if err != nil {
		return err
	}
	smokeID, err := auth.SmokeClientIDFromEnv()
	if err != nil {
		return err
	}
	a, err := api.New(api.Config{
		Authz:         authz,
		Teams:         teams,
		AdminClientID: myCopilotID,
		Cluster:       cluster,
		// FLEET_CONTROL_OPERATOR_TEAM is the platform team: it approves MCP servers,
		// may revoke them anywhere and sets the global kill switch. Unset: nobody can.
		OperatorTeam:     strings.TrimSpace(os.Getenv("FLEET_CONTROL_OPERATOR_TEAM")),
		OperatorGroupID:  strings.TrimSpace(os.Getenv("FLEET_CONTROL_OPERATOR_GROUP_ID")),
		ProdCallerRoutes: os.Getenv("FLEET_PROD_CALLER_ROUTES"),
		ProdCallerSubs:   os.Getenv("FLEET_PROD_CALLER_SUBS"),
		GitHubOrgID:      orgID,
		FleetCI:          fleetCI,
		SmokeClientID:    smokeID,
		SlackWebhookURL:  cmp.Or(os.Getenv("FLEET_SLACK_WEBHOOK_URL"), os.Getenv("apiUrl")),
	})
	if err != nil {
		return err
	}
	httpSrv := api.NewHTTPServer(port, a.Handler())

	go a.Connect(ctx)

	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.ListenAndServe() }()
	slog.Info("fleet-control listening", "port", port)
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// fleetCIFromEnv admits fleet-ci when its client id is known. Then the GitHub audience, the platform workflow
// and the org id are required, or startup fails. Without the client id, POST applysets is not mounted.
func fleetCIFromEnv(authz *auth.Authz, orgID int64) (*auth.GitHubVerifier, error) {
	id, err := auth.ClientIDFromEnv("FLEET_CI_CLIENT_ID", "fleet-ci")
	if err != nil || id == "" {
		return nil, err
	}
	v, err := auth.NewGitHubVerifier(auth.GitHubJWKSURL, strings.TrimSpace(os.Getenv("FLEET_CI_GITHUB_AUDIENCE")),
		strings.TrimSpace(os.Getenv("FLEET_CI_WORKFLOW_REF")), strings.TrimSpace(os.Getenv("FLEET_CI_WORKFLOW_SHAS")), orgID)
	if err != nil {
		return nil, err
	}
	return v, authz.WithFleetCI(id)
}

// githubOrgID parses FLEET_GITHUB_ORG_ID; empty is 0 (bindings refused).
func githubOrgID(v string) (int64, error) {
	if v = strings.TrimSpace(v); v == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("FLEET_GITHUB_ORG_ID must be a positive integer")
	}
	return id, nil
}
