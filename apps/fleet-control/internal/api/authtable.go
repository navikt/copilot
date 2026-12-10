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
// (idtyp=app) matched on azp.
type callerType string

const (
	callerGateway        callerType = auth.CallerGateway
	callerRegistry       callerType = auth.CallerRegistry
	callerRuntimeGateway callerType = auth.CallerRuntimeGateway
	callerFleetCI        callerType = auth.CallerFleetCI
	// callerRuntimeWorker is a client in FLEET_RUNTIME_CLIENT_IDS; the runtime route also needs its RuntimeBinding.
	callerRuntimeWorker callerType = "fleet-runtime"
	// callerOperatorGroup is a person whose groups claim holds the operator group (00-helhet part 9 B1).
	callerOperatorGroup callerType = "operator-group"
	// callerPerson is a person's token from my-copilot (apisFor); the handler checks team membership.
	callerPerson callerType = "person"
	// callerPersonDelegated is callerPerson, or a person's token through the team's own app.
	callerPersonDelegated callerType = "person-delegated"
	// callerSmoke is fleet-smoke's app token on an operator route; operatorKind admits it only where smokeAllowed.
	callerSmoke callerType = "smoke"
)

// routeTable is the core's one table of who may call every route (#3602): snapshot, lease, runtime, kill
// switch, applysets and the team routes under /apis. A route missing here cannot be mounted, and a caller
// missing from its row is refused. Discovery is built from it.
var routeTable = map[string][]callerType{
	"GET /internal/v1/snapshots/routes":       {callerGateway},
	"GET /internal/v1/snapshots/registry":     {callerRegistry},
	"GET /internal/v1/runtime/leases":         {callerRuntimeGateway, callerGateway},
	"POST /internal/v1/runtime/leases/budget": {callerRuntimeGateway},
	"GET /internal/v1/runtime/orderertokens":  {callerGateway},
	"POST /runtime/v1/claim":                  {callerRuntimeWorker},
	"POST /runtime/v1/heartbeat":              {callerRuntimeWorker},
	"POST /runtime/v1/complete":               {callerRuntimeWorker},
	"POST /runtime/v1/fail":                   {callerRuntimeWorker},
	// Mounted only when fleet-ci is configured; the GitHub token is checked in ciRoute.
	"POST " + apisPrefix + "/applysets": {callerFleetCI},
	// Team routes, mounted by apisRoutes; the team check is in each handler.
	"GET " + apisPrefix + "/{$}":                                                          {callerPerson},
	"GET " + apisPrefix + "/whoami":                                                       {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/apps":                                  {callerPerson},
	"GET " + apisPrefix + "/mcpservers":                                                   {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/mcpservers":                            {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/mcpservers":                           {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/mcpservers/{name}":                     {callerPerson},
	"PUT " + apisPrefix + "/namespaces/{namespace}/mcpservers/{name}":                     {callerPerson},
	"DELETE " + apisPrefix + "/namespaces/{namespace}/mcpservers/{name}":                  {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/mcpservers/{name}/generations/{n}":     {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/mcpservers/{name}/approval":           {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/mcpservers/{name}/revocation":         {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/mcpservers/{name}/rollback":           {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/mcpservers/{name}/history":             {callerPerson},
	"GET " + apisPrefix + "/mcpservercatalogentries":                                      {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/mcpservercatalogentries":               {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/mcpservercatalogentries/{name}":        {callerPerson},
	"GET " + apisPrefix + "/agentprofiles":                                                {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentprofiles":                         {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/agentprofiles":                        {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentprofiles/{name}":                  {callerPerson},
	"PUT " + apisPrefix + "/namespaces/{namespace}/agentprofiles/{name}":                  {callerPerson},
	"DELETE " + apisPrefix + "/namespaces/{namespace}/agentprofiles/{name}":               {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentprofiles/{name}/generations/{n}":  {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/agentprofiles/{name}/approval":        {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/agentprofiles/{name}/revocation":      {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentprofiles/{name}/history":          {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/workloadbindings":                      {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/workloadbindings":                     {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/workloadbindings/{name}":               {callerPerson},
	"PUT " + apisPrefix + "/namespaces/{namespace}/workloadbindings/{name}":               {callerPerson},
	"DELETE " + apisPrefix + "/namespaces/{namespace}/workloadbindings/{name}":            {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/workloadbindings/{name}/revocation":   {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/workloadbindings/{name}/history":       {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/repositorybindings":                    {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/repositorybindings":                   {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/repositorybindings/{name}":             {callerPerson},
	"PUT " + apisPrefix + "/namespaces/{namespace}/repositorybindings/{name}":             {callerPerson},
	"DELETE " + apisPrefix + "/namespaces/{namespace}/repositorybindings/{name}":          {callerPerson},
	"GET " + apisPrefix + "/namespaces/{namespace}/repositorybindings/{name}/history":     {callerPerson},
	"POST " + apisPrefix + "/namespaces/{namespace}/repositorybindings/{name}/revocation": {callerPerson},
	// Agentøkter: a person via /fleet or through the team's app; membership and visibility are checked in each handler.
	"GET " + apisPrefix + "/namespaces/{namespace}/agentsessions":                                     {callerPersonDelegated},
	"POST " + apisPrefix + "/namespaces/{namespace}/agentsessions":                                    {callerPersonDelegated},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentsessions/{name}":                              {callerPersonDelegated},
	"POST " + apisPrefix + "/namespaces/{namespace}/agentsessions/{name}/messages":                    {callerPersonDelegated},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentsessions/{name}/events":                       {callerPersonDelegated},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentsessions/{name}/inputrequests":                {callerPersonDelegated},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentsessions/{name}/inputrequests/{id}":           {callerPersonDelegated},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentsessions/{name}/runs":                         {callerPersonDelegated},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentsessions/{name}/runs/{run}":                   {callerPersonDelegated},
	"POST " + apisPrefix + "/namespaces/{namespace}/agentsessions/{name}/inputrequests/{id}/decision": {callerPersonDelegated},
	"POST " + apisPrefix + "/namespaces/{namespace}/agentsessions/{name}/interruption":                {callerPersonDelegated},
	"POST " + apisPrefix + "/namespaces/{namespace}/agentsessions/{name}/termination":                 {callerPersonDelegated},
	// Mounted only when the operator group is configured.
	"GET " + apisPrefix + "/killswitches":                                                     {callerOperatorGroup},
	"GET " + apisPrefix + "/killswitches/global":                                              {callerOperatorGroup},
	"GET " + apisPrefix + "/namespaces/{namespace}/killswitches/team":                         {callerOperatorGroup},
	"POST " + apisPrefix + "/killswitches/global/engage":                                      {callerOperatorGroup},
	"POST " + apisPrefix + "/killswitches/global/release":                                     {callerOperatorGroup},
	"GET " + apisPrefix + "/killswitches/ci":                                                  {callerOperatorGroup},
	"POST " + apisPrefix + "/killswitches/ci/engage":                                          {callerOperatorGroup},
	"POST " + apisPrefix + "/killswitches/ci/release":                                         {callerOperatorGroup},
	"POST " + apisPrefix + "/namespaces/{namespace}/killswitches/team/engage":                 {callerOperatorGroup},
	"POST " + apisPrefix + "/namespaces/{namespace}/killswitches/team/release":                {callerOperatorGroup},
	"GET " + apisPrefix + "/runtimebindings":                                                  {callerOperatorGroup},
	"POST " + apisPrefix + "/runtimebindings":                                                 {callerOperatorGroup},
	"GET " + apisPrefix + "/runtimebindings/{name}":                                           {callerOperatorGroup},
	"POST " + apisPrefix + "/runtimebindings/{name}/approval":                                 {callerOperatorGroup},
	"POST " + apisPrefix + "/runtimebindings/{name}/revocation":                               {callerOperatorGroup},
	"GET " + apisPrefix + "/workloadbindings":                                                 {callerOperatorGroup},
	"GET " + apisPrefix + "/namespaces/{namespace}/workloadbindings/{name}/operatorapproval":  {callerOperatorGroup},
	"POST " + apisPrefix + "/namespaces/{namespace}/workloadbindings/{name}/operatorapproval": {callerOperatorGroup},
	"GET " + apisPrefix + "/namespaces/{namespace}/agentprofiles/{name}/operatorapproval":     {callerOperatorGroup},
	"POST " + apisPrefix + "/namespaces/{namespace}/agentprofiles/{name}/operatorapproval":    {callerOperatorGroup},
}

// tableCaller is the identity the table admitted.
type tableCaller struct {
	typ   callerType
	azp   string
	ident string // NAVident, person types only
	oid   string // Entra oid, callerOperatorGroup only
	name  string // display name from the token, callerOperatorGroup only
}

type callerCtxKey struct{}

func (c *tableCaller) isRuntimeGateway() bool { return c != nil && c.typ == callerRuntimeGateway }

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
	// smokeID is fleet-smoke's client id; operatorKind admits it on the smoke team's switch only.
	smokeID string
}

func (g gate) handle(pattern string, h http.HandlerFunc) {
	allowed, ok := routeTable[pattern]
	if !ok {
		panic(fmt.Sprintf("route %q is not in routeTable", pattern))
	}
	if slices.Contains(allowed, callerPerson) || slices.Contains(allowed, callerPersonDelegated) {
		panic(fmt.Sprintf("route %q is a person route; apisRoutes mounts it", pattern))
	}
	// authorize picks the check from allowed[0], so a group row mixed with other types would skip the group check.
	if (slices.Contains(allowed, callerOperatorGroup) || slices.Contains(allowed, callerFleetCI)) && len(allowed) != 1 {
		panic(fmt.Sprintf("route %q mixes the operator group with other caller types", pattern))
	}
	g.mux.HandleFunc(pattern, g.authorize(pattern, allowed, h))
}

// authorize introspects once, classifies the token and admits it only if its type is in the row:
// 401 for an invalid token or the wrong kind (app on a person route, person on an app route),
// 403 for an app the row does not list, 503 when Texas fails.
func (g gate) authorize(pattern string, allowed []callerType, h http.HandlerFunc) http.HandlerFunc {
	if allowed[0] == callerOperatorGroup {
		kind := "killswitches"
		switch {
		case strings.Contains(pattern, "/runtimebindings"):
			kind = "runtimebindings"
		case strings.Contains(pattern, "/workloadbindings"):
			kind = "workloadbindings"
		}
		return g.authorizeOperatorGroup(kind, h)
	}
	if allowed[0] == callerFleetCI {
		return g.authorizeFleetCI(h)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		claims, err := g.a.Introspect(r.Context(), r.Header.Get("Authorization"))
		if !writeAuthError(w, err) {
			return
		}
		c := &tableCaller{azp: claims.Azp}
		// Only app tokens: a person token on behalf of an allowed app also has its azp.
		if claims.Idtyp != "app" {
			writeAuthError(w, auth.ErrUnauthorized)
			return
		}
		c.typ = g.appType(claims.Azp)
		for _, t := range allowed {
			if t == c.typ {
				ctx := context.WithValue(r.Context(), callerCtxKey{}, c)
				if c.typ != callerRuntimeWorker {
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
		ident, oid, name, err := g.a.Operator(ctx, r.Header.Get("Authorization"), g.adminClientID, g.operatorGroup)
		if errors.Is(err, auth.ErrUnauthorized) && g.smokeID != "" {
			if soid, serr := g.a.Smoke(ctx, r.Header.Get("Authorization"), g.smokeID); serr == nil {
				cancel()
				c := &tableCaller{typ: callerSmoke, azp: g.smokeID, ident: smokeIdent, oid: soid}
				h(w, r.WithContext(context.WithValue(r.Context(), callerCtxKey{}, c)))
				return
			}
		}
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
		c := &tableCaller{typ: callerOperatorGroup, azp: g.adminClientID, ident: ident, oid: oid, name: name}
		h(w, r.WithContext(context.WithValue(r.Context(), callerCtxKey{}, c)))
	}
}

// authorizeFleetCI admits only fleet-ci's Entra app token, answering in metav1.Status (contract §3, §4):
// 401 invalid, without message or details; 403 any other valid token, person or app; 503 when Texas fails.
func (g gate) authorizeFleetCI(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Authorization")) != 1 {
			writeCIStatus(w, r, auth.Deny("app_token_missing", auth.ErrUnauthorized))
			return
		}
		claims, err := g.a.Introspect(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			writeCIStatus(w, r, auth.Deny("app_token", err))
			return
		}
		if claims.Idtyp != "app" || g.appType(claims.Azp) != callerFleetCI {
			slog.Warn("applysets refused caller", "azp", claims.Azp)
			writeCIStatus(w, r, auth.Deny("app_caller", auth.ErrGitHubForbidden))
			return
		}
		c := &tableCaller{typ: callerFleetCI, azp: claims.Azp}
		ctx := auth.WithCaller(context.WithValue(r.Context(), callerCtxKey{}, c), string(c.typ))
		h(w, r.WithContext(ctx))
	}
}

// asCaller is the handler's caller for an operator route: a person, or the smoke as an Application.
func (c *tableCaller) asCaller() caller {
	if c.typ == callerSmoke {
		return caller{Kind: "Application", Ident: c.ident, Oid: c.oid, Azp: c.azp, Teams: []string{smokeTeam}}
	}
	return caller{Ident: c.ident, Oid: c.oid, Azp: c.azp}
}

// decisionRoute reports whether a route approves, revokes, rolls back or decides an input request: those decide on team
// membership as Nais Console has it now, not as cached for up to a minute.
func decisionRoute(pattern string) bool {
	return strings.HasPrefix(pattern, "POST ") && (strings.HasSuffix(pattern, "/approval") || strings.HasSuffix(pattern, "/revocation") || strings.HasSuffix(pattern, "/rollback") || strings.HasSuffix(pattern, "/decision"))
}
