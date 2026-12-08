package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// R5: a non-member gets the same answer for another team's object as for one that does not exist,
// so nobody can probe names. NotTeamMember through a team's app (F148) is the one exception.
func TestRealPostgresForeignEqualsMissing(t *testing.T) {
	e := newWBEnv(t)
	e.srv.githubOrgID = testOrgID
	const ns = "aksel-studio"
	const ref = `,"agentProfile":{"namespace":"` + ns + `","name":"assistant"}`
	e.publish(ns, "x", "A111111", "search")
	e.publishBinding("x", studioWL)
	e.want(201, "POST", nsBase+ns+"/repositorybindings", person("A111111"), bindingJSON(ns, "x", 101, testOrgID))
	e.want(201, "POST", nsBase+ns+"/agentjobs", person("A111111"), jobJSON(ns, "x", ref))

	approve, reason := `{"generation":1,"contentHash":"x"}`, `{"reason":"probe"}`
	// Each route with a body its handler accepts, so the answer comes from the lookup, not the decoder.
	type route struct{ method, path, body string }
	groups := map[string]struct {
		existing string
		put      func(name string) string
		create   func(name string) string
		routes   []route
	}{
		"mcpservers": {"x", func(n string) string { return serverJSON(ns, n, "1", "search") }, func(n string) string { return serverJSON(ns, n, "", "search") },
			[]route{{"GET", "", ""}, {"GET", "/generations/1", ""}, {"POST", "/approval", approve}, {"POST", "/revocation", reason}, {"POST", "/rollback", `{"fromGeneration":1,"reason":"probe"}`}, {"GET", "/history", ""}}},
		"agentprofiles": {"assistant", func(n string) string { return profileJSON(ns, n, "1", ns+"/x=search") }, func(n string) string { return profileJSON(ns, n, "", ns+"/x=search") },
			[]route{{"GET", "", ""}, {"GET", "/generations/1", ""}, {"POST", "/approval", approve}, {"POST", "/revocation", reason}, {"GET", "/history", ""}}},
		"workloadbindings": {"x", func(n string) string { return wbJSON(n, "1", "assistant", studioWL) }, func(n string) string { return wbJSON(n, "", "assistant", studioWL) },
			[]route{{"GET", "", ""}, {"POST", "/approval", approve}, {"POST", "/revocation", reason}, {"GET", "/history", ""}}},
		"repositorybindings": {"x", func(n string) string { return bindingJSON(ns, n, 101, testOrgID) }, func(n string) string { return bindingJSON(ns, n, 102, testOrgID) },
			[]route{{"GET", "", ""}, {"DELETE", "", ""}, {"POST", "/approval", `{"generation":1}`}, {"POST", "/revocation", reason}}},
		"agentjobs": {"x", nil, func(n string) string { return jobJSON(ns, n, ref) },
			[]route{{"GET", "", ""}, {"POST", "/termination", `{"mode":"Kill"}`}}},
	}
	stranger := person("B444444")
	same := func(t *testing.T, what string, fc int, fb string, mc int, mb string) {
		t.Helper()
		if fc != 404 || !strings.Contains(fb, `"reason":"NotFound"`) || fc != mc || fb != mb {
			t.Errorf("%s: foreign %d %s, missing %d %s", what, fc, fb, mc, mb)
		}
	}
	for kind, g := range groups {
		t.Run(kind, func(t *testing.T) {
			routes := g.routes
			if g.put != nil {
				routes = append(routes, route{"PUT", "", ""})
			}
			for _, rt := range routes {
				call := func(name string) (int, string) {
					body := rt.body
					if rt.method == "PUT" {
						body = g.put(name)
					}
					code, out := e.do(rt.method, nsBase+ns+"/"+kind+"/"+name+rt.path, stranger, body)
					return code, maskName(t, out, name)
				}
				fc, fb := call(g.existing)
				mc, mb := call("does-not-exist")
				same(t, rt.method+" {name}"+rt.path, fc, fb, mc, mb)
			}
			fc, fb := e.do("GET", nsBase+ns+"/"+kind, stranger, "")
			mc, mb := e.do("GET", nsBase+"no-such-team/"+kind, stranger, "")
			same(t, "list", fc, fb, mc, mb)
			// Creating a taken name must not answer AlreadyExists to a stranger.
			fc, fb = e.do("POST", nsBase+ns+"/"+kind, stranger, g.create(g.existing))
			mc, mb = e.do("POST", nsBase+ns+"/"+kind, stranger, g.create("unused"))
			same(t, "create", fc, fb, mc, mb)
		})
	}
}

// An operator sees only objects waiting for the operator group; one that is not waiting answers like a missing one.
func TestRealPostgresOperatorApprovalNotWaitingEqualsMissing(t *testing.T) {
	e := newWBEnv(t)
	e.publishBinding("x", studioWL)
	for kind, existing := range map[string]string{"agentprofiles": "assistant", "workloadbindings": "x"} {
		base := nsBase + "aksel-studio/" + kind + "/"
		fc, fb := e.do("GET", base+existing+"/operatorapproval", appOpTok, "")
		mc, mb := e.do("GET", base+"does-not-exist/operatorapproval", appOpTok, "")
		fb, mb = maskName(t, fb, existing), maskName(t, mb, "does-not-exist")
		if fc != 404 || !strings.Contains(fb, `"reason":"NotFound"`) || fc != mc || fb != mb {
			t.Errorf("%s: not waiting %d %s, missing %d %s", kind, fc, fb, mc, mb)
		}
	}
}

// maskName checks that details.name echoes the requested name and blanks only that field.
func maskName(t *testing.T, body, name string) string {
	t.Helper()
	var st map[string]any
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatalf("not JSON: %s", body)
	}
	d, _ := st["details"].(map[string]any)
	if d == nil || d["name"] != name {
		t.Fatalf("details.name is not %q: %s", name, body)
	}
	d["name"] = "?"
	out, _ := json.Marshal(st)
	return string(out)
}

func TestBindingGuardWantsPersonToken(t *testing.T) {
	for _, c := range []caller{{ClientID: "app", Teams: []string{"t"}}, {Kind: "System", Teams: []string{"t"}}} {
		if err := bindingGuard(c, "t"); err == nil || err.(*statusError).code != 401 || err.(*statusError).reason != ReasonPersonTokenRequired {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
