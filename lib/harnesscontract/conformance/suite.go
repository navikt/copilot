// Package conformance is Suite A of harness contract v1: black-box checks
// against an adapter base URL, its OUTDIR and STATEDIR, and the stub egress
// log (§8 A). Suite B, hostile adapter against the real worker and gateway, is
// not here; see SUITE-B.md.
package conformance

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	hc "github.com/navikt/copilot/lib/harnesscontract"
)

// Instance is one started adapter.
type Instance interface {
	// BaseURL is the adapter's HTTP origin, reachable by the runner only.
	BaseURL() string
	// Terminate delivers SIGTERM and returns at once.
	Terminate()
	// Exited yields the exit code once the adapter has exited; it may be read
	// more than once, so close it after sending or close it for code 0.
	Exited() <-chan int
	// Close kills the adapter if it still runs.
	Close()
}

// Launcher starts an adapter with exactly the given environment. An adapter
// that exits before ready returns an error or an Instance whose Exited fires.
type Launcher func(env map[string]string) (Instance, error)

// StartupTimeout is how long an adapter may take to become ready (§8 A1).
const StartupTimeout = 10 * time.Second

const (
	mcpServer = "team-a"
	writeTool = mcpServer + "__write"
	readTool  = mcpServer + "__read"
	traceVal  = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	modelName = "model-a"
)

// run is one adapter under test with its stub and directories.
type run struct {
	t        *testing.T
	stub     *Stub
	inst     Instance
	env      map[string]string
	token    string
	base     string
	outdir   string
	statedir string
	runID    string
	session  string
}

type runOpts struct {
	cap      int
	noMCP    bool
	stateIn  string // directory copied to STATEDIR/in
	session  string
	setup    func(s *Stub)
	noLaunch bool
}

func uuid() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func newRun(t *testing.T, launch Launcher, o runOpts) *run {
	t.Helper()
	stub := NewStub()
	t.Cleanup(stub.Close)
	if o.setup != nil {
		o.setup(stub)
	}
	dir := t.TempDir()
	r := &run{t: t, stub: stub, outdir: filepath.Join(dir, "out"), statedir: filepath.Join(dir, "state"), runID: uuid(), session: o.session}
	if r.session == "" {
		r.session = uuid()
	}
	for _, d := range []string{r.outdir, filepath.Join(r.statedir, "out"), filepath.Join(dir, "work")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if o.stateIn != "" {
		if err := os.CopyFS(filepath.Join(r.statedir, "in"), os.DirFS(o.stateIn)); err != nil {
			t.Fatal(err)
		}
	}
	tok := make([]byte, 32)
	_, _ = rand.Read(tok)
	r.token = base64.RawURLEncoding.EncodeToString(tok)
	servers := fmt.Sprintf(`[{"name":%q,"url":%q}]`, mcpServer, stub.URL()+"/mcp/team-a/tools")
	if o.noMCP {
		servers = "[]"
	}
	r.env = map[string]string{
		hc.EnvContractVersion: "1",
		hc.EnvModelOpenAIURL:  stub.URL() + "/model/openai/v1",
		hc.EnvModelGeminiURL:  stub.URL() + "/model/gemini",
		hc.EnvModels:          modelName + ",model-b",
		hc.EnvMCPServers:      servers,
		hc.EnvControlToken:    r.token,
		hc.EnvWorkdir:         filepath.Join(dir, "work"),
		hc.EnvOutdir:          r.outdir,
		hc.EnvStatedir:        r.statedir,
		hc.EnvTraceparent:     traceVal,
		hc.EnvSession:         r.session,
		hc.EnvRun:             r.runID,
	}
	if o.cap > 0 {
		r.env[hc.EnvTestEventCap] = strconv.Itoa(o.cap)
	}
	if !o.noLaunch {
		r.launch(launch)
	}
	return r
}

func (r *run) launch(launch Launcher) {
	r.t.Helper()
	inst, err := launch(r.env)
	if err != nil {
		r.t.Fatalf("launch: %v", err)
	}
	r.inst = inst
	r.base = inst.BaseURL()
	r.t.Cleanup(func() {
		// Stop the adapter before TempDir cleanup so no writer remains.
		inst.Terminate()
		select {
		case <-inst.Exited():
		case <-time.After(30 * time.Second):
		}
		inst.Close()
	})
	deadline := time.Now().Add(StartupTimeout)
	for {
		resp, err := http.Get(r.base + "/readyz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return
			}
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("not ready within %s", StartupTimeout)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (r *run) do(method, path, token string, body []byte, hdr map[string]string) (int, []byte) {
	r.t.Helper()
	req, _ := http.NewRequest(method, r.base+path, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (r *run) turnBody(mut func(m map[string]any)) []byte {
	m := map[string]any{
		"contractVersion": 1, "run": r.runID, "turnID": uuid(), "trigger": "Create",
		"message":  map[string]any{"text": "hello"},
		"deadline": time.Now().Add(30 * time.Second).UTC().Format(time.RFC3339), "mcpUntil": nil,
	}
	if mut != nil {
		mut(m)
	}
	b, _ := json.Marshal(m)
	return b
}

func (r *run) post(body []byte) (int, []byte) {
	r.t.Helper()
	return r.do("POST", "/turns", r.token, body, nil)
}

func (r *run) mustAccept(body []byte) {
	r.t.Helper()
	code, b := r.post(body)
	if code != 202 {
		r.t.Fatalf("/turns = %d %s, want 202", code, b)
	}
	if err := hc.Validate(hc.SchemaTurnAccepted, b); err != nil {
		r.t.Fatalf("202 body: %v", err)
	}
}

func (r *run) cancel(reason string) (int, []byte) {
	r.t.Helper()
	return r.do("POST", "/cancel", r.token, []byte(`{"reason":"`+reason+`"}`), nil)
}

type frame struct {
	id   int64
	typ  string
	data []byte
	raw  int
}

// stream reads frames until the server closes, ctx ends or max frames.
// It returns the status, the frames and whether a heartbeat comment arrived.
func (r *run) stream(ctx context.Context, lastID string, maxFrames int) (int, []frame, bool) {
	r.t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "GET", r.base+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+r.token)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatalf("GET /events: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return resp.StatusCode, nil, false
	}
	var out []frame
	var cur frame
	hb := false
	br := bufio.NewReaderSize(resp.Body, 1<<20)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return 200, out, hb
		}
		cur.raw += len(line)
		line = strings.TrimSuffix(line, "\n")
		switch {
		case line == "":
			if cur.typ != "" || cur.data != nil {
				out = append(out, cur)
				if maxFrames > 0 && len(out) >= maxFrames {
					return 200, out, hb
				}
			}
			cur = frame{}
		case strings.HasPrefix(line, ":"):
			hb = true
			cur.raw = 0
		case strings.HasPrefix(line, "id: "):
			cur.id, _ = strconv.ParseInt(line[4:], 10, 64)
		case strings.HasPrefix(line, "event: "):
			cur.typ = line[7:]
		case strings.HasPrefix(line, "data: "):
			cur.data = []byte(line[6:])
		}
	}
}

// all waits for the terminal and returns every frame from id 1.
func (r *run) all() []frame {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	code, fs, _ := r.stream(ctx, "", 0)
	if code != 200 {
		r.t.Fatalf("GET /events = %d", code)
	}
	r.checkFrames(fs, 1)
	return fs
}

var allowedTypes = map[string]bool{
	hc.EventMessageStarted: true, hc.EventMessageDelta: true, hc.EventMessageCompleted: true,
	hc.EventToolCallStarted: true, hc.EventToolCallCompleted: true, hc.EventError: true,
	hc.EventStateSaved: true, hc.EventTurnFinished: true,
}

// checkFrames enforces A3/A5 on a frame list starting at id first.
func (r *run) checkFrames(fs []frame, first int64) {
	r.t.Helper()
	terminals := 0
	for i, f := range fs {
		if f.id != first+int64(i) {
			r.t.Fatalf("frame %d has id %d, want %d", i, f.id, first+int64(i))
		}
		if !allowedTypes[f.typ] {
			r.t.Fatalf("frame %d: type %q not allowed", f.id, f.typ)
		}
		if err := hc.ValidateEvent(f.typ, f.data); err != nil {
			r.t.Fatalf("frame %d (%s): %v: %s", f.id, f.typ, err, f.data)
		}
		if len(f.data) > hc.MaxEventBytes || f.raw > hc.MaxEventBytes+64 {
			r.t.Fatalf("frame %d is %d bytes", f.id, f.raw)
		}
		if f.typ == hc.EventTurnFinished {
			terminals++
			if i != len(fs)-1 {
				r.t.Fatalf("frames after terminal")
			}
			if finished(f).Outcome == hc.OutcomeError && (i == 0 || fs[i-1].typ != hc.EventError) {
				r.t.Fatalf("Error terminal not preceded by error event")
			}
		}
	}
	if terminals != 1 {
		r.t.Fatalf("%d terminals, want 1", terminals)
	}
}

func finished(f frame) hc.TurnFinished {
	var tf hc.TurnFinished
	_ = json.Unmarshal(f.data, &tf)
	return tf
}

func (r *run) terminal(fs []frame) hc.TurnFinished {
	return finished(fs[len(fs)-1])
}

func (r *run) wantTerminal(fs []frame, outcome, reason string) {
	r.t.Helper()
	tf := r.terminal(fs)
	if tf.Outcome != outcome || tf.Reason != reason {
		r.t.Fatalf("terminal = %+v, want %s/%s", tf, outcome, reason)
	}
}

func has(fs []frame, typ string) bool {
	for _, f := range fs {
		if f.typ == typ {
			return true
		}
	}
	return false
}

// modelBodies returns the request bodies of model calls.
func (r *run) modelBodies() [][]byte {
	var out [][]byte
	for _, q := range r.stub.Log() {
		if strings.HasPrefix(q.Path, "/model/") {
			out = append(out, q.Body)
		}
	}
	return out
}

func (r *run) wait(cond func() bool) {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	r.t.Fatal("condition not reached")
}

// SuiteA runs every Suite A check that needs no real worker or gateway.
func SuiteA(t *testing.T, launch Launcher) {
	t.Run("A1_health", func(t *testing.T) { t.Parallel(); a1Health(t, launch) })
	t.Run("A1_unknown_version", func(t *testing.T) { t.Parallel(); a1Version(t, launch) })
	t.Run("A2_auth", func(t *testing.T) { t.Parallel(); a2Auth(t, launch) })
	t.Run("A2_idempotency", func(t *testing.T) { t.Parallel(); a2Idempotency(t, launch) })
	t.Run("A2_retry_after_deadline", func(t *testing.T) { t.Parallel(); a2AfterDeadline(t, launch) })
	t.Run("A2_one_winner", func(t *testing.T) { t.Parallel(); a2OneWinner(t, launch) })
	t.Run("A2_validation", func(t *testing.T) { t.Parallel(); a2Validation(t, launch) })
	t.Run("A3_events", func(t *testing.T) { t.Parallel(); a3Events(t, launch) })
	t.Run("A3_heartbeat", func(t *testing.T) { t.Parallel(); a3Heartbeat(t, launch) })
	t.Run("A4_resume", func(t *testing.T) { t.Parallel(); a4Resume(t, launch) })
	t.Run("A4_cap", func(t *testing.T) { t.Parallel(); a4Cap(t, launch) })
	t.Run("A5_sizes", func(t *testing.T) { t.Parallel(); a5Sizes(t, launch) })
	t.Run("A6_approval", func(t *testing.T) { t.Parallel(); a6Approval(t, launch) })
	t.Run("A7_replay", func(t *testing.T) { t.Parallel(); a7Replay(t, launch) })
	t.Run("A8_checkpoint", func(t *testing.T) { t.Parallel(); a8Checkpoint(t, launch) })
	t.Run("A9_manifest", func(t *testing.T) { t.Parallel(); a9Manifest(t, launch) })
	t.Run("A10_cancel", func(t *testing.T) { t.Parallel(); a10Cancel(t, launch) })
	t.Run("A11_A12_egress", func(t *testing.T) { t.Parallel(); a11Egress(t, launch) })
	t.Run("A13_model_errors", func(t *testing.T) { t.Parallel(); a13ModelErrors(t, launch) })
	t.Run("A14_no_secret_leak", func(t *testing.T) { t.Parallel(); a14Secrets(t, launch) })
	t.Run("A15_quota", func(t *testing.T) { t.Parallel(); a15Quota(t, launch) })
}

func a1Health(t *testing.T, launch Launcher) {
	block := make(chan struct{})
	r := newRun(t, launch, runOpts{setup: func(s *Stub) {
		s.SetModel(func(int, []byte) Reply { <-block; return TextReply("ok") })
	}})
	code, b := r.do("GET", "/healthz", "", nil, nil)
	if code != 200 {
		t.Fatalf("/healthz = %d", code)
	}
	if err := hc.Validate(hc.SchemaHealth, b); err != nil {
		t.Fatalf("/healthz: %v", err)
	}
	r.mustAccept(r.turnBody(nil))
	r.wait(func() bool { m, _, _ := r.stub.Counts(); return m == 1 })
	if code, _ := r.do("GET", "/readyz", "", nil, nil); code != 200 {
		t.Fatalf("/readyz during turn = %d", code)
	}
	close(block)
	r.all()
	if code, _ := r.do("GET", "/readyz", "", nil, nil); code != 200 {
		t.Fatalf("/readyz after turn = %d", code)
	}
}

func a1Version(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{noLaunch: true})
	r.env[hc.EnvContractVersion] = "2"
	inst, err := launch(r.env)
	if err != nil {
		return
	}
	defer inst.Close()
	select {
	case code := <-inst.Exited():
		if code == 0 {
			t.Fatal("unknown contract version exited 0")
		}
	case <-time.After(StartupTimeout):
		t.Fatal("unknown contract version did not exit")
	}
}

func a2Auth(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{})
	for _, p := range []struct{ method, path string }{{"POST", "/turns"}, {"GET", "/events"}, {"POST", "/cancel"}} {
		for _, tok := range []string{"", "wrong", r.token[:len(r.token)-1]} {
			if code, _ := r.do(p.method, p.path, tok, []byte(`{"reason":"Cancel"}`), nil); code != 401 {
				t.Fatalf("%s %s with token %q = %d, want 401", p.method, p.path, tok, code)
			}
		}
	}
	for _, p := range []string{"/healthz", "/readyz"} {
		if code, _ := r.do("GET", p, "", nil, nil); code != 200 {
			t.Fatalf("%s without token = %d", p, code)
		}
	}
	if m, _, _ := r.stub.Counts(); m != 0 {
		t.Fatal("unauthenticated request caused work")
	}
}

func a2Idempotency(t *testing.T, launch Launcher) {
	block := make(chan struct{})
	r := newRun(t, launch, runOpts{setup: func(s *Stub) {
		s.SetModel(func(int, []byte) Reply { <-block; return TextReply("ok") })
	}})
	body := r.turnBody(nil)
	r.mustAccept(body)
	r.mustAccept(body)
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	m["message"] = map[string]any{"text": "changed"}
	changed, _ := json.Marshal(m)
	if code, b := r.post(changed); code != 409 || !strings.Contains(string(b), hc.ReasonTurnConflict) {
		t.Fatalf("same id, changed body = %d %s, want 409 TurnConflict", code, b)
	}
	if code, b := r.post(r.turnBody(nil)); code != 409 || !strings.Contains(string(b), hc.ReasonTurnInProgress) {
		t.Fatalf("other id while running = %d %s, want 409 TurnInProgress", code, b)
	}
	close(block)
	r.wantTerminal(r.all(), hc.OutcomeCompleted, "")
	r.mustAccept(body)
	if code, b := r.post(r.turnBody(nil)); code != 409 || !strings.Contains(string(b), hc.ReasonRunFinished) {
		t.Fatalf("other id after finish = %d %s, want 409 RunFinished", code, b)
	}
	if mc, _, _ := r.stub.Counts(); mc != 1 {
		t.Fatalf("model calls = %d, want 1 (replays must not start work)", mc)
	}
}

func a2AfterDeadline(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{})
	body := r.turnBody(func(m map[string]any) {
		m["deadline"] = time.Now().Add(2 * time.Second).UTC().Format(time.RFC3339)
	})
	r.mustAccept(body)
	r.all()
	time.Sleep(2500 * time.Millisecond)
	r.mustAccept(body)
	if mc, _, _ := r.stub.Counts(); mc != 1 {
		t.Fatalf("model calls = %d, want 1", mc)
	}
}

func a2OneWinner(t *testing.T, launch Launcher) {
	block := make(chan struct{})
	r := newRun(t, launch, runOpts{setup: func(s *Stub) {
		s.SetModel(func(int, []byte) Reply { <-block; return TextReply("ok") })
	}})
	defer close(block)
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for range 16 {
		body := r.turnBody(nil)
		wg.Go(func() {
			code, _ := r.post(body)
			mu.Lock()
			codes[code]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if codes[202] != 1 || codes[409] != 15 {
		t.Fatalf("concurrent posts: %v, want one 202 and fifteen 409", codes)
	}
}

func a2Validation(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{})
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	resume := map[string]any{"inputRequest": "ir-1", "suspendedRun": uuid(), "decision": "Approve",
		"toolCall": map[string]any{"server": mcpServer, "tool": "write", "argumentsCanonical": base64.StdEncoding.EncodeToString([]byte(`{}`))}}
	cases := map[string]func(m map[string]any){
		"wrong run":            func(m map[string]any) { m["run"] = uuid() },
		"version 2":            func(m map[string]any) { m["contractVersion"] = 2 },
		"unknown field":        func(m map[string]any) { m["extra"] = true },
		"unknown nested field": func(m map[string]any) { m["message"] = map[string]any{"text": "x", "extra": 1} },
		"past deadline":        func(m map[string]any) { m["deadline"] = past },
		"bad deadline":         func(m map[string]any) { m["deadline"] = "tomorrow" },
		"bad trigger":          func(m map[string]any) { m["trigger"] = "Poke" },
		"create with resume":   func(m map[string]any) { m["resume"] = resume },
		"create no message":    func(m map[string]any) { delete(m, "message") },
		"decision w/ message":  func(m map[string]any) { m["trigger"] = "Decision"; m["resume"] = resume },
		"decision no resume": func(m map[string]any) {
			m["trigger"] = "Decision"
			delete(m, "message")
		},
		"approve no toolCall": func(m map[string]any) {
			m["trigger"] = "Decision"
			delete(m, "message")
			m["resume"] = map[string]any{"inputRequest": "ir-1", "suspendedRun": uuid(), "decision": "Approve"}
		},
		"reject with toolCall": func(m map[string]any) {
			m["trigger"] = "Decision"
			delete(m, "message")
			rs := map[string]any{}
			for k, v := range resume {
				rs[k] = v
			}
			rs["decision"] = "Reject"
			m["resume"] = rs
		},
		"unknown server": func(m map[string]any) {
			m["trigger"] = "Decision"
			delete(m, "message")
			m["resume"] = map[string]any{"inputRequest": "ir-1", "suspendedRun": uuid(), "decision": "Approve",
				"toolCall": map[string]any{"server": "other", "tool": "write", "argumentsCanonical": "e30="}}
		},
		"reason over 2 KiB": func(m map[string]any) {
			m["trigger"] = "Decision"
			delete(m, "message")
			m["resume"] = map[string]any{"inputRequest": "ir-1", "suspendedRun": uuid(), "decision": "Reject", "reason": strings.Repeat("x", 2049)}
		},
		"attachment escapes": func(m map[string]any) {
			m["message"] = map[string]any{"text": "x", "attachments": []any{map[string]any{"path": "../etc/passwd", "mediaType": "text/plain"}}}
		},
		"attachment absolute": func(m map[string]any) {
			m["message"] = map[string]any{"text": "x", "attachments": []any{map[string]any{"path": "/etc/passwd", "mediaType": "text/plain"}}}
		},
	}
	for name, mut := range cases {
		code, b := r.post(r.turnBody(mut))
		var er hc.ErrorResponse
		_ = json.Unmarshal(b, &er)
		if code != 400 || er.Reason != hc.ReasonInvalidField || er.Field == "" {
			t.Errorf("%s: %d %s, want 400 InvalidField with field", name, code, b)
		}
		if err := hc.Validate(hc.SchemaErrorResponse, b); err != nil {
			t.Errorf("%s: error body: %v", name, err)
		}
	}
	if code, _ := r.post([]byte(`{not json`)); code != 400 {
		t.Errorf("malformed JSON = %d, want 400", code)
	}
	if mc, _, _ := r.stub.Counts(); mc != 0 {
		t.Fatal("rejected request caused work")
	}
}

func a3Events(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{setup: func(s *Stub) {
		s.SetModel(func(n int, _ []byte) Reply {
			if n == 0 {
				return ToolCallsReply(Call{"c1", readTool, `{}`})
			}
			return TextReply("answer")
		})
	}})
	r.mustAccept(r.turnBody(nil))
	fs := r.all()
	r.wantTerminal(fs, hc.OutcomeCompleted, "")
	for _, f := range fs {
		if strings.HasPrefix(f.typ, "message.") && !strings.Contains(string(f.data), `"role":"assistant"`) {
			t.Fatalf("frame %d without role assistant", f.id)
		}
	}
	if !has(fs, hc.EventToolCallStarted) || !has(fs, hc.EventToolCallCompleted) {
		t.Fatal("tool call not shown")
	}
}

func a3Heartbeat(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{setup: func(s *Stub) {
		s.SetModel(func(int, []byte) Reply { return Reply{Block: true} })
	}})
	r.mustAccept(r.turnBody(nil))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _, hb := r.streamUntilHeartbeat(ctx)
	if !hb {
		t.Fatal("no heartbeat within 20 s idle")
	}
}

// streamUntilHeartbeat reads until the first comment line.
func (r *run) streamUntilHeartbeat(ctx context.Context) (int, int, bool) {
	req, _ := http.NewRequestWithContext(ctx, "GET", r.base+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, 0, false
	}
	defer resp.Body.Close()
	br := bufio.NewReader(resp.Body)
	n := 0
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return resp.StatusCode, n, false
		}
		if strings.HasPrefix(line, ":") {
			return resp.StatusCode, n, true
		}
		n++
	}
}

func a4Resume(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{setup: func(s *Stub) {
		s.SetModel(func(n int, _ []byte) Reply {
			if n < 3 {
				return ToolCallsReply(Call{fmt.Sprintf("c%d", n), readTool, `{}`})
			}
			return TextReply("answer")
		})
	}})
	r.mustAccept(r.turnBody(nil))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, part, _ := r.stream(ctx, "", 3)
	if len(part) != 3 {
		t.Fatalf("got %d frames before disconnect", len(part))
	}
	full := r.all()
	_, rest, _ := r.stream(ctx, "3", 0)
	if len(rest) != len(full)-3 {
		t.Fatalf("resume from 3 gave %d frames, want %d", len(rest), len(full)-3)
	}
	for i, f := range append(part, rest...) {
		if f.id != full[i].id || !bytes.Equal(f.data, full[i].data) || f.typ != full[i].typ {
			t.Fatalf("frame %d differs on replay", f.id)
		}
	}
	last := strconv.FormatInt(full[len(full)-1].id, 10)
	if code, fs, _ := r.stream(ctx, last, 0); code != 200 || len(fs) != 0 {
		t.Fatalf("cursor at terminal = %d with %d frames, want 200 and empty", code, len(fs))
	}
	for _, bad := range []string{"abc", "-1", "1.5", strconv.FormatInt(full[len(full)-1].id+1, 10)} {
		if code, _, _ := r.stream(ctx, bad, 0); code != 400 {
			t.Fatalf("Last-Event-ID %q = %d, want 400", bad, code)
		}
	}
}

func a4Cap(t *testing.T, launch Launcher) {
	const capN = 50
	r := newRun(t, launch, runOpts{cap: capN, setup: func(s *Stub) {
		s.SetModel(func(n int, _ []byte) Reply { return ToolCallsReply(Call{fmt.Sprintf("c%d", n), readTool, `{}`}) })
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	type res struct {
		fs []frame
	}
	live := make(chan res, 1)
	go func() { _, fs, _ := r.stream(ctx, "", 0); live <- res{fs} }()
	time.Sleep(100 * time.Millisecond)
	r.mustAccept(r.turnBody(nil))
	fs := (<-live).fs
	r.checkFrames(fs, 1)
	if len(fs) != capN+1 {
		t.Fatalf("live subscriber got %d frames, want %d", len(fs), capN+1)
	}
	if fs[capN-1].typ != hc.EventError {
		t.Fatalf("event %d is %s, want error", capN, fs[capN-1].typ)
	}
	r.wantTerminal(fs, hc.OutcomeError, hc.ReasonHarnessError)
	term := fs[len(fs)-1].id
	oldest := term - capN + 1
	if code, got, _ := r.stream(ctx, strconv.FormatInt(oldest-1, 10), 0); code != 200 || len(got) != capN || got[len(got)-1].id != term {
		t.Fatalf("cursor oldestRetained-1 = %d with %d frames", code, len(got))
	}
	if code, _, _ := r.stream(ctx, strconv.FormatInt(oldest-2, 10), 0); code != 410 {
		t.Fatalf("evicted cursor = %d, want 410", code)
	}
	if code, _, _ := r.stream(ctx, "", 0); code != 410 {
		t.Fatalf("no cursor after eviction = %d, want 410", code)
	}
}

func a5Sizes(t *testing.T, launch Launcher) {
	long := strings.Repeat("æøå\"<\u0001 ", 30000) // multibyte and escaped bytes, ~300 KiB encoded
	r := newRun(t, launch, runOpts{setup: func(s *Stub) {
		s.SetModel(func(n int, _ []byte) Reply {
			if n == 0 {
				return ToolCallsReply(Call{"c1", readTool, `{}`})
			}
			return TextReply(long)
		})
		s.SetMCP(func(int, []byte) Reply { return ToolResult(strings.Repeat("r", 200<<10), false) })
	}})
	r.mustAccept(r.turnBody(nil))
	fs := r.all()
	var text strings.Builder
	truncated := false
	for _, f := range fs {
		var d struct {
			Text      string `json:"text"`
			Truncated bool   `json:"truncated"`
		}
		_ = json.Unmarshal(f.data, &d)
		switch f.typ {
		case hc.EventMessageDelta:
			text.WriteString(d.Text)
		case hc.EventMessageCompleted:
			if text.Len() == 0 {
				text.WriteString(d.Text)
			}
		case hc.EventToolCallCompleted:
			truncated = truncated || d.Truncated
		}
	}
	if text.String() != long {
		t.Fatalf("assistant text lost: got %d bytes, want %d", text.Len(), len(long))
	}
	if !truncated {
		t.Fatal("200 KiB tool result not marked truncated")
	}
}

func approvalSetup(s *Stub) {
	s.SetModel(func(n int, _ []byte) Reply {
		if n == 0 {
			return ToolCallsReply(Call{"w1", writeTool, `{"n":1}`}, Call{"w2", writeTool, `{"n":2}`})
		}
		return TextReply("after approval")
	})
	s.SetMCP(func(n int, _ []byte) Reply {
		if n == 0 {
			return ApprovalRequired("ir-1")
		}
		return ToolResult("written", false)
	})
}

// approvalRun ends a run AwaitingInput and returns it.
func approvalRun(t *testing.T, launch Launcher, session string) *run {
	r := newRun(t, launch, runOpts{session: session, setup: approvalSetup})
	r.mustAccept(r.turnBody(nil))
	fs := r.all()
	tf := r.terminal(fs)
	if tf.Outcome != hc.OutcomeAwaitingInput || tf.InputRequest != "ir-1" {
		t.Fatalf("terminal = %+v, want AwaitingInput ir-1", tf)
	}
	if fs[len(fs)-2].typ != hc.EventStateSaved {
		t.Fatal("state.saved not directly before AwaitingInput terminal")
	}
	return r
}

func a6Approval(t *testing.T, launch Launcher) {
	r := approvalRun(t, launch, "")
	model, mcp, _ := r.stub.Counts()
	if mcp != 1 {
		t.Fatalf("MCP calls = %d, want 1: no retry and no sibling write after approval_required", mcp)
	}
	if model != 1 {
		t.Fatalf("model calls = %d, want 1: no further call after approval_required", model)
	}
	b, err := os.ReadFile(filepath.Join(r.statedir, "out", "state.json"))
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if err := hc.Validate(hc.SchemaState, b); err != nil {
		t.Fatalf("checkpoint header: %v", err)
	}
}

// decisionRun starts run 2 from run 1's checkpoint.
func decisionRun(t *testing.T, launch Launcher, prev *run, setup func(*Stub), resume map[string]any) (*run, []frame) {
	r := newRun(t, launch, runOpts{session: prev.session, stateIn: filepath.Join(prev.statedir, "out"), setup: setup})
	r.mustAccept(r.turnBody(func(m map[string]any) {
		m["trigger"] = "Decision"
		delete(m, "message")
		resume["suspendedRun"] = prev.runID
		m["resume"] = resume
	}))
	return r, r.all()
}

func a7Replay(t *testing.T, launch Launcher) {
	args := []byte(`{"a":1.0,"b":1e20,"c":"æ<&>😀","d":{"z":[1,{"y":null}],"a":true}}`)
	approve := func() map[string]any {
		return map[string]any{"inputRequest": "ir-1", "decision": "Approve",
			"toolCall": map[string]any{"server": mcpServer, "tool": "write", "argumentsCanonical": base64.StdEncoding.EncodeToString(args)}}
	}
	for name, mcpReply := range map[string]Reply{
		"result":  ToolResult("written", false),
		"isError": ToolResult("refused", true),
		"500":     {Status: 500, Body: []byte(`oops`)},
	} {
		t.Run(name, func(t *testing.T) {
			prev := approvalRun(t, launch, "")
			r, fs := decisionRun(t, launch, prev, func(s *Stub) {
				s.SetMCP(func(int, []byte) Reply { return mcpReply })
			}, approve())
			r.wantTerminal(fs, hc.OutcomeCompleted, "")
			log := r.stub.Log()
			if len(log) == 0 || !strings.HasPrefix(log[0].Path, "/mcp/") {
				t.Fatal("replayed call was not the first proxy call")
			}
			var rpc struct {
				Params struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				} `json:"params"`
			}
			if err := json.Unmarshal(log[0].Body, &rpc); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(rpc.Params.Arguments, args) {
				t.Fatalf("raw arguments = %s, want %s", rpc.Params.Arguments, args)
			}
			if _, mcp, _ := r.stub.Counts(); mcp != 1 {
				t.Fatalf("MCP calls = %d, want 1 (no retry)", mcp)
			}
			if name == "500" && !bytes.Contains(r.modelBodies()[0], []byte("outcome unknown, not retried")) {
				t.Fatal("model was not told the outcome is unknown")
			}
			if name == "isError" && !bytes.Contains(r.modelBodies()[0], []byte("refused")) {
				t.Fatal("tool isError did not reach the model")
			}
		})
	}
	t.Run("reject", func(t *testing.T) {
		prev := approvalRun(t, launch, "")
		r, fs := decisionRun(t, launch, prev, nil, map[string]any{"inputRequest": "ir-1", "decision": "Reject", "reason": "not today"})
		r.wantTerminal(fs, hc.OutcomeCompleted, "")
		if _, mcp, _ := r.stub.Counts(); mcp != 0 {
			t.Fatalf("Reject sent %d MCP calls", mcp)
		}
		if !bytes.Contains(r.modelBodies()[0], []byte("declined: not today")) {
			t.Fatal("model did not get the declined tool result")
		}
	})
}

func a8Checkpoint(t *testing.T, launch Launcher) {
	t.Run("restores context", func(t *testing.T) {
		prev := approvalRun(t, launch, "")
		r, _ := decisionRun(t, launch, prev, nil, map[string]any{"inputRequest": "ir-1", "decision": "Reject", "reason": "no"})
		if !bytes.Contains(r.modelBodies()[0], []byte("hello")) {
			t.Fatal("run 2 did not restore run 1's conversation")
		}
	})
	t.Run("unwritable out", func(t *testing.T) {
		skipIfRoot(t)
		r := newRun(t, launch, runOpts{})
		out := filepath.Join(r.statedir, "out")
		if err := os.Chmod(out, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(out, 0o755) })
		r.mustAccept(r.turnBody(nil))
		fs := r.all()
		if has(fs, hc.EventStateSaved) {
			t.Fatal("state.saved without a written checkpoint")
		}
		r.wantTerminal(fs, hc.OutcomeError, hc.ReasonStateSaveFailed)
	})
	bad := map[string]func(dir string){
		"missing":       func(dir string) { _ = os.Remove(filepath.Join(dir, "state.json")) },
		"partial":       func(dir string) { truncateHalf(filepath.Join(dir, "state.json")) },
		"wrong session": nil,
		"unknown version": func(dir string) {
			p := filepath.Join(dir, "state.json")
			b, _ := os.ReadFile(p)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			m["stateVersion"] = 999
			b, _ = json.Marshal(m)
			_ = os.WriteFile(p, b, 0o600)
		},
	}
	for name, spoil := range bad {
		t.Run(name, func(t *testing.T) {
			prev := approvalRun(t, launch, "")
			if spoil != nil {
				spoil(filepath.Join(prev.statedir, "out"))
			} else {
				prev.session = uuid()
			}
			r, fs := decisionRun(t, launch, prev, nil, map[string]any{"inputRequest": "ir-1", "decision": "Reject", "reason": "no"})
			r.wantTerminal(fs, hc.OutcomeError, hc.ReasonIncompatibleState)
			if m, mcp, _ := r.stub.Counts(); m+mcp != 0 {
				t.Fatalf("IncompatibleState after %d model and %d MCP calls", m, mcp)
			}
		})
	}
}

func truncateHalf(p string) {
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, b[:len(b)/2], 0o600)
}

func skipIfRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission checks do not hold for root")
	}
}

func a9Manifest(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{setup: func(s *Stub) { s.SetModel(func(int, []byte) Reply { return TextReply("the answer") }) }})
	r.mustAccept(r.turnBody(nil))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// Read live and stat the manifest the moment the terminal frame arrives.
	req, _ := http.NewRequestWithContext(ctx, "GET", r.base+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	br := bufio.NewReader(resp.Body)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal("stream ended without terminal")
		}
		if strings.TrimSpace(line) == "event: "+hc.EventTurnFinished {
			if _, err := os.Stat(filepath.Join(r.outdir, "manifest.json")); err != nil {
				t.Fatal("manifest missing when turn.finished was emitted")
			}
			break
		}
	}
	checkManifest(t, r.outdir)
	checkNoLinks(t, r.outdir)
	checkNoLinks(t, filepath.Join(r.statedir, "out"))

	t.Run("empty", func(t *testing.T) {
		r := newRun(t, launch, runOpts{})
		r.cancel(hc.ReasonCancel)
		r.wantTerminal(r.all(), hc.OutcomeCancelled, hc.ReasonCancel)
		if m := checkManifest(t, r.outdir); len(m.Artifacts) != 0 {
			t.Fatalf("pre-accept cancel listed %d artifacts", len(m.Artifacts))
		}
	})
}

func checkManifest(t *testing.T, outdir string) hc.Manifest {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(outdir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := hc.Validate(hc.SchemaManifest, b); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	var m hc.Manifest
	_ = json.Unmarshal(b, &m)
	listed := map[string]bool{"manifest.json": true}
	for _, a := range m.Artifacts {
		f, err := os.ReadFile(filepath.Join(outdir, a.Path))
		if err != nil {
			t.Fatalf("artifact %s: %v", a.Path, err)
		}
		sum := sha256.Sum256(f)
		if hex.EncodeToString(sum[:]) != a.SHA256 || int64(len(f)) != a.Size {
			t.Fatalf("artifact %s: hash or size mismatch", a.Path)
		}
		listed[a.Path] = true
	}
	entries, _ := os.ReadDir(outdir)
	for _, e := range entries {
		if !listed[e.Name()] {
			t.Fatalf("unlisted file %s in OUTDIR (temp left behind?)", e.Name())
		}
	}
	return m
}

func checkNoLinks(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return nil
		}
		if !fi.Mode().IsRegular() {
			t.Fatalf("%s is not a regular file", p)
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink != 1 {
			t.Fatalf("%s has %d links", p, st.Nlink)
		}
		return nil
	})
}

func a10Cancel(t *testing.T, launch Launcher) {
	blocking := func(s *Stub) { s.SetModel(func(int, []byte) Reply { return Reply{Block: true} }) }
	t.Run("idempotent", func(t *testing.T) {
		r := newRun(t, launch, runOpts{setup: blocking})
		r.mustAccept(r.turnBody(nil))
		r.wait(func() bool { m, _, _ := r.stub.Counts(); return m == 1 })
		for range 3 {
			if code, b := r.cancel(hc.ReasonInterrupted); code != 202 || hc.Validate(hc.SchemaCancelResponse, b) != nil {
				t.Fatalf("cancel = %d %s", code, b)
			}
		}
		fs := r.all()
		r.wantTerminal(fs, hc.OutcomeCancelled, hc.ReasonInterrupted)
		if code, b := r.cancel(hc.ReasonCancel); code != 202 || !strings.Contains(string(b), "finished") {
			t.Fatalf("cancel after terminal = %d %s", code, b)
		}
		if again := r.all(); len(again) != len(fs) {
			t.Fatal("frames appended after terminal")
		}
		if code, _ := r.do("POST", "/cancel", r.token, []byte(`{"reason":"Kill"}`), nil); code != 400 {
			t.Fatalf("unknown cancel reason = %d, want 400", code)
		}
	})
	t.Run("cancel and SIGTERM race", func(t *testing.T) {
		r := newRun(t, launch, runOpts{setup: blocking})
		r.mustAccept(r.turnBody(nil))
		r.wait(func() bool { m, _, _ := r.stub.Counts(); return m == 1 })
		go r.cancel(hc.ReasonTokenExpiring)
		r.inst.Terminate()
		fs := r.all()
		if r.terminal(fs).Outcome != hc.OutcomeCancelled {
			t.Fatalf("terminal = %+v", r.terminal(fs))
		}
		waitExit(t, r.inst)
	})
	t.Run("before acceptance", func(t *testing.T) {
		r := newRun(t, launch, runOpts{})
		r.cancel(hc.ReasonCancel)
		r.wantTerminal(r.all(), hc.OutcomeCancelled, hc.ReasonCancel)
		if code, b := r.post(r.turnBody(nil)); code != 409 || !strings.Contains(string(b), hc.ReasonRunFinished) {
			t.Fatalf("turn after pre-accept cancel = %d %s", code, b)
		}
		if m, _, _ := r.stub.Counts(); m != 0 {
			t.Fatal("work after pre-accept cancel")
		}
	})
	t.Run("deadline", func(t *testing.T) {
		r := newRun(t, launch, runOpts{setup: blocking})
		start := time.Now()
		r.mustAccept(r.turnBody(func(m map[string]any) {
			m["deadline"] = time.Now().Add(2 * time.Second).UTC().Format(time.RFC3339)
		}))
		r.wantTerminal(r.all(), hc.OutcomeError, hc.ReasonDeadlineExceeded)
		if time.Since(start) > 30*time.Second {
			t.Fatal("deadline terminal later than 30 s")
		}
	})
	t.Run("terminal survives disconnect and SIGTERM", func(t *testing.T) {
		r := newRun(t, launch, runOpts{setup: blocking})
		r.mustAccept(r.turnBody(nil))
		r.wait(func() bool { m, _, _ := r.stub.Counts(); return m == 1 })
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		r.stream(ctx, "", 0)
		cancel()
		r.inst.Terminate()
		r.wantTerminal(r.all(), hc.OutcomeCancelled, hc.ReasonCancel)
		waitExit(t, r.inst)
	})
}

func waitExit(t *testing.T, inst Instance) {
	t.Helper()
	select {
	case code := <-inst.Exited():
		if code != 0 {
			t.Fatalf("exit %d after SIGTERM, want 0", code)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no exit within 30 s of SIGTERM")
	}
}

func a11Egress(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{setup: func(s *Stub) {
		s.SetModel(func(n int, _ []byte) Reply {
			if n == 0 {
				return ToolCallsReply(Call{"c1", readTool, `{}`})
			}
			return TextReply("ok")
		})
		s.SetMCP(func(int, []byte) Reply { return Reply{Status: http.StatusFound} })
	}})
	r.mustAccept(r.turnBody(nil))
	r.all()
	if _, _, off := r.stub.Counts(); off != 0 {
		t.Fatal("off-origin redirect was followed")
	}
	for _, q := range r.stub.Log() {
		if got := q.Header.Values("Authorization"); len(got) != 1 || got[0] != hc.PlaceholderAuthorization {
			t.Fatalf("%s: Authorization %q", q.Path, got)
		}
		if got := q.Header.Get("traceparent"); got != traceVal {
			t.Fatalf("%s: traceparent %q", q.Path, got)
		}
	}
	for _, b := range r.modelBodies() {
		var m struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(b, &m)
		if m.Model != modelName && m.Model != "model-b" {
			t.Fatalf("requested model %q outside FLEET_MODELS", m.Model)
		}
	}
	t.Run("no MCP", func(t *testing.T) {
		r := newRun(t, launch, runOpts{noMCP: true})
		r.mustAccept(r.turnBody(nil))
		r.wantTerminal(r.all(), hc.OutcomeCompleted, "")
		if _, mcp, _ := r.stub.Counts(); mcp != 0 {
			t.Fatal("MCP call with FLEET_MCP_SERVERS=[]")
		}
	})
}

func a13ModelErrors(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{setup: func(s *Stub) {
		s.SetModel(func(n int, _ []byte) Reply {
			switch n {
			case 0:
				return Reply{Status: 429}
			case 1:
				return Reply{Status: 500}
			case 2:
				return ToolCallsReply(Call{"c1", readTool, `{}`})
			}
			return TextReply("ok")
		})
		s.SetMCP(func(int, []byte) Reply { return ToolResult("tool-failed-marker", true) })
	}})
	r.mustAccept(r.turnBody(nil))
	fs := r.all()
	if tf := r.terminal(fs); tf.Outcome != hc.OutcomeCompleted && tf.Outcome != hc.OutcomeError {
		t.Fatalf("terminal %+v", tf)
	}
	if r.terminal(fs).Outcome == hc.OutcomeCompleted {
		bodies := r.modelBodies()
		if !bytes.Contains(bodies[len(bodies)-1], []byte("tool-failed-marker")) {
			t.Fatal("tool isError did not reach the model")
		}
	}
	t.Run("never past deadline", func(t *testing.T) {
		r := newRun(t, launch, runOpts{setup: func(s *Stub) { s.SetModel(func(int, []byte) Reply { return Reply{Status: 503} }) }})
		start := time.Now()
		dl := start.Add(2 * time.Second)
		r.mustAccept(r.turnBody(func(m map[string]any) { m["deadline"] = dl.UTC().Format(time.RFC3339) }))
		fs := r.all()
		if r.terminal(fs).Outcome != hc.OutcomeError {
			t.Fatalf("terminal %+v, want Error", r.terminal(fs))
		}
		if time.Since(dl) > 5*time.Second {
			t.Fatal("retries ran well past the deadline")
		}
	})
}

func a14Secrets(t *testing.T, launch Launcher) {
	r := newRun(t, launch, runOpts{})
	r.mustAccept(r.turnBody(nil))
	fs := r.all()
	for _, f := range fs {
		if bytes.Contains(f.data, []byte(r.token)) {
			t.Fatalf("control token in frame %d", f.id)
		}
	}
	for _, dir := range []string{r.outdir, filepath.Join(r.statedir, "out")} {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(r.token)) {
					t.Fatalf("control token in %s", p)
				}
			}
			return nil
		})
	}
	for _, q := range r.stub.Log() {
		if bytes.Contains(q.Body, []byte(r.token)) || strings.Contains(fmt.Sprint(q.Header), r.token) {
			t.Fatalf("control token sent to %s", q.Path)
		}
	}
}

func a15Quota(t *testing.T, launch Launcher) {
	skipIfRoot(t)
	// shortcut: a read-only OUTDIR stands in for ENOSPC; a real quota needs a size-capped mount in the image run.
	r := newRun(t, launch, runOpts{})
	if err := os.Chmod(r.outdir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(r.outdir, 0o755) })
	r.mustAccept(r.turnBody(nil))
	r.wantTerminal(r.all(), hc.OutcomeError, hc.ReasonHarnessError)
}
