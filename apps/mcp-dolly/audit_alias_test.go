package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"strings"
	"testing"
)

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func logLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if l != "" && json.Unmarshal([]byte(l), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

func twoStep(t *testing.T, srv *server, preview, confirm string, args map[string]any) (map[string]any, map[string]any) {
	t.Helper()
	_, p := callToolModern(t, srv.routes(), "in", preview, args)
	a := maps.Clone(args)
	a[confirmTokenKey] = previewToken(t, p)
	_, c := callToolModern(t, srv.routes(), "in", confirm, a)
	return p, c
}

func TestAliasTokenAndNameAreInterchangeable(t *testing.T) {
	for _, tc := range [][2]string{{"create_order", "dolly_create_order"}, {"dolly_create_order", "create_order"}, {"create_order", "create_order"}} {
		srv, posts, _ := twoStepServer(t)
		_, out := twoStep(t, srv, tc[0], tc[1], twoStepArgs)
		if txt, isErr := extractToolText(t, out); isErr || !strings.Contains(txt, `"ordered"`) || posts() != 1 {
			t.Fatalf("preview %s, confirm %s: isErr=%v %q posts=%d", tc[0], tc[1], isErr, txt, posts())
		}
	}
}

func TestAliasAndNewNameBehaveIdentically(t *testing.T) {
	var texts []string
	for _, name := range []string{"create_order", "dolly_create_order"} {
		srv, _, _ := twoStepServer(t)
		p, c := twoStep(t, srv, name, name, twoStepArgs)
		pt, _ := extractToolText(t, p)
		ct, _ := extractToolText(t, c)
		// the preview token and expiry differ per call; compare the stable parts
		var pv map[string]any
		_ = json.Unmarshal([]byte(pt), &pv)
		delete(pv, "confirmationToken")
		pb, _ := json.Marshal(pv)
		texts = append(texts, string(pb)+ct)
	}
	if texts[0] != texts[1] {
		t.Fatalf("alias and new name differ:\n%s\n%s", texts[0], texts[1])
	}
}

func TestToolListHasNewNameAndDeprecatedAlias(t *testing.T) {
	desc := map[string]string{}
	for _, d := range toolDefinitions(true, true) {
		desc[d["name"].(string)], _ = d["description"].(string)
	}
	if desc["dolly_create_order"] == "" || desc["dolly_search"] == "" {
		t.Fatalf("missing tools: %v", desc)
	}
	if !strings.HasPrefix(desc["create_order"], "Deprecated: use dolly_create_order.") || !strings.HasSuffix(desc["create_order"], desc["dolly_create_order"]) {
		t.Fatalf("alias description = %q", desc["create_order"])
	}
}

func TestConfirmationHashBindsTool(t *testing.T) {
	f := map[string]json.RawMessage{"gruppeId": json.RawMessage("42")}
	if paramsHash(createOrderTool, f) == paramsHash("stop_order", f) {
		t.Fatal("a token for one tool must not verify for another")
	}
}

func TestOneAuditLinePerCall(t *testing.T) {
	buf := captureLogs(t)
	srv, _, _ := twoStepServer(t)
	h := srv.routes()
	calls := []struct {
		tool, outcome string
		args          any
	}{
		{"dolly_current_user", "ok", map[string]any{}},
		{"dolly_get_order", "error", map[string]any{"bestillingId": 9}},                          // upstream 404
		{"dolly_search", "error", map[string]any{"fragment": "Kari Nordmann", "kind": "gruppe"}}, // upstream 404
		{"create_order", "error", map[string]any{"gruppeId": "x"}},                               // rpc error
		{"dolly_create_order", "ok", twoStepArgs},                                                // preview
		{"no_such_tool", "error", map[string]any{}},
	}
	for _, c := range calls {
		buf.Reset()
		callToolModern(t, h, "in", c.tool, c.args)
		var got []map[string]any
		for _, l := range logLines(t, buf) {
			if strings.HasPrefix(l["msg"].(string), "audit dolly") {
				got = append(got, l)
			}
		}
		if len(got) != 1 {
			t.Fatalf("%s: %d audit lines, want 1: %s", c.tool, len(got), buf.String())
		}
		l := got[0]
		wantTool := c.tool
		if c.tool == "no_such_tool" {
			wantTool = "unknown"
		}
		if l["msg"] != auditMsg || l["tool"] != wantTool || l["outcome"] != c.outcome || l["call_id"] == "" || l["call_id"] == nil {
			t.Fatalf("%s: bad line %v", c.tool, l)
		}
		if _, ok := l["duration_ms"]; !ok {
			t.Fatalf("%s: no duration_ms: %v", c.tool, l)
		}
		for _, secret := range []string{"Kari", "Nordmann", "Z123456", "fragment", "KVINNE", "MANN"} {
			if strings.Contains(buf.String(), secret) {
				t.Fatalf("%s: log leaked %q: %s", c.tool, secret, buf.String())
			}
		}
	}
}

func TestPruneKeepsStatusDropsEmpty(t *testing.T) {
	got := string(pruneJSON([]byte(`{"a":null,"b":"","c":[],"d":{},"e":false,"f":0,"g":[{"x":""},1],"h":{"i":null},"n":12345678901234567890}`)))
	if want := `{"e":false,"f":0,"g":[1],"n":12345678901234567890}`; got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}
