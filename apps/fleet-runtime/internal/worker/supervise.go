// Package worker claims jobs and keeps them alive for as long as the lease holds.
package worker

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/navikt/copilot/fleet-runtime/internal/jobchannel"
)

// Reason is why a supervised job ended.
type Reason int

const (
	// Finished: the work returned inside the lease.
	Finished Reason = iota
	// Cancelled: fleet-control asked for a stop; the result may still be reported.
	Cancelled
	// Killed: kill, or a command this worker does not know. No report.
	Killed
	// Gone: heartbeat got 410 or 404. No report.
	Gone
	// Expired: the local deadline passed. No report.
	Expired
	// Aborted: the parent context ended (shutdown); the result may still be reported.
	Aborted
)

// Outcome of one supervised job. ReportBy is the latest time a result may be
// sent; it is zero when the lease is lost and nothing may be sent.
type Outcome struct {
	Reason   Reason
	Err      error
	ReportBy time.Time
	// Stuck: the work did not return within the grace after its context ended.
	// Another job must not start next to it.
	Stuck bool
}

// lease tracks the local deadline. Every decision is made under mu, so a
// heartbeat ack, the expiry timer and the end of the work cannot disagree.
type lease struct {
	mu       sync.Mutex
	deadline time.Time
	stopped  bool
	reason   Reason
	reportBy time.Time
	cancel   context.CancelFunc
	timer    *time.Timer
	now      func() time.Time // read under mu, never sampled before taking it
}

func (l *lease) stopLocked(r Reason, reportBy time.Time) {
	l.stopped, l.reason, l.reportBy = true, r, reportBy
	l.cancel()
}

func (l *lease) stop(r Reason, reportBy time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.stopped {
		l.stopLocked(r, reportBy)
	}
}

// abort records a shutdown. The result may still be reported until the deadline.
func (l *lease) abort() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return
	}
	if !l.now().Before(l.deadline) {
		l.stopLocked(Expired, time.Time{})
		return
	}
	l.stopLocked(Aborted, l.deadline)
}

// expire is the timer callback. A timer that fired just before a renewal is
// re-armed instead of stopping a job whose lease is still good.
func (l *lease) expire() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return
	}
	if now := l.now(); now.Before(l.deadline) {
		l.timer.Reset(l.deadline.Sub(now))
		return
	}
	l.stopLocked(Expired, time.Time{})
}

// renew moves the deadline to sent+ttl. An ack that arrives at or after the
// deadline, or after a stop, is ignored: a late reply cannot revive the job.
func (l *lease) renew(sent time.Time, ttl time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if l.stopped || !now.Before(l.deadline) {
		return false
	}
	next := sent.Add(ttl)
	if !now.Before(next) { // a shorter lease that ran out while the answer was on its way
		l.stopLocked(Expired, time.Time{})
		return false
	}
	l.deadline = next
	l.timer.Reset(next.Sub(now))
	return true
}

// beginHeartbeat gives the send time and the deadline that bounds a heartbeat,
// or false when the job is stopped or the deadline has passed: no heartbeat
// after expiry.
func (l *lease) beginHeartbeat() (sent, deadline time.Time, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	sent = l.now()
	return sent, l.deadline, !l.stopped && sent.Before(l.deadline)
}

// minHeartbeatGap keeps the shrinking interval near the deadline from becoming a tight retry loop.
const minHeartbeatGap = 100 * time.Millisecond

// untilNext is how long to wait before the next heartbeat: the interval, or a
// third of what is left of the lease if that is shorter, so a slow claim answer
// or a short renewal still gets a heartbeat before the deadline.
func (l *lease) untilNext(every time.Duration, first bool) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	d := min(every, l.deadline.Sub(l.now())/3)
	if first {
		return max(0, d) // the first heartbeat must fit even a nearly spent lease
	}
	return max(minHeartbeatGap, d)
}

// finish records that the work returned. Returning at or after the deadline is
// an expiry even if the timer has not run yet.
func (l *lease) finish() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return
	}
	if !l.now().Before(l.deadline) {
		l.stopLocked(Expired, time.Time{})
		return
	}
	l.stopLocked(Finished, l.deadline)
}

// command applies a heartbeat answer that was acknowledged in time.
func (l *lease) command(hb jobchannel.HeartbeatResponse, sent time.Time) {
	switch {
	case hb.Command == jobchannel.CmdContinue:
		if hb.LeaseTTLSeconds > 0 && jobchannel.TTLInRange(hb.LeaseTTLSeconds) { // an older server may omit it: 0 is no ack
			l.renew(sent, time.Duration(hb.LeaseTTLSeconds)*time.Second)
		} // an out-of-range ttl is no ack: the deadline stays
	case hb.Command == jobchannel.CmdCancel && jobchannel.TTLInRange(hb.LeaseTTLSeconds):
		l.mu.Lock()
		defer l.mu.Unlock()
		if !l.stopped && l.now().Before(l.deadline) {
			// The server caps the lease at one TTL from the first cancel. A cap
			// that has already passed leaves no window to report in.
			by := sent.Add(time.Duration(hb.LeaseTTLSeconds) * time.Second)
			if !l.now().Before(by) {
				by = time.Time{}
			}
			l.stopLocked(Cancelled, by)
		}
	default: // kill, an unknown command, or cancel with a ttl we cannot trust
		l.stop(Killed, time.Time{})
	}
}

// supervise runs work under the lease. The deadline is the send time of the
// acknowledged claim (sent) plus ttl, then of each acknowledged heartbeat plus
// its remaining ttl; the server clock is never read. A timer enforces it even
// while a heartbeat hangs, and each heartbeat is bounded by the time left.
// supervise does not wait for a heartbeat call that ignores its context.
func supervise(parent context.Context, ch jobchannel.Channel, ref jobchannel.Ref, sent time.Time, ttl, every, grace time.Duration, work func(context.Context) error) Outcome {
	if !time.Now().Before(sent.Add(ttl)) {
		return Outcome{Reason: Expired} // the answer came too late to start anything
	}
	if parent.Err() != nil {
		return Outcome{Reason: Aborted, ReportBy: sent.Add(ttl)} // shutdown began while the claim was in flight
	}
	job, cancel := context.WithCancel(parent)
	defer cancel()
	l := &lease{deadline: sent.Add(ttl), cancel: cancel, now: time.Now}
	l.timer = time.AfterFunc(time.Until(l.deadline), l.expire)
	defer l.timer.Stop()
	stopParent := context.AfterFunc(parent, l.abort)
	defer stopParent()

	go heartbeats(job, ch, ref, l, every)

	res := make(chan error, 1)
	go func() { res <- work(job) }()

	var err error
	select {
	case err = <-res:
	case <-job.Done():
		select {
		case err = <-res:
		case <-time.After(grace):
			// shortcut: no test pins this order, the AfterFunc race is scheduler-timed; add an abort hook if the reason starts to matter beyond logs.
			if parent.Err() != nil {
				l.abort() // the grace timer may beat the AfterFunc, which would leave the reason unset
			}
			l.mu.Lock()
			defer l.mu.Unlock()
			return Outcome{Reason: l.reason, Stuck: true}
		}
	}
	if parent.Err() != nil {
		l.abort() // the work may have seen the shutdown before the AfterFunc ran
	} else {
		l.finish()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.now().Before(l.reportBy) {
		l.reportBy = time.Time{} // the lease ran out during cleanup after a stop
	}
	return Outcome{Reason: l.reason, Err: err, ReportBy: l.reportBy}
}

func heartbeats(job context.Context, ch jobchannel.Channel, ref jobchannel.Ref, l *lease, every time.Duration) {
	for first := true; ; first = false {
		select {
		case <-job.Done():
			return
		case <-time.After(l.untilNext(every, first)):
		}
		sent, deadline, ok := l.beginHeartbeat()
		if !ok {
			return
		}
		hctx, cancel := context.WithDeadline(job, deadline)
		hb, err := ch.Heartbeat(hctx, ref)
		cancel()
		if goneErr(err) {
			l.stop(Gone, time.Time{})
			return
		}
		if err != nil {
			continue // no ack: the deadline stays; next try after one interval
		}
		l.command(hb, sent)
	}
}

func goneErr(err error) bool {
	if errors.Is(err, jobchannel.ErrGone) {
		return true
	}
	se, ok := errors.AsType[*jobchannel.StatusError](err)
	return ok && se.Code == http.StatusNotFound // unknown lease or not ours: it will never come back
}
