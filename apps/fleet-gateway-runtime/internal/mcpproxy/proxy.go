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
	"strconv"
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
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && (u.Scheme != "http" || u.Host != "fleet-gateway")) || u.Host == "" || u.Opaque != "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("FLEET_GATEWAY_URL must be http://fleet-gateway or an https origin, with no path, query, fragment or userinfo")
	}
	return nil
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
}

// New takes the validated gateway origin and the actor JWT issuer and MCP audience.
func New(gateway, issuer, audience string, d Deps) (*Handler, error) {
	if err := ValidateGatewayURL(gateway); err != nil {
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
	return &Handler{gateway: strings.TrimSuffix(gateway, "/"), issuer: issuer, audience: audience, d: d}, nil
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
	code, _, g, route := h.serve(w, r)
	// Metadata only: never a token, header value or body. Team, job and attempt come from fleet-control's grant
	// (checked equal to the token's), never read from the token here, so nothing from a request header is logged;
	// a call refused before the grant logs them empty. Route only after the segment check, method as one of three
	// constants. The logger is slog's JSON handler, which escapes control characters too.
	job, _ := strconv.ParseInt(g.JobID, 10, 64)
	attempt, _ := strconv.ParseInt(g.Attempt, 10, 64)
	h.d.Log.Info("mcp call", "team", logSafe(g.Team), "job", job, "attempt", attempt, "lease", logSafe(g.LeaseID),
		"route", logSafe(route), "method", methodName(r.Method), "status", code)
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
func (h *Handler) serve(w http.ResponseWriter, r *http.Request) (int, vertexproxy.Actor, vertexproxy.Grant, string) {
	var act vertexproxy.Actor
	var g vertexproxy.Grant
	var route string
	fail := func(code int, reason string) (int, vertexproxy.Actor, vertexproxy.Grant, string) {
		status(w, code, reason)
		return code, act, g, route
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
	case err != nil || g.Team != act.Team || g.JobID != act.JobID || g.Attempt != act.Attempt || g.Lease == nil:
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
	var streaming atomic.Bool
	stop := watch(ctx, cancel, h.d.Authz, g, rc, &streaming)
	defer stop()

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
	// Recheck right before bytes leave: the lease may have ended while the token was fetched.
	if err := h.d.Authz.Revalidate(ctx, g); err != nil {
		if errors.Is(err, vertexproxy.ErrNoAccess) {
			return fail(http.StatusForbidden, "Forbidden")
		}
		return fail(http.StatusServiceUnavailable, "ServiceUnavailable")
	}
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
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt == "text/event-stream" {
		_ = rc.SetWriteDeadline(time.Time{}) // a stream lives until the call deadline; watch cuts a stalled client
	}
	// Store, then check: either watch sees streaming and cuts the writer, or this sees the cancelled call.
	if streaming.Store(true); ctx.Err() != nil {
		return fail(http.StatusServiceUnavailable, "ServiceUnavailable")
	}
	w.WriteHeader(resp.StatusCode)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				break
			}
			_ = rc.Flush()
		}
		if rerr != nil {
			break
		}
	}
	return resp.StatusCode, act, g, route
}

// watch cancels the call when the lease generation ends, changes to another, or a revalidation every 5 s does not
// confirm it (R2'). Once the call's context ends while the response streams, it sets a past write deadline, so a
// write blocked on a stalled client returns (R4'); before that, the handler still writes its own error status.
// stop waits for it, so it never touches the writer after the handler returns.
func watch(ctx context.Context, cancel context.CancelFunc, authz vertexproxy.Authz, g vertexproxy.Grant, rc *http.ResponseController, streaming *atomic.Bool) (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(revalidateEvery)
		defer t.Stop()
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
		res := make(chan error, 1)
		busy := false
		for {
			select {
			case <-quit:
				return
			case <-ctx.Done():
				if streaming.Load() {
					_ = rc.SetWriteDeadline(time.Unix(1, 0))
				}
				return
			case <-t.C:
				if !busy {
					busy = true
					go func() { res <- authz.Revalidate(ctx, g) }()
				}
				continue
			case err := <-res:
				busy = false
				if err != nil {
					cancel()
					continue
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
