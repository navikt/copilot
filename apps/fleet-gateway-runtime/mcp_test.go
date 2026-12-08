package main

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mcpEnv(f *fakeNais, extra map[string]string) func(string) string {
	m := map[string]string{"FLEET_GATEWAY_URL": "https://fleet-gateway.example", "ACTOR_JWT_MCP_AUDIENCE": "gw-aud", "ACTOR_JWT_AUDIENCE": "aud"}
	for k, v := range extra {
		m[k] = v
	}
	return f.env(m)
}

func TestNewMCPProxyFailsClosed(t *testing.T) {
	f := newFakeNais(t)
	if _, err := newMCPProxy(t.Context(), mcpEnv(f, nil), f.seams()); err != nil {
		t.Fatalf("dev with all settings: %v", err)
	}
	for name, extra := range map[string]map[string]string{
		"prod cluster":          {"NAIS_CLUSTER_NAME": "prod-gcp"},
		"no cluster":            {"NAIS_CLUSTER_NAME": ""},
		"other dev":             {"NAIS_CLUSTER_NAME": "dev-fss"},
		"no mcp audience":       {"ACTOR_JWT_MCP_AUDIENCE": ""},
		"blank mcp audience":    {"ACTOR_JWT_MCP_AUDIENCE": "  "},
		"padded mcp audience":   {"ACTOR_JWT_MCP_AUDIENCE": " gw-aud"},
		"same as vertex":        {"ACTOR_JWT_MCP_AUDIENCE": "aud"},
		"same as padded vertex": {"ACTOR_JWT_MCP_AUDIENCE": "aud2", "ACTOR_JWT_AUDIENCE": " aud2 "},
		"no issuer":             {"ACTOR_JWT_ISSUER": ""},
		"no gateway":            {"FLEET_GATEWAY_URL": ""},
		"http other host":       {"FLEET_GATEWAY_URL": "http://fleet-gateway.example"}, "http gateway with port": {"FLEET_GATEWAY_URL": "http://fleet-gateway:80"},
		"gateway with path":     {"FLEET_GATEWAY_URL": "https://fleet-gateway.example/agent"},
		"gateway with query":    {"FLEET_GATEWAY_URL": "https://fleet-gateway.example?x=1"},
		"gateway with fragment": {"FLEET_GATEWAY_URL": "https://fleet-gateway.example#x"},
		"gateway with userinfo": {"FLEET_GATEWAY_URL": "https://u:p@fleet-gateway.example"},
		"no token url":          {"NAIS_TOKEN_ENDPOINT": "not a url"},
	} {
		if _, err := newMCPProxy(t.Context(), mcpEnv(f, extra), f.seams()); err == nil {
			t.Errorf("%s: proxy built", name)
		}
	}
	f.issDown.Store(true)
	if _, err := newMCPProxy(t.Context(), mcpEnv(f, nil), f.seams()); err == nil {
		t.Error("issuer discovery down: proxy built")
	}
}

func TestMCPSwitch(t *testing.T) {
	for v, wantErr := range map[string]bool{"": false, "on": false, "true": true, "ON": true} {
		if _, _, err := checkSwitches(env(map[string]string{"FLEET_MCP_PROXY": v})); (err != nil) != wantErr {
			t.Errorf("%q: err = %v", v, err)
		}
	}
}

func TestMuxMountsMCPOnlyWhenOn(t *testing.T) {
	hit := false
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = r.PathValue("namespace") == "team" && r.PathValue("name") == "srv"
	})
	newMux(nil, h).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/mcp/team/srv", nil))
	if !hit {
		t.Error("proxy on: not reached")
	}
	rec := httptest.NewRecorder()
	newMux(nil, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp/team/srv", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("proxy off: %d, want 404", rec.Code)
	}
}

// signActor makes an ES256 actor JWT from f's issuer key.
func signActor(t *testing.T, f *fakeNais, aud string) string {
	t.Helper()
	enc := base64.RawURLEncoding
	now := time.Now().Unix()
	h, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": "k1", "typ": "JWT"})
	c, _ := json.Marshal(map[string]any{"iss": f.iss.URL, "sub": "actor/fleet-copilot/r-" + run42, "aud": aud, "nbf": now - 10, "iat": now, "exp": now + 600})
	in := enc.EncodeToString(h) + "." + enc.EncodeToString(c)
	d := sha256.Sum256([]byte(in))
	r, s, err := ecdsa.Sign(rand.Reader, f.key, d[:])
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + enc.EncodeToString(append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...))
}

// End to end through newMux: Texas is asked for fleet-gateway's target (never fleet-control's), and the gateway
// gets that token in Authorization and the actor JWT byte for byte.
func TestMCPTokenTarget(t *testing.T) {
	f := newFakeNais(t)
	got := make(chan http.Header, 1)
	gw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Clone()
		_, _ = io.WriteString(w, "{}")
	}))
	t.Cleanup(gw.Close)
	pool := x509.NewCertPool()
	pool.AddCert(gw.Certificate())
	s := f.seams()
	s.gatewayTLS = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	h, err := newMCPProxy(t.Context(), mcpEnv(f, map[string]string{"FLEET_GATEWAY_URL": gw.URL}), s)
	if err != nil {
		t.Fatal(err)
	}
	tok := signActor(t, f, "gw-aud")
	req := httptest.NewRequest(http.MethodPost, "/mcp/team/srv", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	newMux(nil, h).ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if _, ok := f.targets.Load("api://dev-gcp.copilot.fleet-gateway/.default"); !ok {
		t.Error("texas never asked for fleet-gateway's target")
	}
	var h2 http.Header
	select {
	case h2 = <-got:
	default:
		t.Fatal("gateway was not called")
	}
	if a := h2.Get("Authorization"); a != "Bearer token-for-api://dev-gcp.copilot.fleet-gateway/.default" || h2.Get("Fleet-Actor-Token") != tok {
		t.Errorf("gateway got Authorization %q, actor token equal: %v", a, h2.Get("Fleet-Actor-Token") == tok)
	}
}
