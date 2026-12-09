package jobchannel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	lid = "72f128bf-b0e6-4337-8fa5-14a2a796768a"
	rid = "0b9f3d1e-5c2a-4e7b-9d10-3a6f8e2c4b71"
)

var ref = Ref{RunUID: rid, LeaseID: lid}

type seen struct {
	path, auth, ctype string
	body              map[string]string
}

func server(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) (*HTTP, func() []seen) {
	t.Helper()
	var mu sync.Mutex
	var reqs []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		reqs = append(reqs, seen{r.Method + " " + r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), body})
		mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := NewHTTP(srv.URL, func(context.Context) (string, error) { return "tok-1", nil }, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return c, func() []seen { mu.Lock(); defer mu.Unlock(); return append([]seen(nil), reqs...) }
}

func status(code int) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}

const leaseJSON = `{"lease_id":"` + lid + `","run_uid":"` + rid + `","lease_ttl_seconds":59,"lease_expires_at":"2026-12-04T10:01:00Z","session_uid":"s-1","namespace":"team-a","profile":{"namespace":"team-a","name":"p","generation":2},"message":{"text":"hi"},"added_by_newer_server":true}`

func TestClaim(t *testing.T) {
	c, got := server(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, leaseJSON) })
	l, ok, err := c.Claim(t.Context(), "claim-token-0001")
	if err != nil || !ok || l.LeaseID != lid || l.LeaseTTLSeconds != 59 || l.RunUID != rid || l.Namespace != "team-a" || l.Profile.Generation != 2 || string(l.Message) != `{"text":"hi"}` {
		t.Fatalf("lease %+v ok=%v err=%v", l, ok, err)
	}
	r := got()[0]
	if r.path != "POST /runtime/v1/claim" || r.auth != "Bearer tok-1" || r.ctype != "application/json" || r.body["claim_token"] != "claim-token-0001" {
		t.Errorf("request %+v", r)
	}
}

func TestClaimStatuses(t *testing.T) {
	for name, tc := range map[string]struct {
		code    int
		body    string
		ok      bool
		wantErr func(error) bool
	}{
		"204 no job": {204, "", false, func(e error) bool { return e == nil }},
		"410 gone":   {410, "no", false, func(e error) bool { return errors.Is(e, ErrGone) }},
		"401": {401, "secret detail", false, func(e error) bool {
			se, ok := errors.AsType[*StatusError](e)
			return ok && se.Code == 401 && !strings.Contains(e.Error(), "secret")
		}},
		"503":          {503, "", false, func(e error) bool { se, ok := errors.AsType[*StatusError](e); return ok && se.Code == 503 }},
		"no ttl":       {200, `{"lease_id":"` + lid + `","run_uid":"` + rid + `"}`, false, func(e error) bool { return e != nil }},
		"bad lease id": {200, `{"lease_id":"x","lease_ttl_seconds":5}`, false, func(e error) bool { return e != nil }},
		"not json":     {200, `<html>`, false, func(e error) bool { return e != nil }},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := server(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			})
			_, ok, err := c.Claim(t.Context(), "claim-token-0001")
			if ok != tc.ok || !tc.wantErr(err) {
				t.Fatalf("ok=%v err=%v", ok, err)
			}
		})
	}
}

func TestClaimRejectsBadTokenWithoutRequest(t *testing.T) {
	c, got := server(t, status(204))
	for _, tok := range []string{"", "short", strings.Repeat("a", 129), "claim token 00001", "claim-token-0001\n"} {
		if _, _, err := c.Claim(t.Context(), tok); err == nil {
			t.Errorf("token %q accepted", tok)
		}
	}
	if n := len(got()); n != 0 {
		t.Errorf("%d requests sent", n)
	}
}

func TestResponseSizeIsBounded(t *testing.T) {
	// Valid JSON padded past 1 MiB: only the size check, not the decoder, can refuse it.
	c, _ := server(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, leaseJSON+strings.Repeat(" ", maxBody))
	})
	if _, ok, err := c.Claim(t.Context(), "claim-token-0001"); ok || err == nil {
		t.Fatalf("ok=%v err=%v, want an error for a response over 1 MiB", ok, err)
	}
}

func TestHeartbeat(t *testing.T) {
	c, got := server(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"command":"cancel","lease_ttl_seconds":59,"lease_expires_at":"2026-12-04T10:01:40Z","x":1}`)
	})
	hb, err := c.Heartbeat(t.Context(), ref)
	if err != nil || hb.Command != CmdCancel || hb.LeaseTTLSeconds != 59 {
		t.Fatalf("%+v %v", hb, err)
	}
	if r := got()[0]; r.path != "POST /runtime/v1/heartbeat" || r.body["lease_id"] != lid || r.body["run_uid"] != rid || r.auth != "Bearer tok-1" {
		t.Errorf("request %+v", r)
	}
	if _, err := c.Heartbeat(t.Context(), Ref{rid, "nope"}); err == nil {
		t.Error("bad lease id sent")
	}
}

func TestHeartbeatGoneAndErrors(t *testing.T) {
	for code, want := range map[int]func(error) bool{
		410: func(e error) bool { return errors.Is(e, ErrGone) },
		404: func(e error) bool { se, ok := errors.AsType[*StatusError](e); return ok && se.Code == 404 },
		500: func(e error) bool { se, ok := errors.AsType[*StatusError](e); return ok && se.Code == 500 },
	} {
		c, _ := server(t, status(code))
		if _, err := c.Heartbeat(t.Context(), ref); !want(err) {
			t.Errorf("%d: %v", code, err)
		}
	}
}

func TestHeartbeatHonoursContext(t *testing.T) {
	release := make(chan struct{})
	c, _ := server(t, func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.Heartbeat(ctx, ref); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err=%v after %v, want a prompt deadline error", err, time.Since(start))
	}
}

func TestFinish(t *testing.T) {
	c, got := server(t, status(204))
	if err := c.Complete(t.Context(), ref, "Completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Fail(t.Context(), ref, "HarnessError", "status only"); err != nil {
		t.Fatal(err)
	}
	r := got()
	if r[0].path != "POST /runtime/v1/complete" || r[0].body["reason"] != "Completed" || r[0].body["lease_id"] != lid || r[0].body["run_uid"] != rid {
		t.Errorf("complete %+v", r[0])
	}
	if _, has := r[0].body["message"]; has {
		t.Error("empty message sent")
	}
	if r[1].path != "POST /runtime/v1/fail" || r[1].body["message"] != "status only" {
		t.Errorf("fail %+v", r[1])
	}
}

func TestFinishValidatesBeforeSending(t *testing.T) {
	c, got := server(t, status(204))
	type args struct {
		ref             Ref
		reason, message string
	}
	for name, a := range map[string]args{
		"snake reason": {ref, "work_failed", ""},
		"empty reason": {ref, "", ""},
		"long reason":  {ref, strings.Repeat("a", 65), ""},
		"long message": {ref, "Completed", strings.Repeat("a", 501)},
		"bad lease":    {Ref{rid, "x"}, "Completed", ""},
		"no run uid":   {Ref{LeaseID: lid}, "Completed", ""},
	} {
		if err := c.Complete(t.Context(), a.ref, a.reason, a.message); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := c.Complete(t.Context(), ref, "Completed", strings.Repeat("a", 500)); err != nil {
		t.Errorf("500 byte message refused: %v", err)
	}
	if n := len(got()); n != 1 {
		t.Errorf("%d requests, want only the valid one", n)
	}
}

func TestFinishNeedsNoContent(t *testing.T) {
	c, _ := server(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") }) // 200
	if se, ok := errors.AsType[*StatusError](c.Complete(t.Context(), ref, "Completed", "")); !ok || se.Code != 200 {
		t.Fatal("a 200 was taken as an accepted result")
	}
}

func TestFinishGoneAndOtherStatus(t *testing.T) {
	c, _ := server(t, status(410))
	if err := c.Complete(t.Context(), ref, "Completed", ""); !errors.Is(err, ErrGone) {
		t.Errorf("410: %v", err)
	}
	c, _ = server(t, status(503))
	if se, ok := errors.AsType[*StatusError](c.Fail(t.Context(), ref, "HarnessError", "")); !ok || se.Code != 503 {
		t.Error("503 not a StatusError")
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var hit bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer other.Close()
	c, _ := server(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})
	_, ok, err := c.Claim(t.Context(), "claim-token-0001")
	if hit || ok || err == nil {
		t.Fatalf("hit=%v ok=%v err=%v: the bearer token followed a redirect", hit, ok, err)
	}
}

func TestTokenErrorSendsNothing(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { n++ }))
	defer srv.Close()
	c, _ := NewHTTP(srv.URL, func(context.Context) (string, error) { return "", errors.New("no token") }, nil)
	if _, err := c.Heartbeat(t.Context(), ref); err == nil || n != 0 {
		t.Fatalf("err=%v requests=%d", err, n)
	}
}

func TestNewHTTPBaseURL(t *testing.T) {
	ts := func(context.Context) (string, error) { return "t", nil }
	for u, ok := range map[string]bool{
		"https://fleet.example.nav.no":     true,
		"http://127.0.0.1:8080":            true,
		"http://[::1]:8080":                true,
		"http://fleet.example.nav.no":      false,
		"http://localhost:8080":            false, // a name can resolve elsewhere
		"http://10.0.0.1:8080":             false,
		"ftp://127.0.0.1":                  false,
		"https://user:pw@fleet.example.no": false,
		"https://fleet.example.no?x=1":     false,
		"https://fleet.example.no#":        false,
		"https://fleet.example.no#x":       false,
		"https://:443":                     false,
		"https://fleet.example.no?":        false,
		"":                                 false,
		"https://":                         false,
	} {
		if _, err := NewHTTP(u, ts, nil); (err == nil) != ok {
			t.Errorf("%q: err=%v, want ok=%v", u, err, ok)
		}
	}
	if _, err := NewHTTP("https://x.example.no", nil, nil); err == nil {
		t.Error("nil token source accepted")
	}
}

func TestCheckLease(t *testing.T) {
	if CheckLease(Lease{Ref: ref, LeaseTTLSeconds: 1}) != nil {
		t.Error("valid lease refused")
	}
	for _, l := range []Lease{{Ref: ref, LeaseTTLSeconds: MaxTTLSeconds + 1}, {Ref: ref}, {Ref: ref, LeaseTTLSeconds: -1}, {Ref: Ref{rid, strings.ToUpper(lid)}, LeaseTTLSeconds: 1}, {LeaseTTLSeconds: 1}} {
		if CheckLease(l) == nil {
			t.Errorf("%+v accepted", l)
		}
	}
}

func TestTTLInRange(t *testing.T) {
	for sec, want := range map[int]bool{-1: false, 0: true, 1: true, MaxTTLSeconds: true, MaxTTLSeconds + 1: false} {
		if TTLInRange(sec) != want {
			t.Errorf("TTLInRange(%d) = %v", sec, !want)
		}
	}
}

func TestClaimHasItsOwnTimeout(t *testing.T) {
	release := make(chan struct{})
	c, _ := server(t, func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	c.claimTimeout = 50 * time.Millisecond
	start := time.Now()
	if _, _, err := c.Claim(t.Context(), "claim-token-0001"); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err=%v after %v, want the claim to time out on its own", err, time.Since(start))
	}
}

func TestUnusableTokenSendsNothing(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { n++ }))
	defer srv.Close()
	for _, tok := range []string{"", " ", "a b", "a\nb", "\u00a0"} {
		c, _ := NewHTTP(srv.URL, func(context.Context) (string, error) { return tok, nil }, nil)
		if _, err := c.Heartbeat(t.Context(), ref); err == nil {
			t.Errorf("token %q sent", tok)
		}
	}
	if n != 0 {
		t.Errorf("%d requests", n)
	}
}
