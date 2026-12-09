package jobchannel

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// The fixtures are fleet-control's: its TestRealPostgresRuntimeContractFixtures sends the request
// fixtures to the real handlers and checks the real responses have the response fixtures' keys.
// Here the real client must send exactly the request fixtures and decode the response fixtures
// with no unknown field, so a field renamed on either side fails one of the two tests.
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

func TestContractFixtures(t *testing.T) {
	var l Lease
	strictDecode(t, "claim.response.json", &l)
	var hb HeartbeatResponse
	strictDecode(t, "heartbeat.response.json", &hb)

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
	if got.RunUID == "" || got.LeaseID == "" || got.SessionUID == "" || got.LeaseTTLSeconds == 0 || got.Profile.Name == "" {
		t.Errorf("claim decoded to %+v", got)
	}
	if _, err := c.Heartbeat(t.Context(), got.Ref); err != nil {
		t.Fatal(err)
	}
	if err := c.Complete(t.Context(), got.Ref, ReasonCompleted, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Fail(t.Context(), got.Ref, ReasonHarnessError, ""); err != nil {
		t.Fatal(err)
	}
	for i, op := range []string{"claim", "heartbeat", "complete", "fail"} {
		sameJSON(t, op+".request.json", seen()[i].body)
	}
}
