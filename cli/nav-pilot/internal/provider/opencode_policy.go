package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/agentpakke"
	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
)

// Policy nav-pilot enforces on every OpenCode session it launches (#1027,
// decision 4 in #1022). It travels in OPENCODE_CONFIG_CONTENT, which OpenCode
// merges after the user's and the project's config, so it holds whatever
// either says and nothing is written to the user's file.
//
//   - share "disabled": /share would upload the session to opencode.ai.
//   - autoupdate "notify": an update past the tested range reaches the
//     developer as a notice, not as a new binary mid-week.
var openCodePolicy = map[string]any{"share": "disabled", "autoupdate": "notify"}

// OpenCode2TestedRange is the opencode versions nav-pilot's OpenCode path is
// tested against: the plugin hooks the bridge and the dispatch gate rely on,
// the config merge order, the permission schema. Raise it after running the
// e2e journeys and the real-opencode checks in docs/opencode-hooks.md against
// the new release.
const OpenCode2TestedRange = ">=2.0.24,<2.2"

// ownLocalProviderBlock reports whether v is the local provider block this
// launch put in launchConfig, compared as JSON.
func ownLocalProviderBlock(launchConfig map[string]any, v any) bool {
	providers, _ := launchConfig["provider"].(map[string]any)
	own, ok := providers[LocalProviderID]
	if !ok {
		return false
	}
	a, _ := json.Marshal(own)
	b, _ := json.Marshal(v)
	return bytes.Equal(a, b)
}

func applyOpenCodePolicy(env []string) []string {
	return withOpenCodeConfigContent(env, openCodePolicy)
}

// OpenCode 2 gives global provider policies precedence over inline config.
// Refuse conflicting rules rather than silently widening this session.
// pakke names the agentpakke of a staged launch, "" otherwise. launchConfig is
// the Tier 1 launch's own OPENCODE_CONFIG_CONTENT additions, nil when staged.
func applyOpenCodeProviderPolicy(env []string, projectDir string, allowLocal bool, args []string, pakke string, launchConfig map[string]any) ([]string, error) {
	allowed := []string{"github-copilot"}
	if allowLocal {
		allowed = append(allowed, LocalProviderID)
	}
	want := strings.Join(allowed, ", ")
	getenv := openCodeEnvGetter(env)
	// Not installed: cplt's own not-found message says what to do.
	if _, err := lookPath("opencode"); err != nil {
		return withOpenCodeConfigContent(env, map[string]any{"enabled_providers": allowed}), nil
	}
	major := openCodeMajor()
	if major == 0 {
		return nil, fmt.Errorf("cannot verify OpenCode provider policy: version unavailable; check opencode --version before launching nav-pilot")
	}
	model := openCodeModelArg(args)
	stage := getenv("OPENCODE_CONFIG_DIR")
	for _, doc := range openCodeConfigDocuments(projectDir, env, false) {
		where := doc.path
		if pakke != "" && stage != "" && strings.HasPrefix(doc.path, stage+string(filepath.Separator)) {
			where = "agentpakke " + pakke
		}
		conflict := func(what string) error {
			if where != doc.path {
				return fmt.Errorf("%s ships a config that %s; launch another pakke or ask its owner. nav-pilot sessions allow only %s", where, what, want)
			}
			return fmt.Errorf("%s in %s conflicts with nav-pilot's provider restriction; nav-pilot sessions allow only %s", what, doc.path, want)
		}
		// Check the file as written, with placeholders, and as opencode sees
		// it after {env:} substitution with this launch environment.
		for _, content := range [][]byte{doc.content, expandOpenCodeEnv(doc, getenv)} {
			// Exact keys: OpenCode reads them case-sensitively, encoding/json
			// would not.
			var top map[string]json.RawMessage
			if err := json.Unmarshal(stripJSONC(content), &top); err != nil {
				return nil, fmt.Errorf("cannot verify OpenCode provider policy in %s: invalid configuration; correct the config before launching nav-pilot", doc.path)
			}
			if doc.path == openCodeConfigContentEnv && model == "" {
				_ = json.Unmarshal(top["model"], &model)
			}
			// A redefined allowed provider sends its traffic elsewhere (measured on
			// opencode 2.1.2: options.baseURL, settings.baseURL, npm). Any routing
			// key anywhere under the entry counts, models and variants included,
			// in the legacy provider map and opencode 2's native providers map.
			// The mlx block is nav-pilot's own, with the loop guard's address: in
			// the global config, or in OPENCODE_CONFIG_CONTENT when that config
			// has comments. No other config may reroute it.
			for _, mapKey := range []string{"provider", "providers"} {
				var providers map[string]json.RawMessage
				_ = json.Unmarshal(top[mapKey], &providers)
				for _, id := range allowed {
					raw, ok := providers[id]
					if !ok || (id == LocalProviderID && doc.path == openCodeConfigPath()) {
						continue
					}
					var v any
					_ = json.Unmarshal(raw, &v)
					// A commented config is not rewritten, so the block rides in
					// OPENCODE_CONFIG_CONTENT via launchConfig: exactly
					// nav-pilot's own block passes, anything changed in it does not.
					if id == LocalProviderID && mapKey == "provider" && doc.path == openCodeConfigContentEnv && ownLocalProviderBlock(launchConfig, v) {
						continue
					}
					if k := openCodeRoutingKey(v); k != "" {
						return nil, conflict("redefines provider " + id + " (" + mapKey + "." + id + ": " + k + ")")
					}
				}
			}
			// OpenCode substitutes these before parsing, so an unresolved value
			// here could become an allow rule; fail closed.
			if hasOpenCodePlaceholder(top["enabled_providers"]) || hasOpenCodePlaceholder(top["experimental"]) || hasOpenCodePlaceholder(top["policies"]) {
				return nil, conflict("uses a {file:} or {env:} placeholder in enabled_providers, experimental or policies")
			}
			var enabled []string
			if raw, ok := top["enabled_providers"]; ok && json.Unmarshal(raw, &enabled) != nil {
				return nil, fmt.Errorf("cannot verify OpenCode provider policy in %s: enabled_providers is not a list of strings", doc.path)
			}
			for _, id := range enabled {
				if doc.path != openCodeConfigContentEnv && !slices.Contains(allowed, id) {
					return nil, conflict("enables provider " + id + " (enabled_providers)")
				}
			}
			var exp map[string]json.RawMessage
			_ = json.Unmarshal(top["experimental"], &exp)
			// opencode 2 merges both lists into one (normalize.ts: generated,
			// experimental, native), so either can allow after nav-pilot's deny.
			for _, src := range []struct {
				name string
				raw  json.RawMessage
			}{{"experimental.policies", exp["policies"]}, {"policies", top["policies"]}} {
				var policies []map[string]json.RawMessage
				if src.raw != nil && json.Unmarshal(src.raw, &policies) != nil {
					return nil, fmt.Errorf("cannot verify OpenCode provider policy in %s: %s is not a list", doc.path, src.name)
				}
				for _, p := range policies {
					var action, effect, resource string
					_ = json.Unmarshal(p["action"], &action)
					_ = json.Unmarshal(p["effect"], &effect)
					_ = json.Unmarshal(p["resource"], &resource)
					// Any non-exact allow may re-enable providers after our deny.
					if action == "provider.use" && effect == "allow" && !slices.Contains(allowed, resource) {
						return nil, conflict("allows provider " + resource + " (" + src.name + ")")
					}
				}
			}
		}
	}
	if provider, _, ok := strings.Cut(model, "/"); ok && !slices.Contains(allowed, provider) {
		if pakke != "" {
			return nil, fmt.Errorf("agentpakke %s launches model %s, but nav-pilot sessions allow only %s; launch another pakke or ask its owner", pakke, model, want)
		}
		return nil, fmt.Errorf("model %s is from provider %s, but nav-pilot sessions allow only %s; pick a model from those providers with --model", model, provider, want)
	}
	return withOpenCodeConfigContent(env, map[string]any{"enabled_providers": allowed}), nil
}

// expandOpenCodeEnv substitutes {env:NAME} in doc the way opencode 2.1.4
// does (core/src/config/variable.ts): the raw value first, the JSON-escaped
// value when that does not parse. When neither parses, opencode rejects the
// file anyway, so the nav-pilot-parsed content is kept. In memory only.
func expandOpenCodeEnv(doc openCodeConfigDocument, getenv func(string) string) []byte {
	raw := envPlaceholder.ReplaceAllFunc(doc.raw, func(m []byte) []byte {
		return []byte(getenv(string(envPlaceholder.FindSubmatch(m)[1])))
	})
	if json.Valid(stripJSONC(raw)) {
		return raw
	}
	if escaped := expandOpenCodeServerJSON(doc.raw, getenv); json.Valid(stripJSONC(escaped)) {
		return escaped
	}
	return doc.content
}

// openCodeRoutingKey returns the path of the first key under v that can
// point a provider or model at another backend, "" when there is none. A
// routing key refuses whatever its value, placeholder or not.
func openCodeRoutingKey(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(t)) {
			switch k {
			case "npm", "package", "canonical", "api", "baseURL", "baseUrl", "endpoint", "url":
				return k
			}
			// A substituted key could become one of the above. Placeholders
			// in other values (apiKey) are fine.
			if hasOpenCodePlaceholder([]byte(k)) {
				return k
			}
			if sub := openCodeRoutingKey(t[k]); sub != "" {
				return k + "." + sub
			}
		}
	case []any:
		for _, e := range t {
			if sub := openCodeRoutingKey(e); sub != "" {
				return sub
			}
		}
	}
	return ""
}

func hasOpenCodePlaceholder(raw []byte) bool {
	return bytes.Contains(raw, []byte("{file:")) || bytes.Contains(raw, []byte("{env:"))
}

// openCodeModelArg is the session model named on the opencode command line.
func openCodeModelArg(args []string) string {
	for i, a := range args {
		if a == "--" {
			break
		}
		if (a == "--model" || a == "-m") && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, "--model="); ok {
			return v
		}
	}
	return ""
}

// applyOpenCodeOwnDirs lets the session read the instructions, agents and
// skills nav-pilot installs in opencode's config directory, and in a staged
// launch's OPENCODE_CONFIG_DIR, without an external_directory request. Those
// directories are outside the project, so a model that opens a file there
// gets asked, and `opencode run` rejects the request and ends the session
// (#1120). Everything else outside the project still asks.
//
// external_directory "allow" would also let the edit tools write there, and
// a file written to agents/ or instructions/ reaches every later session. So
// edits to the same directories are denied: nav-pilot's sync owns them.
// OpenCode matches an edit by the path relative to the worktree (the git
// root, or "/" outside a repo), so the deny rule is written that way.
//
// OPENCODE_CONFIG_CONTENT is merged over the user's config, and an object
// replaces a plain string there, so the user's own string for either
// permission goes first as "*". A user who denies external_directory
// wholesale gets nothing added.
func applyOpenCodeOwnDirs(env []string, projectDir string) []string {
	docs := openCodeConfigDocs(projectDir, env, false)
	ext, denied := userPermission(docs, "external_directory")
	if denied {
		return env
	}
	edit, _ := userPermission(docs, "edit")
	extRules, editRules := map[string]any{}, map[string]any{}
	// "*" sorts before any path, so it comes first, and the last match wins.
	if ext != "" {
		extRules["*"] = ext
	}
	if edit != "" {
		editRules["*"] = edit
	}
	if projectDir == "" {
		projectDir, _ = os.Getwd()
	}
	worktree := source.FindGitRoot(projectDir)
	if worktree == "" {
		worktree = "/"
	}
	dirs := []string{openCodeConfigDir()}
	for _, e := range env {
		if d, ok := strings.CutPrefix(e, "OPENCODE_CONFIG_DIR="); ok && d != "" {
			dirs = append(dirs, d)
		}
	}
	for _, d := range dirs {
		for _, sub := range []string{"instructions", "agents", "skills"} {
			p := filepath.ToSlash(filepath.Join(d, sub))
			extRules[p+"/*"] = "allow"
			if rel, err := filepath.Rel(worktree, filepath.Join(d, sub)); err == nil {
				editRules[filepath.ToSlash(rel)+"/*"] = "deny"
			}
		}
	}
	return withOpenCodeConfigContent(env, map[string]any{"permission": map[string]any{
		"external_directory": extRules,
		"edit":               editRules,
	}})
}

// userPermission reads permission.<key> across the user's OpenCode configs in
// merge order. str is the last plain-string value for it, which our object
// would otherwise replace; a later object form clears it. deny is whether any
// file denies it wholesale: "deny" as its string, "*": "deny" in its object,
// or the whole permission block denying.
//
// On opencode 2 it also reads the flat `permissions` list, which opencode 2
// joins across files in the same order, the last match winning
// (core/src/permission.ts at v2.0.24): deny is then whether the last rule for
// key on every resource ("*") denies. A list rule is added to, never
// replaced, so it sets no str.
func userPermission(docs [][]byte, key string) (str string, deny bool) {
	isDeny := func(raw json.RawMessage) bool {
		var s string
		return json.Unmarshal(raw, &s) == nil && s == "deny"
	}
	listDeny, ambiguous := false, false
	for _, doc := range docs {
		// Exact keys, as OpenCode reads them: a map, not struct tags.
		var top map[string]json.RawMessage
		if json.Unmarshal(stripJSONC(doc), &top) != nil {
			continue
		}
		var cfg struct {
			Permission  json.RawMessage
			Permissions []struct{ Action, Resource, Effect string }
		}
		cfg.Permission = top["permission"]
		if top["permissions"] != nil {
			var list []json.RawMessage
			_ = json.Unmarshal(top["permissions"], &list)
			for _, e := range list {
				var m map[string]json.RawMessage
				var r struct{ Action, Resource, Effect string }
				if !strictJSONKeys(e, []string{"action", "resource", "effect"}) || json.Unmarshal(e, &m) != nil {
					ambiguous = true // fail closed: Go may read this entry differently
					continue
				}
				_ = json.Unmarshal(m["action"], &r.Action)
				_ = json.Unmarshal(m["resource"], &r.Resource)
				_ = json.Unmarshal(m["effect"], &r.Effect)
				cfg.Permissions = append(cfg.Permissions, r)
			}
		}
		for _, r := range cfg.Permissions {
			// ponytail: path.Match for opencode's Wildcard; the same for
			// action names, which have no slash.
			if ok, _ := path.Match(r.Action, key); ok && r.Resource == "*" {
				listDeny = r.Effect == "deny"
			}
		}
		if cfg.Permission == nil {
			continue
		}
		// A string block is {"*": value} to OpenCode, per file.
		if isDeny(cfg.Permission) {
			deny = true
		}
		var block map[string]json.RawMessage
		if json.Unmarshal(cfg.Permission, &block) != nil {
			continue
		}
		if isDeny(block["*"]) {
			deny = true
		}
		v, ok := block[key]
		if !ok {
			continue
		}
		var s string
		var obj map[string]json.RawMessage
		switch {
		case json.Unmarshal(v, &s) == nil:
			str, deny = s, deny || s == "deny"
		case json.Unmarshal(v, &obj) == nil:
			str, deny = "", deny || isDeny(obj["*"])
		}
	}
	return str, deny || listDeny || ambiguous
}

// OpenCodeVersionStatus reports the installed opencode's version and whether
// it is inside [OpenCode2TestedRange]. err is set when the version could not
// be read.
func OpenCodeVersionStatus() (version string, tested bool, err error) {
	out, err := cachedVersion("opencode", clientProbeTimeout)
	if err != nil {
		return "", false, err
	}
	v, err := parseClientVersion("opencode", out)
	if err != nil {
		return "", false, err
	}
	version = fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2])
	rng, err := agentpakke.ParseVersionRange(OpenCode2TestedRange)
	if err != nil {
		return "", false, err
	}
	return version, rng.Contains(v), nil
}

// warnUntestedOpenCode says, and only says, when the opencode about to launch
// is outside the tested range. A version check must not be what stops a
// session: the developer may have good reason to run a newer opencode, and
// the parts that could break fail in the safe direction (redaction withholds).
func warnUntestedOpenCode() {
	v, tested, err := OpenCodeVersionStatus()
	if err != nil || tested || !SeenChanged("opencode-untested", v+" "+OpenCode2TestedRange) {
		return
	}
	fmt.Fprintf(os.Stderr, "%s opencode %s is outside the tested range (%s). Hooks, the dispatch gate and the session policy may not apply as described. See %s.\n",
		domain.Yellow("⚠"), v, OpenCode2TestedRange, domain.Bold("nav-pilot doctor"))
}

// warnCpltRecommended prints the cplt recommendation at a cplt launch of any
// client, once per recommended version and reason set: a later recommendation
// says it again. The opencode reasons are named only on an opencode 2 launch,
// and are seen apart from the client-neutral line, so someone who saw that
// line under Copilot still gets them under OpenCode, and switching clients
// back and forth repeats neither (#1962). An up-to-date cplt clears both.
func warnCpltRecommended(agent string) {
	opencode := agent == "opencode" && openCodeMajor() == 2
	n := cpltRecommendedNotice(opencode)
	if n == "" {
		SeenChanged("cplt-recommended", "")
		SeenChanged("cplt-recommended-opencode", "")
		return
	}
	key := "cplt-recommended"
	if opencode {
		key += "-opencode"
	}
	if SeenChanged(key, cpltRecommended) || Verbose {
		fmt.Fprintf(os.Stderr, "%s %s\n", domain.Yellow("⚠"), n)
		// The opencode line holds the neutral reason too, so Copilot need not
		// say it again.
		if opencode {
			SeenChanged("cplt-recommended", cpltRecommended)
		}
	}
}

// CpltRecommendedNotice is doctor's line: the opencode reasons are named when
// opencode 2 is installed.
func CpltRecommendedNotice() string { return cpltRecommendedNotice(openCodeMajor() == 2) }

// cpltRecommendedNotice is one line with every reason to update a cplt older
// than cpltRecommended, or "" at or above it (or when unreadable).
func cpltRecommendedNotice(opencode bool) string {
	out, err := probeCpltVersion()
	stamp := cpltStamp(out)
	if err != nil || stamp == "" || stamp >= cpltRecommended {
		return ""
	}
	reasons := "it starts without a prompt when nothing changed, keeps headless runs quiet when nothing changed, and runs Nais MCP through cplt's broker"
	if opencode {
		reasons = "it starts without a prompt when nothing changed, keeps headless runs quiet when nothing changed, runs Nais MCP through cplt's broker, lets GitHub MCP work in opencode, blocks the API keys opencode's voice feature reads, and leaves nav-pilot's own state out of the \"NOT audited\" note"
	}
	return fmt.Sprintf("cplt %s or newer is recommended: %s. Update cplt: %s", cpltRecommended, reasons, domain.Bold(cpltUpgradeHint()))
}

// openCodeVoiceEnv are the env vars opencode 2.1.3's voice feature reads
// (packages/core/src/voice.ts:179-184). Voice is not allowed under nav-pilot.
var openCodeVoiceEnv = []string{"OPENAI_API_KEY", "XAI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GENERATIVE_AI_API_KEY", "GEMINI_API_KEY"}

// withDenyVoiceEnv adds --deny-env for openCodeVoiceEnv on opencode 2 when
// cplt is at least cpltDenyEnv (navikt/cplt#817). An older cplt rejects the
// unknown flag, so it gets none; CpltRecommendedNotice nudges instead.
func withDenyVoiceEnv(args []string) []string {
	if openCodeMajor() != 2 {
		return args
	}
	out, err := probeCpltVersion()
	if err != nil || cpltStamp(out) < cpltDenyEnv {
		return args
	}
	for _, v := range openCodeVoiceEnv {
		args = append(args, "--deny-env", v)
	}
	return args
}

// cpltStateWriteFlag is the flag for a nav-pilot-owned state dir:
// --allow-write-state from cpltAllowWriteState on, which cplt leaves out of the
// "NOT audited" exit warning; --allow-write on an older or unreadable cplt.
func cpltStateWriteFlag() string {
	out, err := probeCpltVersion()
	if err != nil || cpltStamp(out) < cpltAllowWriteState {
		return "--allow-write"
	}
	return "--allow-write-state"
}

// CheckOpenCodeMajor stops a launch on any opencode but 2. Support for
// opencode 1 ended on 2026-12-03 (#1934): nav-pilot's bridge, gate and
// policy only exist for opencode 2. opencode 3 or newer may have changed the
// flags, the plugin API and how config loads, so a session could start
// without nav-pilot's hooks and MCP policy. A prerelease such as
// "opencode v3.0.0-beta.1" does not parse as a version, so the major is read
// from the raw line. An unreadable version passes here;
// applyOpenCodeProviderPolicy then refuses the launch.
func CheckOpenCodeMajor() error {
	n := openCodeMajor()
	if n == 0 || n == 2 {
		return nil
	}
	out, _ := cachedVersion("opencode", clientProbeTimeout)
	v := strings.TrimPrefix(strings.TrimSpace(out), "opencode ")
	if n < 2 {
		return fmt.Errorf("opencode %s is no longer supported. Upgrade to opencode 2: %s\n"+
			"  The upgrade is one-way (opencode 2 converts the opencode 1 database) and you log in again (auth.json is not carried over)",
			v, domain.Bold(OpenCode2InstallHint()))
	}
	return fmt.Errorf("opencode %s is newer than nav-pilot supports (opencode 2): its flags, plugins and config loading may have changed.\n\n  Install opencode 2: %s",
		v, domain.Bold(OpenCode2InstallHint()))
}

// openCodeMajor is the installed opencode's major version, read from the raw
// version line so a prerelease counts. Unreadable is 0; provider-policy
// enforcement refuses that case rather than guessing config precedence.
func openCodeMajor() int {
	out, _ := cachedVersion("opencode", clientProbeTimeout)
	m := openCodeMajorPattern.FindStringSubmatch(strings.TrimSpace(out))
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// OpenCodeMajor exports openCodeMajor for launch telemetry.
func OpenCodeMajor() int { return openCodeMajor() }

var openCodeMajorPattern = regexp.MustCompile(`(?i)^(?:opencode )?v?(\d+)\.`)

// openCode2CpltFloor is the oldest cplt nav-pilot runs opencode 2 under, on
// macOS and Linux alike: release 2026.10.22-172931-b37a8ab. Earlier floors
// brought navikt/cplt#716 (the session's service spawns inside the sandbox,
// not the host's background service with no hooks, gate or policy), #720,
// #722, #735 (fail closed on an unreadable opencode version), #736 (no
// credential leak through planted .agents, .claude or .opencode symlinks) and
// #740 (opencode 2 under bubblewrap on Linux). This floor adds #795 (v2
// favourites and history), #799 (git plumbing for opencode's snapshots) and
// #798 (v2 plugin and MCP grants). Raised 2026-10-22 in #1907.
const openCode2CpltFloor = "2026.10.22-172931"

// cpltRecommended is the cplt nav-pilot nudges every cplt launch towards
// without requiring it (owner decision 2026-10-23: nudge, don't require):
// navikt/cplt#807, the host-side auth proxy GitHub MCP needs in opencode;
// navikt/cplt#817, --deny-env for the voice keys; and the MCP broker, which
// runs Nais MCP on the host for the sandbox; 2026.10.24-160000 adds no prompt
// when nothing changed and --allow-write-state; 2026.10.24-184905 keeps headless
// runs quiet when nothing changed. Raise it when a release brings
// something users gain, and list the gain in CpltRecommendedNotice.
const cpltRecommended = "2026.10.24-184905"

// cpltDenyEnv is the first cplt with --deny-env (navikt/cplt#817). Kept apart
// from cpltRecommended so a cplt between the two keeps the flag.
const cpltDenyEnv = "2026.10.23-070444"

// cpltAllowWriteState is the first cplt with --allow-write-state.
const cpltAllowWriteState = "2026.10.24-160000"

// errCpltTooOld marks checkOpenCode2Launch's refusal of a cplt older than
// minOpenCode2CpltStamp, so telemetry can tell it from argument refusals.
var errCpltTooOld = errors.New("cplt too old")

// hostOS is runtime.GOOS; tests set it.
var hostOS = runtime.GOOS

// minOpenCode2CpltStamp is the cplt floor for opencode 2 on hostOS, "" where
// cplt does not run it. On Linux cplt runs opencode 2 under bubblewrap and
// refuses a host without it, with install instructions.
func minOpenCode2CpltStamp() string {
	if hostOS == "darwin" || hostOS == "linux" {
		return openCode2CpltFloor
	}
	return ""
}

// checkOpenCode2Launch refuses an opencode 2 launch that would run outside the
// sandboxed per-session service: a cplt without #716 (or one whose version
// cannot be read, fail-closed as checkCpltFloor), arguments that connect
// the client to another server, or a platform other than macOS and Linux, where cplt
// does not run opencode 2. An opencode whose version cannot be read still
// needs the cplt floor, so cplt's own fail-closed refusal (#735) is there if it really is opencode 2.
var lookPath = exec.LookPath

func checkOpenCode2Launch(args []string) error {
	out, _ := cachedVersion("opencode", clientProbeTimeout)
	if !openCodeMajorPattern.MatchString(strings.TrimSpace(out)) {
		if _, err := lookPath("opencode"); err != nil {
			return nil // not installed: nothing to launch, doctor reports it elsewhere
		}
		// cplt may still see opencode 2, so keep the argument refusals too.
		if err := checkOpenCode2Cplt(); err != nil {
			return err
		}
	} else if minOpenCode2CpltStamp() == "" {
		return fmt.Errorf("opencode 2 runs under cplt on macOS and Linux only, and nav-pilot never launches a client outside cplt")
	}
	if openCodeAttachArg(args) {
		return fmt.Errorf("attach is not allowed on opencode 2: it connects to a server outside the sandboxed session nav-pilot starts (a run message that starts with the word attach: quote it)")
	}
	for _, a := range args {
		if a == "--" {
			break // what follows is the message, not options
		}
		if a == "--standalone" {
			return fmt.Errorf("--standalone is not supported on opencode 2 under cplt: the client cannot reach a standalone service in the sandbox")
		}
		if a == "--server" || a == "--attach" || strings.HasPrefix(a, "--server=") || strings.HasPrefix(a, "--attach=") {
			return fmt.Errorf("%s is not allowed on opencode 2: it connects to a server outside the sandboxed session nav-pilot starts", a)
		}
	}
	return checkOpenCode2Cplt()
}

// openCodeValueFlags are the opencode options that take a separate value, from
// `opencode --help` and `opencode run --help` of v2.1.3.
var openCodeValueFlags = map[string]bool{
	"--server": true, "--session": true, "-s": true, "--prompt": true,
	"--log-level": true, "--completions": true, "-m": true, "--model": true,
	"--agent": true, "--format": true, "-f": true, "--file": true, "--title": true,
}

// openCodeAttachArg reports whether args, in the order opencode gets them,
// could start its attach subcommand: a bare "attach" before "--" or before
// another subcommand. The value of a flag in openCodeValueFlags is skipped.
// Any other flag may still take the next word (a boolean takes a literal
// true/false, an unknown flag takes anything), so that word cannot be trusted
// to be the subcommand and the search goes on past it: refusing too much
// (`--auto run attach …`) over missing `--auto false attach`.
func openCodeAttachArg(args []string) bool {
	afterFlag := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return false
		case a == "attach":
			return true
		case openCodeValueFlags[a]:
			i++
			afterFlag = false
		case strings.HasPrefix(a, "-"):
			afterFlag = true
		case openCodeSubcommands[a] && !afterFlag:
			return false // what follows belongs to that subcommand
		default:
			afterFlag = false
		}
	}
	return false
}

// checkOpenCode2Cplt refuses a cplt older than minOpenCode2CpltStamp. On a
// platform without a floor (an unreadable opencode version there), the
// floor stands in so cplt's fail-closed refusal (#735) is still present.
func checkOpenCode2Cplt() error {
	floor := minOpenCode2CpltStamp()
	if floor == "" {
		floor = openCode2CpltFloor
	}
	out, err := probeCpltVersion()
	if errors.Is(err, errCpltNotFound) {
		return nil // the launch's own cplt-missing path (ErrCpltMissing) says how to install it
	}
	found := strings.TrimSpace(out)
	if err != nil {
		found = err.Error()
	}
	if stamp := cpltStamp(out); err != nil || stamp == "" || stamp < floor {
		return fmt.Errorf("%w: opencode 2 needs cplt %s or newer (favourites and history, git snapshots, plugin and MCP grants), found %q.\n\n  Update cplt: %s",
			errCpltTooOld, floor, found, domain.Bold(cpltUpgradeHint()))
	}
	return nil
}

// OpenCodeLaunchCheck is checkOpenCode2Launch for doctor: what a plain
// `nav-pilot opencode` would be refused for.
func OpenCodeLaunchCheck() error { return checkOpenCode2Launch(nil) }

// brewKegPattern pulls the formula name out of a Homebrew Cellar path.
var brewKegPattern = regexp.MustCompile(`/Cellar/([^/]+)/`)

// OpenCode2InstallVersion is the opencode 2 release nav-pilot is tested with.
const OpenCode2InstallVersion = "2.1.4"

// OpenCode2MiseInstall installs opencode 2 through mise. The package's install
// script needs node, so mise lends it one without adding node to the user's
// own config.
const OpenCode2MiseInstall = "mise x node@24 -- mise use -g opencode@" + OpenCode2InstallVersion

// OpenCode2InstallHint replaces the opencode on PATH with opencode 2, through
// Homebrew when that is how it came, otherwise mise on Linux, otherwise npm.
func OpenCode2InstallHint() string {
	path, _ := exec.LookPath("opencode")
	resolved, _ := filepath.EvalSymlinks(path)
	shim := filepath.Base(resolved) == "mise"
	if !shim && domain.PkgOwner(path) == domain.PkgBrew {
		keg := "opencode"
		if m := brewKegPattern.FindStringSubmatch(resolved); m != nil {
			keg = m[1]
		}
		return "brew uninstall " + keg + " && brew install anomalyco/tap/opencode-v2"
	}
	install := "npm i -g @opencode/cli@" + OpenCode2InstallVersion
	if _, err := exec.LookPath("mise"); err == nil && hostOS == "linux" {
		install = OpenCode2MiseInstall
	}
	tool := ""
	if shim || strings.Contains(resolved, "/mise/installs/") {
		tool = openCodeMiseTool(resolved, shim)
	}
	switch {
	case tool == "opencode":
		return OpenCode2MiseInstall
	case tool != "" && tool != "node":
		// mise would keep putting this tool's opencode first on PATH.
		return "mise unuse -g " + tool + " && " + install
	case tool == "node", strings.Contains(resolved, "node_modules"):
		// opencode-ai owns the bin link; installing over it fails with EEXIST.
		return "npm uninstall -g opencode-ai && " + install
	case strings.Contains(resolved, "/.opencode/bin/"):
		// The install script's binary would shadow the new one on PATH.
		return "rm ~/.opencode/bin/opencode && " + install
	}
	return install
}

// openCodeMiseTool is the mise tool that provides opencode, such as "node" for
// an npm install under mise's node, or "" when mise does not say. A shim is a
// symlink to the mise binary, which need not be on PATH itself.
func openCodeMiseTool(resolved string, shim bool) string {
	mise := "mise"
	if shim {
		mise = resolved
	}
	out, err := runStagedProbe(clientProbeTimeout, mise, "which", "--plugin", "opencode")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// OpenCodeLoggedIn reports whether opencode has a GitHub Copilot credential,
// the only provider a nav-pilot session allows. It asks opencode itself
// (`opencode auth list --standalone --format json`, opencode 2), from an
// empty directory: the
// credentials live in opencode's own database, which nav-pilot does not read.
// Any error, timeout or output it does not recognise counts as not logged in.
func OpenCodeLoggedIn() bool {
	path, err := exec.LookPath("opencode")
	if err != nil {
		return false
	}
	// Run in an empty directory with no OPENCODE_* variables: in a repo,
	// opencode loads its .opencode/plugin/ on the host, outside cplt and
	// before plugin consent.
	dir, err := os.MkdirTemp("", "nav-pilot-opencode-auth-")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	// opencode also walks up from its directory for project config, so a
	// TMPDIR inside the checkout would bring the repo's plugins back. Fail
	// closed: no probe, not logged in.
	if insideWorkingRepo(dir) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "auth", "list", "--standalone", "--format", "json")
	cmd.Dir = dir
	cmd.WaitDelay = time.Second // a child holding stdout must not stretch the timeout
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "OPENCODE_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "OPENCODE_DISABLE_PROJECT_CONFIG=1")
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	var entries []struct {
		ID          string            `json:"id"`
		Connections []json.RawMessage `json:"connections"`
	}
	if json.Unmarshal(out, &entries) != nil {
		return false
	}
	for _, e := range entries {
		if e.ID == "github-copilot" && len(e.Connections) > 0 {
			return true
		}
	}
	return false
}

// insideWorkingRepo reports whether dir lies inside the working directory or
// the git checkout that contains it. Any error counts as inside.
func insideWorkingRepo(dir string) bool {
	cwd, err := os.Getwd()
	if err != nil {
		return true
	}
	resolve := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	dir, cwd = resolve(dir), resolve(cwd)
	roots := []string{cwd}
	for d := cwd; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			roots = append(roots, d)
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	for _, r := range roots {
		if rel, err := filepath.Rel(r, dir); err != nil || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
			return true
		}
	}
	return false
}
