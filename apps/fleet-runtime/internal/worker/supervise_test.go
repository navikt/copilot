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
	return supervise(ctx, f, lid, sent, ttl, every, 5*sec, work)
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
		out := sup(t.Context(), &fake{}, start.Add(-900*time.Millisecond), sec, time.Hour, blockUntilDone)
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
		if len(f.hbTimes()) != 3 {
			t.Errorf("%d heartbeats, want 3 (one per second)", len(f.hbTimes()))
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
		out := sup(t.Context(), &fake{}, start, 2*sec, time.Hour, func(context.Context) error { <-release; return nil })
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

func TestLeaseFinishAtDeadlineIsExpiry(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		at   time.Time
		want Reason
	}{"before": {now.Add(sec - 1), Finished}, "at": {now.Add(sec), Expired}, "after": {now.Add(2 * sec), Expired}} {
		t.Run(name, func(t *testing.T) {
			l := &lease{deadline: now.Add(sec), cancel: func() {}}
			l.finish(tc.at)
			if l.reason != tc.want {
				t.Fatalf("reason %v, want %v", l.reason, tc.want)
			}
		})
	}
}

func TestLeaseTimerFiredBeforeRenewalDoesNotStop(t *testing.T) {
	now := time.Now()
	l := &lease{deadline: now.Add(10 * sec), cancel: func() {}}
	l.timer = time.NewTimer(time.Hour)
	l.expire(now.Add(sec)) // a stale firing: the deadline moved since the timer was set
	if l.stopped {
		t.Fatal("stale timer stopped a job with a live lease")
	}
	l.expire(now.Add(10 * sec))
	if !l.stopped || l.reason != Expired {
		t.Fatal("timer at the deadline must stop the job")
	}
}

func TestLeaseNoHeartbeatAtOrAfterDeadline(t *testing.T) {
	now := time.Now()
	l := &lease{deadline: now.Add(sec), cancel: func() {}}
	if _, ok := l.beginHeartbeat(now); !ok {
		t.Fatal("heartbeat before the deadline refused")
	}
	if _, ok := l.beginHeartbeat(now.Add(sec)); ok {
		t.Fatal("heartbeat sent at the deadline")
	}
}

func TestLeaseRenewRefusedAfterStopOrDeadline(t *testing.T) {
	now := time.Now()
	l := &lease{deadline: now.Add(sec), cancel: func() {}, timer: time.NewTimer(time.Hour)}
	if l.renew(now.Add(sec), now, time.Minute) {
		t.Fatal("renewed with an ack at the deadline")
	}
	l.stop(Killed, time.Time{})
	if l.renew(now, now, time.Minute) {
		t.Fatal("renewed after stop")
	}
}
