// Package main implements mcp-dolly, an MCP server over Dolly (Nav test data) in dev-gcp.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/navikt/copilot/apps/mcp-dolly/internal/dolly"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/navikt/copilot/lib/mcpkit"
)

const (
	defaultPort        = "8080"
	defaultMetricsPort = "9090"
	defaultDollyURL    = "https://dolly-fasade.ekstern.dev.nav.no"
	maxRequestBytes    = 1 << 20
	httpClientTimeout  = 10 * time.Second
	serverReadTimeout  = 10 * time.Second
	maxUpstreamCalls   = 6 // introspect + OBO exchange + 4 Dolly calls (stop_order)
	serverWriteTimeout = serverReadTimeout + maxUpstreamCalls*httpClientTimeout + 5*time.Second
	serverName         = "mcp-dolly"
	serverVersion      = "2.0.0"
)

type config struct {
	Port                  string
	MetricsPort           string
	LogLevel              slog.Level
	IntrospectionEndpoint string
	ExchangeEndpoint      string
	GatewayClientID       string
	DollyURL              string
	DollyScope            string
	EnableCreateOrder     bool
	// TwoStepOrder lets clients without form elicitation confirm through the model (dev only).
	TwoStepOrder bool
	// Store is memory (default) or postgres; DatabaseURL is used with postgres.
	Store       string
	DatabaseURL string
	HTTPClient  *http.Client
	Keys        serverKeys
}

func loadConfigFromEnv() (*config, error) {
	introspectionEndpoint := strings.TrimSpace(os.Getenv("NAIS_TOKEN_INTROSPECTION_ENDPOINT"))
	if introspectionEndpoint != "" {
		if err := validateHTTPURL(introspectionEndpoint); err != nil {
			return nil, fmt.Errorf("invalid NAIS_TOKEN_INTROSPECTION_ENDPOINT: %w", err)
		}
	}

	exchangeEndpoint := strings.TrimSpace(os.Getenv("NAIS_TOKEN_EXCHANGE_ENDPOINT"))
	if exchangeEndpoint != "" {
		if err := validateHTTPURL(exchangeEndpoint); err != nil {
			return nil, fmt.Errorf("invalid NAIS_TOKEN_EXCHANGE_ENDPOINT: %w", err)
		}
	}

	dollyURL := getEnv("DOLLY_URL", defaultDollyURL)
	if err := validateHTTPURL(dollyURL); err != nil {
		return nil, fmt.Errorf("invalid DOLLY_URL: %w", err)
	}

	gatewayClientID, err := extractGatewayClientID(os.Getenv("AZURE_APP_PRE_AUTHORIZED_APPS"), os.Getenv("NAIS_CLUSTER_NAME"))
	if err != nil {
		return nil, err
	}

	enableCreateOrder, err := getEnvBool("MCP_DOLLY_ENABLE_CREATE_ORDER")
	if err != nil {
		return nil, err
	}
	twoStepOrder, err := getEnvBool("MCP_DOLLY_CREATE_ORDER_TWO_STEP")
	if err != nil {
		return nil, err
	}

	keys, err := loadServerKeys()
	if err != nil {
		return nil, err
	}

	return &config{
		Keys:                  keys,
		Port:                  getEnv("PORT", defaultPort),
		MetricsPort:           getEnv("METRICS_PORT", defaultMetricsPort),
		LogLevel:              parseLogLevel(getEnv("LOG_LEVEL", "INFO")),
		IntrospectionEndpoint: introspectionEndpoint,
		ExchangeEndpoint:      exchangeEndpoint,
		GatewayClientID:       gatewayClientID,
		DollyURL:              strings.TrimRight(dollyURL, "/"),
		DollyScope:            strings.TrimSpace(os.Getenv("DOLLY_SCOPE")),
		EnableCreateOrder:     enableCreateOrder,
		TwoStepOrder:          twoStepOrder,
		Store:                 os.Getenv("MCP_DOLLY_STORE"),
		DatabaseURL:           cmp.Or(os.Getenv("MCP_DOLLY_DATABASE_URL"), os.Getenv("PGURL")), // PGURL: injected by Nais Postgres
		HTTPClient:            newDollyHTTPClient(),
	}, nil
}

// newDollyHTTPClient sends traceparent on every Dolly call (otelhttp).
func newDollyHTTPClient() *http.Client {
	return &http.Client{
		Timeout:   httpClientTimeout,
		Transport: hideQuery(http.DefaultTransport),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirects refused")
		},
	}
}

type server struct {
	cfg         *config
	dolly       *dolly.Client
	upstreamSem chan struct{}
	quota       *userQuota
	confirm     *orderConfirm
	store       orderStore
	now         func() time.Time
	metrics     *mcpkit.ToolMetrics
}

func toolNames() []string {
	var names []string
	for _, d := range toolDefinitions(true, true) {
		names = append(names, d["name"].(string))
	}
	return names
}

// callTool runs a tool, records its per-tool metrics (#2564) and writes the
// call's one audit line. The line carries no query string, ident or person data.
func (s *server) callTool(ctx context.Context, token, navIdent, name string, args json.RawMessage, el *elicitInput) (any, *mcpRPCError) {
	start := time.Now()
	ctx, callID := dolly.WithCallID(ctx)
	ctx, audit := withAudit(ctx)
	res, rpcErr := s.handleToolCall(ctx, token, navIdent, name, args, el)
	r, _ := res.(map[string]any)
	failed := rpcErr != nil || r["isError"] == true
	elapsed := time.Since(start)
	s.metrics.Observe(name, failed, elapsed)
	tool, level, outcome := "unknown", slog.LevelInfo, "ok"
	if slices.Contains(toolNames(), name) {
		tool = name
	}
	if failed {
		level, outcome = slog.LevelWarn, "error"
	}
	attrs := append([]any{"tool", tool, "outcome", outcome, "duration_ms", elapsed.Milliseconds(), "trace_id", traceID(ctx), "call_id", callID}, audit.attrs...)
	slog.Log(ctx, level, auditMsg, attrs...)
	return res, rpcErr
}

func newServer(cfg *config) *server {
	s := &server{
		cfg:         cfg,
		dolly:       dolly.NewClient(cfg.DollyURL, cfg.HTTPClient),
		upstreamSem: make(chan struct{}, dolly.MaxConcurrentUpstream),
		quota:       newUserQuota(cfg.Keys.userHash),
		confirm:     newOrderConfirm(cfg.Keys.confirm),
		now:         time.Now,
		metrics:     mcpkit.NewToolMetrics(toolNames()),
	}
	s.store = memStore{confirm: s.confirm, quota: s.quota}
	return s
}

// setStore installs the order store. Postgres gives cross-pod single use, so
// the per-process boot ID is dropped there and a token works on any pod.
// Replay window: cleanup deletes a used token once its expiry passes on the
// cleaning pod's clock, while a pod whose clock lags still accepts the token.
// A second use is therefore only possible within the TTL plus clock skew.
func (s *server) setStore(st orderStore) {
	s.store = st
	if st.sharedSingleUse() {
		s.confirm.bootID = ""
	}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", healthHandler)
	mux.HandleFunc("GET /ready", s.readyHandler)
	mux.HandleFunc("/", s.mcpHandler)
	return traceHTTP(mux)
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "healthy"})
}

func (s *server) readyHandler(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.IntrospectionEndpoint == "" || s.cfg.ExchangeEndpoint == "" || s.cfg.GatewayClientID == "" || s.cfg.DollyScope == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *server) mcpHandler(w http.ResponseWriter, r *http.Request) {
	token, ok := extractBearerToken(r.Header.Get("Authorization"))
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="mcp-dolly"`)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized", "message": "missing or malformed bearer token"})
		return
	}

	navIdent, err := s.validateToken(r.Context(), token)
	if err != nil {
		switch {
		case errors.Is(err, errUnauthorized):
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_token", "message": err.Error()})
		case errors.Is(err, errForbidden):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": err.Error()})
		case errors.Is(err, errNotConfigured):
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable", "message": "authentication is not configured"})
		default:
			slog.Warn("texas introspection failed", "method", sanitizeLogValue(r.Method), "path", sanitizeLogValue(r.URL.Path), "error", sanitizeLogValue(err.Error()))
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "introspection_failed", "message": "failed to validate token"})
		}
		return
	}

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "payload_too_large"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}

	trimmed := bytes.TrimSpace(body)
	var rpc struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
	}
	if len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(trimmed, &rpc) != nil {
		writeMCPError(w, http.StatusBadRequest, nil, &mcpRPCError{Code: mcpCodeParseError, Message: "Parse error"})
		return
	}

	rawID := bytes.TrimSpace(rpc.ID)
	isNullID := bytes.Equal(rawID, []byte("null"))
	var rpcID any
	if len(rawID) > 0 && !isNullID {
		rpcID = json.RawMessage(rawID)
	}
	isNotification := strings.HasPrefix(rpc.Method, "notifications/")
	if rpc.Method == "" || isNullID || (!isNotification && len(rawID) == 0) {
		writeMCPError(w, http.StatusBadRequest, rpcID, &mcpRPCError{Code: -32600, Message: "Invalid Request"})
		return
	}

	var env mcpEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		writeMCPError(w, http.StatusBadRequest, rpcID, &mcpRPCError{Code: mcpCodeInvalidParams, Message: "Invalid params"})
		return
	}

	now := s.now()
	if !isLegacyMCPRequest(r, env) {
		s.serveModern(w, r, env, rawID, token, navIdent, now)
		return
	}
	if !mcpLegacyAllowed(now) {
		writeMCPError(w, http.StatusBadRequest, rpcID, mcpUnsupportedVersion(r.Header.Get("MCP-Protocol-Version"), now))
		return
	}

	if isNotification && len(rawID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	var result any
	switch rpc.Method {
	case "initialize":
		result = map[string]any{
			"protocolVersion": mcpNegotiateLegacyVersion(env.Params.ProtocolVersion),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]string{"name": serverName, "version": serverVersion},
		}
	case "ping":
		// Initialize-era revisions require an empty result; serveModern still rejects ping.
		result = map[string]any{}
	case "tools/list":
		result = map[string]any{"tools": toolDefinitions(s.cfg.EnableCreateOrder, !s.cfg.TwoStepOrder)}
	case "tools/call":
		res, rpcErr := s.callTool(r.Context(), token, navIdent, env.Params.Name, env.Params.Arguments, nil)
		if rpcErr != nil {
			writeMCPError(w, http.StatusOK, rpcID, rpcErr)
			return
		}
		result = res
	default:
		writeMCPError(w, http.StatusOK, rpcID, &mcpRPCError{Code: mcpCodeMethodNotFound, Message: "Method not found"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(rawID),
		"result":  result,
	})
}

func (s *server) serveModern(w http.ResponseWriter, r *http.Request, env mcpEnvelope, id json.RawMessage, token, navIdent string, now time.Time) {
	var rpcID any
	if len(id) > 0 {
		rpcID = id
	}
	if e := validateModernMCPRequest(r, env, now); e != nil {
		writeMCPError(w, http.StatusBadRequest, rpcID, e)
		return
	}
	// A notification has no id; with one it is a request and falls through to -32601.
	if strings.HasPrefix(env.Method, "notifications/") && len(id) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result any
	var extra map[string]any
	switch env.Method {
	case "server/discover":
		result = mcpDiscoverResult(map[string]any{"tools": map[string]any{}}, now)
	case "tools/list":
		result = map[string]any{"tools": toolDefinitions(s.cfg.EnableCreateOrder, env.FormElicitation() || !s.cfg.TwoStepOrder)}
		extra = map[string]any{"ttlMs": mcpDiscoverTTLMilliseconds, "cacheScope": "private"}
	case "tools/call":
		var el *elicitInput
		if env.FormElicitation() {
			el = &elicitInput{responses: env.Params.InputResponses, state: env.Params.RequestState}
		}
		res, rpcErr := s.callTool(r.Context(), token, navIdent, env.Params.Name, env.Params.Arguments, el)
		if rpcErr != nil {
			writeMCPError(w, http.StatusOK, rpcID, rpcErr)
			return
		}
		result = res
	default:
		writeMCPError(w, http.StatusNotFound, rpcID, &mcpRPCError{Code: mcpCodeMethodNotFound, Message: "Method not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcID,
		"result":  mcpModernResult(result, serverName, serverVersion, extra),
	})
}

func sanitizeLogValue(s string) string {
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getEnvBool(key string) (bool, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("invalid %s %q: %w", key, v, err)
	}
	return b, nil
}

func parseLogLevel(raw string) slog.Level {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "DEBUG":
		return slog.LevelDebug
	case "WARN", "WARNING":
		return slog.LevelWarn
	case "ERROR":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func newHTTPServer(cfg *config, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       serverReadTimeout,
		WriteTimeout:      serverWriteTimeout,
		IdleTimeout:       60 * time.Second,
	}
}

func main() {
	cfg, err := loadConfigFromEnv()
	if err != nil {
		slog.Error("configuration failed", "error", err)
		os.Exit(1)
	}

	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
	})))

	if cfg.IntrospectionEndpoint == "" || cfg.ExchangeEndpoint == "" || cfg.GatewayClientID == "" || cfg.DollyScope == "" {
		slog.Warn("mcp-dolly auth or downstream config is incomplete",
			"has_introspection_endpoint", cfg.IntrospectionEndpoint != "",
			"has_exchange_endpoint", cfg.ExchangeEndpoint != "",
			"has_gateway_client_id", cfg.GatewayClientID != "",
			"has_dolly_scope", cfg.DollyScope != "",
		)
	}

	if cfg.Keys.generated {
		slog.Warn("using per-pod generated keys (" + generatedKeysEnv + "): tokens and quota do not survive restarts or cross pods")
	}

	shutdownTracer, err := initTracer(context.Background(), "mcp-dolly")
	if err != nil {
		slog.Warn("OTel tracer initialization failed, tracing disabled", "error", err)
		shutdownTracer = func(context.Context) error { return nil }
	}

	srv := newServer(cfg)
	store, err := newOrderStoreFromEnv(cfg.Store, cfg.DatabaseURL, srv.confirm, srv.quota)
	if err != nil {
		slog.Error("configuration failed", "error", err)
		os.Exit(1)
	}
	srv.setStore(store)
	httpServer := newHTTPServer(cfg, srv.routes())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if pg, ok := store.(*pgStore); ok {
		defer pg.pool.Close()
		go pg.runCleanup(ctx)
	}

	slog.Info("Starting mcp-dolly", "port", cfg.Port, "create_order", cfg.EnableCreateOrder, "create_order_two_step", cfg.TwoStepOrder, "store", fmt.Sprintf("%T", store))

	go func() {
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed", "error", err)
			os.Exit(1)
		}
	}()

	// /metrics has its own port so the MCP port serves only MCP.
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", srv.metrics)
	metricsServer := &http.Server{
		Addr:              ":" + cfg.MetricsPort,
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	go func() {
		if err := metricsServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("metrics server failed", "error", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Error("server shutdown failed", "error", err)
	}
	_ = metricsServer.Shutdown(shutdownCtx)
	_ = shutdownTracer(shutdownCtx)
}
