package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/navikt/copilot/fleet-gateway/internal/config"
	"github.com/navikt/copilot/fleet-gateway/internal/httpx"
	"github.com/navikt/copilot/fleet-gateway/internal/identity"
	"github.com/navikt/copilot/fleet-gateway/internal/policy"
	"github.com/navikt/copilot/fleet-gateway/internal/proxy"
	"github.com/navikt/copilot/fleet-gateway/internal/routing"
	"github.com/navikt/copilot/fleet-gateway/internal/teamtoken"
	"github.com/navikt/copilot/fleet-gateway/internal/ttlmap"
	"github.com/navikt/copilot/lib/actorjwt"
)

// Agent ingress (#3768, #3812): fleet-gateway-runtime's MCP proxy calls /agent/v1/mcp/<namespace>/<name> for a kjøring.
// The proxy's Entra app token is in Authorization, the kjøring's Substrate actor JWT in Fleet-Actor-Token, and the
// pair in X-Fleet-Run-Id and X-Fleet-Lease-Id, which the egress proxy sets from trusted context after stripping any
// copy the harness sent (harness contract v1 §1). Team and run come only from the verified JWT, and X-Fleet-Run-Id
// must name the same run. The grants come from fleet-control's lease lookup for exactly that pair.
const (
	headerActorToken     = "Fleet-Actor-Token" //nolint:gosec // a header name, not a credential
	headerActorBinding   = "Fleet-Actor-Binding"
	headerAgentAssertion = "Fleet-Agent-Assertion"
	headerRunID          = "X-Fleet-Run-Id"
	headerLeaseID        = "X-Fleet-Lease-Id"
	agentRetryAfter      = "5"
	agentLookupTimeout   = 2 * time.Second
	agentMaxAnswerBytes  = 1 << 20
)

// agentHeaders are the agent-only request headers. The person path drops every copy, and the agent path drops
// them (and Authorization) before anything goes upstream.
var agentHeaders = []string{headerActorToken, headerActorBinding, headerAgentAssertion, headerRunID, headerLeaseID}

// uuidRe is a lowercase UUID, the only form run and lease ids take.
var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type actorVerifier interface {
	Verify(ctx context.Context, bearer string) (actorjwt.Claims, error)
}

// agentIngress holds the agent path's trust anchors. It exists only when AGENT_INGRESS_CLIENT_IDS is set.
type agentIngress struct {
	introspectURL string
	issuer        string // Entra issuer of the runtime's app token
	audience      string // fleet-gateway's own client id
	clients       map[string]bool
	actor         actorVerifier
	actorIssuer   string
	actorAudience string // fleet-gateway's own actor JWT audience; never the Vertex proxy's
	fleetControl  *fleetControlRoutes
	client        *http.Client
	now           func() time.Time
	exchangeURL   string                   // Texas OBO for the upstream token
	tokens        *ttlmap.Map[personToken] // person tokens by team and run (#3745)
	evictMu       sync.Mutex
	evictions     *ttlmap.Map[uint64] // eviction counter per personTokenKey
	signer        *assertionSigner    // nil: no call goes upstream
}

// agentConfig reads the agent ingress variables. All empty is off; anything partial stops startup.
func agentConfig(cfg *Config) (clients map[string]bool, issuer, audience string, err error) {
	ids := strings.TrimSpace(cfg.AgentClientIDs)
	if ids == "" && cfg.ActorJWTIssuer == "" && cfg.ActorJWTAudience == "" {
		return nil, "", "", nil
	}
	if ids == "" || cfg.ActorJWTIssuer == "" || cfg.ActorJWTAudience == "" {
		return nil, "", "", errors.New("agent ingress needs AGENT_INGRESS_CLIENT_IDS, ACTOR_JWT_ISSUER and ACTOR_JWT_AUDIENCE together")
	}
	for name, u := range map[string]string{"NAIS_TOKEN_INTROSPECTION_ENDPOINT": cfg.TexasIntrospectEndpoint, "NAIS_TOKEN_ENDPOINT": cfg.TexasTokenEndpoint, "FLEET_CONTROL_URL": cfg.FleetControlURL} {
		if err := config.ValidateHTTPURL(u, false); err != nil {
			return nil, "", "", fmt.Errorf("agent ingress: invalid %s: %w", name, err)
		}
	}
	if cfg.FleetControlAudience == "" || cfg.AzureClientID == "" || cfg.AzureIssuer == "" {
		return nil, "", "", errors.New("agent ingress needs FLEET_CONTROL_AUDIENCE, AZURE_APP_CLIENT_ID and AZURE_OPENID_CONFIG_ISSUER")
	}
	// An actor JWT for another audience must never pass here (token confusion with fleet-control or Entra).
	if a := cfg.ActorJWTAudience; a == cfg.FleetControlAudience || a == cfg.AzureClientID || strings.Contains(a, ",") {
		return nil, "", "", errors.New("ACTOR_JWT_AUDIENCE must be fleet-gateway's own actor audience")
	}
	clients = map[string]bool{}
	for id := range strings.SplitSeq(ids, ",") {
		id = strings.TrimSpace(id)
		if id == "" || id == cfg.AzureClientID {
			return nil, "", "", errors.New("AGENT_INGRESS_CLIENT_IDS must list client ids other than fleet-gateway's own")
		}
		clients[id] = true
	}
	return clients, cfg.ActorJWTIssuer, cfg.ActorJWTAudience, nil
}

// agentCall is what the agent path learned about one request; it rides in the request context.
type agentCall struct {
	caller  policy.Caller
	team    string
	leaseID string
	tools   map[string]bool // the grant's tools for this route; the proxy ANDs them with the route's
}

// assertionAudience is the route's upstream URL in one canonical form: scheme and host in lower case, no
// trailing slash, query or fragment. Teams configure exactly this string as the expected aud.
func assertionAudience(route routing.Route) string {
	u := *route.ParsedURL
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	u.RawQuery, u.Fragment, u.RawFragment, u.User = "", "", "", nil
	u.Path, u.RawPath = strings.TrimRight(u.Path, "/"), ""
	return u.String()
}

// upstreamAgent is what the agent handler in the proxy needs: who, which tools, until when, and how to get the
// upstream token and sign Fleet-Agent-Assertion. Nothing in it comes from a request header.
func (a *agentIngress) upstreamAgent(call *agentCall, act actorjwt.Actor, l *agentLease, pt personToken) *proxy.Agent {
	actorID := "actor/fleet-" + act.Team + "/r-" + act.RunUID
	return &proxy.Agent{
		Caller: identity.Caller{Issuer: identity.IssuerSession, Subject: pt.navIdent, Actor: actorID, ActorType: "agent_run", Chain: []string{actorID}, Assurance: "orderer_obo+lease"},
		Owner:  pt.navIdent, Risk: call.caller, Tools: call.tools, Until: l.validUntil,
		Token: func(ctx context.Context, route routing.Route) (string, error) {
			// The proxy read the body since the first check: never OBO with less than the floor left.
			if pt.exp.Sub(a.now()) < personTokenFloor {
				a.forgetPersonToken(act)
				return "", proxy.ErrAgentUnavailable
			}
			return teamtoken.ExchangeOBO(ctx, a.client, a.exchangeURL, route.Target, route.App, pt.token)
		},
		Assert: func(ctx context.Context, route routing.Route, tool, upstreamToken string) (string, error) {
			now := a.now()
			ath := sha256.Sum256([]byte(upstreamToken))
			return a.signer.sign(ctx, assertionClaims{
				Iss: a.signer.iss, Aud: assertionAudience(route), Iat: now.Unix(), Nbf: now.Unix(), Exp: now.Add(assertionLifetime).Unix(),
				Jti: rand.Text(), Session: l.SessionUID, Run: act.RunUID, Profile: l.Profile.Namespace + "/" + l.Profile.Name,
				ProfileUID: l.Profile.UID, Principal: l.Principal, Team: act.Team, Tool: tool,
				Ath: base64.RawURLEncoding.EncodeToString(ath[:]),
			})
		},
	}
}

type agentCallKey struct{}

// agentCallerFromContext is the gateway's riskCaller: an agent only after the agent path verified it, a logged-in
// human otherwise. The person path never carries an agentCall.
func agentCallerFromContext(r *http.Request) policy.Caller {
	if c, ok := r.Context().Value(agentCallKey{}).(*agentCall); ok {
		return c.caller
	}
	return policy.Caller{}
}

// stripAgentHeaders removes every copy of the agent-only headers under any key spelling, canonical or not.
func stripAgentHeaders(h http.Header) {
	for k := range h {
		for _, a := range agentHeaders {
			if strings.EqualFold(k, a) {
				delete(h, k)
			}
		}
	}
}

// agentStatus answers with a metav1.Status, never cached.
func agentStatus(w http.ResponseWriter, code int, reason, message string) {
	w.Header().Set("Cache-Control", "no-store")
	switch code {
	case http.StatusServiceUnavailable:
		w.Header().Set("Retry-After", agentRetryAfter)
	case http.StatusUnauthorized:
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	}
	httpx.MarkShed(w, "agent_"+strings.ToLower(reason))
	httpx.WriteJSON(w, code, map[string]any{
		"kind": "Status", "apiVersion": "v1", "status": "Failure",
		"code": code, "reason": reason, "message": message,
	})
}

var errAgentAuth = errors.New("agent authentication failed")

// agentDispatch serves /agent/v1/mcp/<namespace>/<name>. Every step fails closed; see the README for the codes.
func (g *Gateway) agentDispatch(w http.ResponseWriter, r *http.Request) {
	a := g.agent
	switch r.Method {
	case http.MethodGet, http.MethodPost, http.MethodDelete:
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		agentStatus(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "only GET, POST and DELETE are supported")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*agentLookupTimeout)
	defer cancel()

	if err := a.checkCaller(ctx, r.Header.Values("Authorization")); err != nil {
		if errors.Is(err, errAgentAuth) {
			agentStatus(w, http.StatusUnauthorized, "Unauthorized", "the caller's app token is not valid here")
		} else {
			slog.Error("agent ingress: token introspection failed", "error", err)
			agentStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "token check unavailable")
		}
		return
	}
	// After authentication, so an unknown caller learns nothing about routes.
	table := g.table()
	route, ok := table.RoutesByPath["/mcp/"+r.PathValue("ns")+"/"+r.PathValue("name")]
	switch {
	case !ok && len(table.Routes) == 0:
		agentStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "route table not loaded yet")
		return
	case !ok:
		agentStatus(w, http.StatusNotFound, "NotFound", "no such route")
		return
	case g.cfg.GatewayDisabled || route.Disabled() || g.cfg.DisabledRoutes[route.Route]:
		agentStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "this route is temporarily disabled by the gateway operator")
		return
	}
	// Trusted only from the runtime's verified app; phase 1 knows two values.
	if b := r.Header.Values(headerActorBinding); len(b) != 1 || (b[0] != "none" && b[0] != "cnf-verified") {
		agentStatus(w, http.StatusBadRequest, "BadRequest", "Fleet-Actor-Binding must be sent once, as none or cnf-verified")
		return
	}
	tok := r.Header.Values(headerActorToken)
	if len(tok) != 1 {
		agentStatus(w, http.StatusUnauthorized, "Unauthorized", "the actor token is not valid here")
		return
	}
	claims, err := a.actor.Verify(ctx, tok[0])
	if err != nil {
		if errors.Is(err, actorjwt.ErrInvalidToken) {
			agentStatus(w, http.StatusUnauthorized, "Unauthorized", "the actor token is not valid here")
		} else {
			slog.Error("agent ingress: actor key set unavailable", "error", err)
			agentStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "actor token check unavailable")
		}
		return
	}
	actor, ok := actorjwt.Parse(claims, a.actorIssuer, a.actorAudience, a.now())
	if !ok {
		agentStatus(w, http.StatusUnauthorized, "Unauthorized", "the actor token is not valid here")
		return
	}
	runID, leaseID := r.Header.Values(headerRunID), r.Header.Values(headerLeaseID)
	if len(runID) != 1 || len(leaseID) != 1 || !uuidRe.MatchString(runID[0]) || !uuidRe.MatchString(leaseID[0]) {
		agentStatus(w, http.StatusBadRequest, "BadRequest", "X-Fleet-Run-Id and X-Fleet-Lease-Id must each be sent once, as lowercase UUIDs")
		return
	}
	// Also refuses a job-attempt token, whose RunUID is empty: it names nothing fleet-control still knows.
	if runID[0] != actor.RunUID {
		agentStatus(w, http.StatusUnauthorized, "Unauthorized", "the actor token is not valid here")
		return
	}
	lease, err := a.lookupLease(ctx, actor, leaseID[0])
	switch {
	case errors.Is(err, errNoAgentLease):
		a.forgetPersonToken(actor)
		agentStatus(w, http.StatusForbidden, "Forbidden", "no access")
		return
	case err != nil:
		slog.Error("agent ingress: lease lookup failed", "error", err)
		agentStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "fleet-control unavailable")
		return
	}
	// A lease past its TTL, counted from the send time, starts no new MCP call. Checked before the principal, so it says nothing more.
	if !a.now().Before(lease.validUntil) {
		a.forgetPersonToken(actor)
		agentStatus(w, http.StatusForbidden, "Forbidden", "no access")
		return
	}
	if lease.Principal != "Delegated" {
		agentStatus(w, http.StatusForbidden, "McpNotAllowed", "kjøringer of an Autonomous profile get no MCP access")
		return
	}
	grant, ok := lease.grant(r.PathValue("ns") + "/" + r.PathValue("name"))
	if !ok {
		agentStatus(w, http.StatusForbidden, "Forbidden", "no access")
		return
	}
	call := &agentCall{
		caller: policy.Caller{Agent: true, MaxRisk: grant.risk, Profile: lease.Profile.Namespace + "/" + lease.Profile.Name, Session: lease.SessionUID, Run: actor.RunUID},
		team:   actor.Team, leaseID: lease.LeaseID, tools: grant.tools,
	}
	r = r.WithContext(context.WithValue(r.Context(), agentCallKey{}, call))
	r.Header = r.Header.Clone()
	stripAgentHeaders(r.Header)
	for k := range r.Header {
		if strings.EqualFold(k, "Authorization") {
			delete(r.Header, k)
		}
	}
	if g.agentUpstream == nil {
		// AGENT_ASSERTION_KMS_KEYS is not set: no call goes upstream.
		agentStatus(w, http.StatusForbidden, "McpUnavailable", "MCP is not available for this kjøring yet")
		return
	}
	pt, err := a.personToken(ctx, actor, lease)
	switch {
	case errors.Is(err, errNoAgentLease):
		a.forgetPersonToken(actor)
		agentStatus(w, http.StatusForbidden, "Forbidden", "no access")
		return
	case errors.Is(err, errNoPersonToken):
		agentStatus(w, http.StatusForbidden, "McpUnavailable", "MCP is not available for this kjøring")
		return
	case err != nil:
		slog.Error("agent ingress: person token unavailable", "error", err)
		agentStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "fleet-control unavailable")
		return
	}
	r = r.WithContext(proxy.WithAgent(r.Context(), a.upstreamAgent(call, actor, lease, pt)))
	// The lease may have run out while the call was checked; the last check is right before the handoff.
	if !a.now().Before(lease.validUntil) {
		agentStatus(w, http.StatusForbidden, "Forbidden", "no access")
		return
	}
	g.agentUpstream(w, r, route)
}

// checkCaller introspects the runtime's app token at Texas and checks iss, aud, idtyp, azp and exp itself.
// errAgentAuth for a bad token, another error for an outage.
func (a *agentIngress) checkCaller(ctx context.Context, header []string) error {
	if len(header) != 1 {
		return errAgentAuth
	}
	tok, ok := strings.CutPrefix(header[0], "Bearer ")
	if !ok || tok == "" || len(tok) > 16<<10 || strings.ContainsAny(tok, " \t\r\n") {
		return errAgentAuth
	}
	body, _ := json.Marshal(map[string]string{"identity_provider": "entra_id", "token": tok})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.introspectURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req) //nolint:gosec // endpoint validated at startup
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("introspection status %d", resp.StatusCode)
	}
	var c struct {
		Active bool            `json:"active"`
		Iss    string          `json:"iss"`
		Aud    json.RawMessage `json:"aud"`
		Azp    string          `json:"azp"`
		Idtyp  string          `json:"idtyp"`
		Exp    int64           `json:"exp"`
		Nbf    int64           `json:"nbf"`
	}
	if err := decodeWhole(resp.Body, &c); err != nil {
		return fmt.Errorf("decode introspection: %w", err)
	}
	var aud string
	now := a.now().Unix()
	if !c.Active || c.Iss != a.issuer || json.Unmarshal(c.Aud, &aud) != nil || aud != a.audience || c.Idtyp != "app" ||
		!a.clients[c.Azp] || c.Exp <= now || c.Nbf > now+60 {
		return errAgentAuth
	}
	return nil
}

// agentLease is fleet-control's lease lookup answer, as far as the agent path reads it.
type agentLease struct {
	RunUID     string `json:"run_uid"`
	SessionUID string `json:"session_uid"`
	Team       string `json:"team"`
	LeaseID    string `json:"lease_id"`
	TTL        *int   `json:"lease_ttl_seconds"`
	validUntil time.Time
	Principal  string `json:"principal"`
	Profile    struct {
		Namespace  string `json:"namespace"`
		Name       string `json:"name"`
		Generation int    `json:"generation"`
		UID        string `json:"uid"`
	} `json:"profile"`
	Grants        []leaseGrant `json:"grants"`
	PolicyVersion int          `json:"policyVersion"`
}

type leaseGrant struct {
	Route    string   `json:"route"`
	Tools    []string `json:"tools"`
	MaxRisk  string   `json:"max_risk"`
	Approval string   `json:"approval"`
}

// leasePolicyVersion is the grant format this gateway reads (okter-design 14.7).
const leasePolicyVersion = 1

type agentGrant struct {
	risk  policy.Risk
	tools map[string]bool
}

// grant is the lease's grant for route, if any. max_risk must be a known level (phase 1: read only).
func (l *agentLease) grant(route string) (agentGrant, bool) {
	for _, g := range l.Grants {
		if g.Route != route {
			continue
		}
		tools := make(map[string]bool, len(g.Tools))
		for _, t := range g.Tools {
			tools[t] = true
		}
		return agentGrant{risk: policy.RiskRead, tools: tools}, true
	}
	return agentGrant{}, false
}

var errNoAgentLease = errors.New("no live lease for this run")

// lookupLease asks fleet-control, with fleet-gateway's own app token, for exactly the pair (actor's run, leaseID).
// Only a 404 from the handler (no-store) is a verdict; anything else is an outage.
func (a *agentIngress) lookupLease(ctx context.Context, act actorjwt.Actor, leaseID string) (*agentLease, error) {
	ctx, cancel := context.WithTimeout(ctx, agentLookupTimeout)
	defer cancel()
	// The TTL counts from before the request leaves, so a slow answer cannot stretch the lease.
	sent := a.now()
	tok, err := a.fleetControl.m2mToken(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{"run_uid": {act.RunUID}, "lease_id": {leaseID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.fleetControl.cfg.FleetControlURL+"/internal/v1/runtime/leases?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	// Without it fleet-control leaves out grants that need approval (14.7). This gateway does not run the
	// approval flow yet, so it drops those grants itself below; the header states the format it reads.
	req.Header.Set("Fleet-Capabilities", "approval=v1")
	resp, err := a.client.Do(req) //nolint:gosec // endpoint validated at startup
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	verdict := resp.Header.Get("Cache-Control") == "no-store"
	switch {
	case resp.StatusCode == http.StatusOK && verdict:
	case resp.StatusCode == http.StatusNotFound && verdict:
		return nil, errNoAgentLease
	default:
		return nil, fmt.Errorf("lease lookup: status %d", resp.StatusCode)
	}
	var l agentLease
	if err := decodeWhole(resp.Body, &l); err != nil {
		return nil, fmt.Errorf("lease lookup: %w", err)
	}
	// A grant format this gateway does not know gives no grants: never a guess at what they allow (14.7).
	if l.PolicyVersion != leasePolicyVersion {
		l.Grants = nil
	}
	// A missing or unknown approval is Required. shortcut: Required grants are dropped, so their calls are
	// refused as ungranted, until the gateway asks fleet-control for a decision (consume, okter-design part 5).
	l.Grants = slices.DeleteFunc(l.Grants, func(g leaseGrant) bool {
		return g.Approval != "None"
	})
	// fleet-control matched the pair; this is the second check, with the team, and the answer must be whole.
	routes := map[string]bool{}
	for _, g := range l.Grants {
		// Phase 1 grants are read only; anything else is a malformed answer, never a different grant.
		ns, name, ok := strings.Cut(g.Route, "/")
		if !ok || ns == "" || name == "" || strings.Contains(name, "/") || routes[g.Route] || g.MaxRisk != "read" || len(g.Tools) == 0 {
			return nil, errors.New("lease lookup: malformed grant")
		}
		seen := map[string]bool{}
		for _, t := range g.Tools {
			if t == "" || seen[t] {
				return nil, errors.New("lease lookup: malformed grant")
			}
			seen[t] = true
		}
		routes[g.Route] = true
	}
	if l.RunUID != act.RunUID || l.LeaseID != leaseID || l.Team != act.Team || !uuidRe.MatchString(l.SessionUID) || l.TTL == nil || *l.TTL < 0 || l.Profile.Namespace == "" || l.Profile.Name == "" || l.Profile.Generation <= 0 || l.Profile.UID == "" ||
		(l.Principal != "Delegated" && l.Principal != "Autonomous") {
		return nil, errors.New("lease lookup: malformed answer")
	}
	if *l.TTL == 0 {
		return nil, errNoAgentLease
	}
	l.validUntil = sent.Add(time.Duration(*l.TTL) * time.Second)
	return &l, nil
}

// decodeWhole reads one JSON value of at most agentMaxAnswerBytes with nothing after it.
func decodeWhole(r io.Reader, v any) error {
	b, err := io.ReadAll(io.LimitReader(r, agentMaxAnswerBytes+1))
	if err != nil {
		return err
	}
	if len(b) > agentMaxAnswerBytes {
		return errors.New("answer too large")
	}
	return json.Unmarshal(b, v)
}
