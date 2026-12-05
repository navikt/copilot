package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/navikt/copilot/apps/copilot-api/internal/api/router"
	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
	"github.com/navikt/copilot/apps/copilot-api/internal/budget"
	"github.com/navikt/copilot/apps/copilot-api/internal/config"
)

func TestGlobalBudgetRoute(t *testing.T) {
	const (
		path   = "/api/v1/copilot/budget/global"
		web    = "my-copilot"
		cli    = "copilot-cli"
		issuer = "https://issuer.example"
		aud    = "copilot-api"
	)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(auth.JWKS{Keys: []auth.JWK{{
			Kid: "test-key", Kty: "RSA", Use: "sig", N: encode(key.N.Bytes()), E: encode(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(jwks.Close)
	validate := auth.Middleware(auth.Config{
		Environment: "test", AzureIssuer: issuer, AzureClientID: aud, AzureJWKSURI: jwks.URL,
		PreAuthorizedApps: `[{"clientId":"my-copilot"},{"clientId":"copilot-cli"}]`,
	})
	chain := auth.NewIdentityResolverChain(auth.NewOnBehalfOfIdentityResolver(map[string]bool{cli: true}))
	identity := auth.IdentityMiddleware(chain, false)

	originalTransport := http.DefaultTransport
	http.DefaultTransport = globalBudgetTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.github.com" {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
				`{"budgets":[{"budget_scope":"multi_user_customer","budget_amount":400}]}`,
			))}, nil
		}
		return originalTransport.RoundTrip(r)
	})
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	client := budget.NewBudgetClient(func(context.Context) (string, error) { return "test-billing", nil }, "test")
	budgetHandlers := budget.NewBudgetHandlers(client, nil)

	for _, tt := range []struct {
		name, clientID, azp, idtyp, scope, onBehalfOf string
		budgetUnavailable                             bool
		clearAZP                                      bool
		status                                        int
	}{
		{name: "my-copilot delegated without GitHub identity", clientID: web, azp: web, scope: "access_as_user", status: 200},
		{name: "my-copilot app", clientID: web, azp: web, idtyp: "app", status: 403},
		{name: "my-copilot scope-less", clientID: web, azp: web, idtyp: "user", status: 403},
		{name: "other delegated", clientID: web, azp: cli, scope: "access_as_user", status: 403},
		{name: "copilot-cli app", clientID: web, azp: cli, idtyp: "app", status: 403},
		{name: "copilot-cli app with X-On-Behalf-Of", clientID: web, azp: cli, idtyp: "app", onBehalfOf: "test-user", status: 403},
		{name: "delegated with X-On-Behalf-Of", clientID: web, azp: web, scope: "access_as_user", onBehalfOf: "test-user", status: 401},
		{name: "empty config", azp: web, scope: "access_as_user", status: 403},
		{name: "empty config with empty context AZP", azp: web, scope: "access_as_user", clearAZP: true, status: 403},
		{name: "missing user", clientID: web, status: 403},
		{name: "authorized but budget unavailable", clientID: web, azp: web, scope: "access_as_user", budgetUnavailable: true, status: 503},
		{name: "unauthorized and budget unavailable", clientID: web, azp: cli, scope: "access_as_user", budgetUnavailable: true, status: 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MY_COPILOT_CLIENT_ID", tt.clientID)
			cfg := config.Load()
			handlers := budgetHandlers
			if tt.budgetUnavailable {
				handlers = nil
			}
			api := router.API(cfg, nil, nil, nil, handlers, chain, nil, nil)
			if tt.clearAZP {
				next := api
				api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					// Exercise the empty-config check independently of the AZP mismatch check.
					user, _ := auth.UserFromContext(r.Context())
					withoutAZP := *user
					withoutAZP.AZP = ""
					next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), auth.UserContextKey, &withoutAZP)))
				})
			}

			req := httptest.NewRequest(http.MethodGet, path, nil)
			authenticate := validate
			if tt.azp == "" {
				authenticate = func(next http.Handler) http.Handler { return next }
			} else {
				token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
					"iss": issuer, "aud": aud, "exp": time.Now().Add(time.Hour).Unix(),
					"azp": tt.azp, "idtyp": tt.idtyp, "scp": tt.scope,
				})
				token.Header["kid"] = "test-key"
				signed, err := token.SignedString(key)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+signed)
			}
			if tt.onBehalfOf != "" {
				req.Header.Set("X-On-Behalf-Of", tt.onBehalfOf)
			}
			mux := http.NewServeMux()
			registerAPIRoutes(mux, cfg, authenticate, identity, api)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d", rec.Code, tt.status)
			}
			if tt.status == http.StatusOK && rec.Header().Get("Cache-Control") != "private, max-age=1800" {
				t.Errorf("Cache-Control = %q, want private, max-age=1800", rec.Header().Get("Cache-Control"))
			}
		})
	}
}

type globalBudgetTransport func(*http.Request) (*http.Response, error)

func (f globalBudgetTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
