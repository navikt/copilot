package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/sys/unix"
)

// Config holds user-specific nav-pilot configuration read from ~/.nav-pilot/config.toml.
// Pointer types are used for optional fields to distinguish "unset" from zero-value,
// enabling correct per-field precedence in resolve().
type Config struct {
	Version         int     `toml:"version"`
	Client          *string `toml:"client"`
	Source          *string `toml:"source"`
	Model           *string `toml:"model"`
	Mode            *string `toml:"mode"`
	ReasoningEffort *string `toml:"reasoning_effort"`
	ContextTier     *string `toml:"context_tier"`
	AllowAllTools   *bool   `toml:"allow_all_tools"`
	AskUser         *bool   `toml:"ask_user"`
	// Autonomy is how much the Copilot CLI may do without asking when it runs
	// under cplt: sandbox passes Copilot's allow-all flags, conservative keeps
	// its per-action prompts. Unset means sandbox. conservative counts only
	// with AutonomyChosen (#1348): earlier releases wrote it on their own.
	Autonomy *string `toml:"autonomy"`
	// AutonomyChosen marks autonomy as the user's own choice. nav-pilot
	// writes it with every autonomy the user picks (config set, the settings
	// page, the setup wizard), never on its own.
	AutonomyChosen *bool `toml:"autonomy_chosen"`
	// AutoLaunch controls whether nav-pilot starts the coding agent by itself
	// after an install/sync. Defaults to true; false means never launch.
	AutoLaunch   *bool   `toml:"auto_launch"`
	LogLevel     *string `toml:"log_level"`
	OtelLogLevel *string `toml:"otel_log_level"`
	AutoUpdate   *bool   `toml:"auto_update"`
	// Surveys lets nav-pilot ask, now and then, whether you want to answer a
	// short user survey. false never asks.
	Surveys *bool `toml:"surveys"`
	// News lets nav-pilot show one line about a new ki-utvikling article
	// after a session. false never shows it.
	News *bool `toml:"news"`
	// LocalEnabled is the alpha opt-in for local inference. Unset and false
	// both mean off, and off means a developer sees no trace of it anywhere:
	// no local models in the picker, no branch taken on any launch path.
	// `nav-pilot alpha local init` sets it; `alpha local off` clears it.
	LocalEnabled *bool `toml:"local_enabled"`
	// LocalAutostart starts the local server on demand at launch, when local
	// dispatch is on and nothing is running. Off by default, because starting a
	// 21 GB process is not something to do without being asked.
	LocalAutostart *bool `toml:"local_autostart"`
	// LocalDepUpgrade lets a cloud orchestrator send bounded dependency
	// upgrades to the local worker (alpha, #1821). Off by default.
	LocalDepUpgrade *bool `toml:"local_dep_upgrade"`
	// LocalLoopGuard is how many identical consecutive tool calls end a local
	// turn whatever they return; half as many end it when the results repeat
	// too. Unset means the built-in default. It is a knob because the right
	// number depends on the model and the task, not because anyone should
	// have to set it.
	LocalLoopGuard *int `toml:"local_loop_guard"`
	// LocalModel is which model `alpha local start` loads and serves. Empty
	// means the manifest's default. It is separate from Model because Model is
	// the session model: a developer running a cloud main agent with a local
	// worker has to be able to name both.
	LocalModel *string `toml:"local_model"`
	// LocalEndpoint is an OpenAI-compatible server the developer runs
	// themselves (Ollama, llama-server). Set, nav-pilot provisions and starts
	// nothing and sends local completions there instead; see local/endpoint.go.
	// LocalEndpointModel is the model id to ask it for.
	LocalEndpoint      *string `toml:"local_endpoint"`
	LocalEndpointModel *string `toml:"local_endpoint_model"`
	// LocalDispatch is how hard a cloud orchestrator is pushed to send work
	// to the local worker: off, conservative, balanced or aggressive. Unset
	// means aggressive. See docs/local-dispatch.md.
	LocalDispatch   *string `toml:"local_dispatch"`
	CopilotAuthMode *string `toml:"copilot_auth_mode"`
	// Guards turns nav-pilot's guards (loop guard, secret and fødselsnummer
	// masking, injection note) on and off together. Unset means on.
	Guards *bool `toml:"guards"`
	// The four hook_* keys below are the per-guard switches guards replaced.
	// Still read: one that is set wins over guards for its own guard.
	// HookLoopGuard turns the loop-guard hook on and off: the postToolUse hook
	// nav-pilot writes to ~/.copilot/hooks/ so the local guard's loop rule
	// also covers cloud sessions. Unset means on.
	HookLoopGuard *bool `toml:"hook_loop_guard"`
	// HookRedactSecrets, HookRedactFNR and HookInjectionNote are the three
	// parts of the redaction hook, a postToolUse hook that looks at each tool
	// result before the model reads it. Unset means on.
	HookRedactSecrets *bool `toml:"hook_redact_secrets"`
	HookRedactFNR     *bool `toml:"hook_redact_fnr"`
	HookInjectionNote *bool `toml:"hook_injection_note"`
	// HookActionCheck is the action check, a preToolUse hook that asks the
	// local decide model about risky shell commands: off or log. Unset means
	// log. It never blocks.
	HookActionCheck *string `toml:"hook_action_check"`
	// MCPHosts is whether nav-pilot asks to open the sandbox for the hosts
	// the user's MCP servers need, from Nav's MCP registry: ask or off.
	// Unset means ask.
	MCPHosts *string `toml:"mcp_hosts"`
}

// ResolvedConfig holds the final configuration after applying precedence:
// CLI flag > file value > built-in default.
type ResolvedConfig struct {
	Client string
	// Source is the agentpakke content source: a git repo "owner/name" or an
	// absolute path. Empty means the built-in default (navikt/copilot).
	Source string
	// PayloadContext selects which Tier 2 payload context an agentpakke
	// launch stages ("full", "focused", …). Empty means the context the
	// manifest declares as default. Unrelated to ContextTier, which is
	// Copilot's own long-context setting; the two coexist on one command line.
	PayloadContext string
	// Persona is the agent a Tier 1 launch starts, when the user selects one
	// other than the agentpakke's first declared primary (--persona).
	Persona         string
	Model           string // empty = use agent default
	ModelFromFlag   bool   // Model came from --model on this run
	Mode            string
	ReasoningEffort string // empty = unset
	ContextTier     string // empty = unset
	AllowAllTools   bool
	AskUser         bool
	Autonomy        string // sandbox | conservative; always set
	// AutonomyNotice is true for a user whose Copilot asked before each
	// command until this release and now runs on its own under cplt: the
	// launch tells them once (#1348).
	AutonomyNotice     bool
	AutoLaunch         bool     // launch the coding agent automatically after install/sync
	LogLevel           string   // empty = unset
	OtelLogLevel       string   // always set; defaults to "none"
	AutoUpdate         bool     // true to bypass upgrade prompt
	Surveys            bool     // false: never ask to answer a survey
	News               bool     // false: never show a news line after a session
	LocalEnabled       bool     // local inference opt-in (alpha)
	LocalAutostart     bool     // start the local server on demand at launch
	LocalDepUpgrade    bool     // send bounded dependency upgrades to the local worker (alpha)
	LocalLoopGuard     int      // identical consecutive tool calls that end a local turn; 0 = built-in default
	LocalModel         string   // local model id to serve; empty = the manifest default
	LocalEndpoint      string   // own OpenAI-compatible server; empty = the managed mlx-lm server
	LocalEndpointModel string   // model id to ask LocalEndpoint for
	LocalDispatch      string   // off | conservative | balanced | aggressive; always set
	CopilotAuthMode    string   // auto | env_only | gh_only
	Guards             bool     // the guards switch; the four fields below follow it unless a hook_* key is set
	LegacyGuardKeys    bool     // a hook_* key is set in the file (for the one-time nudge)
	HookLoopGuard      bool     // the loop-guard postToolUse hook for every Copilot CLI session
	HookRedactSecrets  bool     // mask secrets in tool results
	HookRedactFNR      bool     // mask fødselsnummer, D- and H-nummer in tool results
	HookInjectionNote  bool     // flag instruction-like text in tool results
	HookActionCheck    string   // off | log; always set
	MCPHosts           string   // ask | off; always set
	ProjectDir         string   // --project-dir: the directory cplt may read and write; empty = the working directory
	ExtraArgs          []string // pass-through arguments for the client: --client-arg values, then those after --
	// DashDash is true when arguments came after --: an explicit launch that
	// runs headless when no terminal is attached. --client-arg alone is not.
	DashDash bool
	// ClientArgs are the --client-arg values, also at the start of ExtraArgs,
	// so OpenCode can place them after a subcommand given after --.
	ClientArgs []string
	Session    SessionFlag // --resume / --continue, translated at launch
	// CpltFlags are the cplt flags this launch adds for the session only:
	// --allow-clipboard first, then each --cplt value in order.
	CpltFlags []string
	// BeforeClientStart runs on a Tier 1 launch after the client's context is
	// written and before the client starts; what it returns is launched. nil
	// launches r as is. The CLI sets it for the model notice and the
	// recommendation prompt. Staged (Tier 2) launches never call it: the CLI
	// starts them in tryPakkeLaunch, before it sets the hook, and the model
	// notice and prompt read the Tier 1 agent files a staged launch does not
	// write.
	BeforeClientStart func(ResolvedConfig) ResolvedConfig
}

// CLIOverrides holds optional CLI flag values. Empty string means "not provided via CLI".
type CLIOverrides struct {
	Client string
	// Source is the --source flag value (agentpakke repo "owner/name" or an
	// absolute path). It takes precedence over the config file's source key.
	Source string
	// PayloadContext is the --payload-context flag value (Tier 2 payload
	// context id). It has no config-file key: the persistent default is the
	// agentpakke manifest's defaultContext.
	PayloadContext string
	// Persona is the --persona flag value: which of the active agentpakke's
	// primaryAgents to launch. Empty means the first one.
	Persona         string
	Model           string
	Mode            string
	ReasoningEffort string
	ContextTier     string
	AllowAllTools   *bool
	AskUser         *bool
	AutoLaunch      *bool
	LogLevel        string
	OtelLogLevel    string
	LocalDispatch   string
	ProjectDir      string
	ExtraArgs       []string
	Session         SessionFlag
	AllowClipboard  bool     // --allow-clipboard
	CpltArgs        []string // repeated --cplt values, deduplicated
	ClientArgs      []string // repeated --client-arg values, in order
}

// SessionFlag is nav-pilot's --resume [id] or --continue, which the launch
// translates to the chosen client's own flag. nav-pilot keeps no sessions.
type SessionFlag struct {
	Resume   bool   // --resume
	ID       string // --resume <id>; empty opens the client's picker
	Continue bool   // --continue
}

var (
	ValidModes            = []string{"default", "plan", "autopilot"}
	ValidReasoningEffort  = []string{"none", "low", "medium", "high", "xhigh", "max"}
	ValidContextTiers     = []string{"default", "long_context"}
	ValidLogLevels        = []string{"none", "error", "warning", "info", "debug", "all", "default"}
	ValidOtelLogLevels    = []string{"none", "error", "warning", "warn", "info", "debug", "verbose", "all"}
	ValidCopilotAuthModes = []string{"auto", "env_only", "gh_only"}
	ValidAutonomy         = []string{"sandbox", "conservative"}
	ValidLocalDispatch    = []string{"off", "conservative", "balanced", "aggressive"}
	ValidHookActionCheck  = []string{"off", "log"}
	ValidMCPHosts         = []string{"ask", "off"}
)

// ModelChoice pairs a model id (the --model value) with a human-readable label.
type ModelChoice struct {
	ID    string
	Label string
}

// OpenCodeProviderPrefix is the opencode provider that cplt authenticates
// opencode against. Bare Copilot-style model ids are qualified under it.
const OpenCodeProviderPrefix = "github-copilot/"

// ReplaceRetiredCopilotModel maps retired Copilot ids and legacy agent labels
// to their replacements, keeping the provider prefix if present.
func ReplaceRetiredCopilotModel(model string) string {
	id, qualified := strings.CutPrefix(model, OpenCodeProviderPrefix)
	if strings.EqualFold(model, "Gemini 4 Argon") {
		id = "gemini-4-argon"
	}
	if replacement, ok := retiredCopilotModels[strings.ToLower(id)]; ok {
		if qualified {
			return OpenCodeProviderPrefix + replacement
		}
		return replacement
	}
	return model
}

// KnownCopilotModels is defined in known_models_gen.go, generated from the
// models.dev github-copilot catalog by scripts/sync-copilot-models.mjs. It is
// not hand-edited: to add or retain a model, change the generator's PINNED list
// or let the daily sync pick up a catalog change, then run `mise run models:sync`.

// CopilotModelIDForLabel maps a model name as written in Nav agent frontmatter
// to its Copilot model id. A known id is accepted in the same position, so an
// agent author who writes the id instead of the label is not silently ignored.
//
// It returns "" for anything not in [KnownCopilotModels]. That is the point:
// callers must distinguish an unknown label from a model unavailable to the
// current account.
func CopilotModelIDForLabel(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	for _, m := range KnownCopilotModels {
		if strings.EqualFold(m.Label, name) || strings.EqualFold(m.ID, name) {
			return m.ID
		}
	}
	return ""
}

// OpenCodeModelForLabel maps a model name as written in Nav agent frontmatter
// to the provider-qualified opencode model id. Frontmatter carries display
// names ("Claude Sonnet 4.6"); opencode needs "github-copilot/claude-sonnet-4.6".
//
// "auto" is in that catalog — it is a real Copilot CLI selection — but is
// excluded here on purpose: opencode has no auto-routing and rejects
// "github-copilot/auto" as an unknown model, and an agent's own frontmatter
// model overrides the session's --model flag in the opencode TUI, so writing
// it would reproduce the exact launch failure this mapping exists to avoid,
// for any agent that ever declares "Auto" as its model.
func OpenCodeModelForLabel(name string) string {
	name = strings.TrimSpace(name)
	if model := ReplaceRetiredCopilotModel(name); model != name {
		return OpenCodeProviderPrefix + strings.TrimPrefix(model, OpenCodeProviderPrefix)
	}
	id := CopilotModelIDForLabel(name)
	if id == "" || id == "auto" {
		return ""
	}
	return OpenCodeProviderPrefix + id
}

// IsKnownCopilotModel reports whether id is in [KnownCopilotModels]. The match
// is case-insensitive, the way every other lookup over this table is.
//
// A negative answer means "not in this binary's generated catalog", not "wrong":
// the table is synced from models.dev and ages between syncs, so callers warn
// rather than refuse.
func IsKnownCopilotModel(id string) bool {
	for _, m := range KnownCopilotModels {
		if strings.EqualFold(m.ID, id) {
			return true
		}
	}
	return false
}

// ModelValuePattern restricts model identifiers to a sane character set that
// covers Copilot ids (e.g. "claude-opus-4.8", "gpt-5.5") and opencode
// provider/model ids (e.g. "anthropic/claude-3-5-sonnet"), and Ollama tags
// (e.g. "qwen3.6:35b") for local_endpoint_model.
var ModelValuePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:-]*$`)

// ValidateModelValue applies strong format validation to a model identifier.
// The model catalog is dynamic (Copilot validates server-side), so this checks
// shape rather than membership: non-empty, no surrounding/inner whitespace, and
// a restricted character set. This rejects typos and garbage while remaining
// correct as the model catalog evolves.
func ValidateModelValue(model string) error {
	if strings.TrimSpace(model) != model {
		return fmt.Errorf("model %q must not have leading or trailing whitespace", model)
	}
	if model == "" {
		return errors.New("model must not be empty (omit the key to use the agent default)")
	}
	if !ModelValuePattern.MatchString(model) {
		return fmt.Errorf("model %q is not a valid identifier (allowed characters: letters, digits, '.', '_', '-', '/', ':')", model)
	}
	return nil
}

// ValidateOptionalModel is a huh form validator: it accepts a blank value
// (meaning "unset / agent default") and otherwise applies ValidateModelValue.
func ValidateOptionalModel(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return ValidateModelValue(s)
}

func ContainsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// InstallScope encapsulates the differences between repo-level and user-level installs.
type InstallScope struct {
	Name           string   // "repo" or "user"
	RootDir        string   // git root (repo) or ~/.copilot (user)
	StateFile      string   // path relative to RootDir
	PathPrefix     string   // ".github/" (repo) or "" (user)
	SupportedTypes []string // artifact types that can be installed
}

// ScopeRepo creates a scope for repo-level installs (.github/).
//
// targetDir is made absolute: the scope's root is the boundary every symlink
// check runs against, and CheckSymlink refuses a relative one. `nav-pilot
// --sync` passed ".", so its pin check failed with "boundary must be a
// non-empty absolute path" on every run and silently checked nothing.
func ScopeRepo(targetDir string) *InstallScope {
	if abs, err := filepath.Abs(targetDir); err == nil {
		targetDir = abs
	}
	return &InstallScope{
		Name:           "repo",
		RootDir:        targetDir,
		StateFile:      ".github/.nav-pilot-state.json",
		PathPrefix:     ".github/",
		SupportedTypes: []string{"agent", "skill", "instruction", "prompt", "hook", "extension"},
	}
}

// ScopeUser creates a scope for user-level installs (~/.copilot/).
func ScopeUser() (*InstallScope, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("cannot determine home directory: %w", err)
	}
	rootDir := filepath.Join(home, ".copilot")
	return &InstallScope{
		Name:           "user",
		RootDir:        rootDir,
		StateFile:      ".nav-pilot-state.json",
		PathPrefix:     "",
		SupportedTypes: []string{"agent", "skill", "instruction", "hook", "extension"},
	}, nil
}

func (s *InstallScope) SupportsType(itemType string) bool {
	for _, t := range s.SupportedTypes {
		if t == itemType {
			return true
		}
	}
	return false
}

// DstPath returns the full destination path for an artifact.
// For repo: <rootDir>/.github/agents/name.agent.md
// For user: <rootDir>/agents/name.agent.md
// For user instructions: <rootDir>/.github/instructions/name.instructions.md
//
//	(cplt requires .github/instructions/ inside COPILOT_CUSTOM_INSTRUCTIONS_DIRS)
func (s *InstallScope) DstPath(parts ...string) string {
	if s.PathPrefix != "" {
		return filepath.Join(append([]string{s.RootDir, s.PathPrefix}, parts...)...)
	}
	if s.needsGitHubPrefix(parts) {
		return filepath.Join(append([]string{s.RootDir, ".github"}, parts...)...)
	}
	return filepath.Join(append([]string{s.RootDir}, parts...)...)
}

// RelPath returns the relative path for state tracking.
// For repo: .github/agents/name.agent.md
// For user: agents/name.agent.md
// For user instructions: .github/instructions/name.instructions.md
func (s *InstallScope) RelPath(parts ...string) string {
	if s.PathPrefix != "" {
		return filepath.Join(append([]string{s.PathPrefix}, parts...)...)
	}
	if s.needsGitHubPrefix(parts) {
		return filepath.Join(append([]string{".github"}, parts...)...)
	}
	return filepath.Join(parts...)
}

// needsGitHubPrefix returns true when user-scope artifacts require a .github/ prefix.
// Instructions need this because COPILOT_CUSTOM_INSTRUCTIONS_DIRS expects
// .github/instructions/**/*.instructions.md inside the directory.
func (s *InstallScope) needsGitHubPrefix(parts []string) bool {
	return s.Name == "user" && len(parts) > 0 && parts[0] == "instructions"
}

func (s *InstallScope) StatePath() string {
	return filepath.Join(s.RootDir, s.StateFile)
}

// ValidateStatePath checks that a path from the state file is safe for this scope.
func (s *InstallScope) ValidateStatePath(p string) error {
	p = filepath.ToSlash(p)

	if filepath.IsAbs(p) {
		return fmt.Errorf("absolute path not allowed: %s", p)
	}
	if strings.Contains(p, "..") {
		return fmt.Errorf("path traversal not allowed: %s", p)
	}

	if s.Name == "repo" {
		if !strings.HasPrefix(p, ".github/") {
			return fmt.Errorf("path outside .github/ not allowed in repo scope: %s", p)
		}
		return nil
	}

	// User scope: agents/, skills/, hooks/, extensions/, and .github/instructions/ allowed.
	// hooks/ is ~/.copilot/hooks/, a directory of one config file per hook —
	// not .github/hooks/, which is the repo-scope shape.
	for _, prefix := range []string{"agents/", "skills/", "hooks/", "extensions/", ".github/instructions/"} {
		if strings.HasPrefix(p, prefix) {
			return nil
		}
	}
	return fmt.Errorf("path outside agents/, skills/, hooks/, extensions/, or .github/instructions/ not allowed in user scope: %s", p)
}

// PathWithinRoot reports whether abs is still inside root once every symlink on
// the way to it has been resolved.
//
// Lstat on the final component is not containment: a source repo whose agents/
// directory is a symlink to /etc still Lstats agents/passwd as a regular file,
// and reading or copying it leaves the checkout. Every read of source content —
// the content resolver, and the agentpakke conformance checks — asks this first,
// so an intermediate symlink cannot hand nav-pilot a file from outside the
// source it thinks it is reading.
//
// Both sides are resolved, so a checkout that itself sits behind a symlink
// (macOS /tmp, /var) is compared like with like. A path that does not exist yet
// is resolved as far as its existing ancestors go and judged on those: the
// parents are what decide containment.
func PathWithinRoot(root, abs string) bool {
	rel, err := filepath.Rel(resolveSymlinks(root), resolveSymlinks(abs))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveSymlinks resolves p, falling back to its longest existing ancestor so
// a not-yet-existing path is still judged by the parents that do exist.
func resolveSymlinks(p string) string {
	p = filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(resolveSymlinks(parent), filepath.Base(p))
}

// CleanupDirs removes empty artifact directories after uninstall.
func (s *InstallScope) CleanupDirs() {
	if s.Name == "repo" {
		for _, sub := range []string{"agents", "skills", "instructions", "prompts", "hooks", "extensions"} {
			dir := filepath.Join(s.RootDir, ".github", sub)
			entries, err := os.ReadDir(dir)
			if err == nil && len(entries) == 0 {
				os.Remove(dir)
			}
		}
		return
	}
	for _, sub := range []string{"agents", "skills", "hooks", "extensions"} {
		dir := filepath.Join(s.RootDir, sub)
		entries, err := os.ReadDir(dir)
		if err == nil && len(entries) == 0 {
			os.Remove(dir)
		}
	}
	instrDir := filepath.Join(s.RootDir, ".github", "instructions")
	if entries, err := os.ReadDir(instrDir); err == nil && len(entries) == 0 {
		os.Remove(instrDir)
		if entries, err := os.ReadDir(filepath.Join(s.RootDir, ".github")); err == nil && len(entries) == 0 {
			os.Remove(filepath.Join(s.RootDir, ".github"))
		}
	}
}

func (s *InstallScope) Label() string {
	if s.Name == "user" {
		return "~/.copilot (user-wide)"
	}
	return s.RootDir
}

func (s *InstallScope) IsUser() bool {
	return s.Name == "user"
}

// StateFile tracks what was installed, for safe updates and uninstall.
type StateFile struct {
	// Collection is the installed agentpakke's name. The key keeps the word
	// the state file was born with: it sits in committed .github/ trees and in
	// every script that reads the file, and renaming it would break each of
	// them for a word no user has to type (navikt/copilot#878). Command output
	// carries the same value under "agentpakke"; "collection" is its alias.
	Collection  string          `json:"collection"`
	Version     string          `json:"version"`
	Scope       string          `json:"scope,omitempty"`       // "repo" or "user"; empty means "repo" (backwards compat)
	SourceRepo  string          `json:"source_repo,omitempty"` // git repository owner/name (e.g. "navikt/copilot")
	SourceSHA   string          `json:"source_sha"`
	InstalledAt string          `json:"installed_at"`
	Files       []InstalledFile `json:"files"`
	// PinnedClients records, for a Tier 2 pin, which clients the pinned
	// revision staged payloads for: the manifest's payload-bearing client ids
	// at the moment the pin was written. It is the durable, per-client answer
	// to "was anything staged for this client here?", which is what lets an
	// offline launch with the revision directory gone refuse instead of
	// silently downgrading to the legacy path (#544). Nil on every Tier 1
	// state and on pins written before it existed; never written empty, since
	// a pin is only ever made of a manifest with at least one payload client —
	// so nil means "predates this field", not "no payload clients".
	PinnedClients []string `json:"pinned_clients,omitempty"`
	// PakkeVersion is the agentpakke's own release version for a Tier 2 pin
	// taken from a stable release (#779). Version above is nav-pilot's version
	// for external sources, so it cannot carry this. Empty when unknown.
	PakkeVersion string `json:"pakke_version,omitempty"`
	// FollowsReleases marks a pin that sync moves only between stable releases.
	// A state written before it existed reads false: not following.
	FollowsReleases bool `json:"follows_releases,omitempty"`
	// PakkeVersionSHA is the SourceSHA that PakkeVersion and FollowsReleases
	// were recorded for. An older nav-pilot that re-pins carries both over as
	// unknown keys while moving SourceSHA, so a mismatch means they are stale.
	PakkeVersionSHA string `json:"pakke_version_sha,omitempty"`
	// RolledBackFrom is the revision a local rollback left (#783). sync and the
	// startup prompt do not offer that exact revision again, which is what makes
	// a rollback stick: without it the next sync moves the pin straight back onto
	// the revision the user just rejected.
	//
	// It names one revision, never the source, so a newer release is offered as
	// usual. Every pin write clears it: the state a pin writes is a fresh one,
	// and a pin that has moved has answered the question this field asks.
	//
	// No anchor of its own, unlike PakkeVersionSHA. A stale marker carried
	// forward by an older nav-pilot suppresses a single SHA the pin has already
	// moved past, and a revision behind the pin is never offered anyway.
	RolledBackFrom string `json:"rolled_back_from,omitempty"`
	// UpdateChoice is the durable per-package answer to "what happens when a
	// newer stable release ships": "auto", "ask" or "keep" (#781). Empty, and
	// anything this binary does not recognise, reads as "ask" — which is what
	// every state written before the field says.
	//
	// Unlike the release claim it has no anchor SHA: it is a choice about the
	// package, not about the revision that happened to be pinned when it was
	// made, so every pin this scope writes carries it forward. A pin onto a
	// different source does not: that is another package, and nobody has chosen
	// anything about it.
	UpdateChoice string `json:"update_choice,omitempty"`
	// Unknown carries every top-level key this binary does not understand, so a
	// read-modify-write does not silently drop what a newer nav-pilot wrote.
	// See [InstalledFile.Unknown].
	Unknown map[string]json.RawMessage `json:"-"`
}

// InstalledFile records a single installed file with its content hash.
type InstalledFile struct {
	Path   string `json:"path"`
	Hash   string `json:"hash"`
	Status string `json:"status,omitempty"` // "" = active, FileStatusIgnored = intentionally excluded, FileStatusConflict = exists with local modifications
	// Source names the agentpakke this file came from, when that is not the
	// scope's own SourceRepo. Empty means "this scope's source", which is what
	// every state file written before per-file origins says about all of its
	// files — so they keep syncing exactly as they did.
	Source string `json:"source,omitempty"`
	// Revision is the source revision this file was written from, when it is
	// known. Empty means a state file older than per-file provenance, or a file
	// nav-pilot did not write.
	//
	// The state file's own SourceSHA says which revision the scope last synced
	// to, which is not the same question: a file that has not changed upstream
	// in months still carries the revision that last rewrote it. Without this,
	// "the content differs from the hash we recorded" is all the model can say,
	// and it cannot tell an edit from a file installed by an older revision
	// (#729). Both look identical to a hash comparison, and telling a user they
	// changed a file they never touched is how a warning stops being read.
	Revision string `json:"revision,omitempty"`
	// BaseHash is the normalized hash of an agent file with client-owned
	// frontmatter keys stripped, recorded at install/sync time so sync can tell
	// a client-only edit (such as `model:`) from a body or other-key edit even
	// when the source itself sets that key.
	BaseHash string `json:"base_hash,omitempty"`
	// Unknown carries every key of this entry that the running binary does not
	// understand, and writes it back out unchanged.
	//
	// The repo-scope state file is committed and shared across a team, so a
	// colleague on an older nav-pilot rewrites it on every sync, ignore or add.
	// Without this, the decoder drops what it does not know: that is how
	// per-file `source` (#571) went missing and the next sync deleted the file
	// as "gone upstream" (#588). Keeping unknown keys fixes that for every
	// field added after this binary was built, not just for `source`.
	Unknown map[string]json.RawMessage `json:"-"`
}

// The alias types below borrow the struct tags without the JSON methods, so the
// custom marshalling can lean on encoding/json for the known fields.
type (
	stateFileFields     StateFile
	installedFileFields InstalledFile
)

var (
	stateFileKnownKeys     = KnownJSONKeys(StateFile{})
	installedFileKnownKeys = KnownJSONKeys(InstalledFile{})
)

func (s *StateFile) UnmarshalJSON(b []byte) error {
	var known stateFileFields
	if err := json.Unmarshal(b, &known); err != nil {
		return err
	}
	unknown, err := UnknownJSONKeys(b, stateFileKnownKeys)
	if err != nil {
		return err
	}
	*s = StateFile(known)
	s.Unknown = unknown
	return nil
}

func (s StateFile) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(stateFileFields(s))
	if err != nil {
		return nil, err
	}
	return AppendUnknownKeys(b, s.Unknown), nil
}

func (f *InstalledFile) UnmarshalJSON(b []byte) error {
	var known installedFileFields
	if err := json.Unmarshal(b, &known); err != nil {
		return err
	}
	unknown, err := UnknownJSONKeys(b, installedFileKnownKeys)
	if err != nil {
		return err
	}
	*f = InstalledFile(known)
	f.Unknown = unknown
	return nil
}

func (f InstalledFile) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(installedFileFields(f))
	if err != nil {
		return nil, err
	}
	return AppendUnknownKeys(b, f.Unknown), nil
}

// KnownJSONKeys is the set of JSON names a struct type declares. It is
// exported so every file nav-pilot rewrites in place — the state file and the
// consumer declaration alike — preserves unknown keys by the same mechanism
// (#588, #593) rather than by a second copy of it.
func KnownJSONKeys(v any) map[string]bool {
	t := reflect.TypeOf(v)
	keys := make(map[string]bool, t.NumField())
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		// An empty tag name is not "no key": encoding/json still matches the
		// field by its Go name, so leaving it out here would file a known
		// field under the unknown keys and duplicate it on the way out.
		if name == "" {
			name = f.Name
		}
		keys[name] = true
	}
	return keys
}

// UnknownJSONKeys returns the members of a JSON object that known does not name.
func UnknownJSONKeys(b []byte, known map[string]bool) (map[string]json.RawMessage, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	for k := range all {
		if known[k] {
			delete(all, k)
		}
	}
	if len(all) == 0 {
		return nil, nil
	}
	return all, nil
}

// AppendUnknownKeys puts the preserved keys back at the end of the object, in a
// fixed order: the same state must always serialise to the same bytes, or every
// checked-in state file picks up a spurious diff on the next sync.
func AppendUnknownKeys(b []byte, unknown map[string]json.RawMessage) []byte {
	if len(unknown) == 0 {
		return b
	}
	out := b[:len(b)-1] // drop the closing brace
	for _, k := range slices.Sorted(maps.Keys(unknown)) {
		if len(out) > 1 {
			out = append(out, ',')
		}
		key, _ := json.Marshal(k)
		out = append(out, key...)
		out = append(out, ':')
		out = append(out, unknown[k]...)
	}
	return append(out, '}')
}

// PreserveUnknownFrom carries the unknown keys of the state being replaced over
// to s: the top-level ones, and the per-file ones for every path still tracked.
//
// The read-modify-write paths (sync, add, ignore) get this for free from the
// struct copy. Every path that builds a fresh StateFile over an existing one —
// install, pinRevision, the opencode sync — has to ask for it, or it drops
// exactly the keys #588 is about.
func (s *StateFile) PreserveUnknownFrom(prior *StateFile) {
	if s == nil || prior == nil {
		return
	}
	if s.Unknown == nil {
		s.Unknown = maps.Clone(prior.Unknown)
	}
	perFile := make(map[string]map[string]json.RawMessage, len(prior.Files))
	for _, f := range prior.Files {
		if len(f.Unknown) > 0 {
			perFile[f.Path] = f.Unknown
		}
	}
	for i, f := range s.Files {
		if f.Unknown == nil {
			// Clone: two entries in s can share a path, and prior is not ours
			// to alias into a struct the caller keeps.
			s.Files[i].Unknown = maps.Clone(perFile[f.Path])
		}
	}
}

// FileStatusIgnored marks a file as intentionally excluded by the user.
// Sync and status skip files with this status.
const FileStatusIgnored = "ignored"

// FileStatusConflict marks a file that existed with local modifications at install time.
// The user declined to overwrite it, so sync should not touch it until resolved.
const FileStatusConflict = "conflict"

// UseColor is whether Color emits ANSI escapes: only when NO_COLOR is unset
// and both stdout and stderr are terminals. Escapes used to go into pipes, git
// hooks and CI logs, because only NO_COLOR was checked.
//
// ponytail: one switch for both streams, because a coloured string is built
// before the code picks the stream it goes to. A terminal whose other stream
// is piped loses colour rather than a pipe gaining escapes. Per-stream colour
// needs every stderr write routed through a writer that strips them.
var UseColor = os.Getenv("NO_COLOR") == "" && isTerminal(os.Stdout) && isTerminal(os.Stderr)

// isTerminal asks the kernel, not the file mode: /dev/null is a character
// device too.
func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	return err == nil
}

func Color(code, msg string) string {
	if !UseColor {
		return msg
	}
	return fmt.Sprintf("\033[%sm%s\033[0m", code, msg)
}

// SafeText renders text nav-pilot did not write for a terminal it does not
// control. Every string that reaches a user's screen from an agentpakke
// manifest goes through it.
//
// The threat is a forged line, not a mangled one. A consent prompt shows a
// pakke's own `reason` and the names of keys nav-pilot does not implement, and
// a pakke that can emit a newline can write a line that looks like nav-pilot's,
// including one saying nothing else in the sandbox changes. An escape sequence
// can go further and erase the lines above it. So:
//
//   - every whitespace run, line breaks included, collapses to one space, which
//     leaves the pakke unable to produce a line of its own at all; the prompt
//     owns every line break on the screen.
//   - control and format runes — C0, C1, and the bidi overrides that reorder
//     what is already written — are replaced by U+FFFD rather than dropped, so
//     a reader sees that something was there.
//   - the result is bounded at max runes, so a reason cannot scroll the hosts
//     off the screen. max <= 0 means no bound.
//
// The manifest schema refuses the same things, which is where an agentpakke
// author gets told. This is the half that holds when a record was written by an
// older binary, hand-edited, or validated by a version with a looser rule.
func SafeText(s string, max int) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			r = '\uFFFD'
		}
		if space {
			b.WriteRune(' ')
			space = false
		}
		b.WriteRune(r)
	}
	out := b.String()
	if max > 0 {
		if runes := []rune(out); len(runes) > max {
			out = string(runes[:max]) + "…"
		}
	}
	return out
}

func Red(msg string) string    { return Color("31", msg) }
func Green(msg string) string  { return Color("32", msg) }
func Yellow(msg string) string { return Color("33", msg) }
func Dim(msg string) string    { return Color("2", msg) }
func Bold(msg string) string   { return Color("1", msg) }

// CheckSymlink detects symlinks in the path chain between path and boundary.
// Walks up from the file's parent directory, checking each component with Lstat.
// Stops at boundary (the trusted root) to avoid false positives from system
// symlinks like /var → /private/var on macOS.
//
// Preconditions: boundary must be a non-empty absolute path. path must be
// lexically under boundary (verified internally).
func CheckSymlink(path, boundary string) error {
	if boundary == "" || !filepath.IsAbs(boundary) {
		return fmt.Errorf("checkSymlink: boundary must be a non-empty absolute path, got %q", boundary)
	}

	cleanPath := filepath.Clean(path)
	cleanBoundary := filepath.Clean(boundary)

	rel, err := filepath.Rel(cleanBoundary, cleanPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path %q is not under boundary %q", path, boundary)
	}

	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to overwrite symlink: %s", path)
	}

	if cleanPath == cleanBoundary {
		return nil
	}

	dir := filepath.Clean(filepath.Dir(path))
	for dir != cleanBoundary {
		info, err := os.Lstat(dir)
		if err != nil {
			// Directory doesn't exist yet; MkdirAll will create it.
			dir = filepath.Dir(dir)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, _ := os.Readlink(dir)
			return fmt.Errorf("refusing to write through symlinked directory: %s -> %s", dir, target)
		}
		dir = filepath.Dir(dir)
	}
	return nil
}

// ShortSHA is a commit SHA cut to display length. The full forty characters are
// what a pin records, because git refuses an abbreviated object id in a fetch
// request — but nothing readable wants to print all of them.
func ShortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
