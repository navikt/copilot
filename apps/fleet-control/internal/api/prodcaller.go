package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
const maxListLimit = maxPageSize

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
			"GET " + apisPrefix + "/mcpservers":               {"limit", "continue"},
			"GET " + ns + "mcpservers":                        {"limit", "continue"},
			"POST " + ns + "mcpservers":                       nil,
			"GET " + ns + "mcpservers/{name}":                 nil,
			"PUT " + ns + "mcpservers/{name}":                 nil,
			"GET " + ns + "mcpservers/{name}/history":         {"limit", "continue"},
			"GET " + ns + "mcpservers/{name}/generations/{n}": nil,
			"GET " + ns + "mcpservercatalogentries/{name}":    nil,
			"GET " + ns + "apps":                              {"limit", "continue"},
		} {
			rules[pattern] = keys
		}
	default:
		slog.Warn("FLEET_PROD_CALLER_ROUTES has an unknown value; the prod caller gets whoami only", "value", mode)
	}
	return rules
}

// prodSubs is FLEET_PROD_CALLER_SUBS: the persons the prod client may act for.
// The zero value is nobody.
type prodSubs struct {
	all    bool
	hashes map[string]bool
}

// parseProdSubs reads a comma list of lowercase sha256 hex of the Entra oid, or
// exactly "all". Empty is nobody. Any other entry is an error, so a typo fails
// startup instead of silently opening or closing access. Same format as
// FLEET_DEV_API_SUBS in my-copilot.
func parseProdSubs(v string) (prodSubs, error) {
	if v == "all" {
		return prodSubs{all: true}, nil
	}
	p := prodSubs{hashes: map[string]bool{}}
	if v == "" {
		return p, nil
	}
	for _, e := range strings.Split(v, ",") {
		e = strings.Trim(e, " \t\r\n") // ASCII only: JS trim() in my-copilot strips more, never less
		if b, err := hex.DecodeString(e); err != nil || len(b) != sha256.Size || e != hex.EncodeToString(b) {
			return prodSubs{}, errors.New(`FLEET_PROD_CALLER_SUBS: every entry must be a lowercase sha256 hex, or the whole value "all"`)
		}
		p.hashes[e] = true
	}
	return p, nil
}

func (p prodSubs) allows(oid string) bool {
	if oid == "" {
		return false
	}
	if p.all {
		return true
	}
	sum := sha256.Sum256([]byte(oid))
	return p.hashes[hex.EncodeToString(sum[:])]
}

// checkProdCaller refuses a request from the prod client unless its route is
// listed (403), the person behind the token is allowed (403) and its query
// holds only the keys that route accepts (400). whoami is open to every person.
func (s *server) checkProdCaller(r *http.Request, oid string) error {
	keys, ok := s.prodCaller[r.Pattern]
	if method, _, _ := strings.Cut(r.Pattern, " "); !ok || r.Method != method {
		return stErr(http.StatusForbidden, ReasonUnknownClient, "this client may not call this route")
	}
	if r.Pattern != "GET "+apisPrefix+"/whoami" && !s.prodSubs.allows(oid) {
		return stErr(http.StatusForbidden, ReasonUnknownClient, "this person may not use the prod client here")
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
	case k == "continue" && slices.Contains(keys, k):
		return v != "" && len(v) <= 2048
	}
	return false
}
