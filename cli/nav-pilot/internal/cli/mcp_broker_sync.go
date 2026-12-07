package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	providerpkg "github.com/navikt/copilot/cli/nav-pilot/internal/provider"
)

// mcpSyncBrokerSpecs rewrites the spec of every brokered server the user has
// enabled from the registry's current entry, so a new egress host reaches
// users who enabled the server before it was added. It never enables a
// server, keeps the user's tool choice, and keeps the spec on disk whenever
// the registry cannot be read or its entry does not check out. Notices go
// to out, so --json keeps stdout for its JSON.
func mcpSyncBrokerSpecs(out io.Writer) {
	dir, err := mcpBrokerDir()
	if err != nil {
		return
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) == 0 {
		return
	}
	warn := func(format string, a ...any) {
		fmt.Fprintf(os.Stderr, "%s "+format+"\n", append([]any{yellow("⚠")}, a...)...)
	}
	_, entries, stale, err := mcpRegistryServers()
	if err == nil && stale != nil {
		err = stale
	}
	if err != nil {
		warn("Could not read the MCP registry, so the cplt broker specs were not checked (%v). Fix: run nav-pilot sync --apply again later", err)
		return
	}
	byFile := map[string]providerpkg.MCPServerEntry{}
	for _, e := range entries {
		if p, err := mcpBrokerSpecPath(e.Name); err == nil && e.Meta.Broker != nil {
			byFile[p] = e
		}
	}
	for _, path := range files {
		e, ok := byFile[path]
		if !ok {
			warn("%s is not a brokered server in the MCP registry, so its spec was kept as it is (%s)", strings.TrimSuffix(filepath.Base(path), ".json"), path)
			continue
		}
		if note, err := mcpSyncBrokerSpec(e); err != nil {
			warn("Kept the broker spec for %s: %v", e.Name, err)
		} else if note != "" {
			fmt.Fprintf(out, "%s Updated the broker spec for %s from the registry: %s\n", green("✓"), bold(e.Name), note)
		}
	}
}

type mcpSpecOnDisk struct {
	Meta map[string]struct {
		EgressHosts  []string `json:"egressHosts"`
		WriteConsent bool     `json:"writeConsent"`
		Tools        struct {
			Allow   []string          `json:"allow"`
			Classes map[string]string `json:"classes"`
		} `json:"tools"`
		ArgChecks map[string]string `json:"argChecks"`
	} `json:"_meta"`
}

// mcpSyncBrokerSpec writes e's spec when it differs from the one on disk in
// content, not in layout, and returns what changed; "" when nothing did.
func mcpSyncBrokerSpec(e providerpkg.MCPServerEntry) (string, error) {
	path, err := mcpBrokerSafePath(e.Name)
	if err != nil {
		return "", err
	}
	old, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var cur mcpSpecOnDisk
	var curAny any
	if json.Unmarshal(old, &cur) != nil || json.Unmarshal(old, &curAny) != nil {
		return "", fmt.Errorf("%s is not valid JSON. Fix: nav-pilot mcp enable %s", path, e.Name)
	}
	was := cur.Meta[mcpBrokerKey]
	m, err := mcpBrokerCheck(e)
	if err != nil {
		return "", err
	}
	classes := e.Meta.Broker.Tools.Classes
	var allow []string
	write := false
	for _, t := range was.Tools.Allow {
		c, ok := classes[t]
		if !ok {
			continue // the registry dropped it: narrower, so applied
		}
		allow = append(allow, t)
		write = write || c != providerpkg.MCPRiskRead
	}
	if len(allow) == 0 {
		return "", fmt.Errorf("none of the tools it allows are in the registry any more. Fix: nav-pilot mcp enable %s", e.Name)
	}
	if write && !was.WriteConsent {
		// A read the user allowed is now a write: that needs their yes.
		return "", fmt.Errorf("the registry now classes a tool you allowed as write. Fix: nav-pilot mcp enable %s --all-tools, or --tools <the reads>", e.Name)
	}
	data, err := mcpBrokerSpec(e, m, allow, write)
	if err != nil {
		return "", err
	}
	var newAny any
	if err := json.Unmarshal(data, &newAny); err != nil {
		return "", err
	}
	if reflect.DeepEqual(curAny, newAny) {
		return "", nil
	}
	if _, err := mcpWriteBrokerSpec(e.Name, data); err != nil {
		return "", err
	}
	b := e.Meta.Broker
	var notes []string
	add, del := mcpListDiff(was.EgressHosts, b.EgressHosts)
	for _, h := range add {
		notes = append(notes, "egress +"+h)
	}
	for _, h := range del {
		notes = append(notes, "egress -"+h)
	}
	add, del = mcpListDiff(was.Tools.Allow, allow)
	for _, t := range del {
		notes = append(notes, "tool -"+t)
	}
	for _, t := range slices.Sorted(maps.Keys(classes)) {
		if o, ok := was.Tools.Classes[t]; ok && o != classes[t] {
			notes = append(notes, fmt.Sprintf("%s %s→%s", t, o, classes[t]))
		} else if !ok {
			notes = append(notes, "class "+t+"="+classes[t])
		}
	}
	if !maps.Equal(was.ArgChecks, b.ArgChecks) {
		notes = append(notes, "argChecks changed")
	}
	if len(notes) == 0 {
		notes = append(notes, "format or version")
	}
	return strings.Join(notes, ", "), nil
}

// mcpListDiff is what b has that a lacks, and what a has that b lacks.
func mcpListDiff(a, b []string) (add, del []string) {
	for _, x := range b {
		if !slices.Contains(a, x) {
			add = append(add, x)
		}
	}
	for _, x := range a {
		if !slices.Contains(b, x) {
			del = append(del, x)
		}
	}
	return add, del
}
