package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
)

const inboundTrace = "4bf92f3577b34da6a3ce929d0e0e4736"

var traceparentRe = regexp.MustCompile(`^00-([0-9a-f]{32})-[0-9a-f]{16}-0[01]$`)

type tracedEnv struct {
	srv     *server
	logs    *bytes.Buffer
	posts   func() []string // traceparent of each POST/PUT to Dolly
	calls   func() []string // Nav-Call-Id of each POST/PUT to Dolly
	queries func() []string // raw query of each non-owner-check request to Dolly
}

// tracedServer wires the global tracer like main does. sdk=false leaves the
// default no-op provider, as with no exporter configured.
func tracedServer(t *testing.T, sdk bool, dollyStatus int) *tracedEnv {
	t.Helper()
	prevTP, prevProp, prevLog := otel.GetTracerProvider(), otel.GetTextMapPropagator(), slog.Default()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
		slog.SetDefault(prevLog)
	})
	otel.SetTextMapPropagator(propagation.TraceContext{})
	if sdk {
		otel.SetTracerProvider(sdktrace.NewTracerProvider())
	} else {
		otel.SetTracerProvider(noop.NewTracerProvider())
	}
	logs := &bytes.Buffer{}
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))

	var mu sync.Mutex
	var writes, callIDs, queries []string
	srv := newTestServer(t, defaultTexasHandler("obo-tok"), func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/bruker/current":
			writeJSON(w, http.StatusOK, map[string]any{"brukerId": "o"})
		case r.URL.Path == "/api/v1/gruppe/42/page/0":
			writeJSON(w, http.StatusOK, map[string]any{"id": 42, "opprettetAv": map[string]any{"brukerId": "o"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/dolly/bestilling/7":
			writeJSON(w, http.StatusOK, map[string]any{"id": 7, "gruppeId": 42})
		default:
			mu.Lock()
			writes = append(writes, r.Header.Get("traceparent"))
			callIDs = append(callIDs, r.Header.Get("Nav-Call-Id"))
			queries = append(queries, r.URL.RawQuery)
			mu.Unlock()
			if dollyStatus != http.StatusOK {
				w.WriteHeader(dollyStatus)
				return
			}
			writeJSON(w, http.StatusOK, 99)
		}
	})
	srv.cfg.EnableCreateOrder = true
	srv.dolly.HTTPClient = newDollyHTTPClient()
	return &tracedEnv{srv: srv, logs: logs, posts: func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), writes...)
	}, queries: func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), queries...)
	}, calls: func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), callIDs...)
	}}
}

func withTraceparent(h http.Handler, tp string) http.Handler {
	if tp == "" {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("traceparent", tp)
		h.ServeHTTP(w, r)
	})
}

// order runs the two-step create_order or stop_order through the real handler.
func (e *tracedEnv) run(t *testing.T, tool, tp string) {
	t.Helper()
	h := withTraceparent(e.srv.routes(), tp)
	args := map[string]any{"gruppeId": 42, "antall": 1, "environments": []string{"q1"}}
	if tool == "stop_order" {
		args = map[string]any{"bestillingId": 7}
	}
	_, out := callToolModern(t, h, "in", tool, args)
	args[confirmTokenKey] = previewToken(t, out)
	callToolModern(t, h, "in", tool, args)
}

// audit returns the last audit line of tool, the confirmed call after the preview.
func (e *tracedEnv) audit(t *testing.T, tool string) map[string]any {
	t.Helper()
	var last map[string]any
	for _, line := range strings.Split(e.logs.String(), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["msg"] == auditMsg && m["tool"] == tool {
			last = m
		}
	}
	if last == nil {
		t.Fatalf("no audit line for %q in %s", tool, e.logs.String())
	}
	return last
}

func TestTraceparentContinuesInboundTraceToDollyAndAudit(t *testing.T) {
	for _, tool := range []string{"create_order", "stop_order"} {
		t.Run(tool, func(t *testing.T) {
			e := tracedServer(t, true, http.StatusOK)
			e.run(t, tool, "00-"+inboundTrace+"-00f067aa0ba902b7-01")
			posts := e.posts()
			if len(posts) != 1 {
				t.Fatalf("got %d writes to Dolly, want 1", len(posts))
			}
			m := traceparentRe.FindStringSubmatch(posts[0])
			if m == nil || m[1] != inboundTrace {
				t.Fatalf("outbound traceparent = %q, want valid with trace id %s", posts[0], inboundTrace)
			}
			if got := e.audit(t, tool)["trace_id"]; got != inboundTrace {
				t.Fatalf("audit trace_id = %v, want %s", got, inboundTrace)
			}
		})
	}
}

func TestNewTraceWhenNoInboundTraceparent(t *testing.T) {
	e := tracedServer(t, true, http.StatusOK)
	e.run(t, "create_order", "")
	m := traceparentRe.FindStringSubmatch(e.posts()[0])
	if m == nil {
		t.Fatalf("outbound traceparent = %q, want valid", e.posts()[0])
	}
	if got := e.audit(t, "create_order")["trace_id"]; got != m[1] {
		t.Fatalf("audit trace_id = %v, want outbound trace id %s", got, m[1])
	}
}

func TestFailureAuditHasTraceID(t *testing.T) {
	for _, tool := range []string{"create_order", "stop_order"} {
		t.Run(tool, func(t *testing.T) {
			e := tracedServer(t, true, http.StatusInternalServerError)
			e.run(t, tool, "00-"+inboundTrace+"-00f067aa0ba902b7-01")
			a := e.audit(t, tool)
			if a["outcome"] != "error" || a["trace_id"] != inboundTrace {
				t.Fatalf("failure audit trace_id = %v, want %s", a["trace_id"], inboundTrace)
			}
			if strings.Contains(e.logs.String(), "Z123456") {
				t.Fatalf("log leaked NAVident: %s", e.logs.String())
			}
		})
	}
}

func TestToolWorksWithoutTracing(t *testing.T) {
	e := tracedServer(t, false, http.StatusOK)
	e.run(t, "create_order", "")
	if got := e.posts(); len(got) != 1 {
		t.Fatalf("tool call without exporter must still reach Dolly, got %d writes", len(got))
	}
	if got := e.audit(t, "create_order")["trace_id"]; got != "" {
		t.Fatalf("trace_id = %v, want empty without tracing", got)
	}
}

func TestInitTracerFailsOpenOnBadEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	prev := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	shutdown, err := initTracer(t.Context(), "mcp-dolly")
	if err != nil {
		return // main logs and continues
	}
	_ = shutdown(t.Context())
}

func TestInitTracerSetsPropagatorWithoutEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	prev := otel.GetTextMapPropagator()
	t.Cleanup(func() { otel.SetTextMapPropagator(prev) })
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	if _, err := initTracer(t.Context(), "mcp-dolly"); err != nil {
		t.Fatal(err)
	}
	if f := otel.GetTextMapPropagator().Fields(); len(f) == 0 || f[0] != "traceparent" {
		t.Fatalf("propagator fields = %v, want traceparent", f)
	}
}

func TestAuditCallIDIsTheNavCallIDSentToDolly(t *testing.T) {
	for _, tool := range []string{"create_order", "stop_order"} {
		t.Run(tool, func(t *testing.T) {
			e := tracedServer(t, true, http.StatusOK)
			e.run(t, tool, "")
			calls := e.calls()
			if len(calls) != 1 || calls[0] == "" {
				t.Fatalf("Nav-Call-Id on write = %v", calls)
			}
			if got := e.audit(t, tool)["call_id"]; got != calls[0] {
				t.Fatalf("audit call_id = %v, want %s", got, calls[0])
			}
		})
	}
	e := tracedServer(t, true, http.StatusInternalServerError)
	e.run(t, "create_order", "")
	if got := e.audit(t, "create_order")["call_id"]; got == nil || got == "" || got != e.calls()[0] {
		t.Fatalf("failure audit call_id = %v, want %v", got, e.calls())
	}
}

func TestClientSpanDoesNotRecordQueryString(t *testing.T) {
	e := tracedServer(t, true, http.StatusOK)
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	e.srv.dolly.HTTPClient = newDollyHTTPClient()

	_, out := callToolModern(t, e.srv.routes(), "in", "dolly_search", map[string]any{"fragment": "Kari Nordmann", "kind": "gruppe"})
	if _, isErr := extractToolText(t, out); isErr {
		t.Fatalf("search failed: %+v", out)
	}
	if q := e.queries(); len(q) != 1 || q[0] != "fragment=Kari+Nordmann" {
		t.Fatalf("Dolly received query %q, want the full fragment query", q)
	}
	seen := 0
	for _, sp := range rec.Ended() {
		for _, a := range sp.Attributes() {
			if a.Key == "url.full" {
				seen++
			}
			if v := a.Value.String(); strings.Contains(v, "fragment=") || strings.Contains(v, "Kari") || strings.Contains(v, "?") {
				t.Fatalf("span %q attribute %s=%q carries the query", sp.Name(), a.Key, v)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no client span with url.full recorded; test proves nothing")
	}
}

// Probes yield no span; a traced route keeps its query string and
// Authorization header out of the span, and the handler gets the full query.
func TestServerSpanDoesNotRecordQueryString(t *testing.T) {
	const query = "code=fake-code&state=fake-state"
	prev := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))

	var got string
	h := traceHTTP(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.URL.RawQuery }))
	for _, p := range []string{"/health", "/ready", "/mcp?" + query} {
		r := httptest.NewRequest(http.MethodGet, p, nil)
		r.Header.Set("Authorization", "Bearer fake-token")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	if got != query {
		t.Errorf("handler got query %q, want %q", got, query)
	}
	spans := rec.Ended()
	if len(spans) != 1 || spans[0].Name() != "GET /mcp" {
		t.Fatalf("spans = %v, want only GET /mcp", spans)
	}
	for _, kv := range spans[0].Attributes() {
		if v := kv.Value.String(); strings.Contains(v, "fake-") {
			t.Errorf("attribute %s leaks %q", kv.Key, v)
		}
	}
}
