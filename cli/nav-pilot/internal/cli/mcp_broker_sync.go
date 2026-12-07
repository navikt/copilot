package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	providerpkg "github.com/navikt/copilot/cli/nav-pilot/internal/provider"
)

// mcpSyncBrokerSpecs rewrites the spec of every brokered server the user has
// enabled from the registry's current entry, so a new egress host reaches
// users who enabled the server before it was added. It never enables a
// server, keeps the user's tool choice, and keeps the spec on disk whenever
// the registry cannot be read or its entry does not check out. Notices go
// to out, so --json keeps stdout for its JSON.
func mcpSyncBrokerSpecs(out io.Writer) {
	warn := func(format string, a ...any) {
		fmt.Fprintf(os.Stderr, "%s "+format+"\n", append([]any{yellow("⚠")}, a...)...)
	}
	dir, err := mcpBrokerDir()
	if err != nil {
		return
	}
	base := filepath.Dir(filepath.Dir(dir))
	if err := checkSymlink(dir, base); err != nil {
		warn("Kept the cplt broker specs as they are: %s", safe(err.Error(), 300))
		return
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		return // no directory: nothing enabled
	}
	var files []string
	for _, d := range des {
		if strings.HasSuffix(d.Name(), ".json") && (d.Type().IsRegular() || d.Type()&os.ModeSymlink != 0) {
			files = append(files, filepath.Join(dir, d.Name()))
		}
	}
	if len(files) == 0 {
		return
	}
	_, entries, stale, err := mcpRegistryServers()
	if err == nil && stale != nil {
		err = stale
	}
	if err != nil {
		warn("Could not read the MCP registry, so the cplt broker specs were left as they are (%s). Fix: run nav-pilot sync --apply again later", safe(err.Error(), 300))
		return
	}
	byFile := map[string]providerpkg.MCPServerEntry{}
	for _, e := range entries {
		if p, err := mcpBrokerSpecPath(e.Name); err == nil && e.Meta.Broker != nil {
			byFile[p] = e
		}
	}
	mcpSyncLockHook("before")
	unlock, err := mcpBrokerLock(false)
	mcpSyncLockHook("after")
	if err != nil {
		warn("Kept the cplt broker specs as they are: %s", safe(err.Error(), 300))
		return
	}
	defer unlock()
	for _, path := range files {
		e, ok := byFile[path]
		if !ok {
			warn("%s is not a brokered server in the MCP registry, so its spec was kept as it is. Fix: nav-pilot mcp list", safe(path, 300))
			continue
		}
		if note, err := mcpSyncBrokerSpec(e); err != nil {
			warn("Kept the broker spec for %s: %s", safe(e.Name, 128), safe(err.Error(), 300))
		} else if note != "" {
			fmt.Fprintf(out, "%s Updated the broker spec for %s from the registry: %s\n", green("✓"), bold(safe(e.Name, 128)), safe(note, 400))
		}
	}
}

// mcpSyncLockHook lets a test see sync reach and pass the lock.
var mcpSyncLockHook = func(string) {}

type mcpSpecOnDisk struct {
	Name string `json:"name"`
	Meta map[string]struct {
		V            int      `json:"v"`
		EgressHosts  []string `json:"egressHosts"`
		WriteConsent bool     `json:"writeConsent"`
		Tools        struct {
			Allow   []string          `json:"allow"`
			Classes map[string]string `json:"classes"`
		} `json:"tools"`
		ArgChecks map[string]string `json:"argChecks"`
	} `json:"_meta"`
}

// mcpReadBrokerSpec reads the spec without following a link swapped in
// after the path check, and without blocking on a FIFO.
func mcpReadBrokerSpec(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

// mcpSyncBrokerSpec writes e's spec when it differs from the one on disk in
// content, not in layout, and returns what changed; "" when nothing did, or
// when the spec is gone (disabled meanwhile). The caller holds the lock.
func mcpSyncBrokerSpec(e providerpkg.MCPServerEntry) (string, error) {
	if !e.Usable() {
		return "", fmt.Errorf("it is %s in the registry", e.Status)
	}
	path, err := mcpBrokerSafePath(e.Name)
	if err != nil {
		return "", err
	}
	old, err := mcpReadBrokerSpec(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	var cur mcpSpecOnDisk
	var curAny any
	if json.Unmarshal(old, &cur) != nil || json.Unmarshal(old, &curAny) != nil {
		return "", fmt.Errorf("%s is not valid JSON. Fix: nav-pilot mcp enable %s", path, e.Name)
	}
	was := cur.Meta[mcpBrokerKey]
	if was.V != mcpBrokerVersion || cur.Name != e.Name {
		return "", fmt.Errorf("%s is not a v%d spec for this server. Fix: nav-pilot mcp enable %s", path, mcpBrokerVersion, e.Name)
	}
	m, err := mcpBrokerCheck(e)
	if err != nil {
		return "", err
	}
	classes := e.Meta.Broker.Tools.Classes
	var allow, escalated []string
	write := false
	for _, t := range was.Tools.Allow {
		c, ok := classes[t]
		if !ok {
			continue // the registry dropped it: narrower, so applied
		}
		allow = append(allow, t)
		write = write || c != providerpkg.MCPRiskRead
		if o := was.Tools.Classes[t]; c != providerpkg.MCPRiskRead && (o == "" || o == providerpkg.MCPRiskRead) {
			escalated = append(escalated, t+" ("+c+")")
		}
	}
	if len(allow) == 0 {
		return "", fmt.Errorf("none of the tools it allows are in the registry any more. Fix: nav-pilot mcp enable %s", e.Name)
	}
	if len(escalated) > 0 {
		// A read the user allowed is now a write or external: that needs their yes.
		return "", fmt.Errorf("the registry no longer classes %s as read. Fix: nav-pilot mcp enable %s (reads only), or --tools <the tools you want>", strings.Join(escalated, ", "), e.Name)
	}
	if write && !was.WriteConsent {
		return "", fmt.Errorf("it allows a tool the registry classes as write, without your consent. Fix: nav-pilot mcp enable %s (reads only), or --tools <the tools you want>", e.Name)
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
	_, del = mcpListDiff(was.Tools.Allow, allow)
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
