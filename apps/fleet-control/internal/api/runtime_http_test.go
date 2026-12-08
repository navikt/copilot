package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

const (
	runtimeID      = "55555555-5555-5555-5555-555555555555"
	otherRuntimeID = "66666666-6666-6666-6666-666666666666"
	// secondRuntimeID is allowlisted too, for team-b, and holds no lease.
	secondRuntimeID = "77777777-7777-7777-7777-777777777777"
)

func testRuntimeAuth(t *testing.T) *runtimeAuth {
	t.Helper()
	ra, err := newRuntimeAuth(testAuthz(t), runtimeID+"=team-a,"+secondRuntimeID+"=team-b", "")
	if err != nil || ra == nil {
		t.Fatalf("runtime auth: %v", err)
	}
	ra.wait = 0 // claims answer at once in tests
	return ra
}

func TestRuntimeAuthConfig(t *testing.T) {
	a := testAuthz(t)
	if ra, err := newRuntimeAuth(a, " , ", ""); err != nil || ra != nil {
		t.Errorf("unset allowlist must leave the routes off: %v %v", ra, err)
	}
	for _, ids := range []string{runtimeID, runtimeID + "=", runtimeID + "=team-a|", runtimeID + "=Team_A"} {
		if _, err := newRuntimeAuth(a, ids, ""); err == nil {
			t.Errorf("%q: a runtime without valid teams must be refused", ids)
		}
	}
	if _, err := newRuntimeAuth(a, gatewayID+"=team-a", ""); err == nil {
		t.Error("a runtime id equal to another caller must be refused")
	}
	for _, ttl := range []string{"5s", "1h", "sixty"} {
		if _, err := newRuntimeAuth(a, runtimeID+"=team-a", ttl); err == nil {
			t.Errorf("ttl %q: want error", ttl)
		}
	}
	if ra, err := newRuntimeAuth(a, runtimeID+"=team-a|team-b,"+otherRuntimeID+"=team-c", "90s"); err != nil || ra.ttl != 90*time.Second || len(ra.allow) != 2 || len(ra.allow[runtimeID]) != 2 {
		t.Errorf("valid config: %+v %v", ra, err)
	}
	if ra, _ := newRuntimeAuth(a, runtimeID+"=team-a", ""); ra.ttl != defaultLeaseTTL {
		t.Errorf("default ttl: %v", ra.ttl)
	}
}

func TestRuntimeGuardsFailClosed(t *testing.T) {
	srv := newServer() // no database
	h := srv.routes(testAuthz(t), "", nil, testRuntimeAuth(t))
	body := `{"claim_token":"aaaaaaaaaaaaaaaa"}`
	cases := map[string]struct {
		h    http.Handler
		tok  string
		want int
	}{
		"routes off":        {srv.routes(testAuthz(t), "", nil, nil), runtimeID, 404},
		"no token":          {h, "", 401},
		"user token":        {h, "user:" + runtimeID + ":A111111", 401},
		"inactive":          {h, "inactive", 401},
		"texas fails":       {h, "texas-500", 503},
		"azp not allowed":   {h, otherRuntimeID, 403},
		"gateway not here":  {h, gatewayID, 403},
		"wrong aud":         {h, `claims:{"idtyp":"app","azp":"` + runtimeID + `","aud":"other"}`, 401},
		"wrong iss":         {h, `claims:{"idtyp":"app","azp":"` + runtimeID + `","iss":"other"}`, 401},
		"no aud":            {h, `claims:{"idtyp":"app","azp":"` + runtimeID + `","aud":"omit"}`, 401},
		"no iss":            {h, `claims:{"idtyp":"app","azp":"` + runtimeID + `","iss":"omit"}`, 401},
		"database down":     {h, runtimeID, 503},
		"allowlisted works": {h, runtimeID, 503},
	}
	for name, c := range cases {
		if rec := do(t, c.h, http.MethodPost, "/runtime/v1/claim", c.tok, body); rec.Code != c.want {
			t.Errorf("%s: got %d, want %d (%s)", name, rec.Code, c.want, rec.Body)
		}
	}
}

// The long-poll must outlive ReadTimeout: it bounds reading the request, not
// the response.
func TestLongPollOutlivesReadTimeout(t *testing.T) {
	ctxErr := make(chan error, 1)
	hs := newHTTPServer("0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(600 * time.Millisecond)
		ctxErr <- r.Context().Err()
		_, _ = io.WriteString(w, "job")
	}))
	if hs.WriteTimeout != 0 && hs.WriteTimeout <= claimWait+5*time.Second {
		t.Fatalf("WriteTimeout %v would cut the claim long-poll", hs.WriteTimeout)
	}
	hs.ReadTimeout = 200 * time.Millisecond // stands in for 30 s
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = hs.Serve(ln) }()
	t.Cleanup(func() { _ = hs.Close() })
	resp, err := http.Post("http://"+ln.Addr().String(), "application/json", nil) //nolint:noctx // test
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, _ := io.ReadAll(resp.Body)
	if string(got) != "job" || <-ctxErr != nil {
		t.Errorf("long-poll cut: %q", got)
	}
}

func tok(i int) string { return fmt.Sprintf("claim-token-%04d", i) }

// stubRuntime is the runtime side of the contract, as fleet-runtime must
// implement it. The job's context ends on cancel, kill or 410, and on a local
// deadline that a timer enforces even while a heartbeat hangs. The deadline is
// the monotonic send time of the acked request plus lease_ttl_seconds; each
// heartbeat is bounded by the time left, and a late ack is ignored. sent is
// when the claim request was sent.
func stubRuntime(parent context.Context, sent time.Time, ttl, every time.Duration, heartbeat func(context.Context) (HeartbeatResponse, error)) context.Context {
	job, stop := context.WithCancel(parent)
	deadline := sent.Add(ttl)
	timer := time.AfterFunc(time.Until(deadline), stop) // independent of the heartbeat loop
	go func() {
		defer stop()
		defer timer.Stop()
		for {
			select {
			case <-job.Done():
				return
			case <-time.After(every):
			}
			sentAt := time.Now()
			hctx, cancel := context.WithDeadline(job, deadline)
			hb, err := heartbeat(hctx)
			cancel()
			if apiErr, ok := errors.AsType[*apiError](err); ok && apiErr.code == http.StatusGone {
				return
			}
			if err != nil || !time.Now().Before(deadline) {
				continue // no ack, or a late one: the deadline stays
			}
			if hb.Command != cmdContinue {
				return
			}
			deadline = sentAt.Add(time.Duration(hb.LeaseTTLSeconds) * time.Second)
			timer.Reset(time.Until(deadline))
		}
	}()
	return job
}

func TestStubRuntimeStopsWhileHeartbeatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var requestDeadline time.Time
		release := make(chan struct{})
		defer close(release)
		job := stubRuntime(t.Context(), start, 5*time.Second, 2*time.Second, func(ctx context.Context) (HeartbeatResponse, error) {
			requestDeadline, _ = ctx.Deadline()
			<-release // transport hangs despite cancellation
			return HeartbeatResponse{Command: cmdContinue, LeaseTTLSeconds: 60}, nil
		})
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if want := start.Add(5 * time.Second); !requestDeadline.Equal(want) {
			t.Errorf("heartbeat deadline = %v, want %v", requestDeadline, want)
		}
		if job.Err() == nil {
			t.Error("job kept running after the lease expired while the heartbeat hung")
		}
	})
}

func TestStubRuntimeAnchorsToSendTime(t *testing.T) {
	// The claim was sent 900 ms before the answer arrived: 1 s TTL leaves 100 ms.
	start := time.Now()
	job := stubRuntime(context.Background(), start.Add(-900*time.Millisecond), time.Second, time.Hour, nil)
	select {
	case <-job.Done():
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Errorf("deadline counted from receipt: %v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("job outlived its lease")
	}
}

func TestStubRuntimeIgnoresLateAck(t *testing.T) {
	start := time.Now()
	job := stubRuntime(context.Background(), start, 200*time.Millisecond, 10*time.Millisecond, func(context.Context) (HeartbeatResponse, error) {
		time.Sleep(300 * time.Millisecond) // the ack lands after the deadline
		return HeartbeatResponse{Command: cmdContinue, LeaseTTLSeconds: 60}, nil
	})
	time.Sleep(600 * time.Millisecond)
	if job.Err() == nil {
		t.Error("a late ack revived the job")
	}
}

func TestStubRuntimeAnchorsHeartbeatRenewalToSendTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		job := stubRuntime(t.Context(), time.Now(), 8*time.Second, time.Second, func(ctx context.Context) (HeartbeatResponse, error) {
			attempts++
			if attempts == 1 {
				time.Sleep(3 * time.Second)
				return HeartbeatResponse{Command: cmdContinue, LeaseTTLSeconds: 10}, nil
			}
			<-ctx.Done()
			return HeartbeatResponse{}, ctx.Err()
		})
		// Sent at +1s, received at +4s. The renewed lease ends at +11s.
		time.Sleep(11*time.Second - time.Nanosecond)
		synctest.Wait()
		if job.Err() != nil {
			t.Fatal("job stopped before the renewed lease expired")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if job.Err() == nil {
			t.Fatal("job outlived heartbeat send time plus remaining lease")
		}
	})
}

func TestStubRuntimeStopsOnHeartbeatGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		job := stubRuntime(t.Context(), time.Now(), time.Minute, time.Second, func(context.Context) (HeartbeatResponse, error) {
			attempts++
			return HeartbeatResponse{}, refuse(http.StatusGone, ReasonLeaseEnded, "lease ended")
		})
		time.Sleep(time.Second)
		synctest.Wait()
		if job.Err() == nil || attempts != 1 {
			t.Fatalf("after the first heartbeat: job error = %v, attempts = %d, want canceled after one attempt", job.Err(), attempts)
		}
	})
}

func TestStubRuntimeStopsWithoutHeartbeatAck(t *testing.T) {
	start := time.Now()
	job := stubRuntime(context.Background(), start, 300*time.Millisecond, 50*time.Millisecond, func(context.Context) (HeartbeatResponse, error) {
		return HeartbeatResponse{}, io.ErrUnexpectedEOF // fleet-control unreachable
	})
	select {
	case <-job.Done():
		if d := time.Since(start); d > time.Second {
			t.Errorf("stopped late: %v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("job kept running without a heartbeat ack")
	}
}

func TestStubRuntimeStopsOnKill(t *testing.T) {
	job := stubRuntime(context.Background(), time.Now(), time.Minute, 10*time.Millisecond, func(context.Context) (HeartbeatResponse, error) {
		return HeartbeatResponse{Command: cmdKill}, nil
	})
	select {
	case <-job.Done():
	case <-time.After(time.Second):
		t.Fatal("job kept running after kill")
	}
}

func TestSweepIntervalFromEnv(t *testing.T) {
	if d, err := sweepIntervalFromEnv(); err != nil || d != 15*time.Second {
		t.Errorf("default: %v %v", d, err)
	}
	for _, v := range []string{"500ms", "1h", "x"} {
		t.Setenv("FLEET_RUNTIME_SWEEP_INTERVAL", v)
		if _, err := sweepIntervalFromEnv(); err == nil {
			t.Errorf("%q: want error", v)
		}
	}
}

// New wires devPublish from the cluster name: only dev-* publishes without
// approval; prod, an unknown cluster and an empty value fail closed.
func TestNewSetsDevPublishFromCluster(t *testing.T) {
	for cluster, want := range map[string]bool{"dev-gcp": true, "prod-gcp": false, "": false, "staging-gcp": false} {
		a, err := New(Config{Cluster: cluster, OperatorTeam: "team-b"})
		if err != nil {
			t.Fatalf("New(%q): %v", cluster, err)
		}
		if a.srv.devPublish != want {
			t.Errorf("cluster %q: devPublish = %v, want %v", cluster, a.srv.devPublish, want)
		}
	}
}
