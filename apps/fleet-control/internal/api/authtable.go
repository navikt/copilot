package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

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
	// callerRuntimeWorker is a client in FLEET_RUNTIME_CLIENT_IDS; the runtime route also needs its RuntimeBinding.
	callerRuntimeWorker callerType = "fleet-runtime"
	// callerOperator is a person; the handler still checks the namespace (team membership).
	callerOperator callerType = "person-obo"
	// callerOperatorGroup is a person whose groups claim holds the operator group (00-helhet part 9 B1).
	callerOperatorGroup callerType = "operator-group"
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
	// Mounted only when the operator group is configured.
	"GET " + apisPrefix + "/killswitches":                                      {callerOperatorGroup},
	"POST " + apisPrefix + "/killswitches/global/engage":                       {callerOperatorGroup},
	"POST " + apisPrefix + "/killswitches/global/release":                      {callerOperatorGroup},
	"POST " + apisPrefix + "/namespaces/{namespace}/killswitches/team/engage":  {callerOperatorGroup},
	"POST " + apisPrefix + "/namespaces/{namespace}/killswitches/team/release": {callerOperatorGroup},
	"GET " + apisPrefix + "/runtimebindings":                                   {callerOperatorGroup},
	"POST " + apisPrefix + "/runtimebindings":                                  {callerOperatorGroup},
	"GET " + apisPrefix + "/runtimebindings/{name}":                            {callerOperatorGroup},
	"POST " + apisPrefix + "/runtimebindings/{name}/approval":                  {callerOperatorGroup},
	"POST " + apisPrefix + "/runtimebindings/{name}/revocation":                {callerOperatorGroup},
}

// tableCaller is the identity the table admitted.
type tableCaller struct {
	typ   callerType
	azp   string
	ident string // NAVident, person types only
	oid   string // Entra oid, callerOperatorGroup only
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
	operatorGroup string
}

func (g gate) handle(pattern string, h http.HandlerFunc) {
	allowed, ok := routeTable[pattern]
	if !ok {
		panic(fmt.Sprintf("route %q is not in routeTable", pattern))
	}
	// authorize picks the check from allowed[0], so a group row mixed with other types would skip the group check.
	if slices.Contains(allowed, callerOperatorGroup) && len(allowed) != 1 {
		panic(fmt.Sprintf("route %q mixes the operator group with other caller types", pattern))
	}
	g.mux.HandleFunc(pattern, g.authorize(pattern, allowed, h))
}

// authorize introspects once, classifies the token and admits it only if its type is in the row:
// 401 for an invalid token or the wrong kind (app on a person route, person on an app route),
// 403 for an app the row does not list, 503 when Texas fails.
func (g gate) authorize(pattern string, allowed []callerType, h http.HandlerFunc) http.HandlerFunc {
	personRoute := allowed[0] == callerOperator
	if allowed[0] == callerOperatorGroup {
		kind := "killswitches"
		if strings.Contains(pattern, "/runtimebindings") {
			kind = "runtimebindings"
		}
		return g.authorizeOperatorGroup(kind, h)
	}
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

// authorizeOperatorGroup admits a person's OBO token from the primary admin client whose groups claim holds
// the operator group, with no Console lookup. Errors are metav1.Status: 401 no valid person token,
// 403 without the group, 503 when Texas fails.
func (g gate) authorizeOperatorGroup(kind string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		ident, oid, err := g.a.Operator(ctx, r.Header.Get("Authorization"), g.adminClientID, g.operatorGroup)
		cancel()
		switch {
		case errors.Is(err, auth.ErrUnauthorized):
			writeStatus(w, r, kind, stErr(http.StatusUnauthorized, ReasonPersonTokenRequired, "a person's token from my-copilot is required"))
			return
		case errors.Is(err, auth.ErrForbidden):
			writeStatus(w, r, kind, stErr(http.StatusForbidden, ReasonNotOperatorTeam, "this route is for the operator group"))
			return
		case err != nil:
			writeStatus(w, r, kind, err)
			return
		}
		c := &tableCaller{typ: callerOperatorGroup, azp: g.adminClientID, ident: ident, oid: oid}
		h(w, r.WithContext(context.WithValue(r.Context(), callerCtxKey{}, c)))
	}
}
