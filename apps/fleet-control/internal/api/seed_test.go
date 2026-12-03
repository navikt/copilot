package api

import (
	"os"
	"testing"

	"github.com/navikt/copilot/fleet-control/internal/model"
)

func readSeedRoutes(t *testing.T, env string) []byte {
	t.Helper()
	routes, err := os.ReadFile("../../../fleet-gateway/pilot-routes." + env + ".yaml") //nolint:gosec // fixed repo paths
	if err != nil {
		t.Fatal(err)
	}
	return routes
}

// TestSeedRealFiles seeds from the files in this repo, so a change there that
// the seed would reject fails here first.
func TestSeedRealFiles(t *testing.T) {
	for _, env := range []string{"dev", "prod"} {
		t.Run(env, func(t *testing.T) {
			routes := readSeedRoutes(t, env)
			servers, err := seedServers(env+"-gcp", routes)
			if err != nil {
				t.Fatal(err)
			}
			byKey := map[string]model.Server{}
			for _, s := range servers {
				byKey[s.Key()] = s
			}

			if byKey["copilot/onboarding"].Route == nil {
				t.Fatal("onboarding route must be seeded")
			}
			if _, ok := byKey["copilot/test"]; env == "dev" && !ok {
				t.Error("pilot route test must still be seeded")
			}
			for _, s := range servers {
				if s.Status != "published" {
					t.Errorf("%s: seed marks everything published, got %q", s.Key(), s.Status)
				}
			}
		})
	}
	routes := readSeedRoutes(t, "dev")
	servers, _ := seedServers("dev-gcp", routes)
	for _, s := range servers {
		if s.Key() == "copilot/kodeverk" && s.Route.Enabled {
			t.Error("kodeverk is disabled in dev")
		}
	}
}

func TestSeedRejectsBadInput(t *testing.T) {
	route := func(body string) []byte { return []byte("version: 2\nroutes:\n" + body) }
	okRoute := route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: http://a.copilot/\n    tools: [x]\n")
	cases := map[string][]byte{
		"duplicate route":  append(append([]byte(nil), okRoute...), okRoute[len("version: 2\nroutes:\n"):]...),
		"public upstream":  route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: https://evil.example.com/\n    tools: [x]\n"),
		"other namespace":  route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: http://a.other/\n    tools: [x]\n"),
		"target mismatch":  route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:other:a\n    upstream_url: http://a.copilot/\n    tools: [x]\n"),
		"no tools":         route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: http://a.copilot/\n"),
		"pass all tools":   route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: http://a.copilot/\n    passAllTools: true\n"),
		"bad tool":         route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: http://a.copilot/\n    tools: [\"a b\"]\n"),
		"path traversal":   route("  - route: /mcp/copilot/../a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: http://a.copilot/\n    tools: [x]\n"),
		"unknown field":    route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: http://a.copilot/\n    tools: [x]\n    extra: 1\n"),
		"empty routes":     []byte("version: 2\nroutes: []\n"),
		"ingress upstream": route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: https://a.intern.nav.no/\n    tools: [x]\n"),
		"other app":        route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: http://b.copilot/\n    tools: [x]\n"),
		"upstream query":   route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: http://a.copilot/?x=1\n    tools: [x]\n"),
		"other cluster":    route("  - route: /mcp/copilot/a\n    team: copilot\n    target: prod-gcp:copilot:a\n    upstream_url: http://a.copilot/\n    tools: [x]\n"),
		"upstream dot":     route("  - route: /mcp/copilot/a\n    team: copilot\n    target: dev-gcp:copilot:a\n    upstream_url: http://evil.example.com./\n    tools: [x]\n"),
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := seedServers("dev-gcp", c); err == nil {
				t.Error("want error")
			}
		})
	}
}
