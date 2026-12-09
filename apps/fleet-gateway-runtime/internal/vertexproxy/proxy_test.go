package vertexproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

type fakeVerifier struct {
	cl        Claims
	err       error
	perBearer bool // the bearer ends the run uid, for calls of several kjøringer
}

func (f *fakeVerifier) Verify(_ context.Context, bearer string) (Claims, error) {
	cl := f.cl
	if f.perBearer {
		cl.Subject = fmt.Sprintf("actor/fleet-copilot/r-0b0c0d0e-0000-4000-8000-%012s", bearer)
	}
	return cl, f.err
}

type fakeAuthz struct {
	err        error
	revalidate atomic.Value // error
	grant      Grant
	anyAlias   bool // grants every alias, to test the proxy's own allowlist
	loose      bool // skips the run comparison, to test the proxy's own check
	perRun     bool // takes the run uid from the actor, for calls of several kjøringer
	leases     Leases
	until      atomic.Value // time.Time: the lease end the next answer confirms; unset is an hour ahead
	onGrant    func(*Lease)
}

// publish confirms the lease end the way leaseAuthz does: every answer goes through Leases.
func (f *fakeAuthz) publish(g Grant) *Lease {
	end, ok := f.until.Load().(time.Time)
	if !ok {
		end = time.Now().Add(time.Hour)
	}
	return f.leases.Publish(g.Team+"\x00"+g.RunUID, g.LeaseID, g.Team, end)
}

func (f *fakeAuthz) Authorize(_ context.Context, a Actor, alias string) (Grant, error) {
	if f.err != nil {
		return Grant{}, f.err
	}
	if f.grant == (Grant{}) {
		return f.grant, nil
	}
	if (alias != NeonAlias && !f.anyAlias) || ((a.Team != f.grant.Team || (a.RunUID != f.grant.RunUID && !f.perRun)) && !f.loose) {
		return Grant{}, ErrNoAccess
	}
	g := f.grant
	if f.perRun {
		g.RunUID = a.RunUID
	}
	g.Lease = f.publish(g)
	if f.onGrant != nil {
		f.onGrant(g.Lease)
	}
	return g, nil
}
func (f *fakeAuthz) Revalidate(_ context.Context, g Grant) error {
	if e, _ := f.revalidate.Load().(error); e != nil {
		return e
	}
	f.publish(g)
	if _, _, live := g.Lease.State(); !live {
		return ErrNoAccess
	}
	return nil
}

type fakeAudit struct {
	mu        sync.Mutex
	recs      []AuditRecord
	fail      bool
	failAfter int // fail every record after this many succeeded, when > 0
}

func (f *fakeAudit) Record(_ context.Context, r AuditRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail || (f.failAfter > 0 && len(f.recs) >= f.failAfter) {
		return errors.New("down")
	}
	f.recs = append(f.recs, r)
	return nil
}

type fakeTokens struct{ err error }

func (f fakeTokens) Token(context.Context) (string, error) { return "google-token", f.err }

type env struct {
	h      *Handler
	srv    *httptest.Server
	ledger *MemLedger
	budget *fakeBudget
	audit  *fakeAudit
	authz  *fakeAuthz
	ver    *fakeVerifier
	cfg    Config
	hits   atomic.Int32
	last   atomic.Value // *http.Request + body
	body   atomic.Value // string
	reply  func(w http.ResponseWriter, r *http.Request)
}

const okReply = `{"candidates":[{"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":5,"totalTokenCount":20}}`

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{ledger: NewMemLedger(), budget: &fakeBudget{rows: map[string]*budgetRow{}}, audit: &fakeAudit{}}
	e.reply = func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, okReply) }
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		e.body.Store(string(b))
		e.last.Store(r)
		e.reply(w, r)
	}))
	t.Cleanup(e.srv.Close)
	e.cfg = Config{Enabled: true, Project: DevProject, Price: Price{1_000_000, 4_000_000},
		Issuer: "iss", Audience: "aud", MaxBodyBytes: 1 << 16, MaxResponseBytes: 1 << 16,
		MaxOutputTokens: 1000, CallDeadline: 5 * time.Second, RevalidateEvery: 10 * time.Millisecond, Now: func() time.Time { return t0 }}
	e.ver = &fakeVerifier{cl: Claims{Issuer: "iss", Audience: []string{"aud"}, Subject: "actor/fleet-copilot/r-0b0c0d0e-0000-4000-8000-000000000007",
		NotBefore: t0.Add(-5 * time.Minute), Expires: t0.Add(time.Hour)}}
	e.authz = &fakeAuthz{grant: Grant{Team: "copilot", RunUID: "0b0c0d0e-0000-4000-8000-000000000007", SessionUID: "0b0c0d0e-0000-4000-8000-0000000000aa", LeaseID: "0b0c0d0e-0000-4000-8000-00000000000f"}}
	e.build(t)
	return e
}

func (e *env) build(t *testing.T) {
	t.Helper()
	h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
}

const goodBody = `{"contents":[{"role":"user","parts":[{"text":"SECRET-PROMPT-TEXT"}]}]}`

func (e *env) do(path, body string, mod func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer tok")
	r.Header.Set("Content-Type", "application/json")
	if mod != nil {
		mod(r)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

const goodPath = "/v1/models/gemini-4-neon:generateContent"

func (e *env) used() int64 {
	e.ledger.mu.Lock()
	defer e.ledger.mu.Unlock()
	return e.ledger.used["copilot|2026-12"]
}

func TestSwitch(t *testing.T) {
	for v, want := range map[string]bool{"": false, "on": true} {
		if got, err := ParseSwitch(v); err != nil || got != want {
			t.Errorf("%q: %v %v", v, got, err)
		}
	}
	for _, v := range []string{"ON", "off", "1", "true", " on", "yes"} {
		if _, err := ParseSwitch(v); err == nil {
			t.Errorf("%q must fail startup", v)
		}
	}
}

func TestNewFailsClosed(t *testing.T) {
	e := newEnv(t)
	d := Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{}}
	for name, mut := range map[string]func(*Config){
		"off":           func(c *Config) { c.Enabled = false },
		"prod":          func(c *Config) { c.Project = "copilot-prod-c697" },
		"no price":      func(c *Config) { c.Price = Price{} },
		"no aud":        func(c *Config) { c.Audience = "" },
		"long deadline": func(c *Config) { c.CallDeadline = time.Hour },
		"hold over cap": func(c *Config) { c.Price.InputPerMTok = 100_000_000 },
		// 2^16 body bytes alone cost 4,980,736 at 76 USD/MTok, under the cap; the outbound slack pushes the hold over it.
		"hold at cap with slack": func(c *Config) {
			c.Price.InputPerMTok = 76_000_000
			c.MaxOutputTokens = 1
			c.Price.OutputPerMTok = 1_000_000
		},
	} {
		c := e.cfg
		mut(&c)
		if _, err := New(c, d); err == nil {
			t.Errorf("%s: New must fail", name)
		}
	}
	noBudget := d
	noBudget.Budget = nil
	if _, err := New(e.cfg, noBudget); err == nil {
		t.Error("New without the run budget must fail")
	}
	if _, err := New(e.cfg, Deps{}); err == nil {
		t.Error("missing deps must fail")
	}
}

func TestAuthMatrix(t *testing.T) {
	cases := map[string]struct {
		mod  func(*env)
		want int
	}{
		"ok":             {func(*env) {}, 200},
		"wrong audience": {func(e *env) { e.ver.cl.Audience = []string{"other"} }, 401},
		"two audiences":  {func(e *env) { e.ver.cl.Audience = []string{"aud", "other"} }, 401},
		"wrong issuer":   {func(e *env) { e.ver.cl.Issuer = "x" }, 401},
		"no audience":    {func(e *env) { e.ver.cl.Audience = nil }, 401},
		"expired":        {func(e *env) { e.ver.cl.Expires = t0.Add(-clockSkew) }, 401},
		"no exp":         {func(e *env) { e.ver.cl.Expires = time.Time{} }, 401},
		"not yet valid":  {func(e *env) { e.ver.cl.NotBefore = t0.Add(clockSkew + time.Second) }, 401},
		"nbf in skew":    {func(e *env) { e.ver.cl.NotBefore = t0.Add(clockSkew) }, 200},
		"no nbf":         {func(e *env) { e.ver.cl.NotBefore = time.Time{} }, 401},
		"bad signature":  {func(e *env) { e.ver.err = ErrInvalidToken }, 401},
		"verifier down":  {func(e *env) { e.ver.err = errors.New("jwks") }, 503},
		"worker sub": {func(e *env) {
			e.ver.cl.Subject = "worker-for-actor/fleet-copilot/r-0b0c0d0e-0000-4000-8000-000000000007"
		}, 401},
		"no fleet prefix": {func(e *env) { e.ver.cl.Subject = "actor/copilot/r-0b0c0d0e-0000-4000-8000-000000000007" }, 401},
		"bad namespace":   {func(e *env) { e.ver.cl.Subject = "actor/fleet-Copilot/r-0b0c0d0e-0000-4000-8000-000000000007" }, 401},
		"long namespace": {func(e *env) {
			e.ver.cl.Subject = "actor/fleet-" + strings.Repeat("a", 58) + "/r-0b0c0d0e-0000-4000-8000-000000000007"
		}, 401},
		"old job form":  {func(e *env) { e.ver.cl.Subject = "actor/fleet-copilot/j-7-1" }, 401},
		"upper run":     {func(e *env) { e.ver.cl.Subject = "actor/fleet-copilot/r-0B0C0D0E-0000-4000-8000-000000000007" }, 401},
		"extra segment": {func(e *env) { e.ver.cl.Subject = "actor/fleet-copilot/r-0b0c0d0e-0000-4000-8000-000000000007/x" }, 401},
		"other run":     {func(e *env) { e.ver.cl.Subject = "actor/fleet-copilot/r-0b0c0d0e-0000-4000-8000-000000000008" }, 403},
		"other team":    {func(e *env) { e.ver.cl.Subject = "actor/fleet-other/r-0b0c0d0e-0000-4000-8000-000000000007" }, 403},
		"no access":     {func(e *env) { e.authz.err = ErrNoAccess }, 403},
		"authz outage":  {func(e *env) { e.authz.err = errors.New("db") }, 503},
		"empty grant":   {func(e *env) { e.authz.grant = Grant{} }, 503},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			c.mod(e)
			if w := e.do(goodPath, goodBody, nil); w.Code != c.want {
				t.Fatalf("got %d want %d: %s", w.Code, c.want, w.Body)
			}
			if c.want != 200 && e.hits.Load() != 0 {
				t.Fatal("denied call reached upstream")
			}
		})
	}
	e := newEnv(t)
	if w := e.do(goodPath, goodBody, func(r *http.Request) { r.Header.Del("Authorization") }); w.Code != 401 {
		t.Fatalf("no bearer: %d", w.Code)
	}
}

func TestIdenticalDenialBodies(t *testing.T) {
	e := newEnv(t)
	e.ver.cl.Issuer = "x"
	a := e.do(goodPath, goodBody, nil).Body.String()
	e.ver.cl.Issuer = "iss"
	e.ver.err = ErrInvalidToken
	b := e.do(goodPath, goodBody, nil).Body.String()
	e.ver.err, e.authz.err = nil, ErrNoAccess
	c := e.do(goodPath, goodBody, nil).Body.String() // lease denial
	e.authz.err = nil
	d := e.do("/v1/models/gemini-4-carbon:generateContent", goodBody, nil).Body.String() // model denial
	if a != b || c != d || a == c {
		t.Fatalf("401 bodies %q %q, 403 bodies %q %q", a, b, c, d)
	}
}

func TestModelAllowlist(t *testing.T) {
	for _, alias := range []string{"gemini-4-carbon", "gemini-4-argon", "gemini-4-neon-x", "gemini-4-hydrogen", "gpt-6-sol"} {
		e := newEnv(t)
		e.authz.anyAlias = true
		if w := e.do("/v1/models/"+alias+":generateContent", goodBody, nil); w.Code != 403 || e.hits.Load() != 0 {
			t.Errorf("%s: %d", alias, w.Code)
		}
	}
}

func TestPathAndMethodGuards(t *testing.T) {
	bad := []string{
		"/v1/models/gemini-4-neon:streamGenerateContent", "/v1/models/gemini-4-neon:countTokens",
		"/v1/models/gemini-4-neon:generateContent?alt=sse", "/v1/models/gemini-4-neon%3AgenerateContent",
		"/v1/models/gemini-4-%6eeon:generateContent", "/v1/models/../x:generateContent", "/v1/projects/x/models/gemini-4-neon:generateContent",
	}
	for _, p := range bad {
		e := newEnv(t)
		if w := e.do(p, goodBody, nil); w.Code != 404 || e.hits.Load() != 0 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	e := newEnv(t)
	if w := e.do(goodPath, goodBody, func(r *http.Request) { r.Method = http.MethodGet }); w.Code != 400 {
		t.Errorf("GET %d", w.Code)
	}
	if w := e.do(goodPath, goodBody, func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") }); w.Code != 400 {
		t.Errorf("gzip %d", w.Code)
	}
	if w := e.do(goodPath, goodBody, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); w.Code != 400 {
		t.Errorf("ct %d", w.Code)
	}
}

func TestBodySmuggling(t *testing.T) {
	part := `{"role":"user","parts":[{"text":"x"}]}`
	bad := map[string]string{
		"fileData":       `{"contents":[{"parts":[{"fileData":{"fileUri":"gs://b/o"}}]}]}`,
		"cachedContent":  `{"contents":[` + part + `],"cachedContent":"projects/x"}`,
		"googleSearch":   `{"contents":[` + part + `],"tools":[{"googleSearch":{}}]}`,
		"safetySettings": `{"contents":[` + part + `],"safetySettings":[{"category":"X","threshold":"OFF"}]}`,
		"labels":         `{"contents":[` + part + `],"labels":{"team":"other"}}`,
		"trailing":       `{"contents":[` + part + `]} {"x":1}`,
		"trailing text":  `{"contents":[` + part + `]}x`,
		"candidates 2":   `{"contents":[` + part + `],"generationConfig":{"candidateCount":2}}`,
		"bad thinking":   `{"contents":[` + part + `],"generationConfig":{"thinkingConfig":{"thinkingBudget":999999}}}`,
		"bad role":       `{"contents":[{"role":"system","parts":[{"text":"x"}]}]}`,
		"empty":          `{}`,
		"not json":       `nope`,
		"inline data":    `{"contents":[{"parts":[{"inlineData":{"mimeType":"a","data":"b"}}]}]}`,
		"negative max":   `{"contents":[` + part + `],"generationConfig":{"maxOutputTokens":-1}}`,
	}
	for name, body := range bad {
		e := newEnv(t)
		if w := e.do(goodPath, body, nil); w.Code != 400 || e.hits.Load() != 0 || e.used() != 0 {
			t.Errorf("%s: %d hits=%d used=%d", name, w.Code, e.hits.Load(), e.used())
		}
	}
}

// Each case is refused only by its own guard in buildOutbound: the fields are declared, so DisallowUnknownFields does not catch them.
func TestZeroDataRetentionFieldsRefused(t *testing.T) {
	part := `{"role":"user","parts":[{"text":"x"}]}`
	for name, extra := range map[string]string{
		"googleSearch":          `"tools":[{"googleSearch":{}}]`,
		"googleSearchRetrieval": `"tools":[{"googleSearchRetrieval":{}}]`,
		"retrieval":             `"tools":[{"retrieval":{"vertexAiSearch":{"datastore":"d"}}}]`,
		"snake case":            `"tools":[{"google_search":{}}]`,
		"upper case key":        `"TOOLS":[{"GoogleSearch":{}}]`,
		"functionDeclarations":  `"tools":[{"functionDeclarations":[]}]`,
		"empty tools":           `"tools":[]`,
		"null tools":            `"tools":null`,
		"toolConfig":            `"toolConfig":{}`,
		"cachedContent":         `"cachedContent":"projects/p/locations/eu/cachedContents/1"`,
		"cachedContent casing":  `"CachedContent":"x"`,
		"null cachedContent":    `"cachedContent":null`,
	} {
		e := newEnv(t)
		body := `{"contents":[` + part + `],` + extra + `}`
		if w := e.do(goodPath, body, nil); w.Code != 400 || e.hits.Load() != 0 || e.used() != 0 {
			t.Errorf("%s: %d hits=%d used=%d", name, w.Code, e.hits.Load(), e.used())
		}
	}
}

func TestOutboundIsRebuilt(t *testing.T) {
	e := newEnv(t)
	body := `{"contents":[{"role":"user","parts":[{"text":"a"}]}],"contents":[{"role":"user","parts":[{"text":"dup"}]}],` +
		`"generationConfig":{"maxOutputTokens":999999,"candidateCount":1}}`
	w := e.do(goodPath, body, func(r *http.Request) {
		r.Header.Set("X-Goog-User-Project", "evil")
		r.Header.Set("Cookie", "c=1")
		r.Header.Set("X-Fleet-Run-Id", "forged-run")
		r.Header.Set("X-Fleet-Lease-Id", "forged-lease")
	})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	r := e.last.Load().(*http.Request)
	wantPath := "/v1/projects/" + DevProject + "/locations/eu/publishers/google/models/" + NeonVertexID + ":generateContent"
	if r.URL.Path != wantPath || r.URL.RawQuery != "" {
		t.Errorf("path %q", r.URL.String())
	}
	if r.Header.Get("Authorization") != "Bearer google-token" || r.Header.Get("X-Goog-User-Project") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Fleet-Run-Id") != "" || r.Header.Get("X-Fleet-Lease-Id") != "" {
		t.Errorf("headers leaked: %v", r.Header)
	}
	var sent struct {
		Contents         []content         `json:"contents"`
		Labels           map[string]string `json:"labels"`
		GenerationConfig generationConfig  `json:"generationConfig"`
	}
	if err := json.Unmarshal([]byte(e.body.Load().(string)), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.GenerationConfig.MaxOutputTokens != 1000 || sent.GenerationConfig.CandidateCount != 1 {
		t.Errorf("clamp: %+v", sent.GenerationConfig)
	}
	if len(sent.Labels) != 1 || sent.Labels["team"] != "copilot" {
		t.Errorf("labels %v", sent.Labels)
	}
	if len(sent.Contents) != 1 || *sent.Contents[0].Parts[0].Text != "dup" {
		t.Errorf("single value expected: %s", e.body.Load())
	}
}

func TestReserveSettleRefund(t *testing.T) {
	e := newEnv(t)
	if w := e.do(goodPath, goodBody, nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	// 10 in at 1 USD/MTok = 10 micro; 10 out (5 + 5 thoughts) at 4 USD/MTok = 40 micro.
	if got := e.used(); got != 50 {
		t.Fatalf("used %d, refund missing", got)
	}
	last := e.audit.recs[len(e.audit.recs)-1]
	if last.Decision != "settled" || last.SettledMicro != 50 || last.InputTokens != 10 || last.OutputTokens != 10 {
		t.Fatalf("%+v", last)
	}
}

func TestUpstreamOutcomes(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		keep   bool
		want   int
		reason string
	}{
		"403 maps to 502, refund": {403, `{"error":"x"}`, false, 502, "model_auth"},
		"401 maps to 502":         {401, `x`, false, 502, "model_auth"},
		"429 refund":              {429, `x`, false, 502, "model_quota"},
		"400 refund":              {400, `x`, false, 502, "model_rejected"},
		"404 refund":              {404, `x`, false, 502, "model_rejected"},
		"408 keeps hold":          {408, `x`, true, 502, "upstream_error"},
		"409 keeps hold":          {409, `x`, true, 502, "upstream_error"},
		"500 keeps hold":          {500, `x`, true, 502, "upstream_error"},
		"redirect not followed":   {302, ``, true, 502, "upstream_error"},
		"200 no usage":            {200, `{"candidates":[]}`, true, 502, "usage_missing"},
		"200 no total":            {200, `{"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`, true, 502, "usage_missing"},
		"200 hidden thoughts":     {200, `{"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"thoughtsTokenCount":50,"totalTokenCount":10}}`, true, 502, "usage_missing"},
		"200 negative usage":      {200, `{"usageMetadata":{"promptTokenCount":-5,"candidatesTokenCount":1,"totalTokenCount":1}}`, true, 502, "usage_missing"},
		"200 huge usage":          {200, `{"usageMetadata":{"promptTokenCount":99999999999,"candidatesTokenCount":1,"totalTokenCount":99999999999}}`, true, 502, "usage_missing"},
		"200 truncated json":      {200, `{"usageMetadata":{"promptTok`, true, 502, "usage_missing"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.reply = func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", e.srv.URL+"/elsewhere")
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			}
			w := e.do(goodPath, goodBody, nil)
			if w.Code != c.want || !strings.Contains(w.Body.String(), c.reason) {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if e.hits.Load() != 1 {
				t.Fatalf("hits %d: retry or redirect", e.hits.Load())
			}
			if (e.used() > 0) != c.keep {
				t.Fatalf("used=%d keep=%v", e.used(), c.keep)
			}
			if len(e.ledger.open) != 0 {
				t.Fatal("call left open: hold neither kept nor released")
			}
			if strings.Contains(w.Body.String(), `"error":"x"`) {
				t.Fatal("upstream error body passed through")
			}
		})
	}
}

func TestOverrunClampsRefundAndIsRecorded(t *testing.T) {
	e := newEnv(t)
	e.cfg.Price = Price{1_000_000, 4_000_000}
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"usageMetadata":{"promptTokenCount":1000000,"candidatesTokenCount":1000,"totalTokenCount":1001000}}`)
	}
	e.do(goodPath, goodBody, nil)
	last := e.audit.recs[len(e.audit.recs)-1]
	if last.OverrunMicro <= 0 || last.SettledMicro != last.ReservedMicro || e.used() != last.ReservedMicro+last.OverrunMicro {
		t.Fatalf("%+v used=%d", last, e.used())
	}
}

func TestTokenFailureRefunds(t *testing.T) {
	e := newEnv(t)
	h, _ := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{errors.New("sts")}, Upstream: e.srv.URL})
	e.h = h
	if w := e.do(goodPath, goodBody, nil); w.Code != 502 || e.hits.Load() != 0 || e.used() != 0 {
		t.Fatal(w.Code, e.used())
	}
}

func TestCapDenialAtHandler(t *testing.T) {
	e := newEnv(t)
	// One call reserves about 4100 micro-USD, so a 5000 cap fits one.
	if err := e.ledger.SetCap("copilot", 5000, "hans", "test", t0); err != nil {
		t.Fatal(err)
	}
	if w := e.do(goodPath, goodBody, nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	// The refund returned the unspent part, so exhaust it with held calls.
	e.reply = func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }
	e.do(goodPath, goodBody, nil)
	hits := e.hits.Load()
	if w := e.do(goodPath, goodBody, nil); w.Code != 403 || e.hits.Load() != hits {
		t.Fatalf("cap not enforced: %d hits %d->%d", w.Code, hits, e.hits.Load())
	}
}

func TestLostReserveAnswerReleases(t *testing.T) {
	e := newEnv(t)
	e.budget.lostAnswer = errors.New("run budget: status 502")
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || e.hits.Load() != 0 {
		t.Fatalf("status %d, %d upstream hits", w.Code, e.hits.Load())
	}
	if r := e.budget.only(t); r.op != "release" || r.paid != 0 {
		t.Fatalf("committed reservation left open after a lost answer: %+v", r)
	}
}

func TestConcurrentReservationsNeverPassCap(t *testing.T) {
	l := NewMemLedger()
	if err := l.SetCap("t", 10_000, "a", "b", t0); err != nil {
		t.Fatal(err)
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Reserve(context.Background(), "t", fmt.Sprint("c", i), 1000, t0, nil) == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 10 {
		t.Fatalf("%d reservations passed a cap that fits 10", ok.Load())
	}
}

func TestCapCeilingAndAudit(t *testing.T) {
	l := NewMemLedger()
	if err := l.SetCap("t", PlatformCeilingMicroUSD+1, "a", "r", t0); !errors.Is(err, ErrAboveCeiling) {
		t.Fatal("above ceiling must be refused")
	}
	if err := l.SetCap("t", PlatformCeilingMicroUSD, "", "r", t0); err == nil {
		t.Fatal("who is required")
	}
	if err := l.SetCap("t", PlatformCeilingMicroUSD, "a", "", t0); err == nil {
		t.Fatal("reason is required")
	}
	if err := l.SetCap("t", 80_000_000, "a", "pilot", t0); err != nil || len(l.Changes()) != 1 || l.Changes()[0].Old != DefaultCapMicroUSD || l.Changes()[0].New != 80_000_000 {
		t.Fatalf("%v %+v", err, l.Changes())
	}
}

func TestLedgerReplayAndMonth(t *testing.T) {
	l := NewMemLedger()
	ctx := context.Background()
	late := time.Date(2026, 12, 31, 23, 59, 58, 0, time.UTC)
	if err := l.Reserve(ctx, "t", "c1", 1000, late, nil); err != nil {
		t.Fatal(err)
	}
	if err := l.Reserve(ctx, "t", "c1", 1000, late, nil); !errors.Is(err, ErrDuplicate) {
		t.Fatal("duplicate call id must be refused")
	}
	if _, err := l.Settle(ctx, "c1", 400); err != nil { // settled in January, refunded to December
		t.Fatal(err)
	}
	if _, err := l.Settle(ctx, "c1", 0); !errors.Is(err, ErrUnknownCall) {
		t.Fatal("double settle must fail")
	}
	if err := l.Release(ctx, "c1"); !errors.Is(err, ErrUnknownCall) {
		t.Fatal("release after settle must fail")
	}
	if l.used["t|2026-12"] != 400 || l.used["t|2027-01"] != 0 {
		t.Fatalf("%v", l.used)
	}
	if err := l.Reserve(ctx, "t", "c2", 0, late, nil); err == nil {
		t.Fatal("zero amount")
	}
}

func TestSingleCallOverCapAndOverflow(t *testing.T) {
	l := NewMemLedger()
	if err := l.Reserve(context.Background(), "t", "c", DefaultCapMicroUSD+1, t0, nil); !errors.Is(err, ErrCapExceeded) {
		t.Fatal("single reservation above the cap")
	}
	if err := l.Reserve(context.Background(), "t", "d", 1<<62, t0, nil); !errors.Is(err, ErrCapExceeded) {
		t.Fatal("huge reservation")
	}
}

func TestAuditNeverHoldsContent(t *testing.T) {
	e := newEnv(t)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Goog-Request-Id", "req-123")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"SECRET-RESPONSE"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"totalTokenCount":2}}`)
	}
	e.do(goodPath, goodBody, nil)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Goog-Request-Id", "bad id with spaces SECRET-HEADER")
		w.WriteHeader(400)
		_, _ = io.WriteString(w, "SECRET-UPSTREAM-ERROR")
	}
	e.do(goodPath, goodBody, func(r *http.Request) { r.Header.Set("Authorization", "Bearer tok") })
	b, _ := json.Marshal(e.audit.recs)
	for _, s := range []string{"SECRET-PROMPT-TEXT", "SECRET-RESPONSE", "SECRET-UPSTREAM-ERROR", "SECRET-HEADER", "google-token", "Bearer", "tok\""} {
		if strings.Contains(string(b), s) {
			t.Errorf("audit holds %q", s)
		}
	}
	if len(e.audit.recs) != 4 || e.audit.recs[0].Decision != "admitted" || e.audit.recs[0].GoogleRequestID != "" || e.audit.recs[1].GoogleRequestID != "req-123" {
		t.Fatalf("%+v", e.audit.recs)
	}
}

func TestNoAdmissionRecordNoDispatch(t *testing.T) {
	e := newEnv(t)
	e.audit.fail = true
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || e.hits.Load() != 0 || e.used() != 0 {
		t.Fatal(w.Code, e.hits.Load(), e.used())
	}
}

func TestLeaseLostCancelsOpenCall(t *testing.T) {
	e := newEnv(t)
	started := make(chan struct{})
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}
	go func() {
		<-started
		e.authz.revalidate.Store(ErrNoAccess)
	}()
	w := e.do(goodPath, goodBody, nil)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "lease_lost") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if e.used() == 0 {
		t.Fatal("hold must stay: Google may have accepted the call")
	}
}

func TestOtherRunAndRunFirst(t *testing.T) {
	e := newEnv(t)
	e.ver.cl.Subject = "actor/fleet-copilot/r-0b0c0d0e-0000-4000-8000-000000000008"
	if w := e.do(goodPath, goodBody, nil); w.Code != 403 || e.hits.Load() != 0 {
		t.Fatalf("other run: %d", w.Code)
	}
	e.ver.cl.Subject = "actor/fleet-copilot/r-7"
	if w := e.do("/v1/models/gemini-4-carbon:generateContent", goodBody, nil); w.Code != 401 {
		t.Fatalf("a malformed sub must get 401, not a model verdict: %d", w.Code)
	}
}

func TestRevalidateBeforeSend(t *testing.T) {
	e := newEnv(t)
	e.authz.revalidate.Store(errors.New("cancelled"))
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || e.hits.Load() != 0 || e.used() != 0 {
		t.Fatalf("%d hits=%d used=%d", w.Code, e.hits.Load(), e.used())
	}
}

func TestCallBoundedByTokenExpiry(t *testing.T) {
	e := newEnv(t)
	e.ver.cl.Expires = t0.Add(30 * time.Millisecond)
	e.reply = func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	start := time.Now()
	if w := e.do(goodPath, goodBody, nil); w.Code != 502 || time.Since(start) > 2*time.Second {
		t.Fatalf("%d after %v", w.Code, time.Since(start))
	}
}

func TestRevalidateAfterTokenFetch(t *testing.T) {
	e := newEnv(t)
	h, _ := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Upstream: e.srv.URL,
		Tokens: tokenFunc(func() (string, error) { e.authz.revalidate.Store(errors.New("revoked")); return "t", nil })})
	e.h = h
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || e.hits.Load() != 0 || e.used() != 0 {
		t.Fatalf("%d hits=%d used=%d", w.Code, e.hits.Load(), e.used())
	}
}

type tokenFunc func() (string, error)

func (f tokenFunc) Token(context.Context) (string, error) { return f() }

func TestUsageOverflowKeepsHold(t *testing.T) {
	e := newEnv(t)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":9223372036854775000,"thoughtsTokenCount":9223372036854775000,"totalTokenCount":5}}`)
	}
	if w := e.do(goodPath, goodBody, nil); w.Code != 502 || e.used() == 0 {
		t.Fatalf("%d used=%d", w.Code, e.used())
	}
}

func TestFinalAuditFailureWithholdsAnswer(t *testing.T) {
	e := newEnv(t)
	e.audit.failAfter = 1
	if w := e.do(goodPath, goodBody, nil); w.Code != 502 || strings.Contains(w.Body.String(), "candidates") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestNegativeTotalKeepsHold(t *testing.T) {
	e := newEnv(t)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":0,"totalTokenCount":-9223372036854775808}}`)
	}
	if w := e.do(goodPath, goodBody, nil); w.Code != 502 || e.used() == 0 || !strings.Contains(w.Body.String(), "usage_missing") {
		t.Fatalf("%d used=%d", w.Code, e.used())
	}
}

func TestZeroCandidatesOmittedByProto3(t *testing.T) {
	e := newEnv(t)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"usageMetadata":{"promptTokenCount":10,"thoughtsTokenCount":990,"totalTokenCount":1000}}`)
	}
	if w := e.do(goodPath, goodBody, nil); w.Code != 200 || e.audit.recs[len(e.audit.recs)-1].OutputTokens != 990 {
		t.Fatalf("%d", w.Code)
	}
}

func TestMoreRequestGuards(t *testing.T) {
	e := newEnv(t)
	if w := e.do(goodPath, goodBody, func(r *http.Request) { r.URL.ForceQuery = true }); w.Code != 404 {
		t.Errorf("trailing ?: %d", w.Code)
	}
	if w := e.do(goodPath, goodBody, func(r *http.Request) { r.Header["Content-Encoding"] = []string{"", "gzip"} }); w.Code != 400 {
		t.Errorf("hidden gzip: %d", w.Code)
	}
	e.authz.loose = true
	e.ver.cl.Subject = "actor/fleet-copilot/r-0b0c0d0e-0000-4000-8000-000000000008"
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || e.hits.Load() != 0 {
		t.Errorf("grant for another run with loose authz: %d", w.Code)
	}
	e.ver.cl.Subject = "actor/fleet-other/r-0b0c0d0e-0000-4000-8000-000000000007"
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || e.hits.Load() != 0 {
		t.Errorf("grant for another team with loose authz: %d", w.Code)
	}
	e.ver.cl.Subject = "actor/fleet-copilot/r-0b0c0d0e-0000-4000-8000-000000000007"
	e.authz.loose = false
	e.cfg.MaxBodyBytes = 10
	e.build(t)
	if w := e.do(goodPath, goodBody, nil); w.Code != 400 || e.hits.Load() != 0 || e.used() != 0 {
		t.Errorf("body cap: %d", w.Code)
	}
	e.cfg.MaxBodyBytes = 1 << 16
	e.cfg.MaxResponseBytes = 20
	e.build(t)
	if w := e.do(goodPath, goodBody, nil); w.Code != 502 || e.used() == 0 || !strings.Contains(w.Body.String(), "response_unreadable") {
		t.Errorf("response cap: %d used=%d", w.Code, e.used())
	}
}

func TestTokenExpiredBeforeSendReleases(t *testing.T) {
	e := newEnv(t)
	n := 0
	e.cfg.Now = func() time.Time { n++; return t0.Add(time.Duration(n) * 10 * time.Millisecond) }
	e.ver.cl.Expires = t0.Add(25 * time.Millisecond) // valid at the claim check (call 1), gone at dispatch
	e.build(t)
	if w := e.do(goodPath, goodBody, nil); w.Code != 401 || e.hits.Load() != 0 || e.used() != 0 || strings.TrimSpace(w.Body.String()) != `{"error":"unauthorized"}` {
		t.Fatalf("%d used=%d body=%s", w.Code, e.used(), w.Body)
	}
}

func TestSetCapRejectsBlank(t *testing.T) {
	l := NewMemLedger()
	for _, c := range [][3]string{{"", "a", "b"}, {" ", "a", "b"}, {"t", "  ", "b"}, {"t", "a", "\t"}} {
		if l.SetCap(c[0], 1000, c[1], c[2], t0) == nil {
			t.Errorf("%q accepted", c)
		}
	}
}

type panicTokens struct{}

func (panicTokens) Token(context.Context) (string, error) { panic("boom") }

func TestPanicAfterReserveClosesHold(t *testing.T) {
	e := newEnv(t)
	h, _ := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: panicTokens{}, Upstream: e.srv.URL})
	e.h = h
	func() {
		defer func() { _ = recover() }()
		e.do(goodPath, goodBody, nil)
	}()
	e.ledger.mu.Lock()
	open := len(e.ledger.open)
	e.ledger.mu.Unlock()
	if open != 0 || e.used() == 0 {
		t.Fatalf("open holds=%d used=%d: hold must be closed and stay charged", open, e.used())
	}
}

func TestUpstreamOverrideMustBeLoopback(t *testing.T) {
	e := newEnv(t)
	d := Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{}}
	for _, u := range []string{"https://evil.example", "http://10.0.0.1", "http://localhost.evil.example", "ftp://127.0.0.1", "http://u@127.0.0.1", "::bad", "http://127.0.0.1/x", "http://127.0.0.1?x=1", "http://127.0.0.1#f", "http://127.0.0.1#", "http://127.0.0.1?"} {
		d.Upstream = u
		if _, err := New(e.cfg, d); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
}

func TestReserveCommitRunsUnlocked(t *testing.T) {
	l := NewMemLedger()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = l.Reserve(context.Background(), "t", "c1", 10, t0, func() error { _ = l.Changes(); return nil }) // Changes takes the mutex
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("commit ran with the ledger mutex held")
	}
	if err := l.Reserve(context.Background(), "t", "c2", 10, t0, func() error { return errors.New("no") }); err == nil || l.used["t|2026-12"] != 10 || len(l.open) != 1 {
		t.Fatalf("failed commit must roll back: %v used=%d", err, l.used["t|2026-12"])
	}
	if err := l.Reserve(context.Background(), "t", "c2", 10, t0, nil); err != nil { // the rolled-back ID is usable again
		t.Fatal(err)
	}
	// A hold cannot be closed while its commit is still running, so a failing commit cannot refund twice.
	var relErr error
	_ = l.Reserve(context.Background(), "t", "c3", 10, t0, func() error { relErr = l.Release(context.Background(), "c3"); return errors.New("no") })
	if !errors.Is(relErr, ErrUnknownCall) || l.used["t|2026-12"] != 20 {
		t.Fatalf("release during commit: %v used=%d", relErr, l.used["t|2026-12"])
	}
	func() { // a panicking commit rolls back too
		defer func() { _ = recover() }()
		_ = l.Reserve(context.Background(), "t", "c4", 10, t0, func() error { panic("boom") })
	}()
	if l.used["t|2026-12"] != 20 || l.seen["c4"] {
		t.Fatalf("panic in commit leaked: used=%d", l.used["t|2026-12"])
	}
}

func TestReadDeadlineUsesRealClock(t *testing.T) {
	e := newEnv(t) // handler clock is hours in the past; a deadline derived from it would already be over
	s := httptest.NewServer(e.h)
	defer s.Close()
	pr, pw := io.Pipe()
	go func() { // body arrives after the headers, so the read really waits on the deadline
		time.Sleep(100 * time.Millisecond)
		_, _ = io.WriteString(pw, goodBody)
		_ = pw.Close()
	}()
	req, _ := http.NewRequest(http.MethodPost, s.URL+goodPath, pr)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
}

func TestOutboundStaysWithinBodyLimit(t *testing.T) {
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"` + strings.Repeat("<>&", 1000) + `"}]}]}`)
	limit := int64(len(body))
	out, err := buildOutbound(body, "team-a", 100, limit)
	if err != nil || int64(len(out)) > limit+outboundSlack {
		t.Fatalf("outbound %d bytes over limit %d: %v", len(out), limit, err)
	}
	if _, err := buildOutbound(body, "team-a", 100, int64(len(out))-outboundSlack-1); err != errBadRequest {
		t.Fatalf("outbound over limit accepted: %v", err)
	}
}

func TestOutboundRefusesGrowingBodies(t *testing.T) {
	wrap := func(text string) []byte {
		return []byte(`{"contents":[{"role":"user","parts":[{"text":"` + text + `"}]}]}`)
	}
	if _, err := buildOutbound(wrap("ok\xff"), "team-a", 100, 1<<20); err != errBadRequest {
		t.Fatalf("invalid UTF-8 accepted: %v", err)
	}
	seps := wrap(strings.Repeat("  ", 500))
	if _, err := buildOutbound(seps, "team-a", 100, int64(len(seps))+3000); err != nil {
		t.Fatalf("separators within the limit refused: %v", err)
	}
	if _, err := buildOutbound(seps, "team-a", 100, int64(len(seps))); err != errBadRequest {
		t.Fatalf("separators that grow past the limit accepted: %v", err)
	}
	// Refused before decoding: no allocation, so the growth never reaches memory.
	if n := testing.AllocsPerRun(10, func() { _, _ = buildOutbound(seps, "team-a", 100, int64(len(seps))) }); n > 0 {
		t.Fatalf("separators decoded before refusal: %v allocations", n)
	}
}

// A lookup outage during an open call does not cut it: the call runs on to the confirmed lease end (night
// review S3), so Google's answer and its cost arrive. The last check before the answer leaves fails closed and
// withholds it, and the real cost is settled in both ledgers.
func TestLookupOutageKeepsOpenCall(t *testing.T) {
	e := newEnv(t)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		e.authz.revalidate.Store(errors.New("fleet-control 503"))
		time.Sleep(100 * time.Millisecond) // several 10 ms revalidations fail meanwhile
		_, _ = io.WriteString(w, okReply)
	}
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || strings.Contains(w.Body.String(), "hi") {
		t.Fatalf("outage did not withhold the answer: %d %s", w.Code, w.Body)
	}
	if b := e.budget.only(t); e.used() != 50 || b.op != "settle" || b.paid != 50 {
		t.Errorf("team used %d, run %+v: want the real cost 50 settled, not the hold", e.used(), b)
	}
}

// One kjøring holds at most MaxCallsPerRun open calls (night review S1).
func TestPerRunCallLimit(t *testing.T) {
	e := newEnv(t)
	release, started := make(chan struct{}), make(chan struct{}, MaxCallsPerRun)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		_, _ = io.WriteString(w, okReply)
	}
	var wg sync.WaitGroup
	for range MaxCallsPerRun {
		wg.Go(func() { e.do(goodPath, goodBody, nil) })
	}
	for range MaxCallsPerRun {
		<-started
	}
	w := e.do(goodPath, goodBody, nil)
	close(release)
	wg.Wait()
	if w.Code != http.StatusTooManyRequests || e.hits.Load() != MaxCallsPerRun {
		t.Fatalf("third call of one kjøring: %d, hits %d", w.Code, e.hits.Load())
	}
	if w := e.do(goodPath, goodBody, nil); w.Code != 200 {
		t.Fatalf("slots not returned: %d", w.Code)
	}
}

// The hold is one token per body byte, so the body cap bounds what one dropped call can hold (night review S2).
func TestBodyCapAtMostOneMiB(t *testing.T) {
	e := newEnv(t)
	e.cfg.MaxBodyBytes = 1<<20 + 1
	if _, err := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{}}); err == nil {
		t.Fatal("body cap above 1 MiB accepted")
	}
}

type budgetRow struct {
	run, lease     string
	reserved, paid int64
	op             string // "", "settle" or "release"
}

// fakeBudget plays fleet-control's ledger per kjøring.
type fakeBudget struct {
	mu         sync.Mutex
	rows       map[string]*budgetRow
	reserveErr error
	lostAnswer error // Reserve commits the row, then answers with this error
}

func (f *fakeBudget) Reserve(_ context.Context, run, lease, id string, amount int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reserveErr != nil {
		return f.reserveErr
	}
	f.rows[id] = &budgetRow{run: run, lease: lease, reserved: amount, paid: amount}
	return f.lostAnswer
}

func (f *fakeBudget) close(run, lease, id, op string, paid int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.rows[id]
	if r == nil || r.run != run || r.lease != lease || r.op != "" {
		return errors.New("unknown or closed reservation")
	}
	r.op, r.paid = op, paid
	return nil
}

func (f *fakeBudget) Settle(_ context.Context, run, lease, id string, actual int64) error {
	return f.close(run, lease, id, "settle", actual)
}

func (f *fakeBudget) Release(_ context.Context, run, lease, id string) error {
	return f.close(run, lease, id, "release", 0)
}

// only returns the single reservation, failing when there is not exactly one.
func (f *fakeBudget) only(t *testing.T) budgetRow {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.rows) != 1 {
		t.Fatalf("%d reservations, want 1", len(f.rows))
	}
	for _, r := range f.rows {
		return *r
	}
	return budgetRow{}
}

// No model call without a reserve in fleet-control: over the cap is 403, a lookup failure 503 (#3573).
func TestNoCallWithoutRunReserve(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{{ErrCapExceeded, 403}, {errors.New("fleet-control down"), 503}} {
		e := newEnv(t)
		e.budget.reserveErr = tc.err
		if w := e.do(goodPath, goodBody, nil); w.Code != tc.want || e.hits.Load() != 0 || e.used() != 0 {
			t.Errorf("%v: %d, hits %d, team used %d", tc.err, w.Code, e.hits.Load(), e.used())
		}
	}
}

// Every outcome closes the run reservation: settle at the real cost, release when nothing was sent,
// settle at the hold when Google may have billed, release when the team cap refuses.
func TestRunReservationClosedOnEveryPath(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reply  func(w http.ResponseWriter, r *http.Request)
		teamOK bool
		op     string
		atHold bool
	}{
		{"ok", nil, true, "settle", false},
		{"rejected", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(400) }, true, "release", false},
		{"upstream_error", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, true, "settle", true},
		{"team_cap", nil, false, "release", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if tc.reply != nil {
				e.reply = tc.reply
			}
			if !tc.teamOK {
				if err := e.ledger.SetCap("copilot", 1, "hans", "test", t0); err != nil {
					t.Fatal(err)
				}
			}
			e.do(goodPath, goodBody, nil)
			r := e.budget.only(t)
			if r.op != tc.op || r.run != "0b0c0d0e-0000-4000-8000-000000000007" || r.lease != "0b0c0d0e-0000-4000-8000-00000000000f" || (tc.atHold != (r.paid == r.reserved)) {
				t.Errorf("%+v, want %s at hold=%v", r, tc.op, tc.atHold)
			}
		})
	}
}

const overrunReply = `{"candidates":[{"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":9990,"totalTokenCount":10000}}`

type failingSettle struct{ *MemLedger }

func (failingSettle) Settle(context.Context, string, int64) (int64, error) {
	return 0, errors.New("ledger down")
}

// The audit row splits a known cost into settled (up to the hold) and overrun, on every path, so a
// reconciliation from audit rows neither drops nor double counts the excess.
func TestAuditSplitsKnownCost(t *testing.T) {
	check := func(t *testing.T, e *env, decision string) {
		t.Helper()
		e.audit.mu.Lock()
		last := e.audit.recs[len(e.audit.recs)-1]
		e.audit.mu.Unlock()
		actual := cost(10, e.cfg.Price.InputPerMTok) + cost(9990, e.cfg.Price.OutputPerMTok)
		if last.Decision != decision || last.SettledMicro != last.ReservedMicro || last.OverrunMicro != actual-last.ReservedMicro {
			t.Errorf("%s: settled %d overrun %d, want %d and %d", last.Decision, last.SettledMicro, last.OverrunMicro, last.ReservedMicro, actual-last.ReservedMicro)
		}
	}
	t.Run("team settle fails", func(t *testing.T) {
		e := newEnv(t)
		e.reply = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, overrunReply) }
		h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: failingSettle{e.ledger}, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		e.h = h
		e.do(goodPath, goodBody, nil)
		check(t, e, "kept")
	})
	t.Run("answer withheld", func(t *testing.T) {
		e := newEnv(t)
		e.reply = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, overrunReply) }
		e.cfg.RevalidateEvery = 10 * time.Second
		var g *Lease
		e.authz.onGrant = func(l *Lease) { g = l }
		h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL, Transport: hookTransport{func() { endSilently(g) }}})
		if err != nil {
			t.Fatal(err)
		}
		e.h = h
		if w := e.do(goodPath, goodBody, nil); w.Code != 503 {
			t.Fatalf("lease lost after the answer: %d %s", w.Code, w.Body)
		}
		check(t, e, "settled")
	})
}

// exp and nbf get clockSkew at admission; dispatch still stops the call at exp itself.
func TestActorClaimsSkew(t *testing.T) {
	c := Config{Issuer: "iss", Audience: "aud"}
	cl := Claims{Issuer: "iss", Audience: []string{"aud"}, Subject: "actor/fleet-copilot/r-0b0c0d0e-0000-4000-8000-000000000007", NotBefore: t0, Expires: t0}
	if _, ok := c.actor(cl, t0.Add(clockSkew-time.Second)); !ok {
		t.Error("exp inside the skew refused")
	}
	if _, ok := c.actor(cl, t0.Add(clockSkew)); ok {
		t.Error("exp past the skew accepted")
	}
	if a, ok := c.actor(cl, t0.Add(-clockSkew)); !ok || a != (Actor{Team: "copilot", RunUID: "0b0c0d0e-0000-4000-8000-000000000007"}) {
		t.Errorf("nbf inside the skew: %+v %v", a, ok)
	}
	if _, ok := c.actor(cl, t0.Add(-clockSkew-time.Second)); ok {
		t.Error("nbf past the skew accepted")
	}
}

// Guard: fleet-control is asked again before a result leaves. A revoke that lands while Google answers, inside
// the poll window, withholds the result; the hold stays because Google did the work.
func TestRevalidateBeforeResult(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second
	e.build(t)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		e.authz.revalidate.Store(errors.New("fleet-control 503")) // an outage withholds as a revoke does
		_, _ = io.WriteString(w, okReply)
	}
	w := e.do(goodPath, goodBody, nil)
	if w.Code != 503 || strings.Contains(w.Body.String(), "hi") || e.hits.Load() != 1 || e.used() == 0 {
		t.Fatalf("%d %s used=%d", w.Code, w.Body, e.used())
	}
}
