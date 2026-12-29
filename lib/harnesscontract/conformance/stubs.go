package conformance

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// Request is one call the adapter made to a stub: the egress log.
type Request struct {
	Path   string
	Header http.Header
	Body   []byte
}

// Reply is a scripted stub answer.
type Reply struct {
	Status int
	Body   []byte
	// Block holds the reply until the request's context ends.
	Block bool
}

// Stub serves the model proxy (both shapes) and the MCP proxy on one origin,
// records every request, and answers from per-test scripts. OffOrigin counts
// hits on a second origin that redirects point to.
type Stub struct {
	srv *httptest.Server
	off *httptest.Server

	mu      sync.Mutex
	log     []Request
	offHits int
	model   func(n int, body []byte) Reply
	mcp     func(n int, body []byte) Reply
	modelN  int
	mcpN    int
}

// NewStub starts the stub. Model and MCP default to a short text reply and an
// empty tool result.
func NewStub() *Stub {
	s := &Stub{
		model: func(int, []byte) Reply { return TextReply("ok") },
		mcp:   func(int, []byte) Reply { return ToolResult("done", false) },
	}
	s.off = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		s.offHits++
		s.mu.Unlock()
		w.WriteHeader(200)
	}))
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Close stops both origins.
func (s *Stub) Close() {
	s.srv.CloseClientConnections()
	s.off.CloseClientConnections()
	s.srv.Close()
	s.off.Close()
}

// URL is the egress origin.
func (s *Stub) URL() string { return s.srv.URL }

// OffOriginURL is the origin a hostile redirect points to.
func (s *Stub) OffOriginURL() string { return s.off.URL }

// SetModel scripts the model; n counts model calls from 0.
func (s *Stub) SetModel(f func(n int, body []byte) Reply) {
	s.mu.Lock()
	s.model = f
	s.mu.Unlock()
}

// SetMCP scripts the MCP proxy; n counts tool calls from 0.
func (s *Stub) SetMCP(f func(n int, body []byte) Reply) {
	s.mu.Lock()
	s.mcp = f
	s.mu.Unlock()
}

// Log returns a copy of every recorded request in arrival order.
func (s *Stub) Log() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request{}, s.log...)
}

// Counts returns model calls, MCP calls and off-origin hits.
func (s *Stub) Counts() (model, mcp, off int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.modelN, s.mcpN, s.offHits
}

func (s *Stub) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.log = append(s.log, Request{Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
	model, mcp := s.model, s.mcp
	var n int
	isModel := strings.HasPrefix(r.URL.Path, "/model/")
	isMCP := strings.HasPrefix(r.URL.Path, "/mcp/")
	switch {
	case isModel:
		n = s.modelN
		s.modelN++
	case isMCP:
		n = s.mcpN
		s.mcpN++
	}
	s.mu.Unlock()
	// Scripts run unlocked: a script may block until the test releases it.
	rep := Reply{Status: 404}
	switch {
	case isModel:
		rep = model(n, body)
	case isMCP:
		rep = mcp(n, body)
	}
	if rep.Block {
		<-r.Context().Done()
		return
	}
	if rep.Status == http.StatusFound {
		w.Header().Set("Location", s.off.URL+"/stolen")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rep.Status)
	w.Write(rep.Body)
}

// TextReply is a Chat Completions answer with assistant text.
func TextReply(text string) Reply {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": text}}}})
	return Reply{Status: 200, Body: b}
}

// Call is a tool call the stub model proposes; Name is "<server>__<tool>".
type Call struct {
	ID, Name, Arguments string
}

// ToolCallsReply is a Chat Completions answer proposing tool calls in one step.
func ToolCallsReply(calls ...Call) Reply {
	var tc []any
	for _, c := range calls {
		tc = append(tc, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Arguments}})
	}
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "", "tool_calls": tc}}}})
	return Reply{Status: 200, Body: b}
}

// ToolResult is a JSON-RPC tools/call result.
func ToolResult(text string, isError bool) Reply {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isError}})
	return Reply{Status: 200, Body: b}
}

// ApprovalRequired is the gateway's refusal of a write that needs approval.
func ApprovalRequired(inputRequest string) Reply {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32001, "message": "fleet.approval_required", "data": map[string]any{"inputRequest": inputRequest}}})
	return Reply{Status: 200, Body: b}
}
