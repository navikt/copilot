package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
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

// The gateway token is asked for fleet-gateway, never fleet-control's audience.
func TestMCPTokenTarget(t *testing.T) {
	if fleetGatewayAPI != "api://dev-gcp.copilot.fleet-gateway/.default" || fleetGatewayAPI == fleetControlAPI {
		t.Errorf("target %q", fleetGatewayAPI)
	}
}
