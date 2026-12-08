package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-gateway-runtime/internal/vertexproxy"
)

const (
	profileID = "55555555-5555-4555-8555-555555555555"
	m2mToken  = "m2m-for-fleet-control"
)

// fakeNais plays Texas, fleet-control's lease lookup, the GKE metadata server and IAM Credentials.
type fakeNais struct {
	srv                         *httptest.Server
	leaseStatus                 atomic.Int32
	leaseID                     atomic.Value // string
	team                        atomic.Value // string
	rawLease                    atomic.Value // string: lease answer body as is, when set
	leaseGate                   atomic.Value // chan struct{}: when set, the next lookup reads its status, then waits here
	command                     atomic.Value // string
	bare                        atomic.Bool  // answer like the guard or the mux, not the handler
	leaseJob                    atomic.Int64
	leaseTTL                    atomic.Int64
	leaseDelay                  atomic.Int64 // nanoseconds before the lease answer
	providers                   atomic.Value // string: last bad identity_provider, if any
	introspect                  atomic.Value // string: JSON answer
	lookups, metaHits, iamHits  atomic.Int32
	gateHeld                    chan struct{}
	lastTarget, lastLeaseBearer atomic.Value
	iamExpiry                   atomic.Value // time.Time
	budget                      fakeLedger
}

// fakeLedger plays fleet-control's budget endpoint: a cap per job, reservations counted once by ID.
type fakeLedger struct {
	mu     sync.Mutex
	used   map[string]int64          // job
	rows   map[string]map[string]any // reservation ID: request
	fail   []int                     // statuses to answer before the real one
	calls  []map[string]any
	bearer string
}

func (l *fakeLedger) serve(w http.ResponseWriter, r *http.Request, job string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	l.calls = append(l.calls, in)
	l.bearer = r.Header.Get("Authorization")
	if len(l.fail) > 0 {
		st := l.fail[0]
		l.fail = l.fail[1:]
		w.WriteHeader(st)
		_, _ = io.WriteString(w, `{"code":"forbidden"}`) // a JSON code that is not budget_exceeded
		return
	}
	id, _ := in["reservation_id"].(string)
	amount := int64(in["amount_micro_usd"].(float64))
	if l.used == nil {
		l.used, l.rows = map[string]int64{}, map[string]map[string]any{}
	}
	switch in["op"] {
	case "reserve":
		if l.used[job]+amount > 5_000_000 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":"budget_exceeded"}`)
			return
		}
		l.rows[id] = in
		l.used[job] += amount
	case "settle", "release":
		row := l.rows[id]
		if row != nil && row["closed"] != nil && row["closed"] == fmt.Sprint(in["op"], amount) {
			break // the same close again is a no-op, as in fleet-control
		}
		if row == nil || row["closed"] != nil {
			w.WriteHeader(http.StatusConflict)
			return
		}
		row["closed"] = fmt.Sprint(in["op"], amount)
		l.used[job] += amount - int64(row["amount_micro_usd"].(float64))
	}
	_, _ = io.WriteString(w, `{}`)
}

func newFakeNais(t *testing.T) *fakeNais {
	t.Helper()
	f := &fakeNais{}
	f.leaseStatus.Store(200)
	f.gateHeld = make(chan struct{})
	f.leaseID.Store("lease-1")
	f.team.Store("copilot")
	f.command.Store("continue")
	f.leaseJob.Store(42)
	f.leaseTTL.Store(60)
	f.providers.Store("")
	f.introspect.Store(`{"active":true,"iss":"iss","aud":"aud","azp":"` + profileID + `","idtyp":"app","roles":["vertex.invoke"],"exp":4102444800}`)
	f.iamExpiry.Store(time.Now().Add(15 * time.Minute))
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/introspect":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["identity_provider"] != "entra_id" {
				f.providers.Store(in["identity_provider"])
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, f.introspect.Load().(string))
		case "/token":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["identity_provider"] != "entra_id" {
				f.providers.Store(in["identity_provider"])
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.lastTarget.Store(in["target"])
			_, _ = io.WriteString(w, `{"access_token":"`+m2mToken+`","expires_in":3600}`)
		case "/internal/v1/runtime/leases":
			f.lookups.Add(1)
			f.lastLeaseBearer.Store(r.Header.Get("Authorization"))
			if gate, _ := f.leaseGate.Swap((chan struct{})(nil)).(chan struct{}); gate != nil {
				st := f.leaseStatus.Load()
				close(f.gateHeld)
				<-gate
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(int(st))
				return
			}
			if d := time.Duration(f.leaseDelay.Load()); d > 0 {
				select {
				case <-time.After(d):
				case <-r.Context().Done():
					return
				}
			}
			if f.bare.Load() {
				if f.leaseStatus.Load() == 401 {
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				}
			} else {
				w.Header().Set("Cache-Control", "no-store")
			}
			if st := int(f.leaseStatus.Load()); st != 200 {
				w.WriteHeader(st)
				return
			}
			if raw, _ := f.rawLease.Load().(string); raw != "" {
				_, _ = io.WriteString(w, raw)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"job_id": f.leaseJob.Load(), "team": f.team.Load(), "lease_id": f.leaseID.Load(), "lease_ttl_seconds": f.leaseTTL.Load(), "command": f.command.Load()})
		case "/internal/v1/runtime/leases/42/budget":
			f.budget.serve(w, r, "42")
		case "/meta":
			f.metaHits.Add(1)
			if r.Header.Get("Metadata-Flavor") != "Google" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"pod-token","expires_in":3600}`)
		case "/iam":
			f.iamHits.Add(1)
			if r.Header.Get("Authorization") != "Bearer pod-token" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "sa-token", "expireTime": f.iamExpiry.Load().(time.Time)})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeNais) seams() seams {
	return seams{client: f.srv.Client(), fleetControl: f.srv.URL, metadata: f.srv.URL + "/meta", iamCredential: f.srv.URL + "/iam"}
}

func (f *fakeNais) env(extra map[string]string) func(string) string {
	m := map[string]string{
		"NAIS_CLUSTER_NAME": "dev-gcp", "FLEET_VERTEX_PRICE_INPUT_MICRO_USD": "1000000", "FLEET_VERTEX_PRICE_OUTPUT_MICRO_USD": "4000000",
		"NAIS_TOKEN_INTROSPECTION_ENDPOINT": f.srv.URL + "/introspect", "NAIS_TOKEN_ENDPOINT": f.srv.URL + "/token",
		"AZURE_OPENID_CONFIG_ISSUER": "iss", "AZURE_APP_CLIENT_ID": "aud", "FLEET_VERTEX_ROLE": "vertex.invoke",
	}
	for k, v := range extra {
		if v == "" {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	return env(m)
}

func TestNewVertexProxyFailsClosed(t *testing.T) {
	f := newFakeNais(t)
	if _, err := newVertexProxy(f.env(nil), f.seams()); err != nil {
		t.Fatalf("dev with all settings: %v", err)
	}
	for name, extra := range map[string]map[string]string{
		"prod cluster":     {"NAIS_CLUSTER_NAME": "prod-gcp"},
		"no cluster":       {"NAIS_CLUSTER_NAME": ""},
		"other dev":        {"NAIS_CLUSTER_NAME": "dev-fss"},
		"no input price":   {"FLEET_VERTEX_PRICE_INPUT_MICRO_USD": ""},
		"text price":       {"FLEET_VERTEX_PRICE_OUTPUT_MICRO_USD": "cheap"},
		"zero price":       {"FLEET_VERTEX_PRICE_INPUT_MICRO_USD": "0"},
		"no role":          {"FLEET_VERTEX_ROLE": ""},
		"no audience":      {"AZURE_APP_CLIENT_ID": ""},
		"no introspection": {"NAIS_TOKEN_INTROSPECTION_ENDPOINT": ""},
		"no token url":     {"NAIS_TOKEN_ENDPOINT": "not a url"},
	} {
		if _, err := newVertexProxy(f.env(extra), f.seams()); err == nil {
			t.Errorf("%s: proxy built", name)
		}
	}
}

func TestMuxMountsProxyOnlyWhenOn(t *testing.T) {
	f := newFakeNais(t)
	h, err := newVertexProxy(f.env(nil), f.seams())
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/models/gemini-4-neon:generateContent", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	newMux(h).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized { // reached the proxy, which wants a token
		t.Errorf("proxy on: %d, want 401", rec.Code)
	}
	rec = httptest.NewRecorder()
	newMux(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/models/gemini-4-neon:generateContent", strings.NewReader("{}")))
	if rec.Code != http.StatusNotFound {
		t.Errorf("proxy off: %d, want 404", rec.Code)
	}
}

func TestWriteTimeoutAllowsLongThinking(t *testing.T) {
	if got := writeTimeout(true); got <= vertexproxy.MaxCallDeadline {
		t.Errorf("write timeout %v must exceed the call deadline %v", got, vertexproxy.MaxCallDeadline)
	}
	if got := writeTimeout(false); got != 10*time.Second {
		t.Errorf("proxy off: write timeout %v, want 10s", got)
	}
}

func newLeaseAuthz(f *fakeNais) *leaseAuthz {
	return &leaseAuthz{base: f.srv.URL, texas: f.srv.URL + "/token", client: f.srv.Client()}
}

func TestLeaseAuthz(t *testing.T) {
	ctx := context.Background()
	f := newFakeNais(t)
	a := newLeaseAuthz(f)
	g, err := a.Authorize(ctx, profileID, "42", "lease-1", "gemini-4-neon")
	if err != nil || g.Lease == nil || g != (vertexproxy.Grant{Team: "copilot", JobID: "42", LeaseID: "lease-1", Profile: profileID, Lease: g.Lease}) {
		t.Fatalf("grant = %+v, %v", g, err)
	}
	if f.lastTarget.Load() != fleetControlAPI || f.lastLeaseBearer.Load() != "Bearer "+m2mToken {
		t.Errorf("lookup must use the runtime's token for fleet-control: target %v", f.lastTarget.Load())
	}
	for name, tc := range map[string]struct {
		azp, job, lease string
		status          int32
		want            error // nil: any non-identity error (outage)
		noCall          bool
	}{
		"other lease":     {profileID, "42", "lease-2", 200, vertexproxy.ErrNoAccess, false},
		"empty lease":     {profileID, "42", "", 200, vertexproxy.ErrNoAccess, false},
		"unknown profile": {profileID, "42", "lease-1", 401, vertexproxy.ErrUnknownProfile, false},
		"no live lease":   {profileID, "42", "lease-1", 404, vertexproxy.ErrNoAccess, false},
		"control down":    {profileID, "42", "lease-1", 503, nil, false},
		"caller refused":  {profileID, "42", "lease-1", 403, nil, false},
		"azp not uuid":    {"app-1", "42", "lease-1", 200, vertexproxy.ErrUnknownProfile, true},
		"job not number":  {profileID, "x42", "lease-1", 200, vertexproxy.ErrNoAccess, true},
		"job padded":      {profileID, "042", "lease-1", 200, vertexproxy.ErrNoAccess, true},
		"job zero":        {profileID, "0", "lease-1", 200, vertexproxy.ErrNoAccess, true},
	} {
		f.leaseStatus.Store(tc.status)
		before := f.lookups.Load()
		_, err := a.Authorize(ctx, tc.azp, tc.job, tc.lease, "gemini-4-neon")
		switch {
		case err == nil:
			t.Errorf("%s: authorized", name)
		case tc.want != nil && !errors.Is(err, tc.want):
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		case tc.want == nil && (errors.Is(err, vertexproxy.ErrNoAccess) || errors.Is(err, vertexproxy.ErrUnknownProfile)):
			t.Errorf("%s: outage reported as identity verdict: %v", name, err)
		}
		if called := f.lookups.Load() != before; called == tc.noCall {
			t.Errorf("%s: lookup called = %v", name, called)
		}
	}
	f.bare.Store(true)
	for _, st := range []int32{401, 404, 200} { // our own token refused, route not mounted, answer without no-store
		f.leaseStatus.Store(st)
		if _, err := a.Authorize(ctx, profileID, "42", "lease-1", "gemini-4-neon"); err == nil || errors.Is(err, vertexproxy.ErrNoAccess) || errors.Is(err, vertexproxy.ErrUnknownProfile) {
			t.Errorf("bare %d: err = %v, want an outage", st, err)
		}
	}
	f.bare.Store(false)
	f.leaseStatus.Store(200)
	f.command.Store("cancel")
	if _, err := a.Authorize(ctx, profileID, "42", "lease-1", "gemini-4-neon"); !errors.Is(err, vertexproxy.ErrNoAccess) {
		t.Errorf("cancelled job: err = %v, want ErrNoAccess", err)
	}
	f.command.Store("continue")
	f.leaseJob.Store(43)
	if _, err := a.Authorize(ctx, profileID, "42", "lease-1", "gemini-4-neon"); err == nil {
		t.Error("answer for another job accepted")
	}
}

func TestLeaseRevalidateCatchesNewLease(t *testing.T) {
	f := newFakeNais(t)
	a := newLeaseAuthz(f)
	g, err := a.Authorize(context.Background(), profileID, "42", "lease-1", "gemini-4-neon")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Revalidate(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	f.leaseID.Store("lease-2") // requeued: same job, new attempt
	if err := a.Revalidate(context.Background(), g); err == nil {
		t.Error("revalidate accepted a new lease")
	}
	f.leaseID.Store("lease-1")
	g.Team = "other"
	if err := a.Revalidate(context.Background(), g); err == nil {
		t.Error("revalidate accepted another team")
	}
}

func TestTexasVerifier(t *testing.T) {
	f := newFakeNais(t)
	v := &texasVerifier{url: f.srv.URL + "/introspect", client: f.srv.Client()}
	cl, err := v.Verify(context.Background(), "tok")
	if err != nil || cl.AuthorizedParty != profileID || len(cl.Audience) != 1 || cl.Audience[0] != "aud" || cl.Expires.IsZero() {
		t.Fatalf("claims = %+v, %v", cl, err)
	}
	f.introspect.Store(`{"active":true,"aud":["a","b"],"exp":4102444800}`)
	if cl, err := v.Verify(context.Background(), "tok"); err != nil || len(cl.Audience) != 2 {
		t.Errorf("array aud: %+v, %v", cl, err)
	}
	for name, body := range map[string]string{"inactive": `{"active":false,"exp":4102444800}`, "no exp": `{"active":true}`} {
		f.introspect.Store(body)
		if _, err := v.Verify(context.Background(), "tok"); !errors.Is(err, vertexproxy.ErrInvalidToken) {
			t.Errorf("%s: err = %v, want ErrInvalidToken", name, err)
		}
	}
	f.introspect.Store(`{not json`)
	if _, err := v.Verify(context.Background(), "tok"); err == nil || errors.Is(err, vertexproxy.ErrInvalidToken) {
		t.Errorf("garbage from Texas must be an outage, got %v", err)
	}
}

func TestSATokens(t *testing.T) {
	f := newFakeNais(t)
	s := &saTokens{metadata: f.srv.URL + "/meta", iam: f.srv.URL + "/iam", client: f.srv.Client()}
	for range 2 {
		if tok, err := s.Token(context.Background()); err != nil || tok != "sa-token" {
			t.Fatalf("token = %q, %v", tok, err)
		}
	}
	if f.metaHits.Load() != 1 || f.iamHits.Load() != 1 {
		t.Errorf("cached token refetched: meta=%d iam=%d", f.metaHits.Load(), f.iamHits.Load())
	}
	s.exp = time.Now().Add(30 * time.Second) // too close to expiry to hand out
	if _, err := s.Token(context.Background()); err != nil || f.iamHits.Load() != 2 {
		t.Errorf("near-expiry token not refreshed: iam=%d err=%v", f.iamHits.Load(), err)
	}
	bad := &saTokens{metadata: f.srv.URL + "/iam", iam: f.srv.URL + "/iam", client: f.srv.Client()}
	if _, err := bad.Token(context.Background()); err == nil {
		t.Error("token without a pod token accepted")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestStdoutAudit(t *testing.T) {
	var b strings.Builder
	a := &stdoutAudit{w: &b}
	if err := a.Record(context.Background(), vertexproxy.AuditRecord{CallID: "c1", Decision: "admitted"}); err != nil {
		t.Fatal(err)
	}
	var line struct {
		Msg   string
		Audit vertexproxy.AuditRecord
	}
	if json.Unmarshal([]byte(b.String()), &line) != nil || line.Audit.CallID != "c1" || !strings.HasSuffix(b.String(), "\n") {
		t.Errorf("audit line = %q", b.String())
	}
	if err := (&stdoutAudit{w: failWriter{}}).Record(context.Background(), vertexproxy.AuditRecord{}); err == nil {
		t.Error("a failed write must fail the record, so the call stops")
	}
}

func TestTexasProviderIsEntraID(t *testing.T) {
	f := newFakeNais(t)
	if _, err := (&texasVerifier{url: f.srv.URL + "/introspect", client: f.srv.Client()}).Verify(context.Background(), "tok"); err != nil {
		t.Errorf("introspect: %v", err)
	}
	if _, err := newLeaseAuthz(f).m2mToken(context.Background()); err != nil {
		t.Errorf("token: %v", err)
	}
	if p := f.providers.Load(); p != "" {
		t.Errorf("unsupported identity_provider %q sent to Texas", p)
	}
}

func TestLeaseAnswerStrict(t *testing.T) {
	f := newFakeNais(t)
	a := newLeaseAuthz(f)
	for name, mut := range map[string]func(){
		"ttl huge":        func() { f.leaseTTL.Store(7200) },
		"unknown command": func() { f.command.Store("pause") },
		"empty command":   func() { f.command.Store("") },
	} {
		mut()
		_, err := a.Authorize(context.Background(), profileID, "42", "lease-1", "gemini-4-neon")
		if err == nil || errors.Is(err, vertexproxy.ErrNoAccess) || errors.Is(err, vertexproxy.ErrUnknownProfile) {
			t.Errorf("%s: err = %v, want an outage", name, err)
		}
		f.leaseTTL.Store(60)
		f.command.Store("continue")
	}
	var v struct{ A int }
	for name, body := range map[string]string{"trailing": `{"A":1}{"A":2}`, "garbage after": `{"A":1}x`, "oversize": `{"A":1}` + strings.Repeat(" ", 1<<20)} {
		if decodeLimited(strings.NewReader(body), &v) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The TTL counts from the send time: an answer that arrives after it is stale even if fleet-control said 200.
func TestLeaseLateAnswerRefused(t *testing.T) {
	f := newFakeNais(t)
	base := time.Now()
	var calls atomic.Int64
	a := newLeaseAuthz(f)
	a.now = func() time.Time { return base.Add(time.Duration(calls.Add(1)) * 70 * time.Second) } // 70 s per clock read, TTL 60 s
	if _, err := a.Authorize(context.Background(), profileID, "42", "lease-1", "gemini-4-neon"); err == nil {
		t.Error("answer that arrived after the lease ended was accepted")
	}
}

func TestRevalidateStopsAtLocalExpiry(t *testing.T) {
	f := newFakeNais(t)
	a := newLeaseAuthz(f)
	g, err := a.Authorize(context.Background(), profileID, "42", "lease-1", "gemini-4-neon")
	if err != nil {
		t.Fatal(err)
	}
	// Unknown lease: never authorized here.
	if err := a.Revalidate(context.Background(), vertexproxy.Grant{Team: "copilot", JobID: "42", LeaseID: "other", Profile: profileID}); !errors.Is(err, vertexproxy.ErrNoAccess) {
		t.Errorf("unknown lease: %v", err)
	}
	// Fleet-control hangs: the lookup may not outlive the last confirmed expiry.
	a.leases.Publish(jobKey(profileID, "42"), g.LeaseID, g.Team, time.Now().Add(200*time.Millisecond))
	f.leaseDelay.Store(int64(5 * time.Second))
	start := time.Now()
	if err := a.Revalidate(context.Background(), g); err == nil {
		t.Error("hung lookup accepted")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("revalidate waited %v past the lease expiry", d)
	}
	// Expired locally: refused without asking.
	f.leaseDelay.Store(0)
	a.leases.Publish(jobKey(profileID, "42"), g.LeaseID, g.Team, time.Now().Add(-time.Second))
	before := f.lookups.Load()
	if err := a.Revalidate(context.Background(), g); !errors.Is(err, vertexproxy.ErrNoAccess) || f.lookups.Load() != before {
		t.Errorf("expired lease: err = %v, lookups %d -> %d", err, before, f.lookups.Load())
	}
}

func TestSATokenLifetimeBounded(t *testing.T) {
	for name, left := range map[string]time.Duration{"nearly spent": time.Minute, "expired": -time.Minute, "too long": time.Hour} {
		f := newFakeNais(t)
		f.iamExpiry.Store(time.Now().Add(left))
		s := &saTokens{metadata: f.srv.URL + "/meta", iam: f.srv.URL + "/iam", client: f.srv.Client()}
		if _, err := s.Token(context.Background()); err == nil {
			t.Errorf("%s: token accepted", name)
		}
	}
}

func TestLimitInFlight(t *testing.T) {
	release := make(chan struct{})
	var entered sync.WaitGroup
	h := limitInFlight(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		entered.Done()
		<-release
	}), 2)
	entered.Add(2)
	var done sync.WaitGroup
	for range 2 {
		done.Add(1)
		go func() {
			defer done.Done()
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil))
		}()
	}
	entered.Wait()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("third call: %d, want 503", rec.Code)
	}
	close(release)
	done.Wait()
	entered.Add(1) // release is closed, so the handler returns at once
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("after release: %d, want the slot back", rec.Code)
	}
}

// newMux puts the cap in front of the proxy: the call after maxVertexInFlight gets 503.
func TestMuxCapsVertexCalls(t *testing.T) {
	release := make(chan struct{})
	var entered, done sync.WaitGroup
	mux := newMux(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { entered.Done(); <-release }))
	path := "/v1/models/gemini-4-neon:generateContent"
	entered.Add(maxVertexInFlight)
	for range maxVertexInFlight {
		done.Add(1)
		go func() {
			defer done.Done()
			mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, path, nil))
		}()
	}
	entered.Wait()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
	close(release)
	done.Wait()
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("call %d: %d, want 503", maxVertexInFlight+1, rec.Code)
	}
}

// Admission hands the call its lease generation with the confirmed end.
func TestLeaseAuthzReportsLeaseEnd(t *testing.T) {
	f := newFakeNais(t)
	a := newLeaseAuthz(f)
	g, err := a.Authorize(context.Background(), profileID, "42", "lease-1", "gemini-4-neon")
	if err != nil {
		t.Fatal(err)
	}
	until, _, live := g.Lease.State()
	if left := time.Until(until); !live || left < 50*time.Second || left > 60*time.Second {
		t.Errorf("lease end %v from now, want about the 60 s TTL", left)
	}
}

// Every row of the answer table on lookup (lease.go): what one answer on the job does to an open call's lease.
func TestLeaseAnswerEffects(t *testing.T) {
	const (
		renew   = "renew"   // end confirmed from the later send time, still live
		shorten = "shorten" // earlier end, woken, still live
		end     = "end"     // woken, dead, cannot revalidate
		none    = "none"    // outage: nothing changes
	)
	for name, tc := range map[string]struct {
		set  func(f *fakeNais)
		want string
	}{
		"200 ttl>0 renew":     {func(f *fakeNais) {}, renew},
		"200 ttl>0 shorter":   {func(f *fakeNais) { f.leaseTTL.Store(10) }, shorten},
		"200 ttl=0":           {func(f *fakeNais) { f.leaseTTL.Store(0) }, end},
		"200 cancel":          {func(f *fakeNais) { f.command.Store("cancel") }, end},
		"200 other lease ID":  {func(f *fakeNais) { f.leaseID.Store("lease-2") }, end},
		"200 other team only": {func(f *fakeNais) { f.team.Store("other") }, end},
		"200 late answer":     {func(f *fakeNais) { f.leaseDelay.Store(int64(1200 * time.Millisecond)); f.leaseTTL.Store(1) }, end},
		"401 no-store":        {func(f *fakeNais) { f.leaseStatus.Store(401) }, end},
		"404 no-store":        {func(f *fakeNais) { f.leaseStatus.Store(404) }, end},
		"401 bare":            {func(f *fakeNais) { f.leaseStatus.Store(401); f.bare.Store(true) }, none},
		"404 bare":            {func(f *fakeNais) { f.leaseStatus.Store(404); f.bare.Store(true) }, none},
		"403":                 {func(f *fakeNais) { f.leaseStatus.Store(403) }, none},
		"500":                 {func(f *fakeNais) { f.leaseStatus.Store(500) }, none},
		"timeout":             {func(f *fakeNais) { f.leaseDelay.Store(int64(5 * time.Second)) }, none},
		"malformed json":      {func(f *fakeNais) { f.rawLease.Store(`{"job_id":`) }, none},
		"ttl missing": {func(f *fakeNais) {
			f.rawLease.Store(`{"job_id":42,"team":"copilot","lease_id":"lease-1","command":"continue"}`)
		}, none},
		"ttl negative":    {func(f *fakeNais) { f.leaseTTL.Store(-1) }, none},
		"ttl huge":        {func(f *fakeNais) { f.leaseTTL.Store(7200) }, none},
		"unknown command": {func(f *fakeNais) { f.command.Store("pause") }, none},
		"other job":       {func(f *fakeNais) { f.leaseJob.Store(43) }, none},
	} {
		f := newFakeNais(t)
		a := newLeaseAuthz(f)
		g, err := a.Authorize(context.Background(), profileID, "42", "lease-1", "gemini-4-neon")
		if err != nil {
			t.Fatal(err)
		}
		end0, changed, _ := g.Lease.State()
		tc.set(f)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = a.Authorize(ctx, profileID, "42", "lease-1", "gemini-4-neon") // another request on the job
		cancel()
		end1, _, live := g.Lease.State()
		woken := false
		select {
		case <-changed:
			woken = true
		default:
		}
		var got string
		switch {
		case !live && woken:
			got = end
		case live && woken && end1.Before(end0):
			got = shorten
		case live && end1.After(end0):
			got = renew
		case live && !woken && end1.Equal(end0):
			got = none
		default:
			got = "changed: live=" + strconv.FormatBool(live) + " woken=" + strconv.FormatBool(woken) + " moved=" + end1.Sub(end0).String()
		}
		if got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
		if tc.want == end {
			if err := a.Revalidate(context.Background(), g); err == nil {
				t.Errorf("%s: old grant revalidated", name)
			}
		}
	}
}

// Lookups for one job publish in order: a queued lookup waits for the one in flight, and a revoke followed by a
// new admission yields a new generation the old grant cannot use.
func TestLookupsSerializedPerProfile(t *testing.T) {
	f := newFakeNais(t)
	a := newLeaseAuthz(f)
	g, err := a.Authorize(context.Background(), profileID, "42", "lease-1", "gemini-4-neon")
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := a.leases.Lock(context.Background(), profileID)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := a.Authorize(context.Background(), profileID, "42", "lease-1", "gemini-4-neon")
		done <- err
	}()
	before := f.lookups.Load()
	time.Sleep(50 * time.Millisecond)
	if f.lookups.Load() != before {
		t.Fatal("queued lookup ran while the job lock was held")
	}
	a.leases.Revoke(jobKey(profileID, "42"))
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, _, live := g.Lease.State(); live {
		t.Error("revoked generation came back with the new admission")
	}
	if err := a.Revalidate(context.Background(), g); !errors.Is(err, vertexproxy.ErrNoAccess) {
		t.Errorf("old grant revalidated: %v", err)
	}
	// A cancelled waiter leaves no lock behind.
	unlock, _ = a.leases.Lock(context.Background(), profileID)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Authorize(ctx, profileID, "42", "lease-1", "gemini-4-neon"); err == nil {
		t.Error("cancelled waiter ran")
	}
	unlock()
}

// A 401 from the lookup handler means the profile is gone: every job under it ends, other profiles do not.
func TestProfileRevokeEndsEveryJob(t *testing.T) {
	f := newFakeNais(t)
	a := newLeaseAuthz(f)
	const other = "66666666-6666-4666-8666-666666666666"
	auth := func(azp, job string) vertexproxy.Grant {
		t.Helper()
		id, _ := strconv.ParseInt(job, 10, 64)
		f.leaseJob.Store(id)
		g, err := a.Authorize(context.Background(), azp, job, "lease-1", "gemini-4-neon")
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	g42, g43, gOther := auth(profileID, "42"), auth(profileID, "43"), auth(other, "44")
	_, woke43, _ := g43.Lease.State()
	f.leaseStatus.Store(401)
	if _, err := a.Authorize(context.Background(), profileID, "42", "lease-1", "gemini-4-neon"); !errors.Is(err, vertexproxy.ErrUnknownProfile) {
		t.Fatalf("err = %v", err)
	}
	for name, g := range map[string]vertexproxy.Grant{"job 42": g42, "job 43": g43} {
		if _, _, live := g.Lease.State(); live {
			t.Errorf("%s still live under a revoked profile", name)
		}
	}
	select {
	case <-woke43:
	default:
		t.Error("open calls on job 43 were not woken")
	}
	if _, _, live := gOther.Lease.State(); !live {
		t.Error("another profile's lease ended")
	}
}

// A 401 for job A that answers late cannot end job B's lease admitted after the profile came back: lookups for
// one profile run in order, so B's lookup starts only after A's verdict is published.
func TestLate401CannotEndNewerLease(t *testing.T) {
	f := newFakeNais(t)
	a := newLeaseAuthz(f)
	gate := make(chan struct{})
	f.leaseStatus.Store(401)
	f.leaseGate.Store(gate)
	doneA := make(chan struct{})
	go func() {
		_, _ = a.Authorize(context.Background(), profileID, "42", "lease-1", "gemini-4-neon")
		close(doneA)
	}()
	<-f.gateHeld // A's 401 is decided and held
	f.leaseStatus.Store(200)
	f.leaseJob.Store(43)
	// While A's verdict is out, B must wait for it: a bounded admission fails without ever asking fleet-control.
	before := f.lookups.Load()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	_, err := a.Authorize(ctx, profileID, "43", "lease-1", "gemini-4-neon")
	cancel()
	if err == nil || f.lookups.Load() != before {
		t.Errorf("B ran beside A's pending 401: err %v, lookups %d -> %d", err, before, f.lookups.Load())
	}
	close(gate)
	<-doneA
	g, err := a.Authorize(context.Background(), profileID, "43", "lease-1", "gemini-4-neon")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, live := g.Lease.State(); !live {
		t.Error("A's older 401 ended B's newer lease")
	}
}

func newFleetBudget(f *fakeNais) *fleetBudget {
	return &fleetBudget{authz: &leaseAuthz{base: f.srv.URL, texas: f.srv.URL + "/token", client: f.srv.Client()}}
}

func TestFleetBudgetReserve(t *testing.T) {
	f := newFakeNais(t)
	b := newFleetBudget(f)
	ctx := context.Background()
	if err := b.Reserve(ctx, "42", "lease-1", "r1", 4_000_000); err != nil {
		t.Fatal(err)
	}
	if f.budget.bearer != "Bearer "+m2mToken || f.budget.calls[0]["lease_id"] != "lease-1" {
		t.Errorf("bearer %q, request %v", f.budget.bearer, f.budget.calls[0])
	}
	if err := b.Reserve(ctx, "42", "lease-1", "r2", 2_000_000); !errors.Is(err, vertexproxy.ErrCapExceeded) {
		t.Errorf("over the cap: %v", err)
	}
	for _, st := range []int{403, 404, 500} {
		f.budget.fail = []int{st}
		n := len(f.budget.calls)
		if err := b.Reserve(ctx, "42", "lease-1", "r3", 1); err == nil || errors.Is(err, vertexproxy.ErrCapExceeded) || len(f.budget.calls) != n+1 {
			t.Errorf("status %d: %v after %d tries, want one failed try", st, err, len(f.budget.calls)-n)
		}
	}
}

// A failed settle is retried with the same reservation ID; a definitive answer is not retried.
func TestFleetBudgetSettleRetriesSameID(t *testing.T) {
	f := newFakeNais(t)
	b := newFleetBudget(f)
	ctx := context.Background()
	if err := b.Reserve(ctx, "42", "lease-1", "r1", 1_000_000); err != nil {
		t.Fatal(err)
	}
	f.budget.fail = []int{503}
	if err := b.Settle(ctx, "42", "r1", 600_000); err != nil {
		t.Fatal(err)
	}
	c := f.budget.calls
	if len(c) != 3 || c[1]["reservation_id"] != "r1" || c[2]["reservation_id"] != "r1" || c[2]["op"] != "settle" {
		t.Fatalf("calls %v", c)
	}
	if err := b.Settle(ctx, "42", "r1", 600_000); err != nil {
		t.Errorf("identical settle retry: %v", err)
	}
	if err := b.Settle(ctx, "42", "r1", 700_000); err == nil || len(f.budget.calls) != 5 {
		t.Errorf("409 on a changed amount retried or accepted: %v after %d calls", err, len(f.budget.calls))
	}
}

// The spend lives in fleet-control, so a restarted proxy (a new fleetBudget) is stopped by the same cap.
func TestFleetBudgetSurvivesProxyRestart(t *testing.T) {
	f := newFakeNais(t)
	ctx := context.Background()
	if err := newFleetBudget(f).Reserve(ctx, "42", "lease-1", "r1", 4_000_000); err != nil {
		t.Fatal(err)
	}
	if err := newFleetBudget(f).Reserve(ctx, "42", "lease-2", "r2", 2_000_000); !errors.Is(err, vertexproxy.ErrCapExceeded) {
		t.Errorf("restarted proxy passed the job cap: %v", err)
	}
}
