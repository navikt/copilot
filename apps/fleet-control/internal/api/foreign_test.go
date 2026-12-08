package api

import (
	"strings"
	"testing"
)

// R5: a non-member gets the same answer for another team's object as for one that does not exist,
// so nobody can probe names. NotTeamMember through a team's app (F148) is the one exception.
func TestRealPostgresForeignEqualsMissing(t *testing.T) {
	e := newWBEnv(t)
	e.srv.githubOrgID = testOrgID
	const ns = "aksel-studio"
	e.publish(ns, "x", "A111111", "search")
	e.publishBinding("x", studioWL)
	e.want(201, "POST", nsBase+ns+"/repositorybindings", person("A111111"), bindingJSON(ns, "x", 101, testOrgID))
	e.want(201, "POST", nsBase+ns+"/agentjobs", person("A111111"), jobJSON(ns, "x", `,"agentProfile":{"namespace":"`+ns+`","name":"assistant"}`))

	stranger := person("B444444")
	groups := map[string][]string{
		"mcpservers":         {"GET {}", "PUT {}", "GET {}/generations/1", "POST {}/approval", "POST {}/revocation", "POST {}/rollback", "GET {}/history"},
		"agentprofiles":      {"GET {}", "PUT {}", "GET {}/generations/1", "POST {}/approval", "POST {}/revocation", "GET {}/history"},
		"workloadbindings":   {"GET {}", "PUT {}", "POST {}/approval", "POST {}/revocation", "GET {}/history"},
		"repositorybindings": {"GET {}", "POST {}/approval", "POST {}/revocation"},
		"agentjobs":          {"GET {}", "POST {}/termination"},
	}
	for kind, routes := range groups {
		t.Run(kind, func(t *testing.T) {
			for _, rt := range routes {
				method, path, _ := strings.Cut(rt, " ")
				at := func(name string) string {
					return nsBase + ns + "/" + kind + "/" + strings.Replace(path, "{}", name, 1)
				}
				body := `{"generation":1,"mode":"Kill"}`
				existing := "x"
				if kind == "agentprofiles" {
					existing = "assistant"
				}
				fc, fb := e.do(method, at(existing), stranger, body)
				mc, mb := e.do(method, at("does-not-exist"), stranger, body)
				// details.name echoes the requested name; the rest must match. 400 is a body refused before any lookup.
				fb = strings.ReplaceAll(fb, `"name":"`+existing+`"`, `"name":"does-not-exist"`)
				if (fc != 404 && fc != 400) || fc != mc || fb != mb {
					t.Errorf("%s %s: foreign %d %s, missing %d %s", method, path, fc, fb, mc, mb)
				}
			}
			fc, fb := e.do("GET", nsBase+ns+"/"+kind, stranger, "")
			mc, mb := e.do("GET", nsBase+"no-such-team/"+kind, stranger, "")
			if fc != 404 || fc != mc || fb != mb {
				t.Errorf("list %s: foreign %d %s, missing team %d %s", kind, fc, fb, mc, mb)
			}
		})
	}
}
