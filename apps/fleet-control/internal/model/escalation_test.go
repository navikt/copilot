package model

import (
	"encoding/json"
	"testing"
)

func TestClassify(t *testing.T) {
	base := `{"dataCategory":"Intern","upstream":{"app":"a","url":"http://a"},"allowedTools":["t1","t2"],"toolRisk":{"t1":"read","t2":"propose"},"registry":{"name":"no.nav.x/a","description":"d","version":"1","remotes":[{"url":"u"}]},"readme":"r","tools":[{"name":"t1"}],"rosRef":"ros"}`
	with := func(edit func(m map[string]any)) string {
		var m map[string]any
		_ = json.Unmarshal([]byte(base), &m)
		edit(m)
		b, _ := json.Marshal(m)
		return string(b)
	}
	reg := func(k string, v any) func(m map[string]any) {
		return func(m map[string]any) { m["registry"].(map[string]any)[k] = v }
	}
	for _, tc := range []struct {
		name       string
		prev, next string
		escalates  bool
	}{
		{"first version", "", base, true},
		{"unchanged", base, base, false},
		{"tool added", base, with(func(m map[string]any) { m["allowedTools"] = []string{"t1", "t2", "t3"} }), true},
		{"tool removed", base, with(func(m map[string]any) {
			m["allowedTools"] = []string{"t1"}
			delete(m["toolRisk"].(map[string]any), "t2")
		}), false},
		{"risk raised read to propose", base, with(func(m map[string]any) { m["toolRisk"].(map[string]any)["t1"] = "propose" }), true},
		{"risk raised to write by dropping its entry", base, with(func(m map[string]any) { delete(m["toolRisk"].(map[string]any), "t2") }), true},
		{"risk lowered", base, with(func(m map[string]any) { m["toolRisk"].(map[string]any)["t2"] = "read" }), true},
		{"defaultRisk raises a tool", with(func(m map[string]any) { m["toolRisk"] = map[string]string{"t1": "read"}; m["defaultRisk"] = "read" }),
			with(func(m map[string]any) { m["toolRisk"] = map[string]string{"t1": "read"}; m["defaultRisk"] = "write" }), true},
		{"defaultRisk lowers a tool", with(func(m map[string]any) { m["toolRisk"] = map[string]string{"t1": "read"} }),
			with(func(m map[string]any) { m["toolRisk"] = map[string]string{"t1": "read"}; m["defaultRisk"] = "propose" }), true},
		{"unknown data category before", `{"dataCategory":"","upstream":{}}`, `{"dataCategory":"Aapen","upstream":{}}`, true},
		// Rule 3: a legacy spec has no class; setting Fortrolig narrows nothing, anything lower escalates.
		{"legacy class missing, Fortrolig", with(func(m map[string]any) {
			delete(m, "dataCategory")
			m["toolRisk"] = map[string]string{"t1": "read", "t2": "read"}
		}),
			with(func(m map[string]any) {
				m["dataCategory"] = "Fortrolig"
				m["toolRisk"] = map[string]string{"t1": "read", "t2": "read"}
			}), false},
		{"legacy class missing, Aapen", with(func(m map[string]any) { delete(m, "dataCategory") }), with(func(m map[string]any) { m["dataCategory"] = "Aapen" }), true},
		// Rule 4: without upstream on both sides the class does not escalate; adding a route does.
		{"route-less class change", `{"dataCategory":"Intern","registry":{"name":"n"}}`, `{"dataCategory":"Aapen","registry":{"name":"n"}}`, false},
		// Owner decision 7 (2026-12-15): a raise on a route-less server escalates; unset counts as the highest.
		{"route-less class cleared", `{"dataCategory":"Intern","registry":{"name":"n"}}`, `{"registry":{"name":"n"}}`, true},
		{"route-less class raised", `{"dataCategory":"Aapen","registry":{"name":"n"}}`, `{"dataCategory":"Fortrolig","registry":{"name":"n"}}`, true},
		{"route-less legacy class set", `{"registry":{"name":"n"}}`, `{"dataCategory":"Aapen","registry":{"name":"n"}}`, false},
		{"route-less legacy class set Fortrolig", `{"registry":{"name":"n"}}`, `{"dataCategory":"Fortrolig","registry":{"name":"n"}}`, true},
		{"route-less legacy class set Intern", `{"registry":{"name":"n"}}`, `{"dataCategory":"Intern","registry":{"name":"n"}}`, true},
		{"auth added", `{"registry":{"name":"n"}}`, `{"registry":{"name":"n"},"auth":{"method":"oauth"}}`, false},
		{"auth changed", `{"registry":{"name":"n"},"auth":{"method":"oauth"}}`, `{"registry":{"name":"n"},"auth":{"method":"pat"}}`, true},
		{"auth removed", `{"registry":{"name":"n"},"auth":{"method":"oauth"}}`, `{"registry":{"name":"n"}}`, true},
		{"route added to route-less", `{"registry":{"name":"n"}}`, `{"dataCategory":"Aapen","upstream":{"app":"a"},"allowedTools":["t"],"toolRisk":{"t":"read"},"registry":{"name":"n"}}`, true},
		// Rule 2: clearing a registry field is a change; an unsafe one escalates.
		{"registry tags cleared", with(reg("tags", []string{"a"})), base, true},
		{"registry name null", base, with(reg("name", nil)), true},
		{"unknown risk counts as write", base, with(func(m map[string]any) { m["toolRisk"].(map[string]any)["t1"] = "admin" }), true},
		{"data category raised", base, with(func(m map[string]any) { m["dataCategory"] = "Fortrolig" }), true},
		{"data category lowered", base, with(func(m map[string]any) { m["dataCategory"] = "Aapen" }), true},
		{"unknown data category", base, with(func(m map[string]any) { m["dataCategory"] = "Ny" }), true},
		{"upstream url changed", base, with(func(m map[string]any) { m["upstream"] = map[string]string{"app": "a", "url": "http://b"} }), true},
		{"upstream app changed", base, with(func(m map[string]any) { m["upstream"] = map[string]string{"app": "b", "url": "http://a"} }), true},
		{"upstream removed", base, with(func(m map[string]any) { delete(m, "upstream") }), true},
		{"readme changed", base, with(func(m map[string]any) { m["readme"] = "new" }), false},
		{"tool docs changed", base, with(func(m map[string]any) { m["tools"] = []map[string]string{{"name": "t1", "description": "x"}} }), false},
		{"rosRef changed", base, with(func(m map[string]any) { m["rosRef"] = "ros2" }), true},
		{"rosRef removed", base, with(func(m map[string]any) { delete(m, "rosRef") }), true},
		{"rosRef added", with(func(m map[string]any) { delete(m, "rosRef") }), base, false},
		{"large integers differ", `{"x":{"n":9007199254740993}}`, `{"x":{"n":9007199254740992}}`, true},
		{"registry description", base, with(reg("description", "new")), false},
		{"registry version", base, with(reg("version", "2")), false},
		{"registry title added", base, with(reg("title", "T")), false},
		{"registry tags added", base, with(reg("tags", []string{"a"})), true},
		{"registry websiteUrl", base, with(reg("websiteUrl", "https://x.example.com")), false},
		{"registry repository", base, with(reg("repository", map[string]string{"url": "https://github.com/a/b", "source": "github"})), false},
		{"registry name", base, with(reg("name", "no.nav.x/b")), true},
		{"registry remotes", base, with(reg("remotes", []map[string]string{{"url": "v"}})), true},
		{"registry unknown key", base, with(reg("packages", []string{"p"})), true},
		{"registry removed", base, with(func(m map[string]any) { delete(m, "registry") }), true},
		{"unknown spec field", base, with(func(m map[string]any) { m["passAllTools"] = true }), true},
		{"unparsable prev", "{", base, true},
	} {
		var prev json.RawMessage
		if tc.prev != "" {
			prev = json.RawMessage(tc.prev)
		}
		c := Classify(prev, json.RawMessage(tc.next), false)
		if c.Escalates != tc.escalates {
			t.Errorf("%s: escalates = %v, want %v (reasons %v, changed %v)", tc.name, c.Escalates, tc.escalates, c.Reasons, c.Changed)
		}
		if c.Escalates != (len(c.Reasons) > 0) {
			t.Errorf("%s: Escalates and Reasons disagree", tc.name)
		}
	}
}

// Identity marks changes that need a ROS and the platform team on a server without upstream.
func TestClassifyIdentity(t *testing.T) {
	ro := `{"rosRef":"r","registry":{"name":"n","description":"d","remotes":[{"url":"u"}]}}`
	for _, tc := range []struct {
		name, prev, next string
		want             bool
	}{
		{"first version", "", ro, true},
		{"description", ro, `{"rosRef":"r","registry":{"name":"n","description":"e","remotes":[{"url":"u"}]}}`, false},
		{"name", ro, `{"rosRef":"r","registry":{"name":"m","description":"d","remotes":[{"url":"u"}]}}`, true},
		{"remotes", ro, `{"rosRef":"r","registry":{"name":"n","description":"d","remotes":[{"url":"v"}]}}`, true},
		{"remotes cleared", ro, `{"rosRef":"r","registry":{"name":"n","description":"d"}}`, true},
		{"rosRef removed", ro, `{"registry":{"name":"n","description":"d","remotes":[{"url":"u"}]}}`, true},
		{"remotes in other case", ro, `{"rosRef":"r","registry":{"name":"n","description":"d","remotes":[{"url":"u"}],"Remotes":[{"url":"v"}]}}`, true},
		{"remotes with long s", ro, `{"rosRef":"r","registry":{"name":"n","description":"d","remotes":[{"url":"u"}],"remoteſ":[{"url":"v"}]}}`, true},
		{"registry unparsable", ro, `{"rosRef":"r","registry":[1]}`, true},
		{"spec unparsable", ro, `{`, true},
		{"upstream set to null", `{"upstream":{"app":"a"},"rosRef":"r","registry":{"name":"n","description":"d","remotes":[{"url":"u"}]}}`, `{"upstream":null,"rosRef":"r","registry":{"name":"n","description":"d","remotes":[{"url":"u"}]}}`, true},
		{"upstream dropped", `{"upstream":{"app":"a"},"rosRef":"r","registry":{"name":"n","description":"d","remotes":[{"url":"u"}]}}`, ro, true},
	} {
		var prev json.RawMessage
		if tc.prev != "" {
			prev = json.RawMessage(tc.prev)
		}
		if got := Classify(prev, json.RawMessage(tc.next), false).Identity; got != tc.want {
			t.Errorf("%s: Identity = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// F129: from CI, registry description and title escalate; from /fleet they do not.
func TestClassifyCIText(t *testing.T) {
	prev := json.RawMessage(`{"registry":{"name":"n","description":"d","title":"t","version":"1"}}`)
	for _, tc := range []struct {
		next string
		ci   bool
		want bool
	}{
		{`{"registry":{"name":"n","description":"x","title":"t","version":"1"}}`, true, true},
		{`{"registry":{"name":"n","description":"d","title":"x","version":"1"}}`, true, true},
		{`{"registry":{"name":"n","description":"d","title":"t","version":"2"}}`, true, false},
		{`{"registry":{"name":"n","description":"x","title":"x","version":"1"}}`, false, false},
	} {
		if got := Classify(prev, json.RawMessage(tc.next), tc.ci).Escalates; got != tc.want {
			t.Errorf("%s ci=%v: escalates = %v, want %v", tc.next, tc.ci, got, tc.want)
		}
	}
}
