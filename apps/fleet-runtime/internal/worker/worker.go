package worker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	randv2 "math/rand/v2"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/navikt/copilot/fleet-runtime/internal/jobchannel"
	"github.com/navikt/copilot/fleet-runtime/internal/runtimecfg"
)

// ErrWorkStuck is returned by Run when a job's work ignored its cancelled
// context. The worker stops claiming rather than run two jobs side by side.
var ErrWorkStuck = errors.New("work did not stop after its lease ended")

// ErrRunning is returned when Run is called twice on one Worker.
var ErrRunning = errors.New("worker already running")

// WorkFunc runs one job. It must stop when ctx ends, and must not return job content in its error.
type WorkFunc func(ctx context.Context, l jobchannel.Lease) error

// Worker claims one job at a time. Off unless RUNTIME_ENABLED=true.
type Worker struct {
	Channel jobchannel.Channel
	Work    WorkFunc
	Logger  *slog.Logger

	// Timing, defaulted in Run. Tests shorten them.
	idle, backoffBase, backoffMax, grace time.Duration

	running      atomic.Bool
	pendingToken string // claim token whose outcome is unknown
}

// Run loads the runtime config and, only when enabled, claims and runs jobs
// until ctx ends. Disabled returns nil without touching the Channel.
func (w *Worker) Run(ctx context.Context, getenv func(string) string) (err error) {
	if _, _, enabled, lerr := runtimecfg.Load(getenv); lerr != nil || !enabled {
		return lerr
	}
	if !w.running.CompareAndSwap(false, true) {
		return ErrRunning
	}
	defer func() {
		if !errors.Is(err, ErrWorkStuck) { // stuck work may still run: this worker never claims again
			w.running.Store(false)
		}
	}()
	if w.Logger == nil {
		w.Logger = slog.New(slog.DiscardHandler)
	}
	w.idle, w.backoffBase, w.backoffMax = or(w.idle, time.Second), or(w.backoffBase, time.Second), or(w.backoffMax, 30*time.Second)
	// shut ends one grace after ctx ends, on the monotonic clock, so a claim
	// in flight, the work and the report share that grace. It and grace are
	// locals: a late callback from an earlier Run touches nothing of this one.
	grace := or(w.grace, 5*time.Second)
	shut, endShut := context.WithCancel(context.WithoutCancel(ctx))
	defer endShut()
	defer context.AfterFunc(ctx, func() { sleep(shut, grace); endShut() })()

	fails := 0
	for ctx.Err() == nil {
		l, sent, ok, cerr := w.claim(ctx)
		if cerr != nil && ctx.Err() != nil {
			return nil // shutdown, not a failed claim
		}
		if cerr != nil {
			fails++
			w.Logger.Warn("claim failed", "kind", errKind(cerr), "consecutive", fails)
			sleep(ctx, w.backoff(fails))
			continue
		}
		fails = 0
		if !ok {
			sleep(ctx, w.idle) // the server long-polls; this only guards against a fast empty answer
			continue
		}
		if w.runJob(ctx, shut, grace, l, sent) {
			return ErrWorkStuck
		}
	}
	return nil
}

// claim sends one claim. The token is kept after an unknown outcome (network
// error, 5xx) and sent again, so a lost answer gets the same lease back instead
// of a second one. A definite answer, including 410 and other 4xx, drops it.
func (w *Worker) claim(ctx context.Context) (l jobchannel.Lease, sent time.Time, ok bool, err error) {
	if w.pendingToken == "" {
		var b [16]byte
		_, _ = rand.Read(b[:])
		w.pendingToken = hex.EncodeToString(b[:])
	}
	sent = time.Now() // monotonic; the deadline counts from here, not from the answer
	l, ok, err = w.Channel.Claim(ctx, w.pendingToken)
	if err == nil && ok {
		// A lease we cannot time is not a definite answer: keep the token, so the
		// retry gets the same lease back instead of a second one, and back off.
		if err = jobchannel.CheckLease(l); err != nil {
			return jobchannel.Lease{}, sent, false, err
		}
	}
	if err == nil || !unknownOutcome(err) {
		w.pendingToken = ""
	}
	return l, sent, ok, err
}

// errKind names an error without its text: decode and token errors can carry
// server-supplied or credential-bearing strings.
func errKind(err error) string {
	if se, ok := errors.AsType[*jobchannel.StatusError](err); ok {
		return "http " + strconv.Itoa(se.Code)
	}
	switch {
	case errors.Is(err, jobchannel.ErrGone):
		return "gone"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "error"
}

func unknownOutcome(err error) bool {
	if errors.Is(err, jobchannel.ErrGone) {
		return false
	}
	se, ok := errors.AsType[*jobchannel.StatusError](err)
	// 401, 408 and 429 come from the token check or the ingress, before
	// fleet-control reads the claim token or lease: the request may not have landed.
	return !ok || se.Code >= http.StatusInternalServerError ||
		se.Code == http.StatusUnauthorized || se.Code == http.StatusRequestTimeout || se.Code == http.StatusTooManyRequests
}

// maxHeartbeatGap caps the pause between heartbeats. The lease paces them: a
// third of what is left, so a renewal to a longer ttl gets a longer pause.
const maxHeartbeatGap = time.Duration(jobchannel.MaxTTLSeconds) * time.Second / 3

// runJob reports whether the work got stuck.
func (w *Worker) runJob(ctx, shut context.Context, grace time.Duration, l jobchannel.Lease, sent time.Time) bool {
	ttl := time.Duration(l.LeaseTTLSeconds) * time.Second
	out := supervise(ctx, w.Channel, l.Ref, sent, ttl, maxHeartbeatGap, grace, func(c context.Context) error { return w.Work(c, l) })
	w.Logger.Info("run ended", "run_uid", l.RunUID, "reason", out.Reason, "stuck", out.Stuck)
	if out.ReportBy.IsZero() || out.Stuck {
		return out.Stuck
	}
	reason, fail := jobchannel.ReasonCompleted, false
	switch {
	case out.Reason == Cancelled, out.Reason == Aborted:
		reason, fail = jobchannel.ReasonInterrupted, true
	case out.Err != nil:
		reason, fail = jobchannel.ReasonHarnessError, true
	}
	w.report(shut, l.Ref, reason, fail, out.ReportBy)
	return false
}

// reportAttempt bounds one complete or fail call, so a blackholed socket
// still leaves room for retries before the lease ends.
const reportAttempt = 10 * time.Second

// report sends the result while the lease is held. Network errors and 5xx are
// retried with backoff, never past reportBy and never after 410 or another
// final 4xx. shut ends one grace after shutdown began, so the report gets
// only what the work left of it.
func (w *Worker) report(shut context.Context, ref jobchannel.Ref, reason string, fail bool, reportBy time.Time) {
	ctx, cancel := context.WithDeadline(shut, reportBy)
	defer cancel()
	for n := 1; ctx.Err() == nil; n++ {
		actx, acancel := context.WithTimeout(ctx, reportAttempt)
		var err error
		if fail {
			err = w.Channel.Fail(actx, ref, reason, "")
		} else {
			err = w.Channel.Complete(actx, ref, reason, "")
		}
		acancel()
		if err == nil || !unknownOutcome(err) {
			if err != nil {
				w.Logger.Warn("result not accepted", "kind", errKind(err))
			}
			return
		}
		sleep(ctx, w.backoff(n))
	}
}

// backoff is exponential with equal jitter: half fixed, half random, so a
// crowd of workers spreads out but none retries at once.
func (w *Worker) backoff(n int) time.Duration {
	d := w.backoffBase << min(n-1, 20)
	if d <= 0 || d > w.backoffMax {
		d = w.backoffMax
	}
	return d/2 + time.Duration(randv2.Int64N(int64(d/2)+1))
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}
