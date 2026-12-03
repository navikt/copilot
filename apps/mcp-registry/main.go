// Package main implements the MCP Registry server.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/navikt/copilot/mcp-registry/internal/server"
)

func main() {
	config := server.LoadConfig()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: config.LogLevel,
	}))
	slog.SetDefault(logger)

	slog.Info("Starting MCP Registry server",
		"port", config.Port,
		"domain_internal", config.DomainInternal,
		"domain_external", config.DomainExternal,
		"log_level", config.LogLevel.String(),
		"logged_endpoints", server.GetEndpointsList(config.LoggedEndpoints),
	)

	fleet, err := server.FleetControlFromEnv()
	if err != nil {
		slog.Error("Server startup failed - invalid fleet-control config", "error", err)
		os.Exit(1)
	}

	// Initialize OTel tracing. Reads OTEL_EXPORTER_OTLP_ENDPOINT injected by
	// Nais (runtime: sdk); a no-op without it.
	ctx := context.Background()
	shutdownTracer, err := initTracer(ctx, "mcp-registry")
	if err != nil {
		slog.Warn("OTel tracer initialization failed — tracing disabled", "error", err)
	} else {
		defer func() {
			if err := shutdownTracer(ctx); err != nil {
				slog.Warn("OTel tracer shutdown error", "error", err)
			}
		}()
	}

	// Graceful shutdown, so the deferred tracer shutdown flushes spans.
	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if config.DatabaseEnabled {
		done := make(chan struct{})
		defer func() { <-done }()
		go func() {
			defer close(done)
			dsn := config.DatabaseURL
			if os.Getenv("READWRITE_PGHOST") != "" {
				dsn = server.PGEnvDSN("READWRITE_")
			}
			opened, err := connectWithRetry(sigCtx, func(ctx context.Context) (*server.DB, error) {
				return server.OpenDB(ctx, dsn)
			}, 10*time.Second, time.Second, time.Minute)
			if err != nil {
				return
			}
			defer opened.Close()
			slog.Info("Database connected, retention purge running")
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			server.RunRetention(sigCtx, opened.PurgeExpired, ticker.C)
		}()
	}

	store := server.NewStore(config, fleet)
	if err := store.Reload(sigCtx); err != nil {
		slog.Warn("Initial fleet-control snapshot fetch failed", "error", err)
	}
	store.StartRefresher(sigCtx, server.FleetControlSyncInterval)

	config.Store = store

	http.HandleFunc("/health", server.LoggingMiddleware(config, server.HealthHandler))
	http.HandleFunc("/ready", server.LoggingMiddleware(config, server.MakeReadyHandler(config)))
	http.Handle("/metrics", server.MetricsHandler())
	http.HandleFunc("/v0.1/servers", server.LoggingMiddleware(config, server.MakeServersListHandler(config)))
	http.HandleFunc("/v0.1/servers/", server.LoggingMiddleware(config, server.MakeServerVersionHandler(config)))
	http.HandleFunc("/robots.txt", server.RobotsTxtHandler)
	http.HandleFunc("/favicon.ico", server.FaviconHandler)
	http.HandleFunc("/.well-known/security.txt", server.SecurityTxtHandler)
	http.HandleFunc("/", server.LoggingMiddleware(config, server.RootHandler))

	slog.Info("Server listening", "port", config.Port)

	server := &http.Server{
		Addr:         ":" + config.Port,
		Handler:      traceHTTP(http.DefaultServeMux),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("Server failed", "error", err)
			os.Exit(1)
		}
	}()

	<-sigCtx.Done()
	slog.Info("Shutting down gracefully...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		slog.Error("Server shutdown failed", "error", err)
	}
}

func connectWithRetry(ctx context.Context, connect func(context.Context) (*server.DB, error), timeout, minDelay, maxDelay time.Duration) (*server.DB, error) {
	delay := minDelay
	for attempt := 1; ; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		db, err := connect(attemptCtx)
		cancel()
		if err == nil {
			return db, nil
		}
		slog.Error("Retention purge database unavailable; retrying", "attempt", attempt, "retry_in", delay.String(), "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, maxDelay)
	}
}
