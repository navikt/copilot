// Command fleet-runtime is the worker binary of the fleet runtime plan (#2686).
// It is off unless RUNTIME_ENABLED=true, and it runs no job: the work function
// refuses every claim until the sandbox exists.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/navikt/copilot/fleet-runtime/internal/jobchannel"
	"github.com/navikt/copilot/fleet-runtime/internal/runtimecfg"
	"github.com/navikt/copilot/fleet-runtime/internal/worker"
)

const envControlURL = "FLEET_CONTROL_URL"

var errNoSandbox = errors.New("no sandbox: this runtime refuses every job")

// refuse is the placeholder WorkFunc. It touches nothing in the lease: params
// are never read, logged or executed.
func refuse(_ context.Context, l jobchannel.Lease) error {
	slog.Warn("run refused: no sandbox", "run_uid", l.RunUID)
	return errNoSandbox
}

// newChannel builds the fleet-control channel. shortcut: no Entra token source
// exists yet, so every claim fails and no job is ever fetched; wire it with the sandbox (R4/R6).
func newChannel(getenv func(string) string) (jobchannel.Channel, error) {
	return jobchannel.NewHTTP(getenv(envControlURL), func(context.Context) (string, error) {
		return "", errors.New("token source not wired")
	}, nil)
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Getenv, newChannel)
	stop()
	if err != nil {
		slog.Error("fleet-runtime stopped", "error", err)
		os.Exit(1)
	}
}

// run returns nil without building a channel unless RUNTIME_ENABLED=true.
func run(ctx context.Context, getenv func(string) string, channel func(func(string) string) (jobchannel.Channel, error)) error {
	_, _, enabled, err := runtimecfg.Load(getenv)
	if err != nil {
		return err
	}
	if !enabled {
		slog.Info("fleet-runtime disabled: RUNTIME_ENABLED is not true")
		return nil
	}
	ch, err := channel(getenv)
	if err != nil {
		return fmt.Errorf("channel: %w", err)
	}
	w := &worker.Worker{Channel: ch, Work: refuse, Logger: slog.Default()}
	return w.Run(ctx, getenv)
}
