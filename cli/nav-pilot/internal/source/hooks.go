package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
)

// A hook is the fifth artifact kind, and the only one that is executable code
// rather than text the model reads. Two things follow from that, and both live
// in this file.
//
// First, the config it has to end up in is not nav-pilot's own file. Repo scope
// shares one conventional file, .github/hooks/copilot-hooks.json — the name
// apps/mcp-onboarding/mcp.go probes for and internal/readiness recommends — and
// a user may already have their own entries in it. Installing therefore merges;
// it never overwrites. User scope needs no merge: ~/.copilot/hooks/ is a
// directory of separate files, one per hook (confirmed against rtk-rewrite.json,
// written there by the unrelated rtk binary).
//
// Second, nav-pilot must be able to find its own entries again without touching
// anyone else's. Every entry it writes carries HookMarker, and both the merge
// and the uninstall key off it: an unmarked entry is the user's and is never
// added to, updated, or removed.
//
// The two files speak different dialects, and the dialect is read off the two
// working examples rather than chosen:
//
//   - repo: {"hooks": {"preToolUse": [{… "timeoutSec": 5}]}} — the shape in this
//     repo's own .github/hooks/copilot-hooks.json, measured working in #557
//     (uu3 went from 0/5 to 9/10 with a non-empty NAV_PILOT_HOOK_DEBUG log).
//   - user: {"hooks": {"PreToolUse": [{… "timeout": 5}]}} — the shape rtk wrote
//     to ~/.copilot/hooks/rtk-rewrite.json.
//
// The hook scripts themselves read both payload dialects, so the casing of the
// event name changes only what the payload keys are called, never what the gate
// decides (see the contract note in hooks/ask-first-aria.py).

const (
	// HookMarker is the field that identifies an entry as nav-pilot's own. Its
	// value is the hook name, so an update can find the one entry it owns even
	// when several are installed.
	HookMarker = "navPilot"

	// RepoHooksConfig is the shared, conventional file repo-scope hooks merge into.
	RepoHooksConfig = "copilot-hooks.json"

	hookEventRepo = "preToolUse"
	hookEventUser = "PreToolUse"

	// HookEventPostToolUse is the user-dialect event for a hook that runs after
	// the tool, with its result. nav-pilot's own built-in hooks use it; the
	// Python hook artifacts are all preToolUse gates.
	HookEventPostToolUse = "PostToolUse"
)

// HookMeta is the sidecar a hook ships alongside its script: hooks/<name>.py is
// the code, hooks/<name>.hook.json says which tool calls it should see. It is
// separate from the script because the matcher is config the installer has to
// read, and parsing it out of Python would be worse.
type HookMeta struct {
	Matcher    string `json:"matcher"`
	TimeoutSec int    `json:"timeoutSec"`
	// FailClosed makes the gate deny the call when it cannot answer: python3
	// missing, the script failing, or the watchdog killing it. Off by default,
	// since a slow machine then blocks the agent.
	FailClosed bool `json:"failClosed,omitempty"`
}

// HookMetaSuffix is the sidecar's extension.
const HookMetaSuffix = ".hook.json"

// LoadHookMeta reads the sidecar for a resolved hook. A missing or unreadable
// sidecar is not fatal: the hook still installs, with no matcher (every tool
// call) and the default timeout. Refusing to install would turn a missing config
// file into a missing gate, which is the failure #569 exists to end.
func LoadHookMeta(scriptPath string) HookMeta {
	meta := HookMeta{TimeoutSec: 5}
	base := strings.TrimSuffix(scriptPath, filepath.Ext(scriptPath))
	data, err := os.ReadFile(base + HookMetaSuffix)
	if err != nil {
		return meta
	}
	var got HookMeta
	if err := json.Unmarshal(data, &got); err != nil {
		return meta
	}
	if got.TimeoutSec <= 0 {
		got.TimeoutSec = meta.TimeoutSec
	}
	// HookCommand kills the script two seconds before the deadline, the margin
	// sh, mktemp, a python3 shim and the cleanup need under load; the floor of
	// 3 s keeps at least one second for the script itself.
	got.TimeoutSec = max(3, got.TimeoutSec)
	return got
}

// HookCommand is the shell command a hook entry runs. Unless the gate asks for
// failClosed, every way python3 can fail allows the call instead of denying it,
// because for most gates failing closed is worse than no gate: no python3 at all (the `command -v` guard), a script
// that exits non-zero (its output is dropped), and a python3 too slow to
// answer.
//
// The last one needs a deadline of its own. The script is killed two seconds
// before timeoutSec, and a killed script has allowed the call. Copilot 1.0.94
// allows a call whose hook outlives timeoutSec too (measured; DESIGN.md "Hook-
// watchdog og klientens frist"), so what the watchdog buys is a shorter wait
// and a verdict that is ours rather than the client's: a missed margin costs
// time, not a deny. macOS has no timeout(1), so the watchdog is plain sh: a
// background sleep that kills python3, itself killed once python3 is done.
// Killing the watchdog subshell can leave its `sleep` running until it ends on
// its own; it holds no pipe of the hook's and kills nothing once python3 has
// been reaped, so it is left alone rather than chased with job control that a
// non-interactive sh does not have.
//
// The script writes to temp files, printed once it exits 0, rather than to the
// hook's own stdout and stderr: a python3 behind a wrapper (pyenv, asdf) leaves
// children that would hold those pipes open past the kill, and Copilot waits
// for them. Without a temp directory the gate is skipped, since unguarded it
// could outlive the deadline. python3 runs in the background, where sh gives it
// /dev/null for stdin, so the payload is handed over on fd 3. The shell's own
// stderr goes to /dev/null (fd 4 keeps the real one for the script's), so
// bash-as-sh does not report the jobs it killed.
//
// After the kill nothing else is started that the hook waits for: a killed
// script (143, SIGTERM) has neither file printed, an empty stderr file is not
// cat'ed either ([ is a builtin), and rm runs in the background, holding none
// of the hook's pipes. A script that fails on its own still shows its stderr. On a busy Mac a process that does
// nothing took up to 5 s from start to exit, and two of them after the kill
// used up the two-second margin (hack/probes/RESULTS.md, 2026-10-08).
//
// The path is single-quoted: a HOME with a space in it would otherwise make
// python3 fail to open the script, and every call would be allowed.
//
// failClosed turns each of those allows into a deny: the command prints a
// permissionDecision of deny, with printf, a builtin, so the kill path still
// waits for nothing it starts (the background rm stays the only child, as
// above). The reason names the gate and says whether it was killed
// (143) or failed; the name is JSON-encoded and then single-quoted, so a name
// with quotes or a newline cannot break out of either. A script that exits 0
// has answered, whatever it printed: an empty answer allows, and only the
// client decides what an unparseable one means. The flag cannot cover a hook
// that does not start at all before Copilot's own deadline; Copilot then
// allows the call whatever this says.
func HookCommand(scriptPath string, timeoutSec int, failClosed bool) string {
	deadline := max(1, timeoutSec-2)
	fail, ok := "exit 0", `[ $r = 0 ] && cat "$o"`
	if failClosed {
		name := strings.TrimSuffix(filepath.Base(scriptPath), filepath.Ext(scriptPath))
		deny := func(why string) string {
			j, _ := json.Marshal(map[string]string{"permissionDecision": "deny",
				"permissionDecisionReason": name + " " + why + ", så kallet er stoppet"})
			return "printf '%s\\n' " + shellQuote(string(j))
		}
		fail = deny("feilet") + "; exit 0"
		ok = `if [ $r = 0 ]; then cat "$o"; elif [ $r = 143 ]; then ` + deny("svarte ikke innen fristen") + "; else " + deny("feilet") + "; fi"
	}
	return fmt.Sprintf("command -v python3 >/dev/null 2>&1 || { %[3]s; }; "+
		"o=$(mktemp) && e=$(mktemp) || { rm -f \"$o\"; %[3]s; }; exec 3<&0 4>&2 2>/dev/null; "+
		"python3 %[1]s <&3 >\"$o\" 2>\"$e\" 3<&- 4>&- & p=$!; "+
		"(sleep %[2]d; kill $p) >/dev/null 3<&- 4>&- & w=$!; "+
		"wait $p; r=$?; %[4]s; [ $r != 143 ] && [ -s \"$e\" ] && cat \"$e\" >&4; kill $w; rm -f \"$o\" \"$e\" >/dev/null 4>&- & exit 0",
		shellQuote(scriptPath), deadline, fail, ok)
}

// HookPowerShell is the command Copilot runs on Windows, where it would
// otherwise run HookCommand's sh syntax and deny every matched call when that
// fails. Copilot takes `powershell` there and `command` elsewhere:
// https://docs.github.com/en/copilot/reference/hooks-reference
//
// -X utf8, because Python before 3.15 reads stdin in the system code page and
// the gates then miss, or fail on, the UTF-8 payload Copilot sends. Without
// python, or when the script fails without an answer, the call is allowed.
// Unlike in HookCommand, an answer the script printed before it failed still
// counts: a script that prints a deny and exits 2 denies the call here.
// There is no watchdog: Copilot itself allows a call whose hook times out.
//
// A failClosed gate cannot be honoured without one, so it gets no PowerShell
// command, and Windows goes on denying the calls it matches.
func HookPowerShell(scriptPath string, failClosed bool) string {
	if failClosed {
		return ""
	}
	return "if (Get-Command python -ErrorAction SilentlyContinue) { python -X utf8 " + powerShellQuote(scriptPath) + " }; exit 0"
}

// powerShellQuote quotes s for PowerShell, which also ends a single-quoted
// string at a typographic single quote. Each one is doubled.
func powerShellQuote(s string) string {
	for _, q := range []string{"'", "‘", "’", "‚", "‛"} {
		s = strings.ReplaceAll(s, q, q+q)
	}
	return "'" + s + "'"
}

// shellQuote quotes s for sh: single quotes, with each ' written as '\”.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// hooksFile is a Copilot hooks config, with every entry kept as raw JSON.
//
// Foreign entries survive a merge byte-for-byte because they are never decoded:
// a struct round-trip would drop any field this type does not know about, which
// is exactly what "merging must not damage the user's own hooks" forbids.
type hooksFile struct {
	Version int                          `json:"version"`
	Hooks   map[string][]json.RawMessage `json:"hooks,omitempty"`

	// rest preserves top-level keys the config may carry that are none of
	// nav-pilot's business.
	rest map[string]json.RawMessage
}

func readHooksFile(path string) (*hooksFile, error) {
	f := &hooksFile{Version: 1, Hooks: map[string][]json.RawMessage{}, rest: map[string]json.RawMessage{}}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &f.rest); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if raw, ok := f.rest["version"]; ok {
		_ = json.Unmarshal(raw, &f.Version)
		delete(f.rest, "version")
	}
	if raw, ok := f.rest["hooks"]; ok {
		if err := json.Unmarshal(raw, &f.Hooks); err != nil {
			return nil, fmt.Errorf("parsing hooks in %s: %w", path, err)
		}
		delete(f.rest, "hooks")
	}
	if f.Hooks == nil {
		f.Hooks = map[string][]json.RawMessage{}
	}
	return f, nil
}

func (f *hooksFile) write(path string) error {
	out := map[string]json.RawMessage{}
	for k, v := range f.rest {
		out[k] = v
	}
	version, err := marshalIndent(f.Version, "")
	if err != nil {
		return err
	}
	out["version"] = version
	for event, entries := range f.Hooks {
		if len(entries) == 0 {
			delete(f.Hooks, event)
		}
	}
	if len(f.Hooks) > 0 {
		hooks, err := marshalIndent(f.Hooks, "")
		if err != nil {
			return err
		}
		out["hooks"] = hooks
	}
	data, err := marshalIndent(out, "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// isEmpty reports whether the config carries nothing but its version — the one
// state in which uninstall may delete the file rather than leave it behind.
func (f *hooksFile) isEmpty() bool {
	if len(f.rest) > 0 {
		return false
	}
	for _, entries := range f.Hooks {
		if len(entries) > 0 {
			return false
		}
	}
	return true
}

// markerOf returns the nav-pilot marker on a raw entry, or "" for an entry that
// is not nav-pilot's.
func markerOf(raw json.RawMessage) string {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return ""
	}
	var name string
	if err := json.Unmarshal(probe[HookMarker], &name); err != nil {
		return ""
	}
	return name
}

// HookEntry is one hook nav-pilot installs.
type HookEntry struct {
	Name    string
	Matcher string
	Command string
	// PowerShell is what runs on Windows instead of Command (HookPowerShell).
	PowerShell string
	Timeout    int
	// Event is the user-dialect event the entry is filed under. Empty means
	// PreToolUse, which is what every hook artifact is.
	Event string
	// FailClosed: see HookMeta.FailClosed.
	FailClosed bool
}

// wireEntry is the on-disk shape of an entry nav-pilot writes. It exists as a
// struct rather than a map so the fields land in a readable order: a reviewer
// asking "what does installing this run on my machine" should read type,
// matcher, command in that order, not alphabetically.
type wireEntry struct {
	Type       string `json:"type"`
	Matcher    string `json:"matcher,omitempty"`
	Command    string `json:"command"`
	PowerShell string `json:"powershell,omitempty"`
	TimeoutSec int    `json:"timeoutSec,omitempty"`
	Timeout    int    `json:"timeout,omitempty"`
	NavPilot   string `json:"navPilot"`
	// FailClosed is read by the OpenCode bridge only; Copilot ignores it, as
	// it ignores navPilot. Under Copilot the command itself denies.
	FailClosed bool `json:"failClosed,omitempty"`
}

func (h HookEntry) marshal(event string) (json.RawMessage, error) {
	entry := wireEntry{Type: "command", Matcher: h.Matcher, Command: h.Command, PowerShell: h.PowerShell, NavPilot: h.Name, FailClosed: h.FailClosed}
	if event == hookEventRepo {
		entry.TimeoutSec = h.Timeout
	} else {
		entry.Timeout = h.Timeout
	}
	return marshalIndent(entry, "")
}

// marshalIndent is json.MarshalIndent with HTML escaping off. The commands
// these entries carry are shell (`>/dev/null 2>&1 && …`), and \u003e in a file
// a human is expected to read before trusting it is noise at best.
func marshalIndent(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent != "" {
		enc.SetIndent("", indent)
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// MergeRepoHooks adds or updates nav-pilot's entries in the shared repo config
// at <hooksDir>/copilot-hooks.json, leaving every entry it does not own exactly
// as it found it. Running it twice with the same entries changes nothing.
func MergeRepoHooks(hooksDir string, entries []HookEntry) error {
	path := filepath.Join(hooksDir, RepoHooksConfig)
	f, err := readHooksFile(path)
	if err != nil {
		return err
	}
	list := f.Hooks[hookEventRepo]
	for _, e := range entries {
		raw, err := e.marshal(hookEventRepo)
		if err != nil {
			return err
		}
		replaced := false
		for i, existing := range list {
			if markerOf(existing) == e.Name {
				list[i] = raw
				replaced = true
				break
			}
		}
		if !replaced {
			list = append(list, raw)
		}
	}
	f.Hooks[hookEventRepo] = list
	return f.write(path)
}

// RemoveRepoHooks drops entries nav-pilot marked as its own from the shared
// repo config, and removes the file only once nothing at all is left in it.
// Entries the user wrote are never touched, and a config that still holds one
// stays a valid config.
//
// With no names it drops all of nav-pilot's, which is what uninstall wants.
// With names it drops exactly those, which is what sync wants when one hook's
// script goes away upstream: deleting the script while leaving the entry made
// the CLI run a file that is no longer there on every matching tool call.
func RemoveRepoHooks(hooksDir string, only ...string) (removed int, err error) {
	var wanted map[string]bool
	if len(only) > 0 {
		wanted = make(map[string]bool, len(only))
		for _, n := range only {
			wanted[n] = true
		}
	}
	path := filepath.Join(hooksDir, RepoHooksConfig)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return 0, nil
	}
	f, err := readHooksFile(path)
	if err != nil {
		return 0, err
	}
	for event, list := range f.Hooks {
		kept := list[:0]
		for _, raw := range list {
			if marker := markerOf(raw); marker != "" && (wanted == nil || wanted[marker]) {
				removed++
				continue
			}
			kept = append(kept, raw)
		}
		f.Hooks[event] = kept
	}
	if f.isEmpty() {
		return removed, os.Remove(path)
	}
	return removed, f.write(path)
}

// WriteUserHook writes one hook's own config file into a user-scope hooks
// directory. No merge: each hook is its own file there, so an install can only
// ever overwrite the file it wrote itself.
func WriteUserHook(hooksDir string, entry HookEntry) error {
	event := entry.Event
	if event == "" {
		event = hookEventUser
	}
	raw, err := entry.marshal(event)
	if err != nil {
		return err
	}
	f := &hooksFile{
		Version: 1,
		Hooks:   map[string][]json.RawMessage{event: {raw}},
		rest:    map[string]json.RawMessage{},
	}
	return f.write(filepath.Join(hooksDir, entry.Name+".json"))
}

// UserHookConfigName is the file WriteUserHook produces for a hook, relative to
// the user-scope hooks directory.
func UserHookConfigName(name string) string { return name + ".json" }

// CopilotConfigName is the Copilot CLI's own auto-managed file in the user's
// ~/.copilot. nav-pilot never writes it; it reads one field out of it.
const CopilotConfigName = "config.json"

// FolderTrusted reports whether the Copilot CLI counts dir as trusted, which is
// the condition repo-scope hooks load under at all.
//
// This is the second thing an installed hook needs to be true, beside the path,
// and it is the one that fails quietly. Measured against Copilot CLI 1.0.83 in
// #888, not read off documentation:
//
//   - `copilot -p` in an untrusted folder logs "deferred repo hooks: folder not
//     trusted; skipping repo hooks (status=2)", and .github/hooks/ never loads.
//     User-scope hooks in ~/.copilot/hooks/ load in the same run.
//   - Interactive mode logs the same line at startup, then loads the repo hooks
//     the moment the folder-trust prompt is answered. Prompt mode has no prompt
//     and nobody to answer it, so it stops there.
//   - Trust is the whole gate, not the file name and not the event casing: with
//     the folder trusted, or with COPILOT_ALLOW_ALL=true or
//     GITHUB_COPILOT_PROMPT_MODE_REPO_HOOKS=true set, the same config in the
//     same place fires in the same run.
//
// A trusted ancestor counts: trusting a parent directory loads the repo hooks
// of a checkout inside it, measured the same way. PathWithinRoot resolves
// symlinks on both sides, so a checkout behind the macOS /tmp -> /private/tmp
// link compares like with like.
//
// The file opens with // comment lines the CLI writes itself, so it is not JSON
// from byte zero and parsing starts at the first brace. Anything unreadable
// counts as untrusted: a check that cannot read the file has nothing to say in
// the user's favour, and the cost of being wrong that way is one warning.
func FolderTrusted(copilotHome, dir string) bool {
	data, err := os.ReadFile(filepath.Join(copilotHome, CopilotConfigName))
	if err != nil {
		return false
	}
	brace := bytes.IndexByte(data, '{')
	if brace < 0 {
		return false
	}
	var cfg struct {
		TrustedFolders []string `json:"trustedFolders"`
	}
	if err := json.Unmarshal(data[brace:], &cfg); err != nil {
		return false
	}
	for _, trusted := range cfg.TrustedFolders {
		if trusted != "" && domain.PathWithinRoot(trusted, dir) {
			return true
		}
	}
	return false
}

// HookNamesIn lists the hook names a config file has nav-pilot entries for,
// sorted. Used by tests and by status output.
func HookNamesIn(path string) []string {
	f, err := readHooksFile(path)
	if err != nil {
		return nil
	}
	var names []string
	for _, list := range f.Hooks {
		for _, raw := range list {
			if name := markerOf(raw); name != "" {
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// PreToolUseHooks lists nav-pilot's own preToolUse entries in a Copilot hooks
// config, in either dialect: what the OpenCode bridge runs in Copilot's place.
// Entries without the marker are the user's and are not read. A missing or
// unreadable file has none.
func PreToolUseHooks(path string) []HookEntry {
	f, err := readHooksFile(path)
	if err != nil {
		return nil
	}
	var out []HookEntry
	for _, event := range []string{hookEventRepo, hookEventUser} {
		for _, raw := range f.Hooks[event] {
			var w wireEntry
			if markerOf(raw) == "" || json.Unmarshal(raw, &w) != nil || w.Command == "" {
				continue
			}
			out = append(out, HookEntry{Name: w.NavPilot, Matcher: w.Matcher, Command: w.Command, Timeout: max(w.TimeoutSec, w.Timeout), FailClosed: w.FailClosed})
		}
	}
	return out
}
