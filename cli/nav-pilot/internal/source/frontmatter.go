package source

import (
	"bytes"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// SplitFrontmatter splits a markdown file into YAML frontmatter and body.
// Returns (frontmatter, body, hasFrontmatter).
// Frontmatter is the content between the opening and closing "---" delimiters
// (without the delimiters themselves). Body is everything after the closing "---".
func SplitFrontmatter(data []byte) ([]byte, []byte, bool) {
	const delimiter = "---"

	// Normalize CRLF → LF for consistent parsing
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))

	trimmed := bytes.TrimLeft(data, " \t\r\n")
	if !hasDelimiterPrefix(trimmed) {
		return nil, data, false
	}

	afterOpen := trimmed[len(delimiter):]
	afterOpen = bytes.TrimLeft(afterOpen, " \t")
	idx := bytes.IndexByte(afterOpen, '\n')
	if idx < 0 {
		return nil, data, false
	}
	afterOpen = afterOpen[idx+1:]

	closeIdx := findClosingDelimiter(afterOpen)
	if closeIdx < 0 {
		if isDelimiterLine(afterOpen) {
			delimEnd := len(delimiter)
			rest := afterOpen[delimEnd:]
			for len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
				rest = rest[1:]
			}
			if len(rest) > 0 && rest[0] == '\n' {
				rest = rest[1:]
			}
			return []byte{}, rest, true
		}
		return nil, data, false
	}

	fm := afterOpen[:closeIdx+1]
	rest := afterOpen[closeIdx+1:]
	rest = rest[len(delimiter):]
	for len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
		rest = rest[1:]
	}

	if len(rest) > 0 && rest[0] == '\n' {
		rest = rest[1:]
	}

	return fm, rest, true
}

func hasDelimiterPrefix(data []byte) bool {
	return bytes.HasPrefix(data, []byte("---"))
}

// isDelimiterLine checks if data starts with "---" optionally followed by whitespace.
func isDelimiterLine(data []byte) bool {
	if !hasDelimiterPrefix(data) {
		return false
	}
	rest := data[3:]
	for len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
		rest = rest[1:]
	}
	return len(rest) == 0 || rest[0] == '\n'
}

// findClosingDelimiter finds the index of the newline before the closing "---" delimiter.
// Returns -1 if not found. Allows trailing whitespace after "---".
func findClosingDelimiter(data []byte) int {
	for i := 0; i < len(data); i++ {
		if data[i] == '\n' && isDelimiterLine(data[i+1:]) {
			return i
		}
	}
	return -1
}

// StripFrontmatterKeys removes the specified top-level YAML keys (and their
// nested children) from frontmatter content.
func StripFrontmatterKeys(fm []byte, keys []string) []byte {
	if len(keys) == 0 || len(fm) == 0 {
		return fm
	}

	keySet := make(map[string]bool, len(keys))
	for _, k := range keys {
		keySet[k] = true
	}

	lines := bytes.Split(fm, []byte("\n"))
	var out [][]byte
	skipping := false

	for _, line := range lines {
		trimmed := bytes.TrimRight(line, " \t")

		if len(trimmed) > 0 && trimmed[0] != ' ' && trimmed[0] != '\t' {
			colonIdx := bytes.IndexByte(trimmed, ':')
			if colonIdx > 0 {
				if keySet[string(trimmed[:colonIdx])] {
					skipping = true
					continue
				}
			}
			skipping = false
		} else if skipping {
			continue
		}

		if !skipping {
			out = append(out, line)
		}
	}

	result := bytes.Join(out, []byte("\n"))
	result = bytes.TrimRight(result, "\n")
	if len(result) > 0 {
		result = append(result, '\n')
	}
	return result
}

// ExtractFrontmatterValue extracts the value of a simple top-level key from
// frontmatter. Returns ("", false) if not found. Only works for simple
// "key: value" pairs, not nested structures.
func ExtractFrontmatterValue(fm []byte, key string) (string, bool) {
	prefix := key + ":"
	lines := bytes.Split(fm, []byte("\n"))
	for _, line := range lines {
		trimmed := bytes.TrimRight(line, " \t")
		if bytes.HasPrefix(trimmed, []byte(prefix)) {
			val := string(trimmed[len(prefix):])
			val = strings.TrimSpace(val)
			if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
				val = val[1 : len(val)-1]
			}
			return val, true
		}
	}
	return "", false
}

// OpenCodeAgentMode returns the opencode agent mode ("primary" or "subagent")
// for a materialized agent of the given name. primaries is the agentpakke's
// primary-agent set for opencode: those agents are selectable in the
// Tab/switch_agent picker and launchable via `opencode --agent <name>`. Every
// other Nav agent materializes as a subagent (invoked via @mention or
// delegated to by a primary agent), matching the @agent usage in their
// metadata examples.
func OpenCodeAgentMode(name string, primaries []string) string {
	if slices.Contains(primaries, name) {
		return "primary"
	}
	return "subagent"
}

// BuildAgentFrontmatter generates OpenCode-compatible agent frontmatter.
// mode must be a valid opencode agent mode ("primary" or "subagent"). model is
// an opencode model id, already provider-qualified; empty writes no model line,
// which is how an agent inherits the session's model.
//
// This is an allowlist, deliberately, and it must stay one. opencode rejects
// copilot's tools: key outright (it wants a name-to-boolean map, copilot ships
// a YAML list of MCP-qualified strings), and a rejected key does not degrade:
// the whole agent file fails to load. Since opencode re-materializes its agents
// on every launch, a transform that let a copilot-only key through would reach
// every user on their next launch with nothing in between to catch it. Adding a
// key here is a decision; passing keys through by stripping known-bad ones is
// not the same decision.
//
// The one key added since is permission, built from tools: by
// [OpenCodeToolPermission] in opencode's own shape rather than passed through.
func BuildAgentFrontmatter(description, mode, model string) []byte {
	if mode == "" {
		mode = "subagent"
	}
	var buf bytes.Buffer
	buf.WriteString("description: " + yamlQuoteIfNeeded(description) + "\n")
	buf.WriteString("mode: " + mode + "\n")
	if model != "" {
		buf.WriteString("model: " + model + "\n")
	}
	return buf.Bytes()
}

// yamlQuoteIfNeeded wraps a string in double quotes if it contains characters
// that are special in YAML.
func yamlQuoteIfNeeded(s string) string {
	if s == "" {
		return `""`
	}
	needsQuoting := false
	for _, c := range s {
		switch c {
		case ':', '#', '[', ']', '{', '}', ',', '&', '*', '?', '|', '-', '<', '>', '=', '!', '%', '@', '`', '\'', '"':
			needsQuoting = true
		}
	}
	if needsQuoting {
		escaped := strings.ReplaceAll(s, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		return `"` + escaped + `"`
	}
	return s
}

// TransformPromptFrontmatter strips the "name" key from prompt frontmatter
// since OpenCode derives the command name from the filename.
func TransformPromptFrontmatter(fm []byte) []byte {
	return StripFrontmatterKeys(fm, []string{"name"})
}

// ClientOwnedAgentFrontmatterKeys lists frontmatter keys that an AI client
// (such as Copilot CLI's /subagents) may write into an installed agent file.
// Sync preserves the client's value (or absence) for these keys instead of
// treating the change as a conflict or overwriting it.
var ClientOwnedAgentFrontmatterKeys = []string{"model"}

// IsAgentFile reports whether path is an agent markdown file.
func IsAgentFile(path string) bool {
	return strings.HasSuffix(strings.ToLower(path), KindAgent.Suffix)
}

// StripClientAgentFrontmatter removes [ClientOwnedAgentFrontmatterKeys] from
// an agent file's frontmatter, preserving the rest of the file verbatim.
// Returns (data, false) when the file has no frontmatter.
func StripClientAgentFrontmatter(data []byte) ([]byte, bool) {
	fm, body, ok := SplitFrontmatter(data)
	if !ok {
		return data, false
	}
	return reassembleFrontmatter(StripFrontmatterKeys(fm, ClientOwnedAgentFrontmatterKeys), body), true
}

// validClientModelRe restricts client-written model IDs to a single-line scalar
// token so YAML line breaks, comments, flow collections or block scalars cannot
// smuggle other frontmatter keys (such as tools:).
var validClientModelRe = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]{1,100}$`)

// hasNonLFLineBreak reports whether b contains a bare CR or a YAML 1.2 /
// Unicode line break (NEL, LS, PS) after CRLF normalization.
func hasNonLFLineBreak(b []byte) bool {
	if bytes.IndexByte(b, '\r') >= 0 {
		return true
	}
	return strings.ContainsAny(string(b), "\u0085\u2028\u2029")
}

// ParseClientAgentFrontmatter strictly parses an installed agent file for
// client-owned frontmatter edits. It fails closed (ok=false) if the frontmatter
// is missing, contains bare \r or other non-\n line breaks, has duplicate or
// non-standard model: keys, has indented continuation lines after model:, or
// has a model value outside [validClientModelRe] (optionally in matching
// quotes). When the file has no model: line (client removed it), model is ""
// and ok is true.
func ParseClientAgentFrontmatter(data []byte) (stripped []byte, model string, ok bool) {
	norm := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	fm, body, hasFM := SplitFrontmatter(norm)
	if !hasFM {
		return nil, "", false
	}
	header := norm[:len(norm)-len(body)]
	if hasNonLFLineBreak(header) {
		return nil, "", false
	}
	trimmedOpen := bytes.TrimLeft(header, " \t\n")
	if firstNL := bytes.IndexByte(trimmedOpen, '\n'); firstNL < 0 || len(bytes.Trim(trimmedOpen[len("---"):firstNL], " \t")) > 0 {
		return nil, "", false
	}

	lines := bytes.Split(fm, []byte("\n"))
	var out [][]byte
	modelCount := 0

	for i, line := range lines {
		trimmed := bytes.TrimRight(line, " \t")
		if len(trimmed) > 0 && trimmed[0] != ' ' && trimmed[0] != '\t' {
			if colonIdx := bytes.IndexByte(trimmed, ':'); colonIdx > 0 {
				rawKey := string(trimmed[:colonIdx])
				normKey := strings.Trim(strings.TrimSpace(rawKey), `"'`)
				if normKey == "model" {
					if rawKey != "model" {
						return nil, "", false
					}
					modelCount++
					if modelCount > 1 {
						return nil, "", false
					}
					for j := i + 1; j < len(lines); j++ {
						if len(lines[j]) == 0 {
							continue
						}
						if lines[j][0] == ' ' || lines[j][0] == '\t' {
							if len(bytes.Trim(lines[j], " \t")) > 0 {
								return nil, "", false
							}
							continue
						}
						break
					}
					rawVal := string(trimmed[colonIdx+1:])
					if len(rawVal) == 0 || (rawVal[0] != ' ' && rawVal[0] != '\t') {
						return nil, "", false
					}
					val := strings.Trim(rawVal, " \t")
					if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
						val = val[1 : len(val)-1]
					}
					if !validClientModelRe.MatchString(val) {
						return nil, "", false
					}
					model = val
					continue
				}
			}
		}
		out = append(out, line)
	}

	strippedFM := bytes.Join(out, []byte("\n"))
	strippedFM = bytes.TrimRight(strippedFM, "\n")
	if len(strippedFM) > 0 {
		strippedFM = append(strippedFM, '\n')
	}
	return reassembleFrontmatter(strippedFM, body), model, true
}

// MergeClientFrontmatter updates sourceData while keeping localData's validated
// value for [ClientOwnedAgentFrontmatterKeys]. When the source itself sets one
// of those keys (such as `model`), the client's value wins — including when the
// client removed the key, in which case it stays absent. Fails closed to
// sourceData if localData does not pass [ParseClientAgentFrontmatter].
func MergeClientFrontmatter(sourceData, localData []byte) []byte {
	srcFM, srcBody, srcHasFM := SplitFrontmatter(sourceData)
	if !srcHasFM {
		return sourceData
	}
	_, clientModel, ok := ParseClientAgentFrontmatter(localData)
	if !ok {
		return sourceData
	}

	// Strip client-owned keys from source first so the client's value (or
	// absence) always wins over the source's value.
	mergedFM := StripFrontmatterKeys(srcFM, ClientOwnedAgentFrontmatterKeys)
	if clientModel != "" {
		mergedFM = append(mergedFM, []byte("model: "+clientModel+"\n")...)
	}
	return reassembleFrontmatter(mergedFM, srcBody)
}

// reassembleFrontmatter joins frontmatter and body without inserting an extra
// blank line, so round-tripping through [SplitFrontmatter] is exact.
func reassembleFrontmatter(fm, body []byte) []byte {
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(fm)
	if len(fm) > 0 && fm[len(fm)-1] != '\n' {
		buf.WriteByte('\n')
	}
	buf.WriteString("---\n")
	buf.Write(body)
	return buf.Bytes()
}

// Reassemble combines frontmatter and body back into a complete file.
// If fm is nil or empty, returns just the body.
func Reassemble(fm, body []byte) []byte {
	if len(fm) == 0 {
		return body
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(fm)
	if len(fm) > 0 && fm[len(fm)-1] != '\n' {
		buf.WriteByte('\n')
	}
	buf.WriteString("---\n")
	if len(body) > 0 {
		buf.WriteByte('\n')
		buf.Write(body)
	}
	return buf.Bytes()
}

// ExtractFrontmatterList reads a top-level YAML list of plain strings, in the
// shapes agent files use: a block list (indented or not), a flow list over
// one line or several, or a comma-separated string. A ` #` comment is dropped.
// ok is false when the key is absent or has no value (YAML null), which a
// caller should treat as unset; `key: []` is ok with no items.
func ExtractFrontmatterList(fm []byte, key string) (items []string, ok bool) {
	clean := func(s string) string {
		if i := strings.Index(s, " #"); i >= 0 {
			s = s[:i]
		}
		s = strings.TrimSpace(s)
		if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
			s = s[1 : len(s)-1]
		}
		return s
	}
	split := func(s string) {
		for _, it := range strings.Split(s, ",") {
			if it = clean(it); it != "" {
				items = append(items, it)
			}
		}
	}
	lines := strings.Split(string(fm), "\n")
	for i, line := range lines {
		rest, found := strings.CutPrefix(strings.TrimRight(line, " \t"), key+":")
		if !found {
			continue
		}
		rest = clean(rest)
		switch {
		case strings.HasPrefix(rest, "["):
			flow := rest
			for j := i + 1; !strings.Contains(flow, "]") && j < len(lines); j++ {
				flow += "," + clean(lines[j])
			}
			flow, _, _ = strings.Cut(strings.TrimPrefix(flow, "["), "]")
			split(flow)
			return items, true
		case strings.HasPrefix(rest, "|") || strings.HasPrefix(rest, ">"):
			return nil, false // a block scalar is text, not a list
		case rest != "":
			split(rest)
			return items, true
		}
		for _, next := range lines[i+1:] {
			t := strings.TrimSpace(next)
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			item, isItem := strings.CutPrefix(t, "-")
			if !isItem {
				break
			}
			if item = clean(item); item != "" {
				items = append(items, item)
			}
		}
		return items, len(items) > 0
	}
	return nil, false
}

// openCodeToolKeys maps each OpenCode permission key nav-pilot controls to the
// Copilot tool names (and aliases, case-insensitive) that grant it. A Copilot
// agent's tools: is an allowlist, so a key none of its entries grants is
// denied. OpenCode keys left out are not decided here:
//   - question, skill, lsp, doom_loop, external_directory: Copilot's tools:
//     has no say over them.
//   - task: OpenCode's local worker is a task, and denying it would take local
//     dispatch from a persona that has it today. OpenCode already denies task
//     inside a subagent's session.
//   - websearch: no shipped agent lists it, so denying it would take web search
//     from every Nav agent at once.
//   - MCP tools: OpenCode names them after the user's own server key, which
//     the agent file cannot know.
var openCodeToolKeys = []struct {
	key   string
	grant []string
}{
	{"bash", []string{"execute", "shell", "bash", "powershell"}},
	{"read", []string{"read", "view", "notebookread"}},
	{"edit", []string{"edit", "write", "create", "apply_patch", "str_replace", "str_replace_editor", "multiedit", "notebookedit"}},
	{"grep", []string{"grep", "search"}},
	{"glob", []string{"glob", "search"}},
	{"webfetch", []string{"web_fetch", "webfetch", "fetch", "web"}},
	{"todowrite", []string{"todo", "todowrite"}},
}

// OpenCodeToolPermission is the permission block for a Copilot agent's tools:
// list, as frontmatter lines, or nil when it restricts nothing OpenCode has.
// "*" is every tool, as in Copilot. A shell entry with a command pattern
// ("shell(git:*)") allows that command, with any arguments, and denies other
// shell commands.
func OpenCodeToolPermission(tools []string) []byte {
	granted := map[string]bool{}
	var bashPatterns []string
	for _, t := range tools {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "*" {
			return nil
		}
		name, arg, hasArg := strings.Cut(strings.TrimSuffix(t, ")"), "(")
		if hasArg && slices.Contains(openCodeToolKeys[0].grant, name) {
			// OpenCode reads a trailing " *" as "and any arguments, or none".
			bashPatterns = append(bashPatterns, strings.TrimSpace(strings.TrimSuffix(arg, ":*"))+" *")
			continue
		}
		granted[t] = true
	}
	var buf bytes.Buffer
	for _, k := range openCodeToolKeys {
		if slices.ContainsFunc(k.grant, func(g string) bool { return granted[g] }) {
			continue
		}
		if k.key == "bash" && len(bashPatterns) > 0 {
			buf.WriteString("  bash:\n    \"*\": deny\n")
			for _, p := range bashPatterns {
				buf.WriteString("    " + strconv.Quote(p) + ": allow\n")
			}
			continue
		}
		buf.WriteString("  " + k.key + ": deny\n")
	}
	if buf.Len() == 0 {
		return nil
	}
	return append([]byte("permission:\n"), buf.Bytes()...)
}
