// Command fleet-gateway-runtime is the runtime app of the fleet runtime plan (#2686, step 1.6).
// It runs no jobs yet: only health endpoints. Both switches are off by default and
// any value that would turn something on, before its parts exist, stops startup.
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

	"github.com/navikt/copilot/fleet-gateway-runtime/internal/vertexproxy"
)

const envRuntime = "RUNTIME_ENABLED"

// checkSwitches fails closed. RUNTIME_ENABLED must be unset, empty or "false": the worker, the
// lease-lookup client and the ingress do not exist yet, so "true" and any other value are errors.
// FLEET_VERTEX_PROXY is parsed by the package; "on" is refused until the verifier, the lease
// lookup and the token source are wired in (#3369), so New cannot be built with nil seams.
func checkSwitches(getenv func(string) string) error {
	switch getenv(envRuntime) {
	case "", "false":
	case "true":
		return fmt.Errorf("%s=true: the worker is not implemented", envRuntime)
	default:
		return fmt.Errorf("%s must be unset or false", envRuntime)
	}
	on, err := vertexproxy.ParseSwitch(getenv(vertexproxy.EnvSwitch))
	if err != nil {
		return err
	}
	if on {
		return fmt.Errorf("%s=on: the proxy dependencies are not wired in", vertexproxy.EnvSwitch)
	}
	return nil
}

func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	mux.HandleFunc("GET /health", ok)
	mux.HandleFunc("GET /ready", ok)
	return mux
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Getenv); err != nil {
		slog.Error("fleet-gateway-runtime stopped", "error", err)
		stop()
		os.Exit(1)
	}
}

func run(ctx context.Context, getenv func(string) string) error {
	if err := checkSwitches(getenv); err != nil {
		return err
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
		Handler:           newMux(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("fleet-gateway-runtime started; no jobs run", "port", port)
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
