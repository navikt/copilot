package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/navikt/copilot/fleet-control/internal/auth"
	"github.com/navikt/copilot/fleet-control/internal/model"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

var dataCategories = []string{"Aapen", "Intern", "Fortrolig"}

// validateServerSpec returns the normalised spec and the Server used to write the snapshot columns.
// ci marks fleet-deploy (applysets), which may not request a vendor name.
func validateServerSpec(cluster, platform, ns, name string, spec MCPServerSpec, ci bool) (MCPServerSpec, model.Server, error) {
	switch {
	case spec.DataCategory == "StrengtFortrolig":
		return spec, model.Server{}, invalid("spec.dataCategory", "StrengtFortrolig needs its own risk assessment and approval first")
	case spec.DataCategory == "" && spec.Upstream == nil:
		// A server without upstream needs no class; adding a route without one is refused below.
	case !slices.Contains(dataCategories, spec.DataCategory):
		return spec, model.Server{}, invalid("spec.dataCategory", "spec.dataCategory must be one of %s", strings.Join(dataCategories, ", "))
	}
	if len(spec.AllowedTools) > maxServerTools {
		return spec, model.Server{}, invalid("spec.allowedTools", "spec.allowedTools lists at most %d tools", maxServerTools)
	}
	if len(spec.Readme) > maxReadmeBytes {
		return spec, model.Server{}, invalid("spec.readme", "spec.readme is at most %d bytes", maxReadmeBytes)
	}
	if len(spec.Tools) > len(spec.AllowedTools) {
		return spec, model.Server{}, invalid("spec.tools", "spec.tools has more entries than allowedTools")
	}
	allowed := make(map[string]bool, len(spec.AllowedTools))
	for _, t := range spec.AllowedTools {
		allowed[t] = true
	}
	seen := make(map[string]bool, len(spec.Tools))
	for _, t := range spec.Tools {
		switch {
		case !allowed[t.Name] || seen[t.Name]:
			return spec, model.Server{}, invalid("spec.tools", "%q is not in allowedTools, or is listed twice", t.Name)
		case len(t.Description) > maxToolDescriptionBytes:
			return spec, model.Server{}, invalid("spec.tools.description", "tool %s: description is at most %d bytes", t.Name, maxToolDescriptionBytes)
		}
		seen[t.Name] = true
	}
	spec.Tools = slices.SortedFunc(slices.Values(spec.Tools), func(a, b ToolDoc) int { return strings.Compare(a.Name, b.Name) })
	if len(spec.Tools) == 0 {
		spec.Tools = nil
	}
	for t, risk := range spec.ToolRisk {
		if !allowed[t] || riskRank[risk] == 0 {
			return spec, model.Server{}, invalid("spec.toolRisk", "%q: tool must be in allowedTools and risk read, propose or write", t)
		}
	}
	if spec.DefaultRisk != "" && riskRank[spec.DefaultRisk] == 0 {
		return spec, model.Server{}, invalid("spec.defaultRisk", "must be read, propose or write")
	}
	resolved := model.ResolveToolRisk(spec.AllowedTools, spec.ToolRisk, spec.DefaultRisk)
	if err := validateConfidentialToolRisk(spec, resolved); err != nil {
		return spec, model.Server{}, err
	}
	if len(spec.ToolRisk) == 0 {
		spec.ToolRisk = nil
	}
	if spec.ConsumerAccess == accessApproveAll {
		spec.ConsumerAccess = ""
	}
	if err := validateConsumerAccess(spec); err != nil {
		return spec, model.Server{}, err
	}
	if spec.RosRef != strings.TrimSpace(spec.RosRef) || len(spec.RosRef) > maxRosRefBytes {
		return spec, model.Server{}, invalid("spec.rosRef", "spec.rosRef has no surrounding spaces and is at most %d bytes", maxRosRefBytes)
	}
	// Outside dev-* (an unset cluster included) write tools need a ROS.
	if !auth.DevCluster(cluster) && spec.RosRef == "" && slices.ContainsFunc(spec.AllowedTools, func(t string) bool { return toolRiskOf(resolved, t) == "write" }) {
		return spec, model.Server{}, invalid("spec.rosRef", "the MCP server has write tools, and prod requires a risk assessment (ROS): set spec.rosRef to its link, or set spec.defaultRisk or spec.toolRisk to read or propose for tools that do not write").because(ReasonRosRequired)
	}
	if err := registryKeyCase(spec.Registry); err != nil {
		return spec, model.Server{}, err
	}
	if err := validateAuth(spec); err != nil {
		return spec, model.Server{}, err
	}
	var route *model.Route
	if u := spec.Upstream; u != nil {
		if !dnsLabelRegex.MatchString(u.App) {
			return spec, model.Server{}, invalid("spec.upstream.app", "must be a lowercase DNS label")
		}
		if len(spec.AllowedTools) == 0 {
			return spec, model.Server{}, invalid("spec.allowedTools", "upstream needs at least one allowed tool")
		}
		if err := model.ValidateTools(spec.AllowedTools); err != nil {
			return spec, model.Server{}, invalid("spec.allowedTools", "%v", err)
		}
		if err := model.ValidateUpstreamURL(u.URL, ns, u.App); err != nil {
			return spec, model.Server{}, invalid("spec.upstream.url", "%v", err)
		}
		spec.AllowedTools = slices.Sorted(slices.Values(spec.AllowedTools))
		route = &model.Route{Target: cluster + ":" + ns + ":" + u.App, UpstreamURL: u.URL, Enabled: true, Tools: spec.AllowedTools}
	} else if len(spec.AllowedTools) > 0 {
		return spec, model.Server{}, invalid("spec.allowedTools", "allowedTools needs upstream")
	}
	sv, err := validateServer(cluster, ns, name, route, spec.Registry)
	if err != nil {
		return spec, model.Server{}, invalid("spec", "%v", err)
	}
	if sv.RegistryName != "" && !registryNameUsable(platform, ns, sv.RegistryName, spec.Upstream == nil, ci) {
		return spec, model.Server{}, invalid("spec.registry.name", "%q is not yours: team %s may use no.nav.%s/<name> or io.github.navikt/%s. A name outside no.nav. and io.github.navikt, such as a vendor's, can be requested in /fleet for a server without upstream, and team copilot approves it", sv.RegistryName, ns, ns, ns).because(ReasonRegistryNameNotYours)
	}
	if sv.Route != nil {
		sv.Route.ToolRisk = resolved
	}
	return spec, sv, nil
}

func validateConfidentialToolRisk(spec MCPServerSpec, resolved map[string]string) error {
	if spec.DataCategory == "Fortrolig" && slices.ContainsFunc(spec.AllowedTools, func(t string) bool { return toolRiskOf(resolved, t) == "write" }) {
		return invalid("spec.toolRisk", "servers with spec.dataCategory Fortrolig cannot have write tools: remove write tools from spec.allowedTools. Change spec.defaultRisk or spec.toolRisk to read or propose only for tools that do not write")
	}
	return nil
}

// Consumer access levels (F183), strictest first. Unset is ApproveAll.
const (
	accessApproveAll    = "ApproveAll"
	accessApproveWrites = "ApproveWrites"
	accessOpen          = "Open"
)

// validateConsumerAccess refuses an unknown level, and Open on a server whose
// data is Fortrolig or has no class (F183). Approve and rollback run it too,
// for generations an older pod accepted.
func validateConsumerAccess(spec MCPServerSpec) error {
	switch {
	case model.AccessLevelRank(spec.ConsumerAccess) < 0:
		return invalid("spec.consumerAccess", "spec.consumerAccess must be one of %s, %s, %s", accessOpen, accessApproveWrites, accessApproveAll)
	case spec.ConsumerAccess == accessOpen && !openDataCategory(spec.DataCategory):
		return invalid("spec.consumerAccess", "a server with spec.dataCategory %q cannot be Open: use ApproveWrites or ApproveAll", spec.DataCategory)
	}
	return nil
}

// openDataCategory: below Fortrolig. A missing class counts as the highest.
func openDataCategory(dc string) bool { return dc == "Aapen" || dc == "Intern" }

// levelCovers is true when the server's consumer access level gives another
// team's profile access to every tool in tools without the owner team's
// consent (F183, option B). ApproveWrites covers only read tools on a server
// below Fortrolig; a tool without toolRisk follows defaultRisk, and without
// that it is write. readOnlyHint from the server is never read.
func levelCovers(spec MCPServerSpec, tools []string) bool {
	// Only tools the server still lists; no tools covers nothing (fail closed).
	if len(tools) == 0 || slices.ContainsFunc(tools, func(t string) bool { return !slices.Contains(spec.AllowedTools, t) }) {
		return false
	}
	switch spec.ConsumerAccess {
	case accessOpen:
		return openDataCategory(spec.DataCategory)
	case accessApproveWrites:
		if !openDataCategory(spec.DataCategory) {
			return false
		}
		resolved := model.ResolveToolRisk(spec.AllowedTools, spec.ToolRisk, spec.DefaultRisk)
		for _, t := range tools {
			if toolRiskOf(resolved, t) != "read" {
				return false
			}
		}
		return true
	}
	return false
}

// levelWidens is true when next gives other teams access without consent
// that prev does not: a looser level, or a tool next covers and prev does not.
func levelWidens(prev, next MCPServerSpec) bool {
	if model.AccessLevelRank(next.ConsumerAccess) > model.AccessLevelRank(prev.ConsumerAccess) {
		return true
	}
	return slices.ContainsFunc(next.AllowedTools, func(t string) bool {
		return levelCovers(next, []string{t}) && !levelCovers(prev, []string{t})
	})
}

// riskRank orders tool risk levels: read < propose < write. Unknown is 0.
var riskRank = map[string]int{"read": 1, "propose": 2, "write": 3}

// toolRiskOf is tool's level in a resolved map; missing or unknown is write.
func toolRiskOf(resolved map[string]string, tool string) string {
	if riskRank[resolved[tool]] == 0 {
		return "write"
	}
	return resolved[tool]
}

// ForeignRegistryNames lists "<namespace>/<name>=<registry name>" for
// servers whose stored registry name the name rule would now refuse.
func (d *DB) ForeignRegistryNames(ctx context.Context, platform string) ([]string, error) {
	rows, err := d.pool.Query(ctx, `SELECT s.namespace, s.name, s.registry_name, COALESCE(v.spec->'upstream' IS NULL OR v.spec->'upstream' = 'null'::jsonb, false)
		FROM servers s LEFT JOIN server_versions v ON v.namespace = s.namespace AND v.name = s.name AND v.version = s.published_version
		WHERE s.registry_name IS NOT NULL ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		var ns, name, reg string
		var registryOnly bool
		if err := rows.Scan(&ns, &name, &reg, &registryOnly); err != nil {
			return nil, err
		}
		if !registryNameUsable(platform, ns, reg, registryOnly, false) {
			out = append(out, ns+"/"+name+"="+reg)
		}
	}
	return out, rows.Err()
}

// registryNameAllowed binds a registry name prefix to the team (#2853). The
// platform team may register any name, including vendor names such as
// com.microsoft/*. An unset platform team grants no one that.
func registryNameAllowed(platform, ns, regName string) bool {
	if platform != "" && ns == platform {
		return true
	}
	n := strings.ToLower(regName)
	return strings.HasPrefix(n, "no.nav."+ns+"/") || n == "io.github.navikt/"+ns
}

// externalName is a name outside the team's prefix and outside every Nav
// prefix, such as com.atlassian/x (design v2, A). Nav prefixes stay bound to
// their team: team A never gets no.nav.teamb/x.
func externalName(platform, ns, regName string) bool {
	if registryNameAllowed(platform, ns, regName) {
		return false
	}
	host, _, _ := strings.Cut(strings.ToLower(regName), "/")
	return host != "no.nav" && !strings.HasPrefix(host, "no.nav.") && !strings.HasPrefix(host, "io.github.navikt")
}

// registryNameUsable is the name rule at submit, approve, rollback and the
// startup log. A team may request an external name only for a server
// without upstream, and only as a person (owner decision 10, 2026-12-15).
func registryNameUsable(platform, ns, regName string, registryOnly, ci bool) bool {
	return registryNameAllowed(platform, ns, regName) || registryOnly && !ci && externalName(platform, ns, regName)
}

// validateAuth checks spec.auth: only on a server without upstream.
func validateAuth(spec MCPServerSpec) error {
	a := spec.Auth
	switch {
	case a == nil:
		return nil
	case spec.Upstream != nil:
		return invalid("spec.auth", "spec.auth is only for a server without upstream")
	case !slices.Contains([]string{"oauth", "pat", "none"}, a.Method):
		return invalid("spec.auth.method", "spec.auth.method must be oauth, pat or none")
	case len(a.Note) > maxAuthNote || a.Note != strings.TrimSpace(a.Note) || strings.ContainsFunc(a.Note, func(r rune) bool { return r < ' ' && r != '\n' || r == 0x7f }):
		return invalid("spec.auth.note", "spec.auth.note is at most %d bytes of text without surrounding spaces or control characters", maxAuthNote)
	}
	return nil
}

// externalRegistryKeys is what a team's external entry may publish: a remote
// server, no install commands, packages, headers with values or metadata
// for other tools (design v2, remote only).
var externalRegistryKeys = map[string]bool{"name": true, "title": true, "description": true, "version": true, "websiteUrl": true, "repository": true, "tags": true, "remotes": true}

// remoteOnlyRegistry refuses everything but externalRegistryKeys, remotes
// other than https streamable-http or sse without query or fragment, and
// header values, which would publish a secret.
func remoteOnlyRegistry(raw json.RawMessage) error {
	var e map[string]json.RawMessage
	if json.Unmarshal(raw, &e) != nil {
		return invalid("spec.registry", "spec.registry is not an object")
	}
	for k := range e {
		if !externalRegistryKeys[k] {
			return invalid("spec.registry."+k, "an MCP server outside Fleet publishes only %s; remove %s", "name, title, description, version, websiteUrl, repository, tags and remotes", k)
		}
	}
	var remotes []map[string]json.RawMessage
	if r, ok := e["remotes"]; ok && json.Unmarshal(r, &remotes) != nil {
		return invalid("spec.registry.remotes", "spec.registry.remotes is a list of remotes")
	}
	for i, r := range remotes {
		f := fmt.Sprintf("spec.registry.remotes[%d]", i)
		var typ, u string
		var headers []map[string]json.RawMessage
		for k, v := range r {
			var err error
			switch k {
			case "type":
				err = json.Unmarshal(v, &typ)
			case "url":
				err = json.Unmarshal(v, &u)
			case "headers":
				err = json.Unmarshal(v, &headers)
			default:
				return invalid(f+"."+k, "a remote has only type, url and headers")
			}
			if err != nil {
				return invalid(f+"."+k, "%s.%s has the wrong type", f, k)
			}
		}
		if typ != "streamable-http" && typ != "sse" {
			return invalid(f+".type", "type is streamable-http or sse")
		}
		pu, err := url.Parse(u)
		if err != nil || pu.Scheme != "https" || pu.RawQuery != "" || pu.ForceQuery || pu.Fragment != "" || strings.Contains(u, "#") {
			return invalid(f+".url", "url is https without query or fragment")
		}
		for j, h := range headers {
			for k, v := range h {
				if k != "name" && k != "description" && (k != "value" || string(v) != `""`) {
					return invalid(fmt.Sprintf("%s.headers[%d].%s", f, j, k), "a header has only name and description; a value would be published to everyone")
				}
			}
		}
	}
	return nil
}

//go:embed registry_keys.json
var registryKeysJSON []byte

// registryKeys is mcp-registry's entry key tree (kept in sync by its TestFleetControlKeyTreeMatchesEntry).
var registryKeys = func() any {
	var t any
	if err := json.Unmarshal(registryKeysJSON, &t); err != nil {
		panic(err)
	}
	return t
}()

// registryKeyCase refuses a key that differs from an mcp-registry field only in letter case:
// encoding/json there would decode it, while reviewers and the approval view read the exact key.
func registryKeyCase(raw json.RawMessage) error {
	var v any
	_ = json.Unmarshal(raw, &v) // unparsable: validateServer refuses it
	return keyCase("spec.registry", v, registryKeys)
}

func keyCase(field string, v, tree any) error {
	fields, ok := tree.(map[string]any)
	if !ok {
		return nil // leaf, or a map whose keys are data
	}
	switch v := v.(type) {
	case []any:
		// One array level per schema node: an array in an array is not an entry shape, and walking it
		// would let nesting, not the schema, set the depth. The walk is then bounded by the key tree.
		for i, e := range v {
			if _, ok := e.(map[string]any); !ok {
				continue
			}
			if err := keyCase(fmt.Sprintf("%s[%d]", field, i), e, tree); err != nil {
				return err
			}
		}
	case map[string]any:
		for k, sub := range v {
			if next, ok := fields[k]; ok {
				if err := keyCase(field+"."+k, sub, next); err != nil {
					return err
				}
				continue
			}
			for want := range fields {
				if strings.EqualFold(k, want) {
					return invalid(field, "%s.%s: write the key as %q; submit the version again", field, k, want)
				}
			}
		}
	}
	return nil
}

// remoteKey is a remote URL as compared for duplicates: scheme, host in
// lower case, port unless 443 on https, path without trailing slash, query.
// Gateway (template) and loopback remotes are not compared, "" for both.
// shortcut: a courtesy check against obvious duplicates; the approver is the gate.
func remoteKey(raw string) string {
	if strings.Contains(raw, "{{") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host, err := normalizeHost(u.Hostname())
	if err != nil {
		host = u.Hostname()
	}
	if ip := net.ParseIP(host); host == "localhost" || ip != nil && ip.IsLoopback() {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if p := u.Port(); p != "" && (p != "443" || scheme != "https") {
		host += ":" + p
	}
	k := scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/")
	if u.RawQuery != "" {
		k += "?" + u.RawQuery
	}
	return k
}

func remoteKeys(registry json.RawMessage) []string {
	var e struct {
		Remotes []struct {
			URL string `json:"url"`
		} `json:"remotes"`
	}
	_ = json.Unmarshal(registry, &e)
	var out []string
	for _, r := range e.Remotes {
		if k := remoteKey(r.URL); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// remoteTaken refuses a remote URL that another published server already
// has (design v2, B). servers is every server at its published version
// (store.QueryServers); a revoked server's URL is free again. A URL this
// server already publishes is kept, so duplicates from before the rule stay.
func remoteTaken(servers []model.Server, ns, name string, registry json.RawMessage) error {
	own, others := map[string]bool{}, map[string]string{}
	for _, s := range servers {
		if s.Status != "published" {
			continue
		}
		for _, k := range remoteKeys(s.Registry) {
			if s.Namespace == ns && s.Name == name {
				own[k] = true
			} else if _, ok := others[k]; !ok {
				others[k] = s.Key()
			}
		}
	}
	for _, k := range remoteKeys(registry) {
		if by, ok := others[k]; ok && !own[k] {
			return conflict("spec.registry.remotes", ReasonRemoteURLTaken, "remote %s is already published by MCP server %s; use that entry or ask its team", k, by)
		}
	}
	return nil
}

// DuplicateRemotes lists published remote URLs that more than one server
// has, as "<url>=<ns>/<name>,...": duplicates from before the rule, logged at startup.
func (d *DB) DuplicateRemotes(ctx context.Context) ([]string, error) {
	servers, err := store.QueryServers(ctx, d.pool, d.Cluster)
	if err != nil {
		return nil, err
	}
	return duplicateRemotes(servers), nil
}

func duplicateRemotes(servers []model.Server) []string {
	by := map[string][]string{}
	for _, s := range servers {
		if s.Status != "published" {
			continue
		}
		for _, k := range slices.Compact(slices.Sorted(slices.Values(remoteKeys(s.Registry)))) {
			by[k] = append(by[k], s.Key())
		}
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(by)) {
		if len(by[k]) > 1 {
			out = append(out, k+"="+strings.Join(by[k], ","))
		}
	}
	return out
}
