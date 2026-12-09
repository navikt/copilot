package main

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-gateway/internal/httpx"
	"github.com/navikt/copilot/fleet-gateway/internal/policy"
	"github.com/navikt/copilot/fleet-gateway/internal/routing"
	"github.com/navikt/copilot/fleet-gateway/internal/ttlmap"
	"github.com/navikt/copilot/lib/actorjwt"
)

const (
	agentPath       = "/agent/v1/mcp/team-etterlevelse/etterlevelse"
	agentRuntimeID  = "11111111-1111-4111-8111-111111111111"
	agentGatewayID  = "22222222-2222-4222-8222-222222222222"
	agentEntraIss   = "https://login.example/tenant/v2.0"
	agentActorIss   = "https://substrate.example"
	agentMCPAud     = "fleet-gateway-mcp-dev"
	agentVertexAud  = "fleet-gateway-runtime-vertex-dev"
	agentM2M        = "runtime-app-token"
	agentActorToken = "actor-token"
)

type fakeActor struct {
	claims actorjwt.Claims
	err    error
}

func (f fakeActor) Verify(context.Context, string) (actorjwt.Claims, error) { return f.claims, f.err }

// agentEnv is a gateway with the agent ingress, a fake Texas and a fake fleet-control lease lookup.
type agentEnv struct {
	leaseHeader string // X-Fleet-Lease-Id the egress proxy sends; agentLeaseID when empty
	te          *testEnv
	h           http.Handler
	mu          sync.Mutex
	introspect  map[string]any // Texas answer for agentM2M
	texasCode   int
	lease       map[string]any // fleet-control answer
	leaseCode   int
	noStore     bool
	lookups     []url.Values
	caps        []string // Fleet-Capabilities on each lease lookup
	upstream    *http.Request
	person      map[string]any // fleet-control orderer token answer
	personCode  int
	personPlain bool   // answer without Cache-Control: no-store
	onFetch     func() // runs while fleet-control answers a token fetch
	fetches     []url.Values
}

const (
	agentOrdererOid = "55555555-5555-4555-8555-555555555555"
	agentLeaseID    = "33333333-3333-4333-8333-333333333333"
	agentRunUID     = "4444abcd-4444-4444-8444-444444444444"
	agentSessionUID = "22222222-2222-4222-8222-222222222222"
)

// fakePersonToken is an unsigned JWT payload with the claims the gateway reads.
func fakePersonToken(oid, nav string, exp time.Time) string {
	p, _ := json.Marshal(map[string]any{"oid": oid, "NAVident": nav, "exp": exp.Unix()})
	return "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(p) + ".c2ln"
}

func validLease() map[string]any {
	return map[string]any{
		"run_uid": agentRunUID, "session_uid": agentSessionUID, "team": "team-etterlevelse", "lease_id": agentLeaseID,
		"lease_ttl_seconds": 50, "principal": "Delegated",
		"profile":       map[string]any{"namespace": "team-etterlevelse", "name": "reviewer", "generation": 3, "uid": "66666666-6666-4666-8666-666666666666"},
		"grants":        []map[string]any{{"route": "team-etterlevelse/etterlevelse", "tools": []string{"get"}, "max_risk": "read", "approval": "None"}},
		"policyVersion": 1,
	}
}

func newAgentEnv(t *testing.T, sub, aud string) *agentEnv {
	t.Helper()
	return newAgentEnvWith(t, sub, aud, newTestEnv(t))
}

func newAgentEnvWith(t *testing.T, sub, aud string, te *testEnv) *agentEnv {
	t.Helper()
	e := &agentEnv{te: te, texasCode: http.StatusOK, leaseCode: http.StatusOK, noStore: true, lease: validLease(), personCode: http.StatusOK}
	now := e.te.gw.now()
	e.person = map[string]any{"token": fakePersonToken(agentOrdererOid, "Z990001", now.Add(3*time.Hour)), "expires_at": now.Add(3 * time.Hour), "orderer_oid": agentOrdererOid, "run_uid": agentRunUID, "lease_id": agentLeaseID}
	e.introspect = map[string]any{"active": true, "iss": agentEntraIss, "aud": agentGatewayID, "azp": agentRuntimeID, "idtyp": "app", "exp": now.Add(time.Hour).Unix(), "nbf": now.Add(-time.Minute).Unix()}
	texas := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if r.URL.Path == "/token" {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"access_token": "gateway-app-token"})
			return
		}
		var in struct{ Token string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if e.texasCode != http.StatusOK {
			w.WriteHeader(e.texasCode)
			return
		}
		if in.Token != agentM2M {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"active": false})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, e.introspect)
	}))
	t.Cleanup(texas.Close)
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer gateway-app-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/internal/v1/runtime/orderertokens" {
			e.fetches = append(e.fetches, r.URL.Query())
			if e.onFetch != nil {
				e.onFetch()
			}
			if !e.personPlain {
				w.Header().Set("Cache-Control", "no-store")
			}
			if e.personCode != http.StatusOK {
				w.WriteHeader(e.personCode)
				return
			}
			httpx.WriteJSON(w, http.StatusOK, e.person)
			return
		}
		if r.URL.Path != "/internal/v1/runtime/leases" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		e.lookups = append(e.lookups, r.URL.Query())
		e.caps = append(e.caps, r.Header.Get("Fleet-Capabilities"))
		if e.noStore {
			w.Header().Set("Cache-Control", "no-store")
		}
		if e.leaseCode != http.StatusOK {
			w.WriteHeader(e.leaseCode)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, e.lease)
	}))
	t.Cleanup(fc.Close)
	fcCfg := &Config{FleetControlURL: fc.URL, FleetControlAudience: "api://dev-gcp.copilot.fleet-control/.default", TexasTokenEndpoint: texas.URL + "/token"}
	g := e.te.gw
	g.agent = &agentIngress{
		introspectURL: texas.URL + "/introspect", issuer: agentEntraIss, audience: agentGatewayID, clients: map[string]bool{agentRuntimeID: true},
		actor:       fakeActor{claims: actorjwt.Claims{Issuer: agentActorIss, Subject: sub, Audience: []string{aud}, NotBefore: now.Add(-time.Minute), Expires: now.Add(10 * time.Minute)}},
		actorIssuer: agentActorIss, actorAudience: agentMCPAud, fleetControl: &fleetControlRoutes{cfg: fcCfg, client: http.DefaultClient},
		client: http.DefaultClient, now: g.now, tokens: ttlmap.New[personToken](100, g.now), evictions: ttlmap.New[uint64](100, g.now),
	}
	g.agentUpstream = func(w http.ResponseWriter, r *http.Request, _ routing.Route) {
		e.upstream = r
		w.WriteHeader(http.StatusOK)
	}
	g.routeTable.Store(routing.NewTable(g.cfg.Routes))
	e.h = g.routes()
	return e
}

const actorSub = "actor/fleet-team-etterlevelse/r-" + agentRunUID

func (e *agentEnv) do(t *testing.T, mutate func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, agentPath, strings.NewReader(call("get")))
	req.Header.Set("Authorization", "Bearer "+agentM2M)
	req.Header.Set(headerActorToken, agentActorToken)
	req.Header.Set(headerActorBinding, "none")
	req.Header.Set(headerRunID, agentRunUID)
	req.Header.Set(headerLeaseID, cmp.Or(e.leaseHeader, agentLeaseID))
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, code int, reason string) {
	t.Helper()
	var st struct {
		Kind, Reason string
		Code         int
	}
	if rec.Code != code || json.Unmarshal(rec.Body.Bytes(), &st) != nil || st.Kind != "Status" || st.Code != code || (reason != "" && st.Reason != reason) {
		t.Fatalf("got %d %s, want %d Status reason %q", rec.Code, rec.Body, code, reason)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("agent answer may be cached")
	}
	if code == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") == "" {
		t.Error("401 without WWW-Authenticate")
	}
	if code == http.StatusServiceUnavailable && rec.Header().Get("Retry-After") == "" {
		t.Error("503 without Retry-After")
	}
}

func TestAgent_HappyPathReachesUpstreamAsAgent(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	rec := e.do(t, func(r *http.Request) {
		r.Header.Add(headerAgentAssertion, "forged")
		r.Header["fleet-agent-assertion"] = []string{"forged-lower"}
	})
	if rec.Code != http.StatusOK || e.upstream == nil {
		t.Fatalf("got %d %s, want the call handed upstream", rec.Code, rec.Body)
	}
	c := agentCallerFromContext(e.upstream)
	if !c.Agent || c.MaxRisk != policy.RiskRead || c.Session != agentSessionUID || c.Run != agentRunUID || c.Profile != "team-etterlevelse/reviewer" || !c.AgentComplete() {
		t.Errorf("caller = %+v", c)
	}
	call := e.upstream.Context().Value(agentCallKey{}).(*agentCall)
	if !call.tools["get"] || len(call.tools) != 1 || call.leaseID == "" || call.team != "team-etterlevelse" {
		t.Errorf("agent call = %+v", call)
	}
	for k := range e.upstream.Header {
		if strings.EqualFold(k, "Authorization") || strings.HasPrefix(strings.ToLower(k), "fleet-") {
			t.Errorf("header %s goes upstream", k)
		}
	}
}

// Contract point 3: an actor JWT for the Vertex proxy is not valid here.
func TestAgent_VertexAudienceRefused(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentVertexAud)
	wantStatus(t, e.do(t, nil), http.StatusUnauthorized, "Unauthorized")
	if len(e.lookups) != 0 {
		t.Error("lease looked up for a refused token")
	}
}

func TestAgent_M2MRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		key    string
		val    any
		mutate func(*http.Request)
	}{
		"person token":    {key: "idtyp", val: "user"},
		"other app":       {key: "azp", val: "44444444-4444-4444-8444-444444444444"},
		"other audience":  {key: "aud", val: "api://other"},
		"other issuer":    {key: "iss", val: "https://evil.example"},
		"inactive":        {key: "active", val: false},
		"expired":         {key: "exp", val: 1},
		"unknown token":   {mutate: func(r *http.Request) { r.Header.Set("Authorization", "Bearer other") }},
		"two auth values": {mutate: func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+agentM2M) }},
		"no bearer":       {mutate: func(r *http.Request) { r.Header.Del("Authorization") }},
	} {
		t.Run(name, func(t *testing.T) {
			e := newAgentEnv(t, actorSub, agentMCPAud)
			if tc.key != "" {
				e.introspect[tc.key] = tc.val
			}
			wantStatus(t, e.do(t, tc.mutate), http.StatusUnauthorized, "Unauthorized")
			if len(e.lookups) != 0 {
				t.Error("lease looked up for a refused caller")
			}
		})
	}
}

// Route existence and state are only shown to an authenticated caller.
func TestAgent_AuthBeforeRoute(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	rec := e.do(t, func(r *http.Request) {
		r.URL.Path = "/agent/v1/mcp/team-etterlevelse/nope"
		r.Header.Set("Authorization", "Bearer other")
	})
	wantStatus(t, rec, http.StatusUnauthorized, "Unauthorized")
	if rec.Header().Get("WWW-Authenticate") == "" {
		t.Error("401 without WWW-Authenticate")
	}
	wantStatus(t, e.do(t, func(r *http.Request) { r.URL.Path = "/agent/v1/mcp/team-etterlevelse/nope" }), http.StatusNotFound, "NotFound")
}

// A lease answer that arrives after its own TTL is no verdict.
func TestAgent_LateLeaseAnswerRefused(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	e.lease["lease_ttl_seconds"] = 1
	base := e.te.gw.now()
	calls := 0
	e.te.gw.agent.now = func() time.Time { calls++; return base.Add(time.Duration(calls-1) * 2 * time.Second) }
	wantStatus(t, e.do(t, nil), http.StatusForbidden, "Forbidden")
}

func TestAgent_TrailingDataInLease503(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	b, _ := json.Marshal(e.lease)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(append(b, []byte(` {"x":1}`)...))
	}))
	t.Cleanup(srv.Close)
	e.te.gw.agent.fleetControl.cfg.FleetControlURL = srv.URL
	wantStatus(t, e.do(t, nil), http.StatusServiceUnavailable, "ServiceUnavailable")
}

func TestAgent_TexasDown503(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	e.texasCode = http.StatusBadGateway
	wantStatus(t, e.do(t, nil), http.StatusServiceUnavailable, "ServiceUnavailable")
}

func TestAgent_ActorTokenRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		sub    string
		err    error
		mutate func(*http.Request)
		code   int
	}{
		"bad signature":  {sub: actorSub, err: actorjwt.ErrInvalidToken, code: http.StatusUnauthorized},
		"key set outage": {sub: actorSub, err: io.ErrUnexpectedEOF, code: http.StatusServiceUnavailable},
		"worker sub":     {sub: "worker-for-actor/fleet-team-etterlevelse/j-42-1", code: http.StatusUnauthorized},
		"missing":        {sub: actorSub, mutate: func(r *http.Request) { r.Header.Del(headerActorToken) }, code: http.StatusUnauthorized},
		"sent twice":     {sub: actorSub, mutate: func(r *http.Request) { r.Header.Add(headerActorToken, agentActorToken) }, code: http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			e := newAgentEnv(t, tc.sub, agentMCPAud)
			if tc.err != nil {
				e.te.gw.agent.actor = fakeActor{err: tc.err}
			}
			wantStatus(t, e.do(t, tc.mutate), tc.code, "")
		})
	}
}

func TestAgent_BindingHeader400(t *testing.T) {
	for name, mutate := range map[string]func(*http.Request){
		"missing": func(r *http.Request) { r.Header.Del(headerActorBinding) },
		"unknown": func(r *http.Request) { r.Header.Set(headerActorBinding, "trusted") },
		"twice":   func(r *http.Request) { r.Header.Add(headerActorBinding, "none") },
	} {
		t.Run(name, func(t *testing.T) {
			e := newAgentEnv(t, actorSub, agentMCPAud)
			wantStatus(t, e.do(t, mutate), http.StatusBadRequest, "BadRequest")
		})
	}
}

// Team and run come from the verified actor JWT, the lease from X-Fleet-Lease-Id: query strings and other headers are ignored.
func TestAgent_RunFromActorTokenOnly(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	e.do(t, func(r *http.Request) {
		r.URL.RawQuery = "run_uid=" + agentSessionUID + "&lease_id=" + agentSessionUID
		r.Header.Set("Fleet-Run-Id", agentSessionUID)
	})
	if len(e.lookups) != 1 || e.lookups[0].Get("run_uid") != agentRunUID || e.lookups[0].Get("lease_id") != agentLeaseID || len(e.lookups[0]) != 2 {
		t.Fatalf("lookups = %v, want the token's run and the header's lease", e.lookups)
	}
}

// Guard: X-Fleet-Run-Id must name the actor JWT's run, and both pair headers come exactly once as
// lowercase UUIDs. A spoofed or doubled header never reaches the lease lookup.
func TestAgent_RunHeadersSpoofed(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate func(*http.Request)
		code   int
	}{
		"other run":       {func(r *http.Request) { r.Header.Set(headerRunID, agentSessionUID) }, http.StatusUnauthorized},
		"run missing":     {func(r *http.Request) { r.Header.Del(headerRunID) }, http.StatusBadRequest},
		"lease missing":   {func(r *http.Request) { r.Header.Del(headerLeaseID) }, http.StatusBadRequest},
		"run twice":       {func(r *http.Request) { r.Header.Add(headerRunID, agentRunUID) }, http.StatusBadRequest},
		"lease twice":     {func(r *http.Request) { r.Header.Add(headerLeaseID, agentSessionUID) }, http.StatusBadRequest},
		"upper case run":  {func(r *http.Request) { r.Header.Set(headerRunID, strings.ToUpper(agentRunUID)) }, http.StatusBadRequest},
		"lease not uuid":  {func(r *http.Request) { r.Header.Set(headerLeaseID, "1") }, http.StatusBadRequest},
		"lease with junk": {func(r *http.Request) { r.Header.Set(headerLeaseID, agentLeaseID+",x") }, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			e := newAgentEnv(t, actorSub, agentMCPAud)
			wantStatus(t, e.do(t, tc.mutate), tc.code, "")
			if len(e.lookups) != 0 || e.upstream != nil {
				t.Error("a spoofed pair reached fleet-control or upstream")
			}
		})
	}
}

// An actor JWT that names a job attempt, not a kjøring, is refused before any lookup.
func TestAgent_JobActorRefused(t *testing.T) {
	e := newAgentEnv(t, "actor/fleet-team-etterlevelse/j-42-1", agentMCPAud)
	wantStatus(t, e.do(t, nil), http.StatusUnauthorized, "Unauthorized")
	if len(e.lookups) != 0 {
		t.Error("a job actor reached the lease lookup")
	}
}

func TestAgent_LeaseVerdicts(t *testing.T) {
	for name, tc := range map[string]struct {
		code    int
		noStore bool
		change  func(map[string]any)
		want    int
	}{
		"no live lease":           {code: http.StatusNotFound, noStore: true, want: http.StatusForbidden},
		"bare 404":                {code: http.StatusNotFound, want: http.StatusServiceUnavailable},
		"fleet-control 500":       {code: http.StatusInternalServerError, noStore: true, want: http.StatusServiceUnavailable},
		"other run":               {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["run_uid"] = agentSessionUID }, want: http.StatusServiceUnavailable},
		"other lease":             {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["lease_id"] = agentSessionUID }, want: http.StatusServiceUnavailable},
		"no session":              {code: http.StatusOK, noStore: true, change: func(l map[string]any) { delete(l, "session_uid") }, want: http.StatusServiceUnavailable},
		"ttl zero":                {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["lease_ttl_seconds"] = 0 }, want: http.StatusForbidden},
		"ttl negative":            {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["lease_ttl_seconds"] = -1 }, want: http.StatusServiceUnavailable},
		"other team":              {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["team"] = "team-other" }, want: http.StatusServiceUnavailable},
		"unknown principal":       {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["principal"] = "" }, want: http.StatusServiceUnavailable},
		"grant for another route": {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["grants"].([]map[string]any)[0]["route"] = "team-etterlevelse/other" }, want: http.StatusForbidden},
		"route not granted":       {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["grants"] = []any{} }, want: http.StatusForbidden},
		"grant above read":        {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["grants"].([]map[string]any)[0]["max_risk"] = "write" }, want: http.StatusServiceUnavailable},
		"other grant malformed": {code: http.StatusOK, noStore: true, change: func(l map[string]any) {
			l["grants"] = append(l["grants"].([]map[string]any), map[string]any{"route": "x/y", "max_risk": "admin", "approval": "None"})
		}, want: http.StatusServiceUnavailable},
		// 14.7: an unknown grant format gives no grants; a missing or unknown approval reads as Required, and
		// Required grants are dropped until the gateway runs the approval flow.
		"unknown policyVersion": {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["policyVersion"] = 2 }, want: http.StatusForbidden},
		"no policyVersion":      {code: http.StatusOK, noStore: true, change: func(l map[string]any) { delete(l, "policyVersion") }, want: http.StatusForbidden},
		"approval Required":     {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["grants"].([]map[string]any)[0]["approval"] = "Required" }, want: http.StatusForbidden},
		"approval missing":      {code: http.StatusOK, noStore: true, change: func(l map[string]any) { delete(l["grants"].([]map[string]any)[0], "approval") }, want: http.StatusForbidden},
		"approval unknown":      {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["grants"].([]map[string]any)[0]["approval"] = "none" }, want: http.StatusForbidden},
		"grant without tools":   {code: http.StatusOK, noStore: true, change: func(l map[string]any) { l["grants"].([]map[string]any)[0]["tools"] = []string{} }, want: http.StatusServiceUnavailable},
		"duplicate grant":       {code: http.StatusOK, noStore: true, change: func(l map[string]any) { g := l["grants"].([]map[string]any); l["grants"] = append(g, g[0]) }, want: http.StatusServiceUnavailable},
		"profile without name": {code: http.StatusOK, noStore: true, change: func(l map[string]any) {
			l["profile"] = map[string]any{"namespace": "team-etterlevelse", "generation": 3}
		}, want: http.StatusServiceUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			e := newAgentEnv(t, actorSub, agentMCPAud)
			e.leaseCode, e.noStore = tc.code, tc.noStore
			if tc.change != nil {
				tc.change(e.lease)
			}
			rec := e.do(t, nil)
			wantStatus(t, rec, tc.want, map[int]string{http.StatusForbidden: "Forbidden", http.StatusServiceUnavailable: "ServiceUnavailable"}[tc.want])
			if e.upstream != nil {
				t.Error("call handed upstream")
			}
		})
	}
}

func TestAgent_AutonomousMcpNotAllowed(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	e.lease["principal"] = "Autonomous"
	wantStatus(t, e.do(t, nil), http.StatusForbidden, "McpNotAllowed")
}

// Until #3745 there is no person token, so a verified agent call is refused, never sent on.
func TestAgent_NoUpstreamYetMcpUnavailable(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	e.te.gw.agentUpstream = nil
	wantStatus(t, e.do(t, nil), http.StatusForbidden, "McpUnavailable")
}

func TestAgent_DisabledRoute503(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	e.te.gw.cfg.GatewayDisabled = true
	wantStatus(t, e.do(t, nil), http.StatusServiceUnavailable, "ServiceUnavailable")
	if len(e.lookups) != 0 {
		t.Error("lease looked up on a disabled route")
	}
}

func TestAgent_RouteOffWithoutConfig(t *testing.T) {
	te := newTestEnv(t)
	rec := httptest.NewRecorder()
	te.gw.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, agentPath, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("agent route without config = %d, want 404", rec.Code)
	}
}

// The person path never reads agent headers and drops every copy, in any case.
func TestPersonPath_StripsAgentHeaders(t *testing.T) {
	var seen http.Header
	_, _, code, _ := auditRequest(t, http.MethodPost, call("get"), http.Header{
		"Fleet-Actor-Token":     {"a", "b"},
		"fleet-agent-assertion": {"forged"},
		"Fleet-Actor-Binding":   {"cnf-verified"},
		"X-Fleet-Run-Id":        {agentRunUID},
		"x-fleet-lease-id":      {agentLeaseID},
	}, func(gw *Gateway) {
		gw.cfg.Routes[0].AllowedTools = map[string]bool{"get": true}
		gw.riskCaller = func(r *http.Request) policy.Caller {
			seen = r.Header.Clone()
			return agentCallerFromContext(r)
		}
	}, nil)
	if code != http.StatusOK || seen == nil {
		t.Fatalf("code %d, riskCaller ran: %v", code, seen != nil)
	}
	for k := range seen {
		if l := strings.ToLower(k); strings.HasPrefix(l, "fleet-") || strings.HasPrefix(l, "x-fleet-") {
			t.Errorf("person path kept %s", k)
		}
	}
}

func TestPersonPath_RetryAfterFromUpstream(t *testing.T) {
	te := newTestEnvWithUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"slow down"}}`))
	}))
	te.gw.routeTable.Store(routing.NewTable(te.gw.cfg.Routes))
	h := te.gw.routes()
	req := httptest.NewRequest(http.MethodPost, "/mcp/team-etterlevelse/etterlevelse", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer "+te.obtainAccessTokenForResource(te.resource))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "30" {
		t.Fatalf("got %d Retry-After %q, want 429 and 30", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestAgentConfig(t *testing.T) {
	base := func() *Config {
		return &Config{ //nolint:gosec // test endpoints and ids, no credentials
			AgentClientIDs: agentRuntimeID, ActorJWTIssuer: agentActorIss, ActorJWTAudience: agentMCPAud,
			TexasIntrospectEndpoint: "http://texas/introspect", TexasTokenEndpoint: "http://texas/token", FleetControlURL: "http://fleet-control",
			FleetControlAudience: "api://fc", AzureClientID: agentGatewayID, AzureIssuer: agentEntraIss}
	}
	if c, _, _, err := agentConfig(base()); err != nil || !c[agentRuntimeID] {
		t.Fatalf("valid config: %v", err)
	}
	if c, _, _, err := agentConfig(&Config{}); err != nil || c != nil {
		t.Fatalf("empty config must be off: %v", err)
	}
	for name, change := range map[string]func(*Config){
		"partial":              func(c *Config) { c.ActorJWTAudience = "" },
		"no introspection":     func(c *Config) { c.TexasIntrospectEndpoint = "" },
		"no issuer":            func(c *Config) { c.AzureIssuer = "" },
		"aud is fleet-control": func(c *Config) { c.ActorJWTAudience = c.FleetControlAudience },
		"aud is own client":    func(c *Config) { c.ActorJWTAudience = agentGatewayID },
		"own client allowed":   func(c *Config) { c.AgentClientIDs = agentRuntimeID + "," + agentGatewayID },
		"empty client":         func(c *Config) { c.AgentClientIDs = agentRuntimeID + ",," },
	} {
		t.Run(name, func(t *testing.T) {
			c := base()
			change(c)
			if _, _, _, err := agentConfig(c); err == nil {
				t.Error("config accepted")
			}
		})
	}
}

// Texas and fleet-control answers are read whole: trailing data or an answer over the cap is an outage.
func TestAgent_AnswersReadWhole(t *testing.T) {
	big := strings.Repeat(" ", agentMaxAnswerBytes)
	for name, tc := range map[string]struct {
		texas bool
		tail  string
	}{
		"texas trailing": {true, ` {"x":1}`}, "texas oversized": {true, big},
		"lease trailing": {false, ` {"x":1}`}, "lease oversized": {false, big},
	} {
		t.Run(name, func(t *testing.T) {
			e := newAgentEnv(t, actorSub, agentMCPAud)
			body := e.lease
			if tc.texas {
				body = e.introspect
			}
			b, _ := json.Marshal(body)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/token" {
					httpx.WriteJSON(w, http.StatusOK, map[string]any{"access_token": "gateway-app-token"})
					return
				}
				w.Header().Set("Cache-Control", "no-store")
				_, _ = w.Write(append(b, tc.tail...))
			}))
			t.Cleanup(srv.Close)
			if tc.texas {
				e.te.gw.agent.introspectURL = srv.URL + "/introspect"
			} else {
				e.te.gw.agent.fleetControl.cfg.FleetControlURL = srv.URL
			}
			wantStatus(t, e.do(t, nil), http.StatusServiceUnavailable, "ServiceUnavailable")
		})
	}
}

func TestAgent_MethodNotAllowed(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	req := httptest.NewRequest(http.MethodPut, agentPath, nil)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	wantStatus(t, rec, http.StatusMethodNotAllowed, "MethodNotAllowed")
	if rec.Header().Get("Allow") == "" || len(e.lookups) != 0 {
		t.Error("405 without Allow, or a lookup ran")
	}
}

func TestAgent_PerRouteDisabled503(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	e.te.gw.cfg.DisabledRoutes = map[string]bool{e.te.gw.cfg.Routes[0].Route: true}
	wantStatus(t, e.do(t, nil), http.StatusServiceUnavailable, "ServiceUnavailable")
	if len(e.lookups) != 0 {
		t.Error("lease looked up on a disabled route")
	}
}

// No cache: a lease revoked after one call refuses the next.
func TestAgent_RevokedBetweenCalls(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	if rec := e.do(t, nil); rec.Code != http.StatusOK {
		t.Fatalf("first call = %d", rec.Code)
	}
	e.upstream = nil
	e.leaseCode = http.StatusNotFound
	wantStatus(t, e.do(t, nil), http.StatusForbidden, "Forbidden")
	if e.upstream != nil {
		t.Error("revoked call handed upstream")
	}
}

// A lease that runs out between the lookup and the handoff is refused at the handoff.
func TestAgent_LeaseEndsBeforeHandoff(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	base := e.te.gw.now()
	after := 0
	// The first clock read after the lookup (the command check) is on time; every later one is past the TTL.
	e.te.gw.agent.now = func() time.Time {
		e.mu.Lock()
		served := len(e.lookups) > 0
		e.mu.Unlock()
		if !served {
			return base
		}
		after++
		if after == 1 {
			return base
		}
		return base.Add(time.Hour)
	}
	wantStatus(t, e.do(t, nil), http.StatusForbidden, "Forbidden")
	if e.upstream != nil {
		t.Error("expired lease handed upstream")
	}
	if _, ok := e.te.gw.agent.tokens.Get(personTokenKey(actorjwt.Actor{Team: "team-etterlevelse", RunUID: agentRunUID})); ok {
		t.Error("token of an ended lease still cached")
	}
}

// 14.7: the lookup states the grant format it reads, so fleet-control may send approval: Required grants.
func TestAgent_LeaseLookupSendsCapabilities(t *testing.T) {
	e := newAgentEnv(t, actorSub, agentMCPAud)
	e.do(t, nil)
	if len(e.caps) == 0 || e.caps[0] != "approval=v1" {
		t.Fatalf("Fleet-Capabilities = %q, want approval=v1", e.caps)
	}
}
