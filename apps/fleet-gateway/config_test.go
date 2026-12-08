package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setBaseValidEnv(t *testing.T) {
	t.Helper()
	t.Setenv("BASE_URL", "https://fleet-gateway.intern.dev.nav.no")
	t.Setenv("ALLOWED_CLIENT_IDS", "https://my-copilot.ekstern.dev.nav.no/oauth-client.json")
	t.Setenv("ALLOWED_REDIRECT_URIS", "http://127.0.0.1:38249/callback")
	t.Setenv("AZURE_APP_CLIENT_ID", "entra-client-id")
	t.Setenv("AZURE_APP_CLIENT_SECRET", "entra-client-secret")
	t.Setenv("AZURE_OPENID_CONFIG_TOKEN_ENDPOINT", "https://login.microsoftonline.com/nav.no/oauth2/v2.0/token")
	t.Setenv("AZURE_OPENID_CONFIG_ISSUER", "https://login.microsoftonline.com/tenant/v2.0")
	t.Setenv("AZURE_APP_WELL_KNOWN_URL", "https://login.microsoftonline.com/nav.no/v2.0/.well-known/openid-configuration")
	t.Setenv("AZURE_OPENID_CONFIG_AUTHORIZATION_ENDPOINT", "")
	t.Setenv("COOKIE_SIGNING_SECRET", "")
	t.Setenv("NAIS_CLUSTER_NAME", "")
	t.Setenv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://127.0.0.1:3000/api/v1/token/exchange")
	t.Setenv("NAIS_TOKEN_INTROSPECTION_ENDPOINT", "http://127.0.0.1:3000/api/v1/introspect")
	t.Setenv("IDENTITY_SOURCE", "")
	t.Setenv("TEAM_TOKEN_STRATEGY", "")
	t.Setenv("PILOT_ROUTES_FILE", "pilot-routes.dev.yaml")
	t.Setenv("SESSION_STORE", "")
	t.Setenv("RT_STORAGE", "")
	t.Setenv("ROUTES_SOURCE", "")
	t.Setenv("FLEET_CONTROL_URL", "")
	t.Setenv("FLEET_CONTROL_AUDIENCE", "")
	t.Setenv("NAIS_TOKEN_ENDPOINT", "")
}

func TestLoadConfig_FailClosed(t *testing.T) {
	tests := []struct {
		name      string
		override  map[string]string
		wantError string
	}{
		{
			name:      "valid config succeeds",
			override:  map[string]string{},
			wantError: "",
		},
		{
			name:      "missing pilot routes file fails closed",
			override:  map[string]string{"PILOT_ROUTES_FILE": ""},
			wantError: "PILOT_ROUTES_FILE is required",
		},
		{
			name:      "unknown routes source fails closed",
			override:  map[string]string{"ROUTES_SOURCE": "fleetcontrol"},
			wantError: "unsupported ROUTES_SOURCE",
		},
		{
			name:      "fleet-control source without URL fails closed",
			override:  map[string]string{"ROUTES_SOURCE": "fleet-control", "NAIS_TOKEN_ENDPOINT": "http://127.0.0.1:3000/api/v1/token", "FLEET_CONTROL_AUDIENCE": "api://x/.default"}, //nolint:gosec // env names, not credentials
			wantError: "invalid FLEET_CONTROL_URL",
		},
		{
			name:      "fleet-control source without Texas fails closed",
			override:  map[string]string{"ROUTES_SOURCE": "fleet-control", "FLEET_CONTROL_URL": "http://fleet-control", "FLEET_CONTROL_AUDIENCE": "api://x/.default"},
			wantError: "invalid NAIS_TOKEN_ENDPOINT",
		},
		{
			name:      "fleet-control source without audience fails closed",
			override:  map[string]string{"ROUTES_SOURCE": "fleet-control", "FLEET_CONTROL_URL": "http://fleet-control", "NAIS_TOKEN_ENDPOINT": "http://127.0.0.1:3000/api/v1/token"}, //nolint:gosec // env names, not credentials
			wantError: "FLEET_CONTROL_AUDIENCE is required",
		},
		{
			name:      "fleet-control source with full config succeeds",
			override:  map[string]string{"ROUTES_SOURCE": "fleet-control", "FLEET_CONTROL_URL": "http://fleet-control", "NAIS_TOKEN_ENDPOINT": "http://127.0.0.1:3000/api/v1/token", "FLEET_CONTROL_AUDIENCE": "api://x/.default"}, //nolint:gosec // env names, not credentials
			wantError: "",
		},
		{
			name:      "shadow source with fleet-control serving fails closed",
			override:  map[string]string{"ROUTES_SOURCE": "fleet-control", "ROUTES_SHADOW_SOURCE": "fleet-control", "FLEET_CONTROL_URL": "http://fleet-control", "NAIS_TOKEN_ENDPOINT": "http://127.0.0.1:3000/api/v1/token", "FLEET_CONTROL_AUDIENCE": "api://x/.default"}, //nolint:gosec // env names, not credentials
			wantError: "requires ROUTES_SOURCE=git",
		},
		{
			name:      "unknown shadow source fails closed",
			override:  map[string]string{"ROUTES_SHADOW_SOURCE": "git"},
			wantError: "unsupported ROUTES_SHADOW_SOURCE",
		},
		{
			name:      "shadow source without audience fails closed",
			override:  map[string]string{"ROUTES_SHADOW_SOURCE": "fleet-control", "FLEET_CONTROL_URL": "http://fleet-control", "NAIS_TOKEN_ENDPOINT": "http://127.0.0.1:3000/api/v1/token"}, //nolint:gosec // env names, not credentials
			wantError: "FLEET_CONTROL_AUDIENCE is required",
		},
		{
			name:      "empty client allowlist fails closed",
			override:  map[string]string{"ALLOWED_CLIENT_IDS": ""},
			wantError: "ALLOWED_CLIENT_IDS must not be empty",
		},
		{
			name:      "whitespace-only client allowlist fails closed",
			override:  map[string]string{"ALLOWED_CLIENT_IDS": " , , "},
			wantError: "ALLOWED_CLIENT_IDS must not be empty",
		},
		{
			name:      "empty redirect list fails closed",
			override:  map[string]string{"ALLOWED_REDIRECT_URIS": ""},
			wantError: "ALLOWED_REDIRECT_URIS must not be empty",
		},
		{
			name:      "invalid client_id URL fails closed",
			override:  map[string]string{"ALLOWED_CLIENT_IDS": "ftp://example.com/client.json"},
			wantError: "invalid ALLOWED_CLIENT_IDS",
		},
		{
			name:      "redirect_uri with fragment fails closed",
			override:  map[string]string{"ALLOWED_REDIRECT_URIS": "http://127.0.0.1:38249/callback#frag"},
			wantError: "fragment not allowed",
		},
		{
			name:      "missing base URL fails closed",
			override:  map[string]string{"BASE_URL": ""},
			wantError: "invalid BASE_URL",
		},
		{
			name:      "missing azure client id fails closed",
			override:  map[string]string{"AZURE_APP_CLIENT_ID": ""},
			wantError: "AZURE_APP_CLIENT_ID is required",
		},
		{
			name:      "missing azure client secret fails closed",
			override:  map[string]string{"AZURE_APP_CLIENT_SECRET": ""},
			wantError: "AZURE_APP_CLIENT_SECRET is required",
		},
		{
			name:      "missing azure token endpoint fails closed",
			override:  map[string]string{"AZURE_OPENID_CONFIG_TOKEN_ENDPOINT": ""},
			wantError: "invalid AZURE_OPENID_CONFIG_TOKEN_ENDPOINT",
		},
		{
			name:      "missing azure issuer fails closed",
			override:  map[string]string{"AZURE_OPENID_CONFIG_ISSUER": ""},
			wantError: "invalid AZURE_OPENID_CONFIG_ISSUER",
		},
		{
			name: "missing both well-known and authorize endpoint fails closed",
			override: map[string]string{
				"AZURE_APP_WELL_KNOWN_URL":                   "",
				"AZURE_OPENID_CONFIG_AUTHORIZATION_ENDPOINT": "",
			},
			wantError: "AZURE_APP_WELL_KNOWN_URL or AZURE_OPENID_CONFIG_AUTHORIZATION_ENDPOINT is required",
		},
		{
			name:      "short cookie secret fails closed",
			override:  map[string]string{"COOKIE_SIGNING_SECRET": "too-short"},
			wantError: "COOKIE_SIGNING_SECRET",
		},
		{
			name:      "missing texas endpoint fails closed for default obo strategy",
			override:  map[string]string{"NAIS_TOKEN_EXCHANGE_ENDPOINT": ""},
			wantError: "invalid NAIS_TOKEN_EXCHANGE_ENDPOINT",
		},
		{
			name:      "invalid team token strategy fails closed",
			override:  map[string]string{"TEAM_TOKEN_STRATEGY": "magic"},
			wantError: "invalid TEAM_TOKEN_STRATEGY",
		},
		{
			name:      "legacy identity source does not require introspection endpoint",
			override:  map[string]string{"NAIS_TOKEN_INTROSPECTION_ENDPOINT": ""},
			wantError: "",
		},
		{
			name:      "explicit legacy identity source succeeds",
			override:  map[string]string{"IDENTITY_SOURCE": "legacy"},
			wantError: "",
		},
		{
			name:      "introspection identity source succeeds with endpoint",
			override:  map[string]string{"IDENTITY_SOURCE": "introspection"},
			wantError: "",
		},
		{
			name:      "introspection without endpoint fails closed",
			override:  map[string]string{"IDENTITY_SOURCE": "introspection", "NAIS_TOKEN_INTROSPECTION_ENDPOINT": ""},
			wantError: "invalid NAIS_TOKEN_INTROSPECTION_ENDPOINT",
		},
		{
			name:      "unknown identity source fails startup",
			override:  map[string]string{"IDENTITY_SOURCE": "Introspection"},
			wantError: "invalid IDENTITY_SOURCE",
		},
		{
			name: "refresh strategy does not require texas endpoint",
			override: map[string]string{
				"TEAM_TOKEN_STRATEGY":          "refresh",
				"NAIS_TOKEN_EXCHANGE_ENDPOINT": "",
			},
			wantError: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setBaseValidEnv(t)
			for k, v := range tt.override {
				t.Setenv(k, v)
			}

			cfg, err := loadConfigFromEnv()
			if tt.wantError == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				if cfg == nil {
					t.Fatal("expected non-nil config")
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantError)
			}
			if !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("expected error containing %q, got %v", tt.wantError, err)
			}
		})
	}
}

func TestPilotRoutesValidation(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		wantError string
	}{
		{
			name: "valid YAML with internal http and https routes",
			content: `version: 2
routes:
  - route: /mcp/team-etterlevelse/etterlevelse
    team: team-etterlevelse
    target: dev-gcp:team-etterlevelse:nav-etterlevelse-mcp
    upstream_url: http://nav-etterlevelse-mcp.team-etterlevelse
    passAllTools: true
  - route: /mcp/copilot/docs
    team: copilot
    target: dev-gcp:copilot:docs-mcp
    upstream_url: https://docs-mcp.intern.dev.nav.no
    passAllTools: true
`,
		},
		{
			// Removed for the pilot (owner decision 2026-11-17): a file that still
			// sets it must fail, not silently drop the restriction.
			name:      "required_group is rejected",
			content:   "version: 2\nroutes:\n  - route: /mcp/n/a\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n    required_group: g\n",
			wantError: "required_group",
		},
		{
			name:      "valid JSON format succeeds",
			content:   `{"version":2,"routes":[{"route":"/mcp/copilot/json-app","team":"copilot","target":"dev-gcp:copilot:json-mcp","upstream_url":"http://json-mcp.copilot.svc.cluster.local","passAllTools":true}]}`,
			wantError: "",
		},
		{
			name:      "empty routes fails closed",
			content:   "version: 2\nroutes: []\n",
			wantError: "must not be empty",
		},
		{
			name:      "unsupported version fails closed",
			content:   "version: 3\nroutes:\n  - route: /mcp/n/a\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n",
			wantError: "unsupported pilot routes version",
		},
		{
			name: "duplicate routes fail closed",
			content: `version: 2
routes:
  - route: /mcp/ns1/dup
    team: t1
    target: dev-gcp:ns1:app1
    upstream_url: http://app1.ns1
    passAllTools: true
  - route: /mcp/ns1/dup
    team: t2
    target: dev-gcp:ns2:app2
    upstream_url: http://app2.ns2
    passAllTools: true
`,
			wantError: "duplicate route",
		},
		{
			name:      "invalid route prefix fails closed",
			content:   "version: 2\nroutes:\n  - route: /api/a\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n",
			wantError: "must start with /mcp/",
		},
		{
			name:      "nested route path fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/n/a/b\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n",
			wantError: "must match /mcp/<namespace>/<name>",
		},
		{
			name:      "path namespace differs from target namespace fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/other/a\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n",
			wantError: "must equal target namespace",
		},
		{
			name:      "single-segment path fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/a\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n",
			wantError: "must match /mcp/<namespace>/<name>",
		},
		{
			name:      "three-segment path fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/n/a/b\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n",
			wantError: "must match /mcp/<namespace>/<name>",
		},
		{
			name:      "trailing slash fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/n/a/\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n",
			wantError: "must match /mcp/<namespace>/<name>",
		},
		{
			name:      "dot-dot segment fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/n/..\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n",
			wantError: "invalid route segment",
		},
		{
			name:      "percent in segment fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/n/a%2Fb\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n",
			wantError: "invalid character",
		},
		{
			name:      "namespace case mismatch fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/N/a\n    team: t\n    target: c:n:a\n    upstream_url: http://a.n\n    passAllTools: true\n",
			wantError: "must equal target namespace",
		},
		{
			name:      "invalid target format fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/x/a\n    team: t\n    target: dev-gcp:only-two\n    upstream_url: http://a.only-two\n    passAllTools: true\n",
			wantError: "expected cluster:namespace:app",
		},
		{
			name:      "public domain upstream fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: https://example.com/mcp\n    passAllTools: true\n",
			wantError: "public or not recognized as internal",
		},
		{
			name:      "ekstern nav domain fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: https://app.ekstern.dev.nav.no\n    passAllTools: true\n",
			wantError: "must not be public",
		},
		{
			name:      "public IP upstream fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: https://8.8.8.8\n    passAllTools: true\n",
			wantError: "must not be a public IP",
		},
		{
			name:      "metadata IP upstream fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://169.254.169.254\n    passAllTools: true\n",
			wantError: "disallowed IP address",
		},
		{
			name:      "http intern nav host fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://app.intern.dev.nav.no\n    passAllTools: true\n",
			wantError: "must use https",
		},
		{
			name:      "cloud metadata internal DNS fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://metadata.google.internal\n    passAllTools: true\n",
			wantError: "disallowed internal host",
		},
		{
			name:      "loopback IPv4 fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://127.0.0.1:8080\n    passAllTools: true\n",
			wantError: "disallowed IP address",
		},
		{
			name:      "loopback IPv6 fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://[::1]:8080\n    passAllTools: true\n",
			wantError: "disallowed IP address",
		},
		{
			name:      "localhost fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://localhost:8080\n    passAllTools: true\n",
			wantError: "disallowed loopback host",
		},
		{
			name:      "link-local IPv6 fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://[fe80::1]\n    passAllTools: true\n",
			wantError: "disallowed IP address",
		},
		{
			name:      "private raw IP fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://10.0.0.1:8080\n    passAllTools: true\n",
			wantError: "raw IP addresses are not allowed",
		},
		{
			name:      "single-label host without namespace fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://app\n    passAllTools: true\n",
			wantError: "not recognized as internal",
		},
		{
			name:      "short svc suffix without cluster.local fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://app.ns.svc\n    passAllTools: true\n",
			wantError: "not recognized as internal",
		},
		{
			name:      "cross-namespace svc.cluster.local fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://app.other-ns.svc.cluster.local\n    passAllTools: true\n",
			wantError: "not recognized as internal",
		},
		{
			name:      "dot-local host fails closed",
			content:   "version: 2\nroutes:\n  - route: /mcp/ns/a\n    team: t\n    target: dev-gcp:ns:app\n    upstream_url: http://app.local\n    passAllTools: true\n",
			wantError: "not recognized as internal",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "routes.yaml")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatalf("write temp routes file: %v", err)
			}
			setBaseValidEnv(t)
			t.Setenv("PILOT_ROUTES_FILE", path)

			_, err := loadConfigFromEnv()
			if tt.wantError == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantError)
			}
			if !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("expected error containing %q, got %v", tt.wantError, err)
			}
		})
	}
}

func TestDevPilotRoutesFileValid(t *testing.T) {
	assertPilotRoutesFileValid(t, "pilot-routes.dev.yaml", "dev-gcp")
}

// assertPilotRoutesFileValid checks every route in file structurally, so adding a route does not break the test.
func assertPilotRoutesFileValid(t *testing.T, file, cluster string) {
	t.Helper()
	setBaseValidEnv(t)
	t.Setenv("PILOT_ROUTES_FILE", file)

	cfg, err := loadConfigFromEnv()
	if err != nil {
		t.Fatalf("expected %s to load without error, got %v", file, err)
	}
	if len(cfg.Routes) == 0 {
		t.Fatalf("%s: expected at least one route", file)
	}
	seen := map[string]bool{}
	for _, r := range cfg.Routes {
		if !strings.HasPrefix(r.Route, "/mcp/") || seen[r.Route] {
			t.Errorf("route %q must start with /mcp/ and be unique", r.Route)
		}
		seen[r.Route] = true
		if r.Team == "" || r.Cluster != cluster || r.Namespace == "" || r.App == "" {
			t.Errorf("route %q: incomplete team/target: %+v", r.Route, r)
		}
		if want := r.Cluster + ":" + r.Namespace + ":" + r.App; r.Target != want {
			t.Errorf("route %q: target %q, want %q", r.Route, r.Target, want)
		}
		if r.ParsedURL == nil || (r.ParsedURL.Scheme != "http" && r.ParsedURL.Scheme != "https") || r.ParsedURL.Host == "" {
			t.Errorf("route %q: bad upstream_url %q", r.Route, r.UpstreamURL)
		}
		if !cfg.AllowedResources[r.FullRouteID] {
			t.Errorf("route %q: %q not in AllowedResources", r.Route, r.FullRouteID)
		}
	}
}

func TestDefaultEntraScopeTargetsGateway(t *testing.T) {
	if got := defaultEntraScope("obo", "", "", "gw-client"); got != "openid api://gw-client/.default" {
		t.Fatalf("obo scope without RT_KEYS %q", got)
	}
	if got := defaultEntraScope("obo", "", "k1:secret", "gw-client"); got != "openid offline_access api://gw-client/.default" {
		t.Fatalf("obo scope with RT_KEYS and unset RT_STORAGE %q", got)
	}
	if got := defaultEntraScope("obo", rtStorageClientEncrypted, "k1:secret", "gw-client"); got != "openid offline_access api://gw-client/.default" {
		t.Fatalf("obo scope with client-encrypted %q", got)
	}
	if got := defaultEntraScope("obo", rtStorageServer, "k1:secret", "gw-client"); got != "openid api://gw-client/.default" {
		t.Fatalf("obo scope with server %q", got)
	}
	if got := defaultEntraScope(strategyRefresh, rtStorageServer, "k1:secret", "gw-client"); got != "openid offline_access api://gw-client/.default" {
		t.Fatalf("refresh scope %q", got)
	}
}

func TestProdPilotRoutesFileValid(t *testing.T) {
	assertPilotRoutesFileValid(t, "pilot-routes.prod.yaml", "prod-gcp")
}

func TestLoadConfig_RateLimitCapAtLeastGlobal(t *testing.T) {
	tests := []struct {
		name    string
		cap     string
		global  string
		wantCap int
	}{
		{name: "cap below global is raised", cap: "10", global: "300", wantCap: 300},
		{name: "cap above global is kept", cap: "500", global: "300", wantCap: 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setBaseValidEnv(t)
			t.Setenv("RATE_LIMIT_MAP_CAP", tt.cap)
			t.Setenv("RATE_LIMIT_GLOBAL_REQUESTS", tt.global)
			cfg, err := loadConfigFromEnv()
			if err != nil {
				t.Fatalf("loadConfigFromEnv: %v", err)
			}
			if cfg.RateLimitCap != tt.wantCap {
				t.Fatalf("RateLimitCap = %d, want %d", cfg.RateLimitCap, tt.wantCap)
			}
		})
	}
}

func TestAgentClientIDsFromApps(t *testing.T) {
	const name = "dev-gcp:copilot:fleet-gateway-runtime"
	const pre = `[{"name":"dev-gcp:copilot:fleet-gateway-runtime","clientId":"11111111-1111-4111-8111-111111111111"},{"name":"dev-gcp:copilot:my-copilot","clientId":"33333333-3333-4333-8333-333333333333"}]`
	if ids, err := agentClientIDsFromApps(name, pre); err != nil || ids != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("got %q, %v", ids, err)
	}
	if ids, err := agentClientIDsFromApps(name+", dev-gcp:copilot:my-copilot", pre); err != nil || ids != "11111111-1111-4111-8111-111111111111,33333333-3333-4333-8333-333333333333" {
		t.Fatalf("two apps: got %q, %v", ids, err)
	}
	if ids, err := agentClientIDsFromApps("", ""); err != nil || ids != "" {
		t.Fatalf("unset must be off: %q, %v", ids, err)
	}
	for tc, in := range map[string][2]string{
		"no pre-authorized apps": {name, ""},
		"malformed json":         {name, `{"name":`},
		"json object":            {name, `{"name":"x"}`},
		"absent":                 {"dev-gcp:copilot:other", pre},
		"suffix match":           {"copilot:fleet-gateway-runtime", pre},
		"longer name in list":    {name, `[{"name":"x` + name + `","clientId":"11111111-1111-4111-8111-111111111111"}]`},
		"bare app name":          {"fleet-gateway-runtime", pre},
		"case differs":           {"dev-gcp:copilot:Fleet-Gateway-Runtime", pre},
		"empty part":             {"dev-gcp::fleet-gateway-runtime", pre},
		"empty list entry":       {name + ",", pre},
		"duplicate":              {name, `[{"name":"` + name + `","clientId":"11111111-1111-4111-8111-111111111111"},{"name":"` + name + `","clientId":"44444444-4444-4444-8444-444444444444"}]`},
		"listed twice":           {name + "," + name, pre},
		"bad second app":         {name + ",dev-gcp:copilot:other", pre},
		"shared client id":       {name, `[{"name":"` + name + `","clientId":"11111111-1111-4111-8111-111111111111"},{"name":"dev-gcp:other:app","clientId":"11111111-1111-4111-8111-111111111111"}]`},
		"uppercase uuid":         {name, `[{"name":"` + name + `","clientId":"AAAAAAAA-1111-4111-8111-111111111111"}]`},
		"empty client id":        {name, `[{"name":"` + name + `","clientId":""}]`},
		"client id with comma":   {name, `[{"name":"` + name + `","clientId":"11111111-1111-4111-8111-111111111111,x"}]`},
	} {
		t.Run(tc, func(t *testing.T) {
			if ids, err := agentClientIDsFromApps(in[0], in[1]); err == nil {
				t.Errorf("accepted, got %q", ids)
			}
		})
	}
}

func TestLoadConfigRefusesRemovedAgentClientIDs(t *testing.T) {
	t.Setenv("AGENT_INGRESS_CLIENT_IDS", "")
	if _, err := loadConfigFromEnv(); err == nil || !strings.Contains(err.Error(), "AGENT_INGRESS_APPS") {
		t.Fatalf("got %v, want refusal naming AGENT_INGRESS_APPS", err)
	}
}
