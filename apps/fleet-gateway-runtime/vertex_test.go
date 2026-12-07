package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
	command                     atomic.Value // string
	bare                        atomic.Bool  // answer like the guard or the mux, not the handler
	leaseJob                    atomic.Int64
	introspect                  atomic.Value // string: JSON answer
	lookups, metaHits, iamHits  atomic.Int32
	lastTarget, lastLeaseBearer atomic.Value
	iamExpiry                   atomic.Value // time.Time
}

func newFakeNais(t *testing.T) *fakeNais {
	t.Helper()
	f := &fakeNais{}
	f.leaseStatus.Store(200)
	f.leaseID.Store("lease-1")
	f.command.Store("continue")
	f.leaseJob.Store(42)
	f.introspect.Store(`{"active":true,"iss":"iss","aud":"aud","azp":"` + profileID + `","idtyp":"app","roles":["vertex.invoke"],"exp":4102444800}`)
	f.iamExpiry.Store(time.Now().Add(15 * time.Minute))
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/introspect":
			_, _ = io.WriteString(w, f.introspect.Load().(string))
		case "/token":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			f.lastTarget.Store(in["target"])
			_, _ = io.WriteString(w, `{"access_token":"`+m2mToken+`","expires_in":3600}`)
		case "/internal/v1/runtime/leases":
			f.lookups.Add(1)
			f.lastLeaseBearer.Store(r.Header.Get("Authorization"))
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
			_ = json.NewEncoder(w).Encode(map[string]any{"job_id": f.leaseJob.Load(), "team": "copilot", "lease_id": f.leaseID.Load(), "claim_token": "never-used", "command": f.command.Load()})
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
	if err != nil || g != (vertexproxy.Grant{Team: "copilot", JobID: "42", LeaseID: "lease-1", Profile: profileID}) {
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
	g := vertexproxy.Grant{Team: "copilot", JobID: "42", LeaseID: "lease-1", Profile: profileID}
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
