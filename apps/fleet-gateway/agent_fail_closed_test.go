package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/navikt/copilot/fleet-gateway/internal/policy"
)

// testAgent is a complete agent caller capped at maxRisk. Until #3745 the
// gateway has no agent identity source, so tests inject it as riskCaller.
func testAgent(maxRisk policy.Risk) policy.Caller {
	return policy.Caller{Agent: true, MaxRisk: maxRisk, Profile: "reviewer", Job: "job-1", Attempt: "1"}
}

func agentSetup(c *policy.Caller, mode, dataClass string, tools map[string]bool, risks map[string]string) func(*Gateway) {
	return func(gw *Gateway) {
		gw.cfg.RiskEnforcement = mode
		gw.cfg.Routes[0].DataClass = dataClass
		gw.cfg.Routes[0].AllowedTools = tools
		gw.cfg.Routes[0].ToolRisk = risks
		if c != nil {
			gw.riskCaller = func(*http.Request) policy.Caller { return *c }
		}
	}
}

func call(tool string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `"}}`
}

// Guard 1: an agent without its run or max_risk is refused on every method.
func TestAgent_IncompleteIdentityRefused(t *testing.T) {
	full := testAgent(policy.RiskWrite)
	noRisk, noJob, noAttempt, noProfile := full, full, full, full
	noRisk.MaxRisk = 0
	noJob.Job = ""
	noAttempt.Attempt = ""
	noProfile.Profile = ""
	blankJob := full
	blankJob.Job = "  "
	for name, c := range map[string]policy.Caller{"max_risk": noRisk, "job": noJob, "attempt": noAttempt, "profile": noProfile, "blank_job": blankJob} {
		t.Run(name, func(t *testing.T) {
			_, got, code, _ := auditRisk(t, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, agentSetup(&c, "report", "Aapen", map[string]bool{"get": true}, nil), nil)
			if code != http.StatusForbidden || got != nil {
				t.Fatalf("code=%d forwarded=%q, want 403 and nothing upstream", code, got)
			}
		})
	}
}

// Guard 1: report mode does not let an agent above its max_risk through.
func TestAgent_RiskEnforcedInReportMode(t *testing.T) {
	c := testAgent(policy.RiskRead)
	_, got, code, _ := auditRisk(t, call("put"), agentSetup(&c, "report", "Aapen", map[string]bool{"put": true}, map[string]string{"put": "write"}), nil)
	if code != http.StatusForbidden || got != nil {
		t.Fatalf("agent: code=%d forwarded=%q, want 403", code, got)
	}
	_, got, code, _ = auditRisk(t, call("put"), agentSetup(nil, "report", "Aapen", map[string]bool{"put": true}, map[string]string{"put": "write"}), nil)
	if code != http.StatusOK || got == nil {
		t.Fatalf("human: code=%d, want 200 forwarded", code)
	}
}

// Guard 2: no allowlist means no tools for an agent, all tools for a person.
func TestAgent_NilAllowlistAllowsNothing(t *testing.T) {
	c := testAgent(policy.RiskWrite)
	risks := map[string]string{"get": "read"}
	audit, got, code, _ := auditRisk(t, call("get"), agentSetup(&c, "enforce", "Aapen", nil, risks), nil)
	if code != http.StatusForbidden || got != nil || audit["decision_reason"] != policy.ReasonNotListed {
		t.Fatalf("agent: code=%d reason=%v, want 403 not_listed", code, audit["decision_reason"])
	}
	_, got, code, _ = auditRisk(t, call("get"), agentSetup(nil, "enforce", "Aapen", nil, risks), nil)
	if code != http.StatusOK || got == nil {
		t.Fatalf("human: code=%d, want 200", code)
	}
}

// Guard 3: an agent may send only the methods in agentMethods, batches included.
func TestAgent_MethodAllowlist(t *testing.T) {
	c := testAgent(policy.RiskWrite)
	tools := map[string]bool{"get": true}
	risks := map[string]string{"get": "read"}
	denied := []string{
		`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"file:///x"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"prompts/get","params":{"name":"p"}}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{}}`,
		`{"jsonrpc":"2.0","id":1,"result":{}}`,
		`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"file:///x"}}]`,
	}
	for _, body := range denied {
		audit, got, code, resp := auditRisk(t, body, agentSetup(&c, "enforce", "Aapen", tools, risks), nil)
		if code != http.StatusForbidden || got != nil || audit["decision_reason"] != policy.ReasonAgentMethod || !strings.Contains(resp, "-32601") {
			t.Errorf("agent %s: code=%d reason=%v, want 403 %s", body, code, audit["decision_reason"], policy.ReasonAgentMethod)
		}
		if _, got, code, _ := auditRisk(t, body, agentSetup(nil, "enforce", "Aapen", tools, risks), nil); code != http.StatusOK || got == nil {
			t.Errorf("human %s: code=%d, want 200", body, code)
		}
	}
	// Batches an agent may not send even though a person may.
	for _, body := range []string{`[]`, `[null]`, `[[{"jsonrpc":"2.0","id":1,"method":"resources/read"}]]`} {
		audit, got, code, _ := auditRisk(t, body, agentSetup(&c, "enforce", "Aapen", tools, risks), nil)
		if code != http.StatusForbidden || got != nil || audit["decision_reason"] != policy.ReasonAgentMethod {
			t.Errorf("agent %s: code=%d reason=%v, want 403 %s", body, code, audit["decision_reason"], policy.ReasonAgentMethod)
		}
	}
	allowed := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		call("get"),
	}
	for _, body := range allowed {
		if _, got, code, _ := auditRisk(t, body, agentSetup(&c, "enforce", "Aapen", tools, risks), nil); code != http.StatusOK || got == nil {
			t.Errorf("agent %s: code=%d, want 200", body, code)
		}
	}
}

// Guard 4: an unclassified route is confidential for an agent write.
func TestAgent_EmptyDataClassIsConfidential(t *testing.T) {
	c := testAgent(policy.RiskWrite)
	tools := map[string]bool{"put": true}
	risks := map[string]string{"put": "write"}
	_, got, code, resp := auditRisk(t, call("put"), agentSetup(&c, "enforce", "", tools, risks), nil)
	if code != http.StatusForbidden || got != nil || !strings.Contains(resp, "confidential") {
		t.Fatalf("agent: code=%d resp=%s, want 403 confidential", code, resp)
	}
	if _, got, code, _ := auditRisk(t, call("put"), agentSetup(nil, "enforce", "", tools, risks), nil); code != http.StatusOK || got == nil {
		t.Fatalf("human: code=%d, want 200", code)
	}
}

// Guard 5: a person's session and each agent run's session are separate.
func TestAgent_MCPSessionKeyedOnRun(t *testing.T) {
	te := newTestEnv(t)
	issued := "upstream-issued-agent"
	setUpstreamSessionID(te, &issued)
	var current *policy.Caller
	te.gw.riskCaller = func(*http.Request) policy.Caller {
		if current == nil {
			return policy.Caller{}
		}
		return *current
	}
	te.handler = te.gw.routes()
	token := te.obtainAccessTokenForResource(te.resource)

	run1 := testAgent(policy.RiskRead)
	run2 := run1
	run2.Attempt = "2"
	current = &run1
	if rec := mcpPost(te, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("agent initialize: got %d (%s)", rec.Code, rec.Body.String())
	}
	if owner, found := mcpBound(te, issued); !found || owner == te.navIdent {
		t.Fatalf("agent session bound to %q found=%v, want an agent owner", owner, found)
	}
	issued = ""
	for name, c := range map[string]*policy.Caller{"person": nil, "other attempt": &run2} {
		current = c
		if rec := mcpPost(te, token, "upstream-issued-agent"); rec.Code != http.StatusForbidden {
			t.Errorf("%s on agent session: got %d, want 403", name, rec.Code)
		}
	}
	current = &run1
	if rec := mcpPost(te, token, "never-bound"); rec.Code != http.StatusForbidden {
		t.Errorf("agent on an unbound session id: got %d, want 403", rec.Code)
	}
	if rec := mcpPost(te, token, "upstream-issued-agent"); rec.Code != http.StatusOK {
		t.Fatalf("same run on own session: got %d", rec.Code)
	}
}

// Guard 3: a bodyless agent request may not carry dispatch headers.
func TestAgent_BodylessDispatchHeadersRefused(t *testing.T) {
	c := testAgent(policy.RiskWrite)
	setup := agentSetup(&c, "enforce", "Aapen", map[string]bool{"get": true}, nil)
	for _, h := range []string{"Mcp-Method", "Mcp-Name"} {
		for _, v := range []string{"resources/read", ""} {
			_, got, code, _ := auditRequest(t, http.MethodDelete, "", http.Header{h: {v}}, setup, nil)
			if code != http.StatusForbidden || got != nil {
				t.Errorf("agent DELETE with %s=%q: code=%d, want 403", h, v, code)
			}
		}
	}
	if _, _, code, _ := auditRequest(t, http.MethodDelete, "", nil, setup, nil); code != http.StatusOK {
		t.Errorf("agent DELETE without dispatch headers: code=%d, want 200", code)
	}
}
