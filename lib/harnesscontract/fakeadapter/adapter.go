// Package fakeadapter is an in-memory reference adapter for harness contract
// v1. It speaks OpenAI Chat Completions (non-streaming) to the model proxy and
// JSON-RPC tools/call to the MCP proxy, and exists so the conformance suite has
// a passing target. It is not a production harness.
package fakeadapter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	hc "github.com/navikt/copilot/lib/harnesscontract"
)

const (
	stateVersion   = 1
	maxBody        = 1 << 20
	chunkBytes     = 8 << 10 // leaves room for JSON escaping under MaxEventBytes
	finishingLimit = 20 * time.Second
	heartbeat      = 15 * time.Second
	answerFile     = "answer.txt"
)

var (
	errCancel        = errors.New("cancel")
	errDeadline      = errors.New("deadline")
	errApprovalBlock = errors.New("approval required")
)

type phase int

const (
	idle phase = iota
	running
	finishing
	finished
)

type mcpServer struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Adapter is one adapter process: one run, at most one turn.
type Adapter struct {
	token      []byte
	run        string
	session    string
	modelURL   string
	model      string
	mcp        map[string]string
	outdir     string
	statedir   string
	workdir    string
	trace      string
	eventCap   int
	httpClient *http.Client

	mu       sync.Mutex
	phase    phase
	turnID   string
	digest   [32]byte
	cancel   context.CancelCauseFunc
	frames   []hc.Frame // ring: frames[0] has id oldest
	nextID   int64
	nonTerm  int
	changed  chan struct{}
	terminal bool
	done     chan struct{}
}

// New builds an adapter from the environment map. It fails on an unknown
// contract version, as the adapter must exit before ready.
func New(env map[string]string) (*Adapter, error) {
	if env[hc.EnvContractVersion] != strconv.Itoa(hc.ContractVersion) {
		return nil, fmt.Errorf("unsupported contract version %q", env[hc.EnvContractVersion])
	}
	tok := env[hc.EnvControlToken]
	if len(tok) < 32 {
		return nil, errors.New("control token missing or short")
	}
	var servers []mcpServer
	if err := json.Unmarshal([]byte(env[hc.EnvMCPServers]), &servers); err != nil {
		return nil, fmt.Errorf("%s: %w", hc.EnvMCPServers, err)
	}
	a := &Adapter{
		token:    []byte(tok),
		run:      env[hc.EnvRun],
		session:  env[hc.EnvSession],
		modelURL: strings.TrimRight(env[hc.EnvModelOpenAIURL], "/"),
		model:    strings.Split(env[hc.EnvModels], ",")[0],
		mcp:      map[string]string{},
		outdir:   env[hc.EnvOutdir],
		statedir: env[hc.EnvStatedir],
		workdir:  env[hc.EnvWorkdir],
		trace:    env[hc.EnvTraceparent],
		eventCap: hc.DefaultEventCap,
		nextID:   1,
		changed:  make(chan struct{}),
		done:     make(chan struct{}),
		httpClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	for _, s := range servers {
		a.mcp[s.Name] = s.URL
	}
	if c := env[hc.EnvTestEventCap]; c != "" {
		n, err := strconv.Atoi(c)
		if err != nil || n < 2 {
			return nil, fmt.Errorf("%s: %q", hc.EnvTestEventCap, c)
		}
		a.eventCap = n
	}
	return a, nil
}

// Done is closed once the terminal event has been emitted.
func (a *Adapter) Done() <-chan struct{} { return a.done }

// Terminate handles SIGTERM: cancel with reason Cancel, then wait for the
// terminal. The caller exits 0 afterwards.
func (a *Adapter) Terminate() {
	a.doCancel(hc.ReasonCancel)
	<-a.done
}

// Handler returns the adapter's HTTP routes.
func (a *Adapter) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, hc.Health{ContractVersion: hc.ContractVersion, Harness: "fake", Version: "0.1.0", Features: []string{}})
	})
	m.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	m.HandleFunc("POST /turns", a.authed(a.turns))
	m.HandleFunc("POST /cancel", a.authed(a.cancelHandler))
	m.HandleFunc("GET /events", a.authed(a.events))
	return m
}

func (a *Adapter) authed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), a.token) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func invalid(w http.ResponseWriter, field string) {
	writeJSON(w, 400, hc.ErrorResponse{Reason: hc.ReasonInvalidField, Field: field})
}

func (a *Adapter) turns(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		invalid(w, "body")
		return
	}
	var id struct {
		TurnID string `json:"turnID"`
	}
	if json.Unmarshal(body, &id) != nil || id.TurnID == "" {
		invalid(w, "turnID")
		return
	}
	digest := sha256.Sum256(body)
	// Duplicate check first, before any validation, also after the deadline.
	if code, resp, ok := a.duplicate(id.TurnID, digest); ok {
		writeJSON(w, code, resp)
		return
	}
	req, field := a.validate(body)
	if field != "" {
		invalid(w, field)
		return
	}
	deadline, _ := time.Parse(time.RFC3339, req.Deadline)

	a.mu.Lock()
	if code, resp, ok := a.duplicateLocked(id.TurnID, digest); ok {
		a.mu.Unlock()
		writeJSON(w, code, resp)
		return
	}
	switch {
	case a.phase == idle:
	case a.phase == finished, a.turnID == "":
		a.mu.Unlock()
		writeJSON(w, 409, hc.ErrorResponse{Reason: hc.ReasonRunFinished})
		return
	default:
		a.mu.Unlock()
		writeJSON(w, 409, hc.ErrorResponse{Reason: hc.ReasonTurnInProgress})
		return
	}
	a.phase, a.turnID, a.digest = running, req.TurnID, digest
	ctx, cancel := context.WithCancelCause(context.Background())
	ctx, stop := context.WithDeadlineCause(ctx, deadline, errDeadline)
	a.cancel = cancel
	a.mu.Unlock()

	go func() {
		defer stop()
		a.runTurn(ctx, req)
	}()
	writeJSON(w, 202, hc.TurnAccepted{TurnID: req.TurnID})
}

func (a *Adapter) duplicate(turnID string, digest [32]byte) (int, any, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.duplicateLocked(turnID, digest)
}

func (a *Adapter) duplicateLocked(turnID string, digest [32]byte) (int, any, bool) {
	if a.turnID == "" || a.turnID != turnID {
		return 0, nil, false
	}
	if a.digest != digest {
		return 409, hc.ErrorResponse{Reason: hc.ReasonTurnConflict}, true
	}
	return 202, hc.TurnAccepted{TurnID: turnID}, true
}

func (a *Adapter) validate(body []byte) (*hc.TurnRequest, string) {
	if err := hc.Validate(hc.SchemaTurnRequest, body); err != nil {
		var ve *hc.ValidationError
		if errors.As(err, &ve) {
			return nil, ve.Field
		}
		return nil, "body"
	}
	var req hc.TurnRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil {
		return nil, "body"
	}
	if req.Run != a.run {
		return nil, "run"
	}
	deadline, err := time.Parse(time.RFC3339, req.Deadline)
	if err != nil || !deadline.After(time.Now()) {
		return nil, "deadline"
	}
	if req.Message != nil {
		for _, at := range req.Message.Attachments {
			if !filepath.IsLocal(at.Path) || a.workdir == "" {
				return nil, "message.attachments"
			}
		}
	}
	if req.Resume != nil && req.Resume.ToolCall != nil {
		tc := req.Resume.ToolCall
		if _, ok := a.mcp[tc.Server]; !ok {
			return nil, "resume.toolCall.server"
		}
		raw, err := base64.StdEncoding.DecodeString(tc.ArgumentsCanonical)
		if err != nil || !json.Valid(raw) {
			return nil, "resume.toolCall.argumentsCanonical"
		}
	}
	return &req, ""
}

func (a *Adapter) cancelHandler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if hc.Validate(hc.SchemaCancelRequest, body) != nil {
		invalid(w, "reason")
		return
	}
	var req hc.CancelRequest
	_ = json.Unmarshal(body, &req)
	writeJSON(w, 202, hc.CancelResponse{State: a.doCancel(req.Reason)})
}

// doCancel tries the cancel transition; first transition wins.
func (a *Adapter) doCancel(reason string) string {
	a.mu.Lock()
	switch a.phase {
	case idle:
		a.phase = finishing
		a.mu.Unlock()
		go a.finish(&result{outcome: hc.OutcomeCancelled, reason: reason}, &checkpoint{StateVersion: stateVersion, Session: a.session, Run: a.run})
		return "cancelling"
	case running:
		a.cancel(fmt.Errorf("%w: %s", errCancel, reason))
		a.mu.Unlock()
		return "cancelling"
	default:
		a.mu.Unlock()
		return "finished"
	}
}

// ---- turn execution ----

type chatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type pendingCall struct {
	CallID string `json:"callID"`
	Server string `json:"server"`
	Tool   string `json:"tool"`
}

type checkpoint struct {
	StateVersion int           `json:"stateVersion"`
	Session      string        `json:"session"`
	Run          string        `json:"run"`
	Messages     []chatMessage `json:"messages"`
	Pending      *pendingCall  `json:"pending,omitempty"`
}

type result struct {
	outcome      string
	reason       string
	inputRequest string
	message      string
	answer       string
}

func (a *Adapter) runTurn(ctx context.Context, req *hc.TurnRequest) {
	cp := &checkpoint{StateVersion: stateVersion, Session: a.session, Run: a.run}
	res := a.turn(ctx, req, cp)
	if cause := context.Cause(ctx); cause != nil {
		res = causeResult(cause)
	}
	a.mu.Lock()
	if a.phase != running {
		a.mu.Unlock()
		return
	}
	// Cause is read under the same lock as the transition, so a cancel that
	// won the race is honoured.
	if cause := context.Cause(ctx); cause != nil {
		res = causeResult(cause)
	}
	a.phase = finishing
	a.mu.Unlock()
	a.finish(res, cp)
}

func causeResult(cause error) *result {
	if errors.Is(cause, errDeadline) {
		return &result{outcome: hc.OutcomeError, reason: hc.ReasonDeadlineExceeded, message: "deadline exceeded"}
	}
	reason := hc.ReasonCancel
	if _, r, ok := strings.Cut(cause.Error(), ": "); ok {
		reason = r
	}
	return &result{outcome: hc.OutcomeCancelled, reason: reason}
}

func (a *Adapter) turn(ctx context.Context, req *hc.TurnRequest, cp *checkpoint) *result {
	var prior *checkpoint
	if b, err := os.ReadFile(filepath.Join(a.statedir, "in", "state.json")); err == nil {
		if json.Unmarshal(b, &prior) != nil || prior.StateVersion != stateVersion || prior.Session != a.session {
			return incompatible()
		}
		cp.Messages = prior.Messages
	} else if !errors.Is(err, os.ErrNotExist) || req.Trigger == hc.TriggerDecision {
		return incompatible()
	}

	if req.Trigger == hc.TriggerDecision {
		rs := req.Resume
		if prior.Pending == nil || prior.Run != rs.SuspendedRun {
			return incompatible()
		}
		var content string
		if rs.Decision == hc.DecisionReject {
			content = "declined: " + rs.Reason
		} else {
			raw, _ := base64.StdEncoding.DecodeString(rs.ToolCall.ArgumentsCanonical)
			content = a.replay(ctx, prior.Pending.CallID, rs.ToolCall.Server, rs.ToolCall.Tool, raw)
		}
		cp.Messages = append(cp.Messages, chatMessage{Role: "tool", ToolCallID: prior.Pending.CallID, Content: content})
	} else {
		cp.Messages = append(cp.Messages, chatMessage{Role: "user", Content: req.Message.Text})
	}

	for {
		if ctx.Err() != nil {
			return nil
		}
		msg, err := a.callModel(ctx, cp.Messages)
		if err != nil {
			return &result{outcome: hc.OutcomeError, reason: hc.ReasonHarnessError, message: "model call failed"}
		}
		cp.Messages = append(cp.Messages, *msg)
		if len(msg.ToolCalls) == 0 {
			a.emitText(msg.Content)
			return &result{outcome: hc.OutcomeCompleted, answer: msg.Content}
		}
		// One call at a time: no second write while one is open.
		for _, tc := range msg.ToolCalls {
			server, tool, _ := strings.Cut(tc.Function.Name, "__")
			out, ir, err := a.callTool(ctx, tc.ID, server, tool, []byte(tc.Function.Arguments))
			if errors.Is(err, errApprovalBlock) {
				cp.Pending = &pendingCall{CallID: tc.ID, Server: server, Tool: tool}
				return &result{outcome: hc.OutcomeAwaitingInput, inputRequest: ir}
			}
			if ctx.Err() != nil {
				return nil
			}
			cp.Messages = append(cp.Messages, chatMessage{Role: "tool", ToolCallID: tc.ID, Content: out})
		}
	}
}

func incompatible() *result {
	return &result{outcome: hc.OutcomeError, reason: hc.ReasonIncompatibleState, message: "checkpoint missing or incompatible"}
}

func (a *Adapter) proxyRequest(ctx context.Context, url string, body []byte) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", hc.PlaceholderAuthorization)
	r.Header.Set("Content-Type", "application/json")
	if a.trace != "" {
		r.Header.Set("traceparent", a.trace)
	}
	return a.httpClient.Do(r) //nolint:gosec // URLs come from the worker's env: the egress proxy origin
}

func (a *Adapter) callModel(ctx context.Context, msgs []chatMessage) (*chatMessage, error) {
	type fn struct {
		Name       string          `json:"name"`
		Parameters json.RawMessage `json:"parameters"`
	}
	type tool struct {
		Type     string `json:"type"`
		Function fn     `json:"function"`
	}
	var tools []tool
	for name := range a.mcp {
		tools = append(tools, tool{Type: "function", Function: fn{Name: name + "__call", Parameters: json.RawMessage(`{"type":"object"}`)}})
	}
	body, _ := json.Marshal(struct {
		Model    string        `json:"model"`
		Messages []chatMessage `json:"messages"`
		Tools    []tool        `json:"tools,omitempty"`
	}{a.model, msgs, tools})
	for backoff := 100 * time.Millisecond; ; backoff *= 2 {
		resp, err := a.proxyRequest(ctx, a.modelURL+"/chat/completions", body)
		if err != nil {
			return nil, err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			// Retry, but never past the deadline: the context ends the wait.
			select {
			case <-time.After(backoff):
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("model status %d", resp.StatusCode)
		}
		var out struct {
			Choices []struct {
				Message chatMessage `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(b, &out); err != nil || len(out.Choices) == 0 {
			return nil, errors.New("bad model response")
		}
		m := out.Choices[0].Message
		m.Role = "assistant"
		return &m, nil
	}
}

// rpcBody builds the JSON-RPC request by concatenation so the argument bytes
// are sent exactly as given: json.Marshal would compact and HTML-escape them.
func rpcBody(tool string, args []byte) []byte {
	name, _ := json.Marshal(tool)
	var b bytes.Buffer
	b.WriteString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":`)
	b.Write(name)
	b.WriteString(`,"arguments":`)
	b.Write(args)
	b.WriteString(`}}`)
	return b.Bytes()
}

type rpcResponse struct {
	Result *struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
		Data    struct {
			InputRequest string `json:"inputRequest"`
		} `json:"data"`
	} `json:"error"`
}

// callTool sends one MCP call, once. No retry: a lost response may follow a
// committed effect, and the gateway records that as Unknown.
func (a *Adapter) callTool(ctx context.Context, callID, server, tool string, args []byte) (string, string, error) {
	a.emit(hc.EventToolCallStarted, map[string]any{"callID": callID, "server": server, "tool": tool})
	url, ok := a.mcp[server]
	if !ok {
		a.emitToolDone(callID, "unknown server", true)
		return "unknown server", "", nil
	}
	resp, err := a.proxyRequest(ctx, url, rpcBody(tool, args))
	if err != nil {
		a.emitToolDone(callID, "outcome unknown, not retried", true)
		return "outcome unknown, not retried", "", nil //nolint:nilerr // a lost call becomes a tool result, never a retry
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	resp.Body.Close()
	var rr rpcResponse
	if resp.StatusCode != 200 || json.Unmarshal(b, &rr) != nil {
		a.emitToolDone(callID, "outcome unknown, not retried", true)
		return "outcome unknown, not retried", "", nil //nolint:nilerr // see above
	}
	if rr.Error != nil {
		if rr.Error.Message == "fleet.approval_required" && rr.Error.Data.InputRequest != "" {
			a.emitToolDone(callID, "approval required", true)
			return "", rr.Error.Data.InputRequest, errApprovalBlock
		}
		a.emitToolDone(callID, rr.Error.Message, true)
		return rr.Error.Message, "", nil
	}
	var text strings.Builder
	isErr := false
	if rr.Result != nil {
		for _, c := range rr.Result.Content {
			text.WriteString(c.Text)
		}
		isErr = rr.Result.IsError
	}
	a.emitToolDone(callID, text.String(), isErr)
	return text.String(), "", nil
}

func (a *Adapter) replay(ctx context.Context, callID, server, tool string, raw []byte) string {
	out, _, err := a.callTool(ctx, callID, server, tool, raw)
	if err != nil {
		// A second approval request on replay is not resolved here.
		return "outcome unknown, not retried"
	}
	return out
}

func (a *Adapter) emitToolDone(callID, text string, isErr bool) {
	d := map[string]any{"callID": callID, "isError": isErr}
	if len(text) > chunkBytes {
		text = truncUTF8(text, chunkBytes)
		d["truncated"] = true
	}
	d["result"] = text
	a.emit(hc.EventToolCallCompleted, d)
}

func truncUTF8(s string, n int) string {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (a *Adapter) emitText(text string) {
	a.emit(hc.EventMessageStarted, map[string]any{"role": "assistant"})
	for text != "" {
		n := len(text)
		if n > chunkBytes {
			n = len(truncUTF8(text, chunkBytes))
		}
		a.emit(hc.EventMessageDelta, map[string]any{"role": "assistant", "text": text[:n]})
		text = text[n:]
	}
	a.emit(hc.EventMessageCompleted, map[string]any{"role": "assistant"})
}

// ---- finishing ----

// finish writes files, manifest, checkpoint, then state.saved and the
// terminal, in that order, bounded by finishingLimit.
func (a *Adapter) finish(res *result, cp *checkpoint) {
	done := make(chan *result, 1)
	go func() { done <- a.persist(res, cp) }()
	select {
	case res = <-done:
	case <-time.After(finishingLimit):
		res = &result{outcome: hc.OutcomeError, reason: hc.ReasonStateSaveFailed, message: "finishing timed out"}
	}
	if res.outcome == hc.OutcomeError {
		a.emit(hc.EventError, map[string]any{"message": res.message, "reason": res.reason})
	}
	a.emitTerminal(res)
}

func (a *Adapter) persist(res *result, cp *checkpoint) *result {
	var arts []hc.Artifact
	if res.outcome == hc.OutcomeCompleted {
		b := []byte(res.answer)
		if err := os.WriteFile(filepath.Join(a.outdir, answerFile), b, 0o600); err != nil {
			return &result{outcome: hc.OutcomeError, reason: hc.ReasonHarnessError, message: "output write failed"}
		}
		sum := sha256.Sum256(b)
		arts = append(arts, hc.Artifact{Path: answerFile, Kind: "File", MediaType: "text/plain", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))})
	}
	mb, _ := json.Marshal(hc.Manifest{ManifestVersion: 1, Artifacts: append([]hc.Artifact{}, arts...)})
	if err := atomicWrite(a.outdir, "manifest.json", mb); err != nil {
		return &result{outcome: hc.OutcomeError, reason: hc.ReasonHarnessError, message: "manifest write failed"}
	}
	if res.outcome == hc.OutcomeError {
		return res
	}
	sb, _ := json.Marshal(cp)
	if err := atomicWrite(filepath.Join(a.statedir, "out"), "state.json", sb); err != nil {
		return &result{outcome: hc.OutcomeError, reason: hc.ReasonStateSaveFailed, message: "checkpoint write failed"}
	}
	a.emit(hc.EventStateSaved, hc.StateSaved{StateVersion: stateVersion})
	return res
}

func atomicWrite(dir, name string, b []byte) error {
	f, err := os.CreateTemp(dir, "."+name+".tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(dir, name)) //nolint:gosec // dir is OUTDIR or STATEDIR/out from the worker's env
	}
	if err != nil {
		_ = os.Remove(tmp) //nolint:gosec // tmp was created in dir above
	}
	return err
}

// ---- event log ----

func (a *Adapter) emit(typ string, data any) {
	b, _ := json.Marshal(data)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.terminal {
		return
	}
	// The cap-th non-terminal becomes error + turn.finished; nothing after it.
	if a.nonTerm == a.eventCap-1 {
		eb, _ := json.Marshal(map[string]any{"message": "event cap reached", "reason": hc.ReasonHarnessError})
		a.appendLocked(hc.EventError, eb)
		tb, _ := json.Marshal(hc.TurnFinished{Outcome: hc.OutcomeError, Reason: hc.ReasonHarnessError})
		a.appendLocked(hc.EventTurnFinished, tb)
		a.terminalLocked()
		if a.cancel != nil {
			a.cancel(errCancel)
		}
		return
	}
	a.nonTerm++
	a.appendLocked(typ, b)
}

func (a *Adapter) emitTerminal(res *result) {
	b, _ := json.Marshal(hc.TurnFinished{Outcome: res.outcome, Reason: res.reason, InputRequest: res.inputRequest})
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.terminal {
		return
	}
	a.appendLocked(hc.EventTurnFinished, b)
	a.terminalLocked()
}

func (a *Adapter) terminalLocked() {
	a.terminal = true
	a.phase = finished
	close(a.done)
}

func (a *Adapter) appendLocked(typ string, b []byte) {
	a.frames = append(a.frames, hc.Frame{ID: a.nextID, Type: typ, Data: b})
	a.nextID++
	if len(a.frames) > a.eventCap {
		a.frames = a.frames[1:]
	}
	close(a.changed)
	a.changed = make(chan struct{})
}

func (a *Adapter) events(w http.ResponseWriter, r *http.Request) {
	var pos int64
	if h := r.Header.Get("Last-Event-ID"); h != "" {
		n, err := strconv.ParseInt(h, 10, 64)
		if err != nil || n < 0 {
			w.WriteHeader(400)
			return
		}
		pos = n
	}
	fl, _ := w.(http.Flusher)
	started := false
	hb := time.NewTicker(heartbeat)
	defer hb.Stop()
	for {
		a.mu.Lock()
		oldest := a.nextID
		if len(a.frames) > 0 {
			oldest = a.frames[0].ID
		}
		last := a.nextID - 1
		if pos > last {
			a.mu.Unlock()
			if !started {
				w.WriteHeader(400)
			}
			return
		}
		if pos+1 < oldest {
			a.mu.Unlock()
			if !started {
				w.WriteHeader(410)
			}
			return // a slow reader whose position was evicted is disconnected
		}
		batch := append([]hc.Frame{}, a.frames[pos+1-oldest:]...)
		term := a.terminal
		changed := a.changed
		a.mu.Unlock()

		if !started {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(200)
			started = true
		}
		for _, f := range batch {
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", f.ID, f.Type, f.Data)
			pos = f.ID
		}
		if fl != nil {
			fl.Flush()
		}
		if term && pos == last {
			return
		}
		select {
		case <-changed:
		case <-hb.C:
			_, _ = fmt.Fprint(w, ": hb\n\n")
			if fl != nil {
				fl.Flush()
			}
		case <-r.Context().Done():
			return
		}
	}
}
