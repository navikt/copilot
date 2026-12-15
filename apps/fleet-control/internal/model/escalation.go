package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Owner decision 2026-11-26 (#2634): only a change that adds access or
// privileges waits for the platform team. Anything else an owner team
// submits publishes directly.

// safeSpecFields never change who can call what. Every other field is
// compared below; a field this file does not know is an escalation.
var safeSpecFields = map[string]bool{"readme": true, "tools": true}

// safeRegistryFields are registry keys whose change needs no approval: text
// and links that do not change who can call what. Owner decision 2026-12-03
// (#3347, after #2634): name, remotes, tags and unknown keys still escalate.
var safeRegistryFields = map[string]bool{"description": true, "title": true, "version": true, "websiteUrl": true, "repository": true}

// Change is the result of Classify.
type Change struct {
	Escalates bool
	// Reasons names each escalation; empty when Escalates is false.
	Reasons []string
	// Changed lists the top-level spec fields that differ.
	Changed []string
	// Identity: first version, or the registry name or remotes changed. On a
	// server without upstream it needs platform approval and a ROS, also in dev.
	Identity bool
}

// Classify compares two MCPServer specs as JSON objects. prev nil means no
// published generation: always an escalation. It fails closed: an
// unparsable spec or an unknown field that changed escalates. ci marks a
// generation from fleet-deploy: there description and title also escalate
// (F129), since text shown to users comes from a repo no person approved here.
func Classify(prev, next json.RawMessage, ci bool) (c Change) {
	esc := func(f string, a ...any) { c.Reasons = append(c.Reasons, fmt.Sprintf(f, a...)) }
	defer func() { c.Escalates = len(c.Reasons) > 0 }()
	var p, n map[string]json.RawMessage
	if len(prev) == 0 {
		esc("first version")
		c.Identity = true
		return c
	}
	if json.Unmarshal(prev, &p) != nil || json.Unmarshal(next, &n) != nil {
		esc("spec cannot be compared")
		c.Identity = true
		return c
	}
	keys := map[string]bool{}
	for k := range p {
		keys[k] = true
	}
	for k := range n {
		keys[k] = true
	}
	for k := range keys {
		if !sameJSON(p[k], n[k]) {
			c.Changed = append(c.Changed, k)
		}
	}
	sort.Strings(c.Changed)
	toolsChecked := false
	for _, k := range c.Changed {
		switch k {
		case "readme", "tools":
		case "rosRef":
			// Prod requires a ROS for write tools: removing or changing it escalates, adding one does not.
			if len(p[k]) > 0 {
				esc("rosRef changed")
				c.Identity = true // without upstream, removing the ROS is refused
			}
		case "dataCategory":
			// A legacy spec has no class, which counts as the highest, so only Fortrolig narrows nothing.
			var a, b string
			_ = json.Unmarshal(p[k], &a)
			_ = json.Unmarshal(n[k], &b)
			// A server without upstream serves no data through Fleet, but its class is part of what
			// the platform team approved: only a raise escalates (owner decision 7, 2026-12-15). Setting
			// a class where none was is a raise unless it is Aapen.
			if absent(p["upstream"]) && absent(n["upstream"]) {
				if a == "" && b != "Aapen" || a != "" && categoryRank(b) > categoryRank(a) {
					esc("data category raised from %q to %q", a, b)
				}
				continue
			}
			if _, had := p[k]; !had && b == "Fortrolig" {
				continue
			}
			// Any other change escalates: a lower category may later widen who sees the server.
			esc("data category changed from %q to %q", a, b)
		case "auth":
			// Adding spec.auth tells the approver more and adds no access; changing or removing it escalates.
			if !absent(p[k]) {
				esc("auth changed")
			}
		case "upstream":
			esc("upstream changed")
			// Dropping the route makes a registry-only server: treated as a new registration.
			c.Identity = c.Identity || absent(n[k])
		case "allowedTools", "toolRisk", "defaultRisk":
			if !toolsChecked {
				toolsChecked = true
				pt, pe := toolRisks(p)
				nt, ne := toolRisks(n)
				if pe != nil || ne != nil {
					esc("tools cannot be compared")
					continue
				}
				for _, t := range sortedKeys(nt) {
					old, ok := pt[t]
					switch {
					case !ok:
						esc("tool %s added", t)
					case old != nt[t]:
						// Both directions: agents are capped at max_risk read, so lowering widens access.
						esc("tool %s risk changed from %s to %s", t, old, nt[t])
					}
				}
			}
		case "consumerAccess":
			// F183: a looser level is a widening; a stricter one publishes at once.
			var a, b string
			_ = json.Unmarshal(p[k], &a)
			bad := !absent(n[k]) && json.Unmarshal(n[k], &b) != nil // not a string: escalate
			if bad || AccessLevelRank(b) > AccessLevelRank(a) || AccessLevelRank(b) < 0 {
				esc("consumer access changed from %q to %q", a, b)
			}
		case "registry":
			for _, r := range registryEscalations(p[k], n[k], ci) {
				esc("%s", r)
			}
			c.Identity = c.Identity || registryIdentityChanged(p[k], n[k])
		default:
			if !safeSpecFields[k] {
				esc("field %s changed", k)
			}
		}
	}
	return c
}

// categoryRank orders data categories; unset (a legacy spec) is the highest
// known, and an unknown value ranks above it, so moving to one escalates.
func categoryRank(c string) int {
	switch c {
	case "Aapen":
		return 1
	case "Intern":
		return 2
	case "Fortrolig":
		return 3
	case "":
		return 4
	}
	return 5
}

// AccessLevelRank orders consumer access: unset or ApproveAll 0, ApproveWrites 1, Open 2, unknown -1.
func AccessLevelRank(level string) int {
	switch level {
	case "", "ApproveAll":
		return 0
	case "ApproveWrites":
		return 1
	case "Open":
		return 2
	}
	return -1
}

// toolRisks resolves allowedTools with toolRisk and defaultRisk; a tool
// without either is write.
func toolRisks(spec map[string]json.RawMessage) (map[string]string, error) {
	var tools []string
	var risk map[string]string
	var def string
	for k, v := range map[string]any{"allowedTools": &tools, "toolRisk": &risk, "defaultRisk": &def} {
		if raw, ok := spec[k]; ok {
			if err := json.Unmarshal(raw, v); err != nil {
				return nil, err
			}
		}
	}
	out := make(map[string]string, len(tools))
	for _, t := range tools {
		out[t] = "write"
		if def != "" {
			out[t] = def
		}
		if r, ok := risk[t]; ok {
			out[t] = r
		}
	}
	return out, nil
}

// absent: a field left out or set to JSON null.
func absent(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// registryIdentityChanged: name or remotes differ, in any letter case, since
// mcp-registry decodes keys case-insensitively. Unparsable counts as changed.
func registryIdentityChanged(prev, next json.RawMessage) bool {
	pick := func(raw json.RawMessage) (map[string]json.RawMessage, bool) {
		var m map[string]json.RawMessage
		if len(raw) > 0 && json.Unmarshal(raw, &m) != nil {
			return nil, false
		}
		out := map[string]json.RawMessage{}
		for k, v := range m {
			// EqualFold, as encoding/json matches keys: plain ToLower misses ſ and K.
			l := ""
			for _, want := range []string{"name", "remotes"} {
				if strings.EqualFold(k, want) {
					l = want
				}
			}
			if l != "" {
				if _, dup := out[l]; dup {
					return nil, false
				}
				out[l] = v
			}
		}
		return out, true
	}
	p, ok1 := pick(prev)
	n, ok2 := pick(next)
	return !ok1 || !ok2 || !sameJSON(p["name"], n["name"]) || !sameJSON(p["remotes"], n["remotes"])
}

func registryEscalations(prev, next json.RawMessage, ci bool) []string {
	var p, n map[string]json.RawMessage
	if len(prev) > 0 && json.Unmarshal(prev, &p) != nil || len(next) > 0 && json.Unmarshal(next, &n) != nil {
		return []string{"registry cannot be compared"}
	}
	var out []string
	keys := map[string]bool{}
	for k := range p {
		keys[k] = true
	}
	for k := range n {
		keys[k] = true
	}
	for _, k := range sortedKeys(keys) {
		safe := safeRegistryFields[k] && (!ci || k != "description" && k != "title")
		if !safe && !sameJSON(p[k], n[k]) {
			out = append(out, "registry "+k+" changed")
		}
	}
	return out
}

func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	dec := func(raw json.RawMessage, v *any) error {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber() // float64 would make distinct large integers equal
		return d.Decode(v)
	}
	if dec(a, &x) != nil || dec(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
