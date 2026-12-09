package github

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"time"

	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"github.com/navikt/copilot/apps/copilot-api/internal/cache"
	"strings"
	"testing"
)

func TestNewGitHubClient_AcceptsLiteralNewlineEscapesInPrivateKey(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	privateKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})
	privateKeyEscaped := strings.ReplaceAll(string(privateKeyPEM), "\n", `\n`)

	client, err := New("navikt", "12345", privateKeyEscaped, "67890")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if client == nil || client.privateKey == nil {
		t.Fatal("expected initialized github client with parsed private key")
	}
}

// rewrite sends every request to srv, whatever its host.
type rewrite struct{ srv *httptest.Server }

func (rw rewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	r.URL.Scheme, r.URL.Host = "http", strings.TrimPrefix(rw.srv.URL, "http://")
	return http.DefaultTransport.RoundTrip(r)
}

func TestGetSamlNameIDByLogin(t *testing.T) {
	var answer string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer inst" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	g := &Client{httpClient: &http.Client{Transport: rewrite{srv}}, org: "navikt",
		token: "inst", tokenExpiry: time.Now().Add(time.Hour)}

	node := func(login, nameID string) string {
		return `{"data":{"organization":{"samlIdentityProvider":{"externalIdentities":{"nodes":[{"samlIdentity":{"nameId":"` + nameID + `"},"user":{"login":"` + login + `"}}]}}}}}`
	}
	for _, tc := range []struct {
		name, answer string
		status       int
		want         string
		wantErr      error
		anyErr       bool
	}{
		{"found, login case differs", node("Hans", "hans.test@nav.no"), 200, "hans.test@nav.no", nil, false},
		{"another user's identity", node("someone", "x@nav.no"), 200, "", ErrNoSAMLIdentity, false},
		{"no nodes", `{"data":{"organization":{"samlIdentityProvider":{"externalIdentities":{"nodes":[]}}}}}`, 200, "", ErrNoSAMLIdentity, false},
		{"no SAML access", `{"data":{"organization":{"samlIdentityProvider":null}}}`, 200, "", nil, true},
		{"GraphQL errors", `{"errors":[{"message":"x"}]}`, 200, "", nil, true},
		{"not 200", ``, 502, "", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer, status = tc.answer, tc.status
			got, err := g.GetSamlNameIDByLogin(t.Context(), "hans")
			switch {
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr),
				tc.anyErr && (err == nil || errors.Is(err, ErrNoSAMLIdentity)),
				!tc.anyErr && tc.wantErr == nil && (err != nil || got != tc.want):
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestIsActiveOrgMember(t *testing.T) {
	var calls int
	answers := map[string]struct {
		status int
		body   string
	}{
		"hans":    {200, `{"state":"active","role":"member","user":{"login":"Hans"}}`},
		"invited": {200, `{"state":"pending","role":"member","user":{"login":"invited"}}`},
		"swapped": {200, `{"state":"active","role":"member","user":{"login":"someone"}}`},
		"gone":    {404, `{"message":"Not Found"}`},
		"moved":   {302, ``},
		"down":    {502, ``},
		"garbage": {200, `not json`},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		login := strings.TrimPrefix(r.URL.Path, "/orgs/navikt/memberships/")
		a, ok := answers[login]
		if !ok || r.Header.Get("Authorization") != "Bearer inst" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if a.status == 302 {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(a.status)
		_, _ = w.Write([]byte(a.body))
	}))
	defer srv.Close()
	cache := cache.New(time.Minute)
	defer cache.Stop()
	g := &Client{httpClient: &http.Client{Transport: rewrite{srv}}, org: "navikt",
		token: "inst", tokenExpiry: time.Now().Add(time.Hour), memberCache: cache}

	for _, tc := range []struct {
		login  string
		want   bool
		anyErr bool
	}{
		{"hans", true, false},
		{"invited", false, false},
		{"swapped", false, false},
		{"gone", false, false},
		{"moved", false, true},
		{"down", false, true},
		{"garbage", false, true},
	} {
		got, err := g.IsActiveOrgMember(t.Context(), tc.login)
		if got != tc.want || (err != nil) != tc.anyErr {
			t.Errorf("%s: got %v, %v; want %v, err=%v", tc.login, got, err, tc.want, tc.anyErr)
		}
	}
	before := calls
	if ok, _ := g.IsActiveOrgMember(t.Context(), "HANS"); !ok || calls != before {
		t.Fatalf("cached answer not reused: ok=%v calls=%d->%d", ok, before, calls)
	}
	if _, err := g.IsActiveOrgMember(t.Context(), "down"); err == nil || calls != before+1 {
		t.Fatal("an error was cached")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := g.IsActiveOrgMember(ctx, "secretlogin"); err == nil || strings.Contains(err.Error(), "secretlogin") {
		t.Fatalf("err = %v, want an error without the login", err)
	}
}

func TestGetRepositoryContributorsPinsOwner(t *testing.T) {
	g := &Client{org: "navikt"}
	if _, err := g.GetRepositoryContributors(context.Background(), "other-org", "repo", []string{"a"}); !errors.Is(err, ErrOwnerNotAllowed) {
		t.Fatalf("err = %v, want ErrOwnerNotAllowed", err)
	}
}

func TestListCopilotSeats(t *testing.T) {
	pages := map[string]string{
		"1": `{"total_seats":2,"seats":[{"created_at":"2026-01-01T00:00:00Z","assignee":{"id":1,"login":"a"}}]}`,
		"2": `{"total_seats":2,"seats":[{"created_at":"2026-01-01T00:00:00Z","last_activity_at":"2026-11-01T00:00:00Z","assignee":{"login":"b"},"assigning_team":{"slug":"t"}}]}`,
		"3": `{"total_seats":2,"seats":[]}`,
	}
	short := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/orgs/navikt/copilot/billing/seats" || r.Method != http.MethodGet {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		page := r.URL.Query().Get("page")
		if short && page == "2" {
			page = "3"
		}
		_, _ = w.Write([]byte(pages[page]))
	}))
	defer srv.Close()
	g := &Client{httpClient: &http.Client{Transport: rewrite{srv}}, org: "navikt",
		token: "inst", tokenExpiry: time.Now().Add(time.Hour)}

	seats, err := g.ListCopilotSeats(context.Background())
	if err != nil || len(seats) != 2 || seats[1].AssigningTeam == nil || seats[1].LastActivityAt == nil || seats[0].LastActivityAt != nil || seats[0].Assignee.ID != 1 {
		t.Fatalf("seats=%+v err=%v", seats, err)
	}
	short = true
	if _, err := g.ListCopilotSeats(context.Background()); err == nil {
		t.Fatal("want error when pages do not add up to total_seats")
	}
}

func TestGetRepository(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer inst" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		switch r.URL.Path {
		case "/repos/navikt/secret":
			_, _ = w.Write([]byte(`{"id":7,"full_name":"navikt/secret","private":true,"default_branch":"main","owner":{"id":9,"login":"navikt"}}`))
		case "/repos/navikt/old":
			w.Header().Set("Location", "/repositories/7")
			w.WriteHeader(http.StatusMovedPermanently)
		case "/repositories/7": // where a renamed repo redirects; must never be followed
			_, _ = w.Write([]byte(`{"id":7,"full_name":"navikt/old","default_branch":"main","owner":{"id":9,"login":"navikt"}}`))
		case "/repos/navikt/moved-owner":
			_, _ = w.Write([]byte(`{"id":8,"full_name":"other/x","default_branch":"main","owner":{"id":3,"login":"other"}}`))
		case "/repos/navikt/flaky":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	g := &Client{httpClient: &http.Client{Transport: rewrite{srv}}, org: "navikt",
		token: "inst", tokenExpiry: time.Now().Add(time.Hour), repoCache: cache.New(time.Minute)}
	defer g.repoCache.Stop()
	ctx := context.Background()
	if _, err := g.GetRepository(ctx, "navikt", "moved-owner"); err == nil || errors.Is(err, ErrRepoNotFound) {
		t.Fatalf("owner mismatch: err = %v, want an unexpected-response error", err)
	}
	calls = 0

	r, err := g.GetRepository(ctx, "navikt", "secret")
	if err != nil || r.ID != 7 || r.OwnerID != 9 || !r.Private || r.DefaultBranch != "main" {
		t.Fatalf("GetRepository = %+v, %v", r, err)
	}
	if _, err := g.GetRepository(ctx, "NAVIKT", "Secret"); err != nil || calls != 1 {
		t.Fatalf("cache hit: err %v, GitHub calls %d, want 1", err, calls)
	}
	for _, name := range []string{"nope", "old"} {
		if _, err := g.GetRepository(ctx, "navikt", name); !errors.Is(err, ErrRepoNotFound) {
			t.Fatalf("%s: err = %v, want ErrRepoNotFound", name, err)
		}
	}
	before := calls
	if _, err := g.GetRepository(ctx, "navikt", "nope"); !errors.Is(err, ErrRepoNotFound) || calls != before {
		t.Fatalf("404 not cached: err %v, calls %d, want %d", err, calls, before)
	}
	for range 2 {
		if _, err := g.GetRepository(ctx, "navikt", "flaky"); err == nil || errors.Is(err, ErrRepoNotFound) {
			t.Fatalf("502: err = %v, want a non-404 error", err)
		}
	}
	if calls != before+2 {
		t.Fatalf("502 was cached: calls %d, want %d", calls, before+2)
	}
}

func TestGetRepositoryByID(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Path {
		case "/repositories/7":
			_, _ = w.Write([]byte(`{"id":7,"full_name":"navikt/secret","private":true,"default_branch":"main","owner":{"id":9,"login":"navikt"}}`))
		case "/repositories/8":
			_, _ = w.Write([]byte(`{"id":8,"full_name":"other/x","default_branch":"main","owner":{"id":3,"login":"other"}}`))
		case "/repositories/9":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	g := &Client{httpClient: &http.Client{Transport: rewrite{srv}}, org: "navikt",
		token: "inst", tokenExpiry: time.Now().Add(time.Hour), repoCache: cache.New(time.Minute)}
	defer g.repoCache.Stop()
	ctx := context.Background()

	r, err := g.GetRepositoryByID(ctx, "navikt", 7)
	if err != nil || r.FullName != "navikt/secret" || r.OwnerID != 9 {
		t.Fatalf("GetRepositoryByID = %+v, %v", r, err)
	}
	if _, err := g.GetRepositoryByID(ctx, "navikt", 7); err != nil || calls != 1 {
		t.Fatalf("cache hit: err %v, GitHub calls %d, want 1", err, calls)
	}
	for _, id := range []int64{8, 404} {
		if _, err := g.GetRepositoryByID(ctx, "navikt", id); !errors.Is(err, ErrRepoNotFound) {
			t.Fatalf("id %d: err = %v, want ErrRepoNotFound", id, err)
		}
	}
	before := calls
	if _, err := g.GetRepositoryByID(ctx, "navikt", 8); !errors.Is(err, ErrRepoNotFound) || calls != before {
		t.Fatalf("outside navikt not cached: err %v, calls %d, want %d", err, calls, before)
	}
	if _, err := g.GetRepositoryByID(ctx, "navikt", 404); !errors.Is(err, ErrRepoNotFound) || calls != before {
		t.Fatalf("404 not cached: err %v, calls %d, want %d", err, calls, before)
	}
	if _, err := g.GetRepositoryByID(ctx, "navikt", 9); err == nil || errors.Is(err, ErrRepoNotFound) {
		t.Fatalf("502: err = %v, want a non-404 error", err)
	}
}
