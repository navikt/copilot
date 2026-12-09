package worker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/navikt/copilot/fleet-runtime/internal/jobchannel"
)

// start runs w in the bubble; stop cancels it and returns Run's result.
func start(t *testing.T, w *Worker, getenv func(string) string) (stop func() error) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx, getenv) }()
	return func() error { cancel(); return <-done }
}

// once hands out one lease, then waits for a claim that never comes.
func once(l jobchannel.Lease) func(context.Context, int, string) (jobchannel.Lease, bool, error) {
	return func(ctx context.Context, n int, _ string) (jobchannel.Lease, bool, error) {
		if n == 1 {
			return l, true, nil
		}
		<-ctx.Done()
		return jobchannel.Lease{}, false, ctx.Err()
	}
}

func TestRunOffByDefault(t *testing.T) {
	for name, env := range map[string]string{"unset": "", "false": "false", "invalid": "maybe"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{claim: once(mkLease(30))}
				w := &Worker{Channel: f, Work: func(context.Context, jobchannel.Lease) error { t.Error("work ran"); return nil }}
				err := w.Run(t.Context(), func(k string) string {
					if k == "RUNTIME_ENABLED" {
						return env
					}
					return enabled(k)
				})
				if (err != nil) != (name == "invalid") || len(f.tokenList()) != 0 {
					t.Fatalf("err=%v claims=%d, want no claim", err, len(f.tokenList()))
				}
			})
		})
	}
}

func TestClaimTokenReusedOnlyAfterUnknownOutcome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		answers := []error{io.ErrUnexpectedEOF, &jobchannel.StatusError{Code: 503}, &jobchannel.StatusError{Code: 429}, nil, jobchannel.ErrGone, &jobchannel.StatusError{Code: 400}}
		f := &fake{claim: func(ctx context.Context, n int, _ string) (jobchannel.Lease, bool, error) {
			if n <= len(answers) {
				return jobchannel.Lease{}, false, answers[n-1] // nil is 204
			}
			<-ctx.Done()
			return jobchannel.Lease{}, false, ctx.Err()
		}}
		stop := start(t, &Worker{Channel: f, Work: nil}, enabled)
		time.Sleep(2 * time.Minute)
		_ = stop()
		tk := f.tokenList()
		if len(tk) < 6 {
			t.Fatalf("%d claims", len(tk))
		}
		if tk[0] != tk[1] || tk[1] != tk[2] {
			t.Errorf("token changed after an unknown outcome: %v", tk[:3])
		}
		seen := map[string]bool{}
		for _, x := range tk {
			if !jobchannel.ValidClaimToken(x) {
				t.Errorf("invalid token %q", x)
			}
			seen[x] = true
		}
		if len(seen) != 4 { // one shared by the first three, then a fresh one after 204, 410, 400
			t.Errorf("tokens %v: a definite answer must not leave the token for reuse", tk[:6])
		}
	})
}

func TestNoSecondClaimWhileJobRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: once(mkLease(30))}
		w := &Worker{Channel: f, Work: func(ctx context.Context, _ jobchannel.Lease) error {
			time.Sleep(20 * time.Second)
			return nil
		}}
		stop := start(t, w, enabled)
		time.Sleep(10 * time.Second)
		if n := len(f.tokenList()); n != 1 {
			t.Errorf("%d claims while a job runs, want 1", n)
		}
		if err := w.Run(t.Context(), enabled); !errors.Is(err, ErrRunning) {
			t.Errorf("second Run = %v, want ErrRunning", err)
		}
		time.Sleep(15 * time.Second)
		if n := len(f.tokenList()); n != 2 {
			t.Errorf("%d claims after the job ended, want 2", n)
		}
		_ = stop()
	})
}

func TestServerClockIsNotUsed(t *testing.T) {
	for name, expires := range map[string]time.Time{
		"expiry in the past":   time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		"expiry in the future": time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := mkLease(10)
				l.LeaseExpiresAt = expires
				f := &fake{claim: once(l), hb: func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
					return jobchannel.HeartbeatResponse{}, io.ErrUnexpectedEOF
				}}
				var ended time.Duration
				t0 := time.Now()
				w := &Worker{Channel: f, Work: func(ctx context.Context, _ jobchannel.Lease) error {
					<-ctx.Done()
					ended = time.Since(t0)
					return nil
				}}
				stop := start(t, w, enabled)
				time.Sleep(time.Minute)
				_ = stop()
				if ended != 10*time.Second {
					t.Fatalf("job ran %v, want exactly the 10 s TTL", ended)
				}
			})
		})
	}
}

func TestClaimRetriesBackOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: func(context.Context, int, string) (jobchannel.Lease, bool, error) {
			return jobchannel.Lease{}, false, &jobchannel.StatusError{Code: 503}
		}}
		stop := start(t, &Worker{Channel: f}, enabled)
		time.Sleep(time.Minute)
		_ = stop()
		at := f.claimTimes()
		if len(at) < 6 || len(at) > 8 {
			t.Errorf("%d claims in a minute of failures, want 6 to 8", len(at))
		}
		for i := 1; i < len(at); i++ {
			d := time.Second << min(i-1, 5)
			if gap := at[i].Sub(at[i-1]); gap < min(d, 30*time.Second)/2 {
				t.Errorf("gap %d = %v, want at least half of %v", i, gap, d)
			}
		}
	})
}

func TestEmptyClaimsAreSpaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: func(context.Context, int, string) (jobchannel.Lease, bool, error) {
			return jobchannel.Lease{}, false, nil
		}}
		stop := start(t, &Worker{Channel: f}, enabled)
		time.Sleep(10 * time.Second)
		_ = stop()
		if n := len(f.tokenList()); n > 11 {
			t.Errorf("%d empty claims in 10 s, want at most 11", n)
		}
	})
}

func TestBackoffBounds(t *testing.T) {
	w := &Worker{backoffBase: time.Second, backoffMax: 30 * time.Second}
	for n := 1; n <= 100; n++ {
		d := w.backoff(n)
		if d <= 0 || d > 30*time.Second || d < min(time.Second<<min(n-1, 20), 30*time.Second)/2 {
			t.Fatalf("backoff(%d) = %v", n, d)
		}
	}
}

func TestReportsByOutcome(t *testing.T) {
	boom := errors.New("boom")
	cmd := func(c string) func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
		return func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
			return jobchannel.HeartbeatResponse{Command: c, LeaseTTLSeconds: 20}, nil
		}
	}
	gone := func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
		return jobchannel.HeartbeatResponse{}, jobchannel.ErrGone
	}
	// slow outlasts the first heartbeat (a third of the 30 s lease), so its ref is checked too.
	slow := func(err error) WorkFunc {
		return func(context.Context, jobchannel.Lease) error { time.Sleep(15 * time.Second); return err }
	}
	hang := func(ctx context.Context, _ jobchannel.Lease) error { <-ctx.Done(); return ctx.Err() }
	for name, tc := range map[string]struct {
		work WorkFunc
		hb   func(context.Context, int) (jobchannel.HeartbeatResponse, error)
		want []finish
	}{
		"success":    {slow(nil), nil, []finish{{"Completed", "complete"}}},
		"work error": {slow(boom), nil, []finish{{"HarnessError", "fail"}}},
		"cancel":     {hang, cmd(jobchannel.CmdCancel), []finish{{"Interrupted", "fail"}}},
		"kill":       {hang, cmd(jobchannel.CmdKill), nil},
		"gone":       {hang, gone, nil},
		"lease lapsed": {hang, func(context.Context, int) (jobchannel.HeartbeatResponse, error) {
			return jobchannel.HeartbeatResponse{}, io.ErrUnexpectedEOF
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{claim: once(mkLease(30)), hb: tc.hb}
				stop := start(t, &Worker{Channel: f, Work: tc.work}, enabled)
				time.Sleep(2 * time.Minute)
				_ = stop()
				got := f.finished()
				if len(got) != len(tc.want) || (len(got) == 1 && got[0] != tc.want[0]) {
					t.Fatalf("reported %v, want %v", got, tc.want)
				}
				ops := []string{"heartbeat"}
				if len(tc.want) == 1 {
					ops = append(ops, tc.want[0].op)
				}
				f.checkRefs(t, ops...)
			})
		})
	}
}

func TestShutdownReportsWhileLeaseHeld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: once(mkLease(30))}
		w := &Worker{Channel: f, Work: func(ctx context.Context, _ jobchannel.Lease) error { <-ctx.Done(); return ctx.Err() }}
		stop := start(t, w, enabled)
		time.Sleep(2 * time.Second)
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		if got := f.finished(); len(got) != 1 || got[0] != (finish{"Interrupted", "fail"}) {
			t.Fatalf("reported %v", got)
		}
	})
}

func TestReportRetries(t *testing.T) {
	unavailable := &jobchannel.StatusError{Code: 503}
	ok := func(context.Context, jobchannel.Lease) error { return nil }
	for name, tc := range map[string]struct {
		err       func(int) error
		wantTries func(int) bool
		wantDone  int
	}{
		"5xx then success": {func(n int) error {
			if n < 3 {
				return unavailable
			}
			return nil
		}, func(n int) bool { return n == 3 }, 1},
		"401 may not have landed": {func(n int) error {
			if n < 2 {
				return &jobchannel.StatusError{Code: 401}
			}
			return nil
		}, func(n int) bool { return n == 2 }, 1},
		"429 may not have landed": {func(n int) error {
			if n < 2 {
				return &jobchannel.StatusError{Code: 429}
			}
			return nil
		}, func(n int) bool { return n == 2 }, 1},
		"408 may not have landed": {func(n int) error {
			if n < 2 {
				return &jobchannel.StatusError{Code: 408}
			}
			return nil
		}, func(n int) bool { return n == 2 }, 1},
		"410 is final":         {func(int) error { return jobchannel.ErrGone }, func(n int) bool { return n == 1 }, 0},
		"400 is final":         {func(int) error { return &jobchannel.StatusError{Code: 400} }, func(n int) bool { return n == 1 }, 0},
		"gives up at deadline": {func(int) error { return unavailable }, func(n int) bool { return n >= 3 && n <= 12 }, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{claim: once(mkLease(10)), complete: func(_ context.Context, n int) error { return tc.err(n) }}
				t0 := time.Now()
				stop := start(t, &Worker{Channel: f, Work: ok}, enabled)
				time.Sleep(time.Minute)
				_ = stop()
				if !tc.wantTries(f.tries()) || len(f.finished()) != tc.wantDone {
					t.Errorf("tries=%d done=%d", f.tries(), len(f.finished()))
				}
				f.checkRefs(t, "complete")
				for _, at := range f.finishTimes() {
					if !at.Before(t0.Add(10 * time.Second)) {
						t.Errorf("result sent at +%v, after the lease ended", at.Sub(t0))
					}
				}
			})
		})
	}
}

func TestOlderServerAnswerIsNotRun(t *testing.T) {
	bad := map[string]jobchannel.Lease{
		"no ttl":         {Ref: jobchannel.Ref{RunUID: rid, LeaseID: lid}},
		"bad lease id":   {Ref: jobchannel.Ref{RunUID: rid, LeaseID: "ABC"}, LeaseTTLSeconds: 30},
		"negative ttl":   {Ref: jobchannel.Ref{RunUID: rid, LeaseID: lid}, LeaseTTLSeconds: -5},
		"uppercase uuid": {Ref: jobchannel.Ref{RunUID: rid, LeaseID: "72F128BF-B0E6-4337-8FA5-14A2A796768A"}, LeaseTTLSeconds: 30},
		"no run uid":     {Ref: jobchannel.Ref{LeaseID: lid}, LeaseTTLSeconds: 30},
	}
	for name, l := range bad {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{claim: func(context.Context, int, string) (jobchannel.Lease, bool, error) { return l, true, nil }}
				w := &Worker{Channel: f, Work: func(context.Context, jobchannel.Lease) error { t.Error("work ran"); return nil }}
				stop := start(t, w, enabled)
				time.Sleep(time.Minute)
				_ = stop()
				if len(f.hbTimes()) != 0 || len(f.finished()) != 0 {
					t.Errorf("heartbeats=%d results=%v", len(f.hbTimes()), f.finished())
				}
				// Not a definite answer: the same token comes back, with backoff and no claim storm.
				tk := f.tokenList()
				if len(tk) < 5 || len(tk) > 9 || tk[0] != tk[len(tk)-1] {
					t.Errorf("%d claims, tokens %v: want backoff and one reused token", len(tk), tk)
				}
			})
		})
	}
}

func TestStuckWorkStopsClaiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		f := &fake{claim: once(mkLease(5))}
		w := &Worker{Channel: f, Work: func(context.Context, jobchannel.Lease) error { <-release; return nil }}
		stop := start(t, w, enabled)
		time.Sleep(time.Minute)
		if err := stop(); !errors.Is(err, ErrWorkStuck) {
			t.Errorf("Run = %v, want ErrWorkStuck", err)
		}
		if len(f.tokenList()) != 1 || len(f.finished()) != 0 {
			t.Errorf("claims=%d results=%v after stuck work", len(f.tokenList()), f.finished())
		}
		close(release)
	})
}

func TestStuckWorkerCannotRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		f := &fake{claim: once(mkLease(5))}
		w := &Worker{Channel: f, Work: func(context.Context, jobchannel.Lease) error { <-release; return nil }}
		stop := start(t, w, enabled)
		time.Sleep(time.Minute)
		if err := stop(); !errors.Is(err, ErrWorkStuck) {
			t.Fatalf("Run = %v", err)
		}
		if err := w.Run(t.Context(), enabled); !errors.Is(err, ErrRunning) {
			t.Errorf("second Run = %v, want ErrRunning while the old work may still run", err)
		}
		if len(f.tokenList()) != 1 {
			t.Errorf("%d claims", len(f.tokenList()))
		}
		close(release)
	})
}

func TestClaimTokenRotatesAfterSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: func(ctx context.Context, n int, _ string) (jobchannel.Lease, bool, error) {
			if n <= 2 {
				return mkLease(30), true, nil
			}
			<-ctx.Done()
			return jobchannel.Lease{}, false, ctx.Err()
		}}
		stop := start(t, &Worker{Channel: f, Work: func(context.Context, jobchannel.Lease) error { return nil }}, enabled)
		time.Sleep(time.Minute)
		_ = stop()
		if tk := f.tokenList(); len(tk) < 2 || tk[0] == tk[1] {
			t.Fatalf("tokens %v: a claim that succeeded must not be repeated", tk)
		}
	})
}

func TestClaimWithUntrustedTTLIsNotRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: once(mkLease(3600))}
		w := &Worker{Channel: f, Work: func(context.Context, jobchannel.Lease) error { t.Error("work ran"); return nil }}
		stop := start(t, w, enabled)
		time.Sleep(10 * time.Second)
		_ = stop()
	})
}

func TestErrKindHasNoServerText(t *testing.T) {
	for err, want := range map[error]string{
		&jobchannel.StatusError{Code: 503}:                   "http 503",
		jobchannel.ErrGone:                                   "gone",
		context.DeadlineExceeded:                             "timeout",
		errors.New(`parsing time "secret-from-server": bad`): "error",
		&time.ParseError{Value: "secret-from-server"}:        "error",
	} {
		if got := errKind(err); got != want {
			t.Errorf("errKind(%v) = %q, want %q", err, got, want)
		}
	}
}

func TestClaimFailureLogHasNoServerText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		f := &fake{claim: func(context.Context, int, string) (jobchannel.Lease, bool, error) {
			return jobchannel.Lease{}, false, &time.ParseError{Value: "secret-from-server"}
		}}
		stop := start(t, &Worker{Channel: f, Logger: slog.New(slog.NewTextHandler(&buf, nil))}, enabled)
		time.Sleep(5 * time.Second)
		_ = stop()
		if !strings.Contains(buf.String(), "claim failed") || strings.Contains(buf.String(), "secret-from-server") {
			t.Fatalf("log: %s", buf.String())
		}
	})
}

func TestWorkerHeartbeatPaceFollowsRenewedTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Claimed with 3 s: the first heartbeat is at 1 s and renews to 60 s, then the pause is 20 s.
		f := &fake{claim: once(mkLease(3))}
		w := &Worker{Channel: f, Work: func(ctx context.Context, _ jobchannel.Lease) error { <-ctx.Done(); return nil }}
		stop := start(t, w, enabled)
		time.Sleep(50 * time.Second)
		_ = stop()
		if n := len(f.hbTimes()); n < 2 || n > 4 {
			t.Fatalf("%d heartbeats in 50 s, want 3", n)
		}
	})
}

func TestShutdownBoundsReportRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: once(mkLease(600)), fail: func(context.Context, int) error { return &jobchannel.StatusError{Code: 503} }}
		w := &Worker{Channel: f, Work: func(ctx context.Context, _ jobchannel.Lease) error { <-ctx.Done(); return ctx.Err() }}
		stop := start(t, w, enabled)
		time.Sleep(2 * time.Second)
		t0 := time.Now()
		_ = stop()
		if d := time.Since(t0); d > 6*time.Second {
			t.Fatalf("shutdown took %v with the server down, want about the 5 s grace", d)
		}
	})
}

func TestReportAttemptsAreBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: once(mkLease(60)), complete: func(ctx context.Context, n int) error {
			if n == 1 {
				<-ctx.Done() // a blackholed socket
				return ctx.Err()
			}
			return nil
		}}
		stop := start(t, &Worker{Channel: f, Work: func(context.Context, jobchannel.Lease) error { return nil }}, enabled)
		time.Sleep(time.Minute)
		_ = stop()
		if got := f.finished(); len(got) != 1 {
			t.Fatalf("results %v: one hung attempt must not use up the whole lease", got)
		}
	})
}

func TestShutdownDuringReportGetsTheGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: once(mkLease(600)), complete: func(context.Context, int) error { return &jobchannel.StatusError{Code: 503} }}
		stop := start(t, &Worker{Channel: f, Work: func(context.Context, jobchannel.Lease) error { return nil }}, enabled)
		time.Sleep(2 * time.Second) // the report is retrying
		t0 := time.Now()
		_ = stop()
		if d := time.Since(t0); d != 5*time.Second {
			t.Fatalf("shutdown took %v during the report, want the 5 s grace", d)
		}
	})
}

func TestClaimAnsweredAfterShutdownIsNotRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: func(ctx context.Context, n int, _ string) (jobchannel.Lease, bool, error) {
			<-ctx.Done()
			time.Sleep(6 * time.Second) // the answer arrives after the grace
			return mkLease(600), true, nil
		}}
		var ran atomic.Bool
		w := &Worker{Channel: f, Work: func(context.Context, jobchannel.Lease) error { ran.Store(true); return nil }}
		stop := start(t, w, enabled)
		time.Sleep(time.Second)
		t0 := time.Now()
		_ = stop()
		if d := time.Since(t0); ran.Load() || d != 6*time.Second || f.tries() != 0 {
			t.Fatalf("work ran: %v, shutdown took %v, %d report attempts; want no work and no grace beyond the claim", ran.Load(), d, f.tries())
		}
	})
}

func TestShutdownDuringClaimIsNotLoggedAsFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		stop := start(t, &Worker{Channel: &fake{}, Logger: slog.New(slog.NewTextHandler(&buf, nil))}, enabled)
		time.Sleep(time.Second)
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(buf.String(), "claim failed") {
			t.Fatalf("shutdown logged as a failed claim: %s", buf.String())
		}
	})
}

func TestShutdownGraceIsSharedByWorkAndReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{claim: once(mkLease(600)), fail: func(context.Context, int) error { return &jobchannel.StatusError{Code: 503} }}
		w := &Worker{Channel: f, Work: func(ctx context.Context, _ jobchannel.Lease) error {
			<-ctx.Done()
			time.Sleep(4 * time.Second) // cleanup that uses most of the grace
			return ctx.Err()
		}}
		stop := start(t, w, enabled)
		time.Sleep(2 * time.Second)
		t0 := time.Now()
		_ = stop()
		if d := time.Since(t0); d > 6*time.Second {
			t.Fatalf("shutdown took %v, want one 5 s grace in total", d)
		}
	})
}

// A shutdown callback from one Run must not share state with the next Run;
// go test -race flags it when it does. The report ends on its own answer, not
// on the callback, so nothing orders the callback before the next Run.
func TestRunAfterShutdownSharesNoState(t *testing.T) {
	for range 200 {
		reporting, answer := make(chan struct{}), make(chan struct{})
		f := &fake{claim: once(mkLease(600)), fail: func(context.Context, int) error {
			close(reporting)
			<-answer
			return jobchannel.ErrGone
		}}
		w := &Worker{Channel: f, Work: func(context.Context, jobchannel.Lease) error { return errors.New("boom") }}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- w.Run(ctx, enabled) }()
		<-reporting
		cancel()
		close(answer)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if err := w.Run(ctx, enabled); err != nil {
			t.Fatal(err)
		}
	}
}
