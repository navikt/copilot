package worker

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/navikt/copilot/fleet-runtime/internal/jobchannel"
)

const sec = time.Second

func sup(ctx context.Context, f *fake, sent time.Time, ttl, every time.Duration, work func(context.Context) error) Outcome {
	return supervise(ctx, f, jobchannel.Ref{RunUID: rid, LeaseID: lid}, sent, ttl, every, 5*sec, work)
}

func TestSuperviseStopsWhileHeartbeatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		release := make(chan struct{})
		var mu sync.Mutex
		var reqDeadline time.Time
		f := &fake{hb: func(ctx context.Context, _ int) (jobchannel.HeartbeatResponse, error) {
			mu.Lock()
			reqDeadline, _ = ctx.Deadline()
			mu.Unlock()
			<-release // transport hangs despite cancellation
			return jobchannel.HeartbeatResponse{Command: jobchannel.CmdContinue, LeaseTTLSeconds: 60}, nil
		}}
		out := sup(t.Context(), f, start, 5*sec, 2*sec, blockUntilDone)
		if out.Reason != Expired || !out.ReportBy.IsZero() {
			t.Fatalf("outcome = %+v, want Expired without report", out)
		}
		if time.Since(start) != 5*sec {
			t.Errorf("stopped after %v, want 5s", time.Since(start))
		}
		close(release)
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		if want := start.Add(5 * sec); !reqDeadline.Equal(want) {
			t.Errorf("heartbeat bound = %v, want %v", reqDeadline, want)
		}
	})
}

func TestSuperviseDeadlineCountsFromSendTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		// Claim sent 900 ms before the answer arrived: 1 s TTL leaves 100 ms.
		noAck := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
			return jobchannel.HeartbeatResponse{}, io.ErrUnexpectedEOF
		}}
		out := sup(t.Context(), noAck, start.Add(-900*time.Millisecond), sec, time.Hour, blockUntilDone)
		if out.Reason != Expired || time.Since(start) != 100*time.Millisecond {
			t.Fatalf("reason %v after %v, want Expired after 100ms", out.Reason, time.Since(start))
		}
	})
}

func TestSuperviseLateAnswerStartsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ran := false
		out := sup(t.Context(), &fake{}, time.Now().Add(-2*sec), sec, sec, func(context.Context) error { ran = true; return nil })
		if ran || out.Reason != Expired {
			t.Fatalf("ran=%v reason=%v, want the work never to start", ran, out.Reason)
		}
	})
}

func TestSuperviseIgnoresLateAck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
			time.Sleep(3 * sec) // acked after the deadline
			return jobchannel.HeartbeatResponse{Command: jobchannel.CmdContinue, LeaseTTLSeconds: 60}, nil
		}}
		start := time.Now()
		out := sup(t.Context(), f, start, 2*sec, sec, blockUntilDone)
		if out.Reason != Expired || time.Since(start) != 2*sec {
			t.Fatalf("reason %v after %v: a late ack revived the job", out.Reason, time.Since(start))
		}
		time.Sleep(3 * sec) // let the hung heartbeat return
	})
}

func TestSuperviseRenewalCountsFromHeartbeatSendTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{hb: func(ctx context.Context, n int) (jobchannel.HeartbeatResponse, error) {
			if n == 1 {
				time.Sleep(3 * sec) // sent at +1s, acked at +4s
				return jobchannel.HeartbeatResponse{Command: jobchannel.CmdContinue, LeaseTTLSeconds: 10}, nil
			}
			return jobchannel.HeartbeatResponse{}, blockUntilDone(ctx)
		}}
		start := time.Now()
		out := sup(t.Context(), f, start, 8*sec, sec, blockUntilDone)
		if out.Reason != Expired || time.Since(start) != 11*sec {
			t.Fatalf("reason %v after %v, want Expired at 11s (send time 1s + 10s)", out.Reason, time.Since(start))
		}
	})
}

func TestSuperviseGoneStopsWithoutRetry(t *testing.T) {
	for name, err := range map[string]error{
		"410": jobchannel.ErrGone,
		"404": &jobchannel.StatusError{Code: 404},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
					return jobchannel.HeartbeatResponse{}, err
				}}
				out := sup(t.Context(), f, time.Now(), time.Minute, sec, blockUntilDone)
				time.Sleep(30 * sec)
				if out.Reason != Gone || !out.ReportBy.IsZero() || len(f.hbTimes()) != 1 {
					t.Fatalf("outcome %+v, heartbeats %d, want Gone after one heartbeat", out, len(f.hbTimes()))
				}
			})
		})
	}
}

func TestSuperviseKeepsRunningOnHeartbeatErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
			return jobchannel.HeartbeatResponse{}, io.ErrUnexpectedEOF
		}}
		start := time.Now()
		out := sup(t.Context(), f, start, 3500*time.Millisecond, sec, blockUntilDone)
		// Network loss: one try per interval, none at or after the deadline, then stop.
		if out.Reason != Expired || time.Since(start) != 3500*time.Millisecond {
			t.Fatalf("reason %v after %v, want Expired at the deadline", out.Reason, time.Since(start))
		}
		at := f.hbTimes()
		if len(at) < 3 || len(at) > 10 {
			t.Errorf("%d heartbeats in 3.5 s, want one per second and a few more near the end", len(at))
		}
		for i := 1; i < len(at); i++ {
			if at[i].Sub(at[i-1]) < minHeartbeatGap {
				t.Errorf("heartbeats %v apart: a retry storm", at[i].Sub(at[i-1]))
			}
		}
	})
}

func TestSuperviseKillAndUnknownCommand(t *testing.T) {
	for _, cmd := range []string{jobchannel.CmdKill, "pause"} {
		t.Run(cmd, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
					return jobchannel.HeartbeatResponse{Command: cmd, LeaseTTLSeconds: 60}, nil
				}}
				out := sup(t.Context(), f, time.Now(), time.Minute, sec, blockUntilDone)
				if out.Reason != Killed || !out.ReportBy.IsZero() {
					t.Fatalf("outcome %+v, want Killed without report", out)
				}
			})
		})
	}
}

func TestSuperviseCancelReportsWithinOneTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		f := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
			return jobchannel.HeartbeatResponse{Command: jobchannel.CmdCancel, LeaseTTLSeconds: 7}, nil
		}}
		out := sup(t.Context(), f, start, time.Minute, sec, blockUntilDone)
		if out.Reason != Cancelled || !out.ReportBy.Equal(start.Add(sec+7*sec)) {
			t.Fatalf("outcome %+v, want Cancelled with ReportBy = send time + 7s", out)
		}
		if len(f.hbTimes()) != 1 {
			t.Errorf("%d heartbeats after cancel, want no more", len(f.hbTimes()))
		}
	})
}

func TestSuperviseWorkFinishes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		boom := errors.New("boom")
		out := sup(t.Context(), &fake{}, time.Now(), time.Minute, sec, func(context.Context) error { time.Sleep(2 * sec); return boom })
		if out.Reason != Finished || !errors.Is(out.Err, boom) || out.ReportBy.IsZero() {
			t.Fatalf("outcome %+v", out)
		}
	})
}

func TestSuperviseStuckWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		start := time.Now()
		noAck := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
			return jobchannel.HeartbeatResponse{}, io.ErrUnexpectedEOF
		}}
		out := sup(t.Context(), noAck, start, 2*sec, time.Hour, func(context.Context) error { <-release; return nil })
		if !out.Stuck || time.Since(start) != 7*sec {
			t.Fatalf("outcome %+v after %v, want Stuck after expiry + 5s grace", out, time.Since(start))
		}
	})
}

func TestSuperviseShutdownKeepsReportWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		start := time.Now()
		time.AfterFunc(2*sec, cancel)
		out := sup(ctx, &fake{}, start, time.Minute, time.Hour, blockUntilDone)
		if out.Reason != Aborted || !out.ReportBy.Equal(start.Add(time.Minute)) {
			t.Fatalf("outcome %+v", out)
		}
	})
}

// clocked builds a lease whose clock the test moves.
// The clock fails the test if it is read without the lease mutex held.
func clocked(t *testing.T, deadline time.Time, now *time.Time) *lease {
	l := &lease{deadline: deadline, cancel: func() {}, timer: time.NewTimer(time.Hour)}
	l.now = func() time.Time {
		if l.mu.TryLock() {
			l.mu.Unlock()
			t.Error("clock read without holding the lease mutex")
		}
		return *now
	}
	return l
}

func TestLeaseFinishAtDeadlineIsExpiry(t *testing.T) {
	base := time.Now()
	for name, tc := range map[string]struct {
		at   time.Time
		want Reason
	}{"before": {base.Add(sec - 1), Finished}, "at": {base.Add(sec), Expired}, "after": {base.Add(2 * sec), Expired}} {
		t.Run(name, func(t *testing.T) {
			now := tc.at
			l := clocked(t, base.Add(sec), &now)
			l.finish()
			if l.reason != tc.want {
				t.Fatalf("reason %v, want %v", l.reason, tc.want)
			}
		})
	}
}

func TestLeaseStaleTimerDoesNotStopOrOverArm(t *testing.T) {
	base := time.Now()
	now := base.Add(sec)
	l := clocked(t, base.Add(10*sec), &now)
	l.expire() // fired for an old deadline: the lease was renewed since
	if l.stopped {
		t.Fatal("stale timer stopped a job with a live lease")
	}
	now = base.Add(10 * sec)
	l.expire()
	if !l.stopped || l.reason != Expired {
		t.Fatal("timer at the deadline must stop the job")
	}
}

func TestLeaseNoHeartbeatAtOrAfterDeadline(t *testing.T) {
	base := time.Now()
	now := base
	l := clocked(t, base.Add(sec), &now)
	if _, _, ok := l.beginHeartbeat(); !ok {
		t.Fatal("heartbeat before the deadline refused")
	}
	now = base.Add(sec)
	if _, _, ok := l.beginHeartbeat(); ok {
		t.Fatal("heartbeat sent at the deadline")
	}
}

func TestLeaseRenewRefusedAfterStopOrDeadline(t *testing.T) {
	base := time.Now()
	now := base.Add(sec)
	l := clocked(t, base.Add(sec), &now)
	if l.renew(base, time.Minute) {
		t.Fatal("renewed with an ack at the deadline")
	}
	now = base
	l.stop(Killed, time.Time{})
	if l.renew(base, time.Minute) {
		t.Fatal("renewed after stop")
	}
}

func TestLeaseUntilNext(t *testing.T) {
	base := time.Now()
	now := base
	l := clocked(t, base.Add(30*sec), &now)
	if d := l.untilNext(10*sec, false); d != 10*sec {
		t.Errorf("full lease: %v", d)
	}
	now = base.Add(28 * sec)
	if d := l.untilNext(10*sec, false); d != 2*sec/3 {
		t.Errorf("two seconds left: %v, want a third of that", d)
	}
	if d := l.untilNext(10*sec, true); d != 2*sec/3 {
		t.Errorf("first heartbeat: %v", d)
	}
	now = base.Add(30*sec - 50*time.Millisecond)
	if d := l.untilNext(10*sec, true); d != 50*time.Millisecond/3 {
		t.Errorf("50 ms left, first heartbeat: %v, want a third of it", d)
	}
	if d := l.untilNext(10*sec, false); d != minHeartbeatGap {
		t.Errorf("50 ms left, later heartbeat: %v, want the floor", d)
	}
	now = base.Add(40 * sec)
	if d := l.untilNext(10*sec, false); d != minHeartbeatGap {
		t.Errorf("past the deadline: %v, want the floor", d)
	}
}

func TestSuperviseFirstHeartbeatFitsSlowClaimAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		f := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
			return jobchannel.HeartbeatResponse{}, io.ErrUnexpectedEOF
		}}
		// Claim sent 8 s ago, 10 s TTL: ttl/3 = 3.3 s would be too late for the first heartbeat.
		out := sup(t.Context(), f, start.Add(-8*sec), 10*sec, 10*sec/3, blockUntilDone)
		_ = out
		at := f.hbTimes()
		if len(at) == 0 || at[0].Sub(start) >= 2*sec {
			t.Fatalf("heartbeats at %v: none sent before the lease ran out", at)
		}
		if out.Reason != Expired {
			t.Errorf("reason %v", out.Reason)
		}
	})
}

func TestSuperviseUntrustedTTLInHeartbeat(t *testing.T) {
	for name, tc := range map[string]struct {
		cmd  string
		want Reason
	}{
		"continue ignored then expires": {jobchannel.CmdContinue, Expired},
		"cancel stops without report":   {jobchannel.CmdCancel, Killed},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
					return jobchannel.HeartbeatResponse{Command: tc.cmd, LeaseTTLSeconds: 3600}, nil
				}}
				start := time.Now()
				out := sup(t.Context(), f, start, 5*sec, sec, blockUntilDone)
				if out.Reason != tc.want || !out.ReportBy.IsZero() || time.Since(start) > 5*sec {
					t.Fatalf("outcome %+v after %v", out, time.Since(start))
				}
			})
		})
	}
}

func TestSuperviseFirstHeartbeatWithFiftyMillisecondsLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		f := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
			return jobchannel.HeartbeatResponse{}, io.ErrUnexpectedEOF
		}}
		sup(t.Context(), f, start.Add(-9950*time.Millisecond), 10*sec, 10*sec/3, blockUntilDone)
		if n := len(f.hbTimes()); n != 1 {
			t.Fatalf("%d heartbeats with 50 ms left, want the first one to be sent", n)
		}
	})
}

func TestSuperviseContinueWithoutTTLIsNoAck(t *testing.T) {
	for _, ttl := range []int{0, -1} {
		synctest.Test(t, func(t *testing.T) {
			f := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
				return jobchannel.HeartbeatResponse{Command: jobchannel.CmdContinue, LeaseTTLSeconds: ttl}, nil // an older server omits the field
			}}
			start := time.Now()
			out := sup(t.Context(), f, start, 6*sec, sec, blockUntilDone)
			if out.Reason != Expired || time.Since(start) != 6*sec {
				t.Fatalf("ttl %d: reason %v after %v, want Expired at 6s: the ack must not move the deadline", ttl, out.Reason, time.Since(start))
			}
		})
	}
}

func TestSuperviseNegativeCancelTTLStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
			return jobchannel.HeartbeatResponse{Command: jobchannel.CmdCancel, LeaseTTLSeconds: -5}, nil
		}}
		out := sup(t.Context(), f, time.Now(), time.Minute, sec, blockUntilDone)
		if out.Reason != Killed || !out.ReportBy.IsZero() {
			t.Fatalf("outcome %+v", out)
		}
	})
}

func TestLeaseAbortAtDeadlineIsExpiry(t *testing.T) {
	base := time.Now()
	now := base.Add(sec)
	l := clocked(t, base.Add(sec), &now)
	l.abort()
	if l.reason != Expired || !l.reportBy.IsZero() {
		t.Fatalf("reason %v reportBy %v: a shutdown at the deadline must not report", l.reason, l.reportBy)
	}
}

func TestHeartbeatPaceFollowsRenewedTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{} // continue, 60 s
		ctx, cancel := context.WithTimeout(t.Context(), 50*sec)
		defer cancel()
		// Claimed with 1 s left; after the first renewal to 60 s the pause is 20 s, not 333 ms.
		sup(ctx, f, time.Now(), sec, maxHeartbeatGap, blockUntilDone)
		if n := len(f.hbTimes()); n < 2 || n > 4 {
			t.Fatalf("%d heartbeats in 50 s, want 3", n)
		}
	})
}

func TestLeaseCancelAtDeadlineIsIgnored(t *testing.T) {
	base := time.Now()
	now := base.Add(sec)
	l := clocked(t, base.Add(sec), &now)
	l.command(jobchannel.HeartbeatResponse{Command: jobchannel.CmdCancel, LeaseTTLSeconds: 5}, base)
	if l.stopped {
		t.Fatal("a cancel acked at the deadline was acted on")
	}
}

func TestLeaseCancelWithSpentCapHasNoReportWindow(t *testing.T) {
	base := time.Now()
	now := base.Add(sec)
	l := clocked(t, base.Add(time.Minute), &now)
	l.command(jobchannel.HeartbeatResponse{Command: jobchannel.CmdCancel, LeaseTTLSeconds: 0}, base)
	if l.reason != Cancelled || !l.reportBy.IsZero() {
		t.Fatalf("reason %v reportBy %v", l.reason, l.reportBy)
	}
}

func TestLeaseRenewToAlreadySpentLeaseExpires(t *testing.T) {
	base := time.Now()
	now := base.Add(5 * sec)
	l := clocked(t, base.Add(time.Minute), &now)
	if l.renew(base, 2*sec) || l.reason != Expired || !l.stopped {
		t.Fatalf("stopped=%v reason=%v: a renewal that is already over must end the job", l.stopped, l.reason)
	}
}

func TestSuperviseLeaseEndingDuringCleanupHasNoReportWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(sec, cancel)
		// heartbeats never answer, so the lease is not renewed
		hb := func(c context.Context, _ int) (jobchannel.HeartbeatResponse, error) {
			<-c.Done()
			return jobchannel.HeartbeatResponse{}, c.Err()
		}
		out := sup(ctx, &fake{hb: hb}, time.Now(), 3*sec, time.Hour, func(c context.Context) error { <-c.Done(); time.Sleep(4 * sec); return nil })
		if out.Stuck || !out.ReportBy.IsZero() {
			t.Fatalf("outcome %+v: the lease ended during cleanup", out)
		}
	})
}

func TestSuperviseStuckHasNoReportWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(sec, cancel)
		out := sup(ctx, &fake{}, time.Now(), time.Minute, time.Hour, func(context.Context) error { <-release; return nil })
		if !out.Stuck || !out.ReportBy.IsZero() {
			t.Fatalf("outcome %+v", out)
		}
	})
}
