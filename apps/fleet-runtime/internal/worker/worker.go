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
	cancelledAt  atomic.Int64 // unix nanos when Run's ctx ended; the shutdown grace counts from here
	pendingToken string       // claim token whose outcome is unknown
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
	w.cancelledAt.Store(0)
	defer context.AfterFunc(ctx, func() { w.cancelledAt.Store(time.Now().UnixNano()) })()
	defer func() {
		if !errors.Is(err, ErrWorkStuck) { // stuck work may still run: this worker never claims again
			w.running.Store(false)
		}
	}()
	if w.Logger == nil {
		w.Logger = slog.New(slog.DiscardHandler)
	}
	w.idle, w.backoffBase, w.backoffMax, w.grace = or(w.idle, time.Second), or(w.backoffBase, time.Second), or(w.backoffMax, 30*time.Second), or(w.grace, 5*time.Second)

	fails := 0
	for ctx.Err() == nil {
		l, sent, ok, cerr := w.claim(ctx)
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
		if w.runJob(ctx, l, sent) {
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
func (w *Worker) runJob(ctx context.Context, l jobchannel.Lease, sent time.Time) bool {
	ttl := time.Duration(l.LeaseTTLSeconds) * time.Second
	out := supervise(ctx, w.Channel, l.LeaseID, sent, ttl, maxHeartbeatGap, w.grace, func(c context.Context) error { return w.Work(c, l) })
	w.Logger.Info("job ended", "job_id", l.JobID, "reason", out.Reason, "stuck", out.Stuck)
	if out.ReportBy.IsZero() || out.Stuck {
		return out.Stuck
	}
	code, fail := "ok", false
	switch {
	case out.Reason == Cancelled:
		code, fail = "cancelled", true
	case out.Reason == Aborted:
		code, fail = "shutdown", true
	case out.Err != nil:
		code, fail = "work_failed", true
	}
	w.report(ctx, l.LeaseID, code, fail, out.ReportBy)
	return false
}

// reportAttempt bounds one complete or fail call, so a blackholed socket
// still leaves room for retries before the lease ends.
const reportAttempt = 10 * time.Second

// report sends the result while the lease is held. Network errors and 5xx are
// retried with backoff, never past reportBy and never after 410 or another
// final 4xx. After shutdown (run ends) it gets what is left of the grace.
func (w *Worker) report(run context.Context, leaseID, code string, fail bool, reportBy time.Time) {
	ctx, cancel := context.WithDeadline(context.Background(), reportBy)
	defer cancel()
	stop := context.AfterFunc(run, func() {
		// One grace for the whole shutdown: what the work already used is not given again.
		left := w.grace
		if at := w.cancelledAt.Load(); at != 0 {
			left -= time.Since(time.Unix(0, at))
		}
		time.AfterFunc(max(0, left), cancel)
	})
	defer stop()
	for n := 1; ctx.Err() == nil; n++ {
		actx, acancel := context.WithTimeout(ctx, reportAttempt)
		var err error
		if fail {
			err = w.Channel.Fail(actx, leaseID, code, "")
		} else {
			err = w.Channel.Complete(actx, leaseID, code, "")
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
