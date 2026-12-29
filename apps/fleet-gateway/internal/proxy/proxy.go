// Package proxy is the MCP reverse proxy: the per-route handler, header
// allowlists and SSE streaming.
package proxy

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/navikt/copilot/fleet-gateway/internal/audit"
	"github.com/navikt/copilot/fleet-gateway/internal/httpx"
	"github.com/navikt/copilot/fleet-gateway/internal/identity"
	"github.com/navikt/copilot/fleet-gateway/internal/inflight"
	"github.com/navikt/copilot/fleet-gateway/internal/metrics"
	"github.com/navikt/copilot/fleet-gateway/internal/oauth"
	"github.com/navikt/copilot/fleet-gateway/internal/policy"
	"github.com/navikt/copilot/fleet-gateway/internal/routing"
	"github.com/navikt/copilot/fleet-gateway/internal/session"
	"github.com/navikt/copilot/fleet-gateway/internal/teamtoken"
)

// Body caps and other proxy limits.
const (
	MaxMCPRequestBodyBytes  = 1 << 20  // 1 MiB
	MaxMCPResponseBodyBytes = 10 << 20 // 10 MiB for non-SSE responses
	maxMCPSessionIDBytes    = 256
)

var allowedUpstreamRequestHeaders = map[string]bool{
	"Content-Type":         true,
	"Accept":               true,
	"Mcp-Session-Id":       true,
	"Mcp-Protocol-Version": true,
	"Last-Event-Id":        true,
	// MCP 2026-07-28 Streamable HTTP request metadata; upstream validates them against the body.
	"Mcp-Method": true,
	"Mcp-Name":   true,
}

const (
	// MaxRequestHeaderBytes covers every Mcp-Param-* at its cap (128 KiB), a bearer token
	// and the other headers with room to spare; Go's default is 1 MiB.
	MaxRequestHeaderBytes = 192 << 10
)

// Tool policy decision reasons, logged in the audit line.
const (
	reasonAmbiguous      = policy.ReasonAmbiguous
	reasonHeaderMismatch = policy.ReasonHeaderMismatch
)

var allowedUpstreamResponseHeaders = map[string]bool{
	"Content-Type":         true,
	"Cache-Control":        true,
	"Mcp-Session-Id":       true,
	"Mcp-Protocol-Version": true,
	"Last-Event-Id":        true,
	"Retry-After":          true, // an MCP server's 429 or 503 reaches the caller (#3768)
}

var hopByHopHeaders = map[string]bool{
	"Connection":          true,
	"Proxy-Connection":    true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

// TeamTokenSource acquires downstream Entra OBO tokens for team MCP servers.
type TeamTokenSource interface {
	// route is the entry the request was dispatched with, so the token's
	// audience and the upstream come from one snapshot (#2641).
	TeamToken(ctx context.Context, sessionID string, route routing.Route) (string, error)
}

// Defaults when the matching Config field is zero.
const (
	DefaultOutboundTimeout = 10 * time.Second
	DefaultSessionMaxAge   = 12 * time.Hour
)

// Config is the part of the gateway configuration the proxy reads.
type Config struct {
	BaseURL              string
	GatewayDisabled      bool
	DisabledRoutes       map[string]bool
	RiskEnforcement      string
	HTTPClient           *http.Client
	ProxyHeaderTimeout   time.Duration
	SSEMaxDuration       time.Duration
	SSEIdleTimeout       time.Duration
	SSEMaxBytes          int64
	MaxResponseBodyBytes int64
	MCPSessionUserCap    int
	SessionMaxAge        time.Duration
}

// Handler holds what the MCP handler needs from the gateway.
type Handler struct {
	Cfg               Config
	Now               func() time.Time
	Store             session.Store
	GetSession        func(ctx context.Context, hash string) (*oauth.Session, bool, error)
	MCPSessionUserKey func(navIdent string) string
	Client            *http.Client
	InFlight          inflight.Slots
	UserInFlight      *inflight.PerKey
	SSEStreams        inflight.Slots
	UserSSE           *inflight.PerKey
	RouteInFlight     *inflight.PerKey
	TeamTokens        TeamTokenSource
	// RiskCaller identifies the tools/call caller for the risk check; nil means a
	// logged-in human (#2964).
	RiskCaller func(*http.Request) policy.Caller
	// AgentOnly makes this the agent path's handler (#3745): the caller comes only
	// from the Agent in the request context, never from a bearer or session, and a
	// request without one is refused. A person handler ignores any Agent.
	AgentOnly bool
}

// Agent is a call the agent ingress verified (#3745). Every field comes from the
// verified actor JWT, fleet-control's lease and the person's token, never from a header.
type Agent struct {
	Caller identity.Caller
	Owner  string // the person's NAVident: per-user caps and MCP session owner
	Risk   policy.Caller
	Tools  map[string]bool // the grant's tools; ANDed with the route's
	Until  time.Time       // the lease's end: no upstream call starts after it
	// Token is the upstream (OBO) token for route; Assert signs Fleet-Agent-Assertion for one call.
	Token  func(ctx context.Context, route routing.Route) (string, error)
	Assert func(ctx context.Context, route routing.Route, tool, upstreamToken string) (string, error)
}

type agentKey struct{}

// WithAgent returns ctx carrying a verified agent call.
func WithAgent(ctx context.Context, a *Agent) context.Context {
	return context.WithValue(ctx, agentKey{}, a)
}

// ErrAgentUnavailable from Agent.Token means the person's token can no longer be used: 403 McpUnavailable.
var ErrAgentUnavailable = errors.New("agent MCP unavailable")

// HeaderAgentAssertion is the signed agent header the gateway adds upstream (mcp-pilot-design part 12).
const HeaderAgentAssertion = "Fleet-Agent-Assertion"

// agentTools is the route's allowlist ANDed with the grant: never nil, so an agent never passes all tools.
func agentTools(route, grant map[string]bool) map[string]bool {
	out := map[string]bool{}
	for t := range grant {
		if route == nil || route[t] {
			out[t] = true
		}
	}
	return out
}

// writeOverCapacity answers 503 with Retry-After instead of queueing.
func writeOverCapacity(w http.ResponseWriter, what string) {
	httpx.MarkShed(w, "cap")
	w.Header().Set("Retry-After", "1")
	httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
		"error":   "too_many_requests",
		"message": "fleet-gateway is at its limit of concurrent " + what + "; retry shortly",
	})
}

// NewHardenedClient returns the upstream client: bounded dial, TLS and header
// timeouts, capped response headers, no redirects.
func NewHardenedClient(headerTimeout time.Duration) *http.Client {
	if headerTimeout <= 0 {
		headerTimeout = DefaultOutboundTimeout
	}
	return &http.Client{
		Transport: &http.Transport{
			DialContext: (&net.Dialer{
				Timeout: 5 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: headerTimeout,
			IdleConnTimeout:       90 * time.Second,
			// Go's default is 10 MiB, outside the in-flight memory budget.
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirects refused")
		},
	}
}

// MCP returns the handler that authenticates, applies tool policy and proxies
// one route.
func (g *Handler) MCP(route routing.Route) http.HandlerFunc {
	fullRouteURL := g.Cfg.BaseURL + route.Route
	prmURL := g.Cfg.BaseURL + "/.well-known/oauth-protected-resource" + route.Route

	return func(w http.ResponseWriter, r *http.Request) {
		start := g.Now()
		outcome := "ok"
		streamed := false
		var caller identity.Caller
		rpcMethod := ""
		toolName := ""
		rawTool := ""
		decision := ""
		decisionReason := ""
		risk, riskDecision := "", ""
		headerMismatch := false
		scanIncomplete := false

		requestID := rand.Text()

		// Logs carry this instead of the NAVident: every team can read them (#3681).
		subjectKey := func() string {
			if caller.Subject == "" {
				return ""
			}
			return g.MCPSessionUserKey(caller.Subject)
		}

		// One OpenID AuthZEN-shaped record per decision (owner decision 2026-11-18, #2342).
		// decision is true only when the gateway's own checks let the request through;
		// context.outcome tells what happened after that.
		defer func() {
			metrics.ObserveMCPRequest(route, outcome, decision, decisionReason, toolName, rawTool, streamed, g.Now().Sub(start))
			audit.LogMCP(audit.MCP{
				Caller: caller, UserKey: subjectKey(),
				Method: rpcMethod, Tool: toolName,
				Route: strings.TrimPrefix(route.Route, "/mcp/"), Backend: route.Target,
				RequestID: requestID, HTTPMethod: r.Method,
				ScanIncomplete: scanIncomplete, HeaderMismatch: headerMismatch,
				ProtocolVersion: policy.ProtocolVersion(r.Header.Get("Mcp-Protocol-Version")),
				HasMcpMethod:    r.Header.Get("Mcp-Method") != "",
				HasMcpName:      r.Header.Get("Mcp-Name") != "",
				Outcome:         outcome, DurationMS: g.Now().Sub(start).Milliseconds(),
				Decision: decision, DecisionReason: decisionReason,
				Risk: risk, RiskDecision: riskDecision,
			})
		}()

		switch r.Method {
		case http.MethodPost, http.MethodGet, http.MethodDelete:
		default:
			outcome = "method_not_allowed"
			w.Header().Set("Allow", "GET, POST, DELETE")
			httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{
				"error":   "method_not_allowed",
				"message": "only GET, POST, and DELETE are supported",
			})
			return
		}

		if g.Cfg.GatewayDisabled || route.Disabled() {
			outcome = "disabled"
			httpx.MarkShed(w, "disabled")
			slog.Warn("route disabled by kill switch", "route", route.Route, "global", g.Cfg.GatewayDisabled)
			w.Header().Set("Retry-After", "300")
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error":   "temporarily_unavailable",
				"message": "this route is temporarily disabled by the gateway operator",
			})
			return
		}

		// Per-route kill switch: keyed on the path, so it holds whichever source
		// (file or fleet-control snapshot) supplied the route.
		if g.Cfg.DisabledRoutes[route.Route] {
			outcome = "route_disabled"
			httpx.MarkShed(w, "route_disabled")
			slog.Warn("route disabled by GATEWAY_DISABLED_ROUTES", "route", route.Route)
			w.Header().Set("Retry-After", "300")
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error":   "temporarily_unavailable",
				"message": "this route is temporarily disabled by the gateway operator",
			})
			return
		}

		var (
			ag         *Agent
			tokenHash  string
			ownerIdent string // NAVident: caps and MCP session owner
			rc         policy.Caller
		)
		if g.AgentOnly {
			ag, _ = r.Context().Value(agentKey{}).(*Agent)
			if ag == nil || ag.Owner == "" || !ag.Risk.Agent || !ag.Risk.AgentComplete() || ag.Token == nil || ag.Assert == nil {
				outcome = "agent_identity_incomplete"
				httpx.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "no verified agent call"})
				return
			}
			caller, ownerIdent, rc = ag.Caller, ag.Owner, ag.Risk
		} else {
			token, ok := extractBearerToken(r.Header.Get("Authorization"))
			if !ok {
				outcome = "unauthorized"
				writeUnauthorized(w, prmURL, bearerPresented(r.Header.Get("Authorization")))
				return
			}

			tokenHash = oauth.HashToken(token)
			sess, ok, err := g.GetSession(r.Context(), tokenHash)
			if err != nil {
				outcome = "store_error"
				slog.Warn("session lookup failed", "route", route.Route, "error", err)
				httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
					"error":   "temporarily_unavailable",
					"message": "session store unavailable",
				})
				return
			}
			if !ok || !g.Now().Before(sess.Expiry) {
				outcome = "unauthorized"
				writeUnauthorized(w, prmURL, true)
				return
			}

			// Identity comes from the validated session only, never from a header.
			caller, err = identity.SessionResolver{}.Resolve(identity.Session{NAVIdent: sess.NAVIdent, ClientID: sess.ClientID})
			if err != nil {
				outcome = "unauthorized"
				writeUnauthorized(w, prmURL, true)
				return
			}

			if sess.Resource != fullRouteURL {
				outcome = "forbidden_resource"
				httpx.WriteJSON(w, http.StatusForbidden, map[string]string{
					"error":   "invalid_target",
					"message": "token is not bound to this route",
				})
				return
			}

			// An agent caller without its run or max_risk is refused.
			if g.RiskCaller != nil {
				rc = g.RiskCaller(r)
			}
			if rc.Agent && !rc.AgentComplete() {
				outcome = "agent_identity_incomplete"
				httpx.WriteJSON(w, http.StatusForbidden, map[string]string{
					"error":   "forbidden",
					"message": "agent caller has no profile, job, attempt or max_risk",
				})
				return
			}
			ownerIdent = sess.NAVIdent
		}
		sessionOwner := rc.SessionOwner(ownerIdent)

		if len(r.Header.Values("Mcp-Session-Id")) > 1 {
			outcome = "bad_request"
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{
				"error":   "invalid_request",
				"message": "only one Mcp-Session-Id header is allowed",
			})
			return
		}
		reqSessionID := r.Header.Get("Mcp-Session-Id")
		ownsReqSession := false
		if reqSessionID != "" {
			if len(reqSessionID) > maxMCPSessionIDBytes {
				outcome = "bad_request"
				httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{
					"error":   "invalid_request",
					"message": "Mcp-Session-Id exceeds maximum allowed length",
				})
				return
			}
			owner, found, getErr := g.Store.Get(r.Context(), session.KindMCPSession, route.Route+"\n"+reqSessionID)
			if errors.Is(getErr, session.ErrSealUnknownKID) {
				// Fail closed: treating the row as missing would let any caller ride the owner's upstream session.
				outcome = "mcp_session_unverifiable"
				slog.Warn("mcp session binding sealed with unknown key id", "route", route.Route)
				httpx.WriteJSON(w, http.StatusForbidden, map[string]string{
					"error":   "forbidden",
					"message": "Mcp-Session-Id cannot be verified; start a new MCP session",
				})
				return
			}
			if getErr != nil {
				outcome = "store_error"
				slog.Warn("mcp session lookup failed", "route", route.Route, "error", getErr)
				httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
					"error":   "temporarily_unavailable",
					"message": "session store unavailable",
				})
				return
			}
			switch {
			case found:
				if string(owner) != sessionOwner {
					outcome = "mcp_session_mismatch"
					slog.Warn("mcp session id belongs to another user",
						"user_key", subjectKey(),
						"route", route.Route,
					)
					httpx.WriteJSON(w, http.StatusForbidden, map[string]string{
						"error":   "forbidden",
						"message": "Mcp-Session-Id belongs to another user",
					})
					return
				}
				ownsReqSession = true
			case rc.Agent:
				// An agent may only use sessions bound to its own run; an unbound
				// id could be another caller's live upstream session.
				outcome = "mcp_session_mismatch"
				httpx.WriteJSON(w, http.StatusForbidden, map[string]string{
					"error":   "forbidden",
					"message": "Mcp-Session-Id is not bound to this agent run",
				})
				return
			default:
				// Nobody is known to own it, so it could be another person's live
				// session. 404 is how MCP tells the client to initialize again.
				outcome = "mcp_session_unbound"
				httpx.WriteJSON(w, http.StatusNotFound, map[string]string{
					"error":   "session_not_found",
					"message": "Mcp-Session-Id is unknown or expired; start a new MCP session",
				})
				return
			}
		}

		// After auth, so bogus bearers cannot take slots; before the body read,
		// since the cap bounds buffered memory. The per-user cap comes first so
		// one user cannot fill a route or pod; the route cap comes next so one
		// slow upstream cannot hold every global slot.
		userKey := g.MCPSessionUserKey(ownerIdent)
		releaseUserSlot, ok := g.UserInFlight.TryAcquire(userKey)
		if !ok {
			outcome = "user_cap"
			decision = "deny"
			decisionReason = "user_cap"
			httpx.MarkShed(w, "user_cap")
			w.Header().Set("Retry-After", "1")
			httpx.WriteJSON(w, http.StatusTooManyRequests, map[string]string{
				"error":   "too_many_requests",
				"message": "too many concurrent MCP requests for this user; retry shortly",
			})
			return
		}
		defer releaseUserSlot()
		releaseRouteSlot, ok := g.RouteInFlight.TryAcquire(route.Route)
		if !ok {
			outcome = "over_capacity"
			writeOverCapacity(w, "MCP requests on this route")
			return
		}
		defer releaseRouteSlot()
		releaseGlobalSlot, ok := g.InFlight.TryAcquire()
		if !ok {
			outcome = "over_capacity"
			writeOverCapacity(w, "MCP requests")
			return
		}
		defer releaseGlobalSlot()
		releaseSlot := func() { releaseGlobalSlot(); releaseRouteSlot(); releaseUserSlot() }

		r.Body = http.MaxBytesReader(w, r.Body, MaxMCPRequestBodyBytes)
		reqBody, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				outcome = "payload_too_large"
				httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
					"error":   "payload_too_large",
					"message": "request body exceeds maximum allowed size",
				})
				return
			}
			outcome = "bad_request"
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{
				"error":   "invalid_request",
				"message": "failed to read request body",
			})
			return
		}

		if !policy.HeadersValid(r.Header) {
			outcome = "bad_request"
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{
				"error":   "invalid_request",
				"message": "too many, too large, duplicate or non-ASCII Mcp-* headers",
			})
			return
		}
		// Policy and upstream could read different Content-Type values (#2851).
		if len(r.Header.Values("Content-Type")) > 1 {
			outcome = "bad_request"
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{
				"error":   "invalid_request",
				"message": "more than one Content-Type header",
			})
			return
		}

		allowed := route.AllowedTools
		if ag != nil {
			allowed = agentTools(route.AllowedTools, ag.Tools)
		}
		pd := policy.Decide(r.Method, allowed, route.Extensions, r.Header, reqBody, rc.Agent)
		rpcMethod, toolName, scanIncomplete, headerMismatch = pd.Method, pd.Tool, pd.ScanIncomplete, pd.HeaderMismatch
		rawTool = pd.RawTool
		decision, decisionReason = "allow", pd.Reason
		if !pd.Allow {
			decision = "deny"
		}
		switch {
		case pd.NonPostBody:
			outcome = "bad_request"
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{
				"error":   "invalid_request",
				"message": "request body is only accepted on POST",
			})
			return
		case pd.Reason == reasonHeaderMismatch:
			outcome = "tool_denied"
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{
				"jsonrpc": "2.0",
				"id":      nil,
				"error":   map[string]any{"code": -32020, "message": "Mcp-Method or Mcp-Name does not match the request body"},
			})
			return
		case !pd.Allow:
			outcome = "tool_denied"
			writeToolDenied(w, pd.Reason)
			return
		}

		// Tool risk at tools/call (#2964). A batch with a call counts as write.
		if pd.RawTool != "" || (pd.Method == "batch" && pd.Tool != "") {
			toolRisks := route.ToolRisk
			if pd.Method == "batch" {
				toolRisks = nil
			}
			callRisk, rd, refuse := policy.CheckRisk(toolRisks, pd.RawTool, route.DataClass, rc, g.Cfg.RiskEnforcement == "enforce")
			risk, riskDecision = callRisk.String(), rd
			metrics.ObserveRiskDecision(route, pd.RawTool, callRisk, rc.Kind(), riskDecision)
			if refuse {
				outcome, decision, decisionReason = "tool_denied", "deny", policy.ReasonRisk
				writeRiskDenied(w, pd.RawTool, callRisk, policy.ConfidentialFor(rc, route.DataClass, callRisk))
				return
			}
		}

		// Reserve the SSE slot before the upstream call: a 503 after the tool
		// already ran, or after a session was bound, would lie to the client.
		// A request that accepts SSE holds one until the response proves it JSON.
		releaseStream, streamReserved := func() {}, false
		if r.Method == http.MethodGet || acceptsEventStream(r.Header) {
			releaseUserStream, ok := g.UserSSE.TryAcquire(userKey)
			if !ok {
				outcome = "user_sse_cap"
				decision = "deny"
				decisionReason = "user_sse_cap"
				httpx.MarkShed(w, "user_sse_cap")
				w.Header().Set("Retry-After", "1")
				httpx.WriteJSON(w, http.StatusTooManyRequests, map[string]string{
					"error":   "too_many_requests",
					"message": "too many concurrent SSE streams for this user; retry shortly",
				})
				return
			}
			defer releaseUserStream()
			releaseGlobalStream, ok := g.SSEStreams.TryAcquire()
			if !ok {
				// Shed, not a decision: same as over_capacity above.
				decision, decisionReason = "", ""
				outcome = "sse_over_capacity"
				writeOverCapacity(w, "SSE streams")
				return
			}
			defer releaseGlobalStream()
			releaseStream = func() { releaseGlobalStream(); releaseUserStream() }
			streamReserved = true
		}

		if ag == nil && g.TeamTokens == nil {
			outcome = "upstream_token_error"
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{
				"error":   "upstream_token_error",
				"message": "team token source is not configured",
			})
			return
		}

		var teamToken string
		if ag != nil {
			teamToken, err = ag.Token(r.Context(), route)
		} else {
			teamToken, err = g.TeamTokens.TeamToken(r.Context(), tokenHash, route)
		}
		if errors.Is(err, ErrAgentUnavailable) {
			outcome = "agent_mcp_unavailable"
			w.Header().Set("Cache-Control", "no-store")
			httpx.WriteJSON(w, http.StatusForbidden, map[string]any{
				"kind": "Status", "apiVersion": "v1", "status": "Failure",
				"code": http.StatusForbidden, "reason": "McpUnavailable", "message": "MCP is not available for this job",
			})
			return
		}
		if err != nil {
			var missingAccess *teamtoken.AccessMissingError
			if errors.As(err, &missingAccess) {
				outcome = "upstream_access_missing"
				httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{
					"error":   "upstream_access_missing",
					"message": missingAccess.Error(),
				})
				return
			}
			outcome = "upstream_token_error"
			slog.Warn("team token failed", "route", route.Route, "reason", err.Error())
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{
				"error":   "upstream_token_error",
				"message": "failed to acquire upstream team token",
			})
			return
		}

		// The client query string is dropped: Streamable HTTP carries everything
		// in headers and body, so a query would only reach the upstream unchecked (#2851).
		targetURL := route.ParsedURL.String()
		var bodyBuf atomic.Pointer[[]byte]
		// Track the latest reader so a failed attempt cannot drop the buffer during a retry.
		var latestBodyDone atomic.Pointer[chan struct{}]
		newBodyReader := func() *droppableBytes {
			done := make(chan struct{})
			latestBodyDone.Store(&done)
			return &droppableBytes{b: &bodyBuf, done: done}
		}
		var bodyReader io.Reader
		if len(reqBody) > 0 {
			b := reqBody
			bodyBuf.Store(&b)
			bodyReader = newBodyReader()
		}
		upCtx, upCancel := context.WithCancel(r.Context())
		defer upCancel()

		upReq, err := http.NewRequestWithContext(upCtx, r.Method, targetURL, bodyReader)
		if err != nil {
			outcome = "upstream_error"
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{
				"error":   "upstream_error",
				"message": "failed to build upstream request",
			})
			return
		}
		if len(reqBody) > 0 {
			upReq.ContentLength = int64(len(reqBody))
			upReq.GetBody = func() (io.ReadCloser, error) {
				return newBodyReader(), nil
			}
		}

		copyAllowlistedHeaders(upReq.Header, r.Header, allowedUpstreamRequestHeaders)
		copyMCPParamHeaders(upReq.Header, r.Header)
		upReq.Header.Set("Authorization", "Bearer "+teamToken)
		if ag != nil {
			assertion, signErr := ag.Assert(r.Context(), route, pd.RawTool, teamToken)
			if signErr != nil {
				outcome = "agent_assertion_error"
				slog.Error("agent assertion signing failed", "route", route.Route, "error", signErr)
				w.Header().Set("Retry-After", "5")
				httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "temporarily_unavailable", "message": "agent assertion unavailable"})
				return
			}
			// Texas and KMS took time: the lease is checked once more right before the call leaves.
			if !g.Now().Before(ag.Until) {
				outcome = "agent_lease_ended"
				httpx.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "no access"})
				return
			}
			upReq.Header.Set(HeaderAgentAssertion, assertion)
		}

		client := g.Client
		if client == nil {
			client = g.Cfg.HTTPClient
		}
		resp, err := client.Do(upReq) //nolint:gosec // upstream URL validated by routing.Validate
		if err != nil {
			outcome = "upstream_error"
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{
				"error":   "upstream_error",
				"message": "upstream request failed",
			})
			return
		}
		defer func() { _ = resp.Body.Close() }()

		mcpSessionTTL := g.Cfg.SessionMaxAge
		if mcpSessionTTL <= 0 {
			mcpSessionTTL = DefaultSessionMaxAge
		}
		// bindMCPSession reports whether id now belongs to the caller.
		bindMCPSession := func(id string) bool {
			key := route.Route + "\n" + id
			// Never take over an id another user already owns.
			owner, found, getErr := g.Store.Get(r.Context(), session.KindMCPSession, key)
			if getErr != nil || (found && string(owner) != sessionOwner) {
				slog.Warn("mcp session bind skipped", "route", route.Route, "owned_by_other", found, "error", getErr)
				reason := metrics.BindOwnedByOther
				if getErr != nil {
					reason = metrics.BindStoreError
				}
				metrics.ObserveMCPSessionBindFailure(reason)
				return false
			}
			if found {
				return true // already ours; skipping keeps the per-user count exact
			}
			// Count live rows: a counter drifted when session rows expired without decrementing.
			// shortcut: count-then-put is not atomic across pods, so the cap is approximate; fine as defence in depth.
			userKey := g.MCPSessionUserKey(ownerIdent)
			count, cntErr := g.Store.CountPrefix(r.Context(), session.KindMCPSessionUser, userKey+":")
			if cntErr != nil {
				slog.Warn("mcp session bind skipped: count failed", "route", route.Route, "error", cntErr)
				metrics.ObserveMCPSessionBindFailure(metrics.BindStoreError)
				return false
			}
			if count >= g.Cfg.MCPSessionUserCap {
				slog.Warn("mcp session bind skipped: per-user cap reached", "route", route.Route, "user_key", userKey)
				metrics.ObserveMCPSessionBindFailure(metrics.BindUserCap)
				return false
			}
			if putErr := g.Store.Put(r.Context(), session.KindMCPSession, key, []byte(sessionOwner), mcpSessionTTL); putErr != nil {
				slog.Warn("mcp session bind failed", "route", route.Route, "error", putErr)
				metrics.ObserveMCPSessionBindFailure(metrics.BindStoreError)
				return false
			}
			_ = g.Store.Put(r.Context(), session.KindMCPSessionUser, userKey+":"+key, []byte("1"), mcpSessionTTL)
			return true
		}
		// A terminated session frees its binding and the user's slot under the cap.
		if r.Method == http.MethodDelete && ownsReqSession && resp.StatusCode < 300 {
			// Pop, not Delete: only the request that removed the binding frees the slot,
			// so concurrent DELETEs of one session cannot decrement twice.
			key := route.Route + "\n" + reqSessionID
			if _, removed, delErr := g.Store.Pop(r.Context(), session.KindMCPSession, key); delErr != nil {
				slog.Warn("mcp session unbind failed", "route", route.Route, "error", delErr)
			} else if removed {
				_ = g.Store.Delete(r.Context(), session.KindMCPSessionUser, g.MCPSessionUserKey(ownerIdent)+":"+key)
			}
		}
		// Bind only ids the upstream issued on a successful response (MCP streamable HTTP).
		// A client-supplied id is never bound.
		// A DELETE ends the session, so an id echoed on its response is not bound again.
		// The binding waits until the reply is accepted, so a 502 below leaves none.
		// The client only gets ids it owns: an unbound one would be refused on the next
		// request, and without an id the reply still works for stateless upstreams (#3687).
		bindUpstreamSessions := func() {
			issued := resp.Header.Values("Mcp-Session-Id")
			resp.Header.Del("Mcp-Session-Id")
			if r.Method == http.MethodDelete {
				return
			}
			for _, id := range issued {
				switch {
				case id == "":
				case ownsReqSession && id == reqSessionID:
					resp.Header.Add("Mcp-Session-Id", id)
				case resp.StatusCode >= 300:
				case len(id) > maxMCPSessionIDBytes:
					slog.Warn("mcp session bind skipped: id too long", "route", route.Route)
					metrics.ObserveMCPSessionBindFailure(metrics.BindIDTooLong)
				case bindMCPSession(id):
					resp.Header.Add("Mcp-Session-Id", id)
				}
			}
		}

		if isEventStream(resp.Header.Get("Content-Type")) {
			// A stream buffers nothing but may stay open for SSE_MAX_DURATION:
			// move it from the in-flight cap to its own so streams cannot starve tool calls.
			if !streamReserved {
				// The client did not accept SSE, so no slot was reserved (MCP forbids this reply).
				outcome = "upstream_unexpected_sse"
				httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{
					"error":   "upstream_error",
					"message": "upstream answered with an event stream the client did not accept",
				})
				return
			}
			streamed = true
			bindUpstreamSessions()
			releaseSlot()
			// Drop references to the buffered request body (up to 1 MiB) before
			// streaming so long-lived SSE connections do not pin it on the heap
			// via locals, resp.Request -> upReq, or Transport's rewind copy in readLoop.
			// Wait for the latest reader to copy all bytes so an early-flushing upstream gets the full body.
			if donePtr := latestBodyDone.Load(); donePtr != nil {
				done := *donePtr
				select {
				case <-done:
					bodyBuf.Store(nil)
				default:
					go func() {
						select {
						case <-done:
						case <-upCtx.Done():
						}
						bodyBuf.Store(nil)
					}()
				}
			}
			reqBody = nil    //nolint:ineffassign // drop heap reference before long-lived SSE stream
			bodyReader = nil //nolint:ineffassign // drop heap reference before long-lived SSE stream
			upReq.Body = nil
			upReq.GetBody = nil
			copyAllowlistedHeaders(w.Header(), resp.Header, allowedUpstreamResponseHeaders)
			rc := http.NewResponseController(w)
			_ = rc.SetWriteDeadline(time.Time{})
			w.WriteHeader(resp.StatusCode)
			if streamErr := streamSSE(upCtx, w, rc, resp.Body, g.Cfg.SSEMaxDuration, g.Cfg.SSEIdleTimeout, g.Cfg.SSEMaxBytes); streamErr != nil {
				outcome = "stream_error"
			} else if resp.StatusCode >= 400 {
				outcome = fmt.Sprintf("upstream_%d", resp.StatusCode)
			}
			return
		}

		releaseStream()

		maxRespBytes := g.Cfg.MaxResponseBodyBytes
		if maxRespBytes <= 0 {
			maxRespBytes = MaxMCPResponseBodyBytes
		}
		if resp.ContentLength > maxRespBytes {
			outcome = "response_too_large"
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{
				"error":   "response_too_large",
				"message": "upstream response exceeds maximum allowed size",
			})
			return
		}

		bodyTimeout := g.Cfg.ProxyHeaderTimeout
		if bodyTimeout <= 0 {
			bodyTimeout = DefaultOutboundTimeout
		}
		bodyTimer := time.AfterFunc(bodyTimeout, upCancel)
		respBody, respLen, err := readChunks(resp.Body, maxRespBytes+1)
		bodyTimer.Stop()
		if err != nil {
			outcome = "stream_error"
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{
				"error":   "upstream_error",
				"message": "failed to read upstream response",
			})
			return
		}
		if respLen > maxRespBytes {
			outcome = "response_too_large"
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{
				"error":   "response_too_large",
				"message": "upstream response exceeds maximum allowed size",
			})
			return
		}

		bindUpstreamSessions()
		copyAllowlistedHeaders(w.Header(), resp.Header, allowedUpstreamResponseHeaders)
		w.WriteHeader(resp.StatusCode)
		for _, chunk := range respBody {
			if _, err := w.Write(chunk); err != nil {
				outcome = "stream_error"
				return
			}
		}
		if resp.StatusCode >= 400 {
			outcome = fmt.Sprintf("upstream_%d", resp.StatusCode)
		}
	}
}

// readChunks reads up to limit bytes in fixed 32 KiB chunks. Unlike io.ReadAll
// it never reallocates, so a body costs its size in memory, not up to ~2x
// plus the discarded backing arrays.
func readChunks(r io.Reader, limit int64) ([][]byte, int64, error) {
	const chunkSize = 32 << 10
	var chunks [][]byte
	var total int64
	for total < limit {
		buf := make([]byte, min(chunkSize, limit-total))
		n := 0
		for n < len(buf) {
			m, err := r.Read(buf[n:])
			n += m
			// Only io.EOF is a clean end. io.ErrUnexpectedEOF means the body
			// stopped short of its Content-Length; io.ReadFull would hide that.
			if err == io.EOF { //nolint:errorlint // Read returns io.EOF itself, never wrapped
				total += int64(n)
				if n > 0 {
					chunks = append(chunks, buf[:n])
				}
				return chunks, total, nil
			}
			if err != nil {
				return nil, total + int64(n), err
			}
		}
		chunks = append(chunks, buf)
		total += int64(n)
	}
	return chunks, total, nil
}

// droppableBytes streams a buffered body via a shared slice pointer so the SSE
// branch can release the underlying array even when net/http.Transport cloned
// upReq in setupRewindBody and kept the clone on persistConn.readLoop.
type droppableBytes struct {
	b        *atomic.Pointer[[]byte]
	off      int
	done     chan struct{}
	doneOnce sync.Once
}

func (d *droppableBytes) markDone() {
	if d.done != nil {
		d.doneOnce.Do(func() { close(d.done) })
	}
}

func (d *droppableBytes) Read(p []byte) (int, error) {
	bp := d.b.Load()
	if bp == nil || d.off >= len(*bp) {
		d.markDone()
		return 0, io.EOF
	}
	n := copy(p, (*bp)[d.off:])
	d.off += n
	if d.off >= len(*bp) {
		d.markDone()
	}
	return n, nil
}

func (d *droppableBytes) Close() error {
	d.markDone()
	return nil
}

func streamSSE(
	ctx context.Context,
	w io.Writer,
	rc *http.ResponseController,
	body io.ReadCloser,
	maxDuration time.Duration,
	idleTimeout time.Duration,
	maxBytes int64,
) error {
	streamCtx, cancelStream := context.WithCancelCause(ctx)
	defer cancelStream(nil)

	if maxDuration > 0 {
		maxTimer := time.AfterFunc(maxDuration, func() {
			cancelStream(errors.New("sse max duration exceeded"))
		})
		defer maxTimer.Stop()
	}

	var idleTimer *time.Timer
	if idleTimeout > 0 {
		idleTimer = time.AfterFunc(idleTimeout, func() {
			cancelStream(errors.New("sse idle timeout exceeded"))
		})
		defer idleTimer.Stop()
	}

	cbDone := make(chan struct{})
	stopAfter := context.AfterFunc(streamCtx, func() {
		defer close(cbDone)
		// Set write deadline before waking body.Read so it cannot land after ServeHTTP returns.
		if rc != nil {
			_ = rc.SetWriteDeadline(time.Now())
		}
		_ = body.Close()
	})
	defer func() {
		// stopAfter does not wait for a running callback; wait here before releasing the conn.
		if !stopAfter() {
			<-cbDone
		}
	}()

	if ferr := flushSSE(rc); ferr != nil {
		return ferr
	}

	var totalBytes int64
	buf := make([]byte, 32*1024)
	for {
		if streamCtx.Err() != nil {
			return context.Cause(streamCtx)
		}
		n, err := body.Read(buf)
		if n > 0 {
			if streamCtx.Err() != nil {
				return context.Cause(streamCtx)
			}
			if maxBytes > 0 && totalBytes+int64(n) > maxBytes {
				remaining := maxBytes - totalBytes
				if remaining > 0 {
					if _, werr := w.Write(buf[:remaining]); werr != nil {
						return werr
					}
					if ferr := flushSSE(rc); ferr != nil {
						return ferr
					}
				}
				return errors.New("sse max bytes exceeded")
			}
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			if ferr := flushSSE(rc); ferr != nil {
				return ferr
			}
			totalBytes += int64(n)
			if idleTimer != nil {
				idleTimer.Reset(idleTimeout)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			if cause := context.Cause(streamCtx); cause != nil {
				return cause
			}
			return err
		}
	}
}

func flushSSE(rc *http.ResponseController) error {
	if rc == nil {
		return nil
	}
	if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// writeToolDenied answers a denied POST with a JSON-RPC error and never
// forwards it. An ambiguous body is a malformed request: HTTP 400 with
// -32600 Invalid Request. A tool outside the allowlist is HTTP 403 with
// -32602, the code MCP uses for an unknown tool, so clients treat it as a
// tool that does not exist. The id is null: for a batch or an ambiguous body
// the gateway cannot name one id without guessing.
func writeToolDenied(w http.ResponseWriter, reason string) {
	status, code, msg := http.StatusForbidden, -32602, "tool is not allowed on this route"
	if reason == reasonAmbiguous {
		status, code, msg = http.StatusBadRequest, -32600, "invalid_request: ambiguous JSON-RPC body"
	}
	if reason == policy.ReasonAgentMethod {
		code, msg = -32601, "method is not allowed for agent callers"
	}
	if reason == policy.ReasonExtension {
		msg = "skills and MCP Apps methods are not enabled on this route"
	}
	httpx.WriteJSON(w, status, map[string]any{
		"jsonrpc": "2.0",
		"id":      nil,
		"error":   map[string]any{"code": code, "message": msg},
	})
}

// writeRiskDenied returns a JSON-RPC error for a confidential write or a call above the caller's max_risk.
func writeRiskDenied(w http.ResponseWriter, tool string, r policy.Risk, confidential bool) {
	subject := "batch"
	if tool != "" {
		subject = fmt.Sprintf("tool %q", tool)
	}
	msg := fmt.Sprintf("%s has risk %s, above what this caller may use", subject, r)
	if confidential {
		msg = fmt.Sprintf("%s has risk %s and the route holds confidential data", subject, r)
	}
	httpx.WriteJSON(w, http.StatusForbidden, map[string]any{
		"jsonrpc": "2.0",
		"id":      nil,
		"error":   map[string]any{"code": -32602, "message": msg},
	})
}

// writeUnauthorized sends the 401 challenge. RFC 6750 s3.1: error only when the
// request carried credentials; without any, a bare challenge. resource_metadata
// per RFC 9728 s5.1 and MCP authorization (Protected Resource Metadata Discovery).
func writeUnauthorized(w http.ResponseWriter, prmURL string, presented bool) {
	challenge := fmt.Sprintf(`Bearer resource_metadata="%s"`, prmURL)
	if presented {
		challenge = fmt.Sprintf(`Bearer error="invalid_token", resource_metadata="%s"`, prmURL)
	}
	w.Header().Set("WWW-Authenticate", challenge)
	httpx.WriteJSON(w, http.StatusUnauthorized, map[string]string{
		"error":   "invalid_token",
		"message": "missing, invalid, or expired bearer token",
	})
}

// bearerPresented reports whether the request used the Bearer scheme (RFC 6750
// s3.1: only then does an invalid token earn error="invalid_token"; other
// schemes get the bare challenge). Scheme match is case-insensitive.
func bearerPresented(authHeader string) bool {
	scheme, _, _ := strings.Cut(strings.TrimSpace(authHeader), " ")
	return strings.EqualFold(scheme, "Bearer")
}

func extractBearerToken(authHeader string) (string, bool) {
	if len(authHeader) <= len("Bearer ") {
		return "", false
	}
	if !strings.EqualFold(authHeader[:len("Bearer ")], "Bearer ") {
		return "", false
	}
	tok := strings.TrimSpace(authHeader[len("Bearer "):])
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		return "", false
	}
	return tok, true
}

func copyAllowlistedHeaders(dst, src http.Header, allowlist map[string]bool) {
	connTokens := connectionHeaderTokens(src)
	for k, vals := range src {
		ck := textproto.CanonicalMIMEHeaderKey(k)
		if hopByHopHeaders[ck] || connTokens[ck] || !allowlist[ck] {
			continue
		}
		for _, v := range vals {
			dst.Add(ck, v)
		}
	}
}

// copyMCPParamHeaders forwards Mcp-Param-* unchanged, as the spec requires of intermediaries.
// Callers must check policy.HeadersValid first.
func copyMCPParamHeaders(dst, src http.Header) {
	connTokens := connectionHeaderTokens(src)
	for k, vals := range src {
		ck := textproto.CanonicalMIMEHeaderKey(k)
		if !policy.IsMCPParamHeader(ck) || connTokens[ck] {
			continue
		}
		for _, v := range vals {
			dst.Add(ck, v)
		}
	}
}

func connectionHeaderTokens(h http.Header) map[string]bool {
	tokens := make(map[string]bool)
	for _, val := range h.Values("Connection") {
		for _, part := range strings.Split(val, ",") {
			name := textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(part))
			if name != "" {
				tokens[name] = true
			}
		}
	}
	return tokens
}

// acceptsEventStream reports whether the Accept header admits text/event-stream.
// The most specific matching range decides (RFC 9110 12.5.1), so
// "text/event-stream;q=0, */*;q=1" refuses a stream.
func acceptsEventStream(h http.Header) bool {
	best, bestQ := -1, 0.0
	for _, v := range h.Values("Accept") {
		for _, part := range strings.Split(v, ",") {
			mt, params, err := mime.ParseMediaType(strings.TrimSpace(part))
			if err != nil {
				continue
			}
			spec := map[string]int{"text/event-stream": 3, "text/*": 2, "*/*": 1}[mt]
			if spec == 0 {
				continue
			}
			q := 1.0
			if raw, ok := params["q"]; ok {
				if f, qerr := strconv.ParseFloat(raw, 64); qerr == nil {
					q = f
				}
			}
			if spec > best || (spec == best && q > bestQ) {
				best, bestQ = spec, q
			}
		}
	}
	return best > 0 && bestQ > 0
}

func isEventStream(contentType string) bool {
	if contentType == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && strings.EqualFold(mediaType, "text/event-stream")
}
