package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The runtime contract fixtures are shared with fleet-runtime: its jobchannel test checks that the
// worker sends exactly the request fixtures and decodes the response fixtures strictly. This test
// drives the real handlers and Postgres with the request fixtures and checks the real responses
// against the response fixtures, so a field renamed on either side fails one of the two.
const runtimeContractDir = "../../testdata/runtime-contract"

// Placeholder ids in the request fixtures, swapped for the ids the real claim returned.
const (
	contractRun   = "11111111-1111-4111-8111-111111111111"
	contractLease = "22222222-2222-4222-8222-222222222222"
)

func contractFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(runtimeContractDir, name)) //nolint:gosec // fixed test path
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// jsonPaths lists every key path in a JSON object, nested objects included.
func jsonPaths(t *testing.T, body string) []string {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	var out []string
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, x := range m {
			out = append(out, prefix+k)
			if sub, ok := x.(map[string]any); ok {
				walk(prefix+k+".", sub)
			}
		}
	}
	walk("", v)
	slices.Sort(out)
	return out
}

func sameShape(t *testing.T, name, got string) {
	t.Helper()
	if g, w := jsonPaths(t, got), jsonPaths(t, contractFixture(t, name)); !slices.Equal(g, w) {
		t.Errorf("%s: real response has keys %v, fixture %v", name, g, w)
	}
}

func withIDs(body string, l Lease) string {
	return strings.NewReplacer(contractRun, l.RunUID, contractLease, l.LeaseID).Replace(body)
}

func TestRealPostgresRuntimeContractFixtures(t *testing.T) {
	e := newRunEnv(t)
	claim := func(token string) Lease {
		t.Helper()
		body := contractFixture(t, "claim.request.json")
		if token != "" {
			body = strings.Replace(body, "contract-claim-token-0001", token, 1)
		}
		rec := do(t, e.h, http.MethodPost, "/runtime/v1/claim", runtimeID, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("claim = %d %s", rec.Code, rec.Body)
		}
		sameShape(t, "claim.response.json", rec.Body.String())
		var l Lease
		if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		return l
	}

	_, run := e.queueRun("team-a", "contract", time.Hour)
	l := claim("")
	if l.RunUID != run {
		t.Fatalf("claimed %s, want %s", l.RunUID, run)
	}
	rec := do(t, e.h, http.MethodPost, "/runtime/v1/heartbeat", runtimeID, withIDs(contractFixture(t, "heartbeat.request.json"), l))
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat = %d %s", rec.Code, rec.Body)
	}
	sameShape(t, "heartbeat.response.json", rec.Body.String())
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/complete", runtimeID, withIDs(contractFixture(t, "complete.request.json"), l)); rec.Code != http.StatusNoContent {
		t.Fatalf("complete = %d %s", rec.Code, rec.Body)
	}
	if got := e.runState(run); got != "Succeeded/Completed" {
		t.Errorf("after complete: %s", got)
	}

	_, run = e.queueRun("team-a", "contract-fail", time.Hour)
	l = claim("contract-claim-token-0002")
	if rec := do(t, e.h, http.MethodPost, "/runtime/v1/fail", runtimeID, withIDs(contractFixture(t, "fail.request.json"), l)); rec.Code != http.StatusNoContent {
		t.Fatalf("fail = %d %s", rec.Code, rec.Body)
	}
	if got := e.runState(run); got != "Failed/HarnessError" {
		t.Errorf("after fail: %s", got)
	}
}
