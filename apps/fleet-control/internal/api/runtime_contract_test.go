package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The runtime contract fixtures are shared with fleet-runtime: its jobchannel test checks that the
// worker sends exactly the request fixtures and decodes the response fixtures strictly into the
// values it expects. This test drives the real handlers and Postgres with the request fixtures and
// compares the real responses with the response fixtures, value by value, so a field renamed or
// retyped on either side fails one of the two.
const runtimeContractDir = "../../testdata/runtime-contract"

// Placeholder ids in the request fixtures, swapped for the ids the real claim returned.
const (
	contractRun   = "11111111-1111-4111-8111-111111111111"
	contractLease = "22222222-2222-4222-8222-222222222222"
)

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

func contractFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(runtimeContractDir, name)) //nolint:gosec // fixed test path
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func decodeObject(t *testing.T, body string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return v
}

// generated checks a value that differs per call (id, clock, ttl, session name) by kind; ids and
// names must also be the ones the test queued when want is set. A "time" must equal at when set,
// or else lie within [lo, hi]; a "ttl" must be within 5 s below ttl.
type generated struct {
	kind, want string
	at, lo, hi time.Time
	ttl        time.Duration
}

// sameAsFixture checks every generated path by kind and sets it to the fixture's value, then
// requires the whole response to equal the fixture: every key, value and JSON type.
func sameAsFixture(t *testing.T, name, body string, gen map[string]generated) {
	t.Helper()
	got, want := decodeObject(t, body), decodeObject(t, contractFixture(t, name))
	for path, g := range gen {
		gm, wm, key := got, want, path
		if i := strings.LastIndex(path, "."); i >= 0 {
			gm, _ = got[path[:i]].(map[string]any)
			wm, _ = want[path[:i]].(map[string]any)
			key = path[i+1:]
		}
		if gm == nil || wm == nil {
			t.Errorf("%s: %s missing", name, path)
			continue
		}
		v := gm[key]
		ok := false
		switch g.kind {
		case "uuid":
			s, _ := v.(string)
			ok = uuidRegex.MatchString(s) && (g.want == "" || s == g.want)
		case "name":
			ok = v == g.want
		case "hex32":
			s, _ := v.(string)
			ok = hex32.MatchString(s)
		case "time":
			s, _ := v.(string)
			at, err := time.Parse(time.RFC3339, s)
			ok = err == nil && (g.at.IsZero() || at.Equal(g.at)) && (g.lo.IsZero() || !at.Before(g.lo) && !at.After(g.hi))
		case "ttl":
			n, isNum := v.(float64)
			// the handler reports whole seconds left on the lease, so allow the request's own time
			ok = isNum && n == float64(int(n)) && n <= g.ttl.Seconds() && n >= g.ttl.Seconds()-5
		}
		if !ok {
			t.Errorf("%s: %s = %#v, want a %s %s", name, path, v, g.kind, g.want)
		}
		gm[key] = wm[key]
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: real response\n%s\ndiffers from the fixture\n%s", name, body, contractFixture(t, name))
	}
}

func withIDs(body string, l Lease) string {
	return strings.NewReplacer(contractRun, l.RunUID, contractLease, l.LeaseID).Replace(body)
}

func TestRealPostgresRuntimeContractFixtures(t *testing.T) {
	e := newRunEnv(t)
	ttl := testRuntimeAuth(t).ttl // the config newRunEnv routes the handlers with
	n := 0
	deadline := func(run string) time.Time {
		t.Helper()
		var d time.Time
		if err := e.db.pool.QueryRow(context.Background(), `SELECT deadline FROM agent_runs WHERE uid = $1`, run).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	// expiry is now + ttl, measured around the request, with slack for the database clock.
	expiry := func(before time.Time) generated {
		return generated{kind: "time", lo: before.Add(ttl - 5*time.Second), hi: time.Now().Add(ttl + 5*time.Second)}
	}
	claim := func(fixture, name, session, run string) Lease {
		t.Helper()
		n++
		body := strings.Replace(contractFixture(t, "claim.request.json"), "contract-claim-token-0001", tok(n), 1)
		before := time.Now()
		rec := do(t, e.h, http.MethodPost, "/runtime/v1/claim", runtimeID, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("claim = %d %s", rec.Code, rec.Body)
		}
		gen := map[string]generated{
			"session": {kind: "name", want: name}, "lease_id": {kind: "uuid"}, "run_uid": {kind: "uuid", want: run}, "session_uid": {kind: "uuid", want: session},
			"lease_ttl_seconds": {kind: "ttl", ttl: ttl}, "lease_expires_at": expiry(before), "deadline": {kind: "time", at: deadline(run)}, "trace_id": {kind: "hex32"},
		}
		if strings.Contains(fixture, "approve") || strings.Contains(fixture, "reject") {
			gen["resume.inputRequest"] = generated{kind: "uuid"}
		}
		sameAsFixture(t, fixture, rec.Body.String(), gen)
		var l Lease
		if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	post := func(op, fixture string, l Lease, code int) string {
		t.Helper()
		rec := do(t, e.h, http.MethodPost, "/runtime/v1/"+op, runtimeID, withIDs(contractFixture(t, fixture), l))
		if rec.Code != code {
			t.Fatalf("%s = %d %s", op, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	stored := func(run string) string {
		return e.scalar(`SELECT state || '/' || COALESCE(reason, '') || '/' || COALESCE(message, '') FROM agent_runs WHERE uid = $1`, run)
	}

	session, run := e.queueRun("team-a", "contract", time.Hour)
	l := claim("claim.response.json", "contract", session, run)
	before := time.Now()
	sameAsFixture(t, "heartbeat.response.json", post("heartbeat", "heartbeat.request.json", l, http.StatusOK),
		map[string]generated{"lease_ttl_seconds": {kind: "ttl", ttl: ttl}, "lease_expires_at": expiry(before)})
	post("complete", "complete.request.json", l, http.StatusNoContent)
	if got := stored(run); got != "Succeeded/Completed/" {
		t.Errorf("after complete: %s", got)
	}

	// The worker's own failure reasons are stored as sent. HarnessError is also the server's fallback
	// for an unknown reason, so Interrupted proves the catalogue entry, not the fallback.
	for fixture, want := range map[string]string{
		"fail.request.json":             "Failed/HarnessError/",
		"fail-interrupted.request.json": "Failed/Interrupted/stopped by shutdown",
	} {
		name := "contract-" + strings.TrimSuffix(fixture, ".request.json")
		session, run := e.queueRun("team-a", name, time.Hour)
		post("fail", fixture, claim("claim.response.json", name, session, run), http.StatusNoContent)
		if got := stored(run); got != want {
			t.Errorf("%s: stored %s, want %s", fixture, got, want)
		}
	}

	for _, decision := range []string{"Approve", "Reject"} {
		name := "contract-" + strings.ToLower(decision)
		run := e.followUp(name, TriggerDecision, decision)
		session := e.scalar(`SELECT session_uid::text FROM agent_runs WHERE uid = $1`, run)
		claim("claim-"+strings.ToLower(decision)+".response.json", name, session, run)
	}
}
