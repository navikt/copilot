package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-gateway/internal/httpx"
	"github.com/navikt/copilot/fleet-gateway/internal/routing"
	"github.com/navikt/copilot/lib/actorjwt"
)

const oboToken = "team-obo-token-for-agent" //nolint:gosec // test value

// memKey is the test assertionKey: an in-memory P-256 key. err fails every signature; before runs first.
type memKey struct {
	priv   *ecdsa.PrivateKey
	err    error
	before func()
}

func newMemKey(t *testing.T) *memKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &memKey{priv: k}
}

func (m *memKey) Sign(_ context.Context, digest []byte) ([]byte, error) {
	if m.before != nil {
		m.before()
	}
	if m.err != nil {
		return nil, m.err
	}
	r, s, err := ecdsa.Sign(rand.Reader, m.priv, digest)
	if err != nil {
		return nil, err
	}
	return append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...), nil
}

// upstreamEnv is an agentEnv whose verified calls go through the real proxy to a recording MCP server.
type upstreamEnv struct {
	*agentEnv
	key       *memKey
	upMu      sync.Mutex
	upHeaders []http.Header
	exchanges []map[string]string
	oboStatus int
}

func newUpstreamEnv(t *testing.T) *upstreamEnv {
	t.Helper()
	u := &upstreamEnv{oboStatus: http.StatusOK}
	te := newTestEnvWithUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.upMu.Lock()
		u.upHeaders = append(u.upHeaders, r.Header.Clone())
		u.upMu.Unlock()
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}})
	}))
	u.agentEnv = newAgentEnvWith(t, actorSub, agentMCPAud, te)
	exchange := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		u.upMu.Lock()
		u.exchanges = append(u.exchanges, in)
		code := u.oboStatus
		u.upMu.Unlock()
		if code != http.StatusOK {
			w.WriteHeader(code)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"access_token": oboToken})
	}))
	t.Cleanup(exchange.Close)
	g := u.te.gw
	g.agent.exchangeURL = exchange.URL
	// The tool is read-only, as phase 1 grants require.
	g.cfg.Routes[0].ToolRisk = map[string]string{"get": "read", "delete": "read"}
	g.routeTable.Store(routing.NewTable(g.cfg.Routes))
	u.key = newMemKey(t)
	signer, err := newAssertionSigner(u.key, []*ecdsa.PublicKey{&u.key.priv.PublicKey}, g.cfg.BaseURL)
	if err != nil {
		t.Fatal(err)
	}
	g.enableAgentUpstream(signer)
	u.h = g.routes()
	return u
}

func (u *upstreamEnv) calls() []http.Header {
	u.upMu.Lock()
	defer u.upMu.Unlock()
	return append([]http.Header(nil), u.upHeaders...)
}

func (u *upstreamEnv) setNow(t time.Time) {
	u.te.mu.Lock()
	u.te.now = t
	u.te.mu.Unlock()
}

func (u *upstreamEnv) jwks(t *testing.T) []byte {
	t.Helper()
	rec := httptest.NewRecorder()
	u.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("jwks = %d", rec.Code)
	}
	return rec.Body.Bytes()
}

// verifyAssertion is what a team's MCP server does (mcp-pilot-design part 12, "slik verifiserer dere headeren").
func verifyAssertion(tok string, jwks []byte, iss, aud string, now time.Time) (map[string]any, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil, errors.New("not a JWS")
	}
	hb, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	pb, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	sig, err3 := base64.RawURLEncoding.DecodeString(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, errors.New("bad encoding")
	}
	var h map[string]any
	if json.Unmarshal(hb, &h) != nil || h["alg"] != "ES256" || h["typ"] != assertionTyp {
		return nil, errors.New("bad header")
	}
	for _, k := range []string{"crit", "jku", "x5u", "jwk"} {
		if _, ok := h[k]; ok {
			return nil, errors.New("forbidden header " + k)
		}
	}
	var set struct {
		Keys []struct{ Kty, Crv, X, Y, Kid, Alg, Use string }
	}
	if json.Unmarshal(jwks, &set) != nil {
		return nil, errors.New("bad jwks")
	}
	var pub *ecdsa.PublicKey
	for _, k := range set.Keys {
		if k.Kid == h["kid"] && k.Kty == "EC" && k.Crv == "P-256" && k.Use == "sig" && k.Alg == "ES256" {
			x, _ := base64.RawURLEncoding.DecodeString(k.X)
			y, _ := base64.RawURLEncoding.DecodeString(k.Y)
			pub, _ = ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
		}
	}
	if pub == nil {
		return nil, errors.New("unknown kid")
	}
	d := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(pub, d[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return nil, errors.New("bad signature")
	}
	var c map[string]any
	if json.Unmarshal(pb, &c) != nil {
		return nil, errors.New("bad claims")
	}
	exp, _ := c["exp"].(float64)
	nbf, _ := c["nbf"].(float64)
	iat, _ := c["iat"].(float64)
	switch {
	case c["iss"] != iss || c["aud"] != aud:
		return nil, errors.New("wrong iss or aud")
	case float64(now.Add(-30*time.Second).Unix()) >= exp || float64(now.Add(30*time.Second).Unix()) < nbf || exp-iat > 60:
		return nil, errors.New("expired or not yet valid")
	case c["principal"] != "Delegated":
		return nil, errors.New("not Delegated")
	}
	return c, nil
}

func TestAgentUpstream_HappyPath(t *testing.T) {
	u := newUpstreamEnv(t)
	rec := u.do(t, func(r *http.Request) {
		// Headers and query a client might use to pick another job are never read.
		r.Header.Set("Fleet-Job-Id", "99")
		r.URL.RawQuery = "job_id=99&attempt=2"
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if len(u.fetches) != 1 || u.fetches[0].Get("run_uid") != agentRunUID || u.fetches[0].Get("lease_id") != agentLeaseID {
		t.Fatalf("fetches = %v", u.fetches)
	}
	ups := u.calls()
	if len(ups) != 1 || ups[0].Get("Authorization") != "Bearer "+oboToken {
		t.Fatalf("upstream calls = %v", ups)
	}
	if ex := u.exchanges[0]; ex["user_token"] != u.person["token"] || ex["target"] != "dev-gcp:team-etterlevelse:nav-etterlevelse-mcp" {
		t.Errorf("OBO exchange = %v, want the person's token to the route's target", ex)
	}
	for k := range ups[0] {
		if l := strings.ToLower(k); k != headerAgentAssertion && (strings.HasPrefix(l, "fleet-") || strings.HasPrefix(l, "x-fleet-")) {
			t.Errorf("header %s goes upstream", k)
		}
	}
	c, err := verifyAssertion(ups[0].Get(headerAgentAssertion), u.jwks(t), u.te.gw.cfg.BaseURL, u.te.upstreamServer.URL, u.te.gw.now())
	if err != nil {
		t.Fatalf("assertion: %v", err)
	}
	want := map[string]any{"session": agentSessionUID, "run": agentRunUID, "profile": "team-etterlevelse/reviewer", "profile_uid": "66666666-6666-4666-8666-666666666666", "principal": "Delegated", "team": "team-etterlevelse", "tool": "get"}
	for k, v := range want {
		if c[k] != v {
			t.Errorf("claim %s = %v, want %v", k, c[k], v)
		}
	}
	if c["jti"] == "" || c["exp"].(float64)-c["iat"].(float64) != 60 {
		t.Errorf("jti/exp: %v", c)
	}
}

// ath is the hash of exactly the OBO token sent; tool is exactly the tool called.
func TestAssertion_AthAndToolBound(t *testing.T) {
	u := newUpstreamEnv(t)
	if rec := u.do(t, nil); rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	c, err := verifyAssertion(u.calls()[0].Get(headerAgentAssertion), u.jwks(t), u.te.gw.cfg.BaseURL, u.te.upstreamServer.URL, u.te.gw.now())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(oboToken))
	if c["ath"] != base64.RawURLEncoding.EncodeToString(sum[:]) || c["tool"] != "get" {
		t.Errorf("ath %v tool %v", c["ath"], c["tool"])
	}
	// tools/list names no tool.
	rec := u.do(t, func(r *http.Request) {
		r.Body = httptestBody(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/list got %d %s", rec.Code, rec.Body)
	}
	c, err = verifyAssertion(u.calls()[1].Get(headerAgentAssertion), u.jwks(t), u.te.gw.cfg.BaseURL, u.te.upstreamServer.URL, u.te.gw.now())
	if err != nil || c["tool"] != nil {
		t.Errorf("tools/list assertion %v %v", c, err)
	}
}

func httptestBody(s string) *readCloser { return &readCloser{strings.NewReader(s)} }

type readCloser struct{ *strings.Reader }

func (readCloser) Close() error { return nil }

func TestAssertion_VerifyRejects(t *testing.T) {
	u := newUpstreamEnv(t)
	if rec := u.do(t, nil); rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	tok := u.calls()[0].Get(headerAgentAssertion)
	jwks, iss, aud, now := u.jwks(t), u.te.gw.cfg.BaseURL, u.te.upstreamServer.URL, u.te.gw.now()
	if _, err := verifyAssertion(tok, jwks, iss, aud, now); err != nil {
		t.Fatalf("valid assertion refused: %v", err)
	}
	parts := strings.Split(tok, ".")
	reheader := func(h string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(h)) + "." + parts[1] + "." + parts[2]
	}
	signed := func(claims map[string]any) string {
		var c map[string]any
		b, _ := base64.RawURLEncoding.DecodeString(parts[1])
		_ = json.Unmarshal(b, &c)
		for k, v := range claims {
			c[k] = v
		}
		var ac assertionClaims
		cb, _ := json.Marshal(c)
		_ = json.Unmarshal(cb, &ac)
		out, err := u.te.gw.agent.signer.sign(t.Context(), ac)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	other := newMemKey(t)
	otherSigner, _ := newAssertionSigner(other, []*ecdsa.PublicKey{&other.priv.PublicKey}, iss)
	var ac assertionClaims
	b, _ := base64.RawURLEncoding.DecodeString(parts[1])
	_ = json.Unmarshal(b, &ac)
	unknownKid, _ := otherSigner.sign(t.Context(), ac)
	for name, bad := range map[string]string{
		"wrong aud":   signed(map[string]any{"aud": "https://other.example"}),
		"wrong iss":   signed(map[string]any{"iss": "https://evil.example"}),
		"expired":     signed(map[string]any{"exp": now.Add(-time.Minute).Unix(), "iat": now.Add(-2 * time.Minute).Unix()}),
		"Autonomous":  signed(map[string]any{"principal": "Autonomous"}),
		"wrong typ":   reheader(`{"alg":"ES256","kid":"x","typ":"JWT"}`),
		"alg none":    reheader(`{"alg":"none","typ":"fleet-agent+jwt"}`),
		"HS256":       reheader(`{"alg":"HS256","typ":"fleet-agent+jwt"}`),
		"jku":         reheader(`{"alg":"ES256","typ":"fleet-agent+jwt","jku":"https://evil.example"}`),
		"unknown kid": unknownKid,
		"tampered":    parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"job":"43"}`)) + "." + parts[2],
	} {
		if _, err := verifyAssertion(bad, jwks, iss, aud, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestJWKS_RotationAndWithdrawal(t *testing.T) {
	a, b := newMemKey(t), newMemKey(t)
	pa, pb := &a.priv.PublicKey, &b.priv.PublicKey
	both, err := newAssertionSigner(a, []*ecdsa.PublicKey{pa, pb}, "https://gw")
	if err != nil {
		t.Fatal(err)
	}
	var set struct{ Keys []struct{ Kid, X, Y string } }
	_ = json.Unmarshal(both.jwks, &set)
	if len(set.Keys) != 2 || set.Keys[0].Kid != both.kid || len(set.Keys[0].X) != 43 || len(set.Keys[0].Y) != 43 {
		t.Fatalf("jwks = %s", both.jwks)
	}
	c := assertionClaims{Iss: "https://gw", Aud: "https://mcp", Iat: time.Now().Unix(), Nbf: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix(), Principal: "Delegated"}
	tokA, _ := both.sign(t.Context(), c)
	rotated, _ := newAssertionSigner(b, []*ecdsa.PublicKey{pb, pa}, "https://gw")
	tokB, _ := rotated.sign(t.Context(), c)
	for name, tok := range map[string]string{"old key during rotation": tokA, "new key": tokB} {
		if _, err := verifyAssertion(tok, rotated.jwks, "https://gw", "https://mcp", time.Now()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	withdrawn, _ := newAssertionSigner(b, []*ecdsa.PublicKey{pb}, "https://gw")
	if _, err := verifyAssertion(tokA, withdrawn.jwks, "https://gw", "https://mcp", time.Now()); err == nil {
		t.Error("withdrawn key still verifies")
	}
	// The signing key must be the first published one: a KMS answer from another key never leaves.
	mismatched, _ := newAssertionSigner(a, []*ecdsa.PublicKey{pb}, "https://gw")
	if _, err := mismatched.sign(t.Context(), c); err == nil {
		t.Error("signature from an unpublished key was handed out")
	}
	if _, err := newAssertionSigner(a, []*ecdsa.PublicKey{pa, pa}, "https://gw"); err == nil {
		t.Error("duplicate key accepted")
	}
}

// The cache answers only for the lease it was fetched under.
func TestAgentUpstream_CacheBoundToLease(t *testing.T) {
	u := newUpstreamEnv(t)
	for range 2 {
		if rec := u.do(t, nil); rec.Code != http.StatusOK {
			t.Fatalf("got %d %s", rec.Code, rec.Body)
		}
	}
	if len(u.fetches) != 1 {
		t.Fatalf("fetches = %d, want 1 (cached)", len(u.fetches))
	}
	const newLease = "77777777-7777-4777-8777-777777777777"
	u.mu.Lock()
	u.lease["lease_id"] = newLease
	u.person["lease_id"] = newLease
	u.leaseHeader = newLease
	u.mu.Unlock()
	if rec := u.do(t, nil); rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if len(u.fetches) != 2 {
		t.Fatalf("fetches = %d, want a new fetch for the new lease", len(u.fetches))
	}
}

// fleet-control answers the token fetch for another pair: the token is not this run's or lease's.
func TestAgentUpstream_LeaseReplacedDuringFetch(t *testing.T) {
	for name, field := range map[string]string{"other lease": "lease_id", "other run": "run_uid"} {
		t.Run(name, func(t *testing.T) {
			u := newUpstreamEnv(t)
			u.person[field] = "77777777-7777-4777-8777-777777777777"
			wantStatus(t, u.do(t, nil), http.StatusForbidden, "McpUnavailable")
			if len(u.calls()) != 0 {
				t.Error("call went upstream")
			}
		})
	}
}

func TestAgentUpstream_OidMismatch(t *testing.T) {
	u := newUpstreamEnv(t)
	u.person["token"] = fakePersonToken("88888888-8888-4888-8888-888888888888", "Z990001", u.te.gw.now().Add(3*time.Hour))
	wantStatus(t, u.do(t, nil), http.StatusForbidden, "McpUnavailable")
	if len(u.calls()) != 0 {
		t.Error("call went upstream")
	}
}

// profile_uid goes into the assertion, so a lease answer without it is incomplete.
func TestAgentUpstream_LeaseWithoutProfileUID(t *testing.T) {
	u := newUpstreamEnv(t)
	delete(u.lease["profile"].(map[string]any), "uid")
	wantStatus(t, u.do(t, nil), http.StatusServiceUnavailable, "ServiceUnavailable")
	if len(u.calls()) != 0 {
		t.Error("call went upstream")
	}
}

func TestAgentUpstream_IncompleteTokenAnswer(t *testing.T) {
	for name, mutate := range map[string]func(m map[string]any, now time.Time){
		"no NAVident": func(m map[string]any, now time.Time) {
			m["token"] = fakePersonToken(agentOrdererOid, "", now.Add(3*time.Hour))
		},
		"not a JWT":     func(m map[string]any, _ time.Time) { m["token"] = "opaque" },
		"no orderer":    func(m map[string]any, _ time.Time) { m["orderer_oid"] = "" },
		"no expires_at": func(m map[string]any, _ time.Time) { delete(m, "expires_at") },
	} {
		t.Run(name, func(t *testing.T) {
			u := newUpstreamEnv(t)
			mutate(u.person, u.te.gw.now())
			wantStatus(t, u.do(t, nil), http.StatusServiceUnavailable, "ServiceUnavailable")
			if len(u.calls()) != 0 {
				t.Error("call went upstream")
			}
		})
	}
}

// Less than 2 minutes left: never used, fresh or cached.
func TestAgentUpstream_TokenFloor(t *testing.T) {
	u := newUpstreamEnv(t)
	now := u.te.gw.now()
	setExp := func(exp time.Time) {
		u.mu.Lock()
		u.person["token"] = fakePersonToken(agentOrdererOid, "Z990001", exp)
		u.person["expires_at"] = exp
		u.mu.Unlock()
	}
	setExp(now.Add(119 * time.Second))
	wantStatus(t, u.do(t, nil), http.StatusForbidden, "McpUnavailable")
	// expires_at from fleet-control bounds the token's own exp.
	u.person["token"] = fakePersonToken(agentOrdererOid, "Z990001", now.Add(3*time.Hour))
	wantStatus(t, u.do(t, nil), http.StatusForbidden, "McpUnavailable")
	setExp(now.Add(150 * time.Second))
	if rec := u.do(t, nil); rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	// 31 s later the cached token has 119 s left.
	u.setNow(now.Add(31 * time.Second))
	u.lease["lease_ttl_seconds"] = 50
	wantStatus(t, u.do(t, nil), http.StatusForbidden, "McpUnavailable")
	if len(u.calls()) != 1 {
		t.Errorf("upstream calls = %d, want 1", len(u.calls()))
	}
}

func TestAgentUpstream_CacheAtMostAMinute(t *testing.T) {
	u := newUpstreamEnv(t)
	now := u.te.gw.now()
	if rec := u.do(t, nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code)
	}
	u.setNow(now.Add(61 * time.Second))
	if rec := u.do(t, nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code)
	}
	if len(u.fetches) != 2 {
		t.Errorf("fetches = %d, want a refetch after 60 s", len(u.fetches))
	}
}

// A lease that is gone or stopping drops the cached token: a later live lease fetches again.
func TestAgentUpstream_EvictedOnLeaseVerdict(t *testing.T) {
	for name, stop := range map[string]func(e *upstreamEnv){
		"lease 404": func(e *upstreamEnv) { e.leaseCode = http.StatusNotFound },
		"ttl zero":  func(e *upstreamEnv) { e.lease["lease_ttl_seconds"] = 0 },
		"fetch 404": func(e *upstreamEnv) {
			e.lease["lease_id"] = "99999999-9999-4999-8999-999999999999"
			e.leaseHeader = "99999999-9999-4999-8999-999999999999"
			e.personCode = http.StatusNotFound
		},
		"fetch 410": func(e *upstreamEnv) {
			e.lease["lease_id"] = "99999999-9999-4999-8999-999999999999"
			e.leaseHeader = "99999999-9999-4999-8999-999999999999"
			e.personCode = http.StatusGone
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUpstreamEnv(t)
			if rec := u.do(t, nil); rec.Code != http.StatusOK {
				t.Fatal(rec.Code)
			}
			u.mu.Lock()
			stop(u)
			u.mu.Unlock()
			if rec := u.do(t, nil); rec.Code != http.StatusForbidden {
				t.Fatalf("stopped lease got %d", rec.Code)
			}
			if _, ok := u.te.gw.agent.tokens.Get(personTokenKey(actorFor42())); ok {
				t.Error("token still cached after the lease verdict")
			}
		})
	}
}

func actorFor42() actorjwt.Actor {
	return actorjwt.Actor{Team: "team-etterlevelse", RunUID: agentRunUID}
}

// Only fleet-control's own no-store answers are verdicts; anything else is an outage.
func TestAgentUpstream_FetchOutage503(t *testing.T) {
	for name, code := range map[string]int{"500": http.StatusInternalServerError, "403": http.StatusForbidden, "404 without no-store": -http.StatusNotFound} {
		t.Run(name, func(t *testing.T) {
			u := newUpstreamEnv(t)
			u.personCode = code
			if code < 0 {
				u.personCode, u.personPlain = -code, true
			}
			wantStatus(t, u.do(t, nil), http.StatusServiceUnavailable, "ServiceUnavailable")
			if len(u.calls()) != 0 {
				t.Error("call went upstream")
			}
		})
	}
}

func TestAgentUpstream_KMSErrorFailsClosed(t *testing.T) {
	u := newUpstreamEnv(t)
	u.key.err = errors.New("kms: status 503")
	rec := u.do(t, nil)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if len(u.calls()) != 0 {
		t.Error("call went upstream without an assertion")
	}
}

// Texas and KMS take time: a lease that ends meanwhile sends nothing.
func TestAgentUpstream_LeaseEndsDuringSigning(t *testing.T) {
	u := newUpstreamEnv(t)
	now := u.te.gw.now()
	u.key.before = func() { u.setNow(now.Add(time.Minute)) }
	rec := u.do(t, nil)
	if rec.Code != http.StatusForbidden || len(u.calls()) != 0 {
		t.Fatalf("got %d, %d upstream calls", rec.Code, len(u.calls()))
	}
}

// Route allowlist AND grant: a tool must be in both.
func TestAgentUpstream_ToolsAreRouteAndGrant(t *testing.T) {
	u := newUpstreamEnv(t)
	other := func(r *http.Request) { r.Body = httptestBody(call("delete")) }
	if rec := u.do(t, other); rec.Code != http.StatusForbidden {
		t.Errorf("tool outside the grant got %d", rec.Code)
	}
	routes := u.te.gw.cfg.Routes
	routes[0].AllowedTools = map[string]bool{"delete": true}
	u.te.gw.routeTable.Store(routing.NewTable(routes))
	if rec := u.do(t, nil); rec.Code != http.StatusForbidden {
		t.Errorf("granted tool outside the route's allowlist got %d", rec.Code)
	}
	if len(u.calls()) != 0 {
		t.Error("call went upstream")
	}
}

// A batch with a tools/call counts as write, above an agent's max_risk read, so the assertion never needs to
// name more than one tool.
func TestAgentUpstream_BatchRefused(t *testing.T) {
	u := newUpstreamEnv(t)
	rec := u.do(t, func(r *http.Request) { r.Body = httptestBody(`[` + call("get") + `]`) })
	if rec.Code != http.StatusForbidden || len(u.calls()) != 0 {
		t.Fatalf("batch got %d, %d upstream calls", rec.Code, len(u.calls()))
	}
}

// The agent handler takes its caller only from a verified call in the context.
func TestAgentUpstream_HandlerNeedsVerifiedCall(t *testing.T) {
	u := newUpstreamEnv(t)
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(call("get")))
	req.Header.Set("Authorization", "Bearer "+u.te.entraToken)
	rec := httptest.NewRecorder()
	u.te.gw.proxyHandler(u.te.gw.cfg.Routes[0], true).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || len(u.calls()) != 0 {
		t.Fatalf("got %d", rec.Code)
	}
}

// No token, OBO token or assertion in the log on any path.
func TestGateway_RedactsAssertion(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	u := newUpstreamEnv(t)
	var assertions []string
	if rec := u.do(t, nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code)
	}
	assertions = append(assertions, u.calls()[0].Get(headerAgentAssertion))
	u.key.err = errors.New("kms: status 500")
	u.do(t, nil)
	u.key.err = nil
	u.oboStatus = http.StatusInternalServerError
	u.do(t, nil)
	u.lease["lease_id"] = "99999999-9999-4999-8999-999999999999"
	u.leaseHeader = "99999999-9999-4999-8999-999999999999"
	u.personCode = http.StatusInternalServerError
	u.do(t, nil)
	personTok := u.person["token"].(string)
	for _, secret := range append(assertions, personTok, strings.Split(personTok, ".")[1], oboToken) {
		if strings.Contains(buf.String(), secret) {
			t.Errorf("log contains a token: %q", secret[:min(12, len(secret))])
		}
	}
}

// Without AGENT_ASSERTION_KMS_KEYS nothing changes; with it, the agent ingress and the exchange endpoint are required.
func TestAgentAssertionConfig(t *testing.T) {
	const key = "projects/team-proj-1/locations/europe-north1/keyRings/fleet-gateway/cryptoKeys/agent-assertion/cryptoKeyVersions/1"
	base := func() *Config {
		return &Config{AgentAssertionKMSKeys: key, TexasExchangeEndpoint: "https://texas.example/exchange"}
	}
	if err := assertionConfigErr(base()); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	for name, mutate := range map[string]func(*Config){
		"not a key version": func(c *Config) { c.AgentAssertionKMSKeys = "projects/p/locations/l/keyRings/r/cryptoKeys/k" },
		"duplicate":         func(c *Config) { c.AgentAssertionKMSKeys = key + "," + key },
		"query in name":     func(c *Config) { c.AgentAssertionKMSKeys = key + "?alt=x" },
		"dot segment":       func(c *Config) { c.AgentAssertionKMSKeys = strings.Replace(key, "fleet-gateway", "..", 1) },
		"empty entry":       func(c *Config) { c.AgentAssertionKMSKeys = key + "," },
		"no exchange":       func(c *Config) { c.TexasExchangeEndpoint = "" },
	} {
		c := base()
		mutate(c)
		if assertionConfigErr(c) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	te := newTestEnv(t)
	cfg := *te.gw.cfg
	cfg.AgentAssertionKMSKeys = key
	if _, err := newGateway(&cfg, nil); err == nil || !strings.Contains(err.Error(), "agent ingress") {
		t.Errorf("keys without the agent ingress: %v", err)
	}
	rec := httptest.NewRecorder()
	te.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("jwks without keys = %d", rec.Code)
	}
}

// kmsKey turns KMS's DER signature into JOSE r||s and accepts only EC_SIGN_P256_SHA256 keys.
func TestKMSKey(t *testing.T) {
	k := newMemKey(t)
	der, _ := x509.MarshalPKIXPublicKey(&k.priv.PublicKey)
	alg := "EC_SIGN_P256_SHA256"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			httpx.WriteJSON(w, http.StatusOK, map[string]string{"access_token": "md"})
		case strings.HasSuffix(r.URL.Path, "/publicKey"):
			httpx.WriteJSON(w, http.StatusOK, map[string]string{"algorithm": alg, "pem": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))})
		case strings.HasSuffix(r.URL.Path, ":asymmetricSign"):
			var in struct{ Digest struct{ Sha256 []byte } }
			_ = json.NewDecoder(r.Body).Decode(&in)
			rr, ss, _ := ecdsa.Sign(rand.Reader, k.priv, in.Digest.Sha256)
			sig, _ := asn1.Marshal(struct{ R, S *big.Int }{rr, ss})
			httpx.WriteJSON(w, http.StatusOK, map[string][]byte{"signature": sig})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	key := &kmsKey{name: "projects/p/locations/l/keyRings/r/cryptoKeys/k/cryptoKeyVersions/1", base: srv.URL + "/v1/", tokenURL: srv.URL + "/token", client: srv.Client()}
	pub, err := key.publicKey(t.Context())
	if err != nil || !pub.Equal(&k.priv.PublicKey) {
		t.Fatalf("publicKey: %v", err)
	}
	s, err := newAssertionSigner(key, []*ecdsa.PublicKey{pub}, "https://gw")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tok, err := s.sign(t.Context(), assertionClaims{Iss: "https://gw", Aud: "https://mcp", Iat: now.Unix(), Nbf: now.Unix(), Exp: now.Add(time.Minute).Unix(), Principal: "Delegated"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyAssertion(tok, s.jwks, "https://gw", "https://mcp", now); err != nil {
		t.Errorf("KMS-signed assertion: %v", err)
	}
	alg = "RSA_SIGN_PKCS1_2048_SHA256"
	if _, err := key.publicKey(t.Context()); err == nil {
		t.Error("non-ES256 key accepted")
	}
}

// A cancel or kill seen by another call while a fetch is in flight wins: the fetched token is not cached.
func TestAgentUpstream_EvictionDuringFetchWins(t *testing.T) {
	u := newUpstreamEnv(t)
	u.onFetch = func() { u.te.gw.agent.forgetPersonToken(actorFor42()) }
	if rec := u.do(t, nil); rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if _, ok := u.te.gw.agent.tokens.Get(personTokenKey(actorFor42())); ok {
		t.Error("token cached after an eviction during its fetch")
	}
	u.onFetch = nil
	u.do(t, nil)
	if _, ok := u.te.gw.agent.tokens.Get(personTokenKey(actorFor42())); !ok {
		t.Error("a later fetch without eviction is not cached")
	}
}

// clockBody moves the clock when the proxy reads the body, between the first floor check and the OBO.
type clockBody struct {
	*strings.Reader
	tick func()
}

func (b *clockBody) Read(p []byte) (int, error) {
	if b.tick != nil {
		b.tick()
		b.tick = nil
	}
	return b.Reader.Read(p)
}

func (*clockBody) Close() error { return nil }

func TestAgentUpstream_FloorRecheckedBeforeOBO(t *testing.T) {
	u := newUpstreamEnv(t)
	now := u.te.gw.now()
	exp := now.Add(150 * time.Second)
	u.person["token"] = fakePersonToken(agentOrdererOid, "Z990001", exp)
	u.person["expires_at"] = exp
	rec := u.do(t, func(r *http.Request) {
		r.Body = &clockBody{Reader: strings.NewReader(call("get")), tick: func() { u.setNow(now.Add(31 * time.Second)) }}
	})
	wantStatus(t, rec, http.StatusForbidden, "McpUnavailable")
	if len(u.exchanges) != 0 || len(u.calls()) != 0 {
		t.Errorf("OBO %d, upstream %d after the floor passed", len(u.exchanges), len(u.calls()))
	}
	if _, ok := u.te.gw.agent.tokens.Get(personTokenKey(actorFor42())); ok {
		t.Error("token below the floor still cached")
	}
}

// aud is one canonical string per server, whatever slash or case the route URL was written with.
func TestAssertionAudienceCanonical(t *testing.T) {
	for _, raw := range []string{"http://MCP.team-a/mcp/", "http://mcp.team-a/mcp", "HTTP://mcp.team-a/mcp//"} {
		u, _ := url.Parse(raw)
		if got := assertionAudience(routing.Route{ParsedURL: u}); got != "http://mcp.team-a/mcp" {
			t.Errorf("%s -> %s", raw, got)
		}
	}
}
