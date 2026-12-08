package main

import (
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

var updatePRMGolden = flag.Bool("update-prm-golden", false, "rewrite testdata/prm_*.golden")

// TestPRMGolden pins the bare protected-resource metadata MCP clients read in
// dev and prod. The golden files were recorded before PRIMARY_RESOURCE replaced
// the pilot-routes files, so a diff here means clients see a changed resource.
func TestPRMGolden(t *testing.T) {
	for _, env := range []struct{ name, baseURL, primary string }{
		{"dev", "https://fleet-gateway.intern.dev.nav.no", "https://fleet-gateway.intern.dev.nav.no/mcp/copilot/test"},
		{"prod", "https://fleet-gateway.intern.nav.no", "https://fleet-gateway.intern.nav.no/mcp/copilot/onboarding"},
	} {
		t.Run(env.name, func(t *testing.T) {
			setBaseValidEnv(t)
			t.Setenv("BASE_URL", env.baseURL)
			t.Setenv("PILOT_ROUTES_FILE", "pilot-routes."+env.name+".yaml")
			t.Setenv("PRIMARY_RESOURCE", env.primary)
			t.Setenv("ROUTES_SOURCE", "fleet-control")
			t.Setenv("FLEET_CONTROL_URL", "http://fleet-control")
			t.Setenv("FLEET_CONTROL_AUDIENCE", "api://"+env.name+"-gcp.copilot.fleet-control/.default")
			t.Setenv("NAIS_TOKEN_ENDPOINT", "http://127.0.0.1:3000/api/v1/token")
			cfg, err := loadConfigFromEnv()
			if err != nil {
				t.Fatalf("loadConfigFromEnv: %v", err)
			}
			gw, err := newGateway(cfg, nil)
			if err != nil {
				t.Fatalf("newGateway: %v", err)
			}
			t.Cleanup(gw.store.Close)
			rec := httptest.NewRecorder()
			gw.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil))
			body, _ := io.ReadAll(rec.Result().Body)
			got := append([]byte(rec.Result().Status+"\n"+rec.Header().Get("Content-Type")+"\n"), body...)
			golden := "testdata/prm_" + env.name + ".golden"
			if *updatePRMGolden {
				if err := os.WriteFile(golden, got, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Fatalf("PRM changed for %s:\ngot:\n%s\nwant:\n%s", env.name, got, want)
			}
		})
	}
}
