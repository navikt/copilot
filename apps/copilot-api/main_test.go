package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/config"
)

// TestRegisterDevRoutes verifies the double-lock on the unauthenticated
// raw-SQL /dev/query endpoint: it must only be registered when Environment
// is "local" AND ENABLE_DEV_QUERY=true is set explicitly. In particular,
// Environment defaulting to "local" (NAIS_CLUSTER_NAME unset) must NOT be
// enough on its own.
func TestRegisterDevRoutes(t *testing.T) {
	tests := []struct {
		name           string
		environment    string
		enableDevQuery bool
		client         *bqstore.BigQueryClient
		wantRegistered bool
	}{
		{
			name:           "local without ENABLE_DEV_QUERY is not registered",
			environment:    "local",
			enableDevQuery: false,
			client:         &bqstore.BigQueryClient{},
			wantRegistered: false,
		},
		{
			name:           "local with ENABLE_DEV_QUERY is registered",
			environment:    "local",
			enableDevQuery: true,
			client:         &bqstore.BigQueryClient{},
			wantRegistered: true,
		},
		{
			name:           "non-local environment is never registered even with ENABLE_DEV_QUERY",
			environment:    "prod-gcp",
			enableDevQuery: true,
			client:         &bqstore.BigQueryClient{},
			wantRegistered: false,
		},
		{
			name:           "nil BigQuery client is not registered",
			environment:    "local",
			enableDevQuery: true,
			client:         nil,
			wantRegistered: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := http.NewServeMux()
			config := &config.Config{Environment: tt.environment, EnableDevQuery: tt.enableDevQuery}
			registerDevRoutes(mux, config, tt.client)

			req := httptest.NewRequest(http.MethodPost, "/dev/query", nil)
			_, pattern := mux.Handler(req)
			registered := pattern == "/dev/query"
			if registered != tt.wantRegistered {
				t.Errorf("route registered = %v, want %v (matched pattern %q)", registered, tt.wantRegistered, pattern)
			}
		})
	}
}

func TestRegisterAPIRoutesFeedbackSkipsIdentity(t *testing.T) {
	mux := http.NewServeMux()
	identityCalls := 0
	identityMiddleware := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			identityCalls++
			next.ServeHTTP(w, r)
		})
	}
	authMiddleware := auth.BearerAuth(func(tok string) (*auth.User, error) {
		if tok == "good" {
			return &auth.User{OID: "oid-1", Sub: "sub-1", Email: "ola@nav.no"}, nil
		}
		return nil, http.ErrNoCookie
	}, nil)
	var seenUser *auth.User
	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUser, _ = auth.UserFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})

	registerAPIRoutes(mux, &config.Config{}, authMiddleware, identityMiddleware, apiHandler)

	// Logged-in POST /api/v1/feedback must NOT run identity resolution (no SAML/GitHub lookup).
	reqAuthed := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", nil)
	reqAuthed.Header.Set("Authorization", "Bearer good")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqAuthed)
	if rec.Code != http.StatusOK {
		t.Fatalf("authed feedback: got %d, want 200", rec.Code)
	}
	if identityCalls != 0 {
		t.Fatalf("POST /api/v1/feedback must not call identityMiddleware, got %d calls", identityCalls)
	}
	if seenUser == nil || seenUser.OID != "oid-1" {
		t.Fatalf("authed feedback user = %+v, want OID oid-1", seenUser)
	}

	// Anonymous POST /api/v1/feedback proceeds without identity resolution.
	seenUser = nil
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/feedback", nil))
	if rec.Code != http.StatusOK || identityCalls != 0 || seenUser != nil {
		t.Fatalf("anon feedback: code=%d identityCalls=%d user=%+v", rec.Code, identityCalls, seenUser)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/feedback?page=/nyheter/april-2026", nil))
	if rec.Code != http.StatusOK || identityCalls != 0 || seenUser != nil {
		t.Fatalf("public reaction totals: code=%d identityCalls=%d", rec.Code, identityCalls)
	}

	// Empty Authorization header on POST /api/v1/feedback fails closed with 401.
	reqEmpty := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", nil)
	reqEmpty.Header.Set("Authorization", "")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, reqEmpty)
	if rec.Code != http.StatusUnauthorized || identityCalls != 0 {
		t.Fatalf("empty auth feedback: code=%d identityCalls=%d, want 401 and 0", rec.Code, identityCalls)
	}

	// Other /api/v1/ routes still run identityMiddleware.
	reqOther := httptest.NewRequest(http.MethodGet, "/api/v1/copilot/usage/metrics", nil)
	reqOther.Header.Set("Authorization", "Bearer good")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, reqOther)
	if rec.Code != http.StatusOK || identityCalls != 1 {
		t.Fatalf("other /api/v1/ route: code=%d identityCalls=%d, want 200 and 1", rec.Code, identityCalls)
	}
}
