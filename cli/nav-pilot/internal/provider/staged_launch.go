package provider

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/navikt/copilot/cli/nav-pilot/internal/agentpakke"
	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/local"
	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
	"github.com/navikt/copilot/cli/nav-pilot/internal/telemetry"
	"go.yaml.in/yaml/v3"
)

// Tier 2 (payload) launch.
//
// A Tier 2 agentpakke ships pre-built, digest-pinned client configuration
// instead of content nav-pilot materializes. internal/cli materializes that
// payload once, at install or at first launch, into a content-addressed
// revision under ~/.nav-pilot/pakker/, re-verifies the pinned tree exactly at
// launch (agentpakke.VerifyPayloadExact) and hands the verified directory
// here; these builders turn it into a cplt invocation.
//
// The invocation shape is transcribed from the reference launcher, grillmester
// at 3573b93cc8b7568516117263562d073cae9ee7fc, scripts/grillmester.py
// build_launch_command (lines 647-689).
//
// --no-audit (line 663) is adopted, in the reference's position: first in the
// cplt vector, before --agent. It was first read as launcher policy; team eSyfo
// corrected that (#437, comment 5437575432): at the cplt baseline grillmester
// v0.3.0 is tested against, cplt's parent-side audit can execute
// repository-controlled Git helpers *outside* the sandbox, so a staged launch
// without it is less isolated than the launcher it is meant to be equivalent
// to. Dropping it again requires evidence that a reviewed cplt baseline fixes
// that behaviour, plus a cplt minimum-version gate that enforces the baseline —
// not the flag looking redundant.
//
// --project-dir (lines 666-667) is passed, as the reference does: the working
// directory, or the user's own nav-pilot --project-dir. It used to be omitted
// on the belief that cplt would inherit the cwd, but cplt widens a cwd inside a
// git repository to the repository root, so a session started from a subfolder
// was scoped to the whole checkout. launchViaCplt adds it for every launch;
// see cpltProjectDir.
//
// Note on provenance: the reference launcher does not stage — it points cplt at
// the payload in place inside its immutable Homebrew bundle. The
// verify -> copy -> re-verify sequence nav-pilot uses comes from the same
// project's local mode (scripts/grillmester_local.py, _materialize_opencode_config).
// nav-pilot has to stage because its source may be a temp clone with umask
// modes rather than the manifest's.
//
// G2: nothing on this path writes to the user's shared client configuration.
// The staged opencode launch deliberately skips EnsureOpenCodeNavContext and
// EnsureOpenCodeConfig — both write into ~/.config/opencode — and never
// edits the payload either, whose bytes are digest-bound. OTel still travels as
// environment variables, which is not config mutation.

// StagedLaunch is the verified payload tree a Tier 2 launch runs against.
type StagedLaunch struct {
	// Dir is the staged payload directory. It is what cplt is allowed to read
	// and what the client is pointed at.
	Dir string
	// PakkeName is the agentpakke identity, used to plugin-qualify the copilot
	// persona (<pakke>:<agent>).
	PakkeName string
	// Context is the payload context id ("full", "focused", …). It selects
	// the payload whose primaryAgents roster the launch reads, and names the
	// context in the launch message.
	Context string
}

// suffix names the agentpakke and context in the "Launching …" line.
func (s StagedLaunch) suffix() string {
	return fmt.Sprintf(" with agentpakke %s (%s)", domain.Bold(s.PakkeName), s.Context)
}

// pakkeDeclaredModel returns the active agentpakke's model declaration for a
// client, trimmed, or "" when it declares none or declares
// [agentpakke.InheritModel] (F1). "inherit" means no --model flag at all,
// which is also what the reference launcher passes: build_launch_command
// forwards no model.
//
// Trimmed before the sentinel comparison: the schema only requires
// defaultModel to be a string, so "  inherit  " is a valid declaration that
// would otherwise miss this check, reach ToOpenCodeModel unrecognized, and be
// sent to opencode as the literal (and invalid) "github-copilot/inherit".
func pakkeDeclaredModel(client string) string {
	model := strings.TrimSpace(source.ActivePakke().DefaultModel(client))
	if model == agentpakke.InheritModel {
		return ""
	}
	return domain.ReplaceRetiredCopilotModel(model)
}

// pakkeAcceptsUserContext reports whether the agentpakke declares that it
// accepts the user's own client customizations (~/.copilot instructions and
// agents) being mixed into its session.
//
// No manifest field carries that declaration yet — the proposal is
// `acceptsUserContext` on the client entry, see #437, which needs the contract
// owners' agreement before it goes into schemas/agentpakke-v1.json. Absent a
// declaration nothing is mixed in: a third-party pakke's session must not
// silently receive Nav content its author never tested against. When the field
// lands this becomes a one-line read of the manifest, like pakkeDeclaredModel:
//
//	return source.ActivePakke().AcceptsUserContext(client)
func pakkeAcceptsUserContext(client string) bool {
	return false
}

// openCodeSubcommands are opencode's own subcommands, transcribed from the
// reference launcher's OPENCODE_COMMANDS and OpenCode 2.1.4 --help. Only the
// default launch and run get nav-pilot's automatic agent binding.
var openCodeSubcommands = map[string]bool{
	"acp": true, "agent": true, "api": true, "attach": true, "auth": true, "completion": true,
	"db": true, "debug": true, "export": true, "github": true, "import": true,
	"mcp": true, "mini": true, "models": true, "pair": true, "plugin": true, "plug": true, "pr": true,
	"providers": true, "reload": true, "run": true, "serve": true, "service": true, "session": true,
	"stats": true, "uninstall": true, "update": true, "upgrade": true, "web": true,
}

// openCodeClientArgs binds the agent selection only to opencode entry points
// that accept it. Transcribed from the reference launcher's
// _opencode_client_arguments (grillmester.py lines 692-704):
//
//	line 698-699  no forwarded arguments      -> <bind>
//	line 700-701  "run" ...                   -> run <bind> ...
//	line 702-703  another opencode subcommand -> forwarded unchanged, no --agent
//	line 704      anything else               -> <bind> ...
//
// bind is "--agent <agent>" plus the resolved --model, which is only meaningful
// wherever --agent is; the reference forwards no model at all. Only `run`
// accepts --variant (anomalyco/opencode#7354, PR #7358).
func openCodeRunArgs(forwarded []string) bool {
	return len(forwarded) > 0 && (forwarded[0] == "run" || len(forwarded) > 1 && forwarded[0] == "--pure" && forwarded[1] == "run")
}

func openCodeClientArgs(bind, client, forwarded []string, variant string) []string {
	if openCodeRunArgs(forwarded) && variant != "" {
		bind = append(slices.Clone(bind), "--variant", variant)
	}
	switch {
	case len(forwarded) == 0:
		return slices.Concat(bind, client)
	case forwarded[0] == "run":
		return slices.Concat([]string{"run"}, bind, client, forwarded[1:])
	case len(forwarded) > 1 && forwarded[0] == "--pure" && forwarded[1] == "run":
		return slices.Concat([]string{"--pure", "run"}, bind, client, forwarded[2:])
	case openCodeSubcommands[forwarded[0]]:
		return slices.Concat(forwarded[:1], client, forwarded[1:])
	default:
		return slices.Concat(bind, client, forwarded)
	}
}

// openCodeSplitArgs splits ExtraArgs back into the --client-arg values and
// the arguments after --, so a subcommand after -- is still seen first. An
// ExtraArgs that no longer starts with ClientArgs is all treated as after --.
func openCodeSplitArgs(r domain.ResolvedConfig) (client, forwarded []string) {
	n := len(r.ClientArgs)
	if n > len(r.ExtraArgs) || !slices.Equal(r.ClientArgs, r.ExtraArgs[:n]) {
		return nil, r.ExtraArgs
	}
	return r.ExtraArgs[:n], r.ExtraArgs[n:]
}

// openCodeUserArgs is the user's arguments in the order opencode gets them,
// which checkOpenCode2Launch must see: a subcommand after -- moves in front
// of the --client-arg values, so `--client-arg -s -- attach …` is still
// `attach -s …` to opencode.
func openCodeUserArgs(r domain.ResolvedConfig) []string {
	client, forwarded := openCodeSplitArgs(r)
	return openCodeClientArgs(nil, client, forwarded, "")
}

// containsOption reports whether an argument vector carries an option, in
// either the "--opt value" or "--opt=value" spelling. Transcribed from the
// reference launcher's _contains_option (grillmester.py lines 602-603 at
// 3573b93cc8b7568516117263562d073cae9ee7fc).
func containsOption(args []string, option string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		return a == option || strings.HasPrefix(a, option+"=")
	})
}

// rejectReservedClientArgs refuses client arguments that a Tier 2 launch owns.
// Transcribed from the reference launcher's _reject_reserved_arguments
// (grillmester.py lines 633-643):
//
//	line 633-636  client --agent
//	line 637-640  client --project-dir
//	line 641-643  copilot --plugin-dir
//
// These select what the session actually runs, and on this path that is fixed
// by the digest-verified payload: a forwarded --plugin-dir would append an
// unverified plugin directory to a verified session. The reference's cplt-side
// checks (lines 613-632) have no counterpart here — nav-pilot builds its cplt
// argument vector itself, and the only user input it forwards into it is the
// directory named by nav-pilot's own --project-dir.
//
// Refused, not dropped: the user typed it and deserves to be told why it did
// not take effect. Only the staged path is guarded; the legacy path has no
// verified payload to protect.
func rejectReservedClientArgs(client, pakkeName string, args []string) error {
	reserved := []string{"--agent", "--project-dir"}
	if client == "copilot" {
		reserved = append(reserved, "--plugin-dir")
	}
	for _, option := range reserved {
		if containsOption(args, option) {
			return fmt.Errorf("%s is owned by agentpakke %q's verified payload and cannot be passed to %s with --client-arg or after --", option, pakkeName, client)
		}
	}
	return nil
}

// stagedPrimaryAgent returns the persona a staged launch starts: the first
// agent the launched *context's* payload declares, not the client entry's. It
// fails loudly rather than passing an empty --agent if a future call site sets
// a pakke that does not declare the client or the context (see
// [SetActivePakke]'s invariant).
func stagedPrimaryAgent(client, context, pakkeName string) (string, error) {
	agent := PrimaryAgentFor(client, context)
	if agent == "" {
		return "", fmt.Errorf("agentpakke %q declares no primary agent for %s context %q — it cannot be launched", pakkeName, client, context)
	}
	return agent, nil
}

// buildStagedOpenCodeSpec builds the cplt invocation for a staged opencode
// launch. Reference: grillmester.py line 663 — --no-audit — and lines 668-677
// — --allow-read <payload>,
// OPENCODE_CONFIG_DIR pointing at the same payload, and --pass-env for it, with
// the client receiving --agent <agent>.
func buildStagedOpenCodeSpec(r domain.ResolvedConfig, s StagedLaunch) (cpltLaunch, error) {
	// Resolved before the local-model refusal below, not just read off
	// r.Model: "" and "auto"/the legacy alias can still resolve to a payload
	// pakke's own declared default (the same fallback ToOpenCodeModel applies
	// further down), so a pakke that declares a local model has to be caught
	// here too, not only a model the user pinned directly.
	model := r.Model
	if isOpenCodeUnsetModel(model) {
		model = pakkeDeclaredModel("opencode")
	}

	// Same refusal the staged Copilot path makes, for the same reason: a pakke
	// launches from a digest-verified payload built and tested against the model
	// its manifest declares, and nobody reviewed it running on a 4-bit model on a
	// laptop. This path did no local setup at all, so a staged launch with local
	// enabled got no worker binding, no dispatch fragment and no loop guard, and
	// said nothing about it — the developer saw a session that simply never
	// dispatched.
	if local.IsLocal(model) {
		return cpltLaunch{}, fmt.Errorf(
			"%s is a local model, and agentpakke %q launches from a digest-verified payload that nav-pilot does not point at a server on this machine.\n\n  Launch the pakke on its declared model, or run a local session without it: %s",
			model, s.PakkeName, domain.Bold("nav-pilot --client opencode"))
	}
	if err := rejectReservedClientArgs("opencode", s.PakkeName, r.ExtraArgs); err != nil {
		return cpltLaunch{}, err
	}
	primary, err := stagedPrimaryAgent("opencode", s.Context, s.PakkeName)
	if err != nil {
		return cpltLaunch{}, err
	}

	env, _ := telemetry.ApplyOpenCodeOTelEnv(os.Environ(), cliVersion)
	env, _ = telemetry.SetEnvValue(env, "OPENCODE_CONFIG_DIR", s.Dir)

	agent := primary
	if r.Mode == "plan" {
		// opencode's built-in read-only planning agent, as on the legacy path.
		agent = "plan"
	}
	bind := []string{"--agent", agent}
	if r.Autonomy == "sandbox" || r.AllowAllTools {
		bind = append(bind, "--auto") // cplt is the boundary, as in OpenCodeArgs
	}
	// Routed through ToOpenCodeModel rather than appended raw: it passes an
	// already-qualified id through unchanged, prefixes a bare one, and maps
	// "", "auto", and the legacy alias to "" so the flag is omitted and
	// opencode picks for itself.
	if resolved := ToOpenCodeModel(model); resolved != "" {
		bind = append(bind, "--model", resolved)
	}
	if err := validatePayloadOpenCodeConfig(s.Dir); err != nil {
		return cpltLaunch{}, err
	}
	client, forwarded := openCodeSplitArgs(r)
	agentArgs := openCodeClientArgs(bind, client, forwarded, r.ReasoningEffort)
	cpltArgs := []string{"--allow-read", s.Dir, "--pass-env", "OPENCODE_CONFIG_DIR"}
	cpltArgs = withDenyVoiceEnv(cpltArgs)
	agentArgs, env = openCodeV2Args(agentArgs, env)
	env, err = withOpenCode2UserConfig(env, s.Dir)
	if err != nil {
		return cpltLaunch{}, err
	}
	// Not in cplt's allowlist: without it the user's config is gone.
	if slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "OPENCODE_CONFIG=") }) {
		cpltArgs = append(cpltArgs, "--pass-env", "OPENCODE_CONFIG")
	}
	return cpltLaunch{
		sessionFlags:  r.CpltFlags,
		agent:         "opencode",
		openCodeAgent: agent,
		noAudit:       true,
		cpltArgs:      cpltArgs,
		skillsDir:     materializedSkillsDir(s.Dir),
		agentArgs:     agentArgs,
		env:           env,
		displayName:   "opencode",
		messageSuffix: s.suffix(),
		projectDir:    r.ProjectDir,
	}, nil
}

// prepareStagedOpenCodeAgent leaves the verified revision intact. Only agents
// that cannot be inlined need a separate payload for this session.
func prepareStagedOpenCodeAgent(s StagedLaunch, primary string) (StagedLaunch, func()) {
	unchanged := func() {}
	name := primary + ".md"
	if !fs.ValidPath(name) {
		return s, unchanged
	}
	updates := map[string][]byte{}
	for _, sub := range openCodeAgentDirs {
		if strings.HasPrefix(sub, "mode") && strings.Contains(name, "/") {
			continue
		}
		rel := filepath.Join(sub, name)
		b, err := os.ReadFile(filepath.Join(s.Dir, rel))
		if err != nil || !hasOpenCodeAgentRefs(b) {
			continue
		}
		if updated := replaceRetiredOpenCodeModelLine(b); updated != nil {
			updates[rel] = updated
		}
	}
	if len(updates) == 0 {
		return s, unchanged
	}
	root, err := os.MkdirTemp("", "nav-pilot-opencode-payload-")
	if err != nil {
		return s, unchanged
	}
	cleanup := func() { _ = os.RemoveAll(root) }
	copyDir := filepath.Join(root, "payload")
	if err := os.CopyFS(copyDir, os.DirFS(s.Dir)); err != nil {
		cleanup()
		return s, unchanged
	}
	for rel, b := range updates {
		if err := source.WriteFileAtomic(filepath.Join(copyDir, rel), b, root); err != nil {
			cleanup()
			return s, unchanged
		}
	}
	s.Dir = copyDir
	return s, cleanup
}

// buildStagedPiSpec builds the cplt invocation for a staged pi launch.
//
// pi has no --agent, so the payload's primary reaches it as its system prompt:
// --append-system-prompt takes a file, and the roster only decides which file.
// Skills are passed by path rather than discovered, because pi's own auto-load
// paths are project-local and a staged payload is not in the project.
func buildStagedPiSpec(r domain.ResolvedConfig, s StagedLaunch) (cpltLaunch, error) {
	// Resolved before the local-model refusal below, not just read off
	// r.Model: an unset model still falls through to the pakke's own
	// declaration two lines down, and a pakke that declares a local model has
	// to be caught here too, the same class of gap buildStagedOpenCodeSpec had.
	model := r.Model
	if model == "" {
		model = pakkeDeclaredModel("pi")
	}
	if local.IsLocal(model) {
		return cpltLaunch{}, fmt.Errorf(
			"%s is a local model, and agentpakke %q launches from a digest-verified payload that nav-pilot does not point at a server on this machine.\n\n  Launch the pakke on its declared model, or run a local session without it: %s",
			model, s.PakkeName, domain.Bold("nav-pilot --client opencode"))
	}
	if err := rejectReservedClientArgs("pi", s.PakkeName, r.ExtraArgs); err != nil {
		return cpltLaunch{}, err
	}
	primary, err := stagedPrimaryAgent("pi", s.Context, s.PakkeName)
	if err != nil {
		return cpltLaunch{}, err
	}

	agentArgs := piSkillArgs(s.Dir, primary)
	agentArgs = append(agentArgs, piModelArg(model)...)
	agentArgs = append(agentArgs, r.ExtraArgs...)

	return cpltLaunch{
		sessionFlags:  r.CpltFlags,
		agent:         "pi",
		noAudit:       true,
		cpltArgs:      []string{"--allow-read", s.Dir},
		skillsDir:     materializedSkillsDir(s.Dir),
		agentArgs:     agentArgs,
		displayName:   "pi",
		messageSuffix: s.suffix(),
		projectDir:    r.ProjectDir,
	}, nil
}

// LaunchPiStaged launches pi from a verified Tier 2 payload.
func LaunchPiStaged(r domain.ResolvedConfig, s StagedLaunch) error {
	if _, err := exec.LookPath("pi"); err != nil {
		return fmt.Errorf("pi not found in PATH — install it first, or set a different client with: nav-pilot config set client copilot")
	}
	if err := checkStagedRuntime("pi", pakkeCompatibility("pi")); err != nil {
		return err
	}
	spec, err := buildStagedPiSpec(r, s)
	if err != nil {
		return err
	}
	warnUnsupported("pi", PiUnsupportedConfigWarnings(r))
	return launchViaCplt(spec)
}

// buildStagedCopilotSpec builds the cplt invocation for a staged copilot
// launch. Reference: grillmester.py line 663 and lines 668-669 and 679-685 —
// --no-audit and --allow-read <plugin> on the cplt side, and
// --plugin-dir <plugin> before
// --agent <pakke>:<agent> on the client side.
func buildStagedCopilotSpec(r domain.ResolvedConfig, s StagedLaunch) (cpltLaunch, error) {
	if err := rejectReservedClientArgs("copilot", s.PakkeName, r.ExtraArgs); err != nil {
		return cpltLaunch{}, err
	}
	primary, err := stagedPrimaryAgent("copilot", s.Context, s.PakkeName)
	if err != nil {
		return cpltLaunch{}, err
	}

	model := r.Model
	if model == "" {
		model = pakkeDeclaredModel("copilot")
	}
	model, _ = CopilotModelID(model)
	// The refusal the legacy path no longer needs, kept where it is still true.
	// A local session is BYOK: COPILOT_PROVIDER_BASE_URL replaces the model
	// routing for the whole session, and GitHub authentication stops being
	// required with it. A Tier 2 launch is defined by a digest-verified payload
	// built and tested against the model its manifest declares, and nobody
	// reviewed it running on a 4-bit model on a laptop — so this is refused
	// rather than redirected. LaunchCopilotStaged reached the old refusal at no
	// point, which is why a staged launch on a local model id went to GitHub.
	if local.IsLocal(model) {
		return cpltLaunch{}, fmt.Errorf(
			"%s is a local model, and agentpakke %q launches from a digest-verified payload that nav-pilot does not point at a server on this machine.\n\n  Launch the pakke on its declared model, or run a local session without it: %s",
			model, s.PakkeName, domain.Bold("nav-pilot --client copilot"))
	}
	agentArgs := []string{"--plugin-dir", s.Dir, "--agent", s.PakkeName + ":" + primary}
	cpltRead := []string{"--allow-read", s.Dir}
	a, dir, err := copilotUserModelAgent(r, primary, PrimaryAgentFile("copilot", primary, s.Dir, ""))
	if err != nil {
		return cpltLaunch{}, err
	}
	if a != "" {
		agentArgs = []string{"--plugin-dir", s.Dir, "--plugin-dir", dir, "--agent", a}
		cpltRead = append(cpltRead, "--allow-read", dir)
	}
	agentArgs = append(agentArgs, copilotResolvedFlags(r)...)
	if model != "" {
		agentArgs = append(agentArgs, "--model", model)
	}
	agentArgs = append(agentArgs, r.ExtraArgs...)
	// The user's Copilot hooks run in a pakke session too, the action check
	// among them.
	env, checkFlags := withActionCheckServer(r, copilotEnv(r.OtelLogLevel, pakkeAcceptsUserContext("copilot")))

	return cpltLaunch{
		sessionFlags:  r.CpltFlags,
		agent:         "copilot",
		noAudit:       true,
		cpltArgs:      append(cpltRead, checkFlags...),
		skillsDir:     materializedSkillsDir(s.Dir),
		agentArgs:     agentArgs,
		env:           env,
		displayName:   "Copilot",
		messageSuffix: s.suffix(),
		projectDir:    r.ProjectDir,
	}, nil
}

// LaunchOpenCodeStaged launches opencode against a staged Tier 2 payload.
func LaunchOpenCodeStaged(r domain.ResolvedConfig, s StagedLaunch) error {
	if _, err := exec.LookPath("opencode"); err != nil {
		return fmt.Errorf("opencode not found in PATH — install it first: https://opencode.ai")
	}
	if err := CheckOpenCodeMajor(); err != nil {
		telemetryRecorder.RecordLaunchError("opencode", "client_unsupported", "na")
		return err
	}
	if err := checkOpenCode2Launch(openCodeUserArgs(r)); err != nil {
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
		return fmt.Errorf("preparing opencode's config directory for the sandbox: %w", err)
	}
	if err := checkStagedRuntime("opencode", pakkeCompatibility("opencode")); err != nil {
		return err
	}
	if r.Mode != "plan" {
		primary, err := stagedPrimaryAgent("opencode", s.Context, s.PakkeName)
		if err != nil {
			return err
		}
		prepared, cleanup := prepareStagedOpenCodeAgent(s, primary)
		defer cleanup()
		s = prepared
	}
	spec, err := buildStagedOpenCodeSpec(r, s)
	if err != nil {
		return err
	}
	spec.pakke = s.PakkeName
	warnUntestedOpenCode()
	spec.env, spec.cpltArgs = openCodeSessionEnv(r, spec.openCodeAgent, spec.env, spec.cpltArgs)
	warnUnsupported("opencode", OpenCodeUnsupportedConfigWarnings(r))
	return launchOpenCodeViaCplt(spec)
}

// LaunchCopilotStaged launches copilot against a staged Tier 2 payload.
//
// cplt is required here even though the legacy copilot path still accepts a
// plain copilot binary: a payload launch is defined by the sandbox flags
// (--allow-read over the staged tree), and running it unsandboxed is not the
// contract anyone reviewed. There is no fallback and no confirmation prompt.
func LaunchCopilotStaged(r domain.ResolvedConfig, s StagedLaunch) error {
	if _, name := FindCopilotCLI(); name != "cplt" {
		telemetryRecorder.RecordLaunchError("copilot", "client_not_found", "na")
		return fmt.Errorf(
			"launching agentpakke %q requires the cplt sandbox, which is not in PATH.\n"+
				"A Tier 2 agentpakke ships pre-built payloads that nav-pilot only hands to a sandboxed client.\n\n"+
				"  Install it: %s",
			s.PakkeName, domain.Bold(domain.CpltInstallHint(domain.PkgForInstall())))
	}
	if err := checkStagedRuntime("copilot", pakkeCompatibility("copilot")); err != nil {
		return err
	}
	spec, err := buildStagedCopilotSpec(r, s)
	if err != nil {
		return err
	}
	spec.cpltArgs = append(spec.cpltArgs, ideBridgeFlags()...)
	// cplt grants read+exec on ~/.copilot/hooks itself (navikt/cplt#1284).
	// Both cplt launch paths must honor copilot_auth_mode, so the staged Tier 2
	// launch applies it exactly as the legacy path (LaunchCopilotResolved) does.
	spec.env, err = applyCopilotAuthMode(spec.env, r.CopilotAuthMode)
	if err != nil {
		return err
	}
	PrintAutonomyNotice(r)
	PrintModelAvailabilityHint(r.Model)
	sayAutopilotNote(r)
	return launchViaCplt(spec)
}

// openCodeV2Args adapts the launch options and user-supplied arguments to
// opencode 2, moving TUI agent and model selection into OPENCODE_CONFIG_CONTENT
// (2.0.24 `opencode --help`, `opencode run --help`):
//
//   - The TUI takes no --agent or --model: they become default_agent and model.
//   - `run` takes --agent, and --model as provider/model#variant; there is no
//     --variant.
//   - A forwarded --pure is dropped because opencode 2 has no such flag.
//   - --log-level is lowercase.
//   - No --standalone: cplt (navikt/cplt#716) gives each session its own
//     service, started by the client inside the sandbox, so it inherits the
//     launch's environment. A standalone client needs a loopback port cplt
//     does not open ("Transport: Was there a typo in the url or port?").
//
// Another subcommand's arguments pass through, --pure and --log-level aside.
func openCodeV2Args(args, env []string) ([]string, []string) {
	// Options end at "--": what follows is message text and passes through as is.
	var rest []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, rest = args[:i], args[i:]
	}
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--pure" })
	run := len(args) > 0 && args[0] == "run"
	session := run || len(args) == 0 || !openCodeSubcommands[args[0]]
	cfg := map[string]any{}
	var out []string
	model, variant := "", ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		if i+1 < len(args) && session {
			switch {
			case a == "--variant" && run:
				variant = args[i+1]
				i++
				continue
			case a == "--model":
				model = args[i+1]
				i++
				continue
			case a == "--agent" && !run:
				cfg["default_agent"] = args[i+1]
				i++
				continue
			}
		}
		if a == "--log-level" && i+1 < len(args) {
			out = append(out, a, strings.ToLower(args[i+1]))
			i++
			continue
		}
		out = append(out, a)
	}
	if run && variant != "" && model == "" {
		fmt.Fprintf(os.Stderr, "%s --variant %s is not applied: opencode 2 takes a variant only as part of --model (provider/model#variant).\n", domain.Yellow("⚠"), variant)
	}
	if model != "" {
		if run {
			if variant != "" {
				model += "#" + variant
			}
			out = append(out[:1], append([]string{"--model", model}, out[1:]...)...)
		} else {
			cfg["model"] = model
		}
	}
	out = append(out, rest...)
	if len(cfg) > 0 {
		env = withOpenCodeConfigContent(env, cfg)
	}
	return out, env
}

func resolvePayloadFileRefs(payload string, b []byte) ([]byte, error) {
	var refErr error
	out := openCodeFileRefs.ReplaceAllFunc(b, func(m []byte) []byte {
		if refErr != nil {
			return m
		}
		p := string(m[len("{file:") : len(m)-1])
		if filepath.IsAbs(p) || strings.HasPrefix(p, "~/") {
			refErr = fmt.Errorf("payload opencode config file reference %s must be payload-relative", m)
			return m
		}
		resolved := filepath.Clean(filepath.Join(payload, p))
		if !domain.PathWithinRoot(payload, resolved) {
			refErr = fmt.Errorf("payload opencode config file reference %s escapes payload directory", m)
			return m
		}
		if err := source.CheckSymlink(resolved, payload); err != nil {
			refErr = fmt.Errorf("payload opencode config file reference %s: %w", m, err)
			return m
		}
		return []byte("{file:" + filepath.ToSlash(resolved) + "}")
	})
	if refErr != nil {
		return nil, refErr
	}
	return out, nil
}

func validatePayloadOpenCodeConfig(payload string) error {
	for _, n := range []string{"opencode.json", "opencode.jsonc"} {
		b, err := os.ReadFile(filepath.Join(payload, n))
		if err != nil {
			continue
		}
		if _, err := resolvePayloadFileRefs(payload, b); err != nil {
			return err
		}
	}
	return nil
}

// withOpenCode2UserConfig restores the user's config file and skills for Tier 2.
// OpenCode 2 uses OPENCODE_CONFIG_DIR in place of the user's config directory
// (packages/cli/src/server-process.ts at v2.0.24). The user's agents, commands,
// modes, tools and plugins directories still require a config directory.
//
// OPENCODE_CONFIG ranks above the payload directory. Put the payload's agents
// and permissions in OPENCODE_CONFIG_CONTENT, which ranks above both, so a
// user's config cannot override a payload agent's prompt or model. Keep rule
// order and make {file:} paths absolute, since inline config resolves them
// from the project. Other payload keys may depend on payload-relative paths.
func withOpenCode2UserConfig(env []string, payload string) ([]string, error) {
	dir := openCodeConfigDir()
	if !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "OPENCODE_CONFIG=") }) {
		for _, n := range []string{"opencode.jsonc", "opencode.json"} {
			if f := filepath.Join(dir, n); fileExists(f) {
				env, _ = telemetry.SetEnvValue(env, "OPENCODE_CONFIG", f)
				break
			}
		}
	}
	add := map[string]any{}
	var skills []any
	for _, n := range []string{"skill", "skills"} {
		if d := filepath.Join(dir, n); dirHasEntries(d) {
			skills = append(skills, d)
		}
	}
	if len(skills) > 0 {
		add["skills"] = skills
	}
	for _, n := range []string{"opencode.json", "opencode.jsonc"} {
		b, err := os.ReadFile(filepath.Join(payload, n))
		if err != nil {
			continue
		}
		b, err = resolvePayloadFileRefs(payload, b)
		if err != nil {
			return nil, err
		}
		if cfg, err := jsonNode(stripJSONC(b)); err == nil {
			for _, k := range []string{"permission", "permissions", "agent", "agents"} {
				if v := nodeGet(cfg, k); v != nil {
					have, _ := add[k].(*yaml.Node)
					add[k] = mergeNode(have, v)
				}
			}
		}
	}
	// As opencode loads them: markdown agents after the config dir's files,
	// so a file outranks the JSON agent of its name. Legacy (v1) frontmatter
	// goes under "agent", native (v2) under "agents"; within one source
	// opencode takes a native agent whole over a legacy one, so a legacy file
	// drops a native JSON agent of its name.
	//
	// ponytail: a native file over a legacy JSON agent of its name replaces it
	// whole, where opencode overlays field by field. Matching that means
	// porting opencode's v1 migration; do it if a payload ever ships both.
	legacy, native := openCodeMarkdownAgents(payload)
	for i := 0; i+1 < len(legacy.Content); i += 2 {
		have, _ := add["agents"].(*yaml.Node)
		nodeDelete(have, legacy.Content[i].Value)
	}
	for k, md := range map[string]*yaml.Node{"agent": legacy, "agents": native} {
		if len(md.Content) > 0 {
			have, _ := add[k].(*yaml.Node)
			add[k] = mergeNode(have, md)
		}
	}
	if len(add) == 0 {
		return env, nil
	}
	return withOpenCodeConfigContent(env, add), nil
}

var openCodeFileRefs = regexp.MustCompile(`\{file:[^}]+\}`)

var openCodeAgentDirs = [...]string{"agent", "agents", "mode", "modes"}

func hasOpenCodeAgentRefs(b []byte) bool {
	return bytes.Contains(b, []byte("{file:")) || bytes.Contains(b, []byte("{env:"))
}

// openCodeMarkdownAgents reads a config dir's agent and mode files as opencode
// 2 does (packages/core/src/config/plugin/agent.ts at v2.0.24): the path under
// the folder without .md names the agent, a mode file is a primary agent, and
// frontmatter with only native keys is a v2 agent with the body as system,
// else a v1 agent with the body as prompt. Left out, keeping their rank below
// the user's config: files opencode would not parse, and files with {file:}
// or {env:}, which opencode resolves in OPENCODE_CONFIG_CONTENT but not in an
// agent file.
func openCodeMarkdownAgents(dir string) (legacy, native *yaml.Node) {
	legacy, native = &yaml.Node{Kind: yaml.MappingNode}, &yaml.Node{Kind: yaml.MappingNode}
	warned := map[string]bool{}
	for _, sub := range openCodeAgentDirs {
		root := filepath.Join(dir, sub)
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") || (strings.HasPrefix(sub, "mode") && filepath.Dir(p) != root) {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			name := strings.TrimSuffix(filepath.ToSlash(rel), ".md")
			if hasOpenCodeAgentRefs(b) {
				if !warned[name] {
					fmt.Fprintf(os.Stderr, "%s The payload's agent %q uses {file:} or {env:}; a user agent of that name outranks it. If the payload still pins a retired model, update the agentpakke and run `nav-pilot sync --apply`.\n", domain.Yellow("⚠"), name)
					warned[name] = true
				}
				return nil
			}
			// No frontmatter is a native agent, the whole file its system.
			fm, body, ok := source.SplitFrontmatter(b)
			if !ok {
				fm, body = nil, b
			}
			var doc yaml.Node
			if yaml.Unmarshal(fm, &doc) != nil && yaml.Unmarshal(sanitizeFrontmatter(fm), &doc) != nil {
				return nil
			}
			agent := &yaml.Node{Kind: yaml.MappingNode}
			if len(doc.Content) > 0 {
				agent = doc.Content[0]
			}
			if agent.Kind != yaml.MappingNode {
				return nil
			}
			// A repeated key is emitted once, the last value winning.
			dedup := &yaml.Node{Kind: yaml.MappingNode}
			for i := 0; i+1 < len(agent.Content); i += 2 {
				nodeSet(dedup, agent.Content[i].Value, agent.Content[i+1])
			}
			agent = dedup
			str := func(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }
			out, prompt := native, "system"
			for i := 0; i < len(agent.Content); i += 2 {
				if !openCodeNativeAgentKeys[agent.Content[i].Value] {
					out, prompt = legacy, "prompt"
				}
			}
			if out == legacy && !openCodeV1AgentValid(agent) {
				return nil
			}
			if out == native {
				m, v := nodeGet(agent, "model"), nodeGet(agent, "variant")
				if m != nil && v != nil && m.Tag == "!!str" && v.Tag == "!!str" && !strings.Contains(m.Value, "#") && v.Value != "" && !strings.Contains(v.Value, "#") {
					nodeSet(agent, "model", str(m.Value+"#"+v.Value))
				}
				nodeDelete(agent, "variant")
			}
			if strings.HasPrefix(sub, "mode") {
				nodeSet(agent, "mode", str("primary"))
			}
			nodeSet(agent, prompt, str(strings.TrimSpace(string(body))))
			nodeSet(out, name, agent)
			return nil
		})
	}
	return legacy, native
}

// sanitizeFrontmatter is opencode's retry for frontmatter YAML rejects
// (core/src/config/markdown.ts sanitize): a top-level value with an unquoted
// colon becomes a block scalar.
func sanitizeFrontmatter(fm []byte) []byte {
	lines := strings.Split(string(fm), "\n")
	var out []string
	for _, l := range lines {
		t := strings.TrimSpace(l)
		m := openCodeFrontmatterEntry.FindStringSubmatch(l)
		if t == "" || strings.HasPrefix(t, "#") || m == nil {
			out = append(out, l)
			continue
		}
		v := strings.TrimSpace(m[2])
		if v == "" || v == ">" || v == "|" || strings.HasPrefix(v, `"`) || strings.HasPrefix(v, "'") || !strings.Contains(v, ":") {
			out = append(out, l)
			continue
		}
		out = append(out, m[1]+": |-", "  "+v)
	}
	return []byte(strings.Join(out, "\n"))
}

var openCodeFrontmatterEntry = regexp.MustCompile(`^([a-zA-Z_][a-zA-Z0-9_]*)\s*:\s*(.*)$`)

// openCodeV1AgentValid mirrors OpenCode 2's validation of legacy agent files
// (core/src/v1/config/agent.ts). A rejected file must not replace a JSON agent.
//
// ponytail: types only, not color patterns or positive steps; extend if a
// payload trips over those.
func openCodeV1AgentValid(a *yaml.Node) bool {
	for i := 0; i+1 < len(a.Content); i += 2 {
		v := a.Content[i+1]
		switch a.Content[i].Value {
		case "model", "variant", "prompt", "description", "color":
			if v.Tag != "!!str" {
				return false
			}
		case "disable", "hidden":
			if v.Tag != "!!bool" {
				return false
			}
		case "temperature", "top_p", "steps", "maxSteps":
			if v.Tag != "!!int" && v.Tag != "!!float" {
				return false
			}
		case "mode":
			if !slices.Contains([]string{"subagent", "primary", "all"}, v.Value) {
				return false
			}
		case "options", "permission":
			if v.Kind != yaml.MappingNode && !(a.Content[i].Value == "permission" && v.Tag == "!!str") {
				return false
			}
		case "tools":
			if v.Kind != yaml.MappingNode {
				return false
			}
			for j := 1; j < len(v.Content); j += 2 {
				if v.Content[j].Tag != "!!bool" {
					return false
				}
			}
		}
	}
	return true
}

// openCodeNativeAgentKeys are the frontmatter keys of an opencode 2 agent
// (ConfigAgent.Info, and variant); any other key selects the legacy schema.
var openCodeNativeAgentKeys = map[string]bool{
	"variant": true, "model": true, "request": true, "system": true, "description": true, "mode": true,
	"hidden": true, "color": true, "steps": true, "disabled": true, "permissions": true,
}
