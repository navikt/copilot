package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	const secretToken = "super-secret-bearer-token-do-not-leak"

	type capturedPUT struct {
		path           string
		auth           string
		origin         string
		idempotencyKey string
		body           map[string]any
	}

	cases := []struct {
		name           string
		route          routeSpec
		existingSpec   map[string]any
		apply          bool
		wantPutCount   int
		wantOutContain []string
	}{
		{
			name:  "route with class is skipped with no PUT",
			route: routeSpec{team: "copilot", name: "onboarding", class: "Intern"},
			existingSpec: map[string]any{
				"dataCategory": "Intern",
				"upstream":     map[string]any{"url": "https://onboarding.intern.nav.no"},
				"allowedTools": []any{"search"},
			},
			apply:        true,
			wantPutCount: 0,
			wantOutContain: []string{
				"dev copilot/onboarding: skip: already Intern",
				"summary: set=0 skipped=1 missing=0 failed=0",
			},
		},
		{
			name:  "route without class in dry run prints diff and sends no PUT",
			route: routeSpec{team: "copilot", name: "kodeverk", class: "Aapen"},
			existingSpec: map[string]any{
				"upstream":     map[string]any{"url": "https://kodeverk.intern.nav.no"},
				"allowedTools": []any{"lookup", "list"},
				"readme":       "Kodeverk MCP",
			},
			apply:        false,
			wantPutCount: 0,
			wantOutContain: []string{
				"dev copilot/kodeverk: dataCategory: (none) -> Aapen",
				"summary: set=0 skipped=0 missing=0 failed=0",
			},
		},
		{
			name:  "route without class with apply sends one PUT preserving spec",
			route: routeSpec{team: "copilot", name: "kodeverk", class: "Aapen"},
			existingSpec: map[string]any{
				"upstream":     map[string]any{"url": "https://kodeverk.intern.nav.no"},
				"allowedTools": []any{"lookup", "list"},
				"readme":       "Kodeverk MCP",
			},
			apply:        true,
			wantPutCount: 1,
			wantOutContain: []string{
				"dev copilot/kodeverk: dataCategory: (none) -> Aapen",
				"dev copilot/kodeverk: published",
				"summary: set=1 skipped=0 missing=0 failed=0",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var puts []capturedPUT

			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+secretToken {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}

				switch r.Method {
				case http.MethodGet:
					resp := map[string]any{
						"items": []any{
							map[string]any{
								"environment": "dev-gcp",
								"data": map[string]any{
									"team":         tc.route.team,
									"name":         tc.route.name,
									"spec":         tc.existingSpec,
									"status":       map[string]any{},
									"precondition": "handle-123",
								},
							},
						},
						"results":  []any{map[string]any{"state": "ok"}},
						"complete": true,
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(resp)

				case http.MethodPut:
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode PUT body: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					puts = append(puts, capturedPUT{
						path:           r.URL.Path,
						auth:           r.Header.Get("Authorization"),
						origin:         r.Header.Get("Origin"),
						idempotencyKey: r.Header.Get("Idempotency-Key"),
						body:           body,
					})
					resp := map[string]any{
						"items": []any{
							map[string]any{
								"environment": "dev-gcp",
								"data": map[string]any{
									"team":   tc.route.team,
									"name":   tc.route.name,
									"spec":   body["spec"],
									"status": map[string]any{"publishedGeneration": 3},
								},
							},
						},
						"results":  []any{map[string]any{"state": "ok"}},
						"complete": true,
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(resp)

				default:
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			}))
			defer srv.Close()

			var out bytes.Buffer
			cfg := config{
				env:     "dev",
				baseURL: srv.URL,
				v1Env:   "dev-gcp",
				token:   secretToken,
				routes:  []routeSpec{tc.route},
				apply:   tc.apply,
				client:  srv.Client(),
			}

			if err := run(context.Background(), cfg, &out); err != nil {
				t.Fatalf("run returned error: %v\noutput:\n%s", err, out.String())
			}

			output := out.String()
			if strings.Contains(output, secretToken) {
				t.Fatalf("token leaked in output:\n%s", output)
			}
			for _, want := range tc.wantOutContain {
				if !strings.Contains(output, want) {
					t.Errorf("output missing %q\ngot:\n%s", want, output)
				}
			}

			if len(puts) != tc.wantPutCount {
				t.Fatalf("PUT count = %d, want %d", len(puts), tc.wantPutCount)
			}
			if tc.wantPutCount == 1 {
				got := puts[0]
				wantPath := "/api/fleet/v1/mcpservers/" + tc.route.team + "/" + tc.route.name
				if got.path != wantPath {
					t.Errorf("PUT path = %q, want %q", got.path, wantPath)
				}
				if got.origin != srv.URL {
					t.Errorf("Origin = %q, want %q", got.origin, srv.URL)
				}
				wantKey := "klasse-3127-dev-" + tc.route.team + "-" + tc.route.name + "-" + tc.route.class + "-"
				if !strings.HasPrefix(got.idempotencyKey, wantKey) || len(got.idempotencyKey) != len(wantKey)+16 {
					t.Errorf("Idempotency-Key = %q, want %q", got.idempotencyKey, wantKey)
				}
				if got.body["environment"] != "dev-gcp" {
					t.Errorf("environment = %v, want dev-gcp", got.body["environment"])
				}
				if got.body["precondition"] != "handle-123" {
					t.Errorf("precondition = %v, want handle-123", got.body["precondition"])
				}
				gotSpec, ok := got.body["spec"].(map[string]any)
				if !ok {
					t.Fatalf("PUT spec is not an object: %T", got.body["spec"])
				}
				wantSpec := map[string]any{
					"dataCategory": tc.route.class,
					"upstream":     map[string]any{"url": "https://kodeverk.intern.nav.no"},
					"allowedTools": []any{"lookup", "list"},
					"readme":       "Kodeverk MCP",
				}
				if !reflect.DeepEqual(gotSpec, wantSpec) {
					t.Errorf("PUT spec = %#v, want %#v", gotSpec, wantSpec)
				}
			}
		})
	}
}

func TestClientUsesHTTP1(t *testing.T) {
	var proto int
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		proto = r.ProtoMajor
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	client := newHTTPClient()
	client.Transport.(*http.Transport).TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if proto != 1 {
		t.Errorf("request used HTTP/%d, want HTTP/1.1", proto)
	}
}
