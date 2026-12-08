package vertexproxy

import (
	"context"
	"encoding/json"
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
		h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL, Transport: tr})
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

// A lease shorter than the revalidation interval still ends the open call at its local expiry, and the hold stays.
func TestOpenCallStopsAtLeaseEnd(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second // the ticker never fires during this test
	e.authz.until.Store(time.Now().Add(150 * time.Millisecond))
	e.build(t)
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
	e.authz.until.Store(time.Now().Add(-time.Second))
	hits := e.hits.Load()
	if w := e.do(goodPath, goodBody, nil); w.Code == 200 || e.hits.Load() != hits {
		t.Errorf("ended lease: %d, hits %d -> %d", w.Code, hits, e.hits.Load())
	}
}

// A revalidation that moves the lease end keeps the call alive past the first expiry.
func TestLeaseEndMovesWithRevalidation(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 20 * time.Millisecond
	e.authz.until.Store(time.Now().Add(100 * time.Millisecond))
	e.build(t)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		e.authz.until.Store(time.Now().Add(time.Minute)) // the next revalidation confirms a fresh lease
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, okReply)
	}
	if w := e.do(goodPath, goodBody, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

type noLeaseAuthz struct{ *fakeAuthz }

func (a noLeaseAuthz) Authorize(ctx context.Context, azp, job, lease, alias string) (Grant, error) {
	g, err := a.fakeAuthz.Authorize(ctx, azp, job, lease, alias)
	g.Lease = nil
	return g, err
}

// A grant without a lease generation has no end to enforce, so it is refused before anything is sent.
func TestGrantWithoutLeaseRefused(t *testing.T) {
	e := newEnv(t)
	e.authz = &fakeAuthz{grant: e.authz.grant}
	h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: noLeaseAuthz{e.authz}, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || e.hits.Load() != 0 {
		t.Fatalf("%d, hits %d", w.Code, e.hits.Load())
	}
}

// A shorter lease confirmed by the pre-send revalidation moves the watcher's timer.
func TestPreSendRevalidationShortensLease(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second // only the pre-send revalidation runs
	e.build(t)
	e.reply = func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	sa := &onceAuthz{fakeAuthz: e.authz}
	sa.shorten.Store(true)
	e.h.d.Authz = sa
	start := time.Now()
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || w.Body.String() != `{"error":"lease_lost"}` || time.Since(start) > 3*time.Second {
		t.Fatalf("%d %s after %v", w.Code, w.Body, time.Since(start))
	}
}

// onceAuthz confirms a lease ending in 200 ms on the next revalidation after shorten is set.
type onceAuthz struct {
	*fakeAuthz
	shorten atomic.Bool
}

func (a *onceAuthz) Revalidate(ctx context.Context, g Grant) error {
	if a.shorten.CompareAndSwap(true, false) {
		a.until.Store(time.Now().Add(200 * time.Millisecond))
	}
	return a.fakeAuthz.Revalidate(ctx, g)
}

// A revalidation that confirms an earlier lease end moves the timer forward.
func TestLeaseEndShortenedByRevalidation(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 50 * time.Millisecond
	e.build(t)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		e.authz.until.Store(time.Now().Add(200 * time.Millisecond)) // the next revalidation confirms a shorter lease
		<-r.Context().Done()
	}
	start := time.Now()
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || !strings.Contains(w.Body.String(), "lease_lost") || time.Since(start) > 3*time.Second {
		t.Fatalf("%d %s after %v", w.Code, w.Body, time.Since(start))
	}
}

// expectLost fails unless the call ended on lease_lost within 3 s of start.
func expectLost(t *testing.T, name string, body <-chan string, start time.Time) {
	t.Helper()
	select {
	case b := <-body:
		if b != `{"error":"lease_lost"}` || time.Since(start) > 3*time.Second {
			t.Fatalf("%s: %s after %v", name, b, time.Since(start))
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("%s outlived the shorter lease", name)
	}
}

// A shorter end confirmed by one call's pre-send revalidation reaches every open call on the same lease.
func TestShorterLeaseReachesOtherCalls(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second // only pre-send revalidations run
	e.build(t)
	sa := &onceAuthz{fakeAuthz: e.authz}
	e.h.d.Authz = sa
	aOpen := make(chan struct{})
	var once sync.Once
	e.reply = func(w http.ResponseWriter, r *http.Request) { once.Do(func() { close(aOpen) }); <-r.Context().Done() }
	start := time.Now()
	bodyA := make(chan string, 1)
	go func() { bodyA <- e.do(goodPath, goodBody, nil).Body.String() }()
	<-aOpen
	sa.shorten.Store(true) // call B's pre-send revalidation confirms a lease ending in 200 ms
	go func() { e.do(goodPath, goodBody, nil) }()
	expectLost(t, "call A", bodyA, start)
}

// Admission of a request that is then refused on its body still confirms the lease end for open calls.
func TestAdmissionShortensOpenCalls(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second
	e.build(t)
	aOpen := make(chan struct{})
	e.reply = func(w http.ResponseWriter, r *http.Request) { close(aOpen); <-r.Context().Done() }
	start := time.Now()
	bodyA := make(chan string, 1)
	go func() { bodyA <- e.do(goodPath, goodBody, nil).Body.String() }()
	<-aOpen
	e.authz.until.Store(time.Now().Add(200 * time.Millisecond))
	if w := e.do(goodPath, `{"contents":[`, nil); w.Code != 400 {
		t.Fatalf("call B: %d, want 400 on its body", w.Code)
	}
	expectLost(t, "call A", bodyA, start)
}

type callKey struct{}

// handoffAuthz: call B revalidates once (pre-send) and then hangs, so only a wake from Leases can stop it.
// Call A's first periodic revalidation after armed confirms a shorter end and lets A finish before returning,
// so A's watcher has exited and never reads that result.
type handoffAuthz struct {
	*fakeAuthz
	armed    atomic.Bool
	bChecked atomic.Bool
	finishA  chan struct{}
	aDone    chan struct{}
}

func (a *handoffAuthz) Revalidate(ctx context.Context, g Grant) error {
	if ctx.Value(callKey{}) == "B" {
		if a.bChecked.Swap(true) {
			<-ctx.Done()
			return ctx.Err()
		}
		return a.fakeAuthz.Revalidate(ctx, g)
	}
	if a.armed.CompareAndSwap(true, false) {
		a.until.Store(time.Now().Add(200 * time.Millisecond))
		err := a.fakeAuthz.Revalidate(ctx, g)
		close(a.finishA)
		<-a.aDone
		return err
	}
	return a.fakeAuthz.Revalidate(ctx, g)
}

// A periodic revalidation that confirms a shorter end while its own call ends still reaches the other calls.
func TestPeriodicShorteningOutlivesItsCall(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 30 * time.Millisecond
	e.build(t)
	ha := &handoffAuthz{fakeAuthz: e.authz, finishA: make(chan struct{}), aDone: make(chan struct{})}
	e.h.d.Authz = ha
	open := make(chan struct{}, 2)
	var n atomic.Int32
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		first := n.Add(1) == 1 // call A is started and open before call B starts
		open <- struct{}{}
		if first {
			<-ha.finishA
			_, _ = io.WriteString(w, okReply)
			return
		}
		<-r.Context().Done()
	}
	call := func(who string) func(*http.Request) {
		return func(r *http.Request) {
			*r = *r.WithContext(context.WithValue(r.Context(), callKey{}, who))
		}
	}
	codeA := make(chan int, 1)
	go func() { codeA <- e.do(goodPath, goodBody, call("A")).Code; close(ha.aDone) }()
	<-open
	bodyB := make(chan string, 1)
	go func() { bodyB <- e.do(goodPath, goodBody, call("B")).Body.String() }()
	<-open
	start := time.Now()
	ha.armed.Store(true)
	if c := <-codeA; c != 200 {
		t.Fatalf("call A: %d", c)
	}
	expectLost(t, "call B", bodyB, start)
}

// A result that arrives after the lease ended is refused even if the watcher has not run yet.
func TestResultAfterLeaseEndRefused(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second
	e.build(t)
	e.reply = func(w http.ResponseWriter, r *http.Request) {
		e.authz.until.Store(time.Now().Add(-time.Second))
		e.authz.publish(e.authz.grant) // another request learned the lease has ended
		_, _ = io.WriteString(w, okReply)
	}
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || w.Body.String() != `{"error":"lease_lost"}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if e.used() == 0 {
		t.Fatal("hold must stay: Google did the work")
	}
}

// lateRevokeAuthz passes the pre-send check, then another lookup ends the lease before anything is sent.
type lateRevokeAuthz struct{ *fakeAuthz }

func (a lateRevokeAuthz) Revalidate(ctx context.Context, g Grant) error {
	err := a.fakeAuthz.Revalidate(ctx, g)
	a.leases.Revoke(g.Profile + "\x00" + g.JobID)
	return err
}

// A lease ended between the pre-send check and the send: nothing leaves and the hold is released.
func TestLeaseEndedJustBeforeSend(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second
	e.build(t)
	e.h.d.Authz = lateRevokeAuthz{e.authz}
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || w.Body.String() != `{"error":"lease_lost_before_send"}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if e.hits.Load() != 0 || e.used() != 0 {
		t.Fatalf("hits %d, used %d: nothing may be sent or held", e.hits.Load(), e.used())
	}
}

// eofHook runs at the end of the upstream body, after every byte is buffered and before dispatch decides.
type eofHook struct {
	io.ReadCloser
	at func()
}

func (b *eofHook) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF && b.at != nil {
		b.at()
		b.at = nil
	}
	return n, err
}

type hookTransport struct{ at func() }

func (h hookTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		resp.Body = &eofHook{ReadCloser: resp.Body, at: h.at}
	}
	return resp, err
}

// postBuffer runs at on the buffered body and returns the reply. The answer was decoded, so its real cost is
// settled in both ledgers even though it is withheld.
func postBuffer(t *testing.T, e *env, at func(), mod func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL, Transport: hookTransport{at}})
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
	w := e.do(goodPath, goodBody, mod)
	e.audit.mu.Lock()
	last := e.audit.recs[len(e.audit.recs)-1]
	e.audit.mu.Unlock()
	b := e.budget.only(t)
	if last.Decision != "settled" || e.used() != 50 || b.op != "settle" || b.paid != 50 {
		t.Errorf("decision %s, team used %d, job %+v: want both settled at the real cost 50", last.Decision, e.used(), b)
	}
	return w
}

// endSilently moves a lease end into the past without waking anyone, so only a synchronous check can see it.
func endSilently(l *Lease) {
	l.owner.mu.Lock()
	l.end = time.Now().Add(-time.Second)
	l.owner.mu.Unlock()
}

// The lease ends after the body is buffered and the watcher is not woken: the check before ok refuses the result.
func TestFinalCheckRefusesEndedLease(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second
	var g *Lease
	e.authz.onGrant = func(l *Lease) { g = l }
	w := postBuffer(t, e, func() { endSilently(g) }, nil)
	if w.Code != 503 || w.Body.String() != `{"error":"lease_lost"}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The watcher stops the call after the body is buffered (its revalidation failed; the lease itself is live):
// reported as lease_lost, full hold kept.
func TestWatcherStopAfterBufferIsLeaseLost(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Millisecond
	w := postBuffer(t, e, func() {
		e.authz.revalidate.Store(ErrNoAccess)
		time.Sleep(300 * time.Millisecond) // several ticks: the watcher stops the call
	}, nil)
	if w.Code != 503 || w.Body.String() != `{"error":"lease_lost"}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The caller goes away mid-call: the call still finishes and settles the real cost, so a dropped
// connection does not keep the whole hold (night review S2).
func TestCallerCancelSettlesRealCost(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, err := New(e.cfg, Deps{Verifier: e.ver, Authz: e.authz, Ledger: e.ledger, Budget: e.budget, Audit: e.audit, Tokens: fakeTokens{}, Upstream: e.srv.URL, Transport: hookTransport{cancel}})
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
	e.do(goodPath, goodBody, func(r *http.Request) { *r = *r.WithContext(ctx) })
	e.audit.mu.Lock()
	last := e.audit.recs[len(e.audit.recs)-1]
	e.audit.mu.Unlock()
	b := e.budget.only(t)
	if last.Decision != "settled" || e.used() >= last.ReservedMicro || e.used() == 0 || b.op != "settle" || b.paid != e.used() {
		t.Errorf("decision %s, team used %d of hold %d, job %+v: want both settled at the real cost", last.Decision, e.used(), last.ReservedMicro, b)
	}
}

// A lookup that hangs does not hold back the cancel at the lease end.
func TestLeaseEndWhileLookupHangs(t *testing.T) {
	e := newEnv(t)
	e.cfg.RevalidateEvery = 20 * time.Millisecond
	e.authz.until.Store(time.Now().Add(300 * time.Millisecond))
	e.build(t)
	ha := &hangingAuthz{fakeAuthz: e.authz}
	e.h.d.Authz = ha
	e.reply = func(w http.ResponseWriter, r *http.Request) { ha.open.Store(true); <-r.Context().Done() }
	start := time.Now()
	if w := e.do(goodPath, goodBody, nil); w.Code != 503 || w.Body.String() != `{"error":"lease_lost"}` || time.Since(start) > 3*time.Second {
		t.Fatalf("%d %s after %v", w.Code, w.Body, time.Since(start))
	}
	if e.hits.Load() == 0 {
		t.Fatal("the call never reached the upstream")
	}
}

// hangingAuthz answers revalidations until the upstream call is open, then hangs them.
type hangingAuthz struct {
	*fakeAuthz
	open atomic.Bool
}

func (a *hangingAuthz) Revalidate(ctx context.Context, g Grant) error {
	if !a.open.Load() {
		return a.fakeAuthz.Revalidate(ctx, g)
	}
	<-ctx.Done()
	return ctx.Err()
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
