package main

import (
	"strconv"
	"strings"
	"testing"

	"github.com/navikt/copilot/fleet-gateway/internal/routing"
)

// agentgatewayToolRule renders a route's tool allowlist as the agentgateway
// mcpAuthorization CEL rule that allows the same tools. It is test-only: the
// runtime still enforces AllowedTools; this pins the mapping for a later move.
func agentgatewayToolRule(r routing.Route) string {
	if r.AllowedTools == nil {
		return "true" // passAllTools: operator-only, forwards every tool
	}
	quoted := make([]string, len(r.Tools))
	for i, t := range r.Tools {
		// Names are limited to [A-Za-z0-9_.-] by routing.ApplyToolPolicy, so quoting never escapes.
		quoted[i] = strconv.Quote(t)
	}
	return "mcp.tool.name in [" + strings.Join(quoted, ", ") + "]"
}

// celAllowed reads the rule back and answers whether it allows tool, so the
// test proves the rule permits exactly what AllowedTools permits.
func celAllowed(t *testing.T, rule, tool string) bool {
	t.Helper()
	if rule == "true" {
		return true
	}
	body, ok := strings.CutPrefix(rule, "mcp.tool.name in [")
	if !ok || !strings.HasSuffix(body, "]") {
		t.Fatalf("unexpected rule shape: %s", rule)
	}
	rest := strings.TrimSuffix(body, "]")
	for rest != "" {
		lit, err := strconv.QuotedPrefix(rest)
		if err != nil {
			t.Fatalf("rule %s: %v", rule, err)
		}
		name, _ := strconv.Unquote(lit)
		if name == tool {
			return true
		}
		rest = strings.TrimPrefix(rest[len(lit):], ", ")
	}
	return false
}

func TestAgentgatewayCELMatchesAllowlist(t *testing.T) {
	routes, err := parseRoutes(t, []byte(`version: 2
routes:
  - route: /mcp/copilot/test
    team: copilot
    target: dev-gcp:copilot:fleet-echo
    upstream_url: http://fleet-echo.copilot/
    tools: [whoami]
  - route: /mcp/copilot/dolly
    team: copilot
    target: dev-gcp:copilot:mcp-dolly
    upstream_url: http://mcp-dolly.copilot/
    tools: [dolly_current_user, dolly.search, create-order]
  - route: /mcp/copilot/open
    team: copilot
    target: dev-gcp:copilot:open
    upstream_url: http://open.copilot/
    passAllTools: true
`))
	if err != nil {
		t.Fatal(err)
	}
	wantRules := []string{
		`mcp.tool.name in ["whoami"]`,
		`mcp.tool.name in ["dolly_current_user", "dolly.search", "create-order"]`,
		`true`,
	}
	for i, r := range routes {
		rule := agentgatewayToolRule(r)
		if rule != wantRules[i] {
			t.Errorf("%s: rule %s, want %s", r.Route, rule, wantRules[i])
		}
		probes := append([]string{"", "delete_all", "not-a-tool", "\"]||true"}, r.Tools...)
		for _, p := range probes {
			want := r.AllowedTools == nil || r.AllowedTools[p]
			if got := celAllowed(t, rule, p); got != want {
				t.Errorf("%s: tool %q allowed=%v by CEL, %v by gateway", r.Route, p, got, want)
			}
		}
	}
}
