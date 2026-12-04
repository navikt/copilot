package api

import (
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// prodRoutesServers is the FLEET_PROD_CALLER_ROUTES value that opens the
// step 3 routes to the prod my-copilot client (ADR 0002).
const prodRoutesServers = "v1-servers"

// maxListLimit is the largest page the prod caller may ask for.
const maxListLimit = 200

// prodCallerRoutes maps each mux pattern the prod my-copilot client may call
// in dev to the query keys that route accepts. Exact patterns, never a prefix
// or a wildcard; a pattern that is not here is 403. mode is
// FLEET_PROD_CALLER_ROUTES: empty or unknown means whoami only.
func prodCallerRoutes(mode string) map[string][]string {
	ns := apisPrefix + "/namespaces/{namespace}/"
	rules := map[string][]string{"GET " + apisPrefix + "/whoami": nil}
	switch mode {
	case "":
	case prodRoutesServers:
		for pattern, keys := range map[string][]string{
			"GET " + apisPrefix + "/mcpservers":               {"limit", "cursor"},
			"GET " + ns + "mcpservers":                        nil,
			"POST " + ns + "mcpservers":                       nil,
			"GET " + ns + "mcpservers/{name}":                 nil,
			"PUT " + ns + "mcpservers/{name}":                 nil,
			"GET " + ns + "mcpservers/{name}/history":         nil,
			"GET " + ns + "mcpservers/{name}/generations/{n}": nil,
			"GET " + ns + "mcpservercatalogentries/{name}":    nil,
			"GET " + ns + "apps":                              nil,
		} {
			rules[pattern] = keys
		}
	default:
		slog.Warn("FLEET_PROD_CALLER_ROUTES has an unknown value; the prod caller gets whoami only", "value", mode)
	}
	return rules
}

// checkProdCaller refuses a request from the prod client unless its route is
// listed (403) and its query holds only the keys that route accepts (400).
func (s *server) checkProdCaller(r *http.Request) error {
	keys, ok := s.prodCaller[r.Pattern]
	if method, _, _ := strings.Cut(r.Pattern, " "); !ok || r.Method != method {
		return stErr(http.StatusForbidden, ReasonUnknownClient, "this client may not call this route")
	}
	if r.URL.RawQuery == "" {
		return nil
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return stErr(http.StatusBadRequest, ReasonBadRequest, "malformed query")
	}
	for k, v := range q {
		if len(v) != 1 || !validProdQuery(keys, k, v[0]) {
			return stErr(http.StatusBadRequest, ReasonBadRequest, "unsupported query parameter %q", k)
		}
	}
	return nil
}

func validProdQuery(keys []string, k, v string) bool {
	switch {
	case k == "limit" && slices.Contains(keys, k):
		n, err := strconv.Atoi(v)
		return err == nil && n >= 1 && n <= maxListLimit
	case k == "cursor" && slices.Contains(keys, k):
		return v != "" && len(v) <= 2048
	}
	return false
}
