package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

// API v1alpha1 (#2748, design: copilot-intern fleet/api-v1alpha1.md v0.6).
// Kubernetes-shaped JSON over REST on Postgres. Writing a spec proposes it;
// another person in the owner team approves the exact content by generation
// and contentHash.

const (
	apiGroup        = "fleet.nav.no"
	apiGroupVersion = apiGroup + "/v1alpha1"
	apisPrefix      = "/apis/" + apiGroupVersion
)

type apisRequestKey struct{}

type apisRequest struct {
	environment, correlationID string
}

// Actor is who did something. A User is shown by displayName and team, never
// by NAVident or oid (#3717); Name is set only for an Application or System.
type Actor struct {
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
	ClientID string `json:"clientID,omitempty"`
	// DisplayName is the person's name from person_names, empty when unknown.
	DisplayName string `json:"displayName,omitempty"`
	// Team is the team the actor acted in, so a person without a known name
	// still has something to show (#3717).
	Team string `json:"team,omitempty"`
	// Self is true when the actor is the caller, so the UI can spot its own submissions without the NAVident.
	Self bool `json:"self,omitempty"`
}

// identInDetail finds a NAVident anywhere in a string, also after _ - or . (Kari_A123456), but not inside a
// longer run of letters and digits such as a content hash.
var identInDetail = regexp.MustCompile(`(?:^|[^A-Za-z0-9])[A-Za-z][0-9]{6}(?:$|[^0-9])`)

// identInText is identInDetail or a UUID; a stored name holding either is not shown.
var identInText = regexp.MustCompile(identInDetail.String() + `|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-`)

// actorCtx is what newActor needs from the request: the caller's oid, to set Self, and the operator team,
// the team an operator approval was made in.
type actorCtx struct{ oid, operatorTeam string }

type actorCtxKey struct{}

func operatorTeamOf(ctx context.Context) string {
	a, _ := ctx.Value(actorCtxKey{}).(actorCtx)
	return a.operatorTeam
}

// newActor is the public Actor for a stored actor: kind, ident or app name, the oid (only to set Self), the name from person_names and
// the team it acted in. An unknown kind (rows before 005) gives nil, so the Actor is left out, never guessed.
func newActor(ctx context.Context, kind, name, oid, display, team string) *Actor {
	switch kind {
	case "User":
		if identInText.MatchString(display) {
			display = ""
		}
		a, _ := ctx.Value(actorCtxKey{}).(actorCtx)
		return &Actor{Kind: kind, DisplayName: display, Team: team, Self: a.oid != "" && a.oid == oid}
	case "Application", "CI":
		return &Actor{Kind: "Application", Name: name, Team: team}
	case "System":
		return &Actor{Kind: kind, Name: name}
	}
	return nil
}

// ObjectMeta is the metadata every resource carries. On POST and PUT the
// server ignores uid, generation and creationTimestamp from the client.
type ObjectMeta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace,omitempty"`
	UID               string            `json:"uid,omitempty"`
	ResourceVersion   string            `json:"resourceVersion,omitempty"`
	Generation        int64             `json:"generation,omitempty"`
	CreationTimestamp *time.Time        `json:"creationTimestamp,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	Annotations       map[string]string `json:"annotations,omitempty"`
}

// Condition is metav1.Condition.
type Condition struct {
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason"`
	Message            string    `json:"message,omitempty"`
	ObservedGeneration int64     `json:"observedGeneration"`
	LastTransitionTime time.Time `json:"lastTransitionTime"`
}

func cond(typ string, ok bool, reason string, gen int64, at time.Time) Condition {
	st := "False"
	if ok {
		st = "True"
	}
	return Condition{Type: typ, Status: st, Reason: reason, ObservedGeneration: gen, LastTransitionTime: at.UTC()}
}

// Cause is one entry of metav1.StatusDetails.causes.
type Cause struct {
	Field   string `json:"field,omitempty"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// statusError is a refusal answered as metav1.Status.
type statusError struct {
	code   int
	reason string
	msg    string
	causes []Cause
}

func (e *statusError) Error() string { return e.msg }

func stErr(code int, reason, format string, a ...any) *statusError {
	return &statusError{code: code, reason: reason, msg: fmt.Sprintf(format, a...)}
}

func invalid(field, format string, a ...any) *statusError {
	msg := fmt.Sprintf(format, a...)
	return &statusError{code: http.StatusUnprocessableEntity, reason: ReasonInvalid, msg: msg, causes: []Cause{{Field: field, Reason: "FieldValueInvalid", Message: msg}}}
}

// because gives a 422 from invalid a more specific reason.
func (e *statusError) because(reason string) *statusError {
	e.reason = reason
	return e
}

func conflict(field, causeReason, format string, a ...any) *statusError {
	msg := fmt.Sprintf(format, a...)
	return &statusError{code: http.StatusConflict, reason: causeReason, msg: msg, causes: []Cause{{Field: field, Reason: causeReason, Message: msg}}}
}

var (
	errV1NotFound = stErr(http.StatusNotFound, ReasonNotFound, "not found")
)

// writeStatus answers err as metav1.Status. An apiError from shared write
// code keeps its code; anything else is 503 and is logged, not shown.
func writeStatus(w http.ResponseWriter, r *http.Request, kind string, err error) {
	if err == nil {
		return
	}
	se, ok := errors.AsType[*statusError](err)
	if !ok {
		if ae, isAPI := errors.AsType[*apiError](err); isAPI {
			se = &statusError{code: ae.code, reason: ae.reason, msg: ae.msg}
		} else {
			// Strip line breaks: path and err carry request-derived text (CodeQL go/log-injection).
			clean := strings.NewReplacer("\n", " ", "\r", " ")
			slog.Error("v1alpha1 request failed", "path", clean.Replace(r.URL.Path), "error", clean.Replace(err.Error()))
			se = stErr(http.StatusServiceUnavailable, ReasonServiceUnavailable, "database or team lookup unavailable")
		}
	}
	// A rejected write is otherwise invisible: my-copilot shows a message, nothing is logged (#3340). No caller identity.
	// Only 409 and 422: they come after the caller passed authentication and the team check.
	if r.Method != http.MethodGet && r.Method != http.MethodHead && (se.code == http.StatusConflict || se.code == http.StatusUnprocessableEntity) {
		clean := strings.NewReplacer("\n", " ", "\r", " ")
		request, _ := r.Context().Value(apisRequestKey{}).(apisRequest)
		slog.Info("v1alpha1 write rejected", "method", r.Method, "code", se.code, "reason", se.reason, "kind", kind,
			"namespace", clean.Replace(r.PathValue("namespace")), "name", clean.Replace(r.PathValue("name")), "correlationId", request.correlationID)
	}
	if se.code == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	}
	body := map[string]any{"apiVersion": "v1", "kind": "Status", "status": "Failure", "code": se.code, "reason": se.reason, "message": se.msg}
	if kind != "" || len(se.causes) > 0 {
		details := map[string]any{"group": apiGroup}
		if kind != "" {
			details["kind"] = kind
		}
		if n := r.PathValue("name"); n != "" {
			details["name"] = n
		}
		if len(se.causes) > 0 {
			details["causes"] = se.causes
		}
		body["details"] = details
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(se.code)
	_ = json.NewEncoder(w).Encode(body)
}

func writeObject(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// caller is the person behind a /apis request.
type caller struct {
	Kind  string // "" is User; System only for seeding
	Ident string
	Oid   string
	Teams []string
	// ClientID is the ordering app's azp for a delegated request,
	// "" for a person via my-copilot.
	ClientID string
	// TokenExp is the bearer token's verified expiry; zero when the token had none.
	TokenExp time.Time
	// teamsNow looks the caller's teams up again, for checks during a long request such as an event stream.
	teamsNow func(context.Context) ([]string, error)
	// Azp is the authenticated token's azp on every route, recorded in the
	// audit row's actor_client_id.
	Azp string
	// CI marks a CI submission (the fleet-deploy applyset path): its origin
	// is CI even when a person's identity comes with it.
	CI bool
	// BindingUID and CIActorID identify a CI submission: the repository
	// binding it came through and GitHub's numeric actor_id.
	BindingUID string
	CIActorID  int64
	// CIAudit is added to every audit row a CI caller writes (sha, run_id, ...).
	CIAudit map[string]any
}

// An MCPServer generation's origin: a person in /fleet, or CI. CI is never
// self-approved (design part 9 B3).
const originPerson, originCI = "person", "ci"

// origin is person only for a person via my-copilot (kind User, no app
// client, not marked CI); anything else is CI.
func (c caller) origin() string {
	if c.Kind == "" && c.ClientID == "" && c.Oid != "" && !c.CI {
		return originPerson
	}
	return originCI
}

func (c caller) in(team string) bool { return slices.Contains(c.Teams, team) }

func (c caller) actor() Actor {
	if c.Kind != "" {
		return Actor{Kind: c.Kind, Name: c.Ident}
	}
	return Actor{Kind: "User", Name: c.Ident}
}

type apisHandler func(w http.ResponseWriter, r *http.Request, c caller, db *DB) error

// apisFor guards a person route. Every step fails closed: a token without a
// person, an oid or the right azp is 401; Texas, the team lookup or the
// database unavailable is 503. Membership is checked by the handler, before
// any lookup. delegated also lets a person's token from another app
// through, with caller.ClientID set. dryOK allows ?dryRun=All. Teams are looked up for both, so an
// order through the app can require membership of the profile's team (F148).
func (s *server) apisFor(a *auth.Authz, adminClientID string, teams auth.TeamDirectory, kind string, delegated, dryOK bool, h apisHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Always server-made: a caller-supplied value could carry personal data into audit and logs.
		var id [16]byte
		_, _ = rand.Read(id[:])
		request := apisRequest{correlationID: hex.EncodeToString(id[:])}
		if s.cluster == "dev-gcp" || s.cluster == "prod-gcp" {
			request.environment = s.cluster
		}
		w.Header().Set("X-Correlation-ID", request.correlationID)
		r = r.WithContext(context.WithValue(r.Context(), apisRequestKey{}, request))
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		ident, email, oid, azp, displayName, tokExp, err := a.Orderer(ctx, r.Header.Get("Authorization"), adminClientID, delegated)
		smoke := false
		if errors.Is(err, auth.ErrAppToken) && s.smokeClientID != "" {
			// Only an app token reaches here, so a person token never becomes the smoke.
			if oid, err = a.Smoke(ctx, r.Header.Get("Authorization"), s.smokeClientID); err == nil {
				smoke, ident, azp = true, smokeIdent, s.smokeClientID
			}
		}
		if err == nil && !smoke && s.smokeClientID != "" && azp == s.smokeClientID {
			// A person's token through fleet-smoke would act as that person with the smoke's client; refuse it.
			writeStatus(w, r, kind, stErr(http.StatusForbidden, ReasonForbidden, "the smoke client takes only its own app token"))
			return
		}
		if errors.Is(err, auth.ErrAppToken) && kind == "repositorybindings" {
			writeStatus(w, r, kind, stErr(http.StatusUnauthorized, ReasonPersonTokenRequired, "repository bindings take a person's token, not an app token"))
			return
		}
		if errors.Is(err, auth.ErrUnauthorized) {
			writeStatus(w, r, kind, stErr(http.StatusUnauthorized, ReasonPersonTokenRequired, "a person's token with NAVident and oid is required"))
			return
		}
		if err != nil {
			writeStatus(w, r, kind, err)
			return
		}
		if a.IsExtraAdmin(adminClientID, azp) {
			if err = s.checkProdCaller(r, oid); err != nil {
				writeStatus(w, r, kind, err)
				return
			}
		}
		if ns, name := r.PathValue("namespace"), r.PathValue("name"); (ns != "" && !dnsLabelRegex.MatchString(ns)) || (name != "" && !dnsLabelRegex.MatchString(name)) {
			writeStatus(w, r, kind, stErr(http.StatusBadRequest, ReasonBadRequest, "namespace and name must be lowercase DNS labels"))
			return
		}
		c := caller{Ident: ident, Oid: oid, Azp: azp, TokenExp: tokExp}
		if smoke {
			c.Kind, c.Teams = "Application", []string{smokeTeam}
			c.teamsNow = func(context.Context) ([]string, error) { return []string{smokeTeam}, nil }
			if err = s.checkSmoke(ctx, r, c); err != nil {
				writeStatus(w, r, kind, err)
				return
			}
		} else {
			if !a.IsAdmin(adminClientID, azp) {
				c.ClientID = azp
			}
			c.teamsNow = func(ctx context.Context) ([]string, error) { return teams.Teams(ctx, email) }
			if c.Teams, err = teams.Teams(ctx, email); err != nil {
				writeStatus(w, r, kind, fmt.Errorf("team lookup: %w", err))
				return
			}
		}
		var db *DB
		if box := s.store.Load(); box != nil {
			db, _ = box.snapshotStore.(*DB)
		}
		if db == nil {
			writeStatus(w, r, kind, errDBUnavailable)
			return
		}
		ctx = context.WithValue(ctx, actorCtxKey{}, actorCtx{oid, s.operatorTeam})
		dry, err := parseDryRun(r, dryOK)
		if err != nil {
			writeStatus(w, r, kind, err)
			return
		}
		if dry {
			writeStatus(w, r, kind, dryRun(ctx, w, r, db, func(ctx context.Context, w http.ResponseWriter, r *http.Request, tx *DB) error {
				if displayName != "" {
					// The same display name a real write stores, so the answer shows it too; rolled back with the rest.
					// In a savepoint: a failure is logged and the write goes on, as without dryRun.
					if err := pgx.BeginFunc(ctx, tx.pool, func(sp pgx.Tx) error { return (&DB{pool: sp}).rememberName(ctx, ident, displayName) }); err != nil {
						slog.WarnContext(ctx, "store display name failed", "error", err)
					}
				}
				return h(w, r.WithContext(ctx), c, tx)
			}))
			return
		}
		if r.Method != http.MethodGet && displayName != "" {
			// A missing name only costs the UI a fallback to the team; never block the write.
			if err := db.rememberName(ctx, ident, displayName); err != nil {
				slog.WarnContext(ctx, "store display name failed", "error", err)
			}
		}
		if kind == "agentsessions" && path.Base(r.URL.Path) == "events" && strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			// An event stream outlives the 5 s budget for auth and lookups; it ends when the client goes.
			ctx = context.WithValue(r.Context(), actorCtxKey{}, actorCtx{oid, s.operatorTeam})
		}
		writeStatus(w, r, kind, h(w, r.WithContext(ctx), c, db))
	}
}

// apisRoutes mounts v1alpha1. It needs the admin client.
func (s *server) apisRoutes(mux *http.ServeMux, a *auth.Authz, adminClientID string, teams auth.TeamDirectory) {
	if adminClientID == "" {
		return
	}
	ns := apisPrefix + "/namespaces/{namespace}/"
	routes := []struct {
		pattern, kind string
		h             apisHandler
	}{
		{"GET " + apisPrefix + "/{$}", "", discovery},
		{"GET " + apisPrefix + "/whoami", "", whoami},
		{"GET " + ns + "apps", "", listTeamApps(teams)},
		{"GET " + apisPrefix + "/mcpservers", "mcpservers", s.listMyServers},
		{"GET " + ns + "mcpservers", "mcpservers", s.listServersNS},
		{"POST " + ns + "mcpservers", "mcpservers", s.createServer},
		{"GET " + ns + "mcpservers/{name}", "mcpservers", s.getServerV1},
		{"PUT " + ns + "mcpservers/{name}", "mcpservers", s.putServer},
		{"DELETE " + ns + "mcpservers/{name}", "mcpservers", methodNotAllowed},
		{"GET " + ns + "mcpservers/{name}/generations/{n}", "mcpservers", s.getServerGeneration},
		{"POST " + ns + "mcpservers/{name}/approval", "mcpservers", s.approveServer},
		{"POST " + ns + "mcpservers/{name}/revocation", "mcpservers", s.revokeServer},
		{"POST " + ns + "mcpservers/{name}/rollback", "mcpservers", s.rollbackServer},
		{"GET " + ns + "mcpservers/{name}/history", "mcpservers", historyOf("MCPServer", s.teamReader)},
		{"GET " + apisPrefix + "/mcpservercatalogentries", "mcpservercatalogentries", listCatalog},
		{"GET " + ns + "mcpservercatalogentries", "mcpservercatalogentries", listCatalog},
		{"GET " + ns + "mcpservercatalogentries/{name}", "mcpservercatalogentries", getCatalogEntry},
		{"GET " + apisPrefix + "/agentprofiles", "agentprofiles", listAwaitingProfiles},
		{"GET " + ns + "agentprofiles", "agentprofiles", s.listProfilesNS},
		{"POST " + ns + "agentprofiles", "agentprofiles", s.createProfile},
		{"GET " + ns + "agentprofiles/{name}", "agentprofiles", s.getProfile},
		{"PUT " + ns + "agentprofiles/{name}", "agentprofiles", s.putProfile},
		{"DELETE " + ns + "agentprofiles/{name}", "agentprofiles", methodNotAllowed},
		{"GET " + ns + "agentprofiles/{name}/generations/{n}", "agentprofiles", s.getProfileGeneration},
		{"POST " + ns + "agentprofiles/{name}/approval", "agentprofiles", approveProfile},
		{"POST " + ns + "agentprofiles/{name}/revocation", "agentprofiles", s.revokeProfile},
		{"GET " + ns + "agentprofiles/{name}/history", "agentprofiles", historyOf("AgentProfile", s.teamReader)},
		{"GET " + ns + "workloadbindings", "workloadbindings", s.listBindingsNS},
		{"POST " + ns + "workloadbindings", "workloadbindings", s.createWB},
		{"GET " + ns + "workloadbindings/{name}", "workloadbindings", s.getBinding},
		{"PUT " + ns + "workloadbindings/{name}", "workloadbindings", s.putBinding},
		{"DELETE " + ns + "workloadbindings/{name}", "workloadbindings", methodNotAllowed},
		{"POST " + ns + "workloadbindings/{name}/revocation", "workloadbindings", s.revokeBindingHTTP},
		{"GET " + ns + "workloadbindings/{name}/history", "workloadbindings", historyOf("WorkloadBinding", s.teamReader)},
		{"GET " + ns + "repositorybindings", "repositorybindings", listRepoBindings},
		{"POST " + ns + "repositorybindings", "repositorybindings", s.createBinding},
		{"GET " + ns + "repositorybindings/{name}", "repositorybindings", getRepoBinding},
		{"PUT " + ns + "repositorybindings/{name}", "repositorybindings", bindingNotAllowed},
		{"DELETE " + ns + "repositorybindings/{name}", "repositorybindings", bindingNotAllowed},
		{"POST " + ns + "repositorybindings/{name}/revocation", "repositorybindings", revokeBinding},
		{"GET " + ns + "repositorybindings/{name}/history", "repositorybindings", historyOf(bindingKind, bindingGuard)},
		{"GET " + ns + "agentsessions", "agentsessions", s.listSessions},
		{"POST " + ns + "agentsessions", "agentsessions", s.createSession},
		{"GET " + ns + "agentsessions/{name}", "agentsessions", s.getSession},
		{"POST " + ns + "agentsessions/{name}/messages", "agentsessions", s.postMessage},
		{"GET " + ns + "agentsessions/{name}/events", "agentsessions", s.sessionEvents},
		{"GET " + ns + "agentsessions/{name}/inputrequests", "agentsessions", s.listInputRequests},
		{"GET " + ns + "agentsessions/{name}/inputrequests/{id}", "agentsessions", s.listInputRequests},
		{"GET " + ns + "agentsessions/{name}/runs", "agentsessions", s.sessionRuns},
		{"GET " + ns + "agentsessions/{name}/runs/{run}", "agentsessions", s.sessionRuns},
		{"POST " + ns + "agentsessions/{name}/inputrequests/{id}/decision", "agentsessions", s.decideInput},
		{"POST " + ns + "agentsessions/{name}/interruption", "agentsessions", s.stopSession(false)},
		{"POST " + ns + "agentsessions/{name}/termination", "agentsessions", s.stopSession(true)},
	}
	for _, rt := range routes {
		// routeTable decides who may call: a route without a person row is never mounted.
		row := routeTable[rt.pattern]
		if len(row) != 1 || (row[0] != callerPerson && row[0] != callerPersonDelegated) {
			panic(fmt.Sprintf("route %q has no person row in routeTable", rt.pattern))
		}
		td := teams
		if decisionRoute(rt.pattern) {
			td = auth.Uncached(teams)
		}
		h := s.apisFor(a, adminClientID, td, rt.kind, row[0] == callerPersonDelegated, dryRunnable[rt.pattern], rt.h)
		if rt.pattern == "GET "+apisPrefix+"/agentprofiles" {
			h = s.withProfileQueue(h)
		}
		mux.HandleFunc(rt.pattern, h)
	}
}

// withProfileQueue sends ?awaitingOperatorApproval to the operator group's queue, behind its own
// group check. Without the operator group configured the team list answers, which refuses it with 400.
func (s *server) withProfileQueue(team http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if q := s.profileQueue; q != nil && r.URL.Query().Has("awaitingOperatorApproval") {
			q(w, r)
			return
		}
		team(w, r)
	}
}

func methodNotAllowed(_ http.ResponseWriter, _ *http.Request, _ caller, _ *DB) error {
	return stErr(http.StatusMethodNotAllowed, ReasonMethodNotAllowed, "resources are not deleted in v1alpha1; revoke instead")
}

func discovery(w http.ResponseWriter, _ *http.Request, _ caller, _ *DB) error {
	writeObject(w, http.StatusOK, map[string]any{
		"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": apiGroupVersion,
		"resources": discoveryResources(),
	})
	return nil
}

// resourceKinds names the kind behind each resource in routeTable. A resource missing here fails
// TestDiscoveryFromRouteTable, so discovery cannot fall behind the routes.
var resourceKinds = map[string]string{
	"mcpservers": "MCPServer", "mcpservercatalogentries": "MCPServerCatalogEntry", "agentprofiles": "AgentProfile",
	"workloadbindings": "WorkloadBinding", "repositorybindings": "RepositoryBinding",
	"runtimebindings": "RuntimeBinding", "agentsessions": "AgentSession", "killswitches": "KillSwitch", "apps": "TeamApp", "applysets": "ApplySet",
}

// discoveryResource is one entry in discovery. A subresource is "resource/sub", as in Kubernetes.
type discoveryResource struct {
	Name       string   `json:"name"`
	Namespaced bool     `json:"namespaced"`
	Kind       string   `json:"kind"`
	Verbs      []string `json:"verbs"`
}

// notOffered are routes that only refuse (405), so discovery does not offer them.
var notOffered = map[string]bool{"PUT " + apisPrefix + "/namespaces/{namespace}/repositorybindings/{name}": true}

// discoveryResources derives discovery from routeTable: a collection GET is list and POST create, an item
// GET is get and PUT update, anything deeper a subresource. DELETE is never offered (resources are revoked).
// A resource is namespaced when it has routes under namespaces/{namespace}, also if it has a cluster list.
// It lists the whole surface: routes mounted only with the operator group or fleet-ci configured answer
// 404 where they are not.
var discoveryResources = sync.OnceValue(func() []discoveryResource {
	byName := map[string]*discoveryResource{}
	for pattern := range routeTable {
		method, path, _ := strings.Cut(pattern, " ")
		rest, ok := strings.CutPrefix(path, apisPrefix+"/")
		if !ok || method == http.MethodDelete || notOffered[pattern] || rest == "{$}" || rest == "whoami" {
			continue
		}
		rest, namespaced := strings.CutPrefix(rest, "namespaces/{namespace}/")
		seg := strings.Split(rest, "/")
		name, verb := seg[0], ""
		switch {
		case len(seg) == 1 && method == http.MethodGet:
			verb = "list"
		case len(seg) == 1 && method == http.MethodPost:
			verb = "create"
		case len(seg) == 2 && method == http.MethodGet:
			verb = "get"
		case len(seg) == 2 && method == http.MethodPut:
			verb = "update"
		case len(seg) == 2:
			verb = "create"
		case len(seg) == 3 && method == http.MethodGet && hasItemRoute(pattern):
			name, verb = seg[0]+"/"+seg[2], "list"
		case len(seg) <= 4:
			name, verb = seg[0]+"/"+seg[2], map[string]string{http.MethodGet: "get", http.MethodPost: "create"}[method]
		default:
			// .../{name}/inputrequests/{id}/decision is its own subresource, not a create on inputrequests.
			name, verb = seg[0]+"/"+seg[2]+"/"+seg[4], map[string]string{http.MethodGet: "get", http.MethodPost: "create"}[method]
		}
		r := byName[name]
		if r == nil {
			base, sub, _ := strings.Cut(name, "/")
			r = &discoveryResource{Name: name, Kind: resourceKinds[base]}
			if sub == "history" {
				r.Kind = "AuditEvent"
			}
			byName[name] = r
		}
		r.Namespaced = r.Namespaced || namespaced
		if !slices.Contains(r.Verbs, verb) {
			r.Verbs = append(r.Verbs, verb)
		}
	}
	order := []string{"get", "list", "create", "update"}
	out := make([]discoveryResource, 0, len(byName))
	for _, r := range byName {
		slices.SortFunc(r.Verbs, func(a, b string) int { return slices.Index(order, a) - slices.Index(order, b) })
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b discoveryResource) int { return strings.Compare(a.Name, b.Name) })
	return out
})

// hasItemRoute: a GET on a sub-collection that also has GET .../{id} is a list.
func hasItemRoute(pattern string) bool {
	for p := range routeTable {
		method, _, _ := strings.Cut(p, " ")
		if rest, ok := strings.CutPrefix(p, pattern+"/{"); ok && method == http.MethodGet && strings.Count(rest, "/") == 0 {
			return true
		}
	}
	return false
}

// whoami is the only answer that holds an oid: the caller's own.
func whoami(w http.ResponseWriter, _ *http.Request, c caller, _ *DB) error {
	writeObject(w, http.StatusOK, map[string]any{"name": c.Ident, "oid": c.Oid, "teams": nonNil(c.Teams)})
	return nil
}

// memberOf refuses a non-member with 404, so nobody can probe names.
func memberOf(c caller, ns string) error {
	if !c.in(ns) {
		return errV1NotFound
	}
	return nil
}

func pathGeneration(r *http.Request) (int, error) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		return 0, errV1NotFound
	}
	return n, nil
}

// resourceIn is the request shape shared by MCPServer and AgentProfile.
// status is read and dropped, so "get, change, send back" works.
type resourceIn[S any] struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   ObjectMeta      `json:"metadata"`
	Spec       S               `json:"spec"`
	Status     json.RawMessage `json:"status,omitempty"`
}

// decodeResource reads a resource for ns/name (name "" on POST: taken from
// the body). A namespace or name in the body unlike the path is 400, never
// silently overridden.
func decodeResource[S any](w http.ResponseWriter, r *http.Request, kind, ns, name string) (resourceIn[S], error) {
	var in resourceIn[S]
	if err := decodeBody(w, r, &in); err != nil {
		return in, err
	}
	switch {
	case in.APIVersion != apiGroupVersion || in.Kind != kind:
		return in, stErr(http.StatusBadRequest, ReasonKindMismatch, "apiVersion must be %s and kind %s", apiGroupVersion, kind)
	case in.Metadata.Namespace != ns && ns == "":
		return in, stErr(http.StatusBadRequest, ReasonNamespaceMismatch, "%s is cluster-scoped; leave metadata.namespace out", kind)
	case in.Metadata.Namespace != ns:
		return in, stErr(http.StatusBadRequest, ReasonNamespaceMismatch, "metadata.namespace must be %s, as in the path", ns)
	case name != "" && in.Metadata.Name != name:
		return in, stErr(http.StatusBadRequest, ReasonNameMismatch, "metadata.name must be %s, as in the path", name)
	case !dnsLabelRegex.MatchString(in.Metadata.Name):
		return in, invalid("metadata.name", "must be a lowercase DNS label")
	}
	return in, validateMeta(in.Metadata)
}

var (
	labelKeyRe   = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?[A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?$`)
	labelValueRe = regexp.MustCompile(`^([A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?)?$`)
)

// validateMeta applies the Kubernetes rules to labels and annotations. The
// prefix fleet.nav.no/ is reserved for the server.
func validateMeta(m ObjectMeta) error {
	if len(m.Labels) > 32 {
		return invalid("metadata.labels", "at most 32 labels")
	}
	for k, v := range m.Labels {
		if !validMetaKey(k) || !labelValueRe.MatchString(v) {
			return invalid("metadata.labels", "label %q is not a valid Kubernetes label", k)
		}
	}
	size := 0
	for k, v := range m.Annotations {
		if !validMetaKey(k) {
			return invalid("metadata.annotations", "annotation key %q is not valid", k)
		}
		size += len(k) + len(v)
	}
	if size > 16<<10 {
		return invalid("metadata.annotations", "annotations exceed 16 KiB")
	}
	return nil
}

func validMetaKey(k string) bool {
	prefix, _, hasPrefix := strings.Cut(k, "/")
	return labelKeyRe.MatchString(k) && !strings.HasPrefix(k, apiGroup+"/") && (!hasPrefix || len(prefix) <= 253)
}

// requireResourceVersion is the optimistic lock on PUT: missing or stale is 409.
func requireResourceVersion(sent string, current int64) error {
	if sent == "" || sent != strconv.FormatInt(current, 10) {
		return conflict("metadata.resourceVersion", ReasonStaleResourceVersion, "the object has been modified; read it again and apply your changes to the latest version")
	}
	return nil
}

func emptyIfNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func jsonMap(raw string) map[string]string {
	m := map[string]string{}
	_ = json.Unmarshal([]byte(raw), &m)
	if len(m) == 0 {
		return nil
	}
	return m
}

func jsonText(v any) string {
	if v == nil {
		return "{}"
	}
	raw, _ := json.Marshal(v)
	if string(raw) == "null" {
		return "{}"
	}
	return string(raw)
}

// AuditEvent is one history entry. The actor's oid is never shown.
type AuditEvent struct {
	id         int64
	At         time.Time       `json:"at"`
	Actor      *Actor          `json:"actor,omitempty"`
	Action     string          `json:"action"`
	Generation *int            `json:"generation,omitempty"`
	Detail     json.RawMessage `json:"detail,omitempty"`
}

// historyOf serves the audit trail to whoever may read the resource: for an
// MCPServer also the platform team, which approves it.
func historyOf(kind string, reader func(caller, string) error) apisHandler {
	return func(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
		ns, name := r.PathValue("namespace"), r.PathValue("name")
		if err := reader(c, ns); err != nil {
			return err
		}
		limit, after, err := parsePage(r)
		if err != nil {
			return err
		}
		if after.Name != "" {
			return stErr(http.StatusBadRequest, ReasonBadRequest, "invalid continue")
		}
		items, found, err := db.history(r.Context(), kind, ns, name, after.ID, limit+1)
		if err != nil {
			return err
		}
		if !found {
			return errV1NotFound
		}
		writeList(w, "AuditEventList", items[:min(len(items), limit)], len(items) > limit, func(e AuditEvent) serverCursor { return serverCursor{ID: e.id} })
		return nil
	}
}

// listTeamApps answers the team's Nais applications to its members. A
// non-member gets 404 like every other team route; no Console client is 503.
func listTeamApps(teams auth.TeamDirectory) apisHandler {
	return func(w http.ResponseWriter, r *http.Request, c caller, _ *DB) error {
		ns := r.PathValue("namespace")
		if err := memberOf(c, ns); err != nil {
			return err
		}
		l, ok := teams.(auth.AppLister)
		if !ok {
			return stErr(http.StatusServiceUnavailable, ReasonConsoleUnavailable, "the Nais application list is not available here")
		}
		apps, err := l.Apps(r.Context(), ns)
		if err != nil {
			return fmt.Errorf("list apps: %w", err)
		}
		return writePage(w, r, "TeamAppList", apps, func(a auth.TeamApp) serverCursor {
			return serverCursor{Namespace: a.Environment, Name: a.Name}
		})
	}
}
