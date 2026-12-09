package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/navikt/copilot/fleet-control/internal/auth"
	"github.com/navikt/copilot/fleet-control/internal/model"
)

var dataCategories = []string{"Aapen", "Intern", "Fortrolig"}

// validateServerSpec returns the normalised spec and the Server used to write the snapshot columns.
func validateServerSpec(cluster, platform, ns, name string, spec MCPServerSpec) (MCPServerSpec, model.Server, error) {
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
	if sv.RegistryName != "" && !registryNameAllowed(platform, ns, sv.RegistryName) {
		return spec, model.Server{}, invalid("spec.registry.name", "%q is not yours: team %s may use no.nav.%s/<name> or io.github.navikt/%s; other names are registered by the platform team", sv.RegistryName, ns, ns, ns).because(ReasonRegistryNameNotYours)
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
// servers whose stored registry name the prefix rule would now refuse.
func (d *DB) ForeignRegistryNames(ctx context.Context, platform string) ([]string, error) {
	rows, err := d.pool.Query(ctx, `SELECT namespace, name, registry_name FROM servers WHERE registry_name IS NOT NULL ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		var ns, name, reg string
		if err := rows.Scan(&ns, &name, &reg); err != nil {
			return nil, err
		}
		if !registryNameAllowed(platform, ns, reg) {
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
