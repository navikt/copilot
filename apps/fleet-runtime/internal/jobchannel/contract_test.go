package jobchannel

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// The fixtures are fleet-control's: its TestRealPostgresRuntimeContractFixtures sends the request
// fixtures to the real handlers and checks the real responses have the response fixtures' keys.
// Here the real client must send exactly the request fixtures and decode every response fixture,
// with no unknown field, into exactly the values below, so a field renamed on either side fails one of the two tests.
const contractDir = "../../../fleet-control/testdata/runtime-contract"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(contractDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func sameJSON(t *testing.T, name string, got map[string]string) {
	t.Helper()
	var w map[string]string
	if err := json.Unmarshal(fixture(t, name), &w); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, w) {
		t.Errorf("%s: client sent %v, fixture %v", name, got, w)
	}
}

func strictDecode(t *testing.T, name string, v any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(fixture(t, name)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Errorf("%s: %v", name, err)
	}
}

func at(s string) time.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v
}

// wantLease is what a claim fixture decodes to.
func wantLease(session, trigger, message, resume string) Lease {
	l := Lease{
		Ref:             Ref{RunUID: "11111111-1111-4111-8111-111111111111", LeaseID: "22222222-2222-4222-8222-222222222222"},
		LeaseTTLSeconds: 60,
		LeaseExpiresAt:  at("2026-12-09T10:01:00Z"),
		SessionUID:      "33333333-3333-4333-8333-333333333333",
		Namespace:       "team-a",
		Session:         session,
		Trigger:         trigger,
		TraceID:         "4bf92f3577b34da6a3ce929d0e0e4736",
		Deadline:        at("2026-12-09T11:00:00Z"),
		Profile:         Profile{Namespace: "team-a", Name: "studio", Generation: 1},
		Message:         json.RawMessage(message),
	}
	if resume != "" {
		l.Resume = json.RawMessage(resume)
	}
	return l
}

var wantLeases = map[string]Lease{
	"claim.response.json": wantLease("contract", "Create", `{"text":"hei"}`, ""),
	"claim-approve.response.json": wantLease("contract-approve", "Decision", "null",
		`{"inputRequest":"44444444-4444-4444-8444-444444444444","decision":"Approve","reason":"fordi","toolCall":{"server":"copilot/dolly","route":"https://dolly.example/mcp","tool":"opprett","arguments":{"tittel":"x","tom":null}}}`),
	"claim-reject.response.json": wantLease("contract-reject", "Decision", "null",
		`{"inputRequest":"44444444-4444-4444-8444-444444444444","decision":"Reject","reason":"fordi"}`),
}

func TestContractFixtures(t *testing.T) {
	for name, want := range wantLeases {
		c, _ := server(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(fixture(t, name)) })
		got, ok, err := c.Claim(t.Context(), "contract-claim-token-0001")
		var strict Lease
		strictDecode(t, name, &strict)
		if err != nil || !ok || !reflect.DeepEqual(got, want) || !reflect.DeepEqual(strict, want) {
			t.Errorf("%s: client decoded %+v (%v %v), want %+v", name, got, ok, err, want)
		}
	}

	c, seen := server(t, func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "claim":
			_, _ = w.Write(fixture(t, "claim.response.json"))
		case "heartbeat":
			_, _ = w.Write(fixture(t, "heartbeat.response.json"))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	got, ok, err := c.Claim(t.Context(), "contract-claim-token-0001")
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	hb, err := c.Heartbeat(t.Context(), got.Ref)
	var strict HeartbeatResponse
	strictDecode(t, "heartbeat.response.json", &strict)
	wantHB := HeartbeatResponse{Command: CmdContinue, LeaseTTLSeconds: 60, LeaseExpiresAt: at("2026-12-09T10:01:00Z")}
	if err != nil || hb != wantHB || strict != wantHB {
		t.Errorf("heartbeat decoded %+v (%v), want %+v", hb, err, wantHB)
	}
	if err := c.Complete(t.Context(), got.Ref, ReasonCompleted, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Fail(t.Context(), got.Ref, ReasonHarnessError, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Fail(t.Context(), got.Ref, ReasonInterrupted, "stopped by shutdown"); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"claim", "heartbeat", "complete", "fail", "fail-interrupted"} {
		sameJSON(t, name+".request.json", seen()[i].body)
	}
}
