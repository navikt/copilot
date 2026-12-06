package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/navikt/copilot/apps/copilot-cli/internal/auth"
	"github.com/navikt/copilot/apps/copilot-cli/internal/texas"
	"github.com/navikt/copilot/apps/copilot-cli/internal/upstream"
)

const testClientID = "Iv1.test"

// testAuthenticator signs in good-token (member hans) and outsider-token (not
// a member) against a fake GitHub, copilot-api membership route and Texas.
func testAuthenticator(t *testing.T) *auth.Authenticator {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"m2m","expires_in":3600}`))
		case "/applications/" + testClientID + "/token":
			var body struct {
				AccessToken string `json:"access_token"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body.AccessToken {
			case "good-token":
				_, _ = w.Write([]byte(`{"app":{"client_id":"` + testClientID + `"},"user":{"login":"hans","id":42}}`))
			case "outsider-token":
				_, _ = w.Write([]byte(`{"app":{"client_id":"` + testClientID + `"},"user":{"login":"outsider","id":7}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		case "/internal/v1/github/org-membership":
			var body struct {
				Login string `json:"login"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			_, _ = w.Write([]byte(`{"active":` + strconv.FormatBool(body.Login == "hans") + `}`))
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	api := upstream.New("copilot-api", srv.URL, texas.New(srv.URL+"/token", "api://x"))
	return auth.New(auth.NewGitHubClient(srv.URL, testClientID, "s3cret"), "navikt", api.IsOrgMember, 5*time.Minute, rate.NewLimiter(rate.Inf, 1))
}

type seen struct{ method, path, auth, onBehalfOf, contentType, body string }

// fakeUpstream is copilot-api, copilot-survey and Texas in one server.
func fakeUpstream(t *testing.T, got *seen) (*upstream.Upstream, *upstream.Upstream) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"m2m","expires_in":3600}`))
			return
		}
		b, _ := io.ReadAll(r.Body)
		*got = seen{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-On-Behalf-Of"), r.Header.Get("Content-Type"), string(b)}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		_, _ = w.Write([]byte(`{"from":"upstream"}`))
	}))
	t.Cleanup(srv.Close)
	texas := texas.New(srv.URL+"/token", "api://x")
	return upstream.New("copilot-api", srv.URL, texas), upstream.New("copilot-survey", srv.URL, texas)
}

// Each /api/v1/* route that shipped nav-pilot binaries call reaches its
// service unchanged; signed-in ones carry the M2M token and the login.
func TestRoutesForward(t *testing.T) {
	a := testAuthenticator(t)
	var got seen
	api, surveys := fakeUpstream(t, &got)
	h := makeRouter(a, api, surveys)

	for _, tc := range []struct {
		name, method, path, token, body string
		want                            int
		upstream                        seen
	}{
		{"usage", "GET", "/api/v1/usage", "good-token", "", 200,
			seen{"GET", "/api/v1/copilot/usage/user/hans", "Bearer m2m", "hans", "", ""}},
		{"survey definitions, public", "GET", "/api/v1/surveys/active", "", "", 200,
			seen{"GET", "/api/v1/surveys/active", "", "", "", ""}},
		{"survey schema, public", "GET", "/api/v1/surveys/schema", "", "", 200,
			seen{"GET", "/api/v1/surveys/schema", "", "", "", ""}},
		{"survey answer", "POST", "/api/v1/surveys/q4-2026/responses", "good-token", `{"answers":{}}`, 201,
			seen{"POST", "/api/v1/surveys/q4-2026/responses", "Bearer m2m", "hans", "application/json", `{"answers":{}}`}},
		{"survey status", "GET", "/api/v1/surveys/q4-2026/status", "good-token", "", 200,
			seen{"GET", "/api/v1/surveys/q4-2026/status", "Bearer m2m", "hans", "", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got = seen{}
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want || rec.Body.String() != `{"from":"upstream"}` || rec.Header().Get("Cache-Control") != "public, max-age=300" {
				t.Fatalf("response %d %q %q", rec.Code, rec.Body, rec.Header().Get("Cache-Control"))
			}
			if got != tc.upstream {
				t.Fatalf("upstream saw %+v, want %+v", got, tc.upstream)
			}
		})
	}
}

// Nothing reaches a service before sign-in, and a wrong method is 405
// before the token check.
func TestRoutesRefuseBeforeForwarding(t *testing.T) {
	a := testAuthenticator(t)
	var got seen
	api, surveys := fakeUpstream(t, &got)
	h := makeRouter(a, api, surveys)
	for _, tc := range []struct {
		method, path, token string
		want                int
	}{
		{"POST", "/api/v1/surveys/q4-2026/responses", "", 401},
		{"POST", "/api/v1/surveys/q4-2026/responses", "outsider-token", 403},
		{"GET", "/api/v1/surveys/q4-2026/status", "", 401},
		{"POST", "/api/v1/surveys/q4-2026/status", "good-token", 405},
		{"GET", "/api/v1/usage", "", 401},
		{"GET", "/api/v1/budget", "", 401},
		{"GET", "/api/v1/budget", "outsider-token", 403},
		{"GET", "/api/v1/budget/raises", "", 401},
		{"GET", "/api/v1/budget/raises", "outsider-token", 403},
		{"POST", "/api/v1/budget/raises", "good-token", 405},
		{"POST", "/api/v1/usage", "", 405},
		{"GET", "/api/v1/surveys/q4-2026/responses", "good-token", 405},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want || got != (seen{}) {
			t.Fatalf("%s %s: %d, upstream saw %+v; want %d and nothing", tc.method, tc.path, rec.Code, got, tc.want)
		}
	}
}

func TestBudgetResponsesFilterUpstream(t *testing.T) {
	a := testAuthenticator(t)
	for _, tt := range []struct {
		name, path, body, want string
		upstreamCode, code     int
	}{
		{"known summary amounts", "/budget", `{"budgetAmount":300,"budgetKnown":true,"consumedAmount":42.5,"consumedKnown":true,"raisesLeft":3,"raises":[{"freeText":"private"}]}`, `{"budgetAmount":300,"consumedAmount":42.5,"raisesLeft":3}`, 200, 200},
		{"false summary flags", "/budget", `{"budgetAmount":0,"budgetKnown":false,"consumedAmount":0,"consumedKnown":false}`, `{"budgetAmount":null,"consumedAmount":null,"raisesLeft":null}`, 200, 200},
		{"absent summary flags", "/budget", `{"budgetAmount":300,"consumedAmount":42.5}`, `{"budgetAmount":null,"consumedAmount":null,"raisesLeft":null}`, 200, 200},
		{"known zero budget", "/budget", `{"budgetAmount":0,"budgetKnown":true,"consumedAmount":0,"consumedKnown":false}`, `{"budgetAmount":0,"consumedAmount":null,"raisesLeft":null}`, 200, 200},
		{"known zero consumption", "/budget", `{"budgetAmount":300,"consumedAmount":0,"consumedKnown":true}`, `{"budgetAmount":null,"consumedAmount":0,"raisesLeft":null}`, 200, 200},
		{"history", "/budget/raises", `{"freeText":"private","raises":[{"createdAt":"2026-03-04T10:00:00Z","amountUsd":150,"category":"koding","status":"applied","freeText":"private","expectedValue":"spare_tid","extra":{"freeText":"private"}},{"createdAt":"2026-01-02T10:00:00Z","amountUsd":150,"category":"testing","status":"failed"}]}`, `{"raises":[{"createdAt":"2026-03-04T10:00:00Z","amountUsd":150,"category":"koding","status":"applied"},{"createdAt":"2026-01-02T10:00:00Z","amountUsd":150,"category":"testing","status":"failed"}]}`, 200, 200},
		{"malformed history", "/budget/raises", `{"raises":[],"freeText":"private"} trailing`, "", 200, 502},
		{"unknown history codes", "/budget/raises", `{"raises":[{"category":"private category","status":"private status"}]}`, `{"raises":[{"createdAt":"0001-01-01T00:00:00Z","amountUsd":0,"category":"other","status":"unknown"}]}`, 200, 200},
		{"oversized history", "/budget/raises", `{"raises":[],"padding":"` + strings.Repeat("x", 1<<20) + `"}`, "", 200, 502},
		{"wrong field type", "/budget/raises", `{"raises":[{"createdAt":"private"}]}`, "", 200, 502},
		{"history error", "/budget/raises", `{"error":"private"}`, "", 500, 502},
		{"summary error", "/budget", `{"error":"private"}`, "", 404, 502},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/token" {
					_, _ = w.Write([]byte(`{"access_token":"m2m","expires_in":3600}`))
					return
				}
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/v1/copilot"+tt.path {
					t.Errorf("unexpected upstream route: %s %s", r.Method, r.URL.RequestURI())
				}
				if r.Header.Get("Authorization") != "Bearer m2m" || r.Header.Get("X-On-Behalf-Of") != "hans" || r.Header.Get("X-GitHub-Login") != "" {
					t.Error("upstream did not receive only the gateway's verified identity")
				}
				w.WriteHeader(tt.upstreamCode)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			api := upstream.New("copilot-api", srv.URL, texas.New(srv.URL+"/token", "api://x"))
			req := httptest.NewRequest(http.MethodGet, "/api/v1"+tt.path+"?username=kari", nil)
			req.Header.Set("Authorization", "Bearer good-token")
			req.Header.Set("X-On-Behalf-Of", "kari")
			req.Header.Set("X-GitHub-Login", "kari")
			rec := httptest.NewRecorder()
			makeRouter(a, api, api).ServeHTTP(rec, req)
			if rec.Code != tt.code || strings.Contains(rec.Body.String(), "private") || strings.Contains(rec.Body.String(), "freeText") {
				t.Fatalf("got %d %s, want %d without private data", rec.Code, rec.Body, tt.code)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			if tt.want != "" && strings.TrimSpace(rec.Body.String()) != tt.want {
				t.Errorf("got %s, want %s", rec.Body, tt.want)
			}
		})
	}
}

// A 401 from the service is copilot-cli's problem, not the caller's: it
// becomes 502, so nav-pilot keeps the answer and retries. An oversized body
// is 413, not a retryable 502.
func TestForwardErrorMapping(t *testing.T) {
	a := testAuthenticator(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"m2m","expires_in":3600}`))
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	texas := texas.New(srv.URL+"/token", "api://x")
	h := makeRouter(a, upstream.New("copilot-api", srv.URL, texas), upstream.New("copilot-survey", srv.URL, texas))

	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"answers":{}}`, 502},
		{`{"answers":"` + strings.Repeat("a", 40<<10) + `"}`, 413},
	} {
		req := httptest.NewRequest("POST", "/api/v1/surveys/q4-2026/responses", strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer good-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("body of %d bytes: %d, want %d", len(tc.body), rec.Code, tc.want)
		}
	}
}

// A downstream redirect comes back as it is (no second request), and a
// missing Content-Type stays missing.
func TestForwardPassesRedirectAsIs(t *testing.T) {
	a := testAuthenticator(t)
	followed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
		}
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	texas := texas.New(srv.URL+"/token", "api://x")
	h := makeRouter(a, upstream.New("copilot-api", srv.URL, texas), upstream.New("copilot-survey", srv.URL, texas))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/surveys/active", nil))
	if rec.Code != http.StatusFound || followed || rec.Header().Get("Content-Type") != "" {
		t.Fatalf("got %d, followed=%v, Content-Type %q; want 302, no follow, none", rec.Code, followed, rec.Header().Get("Content-Type"))
	}
}

// The survey list reaches copilot-survey as nav-pilot's, with its
// User-Agent, whatever query the caller sent.
func TestSurveyListNamesNavPilot(t *testing.T) {
	a := testAuthenticator(t)
	var query, agent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query, agent = r.URL.RawQuery, r.UserAgent()
		w.Header().Set("Vary", "User-Agent")
	}))
	t.Cleanup(srv.Close)
	up := upstream.New("copilot-survey", srv.URL, texas.New(srv.URL+"/token", "api://x"))
	req := httptest.NewRequest("GET", "/api/v1/surveys/active?client=web", nil)
	req.Header.Set("User-Agent", "nav-pilot/2026.09.29-073815-8801b8d")
	rec := httptest.NewRecorder()
	makeRouter(a, up, up).ServeHTTP(rec, req)
	if query != "client=nav-pilot" || agent != "nav-pilot/2026.09.29-073815-8801b8d" || rec.Header().Get("Vary") != "User-Agent" {
		t.Fatalf("upstream saw %q %q, Vary %q", query, agent, rec.Header().Get("Vary"))
	}
}
