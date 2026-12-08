package harnesscontract

import "testing"

func TestEventSchema(t *testing.T) {
	ok := map[string]string{
		EventTurnFinished + " completed": `{"outcome":"Completed"}`,
		EventTurnFinished + " awaiting":  `{"outcome":"AwaitingInput","inputRequest":"ir-1"}`,
		EventTurnFinished + " error":     `{"outcome":"Error","reason":"StateSaveFailed"}`,
		EventTurnFinished + " cancelled": `{"outcome":"Cancelled","reason":"TokenExpiring"}`,
		EventStateSaved:                  `{"stateVersion":1}`,
		EventMessageDelta:                `{"role":"assistant","text":"x"}`,
		EventToolCallStarted:             `{"callID":"c1","tool":"write"}`,
		EventError:                       `{"message":"boom","reason":"HarnessError"}`,
	}
	for name, data := range ok {
		typ := name
		if i := len(EventTurnFinished); len(name) > i && name[:i] == EventTurnFinished {
			typ = EventTurnFinished
		}
		if err := ValidateEvent(typ, []byte(data)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := map[string][2]string{
		"error with cancel reason": {EventTurnFinished, `{"outcome":"Error","reason":"Cancel"}`},
		"cancelled with no reason": {EventTurnFinished, `{"outcome":"Cancelled"}`},
		"awaiting without id":      {EventTurnFinished, `{"outcome":"AwaitingInput"}`},
		"completed with reason":    {EventTurnFinished, `{"outcome":"Completed","reason":"HarnessError"}`},
		"unknown outcome":          {EventTurnFinished, `{"outcome":"Done"}`},
		"extra terminal field":     {EventTurnFinished, `{"outcome":"Completed","x":1}`},
		"user role":                {EventMessageDelta, `{"role":"user","text":"x"}`},
		"unknown type":             {"run.finished", `{}`},
		"state.saved version 0":    {EventStateSaved, `{"stateVersion":0}`},
		"not json":                 {EventError, `{`},
	}
	for name, c := range bad {
		if ValidateEvent(c[0], []byte(c[1])) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestManifestSchema(t *testing.T) {
	good := `{"manifestVersion":1,"artifacts":[{"path":"a/form.json","kind":"Proposal","proposalType":"Data","mediaType":"application/json","sha256":"` + sha + `","size":3}]}`
	if err := Validate(SchemaManifest, []byte(good)); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../x", "/abs", "a/../../x", "manifest.json", `a\\b`} {
		b := `{"manifestVersion":1,"artifacts":[{"path":"` + p + `","kind":"File","mediaType":"text/plain","sha256":"` + sha + `","size":1}]}`
		if Validate(SchemaManifest, []byte(b)) == nil {
			t.Errorf("path %q accepted", p)
		}
	}
	if Validate(SchemaManifest, []byte(`{"manifestVersion":1,"artifacts":[{"path":"x","kind":"File","proposalType":"Data","mediaType":"t","sha256":"`+sha+`","size":1}]}`)) == nil {
		t.Error("proposalType on File accepted")
	}
}

const sha = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func TestTurnRequestField(t *testing.T) {
	err := Validate(SchemaTurnRequest, []byte(`{"contractVersion":1,"run":"6f1c1d2e-0000-4000-8000-000000000000","turnID":"6f1c1d2e-0000-4000-8000-000000000001","trigger":"Create","message":{"text":"x","bogus":1},"deadline":"2030-01-01T00:00:00Z","mcpUntil":null}`))
	ve, ok := err.(*ValidationError)
	if !ok || ve.Field == "" || ve.Field == "body" {
		t.Fatalf("got %v, want a named field", err)
	}
}
