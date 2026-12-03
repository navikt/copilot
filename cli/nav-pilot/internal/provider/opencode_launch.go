package provider

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/artifacts"
	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/local"
	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
	"github.com/navikt/copilot/cli/nav-pilot/internal/telemetry"
)

// ConfigPathOverride can be set in tests to redirect the opencode config.
var ConfigPathOverride string

// NavContextDirOverride can be set in tests to redirect Nav context materialization.
var NavContextDirOverride string

// openCodeConfigPath returns the path to opencode's global config.
// Honors ConfigPathOverride (test seam).
// Falls back to opencode.jsonc when opencode.json is absent and opencode.jsonc
// exists, matching MCPConfigPath(MCPClientOpenCode).
// Falls back to os.TempDir() when the home directory cannot be resolved so the
// returned path is always absolute.
func openCodeConfigPath() string {
	if ConfigPathOverride != "" {
		return ConfigPathOverride
	}
	return resolveOpenCodeConfigFile(openCodeConfigDir())
}

func resolveOpenCodeConfigFile(dir string) string {
	p := filepath.Join(dir, "opencode.json")
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		jsonc := filepath.Join(dir, "opencode.jsonc")
		if _, err := os.Stat(jsonc); err == nil {
			return jsonc
		}
	}
	return p
}

// openCodeConfigDir is where opencode reads its own configuration.
//
// XDG_CONFIG_HOME is honoured because opencode honours it. Hardcoding
// ~/.config/opencode meant that for a developer who sets it, every provider block
// nav-pilot wrote, every dispatch policy it registered and every removal it made
// went to a file opencode never reads: local inference silently did nothing, and
// `off` cleaned a file that was never dirty.
func openCodeConfigDir() string {
	return artifacts.OpenCodeConfigDir()
}

// openCodeNavContextDir is where Nav context is materialized: opencode's config
// dir (openCodeConfigDir), where the session reads it and cplt grants it.
// Honors NavContextDirOverride (test seam).
func openCodeNavContextDir() string {
	if NavContextDirOverride != "" {
		return NavContextDirOverride
	}
	return openCodeConfigDir()
}

// openCodeRuntimeGitignore is the exact content OpenCode writes to
// <config dir>/.gitignore when the file is absent
// (packages/opencode/src/config/config.ts, ensureGitignore, verified at
// v1.18.20 and at current HEAD: a `join("\n")`, no trailing newline). OpenCode
// only ever checks that the file exists; the reference launcher's
// ensure_opencode_runtime_support seeds the same lines with a trailing
// newline.
const openCodeRuntimeGitignore = "node_modules\npackage.json\npackage-lock.json\nbun.lock\n.gitignore"

// ensureOpenCodeRuntimeGitignore pre-seeds the .gitignore in the opencode
// config dir (openCodeConfigDir, which honours XDG_CONFIG_HOME) before
// OpenCode is launched under cplt (#565).
//
// cplt mounts the config dir read-only with only auth.json writable. OpenCode
// does a write-if-absent of this file while loading config, before the TUI is
// up. Its own tolerance for a denied write does not help under cplt: the
// sandbox answers EPERM, which Effect's platform layer tags Unknown, which
// slips past ensureGitignore's catchIf(PermissionDenied) into orDie. On a
// machine where the file does not yet exist, every launch therefore dies with
// "Unexpected server error". Seeding the file first makes the write-if-absent
// a no-op.
//
// Idempotent: an existing file is never touched (whatever its content), and a
// missing config directory is created. O_EXCL so a race can only lose to
// another creator, never truncate one.
//
// "Existing" means what OpenCode means by it, which is why this stats through
// symlinks and insists on a regular file rather than asking Lstat whether
// something is at the path. OpenCode resolves the path; a dangling symlink and
// a directory are both *absent* to its existence check, and both used to make
// this function return nil. The launch then went ahead, the write-if-absent
// fired against the read-only mount, and the session died with "Unexpected
// server error" — the #565 failure, with the pre-seed reporting success. Saying
// so is the point: a client that cannot start must be reported as unable to
// start, not passed through as ready (#662).
func ensureOpenCodeRuntimeGitignore() error {
	dir := openCodeConfigDir()
	path := filepath.Join(dir, ".gitignore")
	switch info, err := os.Stat(path); {
	case err == nil && info.Mode().IsRegular():
		return nil
	case err == nil:
		return fmt.Errorf("%s is a %s, not a file — OpenCode does not count it as present and cannot create it under the sandbox; move it aside", path, fileKind(info.Mode()))
	case !errors.Is(err, fs.ErrNotExist):
		// Any other stat failure means the directory cannot be inspected
		// reliably, and creating into it anyway could mask the real problem.
		return fmt.Errorf("inspecting %s: %w", path, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating opencode config directory %s: %w", dir, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			// Either another creator won a race — fine, the file is there — or
			// the path is a symlink O_EXCL refuses to follow while Stat above
			// already found nothing at the far end. The re-stat tells them
			// apart, and only the first is a success.
			if info, serr := os.Stat(path); serr == nil && info.Mode().IsRegular() {
				return nil
			}
			return fmt.Errorf("%s exists but resolves to nothing — OpenCode does not count it as present and cannot create it under the sandbox; move it aside", path)
		}
		return fmt.Errorf("creating %s: %w", path, err)
	}
	if _, err := f.WriteString(openCodeRuntimeGitignore); err != nil {
		return fmt.Errorf("writing %s: %w", path, errors.Join(err, f.Close(), os.Remove(path)))
	}
	// Close is where buffered data can still fail to land, and a file that
	// exists with the wrong content is worse than an absent one: it would
	// silence the crash without doing the file's job. Remove it and report,
	// with a failed removal joined in so a caller can see the state is dirty.
	if err := f.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", path, errors.Join(err, os.Remove(path)))
	}
	return nil
}

// fileKind names what is at a path, for an error that has to tell a user what to
// move aside. The mode comes from a symlink-following Stat, so a link shows up
// as whatever it points at.
func fileKind(m fs.FileMode) string {
	if m.IsDir() {
		return "directory"
	}
	return "special file"
}

// repoScopeDir returns the installed repo scope of the working directory
// (<git root>/.github), or "" when the session is not inside a git repo. What a
// team adds there by hand is part of the context the session should get.
func repoScopeDir() string {
	root := source.FindGitRoot(".")
	if root == "" {
		return ""
	}
	return filepath.Join(root, ".github")
}

// EnsureOpenCodeNavContext resolves the Nav artifact source and materializes
// AGENTS.md, skills, agents, and commands into opencode's user config directory.
// Uses SyncOpenCodeArtifacts for conflict detection and state tracking.
// Returns a short summary string (e.g. "AGENTS.md + 3 skill(s)") suitable for
// the launch message, or an empty string if nothing was produced.
// Non-fatal: callers should warn and continue on error.
//
// sourceRepo is the caller's effective source, and it wins; only then does
// whatever the last sync recorded apply. Resolving with neither picks the
// built-in default, which is how a user whose config named their own pakke got
// stock nav-pilot materialized on a machine with no opencode state (#813).
// Same order as [EnsurePiNavContext].
func EnsureOpenCodeNavContext(ref, sourceRepo string) (string, error) {
	summary, _, err := ensureOpenCodeNavContext(ref, sourceRepo, false)
	return summary, err
}

// ensureOpenCodeNavContext is [EnsureOpenCodeNavContext]. For a launch it
// reads the cached source and also returns the background fetch that keeps
// it current (see [resolveForLaunch]); otherwise (config setup) it resolves
// the source as before.
func ensureOpenCodeNavContext(ref, sourceRepo string, launch bool) (string, func(context.Context), error) {
	outputDir := openCodeNavContextDir()
	prevState, _ := artifacts.ReadOpenCodeState(outputDir)

	sRepo := sourceRepo
	if sRepo == "" && prevState != nil && prevState.SourceRepo != "" {
		sRepo = prevState.SourceRepo
	}

	src, refresh, err := resolveForLaunch(ref, sRepo, launch)
	if err != nil {
		return "", refresh, fmt.Errorf("resolving source: %w", err)
	}
	defer src.Cleanup()

	if prevState != nil {
		assessment := assessStaleness(prevState.Version)
		recordFreshness("opencode", artifacts.OpenCodeScopeName, assessment)
	}

	skills, commands, agents, instrCount, conflicts, err := artifacts.SyncOpenCodeArtifacts("opencode", src.Dir, repoScopeDir(), outputDir, src.Version, src.SHA, src.Repo)
	if err != nil {
		return "", refresh, err
	}

	sayConflicts("context-modified-opencode", "Nav context file modified locally, not overwriting: %s", conflicts)

	summary := artifacts.ExportSummary(skills, commands, agents, instrCount)
	if summary == "nothing to export" {
		return "", refresh, nil
	}
	return summary, refresh, nil
}

// resolveForLaunch resolves the source a launch materializes: a remote one
// from the cached checkout ([source.ResolveForLaunch]). Anything named by ref,
// and anything that is not a launch, resolves as before. refresh is never nil.
func resolveForLaunch(ref, sourceRepo string, launch bool) (*source.Source, func(context.Context), error) {
	if ref != "" || !launch {
		src, err := source.ResolveSource(ref, sourceRepo, cliVersion)
		return src, func(context.Context) {}, err
	}
	return source.ResolveForLaunch(sourceRepo, cliVersion)
}

// refreshInBackground runs refresh while the session does, and returns the
// function that stops it: the session is over, and a fetch not done by then
// is tried again by the next launch.
func refreshInBackground(refresh func(context.Context)) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		refresh(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// OpenCodeArgs builds the CLI arguments for launching the opencode TUI.
// Maps resolved config fields to opencode flags; omits unset/default fields.
func OpenCodeArgs(resolved domain.ResolvedConfig) []string {
	var args []string
	// The model nav-pilot sets for the session, when it sets one. The flag
	// outranks opencode's own config and its recent-model list, and on
	// `opencode run` it outranks an agent's frontmatter too, because there it
	// is the request model. In the TUI, which is what nav-pilot launches, an
	// agent that declares its own `model:` uses that instead (verified
	// against opencode 1.18.25). A model the user set still wins for the
	// primary agent: LaunchOpenCode sets it on that agent too
	// (withUserAgentModel, #1920). ToOpenCodeModel returns "" when nothing is pinned anywhere,
	// and the flag is omitted so opencode resolves its own default.
	if model := ToOpenCodeModel(resolved.Model); model != "" {
		args = append(args, "--model", model)
	}
	if resolved.Mode == "plan" {
		// opencode's built-in read-only planning agent. Nav context still loads
		// via AGENTS.md regardless of the active agent.
		args = append(args, "--agent", "plan")
	} else {
		// Launch the materialized Nav primary agent so the session starts with
		// Nav's persona and context (parity with the copilot client persona).
		persona := resolved.Persona
		if persona == "" {
			persona = PrimaryAgent("opencode")
		}
		args = append(args, "--agent", persona)
	}
	// Sandbox autonomy means cplt is the boundary, so opencode's own prompts
	// go (as for copilot); --auto is opencode 1.18's public allow-all flag.
	if resolved.Autonomy == "sandbox" || resolved.AllowAllTools {
		args = append(args, "--auto")
	}
	if lvl := openCodeLogLevel(resolved.LogLevel); lvl != "" {
		args = append(args, "--log-level", lvl)
	}
	return args
}

// openCodeAgentArgs is what a legacy opencode launch passes the client:
// [OpenCodeArgs], with the user's pass-through arguments forwarded through the
// same rules the staged path uses (openCodeClientArgs), so `run` keeps its
// place as the first argument opencode sees.
//
// Until this existed the pass-through arguments were parsed, resolved, and then
// dropped on the floor: `nav-pilot -- run "…"` started the TUI with the request
// discarded, which is a whole non-interactive dispatch thrown away in silence.
func openCodeAgentArgs(resolved domain.ResolvedConfig) []string {
	client, forwarded := openCodeSplitArgs(resolved)
	return openCodeClientArgs(OpenCodeArgs(resolved), client, forwarded, resolved.ReasoningEffort)
}

// OpenCodeUnsupportedConfigWarnings returns informational warning strings for
// config fields that are explicitly set to a non-default value but have no
// opencode equivalent.
func OpenCodeUnsupportedConfigWarnings(r domain.ResolvedConfig) []string {
	var w []string
	if r.Mode == "autopilot" {
		w = append(w, `mode "autopilot" has no opencode equivalent — running with opencode defaults`)
	}
	if r.ContextTier != "" {
		w = append(w, fmt.Sprintf("context_tier %q has no opencode equivalent — ignored", r.ContextTier))
	}
	if !r.AskUser {
		w = append(w, "ask_user = false has no opencode equivalent — ignored")
	}
	_, forwarded := openCodeSplitArgs(r)
	if r.ReasoningEffort != "" && !openCodeRunArgs(forwarded) && (len(forwarded) == 0 || !openCodeSubcommands[forwarded[0]]) {
		w = append(w, fmt.Sprintf("reasoning_effort = %q is not applied in the OpenCode TUI; select a variant there instead (anomalyco/opencode#7354).", r.ReasoningEffort))
	}
	return w
}

// openCodeLogLevel translates a nav-pilot log level to opencode's accepted set
// (DEBUG, INFO, WARN, ERROR).
func openCodeLogLevel(level string) string {
	switch level {
	case "debug", "all":
		return "DEBUG"
	case "info":
		return "INFO"
	case "warning":
		return "WARN"
	case "error":
		return "ERROR"
	default:
		return ""
	}
}

// EnsureOpenCodeConfig reads ~/.config/opencode/opencode.json (or creates it)
// and sets the two keys nav-pilot owns there, without clobbering the rest:
//
//   - share is set to "disabled" when the file doesn't say. OpenCode's own
//     default, "manual", lets /share upload a session to opencode.ai, so a
//     file that predates nav-pilot needs this as much as a new one. A file
//     that says "manual" or "auto" keeps its choice, and "auto", which uploads
//     every session, gets a warning.
//   - experimental.openTelemetry is set to true, but only for developers who
//     haven't opted out of telemetry, the same gate as the OTel env
//     (DO_NOT_TRACK, NAV_PILOT_TELEMETRY_ENABLED=false). An opted-out launch
//     leaves an existing value alone: it may be the developer's own, and
//     without the endpoint nav-pilot would have injected, opencode has
//     nowhere to export to.
//
// It returns what a commented file kept it from writing (#1071), for the
// launch to hand the session in OPENCODE_CONFIG_CONTENT.
func EnsureOpenCodeConfig() (map[string]any, error) {
	adds := map[string]any{}
	path := openCodeConfigPath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return adds, fmt.Errorf("creating opencode config dir: %w", err)
	}

	var cfg map[string]any
	changed, commented := false, false

	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return adds, fmt.Errorf("reading opencode config: %w", err)
		}
		cfg = map[string]any{
			"$schema":    "https://opencode.ai/config.json",
			"autoupdate": "notify",
			"logLevel":   "INFO",
		}
		changed = true
	} else {
		if cfg, commented, err = parseOpenCodeConfig(path, data); err != nil {
			return adds, err
		}
		// A file holding the literal `null` parses without error and leaves cfg
		// nil, and assigning into a nil map panics. Erroring for the same reason
		// unparseable content does: the file is the developer's, and replacing it
		// with a fresh object loses whatever they meant by it.
		if cfg == nil {
			return adds, fmt.Errorf("opencode config is not a JSON object (%s): remove or fix the file", path)
		}
	}

	switch share, ok := cfg["share"]; {
	case !ok:
		cfg["share"] = "disabled"
		changed = true
	case share == "auto":
		fmt.Fprintf(os.Stderr, "%s %s has \"share\": \"auto\": opencode uploads every session to opencode.ai when you run it yourself. Sessions nav-pilot launches keep sharing off. Set it to \"disabled\" to keep every session on this machine.\n", domain.Yellow("⚠"), path)
	}

	if telemetry.TelemetryEnabled() && telemetry.CopilotOTelEndpointConfigured(os.Environ()) {
		experimental, _ := cfg["experimental"].(map[string]any)
		if experimental == nil {
			experimental = make(map[string]any)
		}
		if experimental["openTelemetry"] != true {
			experimental["openTelemetry"] = true
			cfg["experimental"] = experimental
			changed = true
		}
	}

	if !changed {
		return adds, nil
	}
	return adds, writeOpenCodeConfig(adds, path, data, cfg, commented)
}

// LocalProviderID is the opencode provider id the local server is registered
// under. Shared with the generator in navikt/mlx-workspace, whose opencode-init
// task writes the same block for its benchmark workspaces.
const LocalProviderID = "mlx"

// ensureOpenCodeLocalProvider registers the local server as an opencode
// provider, so `--model mlx/<id>` reaches this machine instead of GitHub.
//
// It is a config write rather than an environment variable because opencode
// picks its backend from the provider block and has no base-URL variable to
// override. It merges, like EnsureOpenCodeConfig above and for the same
// reason: the file is the developer's, not nav-pilot's.
//
// The three limits are the manifest's, not this package's. They were measured:
// a context declared lower than the model's real one keeps each auto-compaction
// small, and the chunk timeout is the gap opencode tolerates between streamed
// tokens — at 96k tokens we measured a single token taking three and a half
// minutes, and the default timeout drops the connection mid-generation and
// returns an empty response the client does not report as a failure.
func ensureOpenCodeLocalProvider(adds map[string]any, m local.Model, guardURL string) error {
	return mutateOpenCodeConfig(adds, func(cfg map[string]any) bool {
		providers, _ := cfg["provider"].(map[string]any)
		if providers == nil {
			providers = make(map[string]any)
		}
		providers[LocalProviderID] = map[string]any{
			"npm":  "@ai-sdk/openai-compatible",
			"name": "Local (nav-pilot)",
			"options": map[string]any{
				// The loop guard, not the server: every completion has to pass
				// through the thing that can stop a runaway loop.
				"baseURL":      guardURL + "/v1",
				"apiKey":       "nav-pilot",
				"chunkTimeout": chunkTimeoutMS(m),
				"timeout":      false,
			},
			"models": map[string]any{
				m.Model: map[string]any{
					"limit": map[string]any{
						"context": localParamInt(m, "MLX_OPENCODE_CONTEXT", 32768),
						"output":  localParamInt(m, "MLX_OPENCODE_OUTPUT", 8192),
					},
				},
			},
		}
		cfg["provider"] = providers
		// The worker only where it is offered: at local_dispatch = off a
		// binding with no agent file is a description-less agent opencode
		// lists anyway.
		if local.WorkerOffered() {
			bindLocalWorker(cfg, m)
		} else {
			unbindLocalWorker(cfg)
		}
		return true
	})
}

// bindLocalWorker pins the worker subagent to the local model, and is the
// difference between the alpha saving AI credits and spending more of
// them. An opencode agent with no model of its own runs on the session's
// model: with a cloud main agent, every task dispatched to `local-worker`
// would have gone to the cloud, at cloud prices, while the dispatch policy
// beside it told the main agent those tasks were free.
//
// The materialized agent file cannot carry it — transformAgent reduces every
// agent's frontmatter to description and mode — and it should not: the model
// id is the developer's resolved manifest entry, not a property of the agent
// text, and the same file is synced to machines with no local model at all.
//
// `agent.<name>.model` is opencode's own per-agent selection (config.json
// $defs.AgentConfig.model, "provider/model"), verified on opencode 1.18.23:
// `opencode debug agent local-worker` resolves this block to
// {"providerID": "mlx", "modelID": "<id>"}.
//
// Merging rather than replacing, for the same reason every other writer here
// merges: a developer who set their own tools or permission on this agent
// keeps them, and only the model is nav-pilot's.
func bindLocalWorker(cfg map[string]any, m local.Model) bool {
	agents, _ := cfg["agent"].(map[string]any)
	if agents == nil {
		agents = make(map[string]any)
	}
	worker, _ := agents[local.WorkerAgent].(map[string]any)
	if worker == nil {
		worker = make(map[string]any)
	}
	want := LocalProviderID + "/" + m.Model
	if worker["model"] == want {
		return false
	}
	worker["model"] = want
	agents[local.WorkerAgent] = worker
	cfg["agent"] = agents
	return true
}

// unbindLocalWorker takes the binding back out, leaving anything else the
// developer put on that agent — and the "agent" key itself when nav-pilot is
// what emptied it.
func unbindLocalWorker(cfg map[string]any) bool {
	agents, _ := cfg["agent"].(map[string]any)
	worker, found := agents[local.WorkerAgent].(map[string]any)
	if !found {
		return false
	}
	if _, hadModel := worker["model"]; !hadModel {
		return false
	}
	delete(worker, "model")
	if len(worker) == 0 {
		delete(agents, local.WorkerAgent)
	}
	if len(agents) == 0 {
		delete(cfg, "agent")
	} else {
		cfg["agent"] = agents
	}
	return true
}

// RemoveOpenCodeLocalProvider takes the local provider block back out of
// opencode's config, which is what `alpha local off` owes the developer.
//
// Turning dispatch off in nav-pilot's own config only stops nav-pilot from
// choosing the model. The block [ensureOpenCodeLocalProvider] wrote stays in a
// file opencode reads on its own, so a developer running opencode directly
// could still pick the model and reach the guard's port — which after `off` is
// whatever happens to be listening there. `start` writes the block back.
//
// A config with no local block, and a config that is not there at all, are both
// nothing to do rather than errors: off must work on a machine where opencode
// was never configured.
func RemoveOpenCodeLocalProvider() error {
	return mutateOpenCodeConfig(nil, func(cfg map[string]any) bool {
		// The worker's binding goes with it: a subagent pinned to a provider
		// that is no longer registered is a session that fails on dispatch
		// rather than one that falls back.
		unbound := unbindLocalWorker(cfg)
		providers, _ := cfg["provider"].(map[string]any)
		if _, found := providers[LocalProviderID]; !found {
			return unbound
		}
		delete(providers, LocalProviderID)
		// An empty "provider": {} left behind is nav-pilot's litter in someone
		// else's file, so it goes too — but only when nav-pilot emptied it.
		if len(providers) == 0 {
			delete(cfg, "provider")
		} else {
			cfg["provider"] = providers
		}
		return true
	})
}

// mutateOpenCodeConfig reads opencode's config, hands the parsed object to
// mutate, and writes it back only when mutate reports it changed something.
//
// Every writer here needs the same merge, and for the same reason
// [ensureOpenCodeLocalProvider] states: the file is the developer's and
// nav-pilot owns a few keys in it, not the file. A config that is not there is
// one to create rather than an error, because `start` has to work on a machine
// where opencode was never configured; a config that is there and unparseable
// is an error, because guessing at it would overwrite whatever the developer
// actually wrote.
func mutateOpenCodeConfig(adds map[string]any, mutate func(cfg map[string]any) bool) error {
	path := openCodeConfigPath()
	cfg := map[string]any{"$schema": "https://opencode.ai/config.json"}
	commented := false
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if cfg, commented, err = parseOpenCodeConfig(path, data); err != nil {
			return err
		}
		if cfg == nil { // the literal `null`; see EnsureOpenCodeConfig
			return fmt.Errorf("opencode config is not a JSON object (%s): remove or fix the file", path)
		}
	case !os.IsNotExist(err):
		return fmt.Errorf("reading opencode config: %w", err)
	}
	if !mutate(cfg) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("creating opencode config dir: %w", err)
	}
	return writeOpenCodeConfig(adds, path, data, cfg, commented)
}

// parseOpenCodeConfig parses opencode's config the way OpenCode does, with
// comments and trailing commas allowed. commented is whether it had them.
func parseOpenCodeConfig(path string, data []byte) (cfg map[string]any, commented bool, err error) {
	if json.Unmarshal(data, &cfg) == nil {
		return cfg, false, nil
	}
	cfg = nil
	if err := json.Unmarshal(stripJSONC(data), &cfg); err != nil {
		return nil, false, fmt.Errorf("opencode config is not valid JSON or JSONC (%s): %w", path, err)
	}
	return cfg, true, nil
}

// writeOpenCodeConfig writes cfg over the file that held data, unless the file
// has comments: re-marshalling would drop them. Then what cfg adds goes to
// adds, the launch's OPENCODE_CONFIG_CONTENT (#1071; nil outside a launch),
// and what it removes is an error that names it, since a launch can add to the
// config but not take away.
func writeOpenCodeConfig(adds map[string]any, path string, data []byte, cfg map[string]any, commented bool) error {
	if !commented {
		out, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return fmt.Errorf("marshalling opencode config: %w", err)
		}
		return writeConfigAtomically(path, append(out, '\n'))
	}
	var before map[string]any
	_ = json.Unmarshal(stripJSONC(data), &before)
	add, removed := configDelta(before, cfg, "")
	if adds == nil {
		adds = map[string]any{}
	}
	// Additions first: a write that also removes still hands the session
	// what it adds, such as a new guard port.
	if add, ok := add.(map[string]any); ok && len(add) > 0 {
		if len(adds) == 0 && (SeenChanged("config-has-comments", path) || Verbose || !artifacts.LaunchNotices) {
			fmt.Fprintf(os.Stderr, "%s %s has comments or trailing commas, so nav-pilot leaves it alone; the settings it would have written apply only to sessions nav-pilot starts.\n", domain.Dim("ℹ"), path)
		}
		for k, v := range add {
			adds[k] = mergeJSON(adds[k], v)
		}
	}
	if len(removed) > 0 {
		return fmt.Errorf("%s has comments or trailing commas, so nav-pilot does not rewrite it; remove %s by hand", path, strings.Join(removed, ", "))
	}
	return nil
}

// configDelta is what after adds to before: new keys and changed values.
// OpenCode merges OPENCODE_CONFIG_CONTENT over the file key by key and
// replaces lists, except "instructions", which it unions: for that one the
// delta is the new entries, and an entry after no longer has is removed.
// removed names what after no longer has.
func configDelta(before, after any, at string) (add any, removed []string) {
	name := func(k string) string {
		if at == "" {
			return k
		}
		return at + "." + k
	}
	switch a := after.(type) {
	case map[string]any:
		b, ok := before.(map[string]any)
		if !ok {
			return a, nil
		}
		out := map[string]any{}
		for k, v := range a {
			if d, r := configDelta(b[k], v, name(k)); d != nil {
				out[k] = d
				removed = append(removed, r...)
			} else {
				removed = append(removed, r...)
			}
		}
		for k := range b {
			if _, ok := a[k]; !ok {
				removed = append(removed, name(k))
			}
		}
		if len(out) == 0 {
			return nil, removed
		}
		return out, removed
	case []any:
		b, _ := before.([]any)
		if at != "instructions" {
			if reflect.DeepEqual(before, after) {
				return nil, nil
			}
			return a, nil
		}
		var out []any
		for _, v := range a {
			if !slices.ContainsFunc(b, func(x any) bool { return reflect.DeepEqual(x, v) }) {
				out = append(out, v)
			}
		}
		for _, v := range b {
			if !slices.ContainsFunc(a, func(x any) bool { return reflect.DeepEqual(x, v) }) {
				removed = append(removed, at+" entry "+fmt.Sprint(v))
			}
		}
		if len(out) == 0 {
			return nil, removed
		}
		return out, removed
	default:
		if reflect.DeepEqual(before, after) {
			return nil, nil
		}
		return after, nil
	}
}

// writeConfigAtomically replaces the developer's config in one step: a
// temporary file in the same directory, then a rename.
//
// A plain write truncates first, so a crash, a full disk or a killed terminal
// between truncate and write leaves a half-written opencode.json — a file
// nav-pilot owns a few keys in and the developer owns the rest of, which
// opencode then refuses to parse and nav-pilot's own merge refuses to touch.
// Same directory because a rename is only atomic within a filesystem.
//
// A symlinked opencode.json (a dotfiles repo) is resolved first, so the rename
// replaces the file it points at rather than the link.
func writeConfigAtomically(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("creating temporary opencode config: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("setting opencode config permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing opencode config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing opencode config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("replacing opencode config: %w", err)
	}
	return nil
}

// chunkTimeoutMS is the gap opencode tolerates between streamed tokens, in
// milliseconds. One function because two places state it: the provider block
// configures it and [LocalDispatchPolicy] tells the main agent how long to
// wait, and a dispatcher that gives up first can duplicate an edit that is
// still in flight.
func chunkTimeoutMS(m local.Model) int {
	return localParamInt(m, "MLX_OPENCODE_CHUNK_TIMEOUT", 600000)
}

// localParamInt reads one MLX_ param as an integer, falling back to a
// conservative default. A malformed value is not fatal: the manifest's job is
// to tune this, and a bad number should cost tuning, not the session.
func localParamInt(m local.Model, key string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(m.Params[key])); err == nil && n > 0 {
		return n
	}
	return fallback
}

// localPolicyFileName is the dispatch policy's name in opencode's config
// directory. It is nav-pilot's file and nobody else's: nothing merges into it,
// `alpha local off` deletes it, and it sits at the root of that directory
// rather than under agents/ or instructions/ so the Nav context sync never
// counts it as one of its own and never deletes it out from under a session.
const localPolicyFileName = "nav-pilot-local-dispatch.md"

func localPolicyPath() string {
	return filepath.Join(filepath.Dir(openCodeConfigPath()), localPolicyFileName)
}

// dispatchGatePlugin is the opencode plugin behind the dispatch gate at
// local_dispatch = balanced and aggressive (local/gate.go,
// docs/local-dispatch.md). opencode loads every
// .js in its plugins directory, so the file is the whole registration.
//
// It is written with the policy at every level and does nothing unless the
// launch sets NAV_PILOT_DISPATCH_GATE: one file, written idempotently, and
// removed only by `alpha local off` ([RemoveDispatchGatePlugin]).
//
//go:embed dispatch-gate.js
var dispatchGatePlugin []byte

// DispatchGateEnv carries the gate's address to the plugin.
const DispatchGateEnv = "NAV_PILOT_DISPATCH_GATE"

func dispatchGatePluginPath() string {
	return filepath.Join(filepath.Dir(openCodeConfigPath()), "plugins", "nav-pilot-dispatch-gate.js")
}

// LocalDispatchPolicy is what the main agent is told about the local worker:
// that it exists, what it is good at, and how it fails.
//
// Generated rather than shipped as a file, because everything load-bearing in
// it moves. The model id and the role and expect prose come from the resolved
// manifest entry, which is a file in another repo; the thresholds are the
// developer's local_loop_guard and the same-result one derived from it. A
// hand-written copy is wrong the first time any of them changes, and wrong in
// the direction that costs: what is safe to dispatch is a property of the
// model behind the endpoint, and we have measured two that fail in opposite directions — one declines to edit, the other loops.
// Naming the model is also what makes a transcript readable later, when someone
// reports an edit that went wrong.
//
// What to send and what to keep comes from the entry's capabilities block when
// it has one, so a benchmark verdict changes the policy with a manifest PR
// rather than a release. An entry without the block gets the text releases
// before it shipped, byte for byte.
//
// A pure function of its inputs, which is the point: opencode reads the file
// into the system prompt, and the 99.3–99.5% prompt-cache reuse a local session
// depends on holds only while that prefix is byte-identical from turn to turn.
//
// level is local_dispatch. balanced is the text every release before the
// setting shipped, byte for byte; the others differ only where the manifest
// has trusted something to send (docs/local-dispatch.md).
func LocalDispatchPolicy(m local.Model, level string, sameResult, loopGuard int) string {
	var b strings.Builder
	b.WriteString("# Local worker on this machine\n\n")
	fmt.Fprintf(&b, "The `local-worker` agent runs on %s here on the machine. It draws no AI credits: everything it generates is free, however many tokens it takes. That is the whole reason to send anything to it.\n\n", m.Model)
	if m.Role != "" {
		fmt.Fprintf(&b, "What the model was chosen for: %s\n", m.Role)
	}
	if m.Expect != "" {
		fmt.Fprintf(&b, "What it actually delivers: %s\n", m.Expect)
	}
	if m.Role != "" || m.Expect != "" {
		b.WriteString("\n")
	}
	if m.Capabilities == nil {
		// A manifest from before the capabilities block: the text every
		// release before it shipped, unchanged to the byte.
		b.WriteString("Send it: lookups in the code, comments, log lines, a single test file, and mechanical changes that follow one pattern. A rename hits call sites in several files and still belongs there.\n")
		b.WriteString(describeFully)
		b.WriteString("Do not send it: changes needing a judgement per file, tasks needing many rounds, changes where a wrong edit is expensive.\n\n")
	} else {
		writeDispatchClasses(&b, m.Capabilities, level)
	}
	fmt.Fprintf(&b, "It usually answers in seconds, but a single token has been measured at three and a half minutes under load. The client gives up on its own after %d minutes without an answer, so wait for it. Interrupting earlier can duplicate a change that is still in flight. Send one task at a time: the model runs on one GPU, so concurrent calls get nothing done faster.\n\n", max(1, chunkTimeoutMS(m)/60000))
	b.WriteString("It fails in two ways. Both are cheap to spot, and both mean you take the task yourself rather than sending it again:\n")
	b.WriteString("- It often says no and changes nothing. Check the file actually changed. If it did not, you lost a few seconds and no credits.\n")
	fmt.Fprintf(&b, "- It can repeat the same tool call. nav-pilot ends the turn after %d identical calls in a row that got the same result back, or after %d identical calls whatever they return.\n", sameResult, loopGuard)
	return b.String()
}

const describeFully = "Describe the change fully when you send it: which file, which line, what it becomes. The model carries out a decision well and makes one badly, so if you doubt it can do the task, do it yourself. The measurements say you judge this correctly.\n"

// sendTrusted replaces describeFully when the manifest has measured what the
// worker is trusted with. It carries no "do it yourself if you doubt it": that
// clause, with a threshold of "a change you can make in two", made Sonnet 5
// keep everything (0 of 7 probe samples dispatched). It sets no size either;
// the class lines after it do, where a size means something.
//
// The check after it answers is spelled out because a lighter one failed in
// probe 6 (mlx-workspace §8.8): a grep passed a broken definition, and a new
// test that was green caught nothing. Where the gate runs, it repeats this in
// the worker's result (local.GateVerifyText).
const sendTrusted = "Send these to `local-worker` instead of doing them yourself: they are what it was measured to do reliably. Give it the files, exactly what to change or answer, and how to check it, such as a command that verifies the change. " +
	"When it answers, build the project and run the tests that cover the change before you accept it; a grep is not a check. If it wrote a test, also show that the test can fail: break the code it tests on purpose, run the test, and undo the break by reversing your edit. Keep backups and drafts inside the project, never in /tmp.\n"

// splitMulti is added when mechanical multi-file edits are trusted, and is
// where the credits are (mlx-workspace pending-tasks §8.8). Once told to send
// even one-step jobs, Sonnet 5 sent one 9-file rename of six: the same cost as
// the one sed it would have run, and two to three times the time (one sample).
// Threading a field through every construction site took it 26 and 38 steps
// by hand. August's routing measurement saved credits only where the cloud
// would have taken about 5 steps or more. So small jobs and anything one
// search-and-replace finishes stay with the main agent, and large ones go out.
//
// The per-file split is a way to keep each task inside what the worker does
// unaided, not a measured win. From the quality frontier (reports/2026-09-25-
// quality-frontier, 2026-09-26-64gb-tier): finding the call sites itself, the
// shipped worker is trusted at 1–2 call sites, not yet trusted at 3–8, and below
// the bar from 9–16 on. The class's delegate verdict rests on 35 of 35 hybrid
// runs directed by a cloud agent (August, Sonnet 4.6). A scripted split into one
// session per call-site file passed 11 to 13 of 16 at 5–317 call sites across
// four workers, which did not beat undirected runs. The worker's own agent
// file tells it to refuse a task needing more than a few files, and a build
// fails until the last call site is done, so each file gets a grep and the
// build runs once at the end.
const splitMulti = "Send a mechanical change when a single search-and-replace cannot make it and it touches 5 or more files or 10 or more call sites, for example a parameter whose value at each call site follows a stated rule. Do smaller ones yourself, and any change one search-and-replace makes, however many files it touches: sending those costs as many credits and takes longer. Split a large change into one task per file and send them one after another: name the file, list each place in it that changes and exactly what it becomes, and give a check for that file, such as a grep for the new text. Build and run the tests yourself once every file is done.\n"

// splitMultiConservative is splitMulti at twice the size, for a developer
// who wants the worker used only where the saving is large.
const splitMultiConservative = "Send a mechanical change when a single search-and-replace cannot make it and it touches 10 or more files or 20 or more call sites. Do smaller ones yourself, and any change one search-and-replace makes. Split a large change into one task per file and send them one after another: name the file, list each place in it that changes and exactly what it becomes, and give a check for that file, such as a grep for the new text. Build and run the tests yourself once every file is done.\n"

// conservativeJudgement puts back the clause #996 took out, on purpose: at
// conservative the orchestrator's own judgement and tier decide. It is what a
// model that dispatches too eagerly needs (Sonnet 4.6 sent 23 of 24).
const conservativeJudgement = "These are suggestions: your own judgement and the task's tier decide. If you doubt the worker can do a task, do it yourself.\n"

// enforcedText tells the orchestrator about the gate before it meets it, so
// the first refusal is expected rather than a surprise to route around
// (local.GateDenyText and GateCreateText are what the refusals say). It
// names the persona's tiers because that is what Sonnet 5 quoted each time
// it kept work the policy said to send (mlx-workspace §8.8, probes 1-5).
func enforcedText(r local.GateRules) string {
	if !r.Multi && !r.Create {
		return ""
	}
	t := "nav-pilot enforces this in every tier: the persona's Trivial and Compressed tiers decide how you move through the phases, not who writes the files."
	if r.Multi {
		t += " When a mechanical change has you edit a 5th file yourself in one turn, reach 10 call sites across files (a search-and-replace counts every place it changes), or script per-file edits in a shell loop, the edit is refused"
		if r.Checkpoint {
			t += " once: send the rest to `local-worker`, or, if the change needs a judgement per file, make the same edit again and it goes through."
		} else {
			t += " until you have sent that file to `local-worker`."
		}
	}
	if r.Create {
		t += " A new file you would write yourself, tests included, is refused until you have sent it to `local-worker`."
	}
	if !r.Checkpoint {
		t += " Once a file has been sent, your own edits to it pass, so you can fix or finish what the worker returns, or do it yourself if it fails."
	}
	t += " When `local-worker` returns, nav-pilot appends these checks to its answer and reminds you once if you answer before any build or test command has run."
	return t + "\n"
}

// sendPhrase and keepPhrase are nav-pilot's words for each task class in
// [local.TaskClasses], as something to send to the worker and as something to
// keep. The manifest only says which list a class goes in.
var (
	sendPhrase = map[string]string{
		"read-qa":               "lookups and questions about the code",
		"edit-single":           "a fully specified edit to one file, such as a comment or a log line",
		"edit-multi-mechanical": "large mechanical changes that follow one pattern across many files or call sites, such as a parameter threaded through its call sites",
		"create-file":           "a new file, tests included",
		"debug":                 "finding and fixing the cause of a failing test",
	}
	keepPhrase = map[string]string{
		"read-qa":               "questions about the code and explanations of it",
		"edit-single":           "comments, log lines and other single-file edits",
		"edit-multi-mechanical": "mechanical changes across several files",
		"create-file":           "new files, tests included",
		"debug":                 "debugging",
	}
)

// writeDispatchClasses writes the send and keep lines from the manifest's
// verdicts: only classes measured as trusted in delegate mode are named as
// work for the worker, and every other known class is named as work to keep.
func writeDispatchClasses(b *strings.Builder, c *local.Capabilities, level string) {
	send, keep := c.DelegateTrusted()
	if len(send) == 0 {
		b.WriteString("Send it nothing for now: no kind of task has yet passed the measurements for this model, so do the work yourself.\n")
	} else {
		b.WriteString("Send it: ")
		for i, class := range send {
			if i > 0 {
				b.WriteString("; ")
			}
			b.WriteString(sendPhrase[class])
		}
		b.WriteString(".\n")
		b.WriteString(sendTrusted)
		multi := slices.Contains(send, "edit-multi-mechanical")
		if level == local.DispatchConservative {
			if multi {
				b.WriteString(splitMultiConservative)
			}
			b.WriteString(conservativeJudgement)
		} else {
			if multi {
				b.WriteString(splitMulti)
			}
			b.WriteString(enforcedText(local.DispatchGateRules(level, c)))
		}
	}
	b.WriteString("Do not send it: ")
	for _, class := range keep {
		b.WriteString(keepPhrase[class])
		b.WriteString("; ")
	}
	b.WriteString("changes needing a judgement per file; a task it would need several exchanges with you to finish; changes where a wrong edit is expensive.\n\n")
}

// ensureOpenCodeLocalPolicy provisions the dispatch policy beside the worker
// agent and points opencode at it, once per launch — not per turn, which is
// what a stable prompt prefix requires.
//
// It writes its own file and registers it in the config's "instructions" array
// rather than appending to AGENTS.md. opencode loads exactly one global
// AGENTS.md, ~/.config/opencode/AGENTS.md, and that is the file
// [EnsureOpenCodeNavContext] materializes Nav's own context into and refuses to
// overwrite once the developer has edited it — so appending there would either
// clobber someone's file or be dropped as a conflict. The instructions array is
// the additive hook opencode does offer, it lives in the same config the
// provider block already merges into, and it leaves the developer's own entries
// alone.
//
// The registered path is absolute because opencode resolves a relative
// instructions entry upward from the project directory, not from the config
// directory the file lives in — a relative name would resolve for nobody.
//
// It takes the worker's model, not the session's, and is called only once
// [localWorker] has found one. Taking it back out is [RemoveOpenCodeLocalPolicy],
// which [startLocalDispatch] calls whenever there is no worker: the entry lives
// in a config file that outlives the session that wrote it, so a developer who
// turns the alpha off — or launches with no server up — would otherwise keep
// reading "draws no AI credits" about a worker that is not there. The
// ~650 developers who never turn the alpha on have nothing to unregister, so
// their launch stays byte-identical to the one they have.
//
// The binding goes in the same mutate as the entry, so the claim and the thing
// that makes it true are one write: there is no config in which the fragment is
// registered and the worker is not pinned to the local model.
func ensureOpenCodeLocalPolicy(adds map[string]any, root string, m local.Model) error {
	path := localPolicyPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("creating opencode config dir: %w", err)
	}
	dep := local.ProjectDepUpgrade()
	if local.DepUpgrade() && root != "" {
		dep = local.DepUpgradeRepo(dispatchGateRoot(root))
	}
	if err := os.WriteFile(path, []byte(LocalDispatchPolicy(m, local.DispatchLevel(), local.SameResultRepeat(), local.LoopGuardRepeat())+local.DepUpgradePolicyText(dep)), 0o600); err != nil {
		return fmt.Errorf("writing the local dispatch policy: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dispatchGatePluginPath()), 0o700); err != nil {
		return fmt.Errorf("creating opencode's plugins dir: %w", err)
	}
	if err := os.WriteFile(dispatchGatePluginPath(), dispatchGatePlugin, 0o600); err != nil {
		return fmt.Errorf("writing the dispatch gate plugin: %w", err)
	}
	return mutateOpenCodeConfig(adds, func(cfg map[string]any) bool {
		bound := bindLocalWorker(cfg, m)
		entries, _ := cfg["instructions"].([]any)
		if slices.Contains(entries, any(path)) {
			return bound
		}
		cfg["instructions"] = append(entries, path)
		return true
	})
}

// RemoveOpenCodeLocalPolicy takes the dispatch policy back out, which is what
// `alpha local off` owes the developer for the same reason
// [RemoveOpenCodeLocalProvider] does: the instructions entry lives in a file
// opencode reads on its own, so leaving it there keeps telling every session —
// including a hosted one — to dispatch to a worker that is no longer reachable.
// The next launch with local on writes both back.
func RemoveOpenCodeLocalPolicy() error {
	path := localPolicyPath()
	// Deregister before deleting. The other order left a window where the file
	// was gone and opencode's config still named it, so a crash in between, or a
	// failure to write the config, left the developer's own opencode pointing at
	// a path that does not exist. This order fails the other way: a file left
	// behind that nothing reads, which the next launch overwrites.
	if err := mutateOpenCodeConfig(nil, func(cfg map[string]any) bool {
		entries, _ := cfg["instructions"].([]any)
		kept := slices.DeleteFunc(slices.Clone(entries), func(e any) bool { return e == any(path) })
		if len(kept) == len(entries) {
			return false
		}
		// An empty "instructions": [] left behind is nav-pilot's litter in
		// someone else's file, so it goes too — but only when nav-pilot
		// emptied it.
		if len(kept) == 0 {
			delete(cfg, "instructions")
		} else {
			cfg["instructions"] = kept
		}
		return true
	}); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("removing the local dispatch policy: %w", err)
	}
	return nil
}

// RemoveDispatchGatePlugin takes the gate plugin out, for `alpha local off`
// only. A launch never removes it: the file does nothing without the
// variable a gated launch sets, and a launch that removed it could do so
// between another session's write and opencode's plugin scan.
func RemoveDispatchGatePlugin() error {
	if err := os.Remove(dispatchGatePluginPath()); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("removing the dispatch gate plugin: %w", err)
	}
	return nil
}

// LaunchOpenCode launches opencode with the resolved config: inside the cplt
// sandbox. Without cplt the launch fails with install guidance; nav-pilot
// never runs a client outside the sandbox. Before launching, it
// materializes Nav context into opencode's user config directory.
func LaunchOpenCode(resolved domain.ResolvedConfig) error {
	if _, err := exec.LookPath("opencode"); err != nil {
		return fmt.Errorf("opencode not found in PATH — install it first: https://opencode.ai")
	}
	if err := CheckOpenCodeMajor(); err != nil {
		telemetryRecorder.RecordLaunchError("opencode", "client_unsupported", "na")
		return err
	}
	if err := checkOpenCode2Launch(openCodeUserArgs(resolved)); err != nil {
		reason := "client_unsupported"
		if errors.Is(err, errCpltTooOld) {
			reason = "cplt_too_old"
		}
		telemetryRecorder.RecordLaunchError("opencode", reason, "na")
		return err
	}
	// A fresh machine has no .gitignore in the opencode config dir, and under
	// cplt the launch dies before the TUI if OpenCode has to create it itself
	// (#565).
	if err := ensureOpenCodeRuntimeGitignore(); err != nil {
		return fmt.Errorf("preparing opencode's config directory: %w", err)
	}

	env := os.Environ()
	launchConfig, err := EnsureOpenCodeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s Warning: could not update opencode.json: %v\n", domain.Yellow("⚠"), err)
	}

	// Materialize from the source this launch resolved, not from whatever the
	// last sync happened to record (#813).
	navSummary, refresh, ctxErr := ensureOpenCodeNavContext("", resolved.Source, true)
	defer refreshInBackground(refresh)()
	if ctxErr != nil {
		fmt.Fprintf(os.Stderr, "%s Warning: could not materialize Nav context for opencode: %v\n", domain.Yellow("⚠"), ctxErr)
	}
	resolved = beforeClientStart(resolved)

	warnUnsupported("opencode", OpenCodeUnsupportedConfigWarnings(resolved))

	launchEnv, _ := telemetry.ApplyOpenCodeOTelEnv(env, cliVersion)
	warnUntestedOpenCode()
	warnOpenCode1()

	// Local dispatch, whether or not this session's own model is local: a cloud
	// main agent handing focused tasks to a local worker is the case the
	// feature exists for.
	guard, err := startOpenCodeLocalDispatch(resolved, launchConfig)
	if err != nil {
		return err
	}
	defer EchoCloudOnlyNotice()
	if guard != nil {
		defer guard.Close()
		// How much this session actually handed over, recorded when it ends. Zero
		// is the value we most need: it means a worker was available and the
		// orchestrator chose not to use it, and that ratio is what decides
		// whether the feature pays for itself on a given codebase.
		defer func() {
			// The model from the recorded server rather than threaded down from
			// the worker lookup: the guard proves it is that server's, and a
			// session that outlived a restart should report what it talked to.
			model, _, _ := local.ServedModel()
			telemetryRecorder.RecordLocalSession("opencode", local.TelemetryModel(model), local.Backend(), local.DispatchLevel(), guard.Completions(), guard.SawTraffic())
			for outcome, n := range guard.GateCounts() {
				telemetryRecorder.RecordLocalGate(outcome, n)
			}
		}()
		// The provider block names this session's guard port, and the port dies
		// with the session. Left behind, it points opencode at a number the
		// kernel will hand to something else: a developer running opencode
		// directly afterwards would send prompts, with whatever repository
		// context they carry, to whatever had since bound it. Removed on the way
		// out, so a stale address never outlives the guard that answered it.
		defer func() {
			if err := RemoveOpenCodeLocalProvider(); err != nil {
				fmt.Fprintf(os.Stderr, "%s Warning: could not remove the local provider from opencode's config: %v\n",
					domain.Yellow("⚠"), err)
			}
		}()
		if Verbose {
			fmt.Fprintf(os.Stderr, "%s Local dispatch: nav-pilot ends a turn after %d identical tool calls in a row with the same result, or %d whatever they return.\n",
				domain.Dim("ℹ"), local.SameResultRepeat(), local.LoopGuardRepeat())
		}
		if url := guard.GateURL(); url != "" {
			launchEnv, _ = telemetry.SetEnvValue(launchEnv, DispatchGateEnv, url)
			if openCodeMajor() < 2 && slices.Contains(resolved.ExtraArgs, "--pure") {
				fmt.Fprintf(os.Stderr, "%s local_dispatch = %s is not enforced with --pure: opencode loads no plugins then, and the gate is a plugin.\n", domain.Yellow("⚠"), local.DispatchLevel())
			}
		}
	}

	if len(launchConfig) > 0 {
		launchEnv = withOpenCodeConfigContent(launchEnv, launchConfig)
	}

	suffix := ""
	if navSummary != "" {
		suffix = fmt.Sprintf(" with Nav context (%s)", navSummary)
	}

	// Same reason as the copilot local path: opencode's provider block points at
	// the guard on 127.0.0.1, which cplt blocks unless the port is named.
	var cpltFlags []string
	if guard != nil {
		cpltFlags = withCpltAllowLocalhost(nil, guard.Port())
		// cplt passes only the environment it is told to, and the plugin
		// finds the gate by this variable.
		if guard.GateURL() != "" {
			cpltFlags = append(cpltFlags, "--pass-env", DispatchGateEnv)
		}
	}

	agentArgs := openCodeAgentArgs(resolved)
	if openCodeMajor() >= 2 {
		agentArgs, launchEnv = openCodeV2Args(agentArgs, launchEnv)
	}
	agent := "plan"
	if resolved.Mode != "plan" {
		agent = resolved.Persona
		if agent == "" {
			agent = PrimaryAgent("opencode")
		}
	}
	launchEnv, cpltFlags = openCodeSessionEnv(resolved, agent, launchEnv, cpltFlags)
	cpltFlags = withDenyVoiceEnv(cpltFlags)

	return launchOpenCodeViaCplt(cpltLaunch{
		agent:     "opencode",
		agentArgs: agentArgs,
		cpltArgs:  cpltFlags,
		// EnsureOpenCodeNavContext above wrote into this directory, so ask it
		// for skills after the materialization rather than before it.
		skillsDir:     materializedSkillsDir(openCodeNavContextDir()),
		env:           launchEnv,
		displayName:   "opencode",
		messageSuffix: suffix,
		projectDir:    resolved.ProjectDir,
		sessionFlags:  resolved.CpltFlags,
		launchConfig:  launchConfig,
	})
}

// ensureOwnServer is [local.EnsureOwnServer] behind a variable, the same seam
// local/guard.go keeps for the same call and for the same reason: the proof
// needs a recorded process that is still alive and still holding a fixed port,
// which a test cannot arrange without taking that port on the machine it runs
// on.
var ensureOwnServer = local.EnsureOwnServer

// localWorker resolves the model a dispatched task actually reaches on this
// machine: the one the recorded server is serving. Not the session's model —
// the point of the alpha is a cloud main agent handing focused tasks to a local
// worker, so the session model is hosted in the normal case and says nothing
// about what the worker runs.
//
// The zero Model with a nil error means local dispatch is off, which is the
// state of every nav-pilot that never ran the alpha. A non-nil error means it
// is on but there is nothing of nav-pilot's own to dispatch to, and says why.
//
// [local.EnsureOwnServer] is that proof, and it gates what the launch writes
// and not only the guard because all of it is a claim about a server on this
// machine. The guard forwards to a fixed 127.0.0.1:8080, so a server that died
// hours ago and left the port to whatever bound it next would have the
// session's dispatches proxied to a stranger with nothing on screen to say so.
// Server.Start refuses a port nav-pilot does not own; this is the same rule
// where the prompts actually flow. The guard re-proves it per completion behind
// a short cache, because this call only covers the instant of the launch and
// the session it starts runs for hours.
func localWorker() (local.Model, error) {
	if !local.Enabled() {
		return local.Model{}, nil
	}
	// Only when the developer asked launches to start it. Off, this path does
	// nothing and the ownership check below reports what is or is not running,
	// which is also what keeps that check the single seam the tests stub.
	if local.Autostart() {
		if err := local.EnsureServerRunning(context.Background(), func(model string) {
			fmt.Fprintf(os.Stderr, "%s Starting the local %s server. Measured starts have been under a minute.\n",
				domain.Dim("ℹ"), domain.Bold(model))
		}, func(model, outcome string, seconds int64) {
			// The common path. Until this existed the ready-time histogram was
			// drawn only from hand-typed `alpha local start`, and a failed
			// autostart appeared nowhere at all.
			telemetryRecorder.RecordLocalReadySeconds(model, outcome, seconds)
		}); err != nil {
			return local.Model{}, err
		}
	}
	if err := ensureOwnServer(); err != nil {
		return local.Model{}, err
	}
	served, _, err := local.ServedModel()
	if err != nil {
		return local.Model{}, err
	}
	m, found := local.Lookup(served)
	if !found {
		// EnsureOwnServer proved the process. The manifest is what carries the
		// limits the provider block declares and the prose the dispatch policy
		// quotes, so a model it does not name is one nav-pilot cannot describe
		// honestly to a main agent.
		return local.Model{}, fmt.Errorf(
			"the running local server serves %q, which this nav-pilot's model manifest does not name.\n\n  Start it again:\n\n    %s\n    %s",
			served, domain.Bold("nav-pilot alpha local stop"), domain.Bold("nav-pilot alpha local start"))
	}
	return m, nil
}

func startOpenCodeLocalDispatch(resolved domain.ResolvedConfig, adds map[string]any) (*local.Guard, error) {
	return startLocalDispatch(resolved.ProjectDir, adds, openCodeSessionModelForLocalDispatch(resolved.Model))
}

// dispatchGateRoot is the project directory the dispatch gate may stat under:
// root, the launch's --project-dir, or the working directory when that is
// empty, which is what cplt hands opencode either way.
func dispatchGateRoot(root string) string {
	if root == "" {
		root, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		return real
	}
	return root
}

// startLocalDispatch sets local dispatch up for one session: the opencode
// provider block, the worker agent's binding to the local model, the dispatch
// policy that tells the main agent what the worker is for, and the loop guard
// every completion passes through. launchViaCplt blocks until the client exits,
// so the returned guard lives exactly as long as the dispatch it guards and
// needs no daemon.
//
// The client reaches the guard by address, not by environment: the provider
// block written here points at the guard's fixed port, because opencode selects
// a backend through its provider config and has no base-URL variable to
// override.
//
// Gated on [local.Enabled] — dispatch turned on and the environment
// provisioned — and not on the session's model. Gating on the session model was
// the defect: a hosted main agent is the normal case for this feature, so the
// binding and the dispatch fragment were written only for a developer who had
// at some point launched a local model themselves, and removed again by their
// next hosted launch. Everyone else got a `local-worker` with no model of its
// own, which opencode runs on the session's model — every "free" dispatch
// billed to the cloud, beside a policy file saying it was free.
//
// A session with no worker refuses only when the session model is the local one,
// because then there is nothing else for the prompts to run on. A hosted session
// loses the worker and carries on: a developer who left dispatch on and has not
// started a server today still has a session worth launching, and refusing it
// would make `alpha local off` something you have to remember before every
// cloud launch.
//
// The gate is a function rather than an `if` at the call site so a test can
// hold it: with local disabled nothing here listens and nothing here writes,
// pinned by TestHostedLaunchStartsNoLoopGuard, and moving the guard out from
// behind the gate now fails a test instead of nothing.
// cloudOnlyNotice is set when a launch found dispatch on and no server, so the
// same fact can be repeated after the client exits and the terminal is legible.
var cloudOnlyNotice bool

// EchoCloudOnlyNotice repeats the cloud-only warning after the client returns.
// Called on the way out of a launch; a no-op unless the launch actually took
// that path.
func EchoCloudOnlyNotice() {
	if !cloudOnlyNotice {
		return
	}
	fmt.Fprintf(os.Stderr, "\n%s That session ran entirely in the cloud: local dispatch is on, but no server was running.\n",
		domain.Yellow("⚠"))
	if base, _ := local.Endpoint(); base != "" {
		fmt.Fprintf(os.Stderr, "  Start your server at %s, then check it: %s\n", base, domain.Bold("nav-pilot alpha local doctor"))
		return
	}
	fmt.Fprintf(os.Stderr, "  Start one:              %s\n", domain.Bold("nav-pilot alpha local start"))
	fmt.Fprintf(os.Stderr, "  Or start it on demand:  %s\n", domain.Bold("nav-pilot config set local_autostart true"))
}

// root is the launch's --project-dir; adds collects what a commented
// opencode.json kept the provider and policy writes from saving.
func startLocalDispatch(root string, adds map[string]any, sessionModel string) (*local.Guard, error) {
	// Same refusal the Copilot path makes, for the same reason: a session
	// configured for a local model with dispatch off would otherwise be sent to
	// the cloud provider under a Hugging Face model id.
	if local.DisabledLocalModel(sessionModel) {
		return nil, fmt.Errorf(
			"%s runs on this machine, but local inference is off for this install.\n\n  Turn it on:\n\n    %s",
			domain.Bold(sessionModel), domain.Bold("nav-pilot alpha local init"))
	}
	if local.DispatchLevel() == local.DispatchOff && local.Enabled() && !local.IsLocal(sessionModel) {
		// local_dispatch = off: local inference stays on for a local session
		// model, and a cloud orchestrator is not offered the worker. The
		// binding goes too, so no worker is left pointing at a port nothing
		// guards.
		if err := RemoveOpenCodeLocalPolicy(); err != nil {
			fmt.Fprintf(os.Stderr, "%s Warning: could not remove the local dispatch policy from opencode: %v\n", domain.Yellow("⚠"), err)
		}
		if err := RemoveOpenCodeLocalProvider(); err != nil {
			fmt.Fprintf(os.Stderr, "%s Warning: could not remove the local provider from opencode's config: %v\n", domain.Yellow("⚠"), err)
		}
		return nil, nil
	}
	worker, err := localWorker()
	if err != nil {
		if local.IsLocal(sessionModel) {
			return nil, err
		}
		// Say what this costs, not just what happened. Dispatch is on, so this
		// developer asked for local inference and is about to run a whole
		// session in the cloud without it. Autostart is off by default, so the
		// ordinary path — init, work, reboot, launch — lands here every time,
		// and the only signal used to be one grey line in a scrolling launch.
		if local.Enabled() {
			// Also on the way out. opencode takes the alternate screen the moment
			// it draws, so anything printed here is gone before it can be read.
			// The last line after the TUI returns is the one a developer actually
			// sees, and this session is about to cost cloud credits for work the
			// developer asked to run locally.
			cloudOnlyNotice = true
			fmt.Fprintf(os.Stderr, "\n%s Local dispatch is on, but no server is running: this session runs entirely in the cloud.\n",
				domain.Yellow("⚠"))
			fmt.Fprintf(os.Stderr, "  %v\n\n", err)
			// An endpoint is the developer's own server: the error says how to
			// start it, and nav-pilot's start and autostart do not apply.
			if base, _ := local.Endpoint(); base == "" {
				fmt.Fprintf(os.Stderr, "  Start one:              %s\n", domain.Bold("nav-pilot alpha local start"))
				fmt.Fprintf(os.Stderr, "  Or start it on demand:  %s\n\n", domain.Bold("nav-pilot config set local_autostart true"))
			}
		} else {
			fmt.Fprintf(os.Stderr, "%s No local worker this session — %v\n", domain.Yellow("⚠"), err)
		}
	}
	if worker.Model == "" {
		// Off, or on with nothing behind it. Either way the dispatch policy
		// goes: it tells every session the worker draws no AI credits,
		// and there is now no worker for that to be true about. Nothing is
		// written when there is nothing to remove, which is what keeps a launch
		// with the alpha off byte-identical to the one it has always been.
		if err := RemoveOpenCodeLocalPolicy(); err != nil {
			fmt.Fprintf(os.Stderr, "%s Warning: could not remove the local dispatch policy from opencode: %v\n", domain.Yellow("⚠"), err)
		}
		return nil, nil
	}
	// Both non-fatal, like the Nav context above: a session missing them
	// dispatches badly, a refused launch dispatches nothing at all.
	// `alpha local start` writes the provider block too — writing it here as
	// well is what makes a launch self-healing when the developer's config was
	// edited, or written by an older nav-pilot, since the block is what the
	// binding below names.
	// The guard comes up first now, because its address is what goes into the
	// provider block and the port is this session's rather than a constant.
	guard, err := local.StartGuard(local.ServerURL(), worker)
	if err != nil {
		return nil, err
	}
	if err := ensureOpenCodeLocalProvider(adds, worker, guard.URL()); err != nil {
		fmt.Fprintf(os.Stderr, "%s Warning: could not register the local model with opencode: %v\n", domain.Yellow("⚠"), err)
	}
	if !local.WorkerOffered() {
		// local_dispatch = off with a session on the local model: the
		// session runs, and it is offered no worker.
		if err := RemoveOpenCodeLocalPolicy(); err != nil {
			fmt.Fprintf(os.Stderr, "%s Warning: could not remove the local dispatch policy from opencode: %v\n", domain.Yellow("⚠"), err)
		}
	} else if err := ensureOpenCodeLocalPolicy(adds, root, worker); err != nil {
		fmt.Fprintf(os.Stderr, "%s Warning: could not provision the local dispatch policy for opencode: %v\n", domain.Yellow("⚠"), err)
	}
	// The gate only for a cloud orchestrator, and only for a class it has a
	// rule for: a local session has no one to dispatch to, and the manifest
	// decides what is safe to push.
	if !local.IsLocal(sessionModel) {
		rules := local.DispatchGateRules(local.DispatchLevel(), worker.Capabilities)
		rules.Root = dispatchGateRoot(root)
		rules.Pinned = local.DepUpgrade()
		guard.EnableDispatchGate(rules)
	}
	return guard, nil
}

// openCodeUsageDir is the directory opencode records the session under: the
// launch directory, which is the project directory unless none was resolved.
func openCodeUsageDir(projectDir string) string {
	dir, _ := cpltProjectDir(projectDir)
	return dir
}

// openCodeSessionEnv adds nav-pilot's part of OPENCODE_CONFIG_CONTENT to a
// launch, the same on Tier 1 (LaunchOpenCode) and Tier 2
// (LaunchOpenCodeStaged). withOpenCodeConfigContent merges last writer wins,
// so the order is the policy:
//
//  1. Inputs, before this: the user's own OPENCODE_CONFIG_CONTENT, OTel, the
//     staged config dir and the user config it restates, the opencode 2
//     arguments, and on Tier 1 what EnsureOpenCodeConfig and local dispatch
//     could not write to a commented opencode.json.
//  2. Here: share and autoupdate, the MCP servers the registry does not list
//     turned off, nav-pilot's own dirs in permission, the hooks plugin with
//     the cplt flags it needs, and the user's model on the launched agent.
//  3. After this, in launchOpenCodeViaCplt: the provider allowlist, last.
func openCodeSessionEnv(r domain.ResolvedConfig, agent string, env, cpltArgs []string) ([]string, []string) {
	env = applyOpenCodeProjectPlugins(env, r.ProjectDir)
	env = applyOpenCodePolicy(env)
	env = applyOpenCodeMCPPolicy(env, r.ProjectDir)
	env = applyOpenCodeOwnDirs(env, r.ProjectDir)
	env, cpltArgs = applyOpenCodeHooks(r, env, cpltArgs)
	env = withUserAgentModel(env, r, agent)
	return env, cpltArgs
}

// launchOpenCodeViaCplt is launchViaCplt plus the usage recording, shared by
// the plain and the staged (Tier 2) opencode launch.
func launchOpenCodeViaCplt(spec cpltLaunch) error {
	// Missing cplt is the first thing to fix; its error says how.
	if p, name := FindCopilotCLI(); p == "" || name != "cplt" {
		return launchViaCplt(spec)
	}
	var err error
	spec.env, err = applyOpenCodeProviderPolicy(spec.env, spec.projectDir, local.Enabled(), spec.agentArgs, spec.pakke, spec.launchConfig)
	if err != nil {
		return err
	}
	if telemetry.TelemetryEnabled() {
		since := time.Now()
		defer func() {
			u, sessions := readOpenCodeUsage(openCodeUsageDir(spec.projectDir), since)
			telemetryRecorder.RecordClientUsage(u)
			recordOpenCodeSessions(sessions, err)
		}()
	}
	err = launchViaCplt(spec)
	// Without Copilot access opencode exits with only "Model unavailable", and
	// the session allows no other provider to fall back to. cplt exits non-zero
	// too when its setup fails or the user answers n, so the hint waits for
	// signs that opencode itself ran (#1962).
	if classifyLaunchError(err) == "client_exit" && openCodeClientRan(spec.env) {
		fmt.Fprintf(os.Stderr, "%s If OpenCode reported a github-copilot model as unavailable, sign in with %s (choose GitHub Copilot) and check that your Copilot plan includes the model. nav-pilot sessions allow no other model provider.\n",
			domain.Yellow("⚠"), domain.Bold("opencode auth login"))
	}
	return err
}

// openCodeClientRan reports whether opencode started during this launch: the
// hooks bridge writes client-started-<id> in the hook state dir when opencode
// loads it, and this removes it. Without an id (no bridge, or opencode 1 with
// --pure) there is no such sign, and it answers true, as before.
//
// ponytail: a plugin that loads but fails before writing reads as "never ran";
// the hint then stays quiet for that real failure.
func openCodeClientRan(env []string) bool {
	dir, id := "", ""
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, HookStateDirEnv+"="); ok {
			dir = v
		}
		if v, ok := strings.CutPrefix(e, ClientStartedEnv+"="); ok {
			id = v
		}
	}
	if dir == "" || id == "" {
		return true
	}
	return os.Remove(filepath.Join(dir, "client-started-"+id)) == nil
}

// recordOpenCodeSessions records opencode sessions after a launch. opencode
// writes no shutdown type of its own; how cplt ended is the closest (#3230).
func recordOpenCodeSessions(sessions []telemetry.CopilotSession, launchErr error) {
	for _, s := range sessions {
		if s.ShutdownType == "" {
			s.ShutdownType = exitGroup(launchErr)
		}
		telemetryRecorder.RecordCopilotSession(s)
	}
}
