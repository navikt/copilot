package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/navikt/copilot/apps/copilot-api/internal/api/copilot"
	"github.com/navikt/copilot/apps/copilot-api/internal/api/router"
	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
	"github.com/navikt/copilot/apps/copilot-api/internal/config"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

type fleetRepoGitHub struct{ copilot.GitHubAPI }

func (fleetRepoGitHub) GetRepository(context.Context, string, string) (*github.Repository, error) {
	return &github.Repository{ID: 1, OwnerID: 2, FullName: "navikt/x", DefaultBranch: "main"}, nil
}

func (fleetRepoGitHub) GetRepositoryByID(context.Context, string, int64) (*github.Repository, error) {
	return &github.Repository{ID: 1, OwnerID: 2, FullName: "navikt/x", DefaultBranch: "main"}, nil
}

// The repo lookup takes only my-copilot's delegated (OBO) token.
func TestFleetRepoRoute(t *testing.T) {
	const (
		path   = "/api/v1/fleet/repos/navikt/x"
		web    = "my-copilot"
		cli    = "copilot-cli"
		issuer = "https://issuer.example"
		aud    = "copilot-api"
	)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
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
	chain := auth.NewIdentityResolverChain()
	identity := auth.IdentityMiddleware(chain, false)
	t.Setenv("MY_COPILOT_CLIENT_ID", web)
	cfg := config.Load()
	api := router.API(cfg, nil, nil, copilot.NewGitHubHandlers(fleetRepoGitHub{}), nil, chain, nil, nil)

	sign := func(k *rsa.PrivateKey, azp, idtyp, scope string) string {
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
			"iss": issuer, "aud": aud, "exp": time.Now().Add(time.Hour).Unix(), "azp": azp, "idtyp": idtyp, "scp": scope,
		})
		token.Header["kid"] = "test-key"
		s, err := token.SignedString(k)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, tt := range []struct {
		name, token string
		status      int
	}{
		{"no token", "", 401},
		{"token signed by another key", sign(other, web, "", "access_as_user"), 401},
		{"my-copilot OBO", sign(key, web, "", "access_as_user"), 200},
		{"my-copilot app token", sign(key, web, "app", ""), 403},
		{"other client OBO", sign(key, cli, "", "access_as_user"), 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, path := range []string{path, "/api/v1/fleet/repos/by-id/1"} {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				if tt.token != "" {
					req.Header.Set("Authorization", "Bearer "+tt.token)
				}
				mux := http.NewServeMux()
				registerAPIRoutes(mux, cfg, validate, identity, api)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != tt.status {
					t.Fatalf("%s: status = %d, want %d: %s", path, rec.Code, tt.status, rec.Body)
				}
				if tt.status == 200 && !strings.Contains(rec.Body.String(), `"full_name":"navikt/x"`) {
					t.Fatalf("%s: body = %s", path, rec.Body)
				}
			}
		})
	}
}
