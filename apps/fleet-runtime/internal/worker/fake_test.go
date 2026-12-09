package worker

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-runtime/internal/jobchannel"
	"github.com/navikt/copilot/fleet-runtime/internal/runtimecfg"
)

const (
	lid = "72f128bf-b0e6-4337-8fa5-14a2a796768a"
	rid = "0b9f3d1e-5c2a-4e7b-9d10-3a6f8e2c4b71"
)

var enabled = func(k string) string {
	return map[string]string{
		runtimecfg.EnvEnabled: "true", runtimecfg.EnvToolPath: "ingress",
		runtimecfg.EnvChannel: "http", runtimecfg.EnvWhitelist: "10.0.0.0/8",
	}[k]
}

var claimedRef = jobchannel.Ref{RunUID: rid, LeaseID: lid}

func mkLease(ttl int) jobchannel.Lease {
	return jobchannel.Lease{Ref: claimedRef, LeaseTTLSeconds: ttl}
}

type finish struct{ code, op string }

// fake is a jobchannel.Channel whose behaviour each test sets per call.
type fake struct {
	mu       sync.Mutex
	claim    func(ctx context.Context, n int, token string) (jobchannel.Lease, bool, error)
	hb       func(ctx context.Context, n int) (jobchannel.HeartbeatResponse, error)
	complete func(ctx context.Context, n int) error
	fail     func(ctx context.Context, n int) error

	tokens    []string
	claimAt   []time.Time
	hbAt      []time.Time
	finishes  []finish
	finishAt  []time.Time
	finishTry int
	refs      []string // "op ref" for every heartbeat, complete and fail call, retries included
}

func (f *fake) record(op string, ref jobchannel.Ref) {
	f.mu.Lock()
	f.refs = append(f.refs, op+" "+ref.RunUID+"/"+ref.LeaseID)
	f.mu.Unlock()
}

// checkRefs fails unless every call used the claimed run and lease, and each op in ops was called.
func (f *fake) checkRefs(t *testing.T, ops ...string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[string]bool{}
	for _, r := range f.refs {
		op, ref, _ := strings.Cut(r, " ")
		seen[op] = true
		if ref != claimedRef.RunUID+"/"+claimedRef.LeaseID {
			t.Errorf("%s sent %s, want the claimed %+v", op, ref, claimedRef)
		}
	}
	for _, op := range ops {
		if !seen[op] {
			t.Errorf("no %s call recorded: %v", op, f.refs)
		}
	}
}

func (f *fake) Claim(ctx context.Context, token string) (jobchannel.Lease, bool, error) {
	f.mu.Lock()
	f.tokens = append(f.tokens, token)
	f.claimAt = append(f.claimAt, time.Now())
	n := len(f.tokens)
	f.mu.Unlock()
	if f.claim == nil {
		<-ctx.Done()
		return jobchannel.Lease{}, false, ctx.Err()
	}
	return f.claim(ctx, n, token)
}

func (f *fake) Heartbeat(ctx context.Context, ref jobchannel.Ref) (jobchannel.HeartbeatResponse, error) {
	f.record("heartbeat", ref)
	f.mu.Lock()
	f.hbAt = append(f.hbAt, time.Now())
	n := len(f.hbAt)
	f.mu.Unlock()
	if f.hb == nil {
		return jobchannel.HeartbeatResponse{Command: jobchannel.CmdContinue, LeaseTTLSeconds: 60}, nil
	}
	return f.hb(ctx, n)
}

func (f *fake) end(op string, fn func(context.Context, int) error, ctx context.Context, code string) error {
	f.mu.Lock()
	f.finishTry++
	n := f.finishTry
	f.finishAt = append(f.finishAt, time.Now())
	f.mu.Unlock()
	if fn != nil {
		if err := fn(ctx, n); err != nil {
			return err
		}
	}
	f.mu.Lock()
	f.finishes = append(f.finishes, finish{code, op})
	f.mu.Unlock()
	return nil
}

func (f *fake) Complete(ctx context.Context, ref jobchannel.Ref, code, _ string) error {
	f.record("complete", ref)
	return f.end("complete", f.complete, ctx, code)
}

func (f *fake) Fail(ctx context.Context, ref jobchannel.Ref, code, _ string) error {
	f.record("fail", ref)
	return f.end("fail", f.fail, ctx, code)
}

func (f *fake) finished() []finish {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]finish(nil), f.finishes...)
}

func blockUntilDone(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }

func (f *fake) tokenList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tokens...)
}
func (f *fake) claimTimes() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.claimAt...)
}
func (f *fake) hbTimes() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.hbAt...)
}
func (f *fake) finishTimes() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.finishAt...)
}
func (f *fake) tries() int { f.mu.Lock(); defer f.mu.Unlock(); return f.finishTry }
