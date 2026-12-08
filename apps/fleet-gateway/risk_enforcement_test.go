package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/navikt/copilot/fleet-gateway/internal/policy"
)

// TestRiskEnforcement_EndToEnd sends tools/call through the gateway handler to
// a stub upstream as an agent capped at read, crossing the real policy.CheckRisk (#3004).
func TestRiskEnforcement_EndToEnd(t *testing.T) {
	toolRisk := map[string]string{"get_doc": "read", "draft_pr": "propose", "delete_doc": "write"}
	cases := []struct {
		name, mode, tool, risk, decision string
		forwarded                        bool
	}{
		{"enforce allows read", "enforce", "get_doc", "read", "allow", true},
		{"enforce denies propose", "enforce", "draft_pr", "propose", "would_deny", false},
		{"enforce denies write", "enforce", "delete_doc", "write", "would_deny", false},
		{"enforce treats unknown as write", "enforce", "mystery", "write", "would_deny", false},
		{"report denies agent write", "report", "delete_doc", "write", "would_deny", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tc.tool + `"}}`
			var route string
			setup := func(gw *Gateway) {
				gw.cfg.RiskEnforcement = tc.mode
				gw.cfg.Routes[0].ToolRisk = toolRisk
				gw.cfg.Routes[0].AllowedTools = map[string]bool{tc.tool: true}
				gw.riskCaller = func(*http.Request) policy.Caller { return testAgent(policy.RiskRead) }
				route = gw.cfg.Routes[0].Route
			}
			counter := func() float64 {
				return testutil.ToFloat64(riskSeries(route, tc.tool, tc.risk, "agent", tc.decision))
			}
			var before float64
			audit, got, code, resp := auditRisk(t, body, setup, func() { before = counter() })

			if tc.forwarded {
				if code != http.StatusOK || string(got) != body {
					t.Fatalf("code=%d forwarded=%q, want 200 and the body unchanged", code, got)
				}
			} else {
				if code != http.StatusForbidden || got != nil {
					t.Fatalf("code=%d forwarded=%q, want 403 and nothing upstream", code, got)
				}
				if !strings.Contains(resp, "-32602") || audit["decision_reason"] != policy.ReasonRisk {
					t.Fatalf("resp=%s reason=%v, want -32602 and %s", resp, audit["decision_reason"], policy.ReasonRisk)
				}
			}
			if d := counter() - before; d != 1 {
				t.Fatalf("risk_decisions{risk=%s,caller_kind=agent,decision=%s} grew by %v, want 1", tc.risk, tc.decision, d)
			}
		})
	}
}

func TestConfidentialRisk_EndToEnd(t *testing.T) {
	const fortrolig = "Fortrolig"
	cases := []struct {
		name, mode, dataClass, tool, risk, decision string
		batch, agent                                bool
		status                                      int
	}{
		{"human_write", "enforce", fortrolig, "put", "write", "would_deny", false, false, http.StatusForbidden},
		{"agent_write", "enforce", fortrolig, "put", "write", "would_deny", false, true, http.StatusForbidden},
		{"report_write", "report", fortrolig, "put", "write", "would_deny", false, false, http.StatusOK},
		{"read", "enforce", fortrolig, "get", "read", "allow", false, false, http.StatusOK},
		{"propose", "enforce", fortrolig, "draft", "propose", "allow", false, false, http.StatusOK},
		{"aapen", "enforce", "Aapen", "put", "write", "allow", false, false, http.StatusOK},
		{"intern", "enforce", "Intern", "put", "write", "allow", false, false, http.StatusOK},
		{"strengt_fortrolig", "enforce", "StrengtFortrolig", "put", "write", "would_deny", false, false, http.StatusForbidden},
		{"lowercase_fortrolig", "enforce", "fortrolig", "put", "write", "would_deny", false, false, http.StatusForbidden},
		{"unknown_class", "enforce", "unknown", "put", "write", "would_deny", false, false, http.StatusForbidden},
		{"empty_class", "enforce", "", "put", "write", "allow", false, false, http.StatusOK},
		{"unknown_risk", "enforce", fortrolig, "mystery", "write", "would_deny", false, false, http.StatusForbidden},
		{"batch", "enforce", fortrolig, "get", "write", "would_deny", true, false, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tc.tool + `"}}`
			metricTool := tc.tool
			if tc.batch {
				body = "[" + body + "]"
				metricTool = "other"
			}
			var route string
			caller := policy.Caller{MaxRisk: policy.RiskWrite}
			if tc.agent {
				caller = testAgent(policy.RiskWrite)
			}
			setup := func(gw *Gateway) {
				gw.cfg.RiskEnforcement = tc.mode
				r := &gw.cfg.Routes[0]
				route = r.Route
				r.DataClass = tc.dataClass
				r.AllowedTools = map[string]bool{tc.tool: true}
				r.ToolRisk = map[string]string{"get": "read", "draft": "propose", "put": "write", "mystery": "unknown", "": "read"}
				if tc.agent {
					gw.riskCaller = func(*http.Request) policy.Caller { return caller }
				}
			}
			counter := func() float64 {
				return testutil.ToFloat64(riskSeries(route, metricTool, tc.risk, caller.Kind(), tc.decision))
			}
			var before float64
			audit, got, code, resp := auditRisk(t, body, setup, func() { before = counter() })
			if code != tc.status {
				t.Fatalf("status = %d, want %d", code, tc.status)
			}
			if tc.status == http.StatusForbidden {
				if got != nil || !strings.Contains(resp, "-32602") || !strings.Contains(resp, "route holds confidential data") || audit["decision_reason"] != policy.ReasonRisk {
					t.Fatal("want confidential risk_exceeded rejection with no upstream call")
				}
			} else if string(got) != body {
				t.Fatal("want original body forwarded")
			}
			if audit["risk"] != tc.risk || audit["risk_decision"] != tc.decision {
				t.Errorf("audited risk/decision = %v/%v, want %s/%s", audit["risk"], audit["risk_decision"], tc.risk, tc.decision)
			}
			if delta := counter() - before; delta != 1 {
				t.Errorf("risk decision counter grew by %v, want 1", delta)
			}
		})
	}
}

func TestConfidentialBatchWithoutToolCall(t *testing.T) {
	const body = `[{"jsonrpc":"2.0","id":1,"method":"tools/list"},{"jsonrpc":"2.0","id":2,"method":"ping"}]`
	audit, got, code, _ := auditRisk(t, body, func(gw *Gateway) {
		gw.cfg.RiskEnforcement = "enforce"
		gw.cfg.Routes[0].DataClass = "Fortrolig"
		gw.cfg.Routes[0].AllowedTools = map[string]bool{"get": true}
	}, nil)
	if code != http.StatusOK || string(got) != body {
		t.Fatalf("status = %d, want 200 and unchanged batch forwarded", code)
	}
	if audit["risk"] != nil || audit["risk_decision"] != nil {
		t.Fatalf("batch without a tool call got risk/decision %v/%v", audit["risk"], audit["risk_decision"])
	}
}

func TestAgentRiskDenialMessage(t *testing.T) {
	for _, dataClass := range []string{"Fortrolig", "Intern"} {
		t.Run(dataClass, func(t *testing.T) {
			const body = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"draft"}}`
			_, got, code, resp := auditRisk(t, body, func(gw *Gateway) {
				gw.cfg.RiskEnforcement = "enforce"
				gw.cfg.Routes[0].DataClass = dataClass
				gw.cfg.Routes[0].AllowedTools = map[string]bool{"draft": true}
				gw.cfg.Routes[0].ToolRisk = map[string]string{"draft": "propose"}
				gw.riskCaller = func(*http.Request) policy.Caller { return testAgent(policy.RiskRead) }
			}, nil)
			if code != http.StatusForbidden || got != nil {
				t.Fatalf("status = %d, want 403 and no upstream call", code)
			}
			var result struct {
				Error struct{ Message string }
			}
			if err := json.Unmarshal([]byte(resp), &result); err != nil {
				t.Fatal(err)
			}
			const want = `tool "draft" has risk propose, above what this caller may use`
			if result.Error.Message != want {
				t.Errorf("message = %q, want %q", result.Error.Message, want)
			}
		})
	}
}
