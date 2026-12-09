package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	s.operatorGroup = operatorGroupID
	s.orderer = testOrderer()
	a := testAuthz(t)
	if err := a.WithRuntimeGateway(runtimeGatewayID, "dev-gcp"); err != nil {
		t.Fatal(err)
	}
	if err := a.WithFleetCI(fleetCIID); err != nil {
		t.Fatal(err)
	}
	s.ci, _ = testCIVerifier(t)
	return s.routes(a, adminID, testTeams, testRuntimeAuth(t))
}

func tablePath(pattern string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	return method, strings.NewReplacer("{namespace}", "team-a", "{name}", "x", "{jobId}", "1").Replace(path)
}

// Each row admits exactly its callers: the others get 401 (wrong token kind) or 403 (an app the row does not list).
func TestRouteTableMatrix(t *testing.T) {
	h := tableRoutes(t)
	tokens := map[callerType]string{
		callerGateway:        gatewayID,
		callerRegistry:       registryID,
		callerRuntimeGateway: runtimeGatewayID,
		callerRuntimeWorker:  runtimeID,
		callerFleetCI:        ciEntra,
		callerOperatorGroup:  groupTok(adminID, "A111111", operatorGroupID),
		"person-no-group":    groupTok(adminID, "A111111"),
		"unknown-app":        otherRuntimeID,
	}
	// Written out here, not read from routeTable, so a widened row turns this test red.
	want := map[string][]callerType{
		"GET /apis/fleet.nav.no/v1alpha1/{$}":                                                                      {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/whoami":                                                                   {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/apps":                                              {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/mcpservers":                                                               {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservers":                                        {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservers":                                       {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservers/{name}":                                 {callerPerson},
		"PUT /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservers/{name}":                                 {callerPerson},
		"DELETE /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservers/{name}":                              {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservers/{name}/generations/{n}":                 {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservers/{name}/approval":                       {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservers/{name}/revocation":                     {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservers/{name}/rollback":                       {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservers/{name}/history":                         {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/mcpservercatalogentries":                                                  {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservercatalogentries":                           {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/mcpservercatalogentries/{name}":                    {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/agentprofiles":                                                            {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles":                                     {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles":                                    {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles/{name}":                              {callerPerson},
		"PUT /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles/{name}":                              {callerPerson},
		"DELETE /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles/{name}":                           {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles/{name}/generations/{n}":              {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles/{name}/approval":                    {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles/{name}/revocation":                  {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles/{name}/history":                      {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/workloadbindings":                                  {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/workloadbindings":                                 {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/workloadbindings/{name}":                           {callerPerson},
		"PUT /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/workloadbindings/{name}":                           {callerPerson},
		"DELETE /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/workloadbindings/{name}":                        {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/workloadbindings/{name}/revocation":               {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/workloadbindings/{name}/history":                   {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/repositorybindings":                                {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/repositorybindings":                               {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/repositorybindings/{name}":                         {callerPerson},
		"PUT /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/repositorybindings/{name}":                         {callerPerson},
		"DELETE /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/repositorybindings/{name}":                      {callerPerson},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/repositorybindings/{name}/history":                 {callerPerson},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/repositorybindings/{name}/revocation":             {callerPerson},
		"GET /internal/v1/snapshots/routes":                                                                        {callerGateway},
		"GET /internal/v1/snapshots/registry":                                                                      {callerRegistry},
		"GET /internal/v1/runtime/leases":                                                                          {callerRuntimeGateway, callerGateway},
		"POST /internal/v1/runtime/leases/budget":                                                                  {callerRuntimeGateway},
		"GET /internal/v1/runtime/orderertokens":                                                                   {callerGateway},
		"POST /runtime/v1/claim":                                                                                   {callerRuntimeWorker},
		"POST /runtime/v1/heartbeat":                                                                               {callerRuntimeWorker},
		"POST /runtime/v1/complete":                                                                                {callerRuntimeWorker},
		"POST /runtime/v1/fail":                                                                                    {callerRuntimeWorker},
		"POST /apis/fleet.nav.no/v1alpha1/applysets":                                                               {callerFleetCI},
		"GET /apis/fleet.nav.no/v1alpha1/killswitches":                                                             {callerOperatorGroup},
		"GET /apis/fleet.nav.no/v1alpha1/killswitches/global":                                                      {callerOperatorGroup},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/killswitches/team":                                 {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/killswitches/global/engage":                                              {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/killswitches/global/release":                                             {callerOperatorGroup},
		"GET /apis/fleet.nav.no/v1alpha1/killswitches/ci":                                                          {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/killswitches/ci/engage":                                                  {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/killswitches/ci/release":                                                 {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/killswitches/team/engage":                         {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/killswitches/team/release":                        {callerOperatorGroup},
		"GET /apis/fleet.nav.no/v1alpha1/runtimebindings":                                                          {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/runtimebindings":                                                         {callerOperatorGroup},
		"GET /apis/fleet.nav.no/v1alpha1/runtimebindings/{name}":                                                   {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/runtimebindings/{name}/approval":                                         {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/runtimebindings/{name}/revocation":                                       {callerOperatorGroup},
		"GET /apis/fleet.nav.no/v1alpha1/workloadbindings":                                                         {callerOperatorGroup},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/workloadbindings/{name}/operatorapproval":          {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/workloadbindings/{name}/operatorapproval":         {callerOperatorGroup},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles/{name}/operatorapproval":             {callerOperatorGroup},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles/{name}/operatorapproval":            {callerOperatorGroup},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions":                                     {callerPersonDelegated},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions":                                    {callerPersonDelegated},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions/{name}":                              {callerPersonDelegated},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions/{name}/messages":                    {callerPersonDelegated},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions/{name}/events":                       {callerPersonDelegated},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions/{name}/inputrequests":                {callerPersonDelegated},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions/{name}/inputrequests/{id}":           {callerPersonDelegated},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions/{name}/runs":                         {callerPersonDelegated},
		"GET /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions/{name}/runs/{run}":                   {callerPersonDelegated},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions/{name}/inputrequests/{id}/decision": {callerPersonDelegated},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions/{name}/interruption":                {callerPersonDelegated},
		"POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentsessions/{name}/termination":                 {callerPersonDelegated},
	}
	if len(want) != len(routeTable) {
		t.Errorf("routeTable has %d routes, want %d", len(routeTable), len(want))
	}
	// Compared row by row, not only through the handler: a wrapper's own 403 can hide a widened row.
	for pattern, row := range routeTable {
		if !slices.Equal(row, want[pattern]) {
			t.Errorf("routeTable[%q] = %v, want %v", pattern, row, want[pattern])
		}
	}
	for pattern, allowed := range want {
		if allowed[0] == callerPerson || allowed[0] == callerPersonDelegated {
			continue // apisFor and the handlers decide; TestEveryTableRouteMounted checks they are mounted
		}
		method, path := tablePath(pattern)
		isPerson := func(c callerType) bool { return c == callerOperatorGroup || c == "person-no-group" }
		personRoute := isPerson(allowed[0])
		for typ, tok := range tokens {
			got := do(t, h, method, path, tok, "{}").Code
			switch {
			// fleet-ci passes the gate, then lacks the GitHub token: 401. Every other caller there: 403.
			case allowed[0] == callerFleetCI:
				want := http.StatusForbidden
				if typ == callerFleetCI {
					want = http.StatusUnauthorized
				}
				if got != want {
					t.Errorf("%s as %s: status %d, want %d", pattern, typ, got, want)
				}
			case slices.Contains(allowed, typ):
				if got == http.StatusUnauthorized || got == http.StatusForbidden || got == http.StatusNotFound {
					t.Errorf("%s as %s: status %d, want admitted", pattern, typ, got)
				}
			// ciGuard keeps fleet-ci off every other route, person routes included.
			case typ == callerFleetCI:
				if got != http.StatusForbidden {
					t.Errorf("%s as %s: status %d, want 403", pattern, typ, got)
				}
			case personRoute != isPerson(typ):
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
	method, path := tablePath("POST /apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/killswitches/team/engage")
	for _, tok := range []string{delegated("A111111"), claimsTok(map[string]any{"idtyp": "app"}, adminID, "A111111", operatorGroupID)} {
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

// Fails when a route is mounted on a mux directly instead of through gate.handle. Every registration
// must be classified: one of the three open literals, or one of the two /apis loops in apis.go, whose
// patterns are all built from apisPrefix. Anything else, literal or not, with or without a method, fails.
func TestRouteTableCoversHandlers(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	open := map[string]bool{`"GET /health"`: true, `"GET /ready"`: true, `"GET /metrics"`: true}
	apisLoops := map[string]bool{"rt.pattern": true}
	direct := regexp.MustCompile(`\.Handle(?:Func)?\(\s*([^,]+),`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "authtable.go" {
			continue
		}
		src, rerr := os.ReadFile(f) //nolint:gosec // f is a file in this package from filepath.Glob
		if rerr != nil {
			t.Fatal(rerr)
		}
		for _, m := range direct.FindAllStringSubmatch(string(src), -1) {
			arg := strings.TrimSpace(m[1])
			if allowed := open[arg] || (f == "apis.go" && apisLoops[arg]); !allowed {
				t.Errorf("%s: %s is mounted outside routeTable", f, arg)
			}
		}
	}
	checkAPIsPatterns(t)
	src, err := os.ReadFile("handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`g\.handle\("([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		if _, ok := routeTable[m[1]]; !ok {
			t.Errorf("%s is not in routeTable", m[1])
		}
	}
}

// checkAPIsPatterns requires every route pattern in apis.go to be built from apisPrefix (directly or via ns),
// so the loops there can never mount a /internal, /runtime or /admin path.
func checkAPIsPatterns(t *testing.T) {
	t.Helper()
	src, err := os.ReadFile("apis.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `ns := apisPrefix + "/namespaces/{namespace}/"`) {
		t.Error("apis.go: ns is no longer built from apisPrefix")
	}
	// A literal that starts with a method or a slash and is not itself appended (+ "...") starts a pattern;
	// it must be a method followed by + apisPrefix or + ns.
	lit := regexp.MustCompile(`(\+\s*)?"((?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) [^"]*|/[^"]*)"(\s*\+\s*(\w+))?`)
	for _, m := range lit.FindAllStringSubmatch(string(src), -1) {
		// Not patterns: the apisPrefix definition, the ns suffix and the "/" separator in label checks.
		if m[1] != "" || m[2] == "/" || m[2] == "/apis/" || strings.HasPrefix(m[2], "/namespaces/") {
			continue
		}
		if !strings.HasSuffix(m[2], " ") || (m[4] != "apisPrefix" && m[4] != "ns") {
			t.Errorf("apis.go: pattern %s is not built from apisPrefix", m[0])
		}
	}
}

// The wrappers refuse a request the table did not admit as their caller type, before team or database access.
func TestRouteTableWrappersNeedTheirCaller(t *testing.T) {
	s := newServer()
	reached := false
	runtimeH := s.runtimeRoute(func(http.ResponseWriter, *http.Request, runStore, string) error { reached = true; return nil })
	groupH := s.operator(func(http.ResponseWriter, *http.Request, caller, *DB) error { reached = true; return nil })
	for name, c := range map[string]*tableCaller{"none": nil, "gateway": {typ: callerGateway}, "worker": {typ: callerRuntimeWorker}, "group": {typ: callerOperatorGroup}} {
		for hname, h := range map[string]http.HandlerFunc{"runtime": runtimeH, "group": groupH} {
			if (hname == "runtime" && name == "worker") || (hname == "group" && name == "group") {
				continue
			}
			req := httptest.NewRequest(http.MethodPost, "/runtime/v1/claim", nil)
			req.SetPathValue("namespace", "team-a")
			if c != nil {
				req = req.WithContext(context.WithValue(req.Context(), callerCtxKey{}, c))
			}
			rec := httptest.NewRecorder()
			h(rec, req)
			if rec.Code != http.StatusForbidden || reached {
				t.Errorf("%s as %s: status %d, reached %v; want 403", hname, name, rec.Code, reached)
			}
		}
	}
}

func TestRuntimeAuthRefusesEmptyClientID(t *testing.T) {
	if ra, err := newRuntimeAuth(testAuthz(t), "=team-a", ""); err == nil || ra != nil {
		t.Errorf("newRuntimeAuth accepted an entry without a client id")
	}
}

func TestRouteTableRefusesMixedOperatorGroupRow(t *testing.T) {
	const pattern = "GET /internal/v1/mixed"
	routeTable[pattern] = []callerType{callerGateway, callerOperatorGroup}
	defer delete(routeTable, pattern)
	defer func() {
		if recover() == nil {
			t.Error("gate.handle mounted a row that mixes the operator group with another type")
		}
	}()
	gate{mux: http.NewServeMux(), a: testAuthz(t)}.handle(pattern, func(http.ResponseWriter, *http.Request) {})
}

// Every row is mounted: no route in the table falls through to the mux's 404, and none answers without a token.
func TestEveryTableRouteMounted(t *testing.T) {
	h := tableRoutes(t)
	for pattern := range routeTable {
		method, path := tablePath(pattern)
		path = strings.Replace(path, "{$}", "", 1)
		rec := do(t, h, method, path, "", "{}")
		if rec.Body.String() == "404 page not found\n" || (rec.Code == http.StatusMethodNotAllowed && !strings.Contains(rec.Body.String(), "Status")) {
			t.Errorf("%s is in routeTable but not mounted: %d", pattern, rec.Code)
		}
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without token: %d, want 401", pattern, rec.Code)
		}
	}
}

func TestGateRefusesPersonRow(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("gate.handle mounted a person route, which would take app tokens")
		}
	}()
	gate{mux: http.NewServeMux(), a: testAuthz(t)}.handle("GET "+apisPrefix+"/whoami", func(http.ResponseWriter, *http.Request) {})
}

func TestDiscoveryFromRouteTable(t *testing.T) {
	got := map[string]discoveryResource{}
	for _, r := range discoveryResources() {
		if r.Kind == "" {
			t.Errorf("%s has no kind in resourceKinds", r.Name)
		}
		got[r.Name] = r
	}
	for name, want := range map[string]discoveryResource{
		"runtimebindings":            {Name: "runtimebindings", Kind: "RuntimeBinding", Verbs: []string{"get", "list", "create"}},
		"runtimebindings/revocation": {Name: "runtimebindings/revocation", Kind: "RuntimeBinding", Verbs: []string{"create"}},
		"mcpservers":                 {Name: "mcpservers", Namespaced: true, Kind: "MCPServer", Verbs: []string{"get", "list", "create", "update"}},
		"agentprofiles/generations":  {Name: "agentprofiles/generations", Namespaced: true, Kind: "AgentProfile", Verbs: []string{"get"}},
		"killswitches":               {Name: "killswitches", Namespaced: true, Kind: "KillSwitch", Verbs: []string{"get", "list"}},
		"apps":                       {Name: "apps", Namespaced: true, Kind: "TeamApp", Verbs: []string{"list"}},
		"applysets":                  {Name: "applysets", Kind: "ApplySet", Verbs: []string{"create"}},
		"repositorybindings":         {Name: "repositorybindings", Namespaced: true, Kind: "RepositoryBinding", Verbs: []string{"get", "list", "create"}},
		"agentprofiles/history":      {Name: "agentprofiles/history", Namespaced: true, Kind: "AuditEvent", Verbs: []string{"get"}},
		// Guard: hasItemRoute and the deeper-subresource case (reverted, inputrequests shows get and create).
		"agentsessions/inputrequests":          {Name: "agentsessions/inputrequests", Namespaced: true, Kind: "AgentSession", Verbs: []string{"get", "list"}},
		"agentsessions/inputrequests/decision": {Name: "agentsessions/inputrequests/decision", Namespaced: true, Kind: "AgentSession", Verbs: []string{"create"}},
		"agentsessions/runs":                   {Name: "agentsessions/runs", Namespaced: true, Kind: "AgentSession", Verbs: []string{"get", "list"}},
		"agentsessions/events":                 {Name: "agentsessions/events", Namespaced: true, Kind: "AgentSession", Verbs: []string{"get"}},
	} {
		if g := got[name]; g.Name != want.Name || g.Namespaced != want.Namespaced || g.Kind != want.Kind || !slices.Equal(g.Verbs, want.Verbs) {
			t.Errorf("%s = %+v, want %+v", name, g, want)
		}
	}
	if _, ok := got["whoami"]; ok {
		t.Error("whoami is not a resource")
	}
}

// The discovery answer keeps the Kubernetes kind, so a standard client can read it.
func TestDiscoveryAnswer(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := discovery(rec, httptest.NewRequest(http.MethodGet, "/", nil), caller{}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rec.Body.String(), `{"apiVersion":"v1","groupVersion":"fleet.nav.no/v1alpha1","kind":"APIResourceList","resources":[`) {
		t.Fatalf("discovery: %s", rec.Body)
	}
}

// apisRoutes refuses a team route whose row is not a person row: the table, not the route list, decides.
func TestAPIsRoutesNeedPersonRow(t *testing.T) {
	const p = "GET " + apisPrefix + "/whoami"
	old := routeTable[p]
	t.Cleanup(func() { routeTable[p] = old })
	for _, row := range [][]callerType{nil, {callerGateway}, {callerPerson, callerGateway}} {
		routeTable[p] = row
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("row %v: apisRoutes mounted whoami", row)
				}
			}()
			newServer().apisRoutes(http.NewServeMux(), testAuthz(t), adminID, testTeams)
		}()
	}
}

// Approval, revocation, rollback and input decisions use a fresh team lookup; reads do not.
func TestDecisionRoute(t *testing.T) {
	ns := apisPrefix + "/namespaces/{namespace}/"
	for pattern, want := range map[string]bool{
		"POST " + ns + "mcpservers/{name}/approval":                       true,
		"POST " + ns + "agentprofiles/{name}/revocation":                  true,
		"POST " + ns + "mcpservers/{name}/rollback":                       true,
		"POST " + ns + "agentsessions/{name}/inputrequests/{id}/decision": true,
		"GET " + ns + "mcpservers/{name}":                                 false,
		"POST " + ns + "mcpservers":                                       false,
	} {
		if _, ok := routeTable[pattern]; !ok {
			t.Errorf("%s is not a route", pattern)
		}
		if got := decisionRoute(pattern); got != want {
			t.Errorf("%s: got %v, want %v", pattern, got, want)
		}
	}
}
