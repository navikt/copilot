package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

// callerType is who presents the token. App types are Entra app tokens
// (idtyp=app) matched on azp; callerOperator is a person's OBO token from
// my-copilot, the primary admin client.
type callerType string

const (
	callerGateway        callerType = auth.CallerGateway
	callerRegistry       callerType = auth.CallerRegistry
	callerRuntimeGateway callerType = auth.CallerRuntimeGateway
	// callerRuntimeWorker is a client in FLEET_RUNTIME_CLIENT_IDS.
	callerRuntimeWorker callerType = "fleet-runtime"
	// callerOperator is a person; the handler still checks the namespace (team membership).
	callerOperator callerType = "person-obo"
)

// routeTable is the core's one table of who may call the snapshot, lease, runtime and kill switch
// routes (#3602). A route missing here cannot be mounted, and a caller missing from its row is refused.
var routeTable = map[string][]callerType{
	"GET /internal/v1/snapshots/routes":          {callerGateway},
	"GET /internal/v1/snapshots/registry":        {callerRegistry},
	"GET /internal/v1/runtime/leases":            {callerGateway, callerRuntimeGateway},
	"PUT /admin/v1/jobs/{namespace}/kill-switch": {callerOperator},
	"POST /runtime/v1/claim":                     {callerRuntimeWorker},
	"POST /runtime/v1/heartbeat":                 {callerRuntimeWorker},
	"POST /runtime/v1/complete":                  {callerRuntimeWorker},
	"POST /runtime/v1/fail":                      {callerRuntimeWorker},
}

// tableCaller is the identity the table admitted.
type tableCaller struct {
	typ   callerType
	azp   string
	ident string // NAVident, callerOperator only
	email string // normalised preferred_username, callerOperator only
}

type callerCtxKey struct{}

func callerOf(ctx context.Context) *tableCaller {
	c, _ := ctx.Value(callerCtxKey{}).(*tableCaller)
	return c
}

// gate mounts h on pattern behind routeTable. It panics at startup for a pattern not in the table.
type gate struct {
	mux           *http.ServeMux
	a             *auth.Authz
	adminClientID string
	ra            *runtimeAuth
}

func (g gate) handle(pattern string, h http.HandlerFunc) {
	allowed, ok := routeTable[pattern]
	if !ok {
		panic(fmt.Sprintf("route %q is not in routeTable", pattern))
	}
	g.mux.HandleFunc(pattern, g.authorize(pattern, allowed, h))
}

// authorize introspects once, classifies the token and admits it only if its type is in the row:
// 401 for an invalid token or the wrong kind (app on a person route, person on an app route),
// 403 for an app the row does not list, 503 when Texas fails.
func (g gate) authorize(pattern string, allowed []callerType, h http.HandlerFunc) http.HandlerFunc {
	personRoute := allowed[0] == callerOperator
	return func(w http.ResponseWriter, r *http.Request) {
		// A bad namespace is 400 before the token is read, as before the table.
		if ns := r.PathValue("namespace"); strings.Contains(pattern, "{namespace}") && !dnsLabelRegex.MatchString(ns) {
			http.Error(w, "namespace must be a lowercase DNS label", http.StatusBadRequest)
			return
		}
		claims, err := g.a.Introspect(r.Context(), r.Header.Get("Authorization"))
		if !writeAuthError(w, err) {
			return
		}
		c := &tableCaller{azp: claims.Azp}
		if personRoute {
			c.typ = callerOperator
			c.ident, c.email, err = g.a.CheckUser(claims, g.adminClientID)
			if !writeAuthError(w, err) {
				return
			}
		} else {
			// Only app tokens: a person token on behalf of an allowed app also has its azp.
			if claims.Idtyp != "app" {
				writeAuthError(w, auth.ErrUnauthorized)
				return
			}
			c.typ = g.appType(claims.Azp)
		}
		for _, t := range allowed {
			if t == c.typ {
				ctx := context.WithValue(r.Context(), callerCtxKey{}, c)
				if !personRoute && c.typ != callerRuntimeWorker {
					ctx = auth.WithCaller(ctx, string(c.typ))
				}
				h(w, r.WithContext(ctx))
				return
			}
		}
		slog.Warn("route refused caller", "route", pattern, "caller", c.typ, "azp", claims.Azp)
		http.Error(w, "forbidden", http.StatusForbidden)
	}
}

// appType maps an app token's azp to its type; "" for an unknown client. The ids are distinct
// (KnownClient at startup), so at most one type matches.
func (g gate) appType(azp string) callerType {
	if azp == "" {
		return ""
	}
	if name := g.a.AppCaller(azp); name != "" {
		return callerType(name)
	}
	if g.ra != nil {
		if _, ok := g.ra.allow[azp]; ok {
			return callerRuntimeWorker
		}
	}
	return ""
}
