// Command fleet-gateway-runtime is the runtime app of the fleet runtime plan (#2686, step 1.6).
// It runs no kjøringer yet: health endpoints, plus the dev-only Vertex proxy behind FLEET_VERTEX_PROXY=on (#3369)
// and the dev-only MCP proxy behind FLEET_MCP_PROXY=on (#3747).
// Both switches are off by default, and any value that would turn on a part that does not exist stops startup.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/navikt/copilot/fleet-gateway-runtime/internal/mcpproxy"
	"github.com/navikt/copilot/fleet-gateway-runtime/internal/vertexproxy"
)

const envRuntime = "RUNTIME_ENABLED"

// checkSwitches fails closed. RUNTIME_ENABLED must be unset, empty or "false": the worker, the
// lease-lookup client and the ingress do not exist yet, so "true" and any other value are errors.
// FLEET_VERTEX_PROXY is parsed by the package; "on" builds the dev-only Vertex proxy (#3369).
// FLEET_MCP_PROXY likewise; "on" builds the dev-only MCP proxy (#3747).
func checkSwitches(getenv func(string) string) (vertexOn, mcpOn bool, err error) {
	switch getenv(envRuntime) {
	case "", "false":
	case "true":
		return false, false, fmt.Errorf("%s=true: the worker is not implemented", envRuntime)
	default:
		return false, false, fmt.Errorf("%s must be unset or false", envRuntime)
	}
	if vertexOn, err = vertexproxy.ParseSwitch(getenv(vertexproxy.EnvSwitch)); err != nil {
		return false, false, err
	}
	mcpOn, err = mcpproxy.ParseSwitch(getenv(mcpproxy.EnvSwitch))
	return vertexOn, mcpOn, err
}

// newMux serves health only, plus each proxy that is non-nil.
func newMux(vertex, mcp http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	mux.HandleFunc("GET /health", ok)
	mux.HandleFunc("GET /ready", ok)
	if vertex != nil {
		mux.Handle("/v1/models/", limitInFlight(vertex, maxVertexInFlight))
	}
	if mcp != nil {
		mux.Handle("/mcp/{namespace}/{name}", mcp) // the handler bounds itself (mcpproxy.MaxInFlight) and audits refusals
	}
	return mux
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Getenv, defaultSeams()); err != nil {
		slog.Error("fleet-gateway-runtime stopped", "error", err)
		stop()
		os.Exit(1)
	}
}

func run(ctx context.Context, getenv func(string) string, s seams) error {
	vertexOn, mcpOn, err := checkSwitches(getenv)
	if err != nil {
		return err
	}
	var vertex http.Handler
	if vertexOn {
		h, err := newVertexProxy(ctx, getenv, s)
		if err != nil {
			return err
		}
		vertex = h
	}
	var mcp http.Handler
	if mcpOn {
		h, err := newMCPProxy(ctx, getenv, s)
		if err != nil {
			return err
		}
		mcp = h
	}
	port := getenv("PORT")
	if port == "" {
		port = "8080"
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return errors.New("PORT must be a number in 1..65535")
	}
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           newMux(vertex, mcp),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      writeTimeout(vertexOn),
		IdleTimeout:       60 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("fleet-gateway-runtime started; no runs", "port", port, "vertexProxy", vertexOn, "mcpProxy", mcpOn)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// writeTimeout: HIGH thinking may take minutes before the answer, so with the proxy on the server waits
// past the proxy's own call deadline, which ends the call first.
func writeTimeout(vertexOn bool) time.Duration {
	if vertexOn {
		return vertexproxy.MaxCallDeadline + proxyWriteSlack
	}
	return 10 * time.Second
}
