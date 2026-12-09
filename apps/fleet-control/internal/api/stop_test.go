package api

import (
	"encoding/json"
	"regexp"
	"testing"
)

var identLike = regexp.MustCompile(`[A-Z]\d{6}|00000000-0000-4000-8000-`)

// noIdentInActor fails when any field of a looks like a NAVident or a person's oid.
func noIdentInActor(t *testing.T, a *Actor) {
	t.Helper()
	b, _ := json.Marshal(a)
	var m map[string]string
	_ = json.Unmarshal(b, &m)
	for k, v := range m {
		if identLike.MatchString(v) {
			t.Errorf("stoppedBy.%s = %q looks like an ident or oid", k, v)
		}
	}
}

func TestNoIdentInActorCatches(t *testing.T) {
	for _, a := range []*Actor{{Kind: "User", Name: "A123456"}, {Kind: "User", DisplayName: "00000000-0000-4000-8000-000000000001"}} {
		ft := &testing.T{}
		noIdentInActor(ft, a)
		if !ft.Failed() {
			t.Errorf("%+v passed", a)
		}
	}
}
