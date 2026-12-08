// Package api is fleet-control's HTTP layer: the /apis resources, the /admin
// write API, the /internal snapshot API and the database behind them (#2894).
package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync/atomic"

	"github.com/navikt/copilot/fleet-control/internal/metrics"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/auth"
	"github.com/navikt/copilot/fleet-control/internal/model"
)

// Config is what main reads from the environment and hands to New.
type Config struct {
	Authz         *auth.Authz
	Teams         auth.TeamDirectory
	AdminClientID string
	// Cluster is NAIS_CLUSTER_NAME.
	Cluster string
	// OperatorTeam is the platform team: it alone approves MCP servers, may
	// revoke them in every namespace and sets the global job kill switch.
	// Empty: none of these.
	OperatorTeam string
	// OperatorGroupID is FLEET_CONTROL_OPERATOR_GROUP_ID, the Entra group
	// whose direct members may engage and release the kill switch. Empty:
	// the /apis kill switch routes are not mounted.
	OperatorGroupID string
	SlackWebhookURL string
	// ProdCallerRoutes is FLEET_PROD_CALLER_ROUTES. Empty or unknown: the
	// prod my-copilot client may call whoami only.
	ProdCallerRoutes string
	// ProdCallerSubs is FLEET_PROD_CALLER_SUBS, see parseProdSubs. Empty: nobody.
	ProdCallerSubs string
	// GitHubOrgID is FLEET_GITHUB_ORG_ID, the navikt organisation's numeric
	// id. Zero: no repository binding can be created.
	GitHubOrgID int64
	// FleetCI verifies the GitHub token fleet-ci forwards. Nil: POST applysets is not mounted.
	FleetCI *auth.GitHubVerifier
}

// API is the wired HTTP layer. The database arrives later, through Connect.
type API struct {
	srv        *server
	handler    http.Handler
	ra         *runtimeAuth
	sweepEvery time.Duration
	nodstopp   bool
}

// New builds the handler. Until Connect succeeds, snapshot and write routes answer 503.
func New(cfg Config) (*API, error) {
	srv := newServer()
	lookup := os.Getenv("FLEET_LEASE_LOOKUP")
	if lookup != "" && lookup != "on" {
		return nil, errors.New("FLEET_LEASE_LOOKUP must be empty or on")
	}
	srv.leaseLookup = lookup == "on"
	srv.cluster = cfg.Cluster
	srv.devPublish = auth.DevCluster(cfg.Cluster)
	srv.prodCaller = prodCallerRoutes(cfg.ProdCallerRoutes)
	subs, err := parseProdSubs(cfg.ProdCallerSubs)
	if err != nil {
		return nil, err
	}
	srv.prodSubs = subs
	if cfg.OperatorTeam == "" {
		slog.Warn("FLEET_CONTROL_OPERATOR_TEAM empty: nobody can approve MCP servers")
	}
	srv.notifier = newSlackNotifier(cfg.SlackWebhookURL)
	if _, ok := cfg.Teams.(auth.UnboundTeams); ok {
		srv.teamsUnbound = true
		slog.Warn("no Console service account bound: team lookups answer 503")
	}
	srv.operatorTeam = cfg.OperatorTeam
	srv.ci = cfg.FleetCI
	if srv.githubOrgID = cfg.GitHubOrgID; srv.githubOrgID == 0 {
		slog.Warn("FLEET_GITHUB_ORG_ID empty: repository bindings cannot be created")
	}
	if cfg.OperatorGroupID != "" && !uuidRegex.MatchString(cfg.OperatorGroupID) {
		return nil, errors.New("FLEET_CONTROL_OPERATOR_GROUP_ID must be a lowercase UUID")
	}
	if cfg.OperatorGroupID == "" || cfg.OperatorTeam == "" {
		slog.Warn("FLEET_CONTROL_OPERATOR_GROUP_ID or FLEET_CONTROL_OPERATOR_TEAM empty: no kill switch for the operator group")
	} else {
		srv.operatorGroup = cfg.OperatorGroupID
	}
	ra, err := runtimeAuthFromEnv(cfg.Authz)
	if err != nil {
		return nil, err
	}
	sweepEvery, err := sweepIntervalFromEnv()
	if err != nil {
		return nil, err
	}
	nodstopp, err := nodstoppFromEnv()
	if err != nil {
		return nil, err
	}
	if nodstopp && ra == nil {
		return nil, errors.New("FLEET_NODSTOPP=on needs FLEET_RUNTIME_CLIENT_IDS")
	}
	return &API{srv: srv, handler: srv.routes(cfg.Authz, cfg.AdminClientID, cfg.Teams, ra), ra: ra, sweepEvery: sweepEvery, nodstopp: nodstopp}, nil
}

// Handler is the root handler for the HTTP server.
func (a *API) Handler() http.Handler { return a.handler }

// Connect retries the database until ctx ends, then serves from it and starts
// the job sweep when the runtime API is enabled.
func (a *API) Connect(ctx context.Context) {
	db, err := connect(ctx, a.srv.cluster)
	if err != nil {
		slog.Error("database setup failed; snapshots stay unavailable", "error", err)
		return
	}
	if a.ra != nil {
		db.maxRuntime = a.ra.maxRuntime
		// Bindings from the env list, and the binding requirement, ship in the same rollout (#3603).
		// On failure the workers get 403 until the next start: fail closed, but loud.
		if err := db.SeedRuntimeBindings(ctx, a.ra.allow); err != nil {
			slog.Error("seeding runtime bindings from FLEET_RUNTIME_CLIENT_IDS failed; workers without a binding get 403", "error", err)
		}
	}
	a.srv.store.Store(&storeBox{db})
	go legacyProfileLoop(ctx, db, a.srv.cluster, 5*time.Minute)
	if a.ra != nil {
		go sweepLoop(ctx, db, a.sweepEvery)
	}
	if a.nodstopp {
		go nodstoppDetector(db, a.ra.allow, a.sweepEvery).loop(ctx, a.sweepEvery)
	}
}

// NewHTTPServer wraps h in the server settings below.
func NewHTTPServer(port string, h http.Handler) *http.Server { return newHTTPServer(port, h) }

// newHTTPServer bounds header and body reads, so a caller cannot hold a
// connection open by stalling an upload. ReadTimeout covers reading the
// request only; there is no WriteTimeout, which would cut the claim
// long-poll (claimWait).
func newHTTPServer(port string, h http.Handler) *http.Server {
	return &http.Server{Addr: ":" + port, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second}
}

// connect migrates and seeds as the owner role, then opens the runtime pool
// (Nais READWRITE_ role when present). It retries until ctx ends.
func connect(ctx context.Context, cluster string) (*DB, error) {
	for delay := time.Second; ; delay = min(delay*2, 30*time.Second) {
		db, err := setupDB(ctx, cluster)
		if err == nil {
			return db, nil
		}
		slog.Error("database unavailable; retrying", "retry_in", delay.String(), "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

func setupDB(ctx context.Context, cluster string) (*DB, error) {
	owner, err := OpenDB(ctx, os.Getenv("DB_URL"))
	if err != nil {
		return nil, err
	}
	defer owner.Close()
	if err := owner.Migrate(ctx); err != nil {
		return nil, err
	}
	if err := seedFromEnv(ctx, owner, cluster); err != nil {
		return nil, err
	}
	// Every start: fills spec and spec_hash on published versions written
	// before 005 or by an older pod.
	if n, err := owner.BackfillSpecs(ctx); err != nil {
		return nil, fmt.Errorf("backfill specs: %w", err)
	} else if n > 0 {
		slog.Info("backfilled v1alpha1 specs", "versions", n)
	}
	entraIssuer = strings.TrimSpace(os.Getenv("AZURE_OPENID_CONFIG_ISSUER"))
	if entraIssuer == "" {
		slog.Warn("AZURE_OPENID_CONFIG_ISSUER is not set; agent profiles and delegated jobs are refused")
	}
	if n, err := owner.BackfillIdentity(ctx, entraIssuer); err != nil {
		return nil, fmt.Errorf("backfill identity: %w", err)
	} else if n > 0 {
		slog.Info("backfilled issuer and subject", "rows", n)
	}
	if err := seedAgentsFromEnv(ctx, owner); err != nil {
		return nil, err
	}
	// Names published before #2853 stay; the platform team sees them here.
	if names, err := owner.ForeignRegistryNames(ctx, strings.TrimSpace(os.Getenv("FLEET_CONTROL_OPERATOR_TEAM"))); err != nil {
		slog.Warn("list registry names outside their team's prefix", "error", err)
	} else if len(names) > 0 {
		slog.Warn("published registry names outside their team's prefix", "servers", names)
	}
	// Off by default until the export target in #2762 is decided. Runs on
	// each start, with the owner role.
	if os.Getenv("FLEET_AUDIT_RETENTION_DELETE") == "true" {
		if n, err := owner.PruneAudit(ctx); err != nil {
			slog.Warn("prune audit_events", "error", err)
		} else {
			slog.Info("pruned audit_events older than 90 days", "rows", n)
		}
	}
	// A failure here is logged, not fatal: CheckAuditLocked still refuses
	// startup if the runtime role kept its change rights.
	if err := owner.RevokeAuditChange(ctx); err != nil {
		slog.Warn("revoke audit_events rights", "error", err)
	}
	markBreakGlass(owner.EnsureBreakGlass(ctx))
	if os.Getenv("READWRITE_PGHOST") == "" {
		if err := ownerFallbackAllowed(os.Getenv("NAIS_CLUSTER_NAME")); err != nil {
			return nil, err
		}
		return OpenDB(ctx, os.Getenv("DB_URL"))
	}
	db, openErr := OpenDB(ctx, pgEnvDSN("READWRITE_"))
	if openErr != nil {
		return nil, openErr
	}
	if lockErr := db.CheckAuditLocked(ctx); lockErr != nil {
		db.Close()
		return nil, lockErr
	}
	return db, nil
}

// ownerFallbackAllowed refuses the owner role as runtime pool in Nais: there
// it would skip CheckAuditLocked and run with change rights on audit_events (#2854).
func ownerFallbackAllowed(cluster string) error {
	if cluster != "" {
		return errors.New("READWRITE_PGHOST is not set; in Nais fleet-control refuses to run as the owner role")
	}
	return nil
}

// seedFromEnv imports routes only into an empty database.
func seedFromEnv(ctx context.Context, db *DB, cluster string) error {
	routesPath := os.Getenv("SEED_ROUTES_FILE")
	if routesPath == "" {
		return nil
	}
	populated, err := db.HasServers(ctx)
	if err != nil {
		return err
	}
	if populated {
		return nil
	}
	routes, err := os.ReadFile(routesPath) //nolint:gosec // operator-set path baked into the image
	if err != nil {
		return err
	}
	servers, err := seedServers(cluster, routes)
	if err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	seeded, err := db.Seed(ctx, servers, routesPath)
	if err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	slog.Info("seed", "imported", seeded, "servers", len(servers))
	return nil
}

// storeBox lets atomic.Pointer hold an interface.
type storeBox struct{ snapshotStore }

type snapshotStore interface {
	Ping(ctx context.Context) error
	Servers(ctx context.Context) ([]model.Server, error)
	LatestSnapshot(ctx context.Context, kind string) (*model.Snapshot, error)
	// Publish reads servers and the latest snapshot of kind, builds the next
	// one and stores it, all in one transaction serialised per kind.
	Publish(ctx context.Context, kind string, build func(string, []model.Server, *model.Snapshot) (*model.Snapshot, error)) (*model.Snapshot, error)
}

type server struct {
	// prodCaller is what the prod my-copilot client may call here, by mux
	// pattern (FLEET_PROD_CALLER_ROUTES, default whoami only).
	prodCaller map[string][]string
	// prodSubs limits which persons the prod client may act for; zero is nobody.
	prodSubs prodSubs
	// teamsUnbound: no Console service account yet; /ready says so but stays 200.
	teamsUnbound bool
	// cluster is NAIS_CLUSTER_NAME; route targets must be in it, since the
	// gateway resolves service DNS in its own cluster.
	cluster string
	// devPublish: escalating submissions publish at once (dev-* only). Zero
	// value keeps the approval step, so tests opt in.
	devPublish bool
	// operatorTeam is the platform team; see Config.OperatorTeam.
	operatorTeam string
	// githubOrgID is Config.GitHubOrgID.
	githubOrgID int64
	// operatorGroup is Config.OperatorGroupID, set only with operatorTeam.
	operatorGroup string
	leaseLookup   bool
	// ci is Config.FleetCI.
	ci *auth.GitHubVerifier
	store         atomic.Pointer[storeBox]
	// lastGood holds the last served snapshot per kind, so a database outage
	// keeps serving it; after a restart there is none and the answer is 503.
	lastGood map[string]*atomic.Pointer[model.Snapshot]
	// resolveClientID finds an agent app's Entra client id from its cluster,
	// namespace and app (auth.ResolveAppClientID); tests swap it.
	resolveClientID func(cluster, namespace, app string) (string, error)
	// notifier posts MCPServer changes to Slack; nil sends nothing.
	notifier *slackNotifier
	// publishTimeout overrides the default 5s snapshot Publish timeout in tests.
	publishTimeout time.Duration
}

func newServer() *server {
	return &server{lastGood: map[string]*atomic.Pointer[model.Snapshot]{"routes": {}, "registry": {}}, prodCaller: prodCallerRoutes(""), resolveClientID: auth.ResolveAppClientID}
}

// breakGlassFailed is set when the break-glass role could not be set up; /ready says so.
var breakGlassFailed atomic.Bool

// markBreakGlass records the outcome of EnsureBreakGlass. A failure keeps the
// app up (the button still works) but is never silent: an ERROR log line, the
// gauge at 0 and a line in /ready.
func markBreakGlass(err error) {
	breakGlassFailed.Store(err != nil)
	if err != nil {
		metrics.BreakGlassReady.Set(0)
		slog.Error("break-glass role not ready: the kill switch works from /fleet only", "error", err)
		return
	}
	metrics.BreakGlassReady.Set(1)
}
