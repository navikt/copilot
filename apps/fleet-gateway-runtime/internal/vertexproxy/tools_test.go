package vertexproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	sig1 = "CiQB0e2Kb+/x9q3Zr7LTd1Uv/AbC+dE=" // base64 with + / =, which a careless re-encode would change
	sig2 = "Eh8KHQoKcmVhZF9maWxlEg8KDXBhdGgvc3ludGhldGljLw-_"
)

const toolsDecl = `"tools":[{"functionDeclarations":[{"name":"read_file","description":"read a synthetic file","parameters":{"type":"OBJECT","properties":{"path":{"type":"STRING"}}}}]}]`

func callReply(name, sig string) string {
	return `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"` + name + `","args":{"path":"fixture/a.txt"}},"thoughtSignature":"` + sig + `"}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":5,"totalTokenCount":20}}`
}

// sentSignatures returns every thoughtSignature in the body that reached the fake Vertex, in order.
func sentSignatures(t *testing.T, body string) []string {
	t.Helper()
	var b struct {
		Contents []struct {
			Parts []struct {
				ThoughtSignature string `json:"thoughtSignature"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range b.Contents {
		for _, p := range c.Parts {
			if p.ThoughtSignature != "" {
				out = append(out, p.ThoughtSignature)
			}
		}
	}
	return out
}

// Three rounds of tool calls: the response reaches the agent byte for byte, and each signature the agent echoes
// back reaches Vertex unchanged, also as raw bytes in the body.
func TestMultiRoundToolCallsKeepThoughtSignature(t *testing.T) {
	e := newEnv(t)
	user := `{"role":"user","parts":[{"text":"list the synthetic fixture"}]}`
	call := func(sig string) string {
		return `{"role":"model","parts":[{"functionCall":{"name":"read_file","args":{"path":"fixture/a.txt"}},"thoughtSignature":"` + sig + `"}]}`
	}
	result := `{"role":"user","parts":[{"functionResponse":{"name":"read_file","response":{"content":"synthetic"}}}]}`

	rounds := []struct {
		history string
		reply   string
		want    []string
	}{
		{user, callReply("read_file", sig1), nil},
		{user + "," + call(sig1) + "," + result, callReply("read_file", sig2), []string{sig1}},
		{user + "," + call(sig1) + "," + result + "," + call(sig2) + "," + result, okReply, []string{sig1, sig2}},
	}
	for i, r := range rounds {
		e.reply = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, r.reply) }
		w := e.do(goodPath, `{"contents":[`+r.history+`],`+toolsDecl+`}`, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("round %d: status %d %s", i+1, w.Code, w.Body)
		}
		if w.Body.String() != r.reply {
			t.Errorf("round %d: response changed on the way to the agent", i+1)
		}
		sent := e.body.Load().(string)
		got := sentSignatures(t, sent)
		if fmt.Sprint(got) != fmt.Sprint(r.want) {
			t.Errorf("round %d: signatures sent = %v, want %v", i+1, got, r.want)
		}
		for _, s := range r.want {
			if !strings.Contains(sent, `"thoughtSignature":"`+s+`"`) {
				t.Errorf("round %d: raw bytes of %q not in the outbound body", i+1, s)
			}
		}
		if !strings.Contains(sent, `"functionDeclarations":[{"name":"read_file"`) {
			t.Errorf("round %d: declarations not forwarded", i+1)
		}
	}
}

func TestToolFieldsRefused(t *testing.T) {
	u := `{"role":"user","parts":[{"text":"x"}]}`
	decl := func(d string) string { return `"tools":[{"functionDeclarations":[` + d + `]}]` }
	many := strings.TrimSuffix(strings.Repeat(`{"name":"f"},`, maxDeclarations+1), ",")
	for name, body := range map[string]string{
		"call from user":           `[{"role":"user","parts":[{"functionCall":{"name":"f","args":{}}}]}]`,
		"response from model":      `[` + u + `,{"role":"model","parts":[{"functionResponse":{"name":"f","response":{}}}]}]`,
		"signature on user part":   `[{"role":"user","parts":[{"text":"x","thoughtSignature":"` + sig1 + `"}]}]`,
		"signature with html char": `[` + u + `,{"role":"model","parts":[{"text":"x","thoughtSignature":"ab<cd"}]}]`,
		"thought on user part":     `[{"role":"user","parts":[{"text":"x","thought":true}]}]`,
		"thought without text":     `[` + u + `,{"role":"model","parts":[{"functionCall":{"name":"f"},"thought":true}]}]`,
		"text and call in one":     `[` + u + `,{"role":"model","parts":[{"text":"x","functionCall":{"name":"f"}}]}]`,
		"empty part":               `[{"role":"user","parts":[{}]}]`,
		"empty model part":         `[` + u + `,{"role":"model","parts":[{}]}]`,
		"bad call id":              `[` + u + `,{"role":"model","parts":[{"functionCall":{"id":"a b","name":"f"}}]}]`,
		"bad response id":          `[` + u + `,{"role":"user","parts":[{"functionResponse":{"id":"a/b","name":"f","response":{}}}]}]`,
		"bad call name":            `[` + u + `,{"role":"model","parts":[{"functionCall":{"name":"f g"}}]}]`,
		"args not object":          `[` + u + `,{"role":"model","parts":[{"functionCall":{"name":"f","args":[1]}}]}]`,
		"response missing":         `[` + u + `,{"role":"user","parts":[{"functionResponse":{"name":"f"}}]}]`,
		"inline data":              `[{"role":"user","parts":[{"inlineData":{"mimeType":"text/plain","data":"eA=="}}]}]`,
		"file data":                `[{"role":"user","parts":[{"fileData":{"fileUri":"gs://b/o"}}]}]`,
		"executable code":          `[` + u + `,{"role":"model","parts":[{"executableCode":{"code":"x"}}]}]`,
		"signature in system":      `[` + u + `],"systemInstruction":{"parts":[{"text":"x","thoughtSignature":"` + sig1 + `"}]}`,
		"model role system call":   `[` + u + `],"systemInstruction":{"role":"model","parts":[{"functionCall":{"name":"f"}}]}`,
		"model role system sig":    `[` + u + `],"systemInstruction":{"role":"model","parts":[{"text":"x","thoughtSignature":"` + sig1 + `"}]}`,
		"user role system":         `[` + u + `],"systemInstruction":{"role":"user","parts":[{"text":"x"}]}`,
		"signature bad padding":    `[` + u + `,{"role":"model","parts":[{"text":"x","thoughtSignature":"ab=c"}]}]`,
		"signature bad length":     `[` + u + `,{"role":"model","parts":[{"text":"x","thoughtSignature":"abcde"}]}]`,
	} {
		e := newEnv(t)
		if w := e.do(goodPath, `{"contents":`+body+`,`+toolsDecl+`}`, nil); w.Code != 400 || e.hits.Load() != 0 {
			t.Errorf("%s: %d hits=%d", name, w.Code, e.hits.Load())
		}
	}
	for name, tools := range map[string]string{
		"search beside functions": `"tools":[{"functionDeclarations":[{"name":"f"}],"googleSearch":{}}]`,
		"codeExecution":           `"tools":[{"codeExecution":{}}]`,
		"urlContext":              `"tools":[{"urlContext":{}}]`,
		"enterpriseWebSearch":     `"tools":[{"enterpriseWebSearch":{}}]`,
		"empty declarations":      decl(``),
		"bad declaration name":    decl(`{"name":"1f"}`),
		"parameters not object":   decl(`{"name":"f","parameters":"x"}`),
		"unknown declaration key": decl(`{"name":"f","behavior":"NON_BLOCKING"}`),
		"too many declarations":   decl(many),
		"toolConfig":              decl(`{"name":"f"}`) + `,"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`,
	} {
		e := newEnv(t)
		if w := e.do(goodPath, `{"contents":[`+u+`],`+tools+`}`, nil); w.Code != 400 || e.hits.Load() != 0 {
			t.Errorf("%s: %d hits=%d", name, w.Code, e.hits.Load())
		}
	}
	e := newEnv(t)
	if w := e.do(goodPath, `{"contents":[`+u+`],`+decl(strings.TrimSuffix(strings.Repeat(`{"name":"f"},`, maxDeclarations), ","))+`}`, nil); w.Code != 200 {
		t.Errorf("exactly %d declarations: %d", maxDeclarations, w.Code)
	}
}

// Vertex refuses thinking_budget next to thinking_level; we refuse every budget form before any hold or call.
func TestThinkingBudgetAndSnakeCaseRefused(t *testing.T) {
	u := `{"role":"user","parts":[{"text":"x"}]}`
	for name, tc := range map[string]string{
		"thinking_level":       `{"thinking_level":"HIGH"}`,
		"thinking_budget":      `{"thinking_budget":1024}`,
		"thinkingBudget":       `{"thinkingBudget":1024}`,
		"level and budget":     `{"thinkingLevel":"HIGH","thinkingBudget":1024}`,
		"snake level + budget": `{"thinking_level":"HIGH","thinking_budget":1024}`,
		"xhigh":                `{"thinkingLevel":"XHIGH"}`,
	} {
		e := newEnv(t)
		w := e.do(goodPath, `{"contents":[`+u+`],"generationConfig":{"thinkingConfig":`+tc+`}}`, nil)
		if w.Code != 400 || e.hits.Load() != 0 || e.used() != 0 {
			t.Errorf("%s: %d hits=%d used=%d", name, w.Code, e.hits.Load(), e.used())
		}
		if strings.Contains(w.Body.String(), "budget") || strings.Contains(w.Body.String(), "thinking") {
			t.Errorf("%s: body leaks the reason: %s", name, w.Body)
		}
	}
	e := newEnv(t)
	if w := e.do(goodPath, `{"contents":[`+u+`],"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"}}}`, nil); w.Code != 200 {
		t.Errorf("thinkingLevel HIGH alone: %d", w.Code)
	}
}

type deadlineTransport struct{ left time.Duration }

func (d *deadlineTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if dl, ok := r.Context().Deadline(); ok {
		d.left = time.Until(dl)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// HIGH thinking can take minutes before the first token: the call may run up to MaxCallDeadline,
// but never past the caller's token.
func TestLongThinkingDeadline(t *testing.T) {
	for name, tc := range map[string]struct {
		tokenLeft time.Duration
		min, max  time.Duration
	}{
		"full deadline":    {time.Hour, MaxCallDeadline - time.Minute, MaxCallDeadline},
		"token ends first": {5 * time.Minute, 4 * time.Minute, 5 * time.Minute},
	} {
		e := newEnv(t)
		e.cfg.CallDeadline = MaxCallDeadline
		e.ver.cl.Expires = t0.Add(tc.tokenLeft)
		tr := &deadlineTransport{}
		h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL, Transport: tr})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		e.h = h
		if w := e.do(goodPath, goodBody, nil); w.Code != 200 {
			t.Fatalf("%s: %d", name, w.Code)
		}
		if tr.left < tc.min || tr.left > tc.max {
			t.Errorf("%s: call deadline %v, want in [%v, %v]", name, tr.left, tc.min, tc.max)
		}
	}
	c := newEnv(t).cfg
	c.CallDeadline = MaxCallDeadline + time.Second
	if c.validate() == nil {
		t.Error("CallDeadline above MaxCallDeadline must fail")
	}
}

// Vertex may return a model part with only a signature (an empty thought text is dropped by proto3 JSON),
// and calls with ids for parallel calling. Echoing them back must work.
func TestSignatureOnlyPartAndCallIDs(t *testing.T) {
	e := newEnv(t)
	body := `{"contents":[{"role":"user","parts":[{"text":"x"}]},` +
		`{"role":"model","parts":[{"thought":true,"thoughtSignature":"` + sig1 + `"},{"functionCall":{"id":"call_1","name":"read_file","args":{}}}]},` +
		`{"role":"user","parts":[{"functionResponse":{"id":"call_1","name":"read_file","response":{"ok":true}}}]}],` + toolsDecl + `}`
	if w := e.do(goodPath, body, nil); w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	sent := e.body.Load().(string)
	for _, want := range []string{`"thoughtSignature":"` + sig1 + `"`, `"id":"call_1"`} {
		if !strings.Contains(sent, want) {
			t.Errorf("outbound lacks %s", want)
		}
	}
}

type expiringAuthz struct {
	*fakeAuthz
	until atomic.Value // time.Time
}

func (a *expiringAuthz) LeaseValidUntil(Grant) (time.Time, bool) {
	t, ok := a.until.Load().(time.Time)
	return t, ok
}

// A lease shorter than the revalidation interval still ends the open call at its local expiry, and the hold stays.
func TestOpenCallStopsAtLeaseEnd(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second // the ticker never fires during this test
	ea := &expiringAuthz{fakeAuthz: e.authz}
	ea.until.Store(time.Now().Add(150 * time.Millisecond))
	h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: ea, Ledger: e.ledger, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
	e.reply = func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	start := time.Now()
	w := e.do(goodPath, goodBody, nil)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "lease_lost") || time.Since(start) > 3*time.Second {
		t.Fatalf("%d %s after %v", w.Code, w.Body, time.Since(start))
	}
	if e.used() == 0 {
		t.Fatal("hold must stay: Google may have accepted the call")
	}
	// Already ended before the call: nothing is sent.
	ea.until.Store(time.Now().Add(-time.Second))
	hits := e.hits.Load()
	if w := e.do(goodPath, goodBody, nil); w.Code == 200 || e.hits.Load() != hits {
		t.Errorf("ended lease: %d, hits %d -> %d", w.Code, hits, e.hits.Load())
	}
}

// A revalidation that moves the lease end keeps the call alive past the first expiry.
func TestLeaseEndMovesWithRevalidation(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second
	ea := &expiringAuthz{fakeAuthz: e.authz}
	ea.until.Store(time.Now().Add(100 * time.Millisecond))
	h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: ea, Ledger: e.ledger, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		ea.until.Store(time.Now().Add(time.Minute)) // as if a revalidation confirmed a fresh lease
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, okReply)
	}
	if w := e.do(goodPath, goodBody, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// An Authz that cannot report the lease end is refused, so wiring cannot drop the lease timer.
func TestNewRequiresLeaseExpirer(t *testing.T) {
	e := newEnv(t)
	if _, err := New(e.cfg, Deps{Verifier: e.ver, Authz: struct{ Authz }{e.authz}, Ledger: e.ledger, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL}); err == nil {
		t.Fatal("New accepted an Authz without LeaseValidUntil")
	}
}

// hangingAuthz answers revalidations until the upstream call is open, then hangs them.
type hangingAuthz struct {
	*expiringAuthz
	open atomic.Bool
}

func (a *hangingAuthz) Revalidate(ctx context.Context, _ Grant) error {
	if !a.open.Load() {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

// shorteningAuthz confirms a shorter lease on the first revalidation, which is the one just before send.
// It waits until the watcher has armed its timer, so the shorter end can only reach it through a re-arm.
type shorteningAuthz struct {
	*expiringAuthz
	armed, once sync.Once
	ready       chan struct{}
}

func (a *shorteningAuthz) LeaseValidUntil(g Grant) (time.Time, bool) {
	t, ok := a.expiringAuthz.LeaseValidUntil(g)
	a.armed.Do(func() { close(a.ready) })
	return t, ok
}

func (a *shorteningAuthz) Revalidate(context.Context, Grant) error {
	a.once.Do(func() {
		<-a.ready
		a.until.Store(time.Now().Add(200 * time.Millisecond))
	})
	return nil
}

// A shorter lease confirmed by the pre-send revalidation moves the watcher's timer.
func TestPreSendRevalidationShortensLease(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second // only the pre-send revalidation runs
	ea := &expiringAuthz{fakeAuthz: e.authz}
	ea.until.Store(time.Now().Add(time.Minute))
	h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: &shorteningAuthz{expiringAuthz: ea, ready: make(chan struct{})}, Ledger: e.ledger, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
	e.reply = func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	start := time.Now()
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || w.Body.String() != `{"error":"lease_lost"}` || time.Since(start) > 3*time.Second {
		t.Fatalf("%d %s after %v", w.Code, w.Body, time.Since(start))
	}
}

// A revalidation that confirms an earlier lease end moves the timer forward.
func TestLeaseEndShortenedByRevalidation(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 50 * time.Millisecond
	ea := &expiringAuthz{fakeAuthz: e.authz}
	ea.until.Store(time.Now().Add(time.Minute))
	h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: ea, Ledger: e.ledger, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		ea.until.Store(time.Now().Add(200 * time.Millisecond)) // the next revalidation confirms a shorter lease
		<-r.Context().Done()
	}
	start := time.Now()
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || !strings.Contains(w.Body.String(), "lease_lost") || time.Since(start) > 3*time.Second {
		t.Fatalf("%d %s after %v", w.Code, w.Body, time.Since(start))
	}
}

// A shorter end confirmed by one call reaches every open call on the same lease.
func TestShorterLeaseReachesOtherCalls(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second // only pre-send revalidations run
	ea := &expiringAuthz{fakeAuthz: e.authz}
	ea.until.Store(time.Now().Add(time.Minute))
	sa := &sharedAuthz{expiringAuthz: ea}
	h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: sa, Ledger: e.ledger, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
	aOpen := make(chan struct{})
	var once sync.Once
	e.reply = func(w http.ResponseWriter, r *http.Request) { once.Do(func() { close(aOpen) }); <-r.Context().Done() }
	start := time.Now()
	bodyA := make(chan string, 1)
	go func() { bodyA <- e.do(goodPath, goodBody, nil).Body.String() }()
	<-aOpen
	sa.shorten.Store(true) // call B's pre-send revalidation confirms a lease ending in 200 ms
	go func() { e.do(goodPath, goodBody, nil) }()
	select {
	case body := <-bodyA:
		if body != `{"error":"lease_lost"}` || time.Since(start) > 3*time.Second {
			t.Fatalf("call A: %s after %v", body, time.Since(start))
		}
	case <-time.After(4 * time.Second):
		t.Fatal("call A outlived the shorter lease confirmed by call B")
	}
}

type sharedAuthz struct {
	*expiringAuthz
	shorten atomic.Bool
}

func (a *sharedAuthz) Revalidate(context.Context, Grant) error {
	if a.shorten.CompareAndSwap(true, false) {
		a.until.Store(time.Now().Add(200 * time.Millisecond))
	}
	return nil
}

// A lookup that hangs does not hold back the cancel at the lease end.
func TestLeaseEndWhileLookupHangs(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 20 * time.Millisecond
	ea := &expiringAuthz{fakeAuthz: e.authz}
	ea.until.Store(time.Now().Add(300 * time.Millisecond))
	ha := &hangingAuthz{expiringAuthz: ea}
	h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: ha, Ledger: e.ledger, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
	e.reply = func(w http.ResponseWriter, r *http.Request) { ha.open.Store(true); <-r.Context().Done() }
	start := time.Now()
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || w.Body.String() != `{"error":"lease_lost"}` || time.Since(start) > 3*time.Second {
		t.Fatalf("%d %s after %v", w.Code, w.Body, time.Since(start))
	}
	if e.hits.Load() == 0 {
		t.Fatal("the call never reached the upstream")
	}
}

func TestPartLimits(t *testing.T) {
	p := `{"text":"x"},`
	turn := func(n int) string {
		return `{"role":"user","parts":[` + strings.TrimSuffix(strings.Repeat(p, n), ",") + `]}`
	}
	sys := func(n int) string {
		return `,"systemInstruction":{"parts":[` + strings.TrimSuffix(strings.Repeat(p, n), ",") + `]}`
	}
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"max parts":        {`{"contents":[` + turn(maxParts-1) + `,` + turn(1) + `]}`, 200},
		"one part over":    {`{"contents":[` + turn(maxParts) + `,` + turn(1) + `]}`, 400},
		"max system parts": {`{"contents":[` + turn(1) + `]` + sys(maxSystemParts) + `}`, 200},
		"system part over": {`{"contents":[` + turn(1) + `]` + sys(maxSystemParts+1) + `}`, 400},
	} {
		e := newEnv(t)
		e.cfg.MaxBodyBytes = 1 << 20
		e.build(t)
		if w := e.do(goodPath, tc.body, nil); w.Code != tc.want {
			t.Errorf("%s: %d, want %d", name, w.Code, tc.want)
		}
	}
}

// The pre-decode count refuses a flood of struct-backed elements, skips arrays kept as raw bytes, and matches
// raw keys in any casing as encoding/json does.
func TestCountOK(t *testing.T) {
	many := strings.TrimSuffix(strings.Repeat("1,", maxElements+1), ",")
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"parts flood":       {`{"contents":[{"parts":[` + strings.TrimSuffix(strings.Repeat("{},", maxElements), ",") + `]}]}`, false},
		"stop flood":        {`{"generationConfig":{"stopSequences":[` + many + `]}}`, false},
		"args array":        {`{"contents":[{"parts":[{"functionCall":{"name":"f","args":{"a":[` + many + `]}}}]}]}`, true},
		"ARGS any casing":   {`{"contents":[{"parts":[{"functionCall":{"name":"f","ARGS":[` + many + `]}}]}]}`, true},
		"after raw":         {`{"contents":[{"parts":[{"functionCall":{"name":"f","args":[1]}}]}],"generationConfig":{"stopSequences":[` + many + `]}}`, false},
		"bad json":          {`{"contents":[`, false},
		"1e400 in args":     {`{"contents":[{"parts":[{"functionCall":{"name":"f","args":{"n":1e400}}}]}]}`, true},
		"1e400 in response": {`{"contents":[{"parts":[{"functionResponse":{"name":"f","response":{"n":[1e400]}}}]}]}`, true},
	} {
		if got := countOK([]byte(tc.body)); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
