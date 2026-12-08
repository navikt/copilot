package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRealPostgresPutPreconditions(t *testing.T) {
	env := newApisEnv(t)
	env.publish("copilot", "toolbox", "C222222", "lookup")
	for _, resource := range []struct {
		collection, table string
		body              func(string) string
		version           func(string) string
	}{
		{"copilot/mcpservers", "servers", func(rv string) string { return serverJSON("copilot", "subject", rv, "lookup") },
			func(out string) string { return decodeServer(t, out).Metadata.ResourceVersion }},
		{"aksel-studio/agentprofiles", "agent_profile_resources", func(rv string) string { return profileJSON("aksel-studio", "subject", rv, "copilot/toolbox=lookup") },
			func(out string) string { return decodeProfile(t, out).Metadata.ResourceVersion }},
	} {
		t.Run(resource.table, func(t *testing.T) {
			base := nsBase + resource.collection
			actor := person("A111111")
			for _, name := range []string{"concurrent", "missing", "legacy"} {
				t.Run(name, func(t *testing.T) {
					e := &apisEnv{t: t, db: env.db, url: env.url}
					body := func(rv string) string { return strings.Replace(resource.body(rv), `"subject"`, `"`+name+`"`, 1) }
					path := base + "/" + name
					rv := resource.version(e.want(201, "POST", base, actor, body("")))
					if name == "missing" {
						e.wantReason(409, ReasonStaleResourceVersion, "PUT", path, actor, body(""))
						return
					}
					if name == "legacy" {
						ns, _, _ := strings.Cut(resource.collection, "/")
						_, err := e.db.pool.Exec(t.Context(), `UPDATE `+resource.table+` SET labels = 'null'::jsonb, annotations = '{}'::jsonb WHERE namespace = $1 AND name = $2`, ns, name)
						if err != nil {
							t.Fatal(err)
						}
						rv = resource.version(e.want(200, "GET", path, actor, ""))
						e.want(200, "PUT", path, actor, body(rv))
						e.wantReason(409, ReasonStaleResourceVersion, "PUT", path, actor, body(rv))
						return
					}
					lockNS, _, _ := strings.Cut(resource.collection, "/")
					lockTx, err := e.db.pool.Begin(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = lockTx.Rollback(t.Context()) }()
					if _, err = lockTx.Exec(t.Context(), `SELECT 1 FROM `+resource.table+` WHERE namespace = $1 AND name = $2 FOR UPDATE`, lockNS, name); err != nil {
						t.Fatal(err)
					}
					start := make(chan struct{})
					codes := make(chan int, 2)
					var puts sync.WaitGroup
					for range 2 {
						puts.Go(func() {
							<-start
							code, out := e.do("PUT", path, actor, body(rv))
							if code == 409 && !strings.Contains(out, `"reason":"StaleResourceVersion"`) {
								t.Errorf("unexpected conflict: %s", out)
							}
							codes <- code
						})
					}
					close(start)
					for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
						var waiting int
						if err = e.db.pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`).Scan(&waiting); err != nil {
							t.Fatal(err)
						}
						if waiting >= 2 {
							break
						}
						if time.Now().After(deadline) {
							t.Fatalf("only %d PUTs waited on the row lock", waiting)
						}
					}
					if err = lockTx.Commit(t.Context()); err != nil {
						t.Fatal(err)
					}
					puts.Wait()
					close(codes)
					var got []int
					for code := range codes {
						got = append(got, code)
					}
					slices.Sort(got)
					if !slices.Equal(got, []int{200, 409}) {
						t.Fatalf("PUT results = %v, want [200 409]", got)
					}
				})
			}
		})
	}
}

func TestRealPostgresServerPagination(t *testing.T) {
	env := newApisEnv(t)
	_, err := env.db.pool.Exec(t.Context(), `INSERT INTO servers (namespace, name, status)
		SELECT ns, 'server-' || lpad(i::text, 2, '0'), 'draft'
		FROM unnest(ARRAY['copilot', 'team-a', 'team-b']) AS ns CROSS JOIN generate_series(1, 60) AS i`)
	if err != nil {
		t.Fatal(err)
	}
	actor := person("A111111")
	get := func(t *testing.T, path string) ([]string, string, bool) {
		t.Helper()
		e := &apisEnv{t: t, url: env.url}
		var list struct {
			Items    []MCPServer
			Metadata *struct{ Continue string }
		}
		if err := json.Unmarshal([]byte(e.want(200, "GET", path, actor, "")), &list); err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, item := range list.Items {
			keys = append(keys, item.Metadata.Namespace+"/"+item.Metadata.Name)
		}
		if list.Metadata == nil {
			t.Fatal("list without metadata")
		}
		return keys, list.Metadata.Continue, list.Metadata.Continue != ""
	}
	ns, mine := nsBase+"team-a/mcpservers", apisPrefix+"/mcpservers"
	for _, path := range []string{ns, mine} {
		t.Run(path, func(t *testing.T) {
			first, cursor, _ := get(t, path)
			if len(first) != 50 || cursor == "" {
				t.Fatalf("default page: %d items, cursor %q", len(first), cursor)
			}
			for _, query := range []string{"limit=", "limit=0", "limit=-1", "limit=no", "limit=201", "continue=", "continue=!!", "cursor=x", "limit=%zz",
				"continue=" + cursor + "!", "continue=" + cursor + "%0A",
				"continue=" + base64.RawURLEncoding.EncodeToString([]byte(`{"ns":"team-a","name":"server-01"} {}`)),
				"continue=" + base64.RawURLEncoding.EncodeToString([]byte(`{"ns":"Team-A","name":"server-01"}`)),
				"continue=" + base64.RawURLEncoding.EncodeToString([]byte(`{"ns":"team-a","name":""}`)),
				"continue=" + base64.RawURLEncoding.EncodeToString([]byte(`{"ns":"team-a","name":"x","id":3}`)),
				"continue=" + base64.RawURLEncoding.EncodeToString([]byte(`{"id":3}`)),
				"continue=" + base64.RawURLEncoding.EncodeToString([]byte(`{"name":"server-01"}`)),
			} {
				t.Run(query, func(t *testing.T) {
					e := &apisEnv{t: t, url: env.url}
					e.wantReason(400, ReasonBadRequest, "GET", path+"?"+query, actor, "")
				})
			}
			want := 60
			if path == mine {
				want = 120
			}
			all, _, hasMetadata := get(t, path+"?limit=200")
			if len(all) != want || hasMetadata {
				t.Fatalf("limit=200: %d items, metadata present = %t", len(all), hasMetadata)
			}
		})
	}
	t.Run("namespace continuation", func(t *testing.T) {
		_, cursor, _ := get(t, ns)
		last, _, hasMetadata := get(t, ns+"?continue="+cursor)
		if len(last) != 10 || last[0] != "team-a/server-51" || last[9] != "team-a/server-60" || hasMetadata {
			t.Fatalf("last page = %v, metadata present = %t", last, hasMetadata)
		}
	})
	t.Run("cross namespace continuation", func(t *testing.T) {
		var want []string
		for _, team := range []string{"copilot", "team-a"} {
			for i := 1; i <= 60; i++ {
				want = append(want, fmt.Sprintf("%s/server-%02d", team, i))
			}
		}
		var got []string
		path := mine + "?limit=15"
		for i := 0; i < 8; i++ {
			items, cursor, hasMetadata := get(t, path)
			got = append(got, items...)
			if len(items) != 15 || (i < 7 && cursor == "") || (i == 7 && hasMetadata) {
				t.Fatalf("page %d: %d items, cursor %q, metadata present = %t", i+1, len(items), cursor, hasMetadata)
			}
			path = mine + "?limit=15&continue=" + cursor
		}
		if !slices.Equal(got, want) {
			t.Fatalf("paginated keys = %v, want %v", got, want)
		}
	})
}

func TestRealPostgresV1RequestBodyLimit(t *testing.T) {
	e := newApisEnv(t)
	path, actor := nsBase+"team-a/mcpservers", person("A111111")
	body := serverJSON("team-a", "limit", "", "lookup")
	body += strings.Repeat(" ", (1<<20)-len(body))
	e.wantReason(413, ReasonRequestTooLarge, "POST", path, actor, body+" ")
	e.want(201, "POST", path, actor, body)
}

func TestRealPostgresV1AuditRequest(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	h := e.srv.routes(testAuthz(t), adminID, apisTeams, nil)
	const actor = "A111111"
	for _, tc := range []struct {
		cluster, env, input, path, body, action string
	}{
		{"dev-gcp", "dev-gcp", "Fleet.2a_1-2", "mcpservers", serverJSON("team-a", "audit", "", "lookup"), "draft_submitted"},
		{"prod-gcp", "prod-gcp", "not valid", "agentjobs", jobJSON("team-a", "first", studioRef), "job_created"},
		{"other", "", "", "mcpservers", readServerJSON("team-a", "other", "", "", "lookup"), "draft_submitted"},
	} {
		t.Run(tc.cluster, func(t *testing.T) {
			e.srv.cluster = tc.cluster
			r := httptest.NewRequest(http.MethodPost, nsBase+"team-a/"+tc.path, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer "+person(actor))
			r.Header.Set("X-Correlation-ID", tc.input)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 201 {
				t.Fatalf("POST = %d: %s", w.Code, w.Body)
			}
			id := w.Header().Get("X-Correlation-ID")
			if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) || id == tc.input {
				t.Fatalf("unexpected response correlation ID %q", id)
			}
			var detail, oid string
			err := e.db.pool.QueryRow(t.Context(), `SELECT detail::text, actor_oid::text FROM audit_events WHERE action = $1 AND detail->>'correlationId' = $2`, tc.action, id).Scan(&detail, &oid)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(detail), &fields); err != nil {
				t.Fatal(err)
			}
			if tc.env == "" && fields["environment"] != nil || tc.env != "" && string(fields["environment"]) != fmt.Sprintf("%q", tc.env) {
				t.Fatalf("unexpected audit environment: %s", fields["environment"])
			}
			if oid != testOid(actor) || strings.Contains(detail, oid) {
				t.Fatal("actor oid must appear only in its dedicated column")
			}
		})
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	r := httptest.NewRequest(http.MethodPut, nsBase+"team-a/mcpservers/other", strings.NewReader(readServerJSON("team-a", "other", "", "", "lookup")))
	r.Header.Set("Authorization", "Bearer "+person(actor))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	id := w.Header().Get("X-Correlation-ID")
	if w.Code != 409 || id == "" || !strings.Contains(logs.String(), `"msg":"v1alpha1 write rejected"`) || !strings.Contains(logs.String(), `"correlationId":"`+id+`"`) {
		t.Fatalf("rejected PUT = %d, correlation ID %q, logs %s", w.Code, id, &logs)
	}
}

func TestRealPostgresServerPageByteBudget(t *testing.T) {
	env := newApisEnv(t)
	actor := person("A111111")
	if _, err := env.db.pool.Exec(t.Context(), `INSERT INTO servers (namespace, name, status, annotations)
		SELECT 'team-a', 'big-' || i, 'draft', jsonb_build_object('k', repeat('x', CASE WHEN i = 4 THEN 1200000 ELSE 300000 END))
		FROM generate_series(1, 5) AS i`); err != nil {
		t.Fatal(err)
	}
	var names []string
	path := nsBase + "team-a/mcpservers"
	for page := 0; page < 10; page++ {
		e := &apisEnv{t: t, url: env.url}
		raw := e.want(200, "GET", path, actor, "")
		if len(raw) > 1<<20 && strings.Count(raw, `"kind":"MCPServer"`) != 1 {
			t.Fatalf("page %d is %d bytes with several items", page, len(raw))
		}
		var list struct {
			Items    []MCPServer
			Metadata *struct{ Continue string }
		}
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Items) == 0 {
			t.Fatalf("page %d is empty", page)
		}
		for _, item := range list.Items {
			names = append(names, item.Metadata.Name)
		}
		if list.Metadata == nil || list.Metadata.Continue == "" {
			if !slices.Equal(names, []string{"big-1", "big-2", "big-3", "big-4", "big-5"}) {
				t.Fatalf("names = %v", names)
			}
			return
		}
		path = nsBase + "team-a/mcpservers?continue=" + list.Metadata.Continue
	}
	t.Fatal("no last page")
}
