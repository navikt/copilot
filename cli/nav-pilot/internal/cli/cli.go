package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/huh"

	"github.com/navikt/copilot/cli/nav-pilot/internal/agentpakke"
	"github.com/navikt/copilot/cli/nav-pilot/internal/artifacts"
	"github.com/navikt/copilot/cli/nav-pilot/internal/local"
	providerpkg "github.com/navikt/copilot/cli/nav-pilot/internal/provider"
	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
	telemetrypkg "github.com/navikt/copilot/cli/nav-pilot/internal/telemetry"
)

type BuildInfo struct {
	Version   string
	Commit    string
	BuildDate string
}

var (
	Version   = "dev"
	buildInfo BuildInfo
)

// timeNow is a variable so tests can override it.
var timeNow = time.Now
var telemetry telemetryRecorder = noopTelemetry{}

// ─── Constants ──────────────────────────────────────────────────────────────

// Exit codes
const (
	ExitSuccess          = 0
	ExitError            = 1
	ExitUpdatesAvailable = 1 // Specific exit code for sync updates available
	ExitSyncFailed       = 2

	// ExitFrozen: `install --frozen` did not fail — it refused. The repository
	// declared no pin, pinned nothing usable, resolved another revision, or the
	// install landed only partly. A CI job reads this apart from ExitError to
	// tell "the pin is not what the repo says" from "the install broke".
	ExitFrozen = 3
)

// ─── CLI ────────────────────────────────────────────────────────────────────

// commandAliases maps short aliases to their canonical command names.
var commandAliases = map[string]string{
	"i":  "install",
	"ls": "list",
	"s":  "sync",
	"up": "upgrade",
	"rm": "uninstall",
}

// dispatchedCommands is every command name run dispatches.
var dispatchedCommands = []string{"install", "init", "export", "add", "ignore", "sync", "rollback", "list", "doctor", "uninstall", "upgrade", "update", "config", "validate", "pakke", "env", "feedback", "survey", "news", "models", "mcp", "plugins", "alpha", "auth", "usage", "budget", "version", "help"}

func isKnownCommand(arg string) bool {
	if _, ok := commandAliases[arg]; ok {
		return true
	}
	return slices.Contains(dispatchedCommands, arg) || slices.Contains([]string{"--version", "-v", "-h", "--help"}, arg)
}

// usage prints the top-level help: to stdout when it was asked for, to stderr
// when it stands in for an answer the invocation did not get.
func usage(w io.Writer) {
	fmt.Fprintf(w, `nav-pilot — Nav's toolkit for coding agents

CLI tool that installs agents, skills, and instructions for Copilot CLI,
OpenCode and pi, and starts them in the cplt sandbox to plan and build Nav apps.

Usage:
  nav-pilot <command> [flags]
  nav-pilot [launch flags] [-- client-flags]

Commands:
  install (i) <name>      Install the agentpakke or an individual agent/skill/instruction/prompt
  install --user --all    Install all agents, skills & instructions to ~/.copilot (user-wide)
  init                    Scaffold repo-local Copilot config files (AGENTS.md, instructions)
  sync (s)                Check for updates and optionally apply them
  rollback                Move a pinned agentpakke back to the previous revision on this machine (no network)
  list (ls)               List the agentpakke and its items
  list --installed        Show what's currently installed
  doctor                  Run system health checks and diagnostics
  upgrade (up)            Update nav-pilot CLI to the latest version
  uninstall (rm)          Remove installed files nav-pilot still owns (--force: all of them)
  export <format>         Export Nav customizations to another tool's format
  config [subcommand]     Manage user-specific nav-pilot configuration; no subcommand opens the interactive settings page
  validate                Check that a source repo conforms to the agentpakke contract
  pakke                   Show the agentpakke here: source, items, hooks and the access it asks for
  pakke access            Answer about the access the agentpakke asks for, including access never asked about
  pakke bump-base         Move the agentpakke this pakke reuses onto its latest revision
  env                     Print shell exports for Copilot CLI integration
  ignore <type> <name>    Suppress new-item reminders for a specific item (--user)
  feedback                Report a bug or request a feature
  survey                  Answer an open user survey (lists them with --json or without a terminal)
  news                    List the latest news from ki-utvikling.nav.no
  alpha local <cmd>       Run a model on this machine (alpha; off until you run 'alpha local init')
  alpha decide "<q>"      Ask the local model a multiple-choice question (alpha; see 'alpha decide --help')
  models [filter]         List the models the client can use, the current one marked
  mcp [list|enable|disable|prune]  List Nav's MCP servers and what stops yours from working; enable, disable or prune some
  plugins                 Show this repo's own OpenCode plugins and hook gates, and answer again whether to load them
  auth <login|status|logout>  Authenticate with GitHub for copilot-cli usage lookups
  usage                   Show your GitHub Copilot usage (requires 'auth login')
  budget [log|--open]     Show your Copilot budget or this year's raises
  version                 Show version information

Flags:
  -n, --dry-run           Show what would happen without making changes
  -f, --force             Overwrite files that differ from source (uninstall: remove them too)
  -t, --target <dir>      Target repository (default: current directory)
  -r, --ref <ref>         Git branch or tag to install from
  -s, --source <repo>     Source repository or absolute path (repo scope default: .nav-pilot/agentpakke.lock.json in this repo, else the config's source key, else navikt/copilot; --user never reads a declaration)
  -u, --user              Install to user scope — works across all repos (agents, skills & instructions only)
  --repo                  Install to this repository's .github/ (opposite of --user; skips the scope question)
  --type <type>           Artifact type for install (agent, skill, instruction, prompt)
  --all                   Install everything to --user or --repo without prompting
  --frozen                Install only what .nav-pilot/agentpakke.lock.json declares: never prompts, never moves the pin (install only)
  --apply                 Apply available updates (sync only)
  --updates <mode>        How a pinned agentpakke handles new stable releases: auto, ask or keep (sync only)
  --json                  Output results as JSON
  --tmux                  Compact one-line output for a tmux status bar (usage only)
  -F, --feature           Submit a feature request (feedback only)

Exit Codes:
  0   Success
  1   Error / Updates available (sync)
  2   Sync failed, or a launch with -- found nothing installed
  3   Frozen install refused (no declaration, no usable pin, another revision, or a partial install)

Run nav-pilot help <command> (or nav-pilot <command> --help) for a command's own flags.

Get started:
  nav-pilot                              # Interactive: install, upgrade, or launch your coding agent
  nav-pilot list                         # See the agentpakke and its items
  nav-pilot install nav-pilot            # Install everything to .github/
  nav-pilot install --user --all         # Install everything for every repo (user scope)
  nav-pilot install security-champion    # Install a single agent
  nav-pilot install nav-pilot --repo     # Install to this repo without being asked
  nav-pilot sync                         # Check for updates
  nav-pilot export opencode              # Export for OpenCode/oh-my-openagent
  nav-pilot install <name> --source navikt/x   # Install another team's agentpakke
  nav-pilot install <name> --source navikt/x --save-source   # ...and make it your default source
  nav-pilot validate --source navikt/x   # Check an agentpakke repo against the contract
  nav-pilot install nav-pilot --frozen --force    # CI: install exactly the pinned revision, or fail

After installing, run nav-pilot to start a session, or use @nav-pilot in GitHub Copilot Chat.

Launch flags (nav-pilot with no command; each overrides the config key for one run):
  --client <name>         Coding agent: copilot, opencode or pi
  --persona <name>        Which of the agentpakke's agents to start
  --model <id>            Model id
  --mode <mode>           default, plan or autopilot
  --effort <level>        Reasoning effort: none, low, medium, high, xhigh or max
  --context <tier>        default or long_context
  --payload-context <id>  Which of the agentpakke's pre-built payloads to launch, if it ships any
  --local-dispatch <lvl>  How hard to push work to the local model (alpha): off, conservative,
                          balanced or aggressive
  --log-level <level>     Copilot CLI log level: none, error, warning, info, debug, all or default
  --otel-log-level <lvl>  OpenTelemetry log level: none, error, warning (or warn), info, debug,
                          verbose or all
  --allow-all-tools       Let the agent run tools without asking (--no-allow-all-tools to turn off)
  --no-ask-user           Don't let the agent stop to ask questions (--ask-user to turn on)
  --no-auto-launch        Install or sync, but don't start the agent (--auto-launch to turn on)
  --project-dir <dir>     Directory the agent may read and write (default: current directory, not
                          the enclosing git root; the root's instructions stay readable)
  --cplt <flag>           Pass a flag to cplt for this session; repeat for more. A value goes
                          in the same argument: --cplt --allow-port=8080
  --client-arg <arg>      Pass one argument to the client and launch as usual, with the menu
                          and sync that -- skips; repeat for more. Goes after nav-pilot's own
                          client flags, so a client that takes the last value lets yours win
  --allow-clipboard       Let the agent use the macOS clipboard this session (cplt denies it
                          by default)
  --resume [id]           Resume a session in the client: Copilot CLI --resume, OpenCode --session
                          (it starts a new session if the id is unknown). With no id, Copilot
                          opens its own picker; OpenCode has no picker, so nav-pilot refuses
  --continue              Continue the last session (Copilot CLI and OpenCode --continue)
  --verbose               Say what the launch does: sandbox directory, client, agent and model; with install, list every item
  --sync                  Sync all scopes without asking, then launch (opt-in; nav-pilot -- … never syncs)
  -- <client-flags>       Launch now with these flags, passed to the client unchanged: no menu, no
                          nav-pilot prompt, no sync, with or without a terminal (nav-pilot -- -p "…").
                          Needs an install and cplt; exits 2 if nothing is installed.
                          In a terminal cplt still shows its own sandbox confirmation
`)
}

// run parses args and dispatches to the appropriate command.
// It returns an error instead of calling os.Exit, making it testable.
// requestedType is the artifact type the invocation asks for, "" when it is up
// to the installer to work out (a collection or agentpakke name).
func requestedType(command, installType string, positional []string) string {
	if command == "add" && len(positional) > 0 {
		return positional[0]
	}
	return installType
}

// userScopeAccepts reports whether ~/.copilot can hold the given type. An
// unknown home directory is not a reason to hide the question.
func userScopeAccepts(itemType string) bool {
	if itemType == "" {
		return true
	}
	u, err := ScopeUser()
	if err != nil {
		return true
	}
	return u.SupportsType(itemType)
}

// autoUpdateNudge tells an existing user who never set auto_update, once per
// machine, that new installs have it on and how to turn it on (#2781). It
// waits for a terminal, so hooks and CI do not use it up, and stays quiet for
// someone who already said No to "Upgrade now?".
func autoUpdateNudge(w io.Writer, cfg *Config) {
	if cfg == nil || cfg.AutoUpdate != nil || !isInteractive() {
		return
	}
	if _, err := os.Stat(updateDeclinedPath()); err == nil {
		return
	}
	if providerpkg.FirstTime("auto-update-default") {
		fmt.Fprintf(w, "%s nav-pilot can update itself. New installs have it on; to turn it on: %s\n",
			yellow("ℹ"), bold("nav-pilot config set auto_update true"))
	}
}

// confirmUpgrade asks "Upgrade now?". A variable so a test can see whether it
// was asked without a terminal.
var confirmUpgrade = func(title string) (bool, error) {
	var ok bool
	err := huh.NewConfirm().Title(title).Value(&ok).WithTheme(navTheme()).Run()
	return ok, err
}

// startupUpdateCheck warns about (or installs) a newer nav-pilot before the
// command runs. stop is true when the caller should return without running the
// command, which happens only when an update landed but the re-exec failed.
//
// An explicit `nav-pilot upgrade` does not come through here (run skips it): it
// calls doUpdate directly, so neither the quiet period nor the brew branch below
// applies to a user who asked for the update, and no prompt asks them again.
func startupUpdateCheck() (stop bool, err error) {
	fileCfg, _ := readConfig()
	// Before any release check: the hint is about the setting, not a release.
	if packageManager().Name == "" {
		autoUpdateNudge(os.Stderr, fileCfg)
	}

	// Self-check: warn if nav-pilot binary is outdated (fast, cached)
	assessment := assessStaleness(Version)
	recordFreshness("cli", "none", assessment)
	if Version == "dev" || assessment.LatestVersion == "" || !versionNewer(assessment.LatestVersion, Version) {
		return false, nil
	}
	// Say nothing about a release that is still inside the quiet period: it is
	// minutes old, and for a Homebrew install the formula does not even carry
	// it yet. See artifacts.ReleaseQuietPeriod.
	if releaseIsFresh(assessment.LatestVersion, time.Now()) {
		return false, nil
	}

	// A new install has no config yet but takes the new-install policy,
	// auto_update on, so it never meets "Upgrade now?" (#2781).
	autoUpdate := startedFresh || (fileCfg != nil && fileCfg.AutoUpdate != nil && *fileCfg.AutoUpdate)

	// Guard against re-exec loops: if we already re-exec'd once after an
	// auto-update in this process chain, don't attempt another update
	// even if the (possibly stale) cache still reports a newer version.
	alreadyReexeced := os.Getenv(reexecGuardEnv) == "1"

	// "Available" is said once per release (doctor says it every time); an
	// update that runs, fails or prompts is not gated.
	// Called only where the nudge prints, so a prompt does not use it up.
	newRelease := func() bool {
		return providerpkg.SeenChanged("update-available", assessment.LatestVersion) || providerpkg.Verbose
	}
	if mgr := packageManager(); mgr.Name != "" {
		if !newRelease() {
			return false, nil
		}
		// nav-pilot cannot replace a binary Homebrew or dpkg owns: doUpdate
		// declines, and every offer above it — the auto-update line, the upgrade
		// prompt, the "run nav-pilot upgrade" nudge — announced something that
		// was never going to happen. Say what will work instead, in one line.
		fmt.Fprintf(os.Stderr, "%s nav-pilot %s available (current: %s) — run %s\n",
			yellow("⚠"), assessment.LatestVersion, Version, bold(navPilotUpgradeCmd(mgr)))
	} else if autoUpdate && !alreadyReexeced && !autoUpdateBackingOff(time.Now()) {
		fmt.Fprintf(os.Stderr, "%s Auto-updating nav-pilot %s → %s...\n", yellow("ℹ"), Version, assessment.LatestVersion)
		// On stderr: this runs in front of another command, and that
		// command's stdout (a --json document) must stay its own.
		updated, _, err := doUpdate(os.Stderr, nil)
		if err != nil {
			// The command the user ran still runs, on the version they have.
			autoUpdateFailed(assessment.LatestVersion, err)
			return false, nil
		}
		if updated {
			if err := reexecSelf(); err != nil {
				fmt.Fprintf(os.Stderr, "%s Updated, but failed to re-execute automatically: %v\n", yellow("⚠"), err)
				fmt.Fprintln(os.Stderr, "Please re-run your command manually.")
				return true, nil
			}
		}
		// If updated == false, the binary was already up to date (e.g. the
		// cache was stale); fall through and run the command normally
		// instead of re-executing and looping.
	} else if !autoUpdate && isInteractive() && assessment.SkewDays > 7 && !markedWithin(updateDeclinedPath(), 24*time.Hour, time.Now()) {
		upgradeChoice, err := confirmUpgrade(fmt.Sprintf("nav-pilot %s is available (you are %d days behind). Upgrade now?", assessment.LatestVersion, assessment.SkewDays))
		if errors.Is(err, huh.ErrUserAborted) {
			// Ctrl-C stops nav-pilot, as it does at every other prompt.
			return true, cancelledError{nothingWritten: true}
		}
		if err == nil && !upgradeChoice {
			if p := updateDeclinedPath(); p != "" {
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				_ = os.WriteFile(p, []byte(assessment.LatestVersion+"\n"), 0o644)
			}
		}

		if err == nil && upgradeChoice {
			updated, _, err := doUpdate(os.Stderr, nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s Upgrade failed: %v\n  Running %s instead.\n\n", yellow("⚠"), err, Version)
				return false, nil
			}
			if updated {
				if err := reexecSelf(); err != nil {
					fmt.Fprintf(os.Stderr, "%s Updated, but failed to re-execute automatically: %v\n", yellow("⚠"), err)
					fmt.Fprintln(os.Stderr, "Please re-run your command manually.")
					return true, nil
				}
			}
		}
	} else if !autoUpdate {
		if !newRelease() {
			return false, nil
		}
		fmt.Fprintf(os.Stderr, "%s nav-pilot %s available (current: %s) — run %s to upgrade\n",
			yellow("⚠"), assessment.LatestVersion, Version, bold("nav-pilot upgrade"))
	} else {
		// autoUpdate is true, but either we already tried updating once in
		// this process chain and it didn't stick (e.g. stale cache), or an
		// auto-update failed within the backoff. Warn instead of retrying.
		fmt.Fprintf(os.Stderr, "%s nav-pilot %s still reported after a recent update attempt (current: %s) — run %s to retry\n",
			yellow("⚠"), assessment.LatestVersion, Version, bold("nav-pilot upgrade"))
	}
	return false, nil
}

// parsedOverrides is a test seam: it sees the launch flags once parsed, and a
// non-nil error stops run there.
var parsedOverrides = func(CLIOverrides) error { return nil }

func runWithStartup(args []string, startup func()) error {
	// Per run, not per process: a second run() in one process prints it again.
	notedProposals = map[string]bool{}
	armNudges, nudgesReady, wizardShown = false, nil, false
	// Main checked before telemetry wrote anything; tests enter here.
	startedFresh = startedFresh || noNavPilotState()
	providerpkg.Verbose, artifacts.LaunchNotices = false, false

	// --client=opencode reads as --client opencode. alpha keeps its own
	// parsing: decide and ask take free text.
	if len(args) == 0 || args[0] != "alpha" {
		args = splitFlagValues(args)
	}

	// Pre-scan: extract launch-override flags before command dispatch.
	// These apply to the interactive flow and --sync launch, not to subcommands.
	var cliOverrides CLIOverrides
	launchArgs := args
	if len(args) == 0 || args[0] == "--sync" || !isKnownCommand(args[0]) {
		var cleanArgs []string
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "--client":
				if i+1 >= len(args) {
					return fmt.Errorf("--client requires a value")
				}
				i++
				cliOverrides.Client = args[i]
			case "-s", "--source":
				// The pre-scan is the only place a launch-path --source is
				// parsed: the subcommand loop below never sees these args.
				// Without this case the flag was dropped on the floor, so a
				// first run with a custom pakke seeded and launched the
				// built-in default (#813).
				if i+1 >= len(args) {
					return fmt.Errorf("--source requires a value")
				}
				i++
				cliOverrides.Source = args[i]
				if err := validateSourceValue(cliOverrides.Source); err != nil {
					return err
				}
			case "--project-dir":
				if i+1 >= len(args) {
					return fmt.Errorf("--project-dir requires a value")
				}
				i++
				cliOverrides.ProjectDir = args[i]
			case "--persona":
				if i+1 >= len(args) {
					return fmt.Errorf("--persona requires a value")
				}
				i++
				cliOverrides.Persona = args[i]
			case "--agent":
				return fmt.Errorf("--agent is no longer a nav-pilot flag; use --client to choose the coding-agent CLI (copilot, opencode, pi), or --persona to pick which of the agentpakke's agents to launch")
			case "--model":
				if i+1 >= len(args) {
					return fmt.Errorf("--model requires a value")
				}
				i++
				cliOverrides.Model = args[i]
				if err := validateModelValue(cliOverrides.Model); err != nil {
					return err
				}
			case "--mode":
				if i+1 >= len(args) {
					return fmt.Errorf("--mode requires a value")
				}
				i++
				v := args[i]
				if !containsStr(validModes, v) {
					return fmt.Errorf("--mode %q is not valid (allowed: %s)", v, strings.Join(validModes, ", "))
				}
				cliOverrides.Mode = v
			case "--effort":
				if i+1 >= len(args) {
					return fmt.Errorf("--effort requires a value")
				}
				i++
				v := args[i]
				if !containsStr(validReasoningEffort, v) {
					return fmt.Errorf("--effort %q is not valid (allowed: %s)", v, strings.Join(validReasoningEffort, ", "))
				}
				cliOverrides.ReasoningEffort = v
			case "--context":
				if i+1 >= len(args) {
					return fmt.Errorf("--context requires a value")
				}
				i++
				v := args[i]
				if !containsStr(validContextTiers, v) {
					return fmt.Errorf("--context %q is not valid (allowed: %s)", v, strings.Join(validContextTiers, ", "))
				}
				cliOverrides.ContextTier = v
			case "--payload-context":
				// The agentpakke payload context (G3) — distinct from
				// --context above, which is Copilot's long-context tier.
				// Context ids are open-ended per the contract's
				// ignore-unknown rule, so the value is validated against the
				// manifest at launch, not against a fixed set here.
				if i+1 >= len(args) {
					return fmt.Errorf("--payload-context requires a value")
				}
				i++
				cliOverrides.PayloadContext = args[i]
			case "--log-level":
				if i+1 >= len(args) {
					return fmt.Errorf("--log-level requires a value")
				}
				i++
				v := args[i]
				if !containsStr(validLogLevels, v) {
					return fmt.Errorf("--log-level %q is not valid (allowed: %s)", v, strings.Join(validLogLevels, ", "))
				}
				cliOverrides.LogLevel = v
			case "--otel-log-level":
				if i+1 >= len(args) {
					return fmt.Errorf("--otel-log-level requires a value")
				}
				i++
				v := args[i]
				if !containsStr(validOtelLogLevels, v) {
					return fmt.Errorf("--otel-log-level %q is not valid (allowed: %s)", v, strings.Join(validOtelLogLevels, ", "))
				}
				cliOverrides.OtelLogLevel = v
			case "--local-dispatch":
				if i+1 >= len(args) {
					return fmt.Errorf("--local-dispatch requires a value")
				}
				i++
				v := args[i]
				if !containsStr(validLocalDispatch, v) {
					return fmt.Errorf("--local-dispatch %q is not valid (allowed: %s)", v, strings.Join(validLocalDispatch, ", "))
				}
				cliOverrides.LocalDispatch = v
			case "--allow-all-tools":
				t := true
				cliOverrides.AllowAllTools = &t
			case "--no-allow-all-tools":
				f := false
				cliOverrides.AllowAllTools = &f
			case "--ask-user":
				t := true
				cliOverrides.AskUser = &t
			case "--no-ask-user":
				f := false
				cliOverrides.AskUser = &f
			case "--no-sandbox":
				// Removed: still parsed so old scripts get a reason, not "unknown flag".
				return fmt.Errorf("--no-sandbox is gone: nav-pilot always runs clients inside cplt (the sandbox). Drop the flag; if cplt is missing, install it: %s", cpltInstallHint)
			case "--cplt":
				if i+1 >= len(args) {
					return fmt.Errorf("--cplt requires a value (a cplt flag, e.g. --cplt --allow-port=8080)")
				}
				i++
				if err := validateCpltArg(args[i]); err != nil {
					return err
				}
				// --cplt --pass-env FOO would leave FOO behind as an
				// "unknown command"; say where the value goes instead.
				if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !isKnownCommand(args[i+1]) {
					return fmt.Errorf("--cplt %s %s: put the value in the same argument, --cplt %s=%s", args[i], args[i+1], args[i], args[i+1])
				}
				// cplt refuses most switches given twice, so a repeat is dropped.
				if args[i] == "--allow-clipboard" {
					cliOverrides.AllowClipboard = true
				} else if !slices.Contains(cliOverrides.CpltArgs, args[i]) {
					cliOverrides.CpltArgs = append(cliOverrides.CpltArgs, args[i])
				}
			case "--client-arg":
				if i+1 >= len(args) {
					return fmt.Errorf("--client-arg requires a value (a client flag, e.g. --client-arg --allow-all-paths)")
				}
				i++
				if args[i] == "--" {
					return fmt.Errorf("--client-arg cannot be \"--\"; put client arguments after nav-pilot's own --")
				}
				// Kept in order and repeats kept: a flag and its value are
				// two --client-arg, and the client decides what a repeat means.
				cliOverrides.ClientArgs = append(cliOverrides.ClientArgs, args[i])
			case "--allow-clipboard":
				cliOverrides.AllowClipboard = true
			case "--verbose":
				providerpkg.Verbose = true
			case "--auto-launch":
				t := true
				cliOverrides.AutoLaunch = &t
			case "--no-auto-launch":
				f := false
				cliOverrides.AutoLaunch = &f
			case "--resume":
				if cliOverrides.Session.Resume {
					return fmt.Errorf("--resume given twice")
				}
				if cliOverrides.Session.Continue {
					return errResumeAndContinue
				}
				cliOverrides.Session.Resume = true
				id, ok := sessionIDArg(args, i)
				if ok {
					i++
					if id == "" {
						return fmt.Errorf("--resume= needs an id after =; leave out = to open the client's picker")
					}
				}
				cliOverrides.Session.ID = id
			case "--continue":
				if cliOverrides.Session.Continue {
					return fmt.Errorf("--continue given twice")
				}
				if cliOverrides.Session.Resume {
					return errResumeAndContinue
				}
				cliOverrides.Session.Continue = true
			case "--":
				cliOverrides.ExtraArgs = append(cliOverrides.ExtraArgs, args[i+1:]...)
				i = len(args) // consume the rest
			default:
				cleanArgs = append(cleanArgs, args[i])
			}
		}
		// A launch, not a command behind launch flags (nav-pilot --verbose sync).
		artifacts.LaunchNotices = len(cleanArgs) == 0 || cleanArgs[0] == "--sync" || !isKnownCommand(cleanArgs[0])
		// A launch flag in front of `config` used to vanish: nav-pilot
		// --model x config get model printed the file's model, not x.
		if len(cleanArgs) > 0 && cleanArgs[0] == "config" {
			for _, a := range args {
				if slices.Contains(launchFlags, a) {
					return fmt.Errorf("%s is a launch flag, and config does not launch: it shows and edits %s. Run nav-pilot config without %s", a, configPath(), a)
				}
			}
		}
		// Any other command does not launch either: refuse, never drop the flag.
		if s := cliOverrides.Session; (s.Resume || s.Continue) && len(cleanArgs) > 0 && cleanArgs[0] != "--sync" && isKnownCommand(cleanArgs[0]) {
			flag := "--resume"
			if s.Continue {
				flag = "--continue"
			}
			return fmt.Errorf("%s is a launch flag, and %s does not launch. Run nav-pilot %s without %s", flag, cleanArgs[0], cleanArgs[0], flag)
		}
		args = cleanArgs
	}
	if startup != nil {
		startup()
	}
	if cliOverrides.LocalDispatch != "" {
		local.SetDispatchLevel(cliOverrides.LocalDispatch)
	}

	// Checked here, before any sync or install: cplt would otherwise be handed
	// a directory that is not there, or a file.
	if d := cliOverrides.ProjectDir; d != "" {
		if fi, err := os.Stat(d); os.IsNotExist(err) {
			return fmt.Errorf("--project-dir %s: no such directory", d)
		} else if err != nil {
			return fmt.Errorf("--project-dir: %w", err)
		} else if !fi.IsDir() {
			return fmt.Errorf("--project-dir %s is not a directory", d)
		}
	}
	if err := parsedOverrides(cliOverrides); err != nil {
		return err
	}
	if cliOverrides.Client != "" && !containsStr(validProviderIDs, cliOverrides.Client) {
		return fmt.Errorf("--client %q is not valid (allowed: %s)", cliOverrides.Client, strings.Join(validProviderIDs, ", "))
	}

	// Client args after -- and no command: the caller said exactly what to
	// run, so nav-pilot asks nothing, terminal or not. Set before the update
	// check, which would otherwise offer an upgrade under a pty.
	explicitLaunch := len(args) == 0 && len(cliOverrides.ExtraArgs) > 0
	if explicitLaunch {
		prev := forceNonInteractive
		forceNonInteractive = true
		defer func() { forceNonInteractive = prev }()
	}

	// A session flag the client cannot take fails now, not after the update
	// check, a sync or a prompt. launchClient checks again for the client
	// that really starts (the menu may pick another).
	if s := cliOverrides.Session; s.Resume || s.Continue {
		if file, _, err := readConfigFile(); err == nil {
			r := resolve(file, cliOverrides)
			if _, err := sessionClientArgs(r.Client, r.Session, r.ExtraArgs); err != nil {
				return err
			}
		}
	}

	// upgrade is the update: checking first would offer (and, answered No,
	// still run) the same upgrade, and --dry-run would install before it
	// could check. doctor has its own update line.
	if len(launchArgs) == 0 || (launchArgs[0] != "upgrade" && launchArgs[0] != "update" && launchArgs[0] != "up" && launchArgs[0] != "doctor") {
		if stop, err := startupUpdateCheck(); stop || err != nil {
			return err
		}
	}

	if explicitLaunch {
		// No menu, no sync, no install: a benchmark or CI run must not
		// rewrite ~/.copilot. --sync stays opt-in (nav-pilot --sync -- …).
		if nothingInstalled(cmp.Or(cliOverrides.ProjectDir, ".")) {
			// Installing needs a yes, and --sync is not one: say what is.
			return &exitCode{code: 2, err: fmt.Errorf("nothing is installed, and a launch with client args after -- installs nothing. Install first: %s", bold("nav-pilot install --user --all --yes"))}
		}
		resolved, err := loadConfigForLaunch(cliOverrides)
		if err != nil {
			return err
		}
		return offerLaunchCopilot(resolved)
	}

	if len(args) < 1 {
		if isInteractive() {
			maybeSurveyHint(cliOverrides.Client)
			maybeClientNudge(cliOverrides.Client)
			armNudges = true
			err := runWithCommandTelemetry("startup", telemetryMode(), "auto", func() error {
				return cmdInteractive(cliOverrides)
			})
			// The session is over: the one calm moment to ask about a
			// survey. Only after a client really ran (not after Esc at a
			// menu, a declined launch or auto_launch = false), and not after
			// nav-pilot itself failed; a client's own exit code is still a
			// session that ended. News only when nothing else came up in
			// this run (claimSessionPrompt).
			if sessionEndedCalmly(err) && nudgesReady != nil && nudgesReady() {
				promptSurvey(sessionClient)
				showNews(sessionClient)
			}
			return err
		}
		if len(launchArgs) > 0 {
			// Flags for a launch, and nothing that can run one: printing the
			// usage page and exiting 0 read as if the launch had happened.
			// A bare trailing -- is in launchArgs too; the hint adds its own.
			try := "nav-pilot " + strings.Join(slices.DeleteFunc(slices.Clone(launchArgs), func(a string) bool { return a == "--" }), " ") + ` -- -p "…"`
			fmt.Fprintf(os.Stderr, "Not launching: no terminal. Run it in a terminal, or without one: %s\n", bold(try))
			return &exitCode{code: ExitError}
		}
		usage(os.Stderr)
		return nil
	}

	// Handle --sync flag: non-interactive sync-all + launch
	if args[0] == "--sync" {
		if err := firstRunSetup(cliOverrides.Source); err != nil {
			return err
		}
		if err := runWithCommandTelemetry("auto_sync", "non_interactive", "auto", func() error {
			return cmdSyncAuto(".", "", cliOverrides.Source, true, false)
		}); err != nil && err != errUpdatesAvailable {
			fmt.Fprintf(os.Stderr, "%s Sync failed: %v\n", yellow("⚠"), err)
		}
		resolved, cfgErr := loadConfigForLaunch(cliOverrides)
		if cfgErr != nil {
			return cfgErr
		}
		if !isInteractive() && !resolved.DashDash {
			fmt.Fprintf(os.Stderr, "%s Not launching: no terminal. To run a prompt, pass it after --: %s\n",
				dim("ℹ"), bold(`nav-pilot --sync -- -p "…"`))
			return nil
		}
		// Through the same decision function as every other launch path
		// (#472): calling launchClient directly here skipped decideLaunch,
		// so auto_launch = false was ignored and a missing cplt was not
		// reported the same way. offerLaunchCopilot records its own launch
		// telemetry, with the mode telemetryMode() resolves.
		return offerLaunchCopilot(resolved)
	}

	command := args[0]
	rest := args[1:]

	// Resolve short aliases to canonical command names.
	if canonical, ok := commandAliases[command]; ok {
		command = canonical
	}

	// upgrade and models take their own flags; see cmdUpgrade and cmdModels.
	if command == "upgrade" || command == "update" {
		return cmdUpgrade(command, rest)
	}
	// mcp parses its own flags (--client is a launch flag elsewhere).
	if command == "mcp" {
		return runWithCommandTelemetry("mcp", telemetryMode(), "none", func() error {
			return cmdMCP(rest)
		})
	}
	if command == "plugins" {
		if len(rest) == 1 && (rest[0] == "-h" || rest[0] == "--help") {
			printHelp(os.Stdout, "plugins")
			return nil
		}
		if len(rest) > 0 {
			return fmt.Errorf("usage: %s", providerpkg.OpenCodePluginsCommand)
		}
		return runWithCommandTelemetry("plugins", telemetryMode(), "none", func() error {
			return providerpkg.RunOpenCodePlugins("")
		})
	}
	if command == "models" {
		return runWithCommandTelemetry("models", telemetryMode(), "none", func() error {
			return cmdModels(rest, cliOverrides)
		})
	}

	var dryRun, force, apply, jsonOutput, listItems, featureRequest, userScope, repoScope, targetProvided, installAll, listInstalled, frozen, yes, saveSource, tmuxFormat, openFlag bool
	var targetDir, ref, sourceRepo, installType, updates string
	var positional []string

	targetDir = "."

	// `alpha local ask` takes a free-text question, and a question is not a
	// flag. Parsing it here would reject -p as unknown and, worse, would eat a
	// question that happens to begin with a dash. Everything after `ask` goes
	// through untouched, the same courtesy `--` gives the launch clients.
	// `alpha decide` likewise: a question, and flags of its own.
	// `alpha local setup` parses its own flags too (--endpoint, --model, --pull).
	if command == "alpha" && ((len(rest) >= 2 && rest[0] == "local" && (rest[1] == "ask" || rest[1] == "setup")) || (len(rest) >= 1 && rest[0] == "decide")) {
		return runWithCommandTelemetry(alphaCommand(rest), telemetryMode(), "none", func() error {
			return cmdAlpha(rest)
		})
	}

	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "-n", "--dry-run":
			dryRun = true
		case "--verbose":
			// The per-item list an install prints (#1962 F4).
			providerpkg.Verbose = true
		case "-f", "--force":
			force = true
		case "--apply":
			apply = true
		case "--json":
			jsonOutput = true
		case "--tmux":
			tmuxFormat = true
		case "--open":
			openFlag = true
		case "--items":
			listItems = true
		case "--installed":
			listInstalled = true
		case "--all":
			installAll = true
		case "--frozen":
			frozen = true
		case "--save-source":
			saveSource = true
		case "-F", "--feature":
			featureRequest = true
		case "-u", "--user":
			userScope = true
		case "--repo":
			repoScope = true
		case "-t", "--target":
			if i+1 >= len(rest) {
				return fmt.Errorf("--target requires a value")
			}
			i++
			targetDir = rest[i]
			targetProvided = true
		case "-r", "--ref":
			if i+1 >= len(rest) {
				return fmt.Errorf("--ref requires a value")
			}
			i++
			ref = rest[i]
		case "-s", "--source":
			if i+1 >= len(rest) {
				return fmt.Errorf("--source requires a value")
			}
			i++
			sourceRepo = rest[i]
			if err := validateSourceValue(sourceRepo); err != nil {
				return err
			}
		case "--type":
			if i+1 >= len(rest) {
				return fmt.Errorf("--type requires a value")
			}
			i++
			installType = rest[i]
		case "--updates":
			if i+1 >= len(rest) {
				return fmt.Errorf("--updates requires a value (auto, ask or keep)")
			}
			i++
			updates = rest[i]
		case "--yes":
			// Consent for an install without a terminal to ask in, and for an
			// uninstall without the question.
			if command == "install" || command == "uninstall" || command == "sync" {
				yes = true
				continue
			}
			// Consent for `alpha local init` and `purge`, which read it from
			// their own arguments. Everywhere else it is not a flag.
			if line := strings.Join(rest, " ") + " "; command != "alpha" || (!strings.HasPrefix(line, "local init ") && !strings.HasPrefix(line, "local purge ")) {
				return fmt.Errorf("unknown flag --yes")
			}
			positional = append(positional, rest[i])
		case "--advanced":
			// `config setup --advanced` adds the network question; cmdConfig
			// reads it from its arguments. Everywhere else it is not a flag.
			if command != "config" || len(positional) == 0 || positional[0] != "setup" {
				return fmt.Errorf("unknown flag --advanced")
			}
			positional = append(positional, rest[i])
		case "-h", "--help":
			if command == "alpha" {
				alphaHelp(os.Stdout, positional)
			} else {
				printHelp(os.Stdout, command)
			}
			return nil
		default:
			if rest[i] == "--" {
				return fmt.Errorf("'--' passes flags on to the client, so it only works when nav-pilot launches one, with no command: nav-pilot [launch flags] -- <client flags>")
			}
			if rest[i] == "-" {
				positional = append(positional, rest[i])
				continue
			}
			if strings.HasPrefix(rest[i], "-") {
				if hint := suggest(rest[i], knownFlags); hint != "" {
					return fmt.Errorf("unknown flag %s. Did you mean %s?", rest[i], hint)
				}
				if slices.Contains(launchFlags, rest[i]) {
					return fmt.Errorf("%s is a launch flag: use it with no command, as in nav-pilot %s <value>", rest[i], rest[i])
				}
				return fmt.Errorf("unknown flag %s. Run nav-pilot help %s for its flags", rest[i], command)
			}
			positional = append(positional, rest[i])
		}
	}

	// --frozen means "install exactly what this repository declares, or fail".
	// Every flag that reaches past the declaration contradicts it outright, so
	// it says so rather than quietly winning or quietly losing. These are usage
	// errors (exit 1): the invocation is wrong, the pin has proven nothing.
	if frozen {
		switch {
		case command != "install":
			return fmt.Errorf("--frozen is only supported for the install command")
		case userScope:
			return fmt.Errorf("--frozen and --user are mutually exclusive: user scope has no repository and never reads %s", agentpakke.DeclarationPath)
		case sourceRepo != "":
			return fmt.Errorf("--frozen and --source are mutually exclusive: --frozen installs the agentpakke %s declares", agentpakke.DeclarationPath)
		case ref != "":
			return fmt.Errorf("--frozen and --ref are mutually exclusive: --frozen installs the revision %s pins", agentpakke.DeclarationPath)
		case installType != "":
			return fmt.Errorf("--frozen and --type are mutually exclusive: an a-la-carte install is not what the declaration names")
		}
	}
	if userScope && targetProvided {
		return fmt.Errorf("--user and --target are mutually exclusive")
	}
	if repoScope && userScope {
		return fmt.Errorf("--repo and --user are mutually exclusive")
	}
	if repoScope && targetProvided {
		return fmt.Errorf("--repo and --target are mutually exclusive")
	}
	// Any explicit scope flag answers the repo-vs-user question up front.
	scopeProvided := userScope || repoScope || targetProvided

	// --source participates in the config precedence too, so a launch triggered
	// from a subcommand resolves the same source the command installed from.
	if sourceRepo != "" {
		cliOverrides.Source = sourceRepo
	}

	if abs, err := filepath.Abs(targetDir); err == nil {
		targetDir = abs
	}

	// A new install that starts with `nav-pilot install` gets the same
	// first-run defaults as a launch, so neither the scope question nor the
	// picker appears and the next launch does not open the wizard (#2781).
	// Explicit scope and selection flags still decide below.
	// A malformed command line writes nothing: its usage error comes first.
	// A command line that already said yes asks no question here either.
	if command == "install" && startedFresh && !jsonOutput && !dryRun && !frozen && len(positional) <= 1 {
		firstRunNoPrompt = yes || (installAll && scopeProvided)
		err := maybeRunFirstRunSetup(sourceRepo)
		firstRunNoPrompt = false
		if err != nil {
			return err
		}
	}

	// Build scope
	var scope *InstallScope
	if userScope {
		var err error
		scope, err = ScopeUser()
		if err != nil {
			return fmt.Errorf("resolving user home: %w", err)
		}
	} else {
		// For repo scope without explicit --target, resolve to git root
		// so commands work from any subdirectory.
		gitRoot := ""
		if !targetProvided {
			if gitRoot = findGitRoot(targetDir); gitRoot != "" {
				targetDir = gitRoot
			}
		}
		// An explicit `install <name>` (or `add <type> <name>`) without --user
		// or --target used to silently fill the repo's .github/. Ask the same
		// question the bare interactive flow asks. Only well-formed invocations
		// are prompted: `install` with no name has its own picker in
		// cmdInstallInteractive, and malformed ones must still report the usage
		// error rather than open a picker.
		wellFormed := (command == "install" && len(positional) == 1) ||
			(command == "add" && len(positional) >= 2)
		switch {
		// --frozen never prompts: a CI job has no one to answer, and the
		// declaration is a repository file, so repo scope is the only answer.
		case !(wellFormed && !scopeProvided && !jsonOutput && !dryRun && !frozen && isInteractive()):
			scope = ScopeRepo(targetDir)
		case gitRoot == "":
			// Outside a git repo the repo answer fails later on, so don't ask.
			var err error
			scope, err = ScopeUser()
			if err != nil {
				return fmt.Errorf("resolving user home: %w", err)
			}
		case !userScopeAccepts(requestedType(command, installType, positional)):
			// A type user scope cannot hold makes the user answer fail later.
			scope = ScopeRepo(targetDir)
		default:
			var err error
			scope, err = askInstallScope(targetDir)
			switch {
			case err != nil:
				// No usable terminal: keep the pre-prompt behaviour instead of
				// silently installing nothing.
				fmt.Fprintf(os.Stderr, "%s Could not ask where to install (%v) — using this repository. Pass %s or %s to choose.\n",
					yellow("⚠"), err, bold("--user"), bold("--repo"))
				scope = ScopeRepo(targetDir)
			case scope == nil:
				fmt.Println(dim("Cancelled."))
				return nil
			}
		}
	}

	// Reject --user/--repo for commands that don't support scoped installs
	if userScope || repoScope {
		flag := "--user"
		if repoScope {
			flag = "--repo"
		}
		switch command {
		case "install", "add", "ignore", "sync", "rollback", "doctor", "uninstall", "export", "list", "pakke":
			// These commands support --user and --repo
		default:
			return fmt.Errorf("%s is not supported for %q", flag, command)
		}
	}

	// Validate --type is only used with install (or hidden add alias)
	if installType != "" && command != "install" && command != "add" {
		return fmt.Errorf("--type is only supported for the install command")
	}

	switch command {
	case "install":
		installFrozen, installRef, installForce = frozen, ref, force
		// --all with a scope flag, and --frozen, are the documented ways to
		// install without being asked; --yes is the general one.
		installConsentGiven = yes || (installAll && scopeProvided) || frozen
		installConsentRequired = !installConsentGiven
		defer func() {
			installFrozen, installRef, installForce, installConsentRequired, installConsentGiven = false, "", false, false, false
		}()
		// One suppressor for the whole command, finalization included: every
		// dispatch below reaches installArtifact, and finishInstall prints
		// after the document is written.
		defer suppressHumanOutput(jsonOutput)()
		return runWithCommandTelemetry("install", telemetryMode(), scope.Name, func() error {
			// --source is for this install. It becomes the default for later
			// commands only when --save-source says so: a one-off install of
			// another team's pakke used to repoint every repo on the machine (#8).
			install := func(err error) error {
				return finishInstall(err, sourceRepo, dryRun, saveSource && installType == "")
			}
			// An explicit scope flag plus --all leaves nothing to pick: the
			// flag named the target and --all named the selection, so install
			// everything without a prompt. Without a scope flag the no-flag
			// interactive flow is unchanged, picker and all.
			if installAll && scopeProvided {
				return install(cmdInstallAll(scope, ref, sourceRepo, dryRun, force, jsonOutput, true))
			}
			if userScope && len(positional) == 0 {
				return install(cmdInstallAll(scope, ref, sourceRepo, dryRun, force, jsonOutput, false))
			}
			if len(positional) == 0 && frozen {
				// The declaration names a source, not a collection; the name
				// stays on the command line so the invocation itself says what
				// it expects to install.
				return fmt.Errorf("install --frozen requires a name — it will not open a picker. Run 'nav-pilot list' to see what %s ships", agentpakke.DeclarationPath)
			}
			if len(positional) == 0 {
				// No args: launch interactive flow if in a terminal
				if isInteractive() && !jsonOutput {
					// An explicit scope flag has already answered the
					// repo-vs-user question — that is what --repo's help
					// promises — so only an invocation that left it open
					// gets the scope picker (#820).
					var chosen *InstallScope
					if scopeProvided {
						chosen = scope
					}
					return install(cmdInstallInteractive(chosen, targetDir, ref, sourceRepo, force))
				}
				return fmt.Errorf("install requires a name. Run 'nav-pilot list' to see what is available")
			}
			if len(positional) > 1 {
				return fmt.Errorf("install takes one name. Did you mean: nav-pilot install %s --type %s", positional[1], positional[0])
			}
			return install(cmdInstallAuto(positional[0], installType, scope, ref, sourceRepo, dryRun, force, jsonOutput))
		})
	case "init":
		return runWithCommandTelemetry("init", telemetryMode(), scope.Name, func() error {
			return cmdInit(targetDir, dryRun, force)
		})
	case "export":
		if len(positional) == 0 {
			return fmt.Errorf("export requires a format.\n\nUsage: nav-pilot export <format>\n\nFormats: opencode")
		}
		if positional[0] == "opencode" && userScope && !jsonOutput {
			fmt.Fprintf(os.Stderr, "%s %s is deprecated. Personal opencode context is materialized automatically on launch and refreshed by %s.\n  Use %s to start opencode with Nav context, or %s to refresh it.\n  Use %s only to commit Nav context into a project repo.\n\n",
				yellow("⚠"), bold("export opencode --user"), bold("nav-pilot sync"),
				bold("nav-pilot --client opencode"), bold("nav-pilot sync"), bold("export opencode"))
		}
		return runWithCommandTelemetry("export", telemetryMode(), scope.Name, func() error {
			return cmdExport(positional[0], scope, ref, sourceRepo, dryRun, force, jsonOutput)
		})
	case "add":
		// Deprecated: hidden alias for backward compatibility
		if !jsonOutput {
			if len(positional) >= 2 {
				fmt.Fprintf(os.Stderr, "%s %s is deprecated. Use: %s\n\n",
					yellow("⚠"), bold("nav-pilot add"), bold(fmt.Sprintf("nav-pilot install %s --type %s", positional[1], positional[0])))
			} else {
				fmt.Fprintf(os.Stderr, "%s %s is deprecated. Use: %s\n\n",
					yellow("⚠"), bold("nav-pilot add"), bold("nav-pilot install <name>"))
			}
		}
		if len(positional) < 2 {
			return fmt.Errorf("add requires a type and name.\n\nUsage: nav-pilot add <type> <name>\n\nTypes: agent, skill, instruction, prompt\n\nExamples:\n  nav-pilot add agent security-champion\n  nav-pilot add skill postgresql-review")
		}
		defer suppressHumanOutput(jsonOutput)()
		return runWithCommandTelemetry("add", telemetryMode(), scope.Name, func() error {
			return cmdAdd(positional[0], positional[1], scope, ref, sourceRepo, dryRun, force, jsonOutput)
		})
	case "ignore":
		if len(positional) < 2 {
			return fmt.Errorf("ignore requires a type and name.\n\nUsage: nav-pilot ignore <type> <name> --user\n\nTypes: agent, skill, instruction\n\nExamples:\n  nav-pilot ignore instruction nextjs-aksel --user\n  nav-pilot ignore agent security-champion --user")
		}
		return runWithCommandTelemetry("ignore", telemetryMode(), scope.Name, func() error {
			return cmdIgnore(positional[0], positional[1], scope, jsonOutput)
		})
	case "sync":
		syncScope := "auto"
		if scopeProvided {
			syncScope = scope.Name
		}
		// The durable update choice is recorded before the sync it precedes, so
		// `sync --apply --updates auto` reads as one sentence: take new stable
		// releases from now on, this one included (#781). It is user scope only,
		// which is where every Tier 2 pin lives.
		if updates != "" {
			// cmdUpdateChoice always writes the user scope, so every other way of
			// naming a scope here is a request it cannot honour: --repo, --target,
			// and whatever names a scope next. Refusing on the resolved scope
			// covers them all, where refusing --repo alone let `--target /repo`
			// change the user's pinned package and then sync somewhere else.
			// Without a scope flag there is nothing to contradict — a bare sync
			// covers the user scope too — so that form acts on the pin.
			if scopeProvided && !scope.IsUser() {
				return fmt.Errorf(
					"--updates sets what happens to the agentpakke pinned in your user scope, and this names %s.\n\n"+
						"  Set it:  %s",
					bold(scope.Label()), bold("nav-pilot sync --user --updates "+updates))
			}
			if err := cmdUpdateChoice(updates, jsonOutput); err != nil {
				return err
			}
		}
		defer redirectHumanOutput(jsonOutput, os.Stderr)()
		// --dry-run is what sync does without --apply, and wins over it: a
		// command line that says both must not write.
		apply = apply && !dryRun
		syncAsk = apply && !yes
		defer func() { syncAsk = false }()
		return runWithCommandTelemetry("sync", telemetryMode(), syncScope, func() error {
			if scopeProvided {
				return cmdSync(scope, ref, sourceRepo, apply, jsonOutput)
			}
			return cmdSyncAuto(targetDir, ref, sourceRepo, apply, jsonOutput)
		})
	case "rollback":
		// User scope only, which is where every Tier 2 pin is recorded, so there
		// is no scope to pick and --repo has nothing to act on.
		if repoScope {
			return fmt.Errorf("--repo is not supported for %q: a Tier 2 revision is only ever pinned in user scope", command)
		}
		if len(positional) > 0 {
			return fmt.Errorf("rollback takes no arguments.\n\nUsage: nav-pilot rollback [--json]")
		}
		return runWithCommandTelemetry("rollback", telemetryMode(), "user", func() error {
			return cmdRollback(jsonOutput)
		})
	case "list":
		listScope := "none"
		if scopeProvided {
			listScope = scope.Name
		}
		return runWithCommandTelemetry("list", telemetryMode(), listScope, func() error {
			if listInstalled {
				if scopeProvided {
					return cmdListInstalledScoped(scope, false, jsonOutput)
				}
				return cmdListInstalledAuto(targetDir, jsonOutput)
			}
			return cmdList(scope, ref, sourceRepo, listItems, jsonOutput)
		})
	case "doctor":
		return runWithCommandTelemetry("doctor", telemetryMode(), "none", func() error {
			return cmdDoctor()
		})
	case "uninstall":
		uninstallAsk = !yes
		defer func() { uninstallAsk = false }()
		return runWithCommandTelemetry("uninstall", telemetryMode(), scope.Name, func() error {
			return cmdUninstall(scope, dryRun, force)
		})
	case "config":
		return runWithCommandTelemetry("config", telemetryMode(), "none", func() error {
			return cmdConfig(positional, force, jsonOutput)
		})
	case "validate":
		// Distinct from `nav-pilot config validate`, which checks the user's own
		// config: this validates a content repo against the agentpakke contract.
		if len(positional) > 0 {
			return fmt.Errorf("validate takes no arguments.\n\nUsage: nav-pilot validate [--source <repo>|<path>] [--ref <ref>]")
		}
		return runWithCommandTelemetry("validate", telemetryMode(), "none", func() error {
			return cmdValidate(ref, sourceRepo, jsonOutput)
		})
	case "pakke":
		switch {
		case jsonOutput && (len(positional) == 0 || positional[0] == "access"):
			return fmt.Errorf("nav-pilot pakke has no --json output")
		case len(positional) == 0:
			return runWithCommandTelemetry("pakke", telemetryMode(), scope.Name, func() error {
				return cmdPakkeStatus(scope, scopeProvided)
			})
		case len(positional) == 1 && positional[0] == "access" && dryRun:
			// It records an answer, and a flag it accepted and ignored would
			// record it anyway.
			return fmt.Errorf("pakke access has no --dry-run: it records your answer, and nav-pilot pakke shows the state without asking")
		case len(positional) == 1 && positional[0] == "access":
			return runWithCommandTelemetry("pakke-access", telemetryMode(), scope.Name, func() error {
				return cmdPakkeAccess(scope, scopeProvided)
			})
		case len(positional) != 1 || positional[0] != "bump-base":
			return fmt.Errorf("usage: nav-pilot pakke [access]\n       nav-pilot pakke bump-base [--target <dir>]")
		}
		// It writes the lock, and a flag it accepted and ignored would write it
		// anyway. git diff undoes a bump.
		if userScope || repoScope {
			return fmt.Errorf("pakke bump-base takes no --user or --repo: it works on the pakke repository --target names")
		}
		if dryRun {
			return fmt.Errorf("pakke bump-base has no --dry-run: it writes %s, and git diff shows and undoes the change", agentpakke.DeclarationPath)
		}
		return runWithCommandTelemetry("pakke-bump-base", telemetryMode(), "none", func() error {
			return cmdPakkeBumpBase(targetDir)
		})
	case "env":
		return runWithCommandTelemetry("env", telemetryMode(), "none", cmdEnv)
	case "survey":
		// Anything that is not exactly `preview <id>` is a usage error, never
		// the live survey: a typo must not open a form that sends answers.
		preview := len(positional) == 2 && positional[0] == "preview"
		if len(positional) > 0 && (!preview || jsonOutput) {
			return fmt.Errorf("usage: nav-pilot survey [--json]\n       nav-pilot survey preview <id>")
		}
		return norwegian(runWithCommandTelemetry("survey", telemetryMode(), "none", func() error {
			if preview {
				return cmdSurveyPreview(positional[1])
			}
			return cmdSurvey(jsonOutput)
		}))
	case "news":
		return norwegian(runWithCommandTelemetry("news", telemetryMode(), "none", func() error {
			return cmdNews(jsonOutput)
		}))
	case "feedback":
		return runWithCommandTelemetry("feedback", telemetryMode(), "none", func() error {
			return cmdFeedback(targetDir, featureRequest)
		})
	case "alpha":
		return runWithCommandTelemetry(alphaCommand(positional), telemetryMode(), "none", func() error {
			return cmdAlpha(positional)
		})
	case "auth":
		return runWithCommandTelemetry("auth", telemetryMode(), "none", func() error {
			return cmdAuth(positional, jsonOutput)
		})
	case "usage":
		return norwegian(runWithCommandTelemetry("usage", telemetryMode(), "none", func() error {
			return cmdUsage(jsonOutput, tmuxFormat)
		}))
	case "budget":
		return norwegian(runWithCommandTelemetry("budget", telemetryMode(), "none", func() error {
			return cmdBudget(positional, openFlag)
		}))
	case "version", "--version", "-v":
		if jsonOutput {
			return outputJSON(map[string]string{"version": Version, "commit": buildInfo.Commit, "built": buildInfo.BuildDate})
		}
		fmt.Printf("nav-pilot %s (commit: %s, built: %s)\n", Version, buildInfo.Commit, buildInfo.BuildDate)
		return nil
	case "-h", "--help", "help":
		if len(positional) > 0 {
			name := positional[0]
			if canonical, ok := commandAliases[name]; ok {
				name = canonical
			}
			if name == "update" {
				name = "upgrade" // the deprecated name
			}
			if name == "alpha" {
				alphaHelp(os.Stdout, positional[1:])
				return nil
			}
			printHelp(os.Stdout, name)
			return nil
		}
		usage(os.Stdout)
		return nil
	default:
		// A flag the launch pre-scan did not know lands here as the command.
		if strings.HasPrefix(command, "-") {
			if hint := suggest(command, launchFlags); hint != "" {
				return fmt.Errorf("unknown flag %s. Did you mean %s?", command, hint)
			}
			return fmt.Errorf("unknown flag %s. Run nav-pilot --help for the flags", command)
		}
		if levenshtein(command, "launch") <= 2 {
			return fmt.Errorf("there is no launch command: nav-pilot with no command launches the client")
		}
		if containsStr(validProviderIDs, command) {
			return fmt.Errorf("unknown command: %s. Did you mean nav-pilot --client %s?", command, command)
		}
		if hint := suggest(command, dispatchedCommands); hint != "" {
			if hint == "update" {
				hint = "upgrade" // update is the deprecated name
			}
			return fmt.Errorf("unknown command: %s. Did you mean %s?\nRun nav-pilot --help for usage", command, hint)
		}
		return fmt.Errorf("unknown command: %s. Run nav-pilot --help for usage", command)
	}
}

// sessionEndedCalmly reports whether a client ran and ended on its own: with
// no error or its own exit code, but not interrupted (Ctrl-C, SIGTERM:
// signalled, or the shell's 130 and 143 for them), which means stop.
func sessionEndedCalmly(err error) bool {
	if sessionClient == "" {
		return false
	}
	if err == nil {
		return true
	}
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		return false
	}
	if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return false
	}
	code := exitErr.ExitCode()
	return code != 130 && code != 143
}

// reexecGuardEnv marks a process as having already attempted a self re-exec
// after an auto-update, preventing infinite update/re-exec loops if the
// staleness cache still reports a newer version afterward (e.g. due to a
// stale cache entry or a race with a concurrent release check).
const reexecGuardEnv = "NAV_PILOT_REEXEC_GUARD"

// reexecSelf replaces the current process with a fresh invocation of the
// (now updated) binary, carrying the loop guard forward. Returns an error
// if the executable path cannot be determined or exec fails, instead of
// silently falling through as the previous implementation did.
func reexecSelf() error {
	fmt.Fprintln(os.Stderr, "Upgrade successful! Re-executing command...")
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("cannot determine binary path: %w", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return fmt.Errorf("cannot resolve binary path: %w", err)
	}
	env := append(os.Environ(), reexecGuardEnv+"=1")
	if startedFresh {
		// Everything nav-pilot state now holds, this run wrote.
		found, _ := navPilotState()
		env = append(env, freshStateEnv+"="+strings.Join(found, "\n"))
	}
	if err := syscall.Exec(exe, os.Args, env); err != nil {
		return fmt.Errorf("exec failed: %w", err)
	}
	// syscall.Exec only returns on error; unreachable on success.
	return nil
}

func Main(info BuildInfo) {
	// Before telemetry writes its device id and spool.
	startedFresh = freshAfterReexec()
	applyE2ESeams(&info)
	Version = info.Version
	telemetrypkg.SetDevOptIn(os.Getenv("NAV_PILOT_TELEMETRY_DEV") == "1")
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		runHookCommand(os.Args[2:], os.Stdin, os.Stdout)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == telemetrySendCommand {
		telemetrypkg.SendSpool(Version)
		return
	}
	buildInfo = info
	providerpkg.SetVersion(info.Version)
	agentpakke.SetVersion(info.Version)
	// Client versions are asked once per installed binary, not per launch.
	providerpkg.VersionCacheFile = stateMarker("client-versions.json")
	// A launch reads a remote source from the checkout the last launch
	// fetched, and fetches the next one while the session runs.
	if d := stateMarker("sources"); d != "" {
		source.CacheDir = d
	}
	providerpkg.FetchLatestVersion = func() (string, string, error) {
		// In front of every command, at most once a day: a GitHub that is slow
		// to answer must not hold up the command for long.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return fetchLatestVersion(ctx)
	}

	// --version and --help answer at once: no config, rtk probe, or telemetry.
	quick := isQuickCommand(os.Args[1:])
	var closeSupervision func()
	startup := func() {
		if !quick {
			closeSupervision = providerpkg.PrepareCpltSupervision()
			initMainProbes(info)
		}
		// The first-run wizard prints the notice below its own header.
		if !firstRunWizardAhead(os.Args[1:]) {
			maybeTelemetryNotice()
		}
		local.OnLoopGuard = countLocalTrip
	}
	exitCode := exitCodeFor(runWithStartup(os.Args[1:], startup))
	if closeSupervision != nil {
		closeSupervision()
	}

	recordHookEvents()
	// Telemetry goes to the spool and does not wait for the network.
	flushTelemetry(telemetry)
	if exitCode != 0 {
		os.Exit(exitCode)
	}
}

func initMainProbes(info BuildInfo) {
	// Before any provider is consulted: the model picker and every launch path
	// ask local.IsLocal, and it must already know whether local dispatch is on.
	applyLocalConfig()
	rtkStatus := "false"
	if isRtkInstalled() {
		rtkStatus = "true"
	}
	tel, err := initTelemetry(context.Background(), info.Version, rtkStatus)
	if err != nil {
		debugLog("telemetry disabled: %v", err)
	}
	telemetry = tel
	providerpkg.SetTelemetry(tel)
	providerpkg.OpenCodeNavNames = navItemNames
	for _, p := range allProviders() {
		telemetry.RecordClientAvailable(p.ID(), p.Available())
	}
}

// isQuickCommand reports whether the command line only asks for the version
// or the help text.
func isQuickCommand(args []string) bool {
	return len(args) > 0 && slices.Contains([]string{"--version", "-v", "version", "--help", "-h", "help"}, args[0])
}

// firstRunWizardAhead reports a run that is certain to open the first-run
// wizard: a bare nav-pilot, a terminal, and no config file yet. Anything with
// arguments may dispatch elsewhere (nav-pilot --verbose sync, nav-pilot --
// -p …), so it gets the notice up front rather than a prediction that can
// drift from run's parse.
func firstRunWizardAhead(args []string) bool {
	if len(args) > 0 {
		return false
	}
	if !isInteractive() {
		return false
	}
	_, err := os.Stat(configPath())
	return errors.Is(err, os.ErrNotExist)
}

// maybeTelemetryNotice says once per machine, the first time there is someone
// to read it, that telemetry is on and how to turn it off. On stderr: it is
// not the output of the command that was run.
func maybeTelemetryNotice() {
	if !telemetryEnabled() || !isInteractive() || !providerpkg.FirstTime("telemetry-notice") {
		return
	}
	fmt.Fprintf(os.Stderr, "%s nav-pilot sends pseudonymous usage metrics (no content; navikt repo names included), and turns on Copilot's and opencode's own telemetry for sessions it starts.\n  Turn off: DO_NOT_TRACK=1 or NAV_PILOT_TELEMETRY_ENABLED=false.\n\n", dim("ℹ"))
}

// exitCodeFor maps a run error to an exit code.
// ExitErrors from child processes are propagated transparently (no extra printing).
// Known sentinel errors use fixed codes. Everything else prints a red error line.
func exitCodeFor(err error) int {
	if err == nil {
		return ExitSuccess
	}
	if err == errUpdatesAvailable {
		return ExitUpdatesAvailable
	}
	if err == errSyncFailed {
		return ExitSyncFailed
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		// A child killed by a signal has no exit code (ExitCode is -1, which
		// os.Exit turns into 255); report it the way a shell does, 128+n.
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal())
		}
		return exitErr.ExitCode()
	}
	var cancelled cancelledError
	if errors.As(err, &cancelled) {
		fmt.Fprintln(os.Stderr, dim(cancelled.Error()))
		return 130
	}
	prefix := "Error:"
	if errors.Is(err, providerpkg.ErrCpltSupervisorVersion) {
		err = norwegianError{providerpkg.ErrCpltSupervisorVersion}
	}
	if errors.As(err, new(norwegianError)) {
		prefix = "Feil:"
	}
	var ec *exitCode
	if errors.As(err, &ec) {
		if ec.err != nil {
			fmt.Fprintf(os.Stderr, "\n%s %v\n", red(prefix), ec.err)
		}
		return ec.code
	}
	if isFrozenRefusal(err) {
		fmt.Fprintf(os.Stderr, "\n%s %v\n", red("Frozen:"), err)
		return ExitFrozen
	}
	fmt.Fprintf(os.Stderr, "\n%s %v\n", red(prefix), err)
	return ExitError
}

// norwegianError marks an error from a command that speaks Norwegian (usage,
// survey, news), so exitCodeFor prefixes it «Feil:», not "Error:" (#1297).
type norwegianError struct{ error }

func (e norwegianError) Unwrap() error { return e.error }

func norwegian(err error) error {
	if err == nil {
		return nil
	}
	return norwegianError{err}
}

// nothingInstalled reports whether neither the user scope nor this
// repository has an install (a pinned agentpakke counts: it lives in the
// user scope's state).
func nothingInstalled(dir string) bool {
	if s, err := ScopeUser(); err == nil {
		if st, err := readScopedState(s); err != nil || st != nil {
			return false
		}
	}
	if root := findGitRoot(dir); root != "" {
		if st, err := readScopedState(ScopeRepo(root)); err != nil || st != nil {
			return false
		}
	}
	return true
}

// validateCpltArg refuses the --cplt values that break the launch: --agent
// picks the client nav-pilot already chose, "--" would hand the rest of
// cplt's argument vector to the client, and nav-pilot sets --project-dir,
// --yes and --no-audit itself, which cplt refuses twice.
func validateCpltArg(v string) error {
	switch {
	case v == "--":
		return fmt.Errorf("--cplt cannot be \"--\"; put client flags after nav-pilot's own --")
	case v == "--agent" || strings.HasPrefix(v, "--agent="):
		return fmt.Errorf("--cplt cannot set --agent; use --client to choose the client")
	case v == "-d" || v == "--project-dir" || strings.HasPrefix(v, "-d=") || strings.HasPrefix(v, "--project-dir="):
		return fmt.Errorf("--cplt cannot set --project-dir; use nav-pilot's own --project-dir")
	case v == "-y" || v == "--yes" || v == "--no-audit":
		return fmt.Errorf("--cplt cannot set %s; nav-pilot sets it when the launch needs it", v)
	case providerpkg.IsCpltSupervisorFlag(v):
		//lint:ignore ST1005 This is the complete message printed by the CLI.
		return norwegianError{errors.New("Du kan ikke sette --supervisor-fd med --cplt. Nav-pilot styrer dette flagget.")}
	case !strings.HasPrefix(v, "-"):
		return fmt.Errorf("--cplt %q is not a flag; values go in the same argument, e.g. --cplt --allow-port=8080", v)
	}
	return nil
}
