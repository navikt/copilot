package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-runtime/internal/jobchannel"
)

const leaseID = "72f128bf-b0e6-4337-8fa5-14a2a796768a"

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

var on = map[string]string{
	"RUNTIME_ENABLED": "true", "TOOL_PATH": "ingress", "JOB_CHANNEL": "http", "RUNTIME_INGRESS_WHITELIST": "10.0.0.0/8",
}

// chan1 hands out one lease, then blocks; it records how the job ended.
type chan1 struct {
	mu       sync.Mutex
	claimed  int
	done     chan struct{}
	failCode string
	complete bool
}

func (c *chan1) Claim(ctx context.Context, _ string) (jobchannel.Lease, bool, error) {
	c.mu.Lock()
	c.claimed++
	n := c.claimed
	c.mu.Unlock()
	if n == 1 {
		return jobchannel.Lease{Ref: jobchannel.Ref{RunUID: leaseID, LeaseID: leaseID}, LeaseTTLSeconds: 60, Message: []byte(`{"cmd":"touch /x"}`)}, true, nil
	}
	<-ctx.Done()
	return jobchannel.Lease{}, false, ctx.Err()
}

func (c *chan1) Heartbeat(context.Context, jobchannel.Ref) (jobchannel.HeartbeatResponse, error) {
	return jobchannel.HeartbeatResponse{Command: jobchannel.CmdContinue, LeaseTTLSeconds: 60}, nil
}

func (c *chan1) Complete(context.Context, jobchannel.Ref, string, string) error {
	c.mu.Lock()
	c.complete = true
	c.mu.Unlock()
	return nil
}

func (c *chan1) Fail(_ context.Context, _ jobchannel.Ref, code, _ string) error {
	c.mu.Lock()
	c.failCode = code
	c.mu.Unlock()
	close(c.done)
	return nil
}

func TestOffByDefault(t *testing.T) {
	never := func(func(string) string) (jobchannel.Channel, error) {
		t.Error("channel built while disabled")
		return nil, errors.New("unreachable")
	}
	for _, e := range []map[string]string{nil, {"RUNTIME_ENABLED": "false"}, {"RUNTIME_ENABLED": ""}} {
		if err := run(t.Context(), env(e), never); err != nil {
			t.Errorf("env %v: %v", e, err)
		}
	}
	if err := run(t.Context(), env(map[string]string{"RUNTIME_ENABLED": "yes"}), never); err == nil {
		t.Error("RUNTIME_ENABLED=yes must be an error")
	}
}

func TestRefusesEveryJob(t *testing.T) {
	c := &chan1{done: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	errc := make(chan error, 1)
	go func() {
		errc <- run(ctx, env(on), func(func(string) string) (jobchannel.Channel, error) { return c, nil })
	}()
	select {
	case <-c.done:
	case <-time.After(10 * time.Second):
		t.Fatal("job was not reported")
	}
	cancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if c.complete || c.failCode != jobchannel.ReasonHarnessError {
		t.Fatalf("job must fail as HarnessError and never complete: complete=%v fail=%q", c.complete, c.failCode)
	}
}

func TestRefuseReturnsError(t *testing.T) {
	if err := refuse(t.Context(), jobchannel.Lease{}); !errors.Is(err, errNoSandbox) {
		t.Fatalf("got %v", err)
	}
}
