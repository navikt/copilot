package copilot

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/navikt/copilot/apps/copilot-api/internal/auth"

	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

// mockGitHubClient implements GitHubAPI for testing
type mockGitHubClient struct {
	billing         *github.CopilotBilling
	billingErr      error
	seat            *github.CopilotSeat
	seatErr         error
	assignResult    *github.AssignResult
	assignErr       error
	unassignResult  *github.UnassignResult
	unassignErr     error
	samlUsername    string
	samlErr         error
	premiumUsage    *github.PremiumRequestUsage
	premiumErr      error
	contributors    []github.Contributor
	contributorsErr error
	repo            *github.Repository
	repoErr         error
	repoCalls       []string
}

func (m *mockGitHubClient) GetRepositoryByID(_ context.Context, owner string, id int64) (*github.Repository, error) {
	m.repoCalls = append(m.repoCalls, owner+"#"+strconv.FormatInt(id, 10))
	return m.repo, m.repoErr
}

func (m *mockGitHubClient) GetRepository(_ context.Context, owner, name string) (*github.Repository, error) {
	m.repoCalls = append(m.repoCalls, owner+"/"+name)
	return m.repo, m.repoErr
}

func (m *mockGitHubClient) GetCopilotBilling(_ context.Context) (*github.CopilotBilling, error) {
	return m.billing, m.billingErr
}

func (m *mockGitHubClient) GetCopilotSeat(_ context.Context, _ string) (*github.CopilotSeat, error) {
	return m.seat, m.seatErr
}

func (m *mockGitHubClient) AssignUserToCopilot(_ context.Context, _ string) (*github.AssignResult, error) {
	return m.assignResult, m.assignErr
}

func (m *mockGitHubClient) UnassignUserFromCopilot(_ context.Context, _ string) (*github.UnassignResult, error) {
	return m.unassignResult, m.unassignErr
}

func (m *mockGitHubClient) GetUsernameBySamlIdentity(_ context.Context, _ string) (string, error) {
	return m.samlUsername, m.samlErr
}

func (m *mockGitHubClient) GetPremiumRequestUsage(_ context.Context, _ string, _ int, _ int) (*github.PremiumRequestUsage, error) {
	return m.premiumUsage, m.premiumErr
}

func (m *mockGitHubClient) GetRepositoryContributors(_ context.Context, _ string, _ string, _ []string) ([]github.Contributor, error) {
	return m.contributors, m.contributorsErr
}

// userContext injects a User into the request context (test helper)
func userContext(req *http.Request, u *auth.User) *http.Request {
	return req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, u))
}

// identityContext injects a ResolvedIdentity into the request context (test
// helper), simulating what IdentityMiddleware would have set for an
// already-authenticated, already-identity-resolved request.
func identityContext(req *http.Request, githubUsername string) *http.Request {
	identity := &auth.ResolvedIdentity{GitHubUsername: githubUsername, Source: "test"}
	return req.WithContext(context.WithValue(req.Context(), auth.ResolvedIdentityContextKey, identity))
}

func TestIsValidGitHubUsername(t *testing.T) {
	valid := []string{"octocat", "nav-it", "a", "user123", "A-B-C"}
	invalid := []string{"", "-leading", "trailing-", "inv@lid", strings.Repeat("a", 40), "has/slash"}

	for _, u := range valid {
		if !auth.IsValidGitHubUsername(u) {
			t.Errorf("expected %q to be valid", u)
		}
	}
	for _, u := range invalid {
		if auth.IsValidGitHubUsername(u) {
			t.Errorf("expected %q to be invalid", u)
		}
	}
}

func TestHandleBilling(t *testing.T) {
	t.Run("returns billing data on success", func(t *testing.T) {
		mock := &mockGitHubClient{billing: &github.CopilotBilling{}}
		mock.billing.SeatBreakdown.Total = 100
		h := NewGitHubHandlers(mock)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/billing", nil)
		rec := httptest.NewRecorder()
		h.HandleBilling(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("status: got %d, want 200", rec.Code)
		}
	})

	t.Run("returns 500 on error", func(t *testing.T) {
		mock := &mockGitHubClient{billingErr: errors.New("github error")}
		h := NewGitHubHandlers(mock)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/billing", nil)
		rec := httptest.NewRecorder()
		h.HandleBilling(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Errorf("status: got %d, want 500", rec.Code)
		}
	})
}

func TestHandleGetSeat(t *testing.T) {
	tests := []struct {
		name             string
		username         string
		seat             *github.CopilotSeat
		seatErr          error
		resolvedUsername string
		skipIdentity     bool
		wantStatus       int
	}{
		{
			name:             "returns seat for valid user",
			username:         "octocat",
			seat:             &github.CopilotSeat{PlanType: "business"},
			resolvedUsername: "octocat",
			wantStatus:       http.StatusOK,
		},
		{
			name:             "returns 404 when seat not found",
			username:         "octocat",
			seat:             nil,
			resolvedUsername: "octocat",
			wantStatus:       http.StatusNotFound,
		},
		{
			name:       "rejects invalid username",
			username:   "inv@lid",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:             "returns 500 on backend error",
			username:         "octocat",
			seatErr:          errors.New("github down"),
			resolvedUsername: "octocat",
			wantStatus:       http.StatusInternalServerError,
		},
		{
			name:             "denies access to other user seat",
			username:         "other-user",
			resolvedUsername: "octocat",
			wantStatus:       http.StatusForbidden,
		},
		{
			name:         "rejects request with no resolved identity",
			username:     "octocat",
			skipIdentity: true,
			wantStatus:   http.StatusUnauthorized,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockGitHubClient{seat: tc.seat, seatErr: tc.seatErr}
			h := NewGitHubHandlers(mock)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/seats/"+tc.username, nil)
			req.SetPathValue("username", tc.username)
			if !tc.skipIdentity && tc.resolvedUsername != "" {
				req = identityContext(req, tc.resolvedUsername)
			}
			rec := httptest.NewRecorder()
			h.HandleGetSeat(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("status: got %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

func TestHandleAssignSeat(t *testing.T) {
	t.Run("returns 403 when the only group is the admin group", func(t *testing.T) {
		t.Setenv(auth.AdminGroupEnv, "admin")
		h := NewGitHubHandlers(&mockGitHubClient{assignResult: &github.AssignResult{SeatsCreated: 1}})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/copilot/seats", strings.NewReader(`{"username":"octocat"}`))
		req = identityContext(req, "octocat")
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Groups: []string{"admin"}}))
		rec := httptest.NewRecorder()
		h.HandleAssignSeat(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("status: got %d, want 403", rec.Code)
		}
	})

	t.Run("assigns seat when username matches resolved identity", func(t *testing.T) {
		mock := &mockGitHubClient{
			assignResult: &github.AssignResult{SeatsCreated: 1},
		}
		h := NewGitHubHandlers(mock)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/copilot/seats",
			strings.NewReader(`{"username":"octocat"}`))
		req = identityContext(req, "octocat")
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Groups: []string{"g"}}))
		rec := httptest.NewRecorder()
		h.HandleAssignSeat(rec, req)

		if rec.Code != http.StatusCreated {
			t.Errorf("status: got %d, want 201", rec.Code)
		}
	})

	t.Run("rejects caller with no allowed group", func(t *testing.T) {
		mock := &mockGitHubClient{assignResult: &github.AssignResult{SeatsCreated: 1}}
		h := NewGitHubHandlers(mock)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/copilot/seats",
			strings.NewReader(`{"username":"octocat"}`))
		req = identityContext(req, "octocat")
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{}))
		rec := httptest.NewRecorder()
		h.HandleAssignSeat(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Errorf("status: got %d, want 403", rec.Code)
		}
	})

	t.Run("rejects request with no resolved identity", func(t *testing.T) {
		h := NewGitHubHandlers(&mockGitHubClient{})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/copilot/seats",
			strings.NewReader(`{"username":"octocat"}`))
		rec := httptest.NewRecorder()
		h.HandleAssignSeat(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("status: got %d, want 401", rec.Code)
		}
	})

	t.Run("rejects invalid username in body", func(t *testing.T) {
		h := NewGitHubHandlers(&mockGitHubClient{})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/copilot/seats",
			strings.NewReader(`{"username":"inv@lid"}`))
		req = identityContext(req, "inv@lid")
		rec := httptest.NewRecorder()
		h.HandleAssignSeat(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Errorf("status: got %d, want 400", rec.Code)
		}
	})

	t.Run("rejects malformed JSON", func(t *testing.T) {
		h := NewGitHubHandlers(&mockGitHubClient{})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/copilot/seats",
			strings.NewReader(`not-json`))
		req = identityContext(req, "octocat")
		rec := httptest.NewRecorder()
		h.HandleAssignSeat(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Errorf("status: got %d, want 400", rec.Code)
		}
	})

	t.Run("returns 403 when username does not match resolved identity", func(t *testing.T) {
		mock := &mockGitHubClient{}
		h := NewGitHubHandlers(mock)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/copilot/seats",
			strings.NewReader(`{"username":"octocat"}`))
		req = identityContext(req, "other-user")
		rec := httptest.NewRecorder()
		h.HandleAssignSeat(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Errorf("status: got %d, want 403", rec.Code)
		}
	})
}

func TestHandleUnassignSeat(t *testing.T) {
	t.Run("unassigns seat when username matches resolved identity", func(t *testing.T) {
		mock := &mockGitHubClient{
			unassignResult: &github.UnassignResult{SeatsCancelled: 1},
		}
		h := NewGitHubHandlers(mock)

		req := httptest.NewRequest(http.MethodDelete, "/api/v1/copilot/seats/octocat", nil)
		req.SetPathValue("username", "octocat")
		req = identityContext(req, "octocat")
		rec := httptest.NewRecorder()
		h.HandleUnassignSeat(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("status: got %d, want 200", rec.Code)
		}
	})

	t.Run("rejects request with no resolved identity", func(t *testing.T) {
		h := NewGitHubHandlers(&mockGitHubClient{})
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/copilot/seats/octocat", nil)
		req.SetPathValue("username", "octocat")
		rec := httptest.NewRecorder()
		h.HandleUnassignSeat(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("status: got %d, want 401", rec.Code)
		}
	})

	t.Run("rejects invalid username in path", func(t *testing.T) {
		h := NewGitHubHandlers(&mockGitHubClient{})
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/copilot/seats/inv@lid", nil)
		req.SetPathValue("username", "inv@lid")
		req = identityContext(req, "inv@lid")
		rec := httptest.NewRecorder()
		h.HandleUnassignSeat(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Errorf("status: got %d, want 400", rec.Code)
		}
	})

	t.Run("returns 403 when username does not match resolved identity", func(t *testing.T) {
		mock := &mockGitHubClient{}
		h := NewGitHubHandlers(mock)

		req := httptest.NewRequest(http.MethodDelete, "/api/v1/copilot/seats/octocat", nil)
		req.SetPathValue("username", "octocat")
		req = identityContext(req, "other-user")
		rec := httptest.NewRecorder()
		h.HandleUnassignSeat(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Errorf("status: got %d, want 403", rec.Code)
		}
	})
}

func TestHandleGetUsernameBySAML(t *testing.T) {
	tests := []struct {
		name         string
		identity     string
		actorEmail   string
		mockUsername string
		mockErr      error
		wantStatus   int
	}{
		{
			name:         "returns username for known identity",
			identity:     "user@nav.no",
			actorEmail:   "user@nav.no",
			mockUsername: "octocat",
			wantStatus:   http.StatusOK,
		},
		{
			name:       "returns null username for unknown identity",
			identity:   "unknown@nav.no",
			actorEmail: "unknown@nav.no",
			wantStatus: http.StatusOK,
		},
		{
			name:       "rejects empty identity",
			identity:   "",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "rejects identity with slash",
			identity:   "user/name@nav.no",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "returns 500 on backend error",
			identity:   "user@nav.no",
			actorEmail: "user@nav.no",
			mockErr:    errors.New("github error"),
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:       "denies lookup of other user identity",
			identity:   "other@nav.no",
			actorEmail: "me@nav.no",
			wantStatus: http.StatusForbidden,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockGitHubClient{samlUsername: tc.mockUsername, samlErr: tc.mockErr}
			h := NewGitHubHandlers(mock)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/saml/"+tc.identity, nil)
			req.SetPathValue("identity", tc.identity)
			if tc.actorEmail != "" {
				req = userContext(req, &auth.User{Email: tc.actorEmail, NAVident: "T123456"})
			}
			rec := httptest.NewRecorder()
			h.HandleGetUsernameBySAML(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("status: got %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

func TestHandlePremiumRequestUsage(t *testing.T) {
	tests := []struct {
		name       string
		org        string
		year       string
		month      string
		mockData   *github.PremiumRequestUsage
		mockErr    error
		wantStatus int
	}{
		{
			name:       "returns data with optional year and month",
			org:        "nav",
			mockData:   &github.PremiumRequestUsage{},
			wantStatus: http.StatusOK,
		},
		{
			name:       "returns data with only year",
			org:        "nav",
			year:       "2024",
			mockData:   &github.PremiumRequestUsage{},
			wantStatus: http.StatusOK,
		},
		{
			name:       "returns data with only month",
			org:        "nav",
			month:      "6",
			mockData:   &github.PremiumRequestUsage{},
			wantStatus: http.StatusOK,
		},
		{
			name:       "rejects missing org parameter",
			month:      "6",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "rejects invalid year format",
			org:        "nav",
			year:       "invalid",
			month:      "6",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "rejects invalid month value (too high)",
			org:        "nav",
			year:       "2024",
			month:      "13",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "rejects invalid month value (zero)",
			org:        "nav",
			year:       "2024",
			month:      "0",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "returns 500 on backend error",
			org:        "nav",
			year:       "2024",
			month:      "6",
			mockErr:    errors.New("github error"),
			wantStatus: http.StatusInternalServerError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockGitHubClient{premiumUsage: tc.mockData, premiumErr: tc.mockErr}
			h := NewGitHubHandlers(mock)

			query := ""
			if tc.org != "" {
				query += "org=" + tc.org
			}
			if tc.year != "" {
				if query != "" {
					query += "&"
				}
				query += "year=" + tc.year
			}
			if tc.month != "" {
				if query != "" {
					query += "&"
				}
				query += "month=" + tc.month
			}

			url := "/api/v1/copilot/billing/premium"
			if query != "" {
				url += "?" + query
			}

			req := httptest.NewRequest(http.MethodGet, url, nil)
			rec := httptest.NewRecorder()
			h.HandlePremiumRequestUsage(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("status: got %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

func TestHandleRepositoryContributors(t *testing.T) {
	tests := []struct {
		name       string
		owner      string
		repo       string
		paths      string
		mockData   []github.Contributor
		mockErr    error
		wantStatus int
	}{
		{
			name:       "returns contributors on success",
			owner:      "navikt",
			repo:       "copilot",
			paths:      `["src/main.go","src/api.go"]`,
			mockData:   []github.Contributor{{Login: "user1"}, {Login: "user2"}},
			wantStatus: http.StatusOK,
		},
		{
			name:       "rejects missing owner parameter",
			repo:       "copilot",
			paths:      `["src/main.go"]`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "rejects missing repo parameter",
			owner:      "navikt",
			paths:      `["src/main.go"]`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "rejects missing paths parameter",
			owner:      "navikt",
			repo:       "copilot",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "rejects invalid JSON in paths",
			owner:      "navikt",
			repo:       "copilot",
			paths:      "not-json",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "returns 500 on backend error",
			owner:      "navikt",
			repo:       "copilot",
			paths:      `["src/main.go"]`,
			mockErr:    errors.New("github error"),
			wantStatus: http.StatusInternalServerError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockGitHubClient{contributors: tc.mockData, contributorsErr: tc.mockErr}
			h := NewGitHubHandlers(mock)

			query := ""
			if tc.owner != "" {
				query += "owner=" + tc.owner
			}
			if tc.repo != "" {
				if query != "" {
					query += "&"
				}
				query += "repo=" + tc.repo
			}
			if tc.paths != "" {
				if query != "" {
					query += "&"
				}
				query += "paths=" + tc.paths
			}

			url := "/api/v1/copilot/repo-contributors"
			if query != "" {
				url += "?" + query
			}

			req := httptest.NewRequest(http.MethodGet, url, nil)
			rec := httptest.NewRecorder()
			h.HandleRepositoryContributors(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("status: got %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

func TestHandleRepositoryContributorsValidatesRepo(t *testing.T) {
	h := NewGitHubHandlers(&mockGitHubClient{})
	for _, repo := range []string{"", ".", "..", "a/b", "a%2Fb", "x?y", strings.Repeat("a", 101)} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/repo-contributors?owner=navikt&paths=%5B%22a%22%5D&repo="+url.QueryEscape(repo), nil)
		rec := httptest.NewRecorder()
		h.HandleRepositoryContributors(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("repo %q: status %d, want 400", repo, rec.Code)
		}
	}
}

func TestHandleGetFleetRepository(t *testing.T) {
	found := &github.Repository{ID: 1, OwnerID: 2, FullName: "navikt/secret", Private: true, DefaultBranch: "main"}
	for _, tc := range []struct {
		name, owner, repo string
		mock              *mockGitHubClient
		status            int
		wantCall          string
	}{
		{"found", "navikt", "secret", &mockGitHubClient{repo: found}, 200, "navikt/secret"},
		{"owner case folds to navikt", "NAVIKT", "secret", &mockGitHubClient{repo: found}, 200, "navikt/secret"},
		{"other owner", "octocat", "secret", &mockGitHubClient{repo: found}, 400, ""},
		{"bad name", "navikt", "a b", &mockGitHubClient{repo: found}, 400, ""},
		{"dot dot", "navikt", "..", &mockGitHubClient{repo: found}, 400, ""},
		{"name too long", "navikt", strings.Repeat("a", 101), &mockGitHubClient{repo: found}, 400, ""},
		{"not found", "navikt", "nope", &mockGitHubClient{repoErr: github.ErrRepoNotFound}, 404, "navikt/nope"},
		{"github down", "navikt", "x", &mockGitHubClient{repoErr: errors.New("GitHub API returned 502")}, 503, "navikt/x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/fleet/repos/x/y", nil)
			req.SetPathValue("owner", tc.owner)
			req.SetPathValue("name", tc.repo)
			rec := httptest.NewRecorder()
			NewGitHubHandlers(tc.mock).HandleGetFleetRepository(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if got := strings.Join(tc.mock.repoCalls, ","); got != tc.wantCall {
				t.Fatalf("GitHub calls = %q, want %q", got, tc.wantCall)
			}
			if tc.status == 404 && strings.Contains(rec.Body.String(), tc.repo) {
				t.Fatalf("404 body names the repo: %s", rec.Body)
			}
			if tc.status == 200 && !strings.Contains(rec.Body.String(), `"default_branch":"main"`) {
				t.Fatalf("body = %s", rec.Body)
			}
		})
	}
}

func TestHandleGetFleetRepositoryByID(t *testing.T) {
	found := &github.Repository{ID: 7, OwnerID: 2, FullName: "navikt/secret", Private: true, DefaultBranch: "main"}
	for _, tc := range []struct {
		name, id string
		mock     *mockGitHubClient
		status   int
		wantCall string
	}{
		{"found", "7", &mockGitHubClient{repo: found}, 200, "navikt#7"},
		{"not a number", "x7", &mockGitHubClient{repo: found}, 400, ""},
		{"zero", "0", &mockGitHubClient{repo: found}, 400, ""},
		{"negative", "-7", &mockGitHubClient{repo: found}, 400, ""},
		{"leading zero", "07", &mockGitHubClient{repo: found}, 400, ""},
		{"not found or outside navikt", "8", &mockGitHubClient{repoErr: github.ErrRepoNotFound}, 404, "navikt#8"},
		{"github down", "9", &mockGitHubClient{repoErr: errors.New("GitHub API returned 502")}, 503, "navikt#9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/fleet/repos/by-id/x", nil)
			req.SetPathValue("id", tc.id)
			rec := httptest.NewRecorder()
			NewGitHubHandlers(tc.mock).HandleGetFleetRepositoryByID(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if got := strings.Join(tc.mock.repoCalls, ","); got != tc.wantCall {
				t.Fatalf("GitHub calls = %q, want %q", got, tc.wantCall)
			}
		})
	}
}
