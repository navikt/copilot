// Package api is fleet-control's HTTP layer: the /apis resources, the /admin
// write API, the /internal snapshot API and the database behind them (#2894).
package api

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync/atomic"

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
	// revoke them in every namespace and sets the global kill switch.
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
	// SmokeClientID is fleet-smoke's client id (auth.SmokeClientIDFromEnv). Empty: no smoke caller.
	SmokeClientID string
}

// API is the wired HTTP layer. The database arrives later, through Connect.
type API struct {
	srv        *server
	handler    http.Handler
	ra         *runtimeAuth
	sweepEvery time.Duration
	nodstopp   bool
	// idemEvery is the idempotency sweep interval; zero means a minute.
	idemEvery time.Duration
	// retentionEvery is the agentøkt retention sweep interval.
	retentionEvery time.Duration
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
	srv.prodCaller = prodCallerRoutes(cfg.ProdCallerRoutes)
	subs, err := parseProdSubs(cfg.ProdCallerSubs)
	if err != nil {
		return nil, err
	}
	srv.prodSubs = subs
	if cfg.SmokeClientID != "" && (cfg.Cluster != "dev-gcp" || cfg.Authz.KnownClient(cfg.SmokeClientID) || cfg.SmokeClientID == cfg.AdminClientID) {
		return nil, errors.New("the smoke client must be in dev-gcp and differ from every other caller and admin client")
	}
	srv.smokeClientID = cfg.SmokeClientID
	// Operator approvals are shown with this team; without it an Actor would have nothing to show (#3717).
	if cfg.OperatorTeam == "" {
		return nil, errors.New("FLEET_CONTROL_OPERATOR_TEAM is required")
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
	if ra != nil && cfg.SmokeClientID != "" {
		if _, ok := ra.allow[cfg.SmokeClientID]; ok {
			return nil, errors.New("the smoke client must differ from every FLEET_RUNTIME_CLIENT_IDS entry")
		}
	}
	sweepEvery, err := sweepIntervalFromEnv()
	if err != nil {
		return nil, err
	}
	retentionEvery, err := retentionIntervalFromEnv()
	if err != nil {
		return nil, err
	}
	if srv.orderer, err = ordererTokensFromEnv(); err != nil {
		return nil, err
	}
	if srv.orderer != nil && ra == nil {
		return nil, errors.New("FLEET_ORDERER_TOKEN_KMS_KEY needs FLEET_RUNTIME_CLIENT_IDS, whose sweep deletes the tokens")
	}
	nodstopp, err := nodstoppFromEnv()
	if err != nil {
		return nil, err
	}
	if nodstopp && ra == nil {
		return nil, errors.New("FLEET_NODSTOPP=on needs FLEET_RUNTIME_CLIENT_IDS")
	}
	return &API{srv: srv, handler: srv.routes(cfg.Authz, cfg.AdminClientID, cfg.Teams, ra), ra: ra, sweepEvery: sweepEvery, retentionEvery: retentionEvery, nodstopp: nodstopp}, nil
}

// Handler is the root handler for the HTTP server.
func (a *API) Handler() http.Handler { return a.handler }

// Connect retries the database until ctx ends, then serves from it and starts
// the lease sweep when the runtime API is enabled.
func (a *API) Connect(ctx context.Context) {
	db, err := connect(ctx)
	if err != nil {
		slog.Error("database setup failed; snapshots stay unavailable", "error", err)
		return
	}
	a.serve(ctx, db)
}

// serve starts serving from db and starts the background loops.
func (a *API) serve(ctx context.Context, db *DB) {
	if a.ra != nil {
		db.maxRuntime = a.ra.maxRuntime
		// Bindings from the env list, and the binding requirement, ship in the same rollout (#3603).
		// On failure the workers get 403 until the next start: fail closed, but loud.
		if err := db.SeedRuntimeBindings(ctx, a.ra.allow); err != nil {
			slog.Error("seeding runtime bindings from FLEET_RUNTIME_CLIENT_IDS failed; workers without a binding get 403", "error", err)
		}
	}
	db.Cluster = a.srv.cluster
	a.srv.store.Store(&storeBox{db})
	go legacyProfileLoop(ctx, db, a.srv.cluster, 5*time.Minute)
	go idempotencySweepLoop(ctx, db, cmp.Or(a.idemEvery, time.Minute))
	go retentionLoop(ctx, db, cmp.Or(a.retentionEvery, time.Hour))
	if a.srv.notifier != nil {
		go noticeLoop(ctx, db, a.srv.notifier, 30*time.Second)
	}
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
func connect(ctx context.Context) (*DB, error) {
	for delay := time.Second; ; delay = min(delay*2, 30*time.Second) {
		db, err := setupDB(ctx)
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

func setupDB(ctx context.Context) (*DB, error) {
	owner, err := OpenDB(ctx, os.Getenv("DB_URL"))
	if err != nil {
		return nil, err
	}
	defer owner.Close()
	if err := owner.Migrate(ctx); err != nil {
		return nil, err
	}
	entraIssuer = strings.TrimSpace(os.Getenv("AZURE_OPENID_CONFIG_ISSUER"))
	if entraIssuer == "" {
		slog.Warn("AZURE_OPENID_CONFIG_ISSUER is not set; agent profiles and delegated agentøkter are refused")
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
	// Remote URLs published by more than one server before design v2 B stay; the platform team sees them here.
	if dups, err := owner.DuplicateRemotes(ctx); err != nil {
		slog.Warn("list remote URLs published by more than one server", "error", err)
	} else if len(dups) > 0 {
		slog.Warn("remote URLs published by more than one server", "remotes", dups)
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
	// profileQueue is the operator group's AgentProfile queue; nil without the operator group.
	profileQueue http.HandlerFunc
	// prodCaller is what the prod my-copilot client may call here, by mux
	// pattern (FLEET_PROD_CALLER_ROUTES, default whoami only).
	prodCaller map[string][]string
	// prodSubs limits which persons the prod client may act for; zero is nobody.
	prodSubs prodSubs
	// smokeClientID is Config.SmokeClientID; empty admits no smoke.
	smokeClientID string
	// teamsUnbound: no Console service account yet; /ready says so but stays 200.
	teamsUnbound bool
	// cluster is NAIS_CLUSTER_NAME; route targets must be in it, since the
	// gateway resolves service DNS in its own cluster.
	cluster string
	// operatorTeam is the platform team; see Config.OperatorTeam.
	operatorTeam string
	// githubOrgID is Config.GitHubOrgID.
	githubOrgID int64
	// operatorGroup is Config.OperatorGroupID, set only with operatorTeam.
	operatorGroup string
	leaseLookup   bool
	// ci is Config.FleetCI.
	ci *auth.GitHubVerifier
	// orderer stores the person's token for MCP per kjøring (#3744); nil is off.
	orderer *ordererTokens
	store   atomic.Pointer[storeBox]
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
