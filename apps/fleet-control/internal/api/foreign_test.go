package api

import (
	"encoding/json"
	"strings"
	"testing"
)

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
