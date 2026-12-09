// Package mcpproxy is the agent's MCP path (#3747): the sandbox calls /mcp/<namespace>/<name> with its actor JWT,
// and the proxy calls fleet-gateway's agent ingress (/agent/v1/mcp/<namespace>/<name>, #3768) with the runtime's own
// Entra app token and the actor JWT byte for byte in Fleet-Actor-Token. The proxy never holds a person's token.
package mcpproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/navikt/copilot/fleet-gateway-runtime/internal/vertexproxy"
	"github.com/navikt/copilot/lib/actorjwt"
)

const (
	EnvSwitch = "FLEET_MCP_PROXY"
	// MaxCallDeadline caps one call or stream; the actor JWT's exp and the lease end cut it earlier.
	MaxCallDeadline = 15 * time.Minute

	maxBodyBytes = 1 << 20
)

// revalidateEvery is a fresh lease lookup per open call (no cache), so a verdict reaches a stream within 5 s.
var revalidateEvery = 5 * time.Second

// watchLease is watch; tests replace it to check the guards before dispatch on their own.
var watchLease = watch

// bodyReadTimeout bounds the request body read; a var for tests.
var bodyReadTimeout = 10 * time.Second

// ParseSwitch reads FLEET_MCP_PROXY. Unset or empty is off, "on" is on, anything else fails startup.
func ParseSwitch(v string) (bool, error) {
	switch v {
	case "":
		return false, nil
	case "on":
		return true, nil
	}
	return false, fmt.Errorf("%s must be unset or \"on\"", EnvSwitch)
}

// ValidateGatewayURL accepts an https origin, or exactly http://fleet-gateway (in-cluster, behind a Cilium policy;
// R5 amended 2026-12-08). No path, query, fragment or userinfo.
func ValidateGatewayURL(s string) error {
	_, err := gatewayOrigin(s)
	return err
}

// gatewayOrigin validates s and returns the origin rebuilt from its scheme and host only.
func gatewayOrigin(s string) (string, error) {
	u, err := url.Parse(s)
	if err != nil || strings.Contains(s, "#") || (u.Scheme != "https" && (u.Scheme != "http" || u.Host != "fleet-gateway")) || u.Hostname() == "" || u.Opaque != "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("FLEET_GATEWAY_URL must be http://fleet-gateway or an https origin, with no path, query, fragment or userinfo")
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String(), nil
}

// NewClient is the proxy's own client: no overall timeout (streams), 10 s to the response headers, no proxy from the
// environment, no redirects followed and no transparent decompression. roots nil uses the system pool.
func NewClient(roots *tls.Config) *http.Client {
	t := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSClientConfig:       roots,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		DisableCompression:    true,
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
	}
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Deps are the seams to the rest of the runtime.
type Deps struct {
	Verifier vertexproxy.Verifier
	Authz    vertexproxy.Authz
	Token    func(ctx context.Context) (string, error) // the runtime's Entra app token for fleet-gateway
	Client   *http.Client
	Log      *slog.Logger     // nil is slog.Default
	Now      func() time.Time // nil is time.Now
}

// Handler serves /mcp/{namespace}/{name}.
type Handler struct {
	gateway, issuer, audience string
	d                         Deps
	slots                     chan struct{}
}

// MaxInFlight bounds open MCP calls and streams; each holds at most a 1 MiB request body and a 32 KiB buffer.
const MaxInFlight = 16

// maxEventBytes caps one SSE event across reads. It is fleet-gateway's cap on a whole non-SSE MCP answer
// (MaxMCPResponseBodyBytes, 10 MiB, apps/fleet-gateway/internal/proxy/proxy.go): one event is never larger. A var for tests.
var maxEventBytes = 10 << 20

// New takes the validated gateway origin and the actor JWT issuer and MCP audience.
func New(gateway, issuer, audience string, d Deps) (*Handler, error) {
	origin, err := gatewayOrigin(gateway)
	if err != nil {
		return nil, err
	}
	if issuer == "" || strings.TrimSpace(audience) == "" || audience != strings.TrimSpace(audience) {
		return nil, errors.New("actor JWT issuer and MCP audience are required")
	}
	if d.Verifier == nil || d.Authz == nil || d.Token == nil || d.Client == nil {
		return nil, errors.New("mcpproxy: missing dependency")
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Handler{gateway: origin, issuer: issuer, audience: audience, d: d, slots: make(chan struct{}, MaxInFlight)}, nil
}

// segRe is a DNS-1123 label: Nais namespace and app names.
var segRe = regexp.MustCompile(`^[a-z0-9](?:[-a-z0-9]{0,61}[a-z0-9])?$`)

// singleHeaders go upstream once at most; a second copy is a 400. Mcp-Param-* are copied as sent.
var singleHeaders = []string{"Content-Type", "Accept", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-Id", "Mcp-Method", "Mcp-Name"}

// responseHeaders mirrors fleet-gateway's allowedUpstreamResponseHeaders. Set-Cookie, Location and
// WWW-Authenticate from upstream never reach the sandbox.
var responseHeaders = []string{"Content-Type", "Cache-Control", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-Id", "Retry-After"}

// status answers with a metav1.Status, like fleet-gateway's agent ingress.
func status(w http.ResponseWriter, code int, reason string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	switch code {
	case http.StatusServiceUnavailable:
		w.Header().Set("Retry-After", "5")
	case http.StatusUnauthorized:
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	}
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "apiVersion": "v1", "status": "Failure", "code": code, "reason": reason})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var code int
	var g vertexproxy.Grant
	var route string
	aborted := false
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }() // also on the abort panic below, which comes after the audit line
		code, g, route, aborted = h.serve(w, r)
	default:
		status(w, http.StatusServiceUnavailable, "ServiceUnavailable") // all slots taken, before any work
		code = http.StatusServiceUnavailable
	}
	// Metadata only: never a token, header value or body. Team, run, session and lease come from fleet-control's
	// grant (team and run checked equal to the token's), never read from the token here, so nothing from a request header is logged;
	// a call refused before the grant logs them empty. Route only after the segment check, method as one of three
	// constants. The logger is slog's JSON handler, which escapes control characters too.
	h.d.Log.Info("mcp call", "team", logSafe(g.Team), "run", logSafe(g.RunUID), "session", logSafe(g.SessionUID), "lease", logSafe(g.LeaseID),
		"route", logSafe(route), "method", methodName(r.Method), "status", code, "interrupted", aborted)
	if aborted {
		panic(http.ErrAbortHandler) // the client sees a cut response, never a clean end of a broken stream
	}
}

var logSafeRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,128}$`)

// logSafe returns s only when it is short plain text; anything else is logged as empty.
func logSafe(s string) string {
	if !logSafeRe.MatchString(s) {
		return ""
	}
	return strings.NewReplacer("\n", "", "\r", "").Replace(s)
}

func methodName(m string) string {
	switch m {
	case http.MethodGet:
		return http.MethodGet
	case http.MethodPost:
		return http.MethodPost
	case http.MethodDelete:
		return http.MethodDelete
	}
	return "other"
}

// serve returns the route only once it has passed validation; empty when the request was rejected before that.
// aborted means the response was cut after its headers were sent.
func (h *Handler) serve(w http.ResponseWriter, r *http.Request) (code int, g vertexproxy.Grant, route string, aborted bool) {
	var act vertexproxy.Actor
	fail := func(code int, reason string) (int, vertexproxy.Grant, string, bool) {
		status(w, code, reason)
		return code, g, route, false
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	// RawPath is set for encoded forms such as %2e or %2f; none are accepted, and nothing of the query goes upstream.
	if !segRe.MatchString(ns) || !segRe.MatchString(name) || r.URL.RawPath != "" || r.URL.Fragment != "" {
		return fail(http.StatusNotFound, "NotFound")
	}
	route = ns + "/" + name
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		return fail(http.StatusBadRequest, "BadRequest")
	}
	switch r.Method {
	case http.MethodGet, http.MethodPost, http.MethodDelete:
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		return fail(http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
	auth := r.Header.Values("Authorization")
	if len(auth) > 1 {
		return fail(http.StatusBadRequest, "BadRequest")
	}
	for _, k := range singleHeaders {
		if len(r.Header.Values(k)) > 1 {
			return fail(http.StatusBadRequest, "BadRequest")
		}
	}
	if len(auth) == 0 {
		return fail(http.StatusUnauthorized, "Unauthorized")
	}
	bearer, ok := strings.CutPrefix(auth[0], "Bearer ")
	if !ok || bearer == "" {
		return fail(http.StatusUnauthorized, "Unauthorized")
	}
	cl, err := h.d.Verifier.Verify(r.Context(), bearer)
	if errors.Is(err, actorjwt.ErrInvalidToken) {
		return fail(http.StatusUnauthorized, "Unauthorized")
	}
	if err != nil {
		return fail(http.StatusServiceUnavailable, "ServiceUnavailable")
	}
	start := h.d.Now()
	if act, ok = actorjwt.Parse(cl, h.issuer, h.audience, start); !ok {
		return fail(http.StatusUnauthorized, "Unauthorized")
	}
	g, err = h.d.Authz.Authorize(r.Context(), act, "")
	switch {
	case errors.Is(err, vertexproxy.ErrNoAccess):
		return fail(http.StatusForbidden, "Forbidden")
	case err != nil || g.Team != act.Team || g.RunUID != act.RunUID || g.Lease == nil:
		return fail(http.StatusServiceUnavailable, "ServiceUnavailable")
	}

	// Body after authorization, capped and with its own read deadline. The deadline is then cleared: the server's
	// ReadTimeout would otherwise cancel the request context of a long stream.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(bodyReadTimeout))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil || (r.Method != http.MethodPost && len(body) > 0) {
		return fail(http.StatusBadRequest, "BadRequest")
	}
	_ = rc.SetReadDeadline(time.Time{})

	deadline := start.Add(MaxCallDeadline)
	if exp := cl.Expires; exp.Before(deadline) {
		deadline = exp
	}
	if !h.d.Now().Before(deadline) {
		return fail(http.StatusUnauthorized, "Unauthorized")
	}
	// Wall-clock deadline converted to a duration, so the test clock and the monotonic clock agree.
	ctx, cancel := context.WithTimeout(r.Context(), deadline.Sub(h.d.Now()))
	defer cancel()
	_ = rc.SetWriteDeadline(time.Now().Add(deadline.Sub(h.d.Now()) + time.Second))
	tok, err := h.d.Token(ctx)
	if err != nil || tok == "" {
		return fail(http.StatusServiceUnavailable, "ServiceUnavailable")
	}
	var rd io.Reader
	if r.Method == http.MethodPost {
		rd = bytes.NewReader(body)
	}
	out, err := http.NewRequestWithContext(ctx, r.Method, h.gateway+"/agent/v1/mcp/"+ns+"/"+name, rd)
	if err != nil {
		return fail(http.StatusBadGateway, "BadGateway")
	}
	// A fresh header set: nothing from the sandbox is copied unless listed. Never Fleet-Agent-Assertion.
	out.Header.Set("Authorization", "Bearer "+tok)
	out.Header.Set("Fleet-Actor-Token", bearer)
	out.Header.Set("Fleet-Actor-Binding", "none") // phase 1: no cnf check yet (R8)
	// Run from the verified token, lease from fleet-control's answer; the sandbox's own copies were never copied.
	out.Header.Set("X-Fleet-Run-Id", act.RunUID)
	out.Header.Set("X-Fleet-Lease-Id", g.LeaseID)
	for _, k := range singleHeaders {
		if v := r.Header.Get(k); v != "" {
			out.Header.Set(k, v)
		}
	}
	for k, v := range r.Header {
		if strings.HasPrefix(k, "Mcp-Param-") {
			out.Header[k] = append([]string(nil), v...)
		}
	}
	// Recheck right before bytes leave: the lease may have ended while the token was fetched. Its start time seeds
	// the watcher's freshness: lock wait and lookup count against the first interval.
	// The check, lock wait included, must answer within one interval; a later success is an outage (503), like any
	// other lookup failure that is not a verdict.
	checked := time.Now()
	preDeadline := checked.Add(revalidateEvery)
	pctx, pcancel := context.WithDeadline(ctx, preDeadline)
	err = h.d.Authz.Revalidate(pctx, g)
	pcancel()
	if errors.Is(err, vertexproxy.ErrNoAccess) {
		return fail(http.StatusForbidden, "Forbidden")
	}
	if err != nil || !time.Now().Before(preDeadline) {
		return fail(http.StatusServiceUnavailable, "ServiceUnavailable")
	}
	var streaming atomic.Bool
	stop := watchLease(ctx, cancel, h.d.Authz, g, checked, rc, &streaming)
	defer stop()
	if _, _, live := g.Lease.State(); !live || ctx.Err() != nil {
		return fail(http.StatusForbidden, "Forbidden")
	}
	resp, err := h.d.Client.Do(out)
	if err != nil {
		if ctx.Err() != nil {
			return fail(http.StatusServiceUnavailable, "ServiceUnavailable")
		}
		return fail(http.StatusBadGateway, "BadGateway")
	}
	defer func() { _ = resp.Body.Close() }()
	for _, k := range responseHeaders {
		if v := resp.Header.Values(k); len(v) > 0 {
			w.Header()[k] = append([]string(nil), v...)
		}
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	sse := mt == "text/event-stream"
	if sse {
		_ = rc.SetWriteDeadline(time.Time{}) // a stream lives until the call deadline; watch cuts a stalled client
	}
	// Store, then check: either watch sees streaming and cuts the writer, or this sees the cancelled call.
	if streaming.Store(true); ctx.Err() != nil {
		return fail(http.StatusServiceUnavailable, "ServiceUnavailable")
	}
	w.WriteHeader(resp.StatusCode)
	if sse && rc.Flush() != nil {
		return resp.StatusCode, g, route, true
	}
	var ev eventLimit
	buf := make([]byte, 32<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if sse && !ev.fits(buf[:n]) {
				return resp.StatusCode, g, route, true
			}
			if _, werr := w.Write(buf[:n]); werr != nil {
				return resp.StatusCode, g, route, true
			}
			if rc.Flush() != nil {
				return resp.StatusCode, g, route, true
			}
		}
		if rerr == io.EOF {
			return resp.StatusCode, g, route, false
		}
		if rerr != nil {
			return resp.StatusCode, g, route, true
		}
	}
}

// eventLimit counts the bytes of the current SSE event across reads. An event ends at an empty line; CR, LF and
// CRLF all end a line.
type eventLimit struct {
	n, line int
	prevCR  bool
}

func (e *eventLimit) fits(p []byte) bool {
	for _, b := range p {
		switch {
		case b == '\n' && e.prevCR: // the LF of a CRLF; part of the event unless the CR ended it
			if e.n > 0 {
				e.n++
			}
		case b == '\n' || b == '\r':
			if e.line == 0 {
				e.n = 0 // empty line: the event ended
			} else {
				e.n++
			}
			e.line = 0
		default:
			e.line++
			e.n++
		}
		if e.n > maxEventBytes {
			return false
		}
		e.prevCR = b == '\r'
	}
	return true
}

// watch cancels the call when the lease generation ends, changes to another, or no revalidation has confirmed it
// within one interval, 5 s (R2'). Freshness is an absolute deadline from when the last successful lookup started,
// so lock wait counts; confirmed seeds it from the check right before dispatch. Lookups start every half interval on
// a fixed schedule (confirmed + k half-intervals), so each has half an interval to answer, never skipped and independent of when this goroutine wakes; a success that
// arrives after the deadline it should have met cancels instead. Once the call's context ends while the response
// streams, it sets a past write deadline, so a write blocked on a stalled client returns (R4'). stop waits for it,
// so it never touches the writer after the handler returns.
func watch(ctx context.Context, cancel context.CancelFunc, authz vertexproxy.Authz, g vertexproxy.Grant, confirmed time.Time,
	rc *http.ResponseController, streaming *atomic.Bool) (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	window, step := revalidateEvery, revalidateEvery/2
	go func() {
		defer close(done)
		deadline := confirmed.Add(window)
		fresh := time.NewTimer(time.Until(deadline))
		defer fresh.Stop()
		next := confirmed.Add(step)
		launch := time.NewTimer(time.Until(next))
		defer launch.Stop()
		end := time.NewTimer(time.Hour)
		defer end.Stop()
		var changed <-chan struct{}
		arm := func() bool {
			until, ch, live := g.Lease.State()
			if !live {
				return false
			}
			changed = ch
			end.Reset(time.Until(until))
			return true
		}
		if !arm() {
			cancel()
		}
		type result struct {
			err     error
			started time.Time
		}
		res := make(chan result)
		for {
			select {
			case <-quit:
				return
			case <-ctx.Done():
				if streaming.Load() {
					_ = rc.SetWriteDeadline(time.Unix(1, 0))
				}
				return
			case <-fresh.C:
				cancel()
				continue
			case <-launch.C:
				started := time.Now()
				go func() {
					r := result{authz.Revalidate(ctx, g), started}
					select {
					case res <- r:
					case <-ctx.Done():
					case <-quit:
					}
				}()
				next = next.Add(step)
				launch.Reset(time.Until(next))
				continue
			case r := <-res:
				switch {
				case r.err != nil || !time.Now().Before(deadline):
					cancel()
					continue
				case r.started.After(confirmed):
					confirmed, deadline = r.started, r.started.Add(window)
					fresh.Reset(time.Until(deadline))
				}
			case <-end.C:
			case <-changed:
			}
			if !arm() {
				cancel()
			}
		}
	}()
	return func() { close(quit); <-done }
}
