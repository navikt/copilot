package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func mcpPost(te *testEnv, token, sessionID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/mcp/team-etterlevelse/etterlevelse", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	rec := httptest.NewRecorder()
	te.handler.ServeHTTP(rec, req)
	return rec
}

func mcpBound(te *testEnv, id string) (string, bool) {
	owner, found, err := te.gw.store.Get(context.Background(), kindMCPSession, "/mcp/team-etterlevelse/etterlevelse\n"+id)
	if err != nil {
		te.t.Fatalf("store get: %v", err)
	}
	return string(owner), found
}

func setUpstreamSessionID(te *testEnv, id *string) {
	te.upstreamServer.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if *id != "" {
			w.Header().Set("Mcp-Session-Id", *id)
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	})
}

func bindMCPSessionFor(te *testEnv, id string) {
	te.t.Helper()
	if err := te.gw.store.Put(context.Background(), kindMCPSession, "/mcp/team-etterlevelse/etterlevelse\n"+id, []byte(te.navIdent), time.Hour); err != nil {
		te.t.Fatalf("bind %s: %v", id, err)
	}
}

// An id nobody is bound to may be another person's live session (#3687). 404
// is the MCP signal to initialize again, which must then work.
func TestMCPSession_UnboundIDIsRefusedAndRecoverable(t *testing.T) {
	te := newTestEnv(t)
	var hits atomic.Int32
	issued := "issued-after-404"
	te.upstreamServer.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", issued)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	})
	token := te.obtainAccessTokenForResource(te.resource)
	rec := mcpPost(te, token, "unbound")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "start a new MCP session") {
		t.Fatalf("got %d %s, want 404 telling the client to start a new session", rec.Code, rec.Body.String())
	}
	if code := mcpDelete(te, token, "unbound"); code != http.StatusNotFound {
		t.Fatalf("DELETE of an unbound session: got %d, want 404", code)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("upstream got %d calls with an unbound id", n)
	}
	if _, found := mcpBound(te, "unbound"); found {
		t.Fatal("a client-supplied id created a binding")
	}
	rec = mcpPost(te, token, "")
	if got := rec.Header().Get("Mcp-Session-Id"); rec.Code != http.StatusOK || got != issued {
		t.Fatalf("new session: got %d id %q", rec.Code, got)
	}
	if rec = mcpPost(te, token, issued); rec.Code != http.StatusOK {
		t.Fatalf("new session in use: got %d", rec.Code)
	}
}

var errBindStore = errors.New("store down")

// failingBindStore fails one store operation of the session binding.
type failingBindStore struct {
	SessionStore
	op string
}

func (s failingBindStore) Get(ctx context.Context, kind, key string) ([]byte, bool, error) {
	if s.op == "get" && kind == kindMCPSession {
		return nil, false, errBindStore
	}
	return s.SessionStore.Get(ctx, kind, key)
}

func (s failingBindStore) CountPrefix(ctx context.Context, kind, prefix string) (int, error) {
	if s.op == "count" {
		return 0, errBindStore
	}
	return s.SessionStore.CountPrefix(ctx, kind, prefix)
}

func (s failingBindStore) Put(ctx context.Context, kind, key string, val []byte, ttl time.Duration) error {
	if s.op == "put" && kind == kindMCPSession {
		return errBindStore
	}
	return s.SessionStore.Put(ctx, kind, key, val, ttl)
}

func bindFailures(t *testing.T, reason string) float64 {
	t.Helper()
	mfs, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != "fleet_gateway_mcp_session_bind_failures_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			if m.GetLabel()[0].GetValue() == reason {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

// A session that cannot be bound is never handed out, and is counted (#3687).
func TestMCPSession_UnboundUpstreamIDIsWithheld(t *testing.T) {
	failing := func(op string) func(*testEnv) {
		return func(te *testEnv) {
			te.gw.store = failingBindStore{te.gw.store, op}
			te.handler = te.gw.routes()
		}
	}
	for _, tc := range []struct {
		name, reason, id string
		setup            func(*testEnv)
	}{
		{"lookup fails", "store_error", "s1", failing("get")},
		{"count fails", "store_error", "s1", failing("count")},
		{"write fails", "store_error", "s1", failing("put")},
		{"user has 64 sessions", "user_cap", "s1", func(te *testEnv) {
			te.gw.cfg.MCPSessionUserCap = 64
			for i := range 64 {
				key := fmt.Sprintf("%s:/mcp/team-etterlevelse/etterlevelse\nold-%d", te.gw.mcpSessionUserKey(te.navIdent), i)
				if err := te.gw.store.Put(context.Background(), kindMCPSessionUser, key, []byte("1"), time.Hour); err != nil {
					te.t.Fatal(err)
				}
			}
		}},
		{"owned by another user", "owned_by_other", "s1", func(te *testEnv) {
			caller := te.navIdent
			te.navIdent = "B654321"
			bindMCPSessionFor(te, "s1")
			te.navIdent = caller
		}},
		{"id too long", "id_too_long", strings.Repeat("x", 5000), func(*testEnv) {}},
	} {
		for _, contentType := range []string{"application/json", "text/event-stream"} {
			t.Run(tc.name+" "+contentType, func(t *testing.T) {
				te := newTestEnv(t)
				te.upstreamServer.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", contentType)
					w.Header().Set("Mcp-Session-Id", tc.id)
					_, _ = w.Write([]byte("{}"))
				})
				token := te.obtainAccessTokenForResource(te.resource)
				tc.setup(te)
				before := bindFailures(t, tc.reason)
				rec := mcpPost(te, token, "")
				if rec.Code != http.StatusOK {
					t.Fatalf("got %d", rec.Code)
				}
				if got := rec.Header().Values("Mcp-Session-Id"); len(got) != 0 {
					t.Errorf("client got unbound session id %q", got)
				}
				if d := bindFailures(t, tc.reason) - before; d != 1 {
					t.Errorf("bind failures{reason=%s} grew by %v, want 1", tc.reason, d)
				}
			})
		}
	}
}

// Error replies are not bound, so a new id on them is withheld; the caller's own id stays.
func TestMCPSession_ErrorReplyKeepsOnlyOwnID(t *testing.T) {
	te := newTestEnv(t)
	id := "new-id"
	te.upstreamServer.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Mcp-Session-Id", id)
		w.WriteHeader(http.StatusBadRequest)
	})
	token := te.obtainAccessTokenForResource(te.resource)
	bindMCPSessionFor(te, "own-id")
	if got := mcpPost(te, token, "own-id").Header().Get("Mcp-Session-Id"); got != "" {
		t.Errorf("client got unbound id %q from an error reply", got)
	}
	id = "own-id"
	if got := mcpPost(te, token, "own-id").Header().Get("Mcp-Session-Id"); got != "own-id" {
		t.Errorf("own id on an error reply = %q", got)
	}
}

func TestMCPSession_UpstreamIssuedIDBindsToUser(t *testing.T) {
	te := newTestEnv(t)
	issued := "upstream-issued-1"
	setUpstreamSessionID(te, &issued)
	tokenA := te.obtainAccessTokenForResource(te.resource)
	if rec := mcpPost(te, tokenA, ""); rec.Code != http.StatusOK {
		t.Fatalf("initialize: got %d (%s)", rec.Code, rec.Body.String())
	}
	if owner, found := mcpBound(te, issued); !found || owner != te.navIdent {
		t.Fatalf("expected binding to %s, got %q found=%v", te.navIdent, owner, found)
	}

	te.navIdent = "B654321"
	tokenB := te.obtainAccessTokenForResource(te.resource)
	if rec := mcpPost(te, tokenB, issued); rec.Code != http.StatusForbidden {
		t.Fatalf("user B on A's session: expected 403, got %d", rec.Code)
	}
	if rec := mcpPost(te, tokenA, issued); rec.Code != http.StatusOK {
		t.Fatalf("user A on own session: expected 200, got %d", rec.Code)
	}
}

func TestMCPSession_PerUserCap(t *testing.T) {
	te := newTestEnv(t)
	te.gw.cfg.MCPSessionUserCap = 3
	issued := ""
	setUpstreamSessionID(te, &issued)
	token := te.obtainAccessTokenForResource(te.resource)
	for i := range 5 {
		issued = fmt.Sprintf("up-%d", i)
		if rec := mcpPost(te, token, ""); rec.Code != http.StatusOK {
			t.Fatalf("got %d", rec.Code)
		}
		_, found := mcpBound(te, issued)
		if want := i < 3; found != want {
			t.Fatalf("session %d: bound=%v, want %v", i, found, want)
		}
	}
}

func TestMCPSession_DeleteReleasesBindingAndCapSlot(t *testing.T) {
	te := newTestEnv(t)
	te.gw.cfg.MCPSessionUserCap = 1
	issued := "up-0"
	setUpstreamSessionID(te, &issued)
	token := te.obtainAccessTokenForResource(te.resource)
	if rec := mcpPost(te, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("initialize: got %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodDelete, "/mcp/team-etterlevelse/etterlevelse", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Mcp-Session-Id", "up-0")
	rec := httptest.NewRecorder()
	issued = ""
	te.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: got %d", rec.Code)
	}
	if _, found := mcpBound(te, "up-0"); found {
		t.Fatal("DELETE left the binding in place")
	}

	issued = "up-1"
	if rec := mcpPost(te, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("second initialize: got %d", rec.Code)
	}
	if _, found := mcpBound(te, "up-1"); !found {
		t.Fatal("cap slot was not released by DELETE")
	}
}

func mcpDelete(te *testEnv, token, sessionID string) int {
	req := httptest.NewRequest(http.MethodDelete, "/mcp/team-etterlevelse/etterlevelse", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Mcp-Session-Id", sessionID)
	rec := httptest.NewRecorder()
	te.handler.ServeHTTP(rec, req)
	return rec.Code
}

func mcpUserCount(te *testEnv) string {
	n, err := te.gw.store.CountPrefix(context.Background(), kindMCPSessionUser, te.gw.mcpSessionUserKey(te.navIdent)+":")
	if err != nil {
		te.t.Fatalf("count: %v", err)
	}
	return strconv.Itoa(n)
}

func TestMCPSession_DeleteDoesNotRebindEchoedID(t *testing.T) {
	te := newTestEnv(t)
	issued := "up-0"
	setUpstreamSessionID(te, &issued) // upstream echoes the id on DELETE too
	token := te.obtainAccessTokenForResource(te.resource)
	if rec := mcpPost(te, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("initialize: got %d", rec.Code)
	}
	if code := mcpDelete(te, token, "up-0"); code != http.StatusOK {
		t.Fatalf("delete: got %d", code)
	}
	if _, found := mcpBound(te, "up-0"); found {
		t.Fatal("echoed Mcp-Session-Id on DELETE was bound again")
	}
	if got := mcpUserCount(te); got != "0" {
		t.Fatalf("user count = %q, want 0", got)
	}
}

func TestMCPSession_ConcurrentDeletesFreeOneSlot(t *testing.T) {
	te := newTestEnv(t)
	te.gw.cfg.MCPSessionUserCap = 2
	issued := ""
	setUpstreamSessionID(te, &issued)
	token := te.obtainAccessTokenForResource(te.resource)
	for _, id := range []string{"up-0", "up-1"} {
		issued = id
		if rec := mcpPost(te, token, ""); rec.Code != http.StatusOK {
			t.Fatalf("initialize %s: got %d", id, rec.Code)
		}
	}
	issued = ""
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { mcpDelete(te, token, "up-0") })
	}
	wg.Wait()
	if got := mcpUserCount(te); got != "1" {
		t.Fatalf("user count = %q after concurrent DELETEs of one session, want 1", got)
	}
}

// A session row that expired must free its cap slot; the old counter never shrank.
func TestMCPSession_ExpiredRowFreesCapSlot(t *testing.T) {
	te := newTestEnv(t)
	te.gw.cfg.MCPSessionUserCap = 1
	issued := "up-0"
	setUpstreamSessionID(te, &issued)
	token := te.obtainAccessTokenForResource(te.resource)
	if rec := mcpPost(te, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
	// Expire the first binding's rows without a DELETE.
	key := "/mcp/team-etterlevelse/etterlevelse\nup-0"
	_ = te.gw.store.Delete(context.Background(), kindMCPSession, key)
	_ = te.gw.store.Delete(context.Background(), kindMCPSessionUser, te.gw.mcpSessionUserKey(te.navIdent)+":"+key)
	issued = "up-1"
	if rec := mcpPost(te, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
	if _, found := mcpBound(te, "up-1"); !found {
		t.Fatal("slot of an expired session was not freed")
	}
}

type unknownKIDBindingStore struct{ SessionStore }

func (s unknownKIDBindingStore) Get(ctx context.Context, kind, key string) ([]byte, bool, error) {
	if kind == kindMCPSession {
		return nil, false, fmt.Errorf("get: %w", errSealUnknownKID)
	}
	return s.SessionStore.Get(ctx, kind, key)
}

func TestMCPSession_UnknownKIDBindingFailsClosed(t *testing.T) {
	te := newTestEnv(t)
	none := ""
	setUpstreamSessionID(te, &none)
	token := te.obtainAccessTokenForResource(te.resource)
	te.gw.store = unknownKIDBindingStore{te.gw.store}
	rec := mcpPost(te, token, "sealed-with-old-key")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "start a new MCP session") {
		t.Fatalf("got %d %s, want 403 telling the client to start a new session", rec.Code, rec.Body.String())
	}
}
