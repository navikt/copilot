package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// dbFingerprint is an md5 of every row of every table in the test schema, so
// any insert, update or delete a dry run makes shows up.
func dbFingerprint(t *testing.T, e *apisEnv) map[string]string {
	t.Helper()
	ctx := context.Background()
	rows, err := e.db.pool.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = current_schema()`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	rows.Close()
	if len(tables) < 10 {
		t.Fatalf("only %d tables: the fingerprint would miss writes", len(tables))
	}
	out := map[string]string{}
	for _, tb := range tables {
		var h *string
		if err := e.db.pool.QueryRow(ctx, `SELECT md5(string_agg(t::text, '|' ORDER BY t::text)) FROM "`+tb+`" t`).Scan(&h); err != nil {
			t.Fatal(err)
		}
		out[tb] = deref(h)
	}
	return out
}

type dryAnswer struct {
	code      int
	body      map[string]any
	approval  string
	approvals string
	raw       string
}

func (e *apisEnv) dryDo(method, path, tok, body string) dryAnswer {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.url+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // httptest server URL
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return dryAnswer{resp.StatusCode, stripVolatile(m), resp.Header.Get("Fleet-Requires-Approval"), resp.Header.Get("Fleet-Approvals"), string(raw)}
}

// stripVolatile drops what differs between two writes of the same content: the uid, timestamps
// and resourceVersion (fleet_resource_version is a sequence, and a rollback does not return values).
func stripVolatile(m map[string]any) map[string]any {
	for k, v := range m {
		switch {
		case k == "uid" || k == "resourceVersion" || strings.HasSuffix(k, "At") || strings.HasSuffix(k, "Timestamp") || k == "lastTransitionTime":
			delete(m, k)
		case k == "message" && m["kind"] == "Status":
		default:
			switch x := v.(type) {
			case map[string]any:
				stripVolatile(x)
			case []any:
				for _, i := range x {
					if im, ok := i.(map[string]any); ok {
						stripVolatile(im)
					}
				}
			}
		}
	}
	return m
}

// TestRealPostgresDryRunMatchesRealWrite: for each resource, a dry run gives
// the same status, object and approval headers as the real write that
// follows it, and leaves every table unchanged.
func TestRealPostgresDryRunMatchesRealWrite(t *testing.T) {
	e := newWBEnv(t)
	e.srv.githubOrgID = testOrgID
	a1 := person("A111111")
	apBase := nsBase + "aksel-studio/agentprofiles"
	srvBase := nsBase + "team-a/mcpservers"
	rbBase := nsBase + "team-a/repositorybindings"

	type tc struct {
		name, method, path, tok string
		body                    func() string
	}
	rvOf := func(path string) string {
		var m struct{ Metadata ObjectMeta }
		_ = json.Unmarshal([]byte(e.want(200, "GET", path, a1, "")), &m)
		return m.Metadata.ResourceVersion
	}
	pub := e.publish("team-a", "pub", "A111111", "t1", "t2")
	// Spy on the Slack seam from here: a notice from a dry run calls wg.Done with nothing
	// added and panics; the one real notice (narrowing) is counted at the end.
	f := &fakeSlack{code: 200}
	n, wg := f.start(t)
	e.srv.notifier = n
	commits := dryRunCommits.Load()
	cases := []tc{
		{"server create", "POST", srvBase, a1, func() string { return serverJSON("team-a", "svc", "", "t1") }},
		{"server update awaiting approval", "PUT", srvBase + "/svc", a1, func() string { return serverJSON("team-a", "svc", rvOf(srvBase+"/svc"), "t1", "t2") }},
		{"server narrowing publishes", "PUT", srvBase + "/pub", a1, func() string { return serverJSON("team-a", "pub", pub.Metadata.ResourceVersion, "t1") }},
		{"server create conflict", "POST", srvBase, a1, func() string { return serverJSON("team-a", "svc", "", "t1") }},
		{"server stale resourceVersion", "PUT", srvBase + "/svc", a1, func() string { return serverJSON("team-a", "svc", "1", "t3") }},
		{"server other team", "POST", srvBase, person("B444444"), func() string { return serverJSON("team-a", "x", "", "t1") }},
		{"profile create", "POST", apBase, a1, func() string { return profileJSON("aksel-studio", "dry", "", "team-a/pub=t1") }},
		{"profile update", "PUT", apBase + "/dry", a1, func() string {
			return strings.Replace(profileJSON("aksel-studio", "dry", rvOf(apBase+"/dry"), "team-a/pub=t1"), `"maxInFlight":4`, `"maxInFlight":3`, 1)
		}},
		{"profile other team", "POST", apBase, person("B444444"), func() string { return profileJSON("aksel-studio", "y", "", "team-a/pub=t1") }},
		{"binding create", "POST", wbBase, a1, func() string { return wbJSON("dry", "", "assistant", studioWL) }},
		{"binding update", "PUT", wbBase + "/dry", a1, func() string {
			return wbJSON("dry", rvOf(wbBase+"/dry"), "assistant", studioWL, "dev-gcp:aksel-studio:twin-api")
		}},
		{"binding unknown profile", "POST", wbBase, a1, func() string { return wbJSON("z", "", "nope", studioWL) }},
		{"repository binding create", "POST", rbBase, a1, func() string { return bindingJSON("team-a", "app", 101, testOrgID) }},
		{"repository binding already bound", "POST", rbBase, a1, func() string { return bindingJSON("team-a", "app2", 101, testOrgID) }},
	}
	covered := map[string]bool{}
	for _, c := range cases {
		body := c.body()
		before := dbFingerprint(t, e)
		dry := e.dryDo(c.method, c.path+"?dryRun=All", c.tok, body)
		after := dbFingerprint(t, e)
		for tb := range before {
			if before[tb] != after[tb] {
				t.Fatalf("%s: the dry run changed table %s", c.name, tb)
			}
		}
		if c.name == "server narrowing publishes" {
			wg.Add(1)
		}
		wrote := e.dryDo(c.method, c.path, c.tok, body)
		// #3816: write answers, dry or real, hold no ident or oid either.
		// The uid is random hex and can look like an ident (e537872e).
		noUID := regexp.MustCompile(`"uid":"[^"]*"`)
		checkActors(t, c.name+" (dryRun)", noUID.ReplaceAllString(dry.raw, ""))
		checkActors(t, c.name, noUID.ReplaceAllString(wrote.raw, ""))
		covered[c.method+" "+regexp.MustCompile(`namespaces/[^/]+/([a-z]+)(/[^/]+)?$`).ReplaceAllStringFunc(c.path, func(m string) string {
			parts := strings.Split(m, "/")
			out := "namespaces/{namespace}/" + parts[2]
			if len(parts) > 3 {
				out += "/{name}"
			}
			return out
		})] = true
		if dry.code != wrote.code || dry.approval != wrote.approval || dry.approvals != wrote.approvals || !reflect.DeepEqual(dry.body, wrote.body) {
			t.Fatalf("%s: dry run differs from the real write:\ndry  %d %s %q %v\nreal %d %s %q %v", c.name,
				dry.code, dry.approval, dry.approvals, dry.body, wrote.code, wrote.approval, wrote.approvals, wrote.body)
		}
		if wrote.code < 300 && wrote.approval == "" {
			t.Fatalf("%s: no Fleet-Requires-Approval header", c.name)
		}
		t.Logf("%s: %d approval=%s %s", c.name, wrote.code, wrote.approval, wrote.approvals)
	}
	wg.Wait()
	f.mu.Lock()
	if len(f.texts) != 1 {
		t.Errorf("want only the real narrowing notice, got %q", f.texts)
	}
	f.mu.Unlock()
	if got := dryRunCommits.Load() - commits; got != 0 {
		t.Errorf("the dry-run transaction was committed %d times", got)
	}
	for pattern := range dryRunnable {
		if !covered[pattern] {
			t.Errorf("%s has no case here", pattern)
		}
	}
}

func TestRealPostgresDryRunRefusals(t *testing.T) {
	e := newApisEnv(t)
	a1 := person("A111111")
	srvBase := nsBase + "team-a/mcpservers"
	pub := e.publish("team-a", "svc", "A111111", "t1")
	before := dbFingerprint(t, e)
	for _, path := range []string{
		srvBase + "?dryRun=all",
		srvBase + "?dryRun=",
		srvBase + "?dryRun=All&dryRun=All",
		srvBase + "/svc/revocation?dryRun=All",
		srvBase + "?dryrun=All",
		srvBase + "?dry%52un=all",
		srvBase + "?dryRun=All;x=1",
	} {
		body := serverJSON("team-a", "new", "", "t1")
		if strings.Contains(path, "revocation") {
			body = `{"reason":"x"}`
		}
		e.wantReason(http.StatusBadRequest, ReasonBadRequest, "POST", path, a1, body)
	}
	e.wantReason(http.StatusBadRequest, ReasonBadRequest, "GET", srvBase+"/svc?dryRun=All", a1, "")
	// Routes outside apisFor refuse it too, before they run.
	e.wantReason(http.StatusBadRequest, ReasonBadRequest, "POST", nsBase+"team-a/agentprofiles/x/operatorapproval?dryRun=All", appOpTok, `{}`)
	e.want(http.StatusRequestEntityTooLarge, "POST", srvBase+"?dryRun=All", a1, `{"x":"`+strings.Repeat("a", 1<<20)+`"}`)
	after := dbFingerprint(t, e)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("a refused dry run changed the database")
	}
	if m := decodeServer(t, e.want(200, "GET", srvBase+"/svc", a1, "")); m.Status.PublishedGeneration != pub.Status.PublishedGeneration || m.Metadata.ResourceVersion != pub.Metadata.ResourceVersion {
		t.Fatalf("server changed: %+v", m)
	}
}

// A dry run that publishes at once sends no Slack notice; the real write does.
func TestRealPostgresDryRunNoNotice(t *testing.T) {
	e := newApisEnv(t)
	f := &fakeSlack{code: 200}
	n, wg := f.start(t)
	wg.Add(1)
	e.srv.notifier = n
	pub := e.publish("team-a", "svc", "A111111", "t1", "t2")
	wg.Wait()
	body := serverJSON("team-a", "svc", pub.Metadata.ResourceVersion, "t1")
	if a := e.dryDo("PUT", nsBase+"team-a/mcpservers/svc?dryRun=All", person("A111111"), body); a.code != 200 || a.approval != "false" {
		t.Fatalf("dry narrowing: %+v", a)
	}
	wg.Add(1)
	e.want(200, "PUT", nsBase+"team-a/mcpservers/svc", person("A111111"), body)
	wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.texts) != 2 {
		t.Fatalf("want 2 notices (publish, real narrowing), got %q", f.texts)
	}
}

// Idempotency-Key under dryRun stores nothing: the same key then does the real write.
func TestRealPostgresDryRunIdempotencyKey(t *testing.T) {
	e := newApisEnv(t)
	body := serverJSON("team-a", "svc", "", "t1")
	do := func(path string) int {
		req, _ := http.NewRequest("POST", e.url+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+person("A111111"))
		req.Header.Set("Idempotency-Key", "11111111-1111-4111-8111-111111111111")
		resp, err := http.DefaultClient.Do(req) //nolint:gosec // httptest server URL
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.Header.Get("Idempotency-Replayed") != "" {
			t.Fatalf("%s replayed", path)
		}
		return resp.StatusCode
	}
	if c := do(nsBase + "team-a/mcpservers?dryRun=All"); c != 201 {
		t.Fatalf("dry: %d", c)
	}
	if c := do(nsBase + "team-a/mcpservers"); c != 201 {
		t.Fatalf("real: %d", c)
	}
}

// A panic inside the handler under dryRun leaves every table as it was, and
// frees the row locks: the real write right after it goes through.
func TestRealPostgresDryRunPanicRollsBack(t *testing.T) {
	e := newApisEnv(t)
	pub := e.publish("team-a", "svc", "A111111", "t1", "t2")
	body := serverJSON("team-a", "svc", pub.Metadata.ResourceVersion, "t1")
	before := dbFingerprint(t, e)
	routesFitPause = func() { panic("test panic in the dry-run handler") }
	req, _ := http.NewRequest("PUT", e.url+nsBase+"team-a/mcpservers/svc?dryRun=All", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+person("A111111"))
	if resp, err := http.DefaultClient.Do(req); err == nil { //nolint:gosec // httptest server URL
		_ = resp.Body.Close()
		t.Fatalf("the panic did not reach the handler: %d", resp.StatusCode)
	}
	routesFitPause = nil
	if after := dbFingerprint(t, e); !reflect.DeepEqual(before, after) {
		t.Fatal("a panicking dry run changed the database")
	}
	e.want(200, "PUT", nsBase+"team-a/mcpservers/svc", person("A111111"), body)
}
