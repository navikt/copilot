package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/navikt/copilot/fleet-gateway/internal/policy"
)

// Skills and MCP Apps methods are denied on every route unless the snapshot opts in.
func TestExtensionPolicy_Proxy(t *testing.T) {
	read := func(uri string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"` + uri + `"}}`
	}
	m := func(method string) string { return `{"jsonrpc":"2.0","id":1,"method":"` + method + `"}` }
	const denied, ambiguous = policy.ReasonExtension, policy.ReasonAmbiguous
	cases := []struct {
		name, body string
		ext        policy.Extensions
		want       string // "" allows
	}{
		{"skills/list", m("skills/list"), policy.Extensions{}, denied},
		{"skills/get", m("skills/get"), policy.Extensions{}, denied},
		{"directory read", m("resources/directory/read"), policy.Extensions{}, denied},
		{"skills case", m("Skills/List"), policy.Extensions{}, denied},
		{"ui read", read("ui://app/index.html"), policy.Extensions{}, denied},
		{"UI read", read("UI://app"), policy.Extensions{}, denied},
		{"ui read method case", `{"method":"Resources/Read","params":{"uri":"ui://x"}}`, policy.Extensions{}, denied},
		{"batch", "[" + m("tools/list") + "," + read("ui://x") + "]", policy.Extensions{}, denied},
		{"duplicate uri", `{"method":"resources/read","params":{"uri":"file:///a","uri":"ui://x"}}`, policy.Extensions{}, ambiguous},
		{"case-variant uri", `{"method":"resources/read","params":{"uri":"file:///a","URI":"ui://x"}}`, policy.Extensions{}, ambiguous},
		{"skills/ prefix", m("skills/future"), policy.Extensions{}, denied},
		{"long s skills", m("ſkills/list"), policy.Extensions{}, denied},
		{"long s read", `{"method":"resourceſ/read","params":{"uri":"ui://x"}}`, policy.Extensions{}, denied},
		{"directory read case", m("Resources/Directory/READ"), policy.Extensions{}, denied},
		{"NUL before ui", read(`\u0000ui://x`), policy.Extensions{}, denied},
		{"space before ui", read(" ui://x"), policy.Extensions{}, denied},
		{"tab before ui", read(`\tui://x`), policy.Extensions{}, denied},
		{"uri array", `{"method":"resources/read","params":{"uri":["ui://x"]}}`, policy.Extensions{}, ambiguous},
		{"uri number", `{"method":"resources/read","params":{"uri":7}}`, policy.Extensions{}, ambiguous},
		{"uri object", `{"method":"resources/read","params":{"uri":{"x":"ui://x"}}}`, policy.Extensions{}, ambiguous},
		{"uri null", `{"method":"resources/read","params":{"uri":null}}`, policy.Extensions{}, ambiguous},
		{"skills opted in", m("skills/list"), policy.Extensions{Skills: true}, ""},
		{"apps opted in", read("ui://x"), policy.Extensions{Apps: true}, ""},
		{"skills flag is not apps", read("ui://x"), policy.Extensions{Skills: true}, denied},
		{"non-ui read", read("file:///a"), policy.Extensions{}, ""},
		{"tools/list", m("tools/list"), policy.Extensions{}, ""},
		{"prompts/list", m("prompts/list"), policy.Extensions{}, ""},
	}
	for _, routeTools := range []map[string]bool{nil, policyTools} {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				audit, got, code, _ := auditRequest(t, http.MethodPost, tc.body, nil, func(gw *Gateway) {
					gw.cfg.Routes[0].AllowedTools = routeTools
					gw.cfg.Routes[0].Extensions = tc.ext
				}, nil)
				if tc.want == "" {
					if code != http.StatusOK || audit["decision"] != "allow" {
						t.Fatalf("pass_all=%v: code=%d audit=%v, want allow", routeTools == nil, code, audit)
					}
					return
				}
				if code == http.StatusOK || audit["decision_reason"] != tc.want || got != nil {
					t.Fatalf("pass_all=%v: code=%d reason=%v forwarded=%v, want deny %s", routeTools == nil, code, audit["decision_reason"], got != nil, tc.want)
				}
			})
		}
	}
}

func TestDecodeExtensionsLenient(t *testing.T) {
	raw := []byte(`{"routes":[{"name":"a","extensions":["skills","apps"]},{"name":"b","extensions":["Skills",7]},{"name":"c"}]}`)
	var snap routesSnapshot
	_ = json.Unmarshal(raw, &snap)
	decodeToolRisk(raw, &snap)
	if got := snap.Routes[0].extensions; !got.Skills || !got.Apps {
		t.Fatalf("route a extensions = %+v, want both", got)
	}
	for _, i := range []int{1, 2} {
		if got := snap.Routes[i].extensions; got != (policy.Extensions{}) {
			t.Fatalf("route %d extensions = %+v, want none", i, got)
		}
	}
}

// The opt-in reaches the loaded route; an older snapshot without it loads as before.
func TestSnapshotCarriesExtensions(t *testing.T) {
	raw := []byte(`{"schema_version":1,"generation":1,"checked_at":"2026-11-25T00:00:00Z","routes":[{"namespace":"team-a","name":"svc","path":"/mcp/team-a/svc","target":"dev-gcp:team-a:svc","upstream_url":"http://svc.team-a/mcp","enabled":true,"tools":["a"],"extensions":["apps"]}]}`)
	var snap routesSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	decodeToolRisk(raw, &snap)
	routes, err := snapshotRoutes(snap)
	if err != nil || len(routes) != 1 || routes[0].Extensions != (policy.Extensions{Apps: true}) {
		t.Fatalf("extensions not carried: %v %+v", err, routes)
	}
}
