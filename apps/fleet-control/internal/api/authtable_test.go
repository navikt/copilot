package api

import (
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// tableRoutes mounts every table route: lease lookup on, admin client set, runtime allowlist set, runtime gateway added.
func tableRoutes(t *testing.T) http.Handler {
	t.Helper()
	s := newServer()
	s.leaseLookup = true
	a := testAuthz(t)
	if err := a.WithRuntimeGateway(runtimeGatewayID, "dev-gcp"); err != nil {
		t.Fatal(err)
	}
	return s.routes(a, adminID, testTeams, testRuntimeAuth(t))
}

func tablePath(pattern string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	return method, strings.ReplaceAll(path, "{namespace}", "team-a")
}

// Each row admits exactly its callers: the others get 401 (wrong token kind) or 403 (an app the row does not list).
func TestRouteTableMatrix(t *testing.T) {
	h := tableRoutes(t)
	tokens := map[callerType]string{
		callerGateway:        gatewayID,
		callerRegistry:       registryID,
		callerRuntimeGateway: runtimeGatewayID,
		callerRuntimeWorker:  runtimeID,
		callerOperator:       person("A111111"),
		"unknown-app":        otherRuntimeID,
	}
	for pattern, allowed := range routeTable {
		method, path := tablePath(pattern)
		personRoute := allowed[0] == callerOperator
		for typ, tok := range tokens {
			got := do(t, h, method, path, tok, "{}").Code
			switch {
			case slices.Contains(allowed, typ):
				if got == http.StatusUnauthorized || got == http.StatusForbidden || got == http.StatusNotFound {
					t.Errorf("%s as %s: status %d, want admitted", pattern, typ, got)
				}
			case personRoute != (typ == callerOperator):
				if got != http.StatusUnauthorized {
					t.Errorf("%s as %s: status %d, want 401", pattern, typ, got)
				}
			default:
				if got != http.StatusForbidden {
					t.Errorf("%s as %s: status %d, want 403", pattern, typ, got)
				}
			}
		}
		if got := do(t, h, method, path, "", "{}").Code; got != http.StatusUnauthorized {
			t.Errorf("%s without token: status %d, want 401", pattern, got)
		}
	}
}

// A person's token from another app, or an app token from the admin client, never passes the operator row.
func TestRouteTableOperatorNeedsAdminOBO(t *testing.T) {
	h := tableRoutes(t)
	method, path := tablePath("PUT /admin/v1/jobs/{namespace}/kill-switch")
	for _, tok := range []string{delegated("A111111"), adminID} {
		if got := do(t, h, method, path, tok, "{}").Code; got != http.StatusUnauthorized {
			t.Errorf("token %s: status %d, want 401", tok, got)
		}
	}
}

func TestRouteTableRefusesUnlistedPattern(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("gate.handle mounted a route that is not in routeTable")
		}
	}()
	gate{mux: http.NewServeMux(), a: testAuthz(t)}.handle("GET /internal/v1/unlisted", func(http.ResponseWriter, *http.Request) {})
}

// Fails when a route in handlers.go is mounted on mux directly instead of through gate.handle.
func TestRouteTableCoversHandlers(t *testing.T) {
	src, err := os.ReadFile("handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	open := map[string]bool{"GET /health": true, "GET /ready": true, "GET /metrics": true}
	for _, m := range regexp.MustCompile(`mux\.Handle(?:Func)?\("([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		if !open[m[1]] {
			t.Errorf("%s is mounted outside routeTable", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`g\.handle\("([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		if _, ok := routeTable[m[1]]; !ok {
			t.Errorf("%s is not in routeTable", m[1])
		}
	}
}
