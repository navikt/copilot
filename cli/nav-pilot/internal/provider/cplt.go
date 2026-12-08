package provider

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
	"github.com/navikt/copilot/cli/nav-pilot/internal/telemetry"
)

// cpltLaunch describes how to launch a coding-agent client inside the cplt
// kernel-level sandbox via `cplt --agent <agent> -- <agentArgs>`.
//
// All clients (copilot, opencode, pi, …) are launched through cplt so the agent
// runs sandboxed and consistently — it can read/write project files but cannot
// reach SSH keys, cloud credentials, or other secrets.
type cpltLaunch struct {
	// agent is the cplt --agent value selecting which agent to sandbox
	// (e.g. "copilot", "opencode", "pi").
	agent string
	// noAudit emits cplt's --no-audit ahead of "--agent", as the reference
	// launcher does (grillmester.py line 663). Set by staged Tier 2 launches
	// only; false for every legacy launch, which keeps their argument vectors
	// byte-identical (golden_launch_test.go, cplt_test.go).
	noAudit bool
	// cpltArgs are cplt-level flags placed between "--agent <agent>" and the
	// "--" separator (e.g. --allow-read, --pass-env). Empty for every legacy
	// launch, which keeps their argument vectors byte-identical
	// (golden_launch_test.go, cplt_test.go).
	cpltArgs []string
	// pakke is the agentpakke a staged launch runs, "" for a legacy launch.
	pakke string
	// openCodeAgent is the opencode agent a staged launch starts in, for
	// [openCodeSessionEnv].
	openCodeAgent string
	// agentArgs are forwarded to the agent process after the "--" separator.
	agentArgs []string
	// projectDir is the user's --project-dir, or "" for the working
	// directory. launchViaCplt always passes one; see [cpltProjectDir].
	projectDir string
	// skillsDir is the materialized skills root for this launch, or "" when
	// nav-pilot materialized no skills for this client. Non-empty, it is
	// exported as NAV_PILOT_SKILLS_DIR and passed through the sandbox with
	// --pass-env, so a skill can find the scripts it ships (#858).
	//
	// Every cpltLaunch literal must set it, empty or not: skills_dir_test.go
	// fails on one that does not, so a launch path added later cannot skip the
	// variable by omission.
	skillsDir string
	// env is the process environment. nil inherits the parent environment.
	env []string
	// displayName is the user-facing client name for launch/log messages.
	displayName string
	// messageSuffix is appended to the "Launching …" line (e.g. nav-context summary).
	messageSuffix string
	// sessionFlags are ResolvedConfig.CpltFlags: --allow-clipboard and --cplt
	// for this session only, placed last before the "--".
	sessionFlags []string
	// banner replaces "<displayName> via cplt sandbox<messageSuffix>" in the
	// --verbose "Launching …" line.
	banner string
	// launchConfig is a Tier 1 opencode launch's additions to
	// OPENCODE_CONFIG_CONTENT, for [applyOpenCodeProviderPolicy].
	launchConfig map[string]any
	// proposal is cpltProposalFlags, computed once by launchViaCplt so the
	// managed file gets exactly the hosts the flags carry. Nil: compute.
	proposal []string
}

// cpltArgv is the argument vector launchViaCplt passes to cplt:
//
//	[--no-audit] --agent <agent> [cpltArgs...] [--pass-env NAV_PILOT_SKILLS_DIR] [--allow-private-domain <host>...] -- [agentArgs...]
//
// With noAudit false, no cpltArgs, no skillsDir and no approved proposal it is
// byte-identical to what every legacy launch produced before Tier 2 staging
// existed.
func cpltArgv(spec cpltLaunch) []string {
	var args []string
	if spec.noAudit {
		args = append(args, "--no-audit")
	}
	args = append(args, "--agent", spec.agent)
	args = append(args, spec.cpltArgs...)
	if spec.skillsDir != "" {
		args = append(args, "--pass-env", SkillsDirEnv)
	}
	// Seam one of two for an approved sandbox proposal (#858). Here rather than
	// at each cpltLaunch call site: every launch is assembled by this
	// function, so a new one cannot forget it.
	proposal := spec.proposal
	if proposal == nil {
		proposal = cpltProposalFlags()
	}
	args = append(args, proposal...)
	args = append(args, cpltDefaultFlags(append(slices.Clone(args), spec.sessionFlags...))...)
	args = append(args, spec.sessionFlags...)
	args = append(args, "--")
	return append(args, spec.agentArgs...)
}

// FleetGatewayHosts are the private domains nav-pilot gives every cplt launch:
// Nav's fleet-gateway resolves to private addresses over naisdevice. nav-pilot
// supplies Nav's sandbox defaults, cplt does not (navikt/cplt#1091). Constants
// on purpose: nothing a repository, config or agent writes can add a host.
var FleetGatewayHosts = []string{"fleet-gateway.intern.nav.no", "fleet-gateway.intern.dev.nav.no"}

// cpltPrivateDomainFloor is the first cplt release with --allow-private-domain
// (navikt/cplt 61cec3b, release 2026.04.30-130904-61cec3b).
const cpltPrivateDomainFloor = "2026.04.30-130904"

// FleetGatewayActive reports whether launches pass [FleetGatewayHosts]: only
// a parsed stamp at or past the floor, or exactly "cplt 0.0.0" (a dev build of
// current source). Anything else — no cplt, garbled or empty output, "cplt
// dev", a format nav-pilot does not know — is no, so cplt never meets a flag
// it may reject.
func FleetGatewayActive() bool {
	out, err := probeCpltVersion()
	if err != nil {
		return false
	}
	if first, _, _ := strings.Cut(out, "\n"); strings.TrimSpace(first) == "cplt 0.0.0" {
		return true
	}
	stamp := cpltStamp(out)
	return stamp != "" && stamp >= cpltPrivateDomainFloor
}

// CpltUpgradeHint is the command that upgrades cplt, for doctor.
func CpltUpgradeHint() string { return cpltUpgradeHint() }

// cpltDefaultFlags is a var so golden launch-vector tests can leave it out
// without a cplt binary; the provider TestMain does.
var cpltDefaultFlags = fleetGatewayFlags

// cpltManagedConfig is a var so launch tests run without writing a home.
var cpltManagedConfig = CpltManagedConfig

// proposalPrivateHosts is the --allow-private-domain values in flags.
func proposalPrivateHosts(flags []string) []string {
	var hosts []string
	for i := 0; i+1 < len(flags); i++ {
		if flags[i] == "--allow-private-domain" {
			hosts = append(hosts, flags[i+1])
		}
	}
	return hosts
}

// fleetGatewayFlags is --allow-private-domain for each [FleetGatewayHosts]
// entry not already in args, which holds the user's own --cplt flags too.
// Skipped, not refused, unless [FleetGatewayActive]: a default must not stop
// a launch that worked before.
func fleetGatewayFlags(args []string) []string {
	if !FleetGatewayActive() {
		return nil
	}
	have := map[string]bool{}
	for i, a := range args {
		if a == "--allow-private-domain" && i+1 < len(args) {
			have[args[i+1]] = true
		} else if host, ok := strings.CutPrefix(a, "--allow-private-domain="); ok {
			have[host] = true
		}
	}
	var flags []string
	// Hosts of servers NAV_PILOT_DEV_MCP turned on in this launch; cplt
	// matches subdomains too, an accepted dev-only risk the warning names.
	for _, host := range append(slices.Clone(FleetGatewayHosts), devMCPEnabled...) {
		if !have[host] {
			have[host] = true
			flags = append(flags, "--allow-private-domain", host)
		}
	}
	return flags
}

// cpltFlagFloor is the first cplt release (date-time stamp) that knows a flag
// nav-pilot passes without probing first. Flags missing here are older than
// every release that still matters; flags nav-pilot only adds after its own
// probe (--deny-env, --allow-write-state) need no entry. Add one when a launch
// starts passing a newer flag unconditionally (#2069).
var cpltFlagFloor = map[string]string{
	"--allow-socket":    "2026.07.03-205915", // navikt/cplt#108, release 2026.07.03-205915-2798b06
	"--allow-clipboard": "2026.09.04-194301", // navikt/cplt#337, release 2026.09.04-194301-d59230a
}

// cpltPreStampPattern is what the 22 releases before navikt/cplt 90b9ae7
// (2026-04-13) printed: "cplt 0.1.0" (clap's default, Cargo.toml 0.1.0 until
// 58c9894) or a date-only "cplt 2026.04.11-48aedfc" (ed1c219..90b9ae7). Both
// are older than every floor. "cplt 0.0.0", a plain cargo build today, does
// not match and launches.
var cpltPreStampPattern = regexp.MustCompile(`^cplt (0\.1\.0|\d{4}\.\d{2}\.\d{2}-[0-9a-f]{7,40})$`)

// cpltPreStampVersion returns the version of a pre-stamp release, or "".
func cpltPreStampVersion(out string) string {
	first, _, _ := strings.Cut(out, "\n")
	m := cpltPreStampPattern.FindStringSubmatch(strings.TrimSpace(first))
	if m == nil {
		return ""
	}
	return m[1]
}

// checkCpltFlagFloor stops a launch whose cplt is too old for a flag in args,
// instead of letting cplt fail with a clap error. A cplt whose version cannot
// be read (a dev or local build) launches as before.
func checkCpltFlagFloor(args []string) error {
	var flag, floor string
	for _, a := range args {
		if a == "--" {
			break
		}
		// --flag=value is how --cplt passes a value through (cli/cli.go).
		name, _, _ := strings.Cut(a, "=")
		if f, ok := cpltFlagFloor[name]; ok && f > floor {
			flag, floor = name, f
		}
	}
	if floor == "" {
		return nil
	}
	out, err := probeCpltVersion()
	if err != nil {
		return nil
	}
	stamp := cpltStamp(out)
	if stamp == "" {
		stamp = cpltPreStampVersion(out)
	}
	if stamp == "" || stamp >= floor {
		return nil
	}
	return fmt.Errorf("cplt %s is too old for %s (needs %s or newer). Update cplt: %s",
		stamp, flag, floor, domain.Bold(cpltUpgradeHint()))
}

// withCpltConfirmation prefixes cplt's --yes when no terminal can answer the
// launch confirmation cplt asks before it starts an agent. Without it cplt
// stops with "No TTY available for confirmation. Use --yes for non-interactive
// runs." and exits 1, so every launch from a script, a pipe or a dispatched
// task died before the agent ran. Detected rather than flagged: nav-pilot
// already decides interactivity by looking at stdin everywhere it matters, and
// a flag would make the supported path opt-in to something the process can see
// for itself — while everyone who did not pass it kept the hard error.
//
// --yes and nothing else. It skips the prompt and changes nothing else: cplt
// still prints the sandbox configuration summary, in its own words, "for
// auditability", and every restriction — the gh guard, the git guard, the
// filesystem and network policy — is untouched. The reference launcher splices
// --yes and --quiet together (grillmester.py line 879), and nav-pilot's own
// version probe copies that pair, but --quiet is wrong here: it suppresses the
// post-session change audit (`cplt --help` under --no-audit: "The report is
// also suppressed under --quiet") along with the configuration summary, and a
// launch nobody is watching is the one whose audit is worth the most.
//
// Pure, and takes the terminal state rather than reading it, so a test can pin
// both vectors — and so the interactive one stays exactly what it is today.
func withCpltConfirmation(args []string, tty bool) []string {
	if tty {
		return args
	}
	return append([]string{"--yes"}, args...)
}

// withCpltAllowLocalhost names the local loop guard's port to cplt.
//
// cplt blocks localhost outbound by default — SSRF to whatever else the
// developer is running — so a local session, whose whole prompt path is a
// 127.0.0.1 hop to the guard, only worked because the user had turned on
// `sandbox.allow_localhost_any`. That is a machine-wide relaxation, and cplt's
// strict preset supersedes it outright (forced egress cannot coexist with an
// unrestricted localhost), which would have left `nav-pilot local` and strict
// mutually exclusive.
//
// One named port is both narrower than the toggle and compatible with strict:
// cplt emits the carve-out for explicit `--allow-localhost` ports outside its
// `if !proxy_forced` block on macOS (src/sandbox_profile.rs) and adds a
// port-scoped Landlock rule without disabling net-connect restriction on Linux
// (src/sandbox_landlock.rs). Only `allow_localhost_any` turns that restriction
// off, and this is not that.
//
// Passed on every local launch, not only under strict: the flag is what makes
// the hop legal in the first place, so a user who never touched the toggle gets
// a working local session too.
func withCpltAllowLocalhost(args []string, port int) []string {
	if port <= 0 {
		return args
	}
	return append([]string{"--allow-localhost", strconv.Itoa(port)}, args...)
}

// cpltProjectDir is the absolute directory every launch hands cplt as
// --project-dir: the user's --project-dir if given, else the working directory.
//
// Always explicit. Left to itself, cplt widens a working directory inside a
// git repository to the repository root, so a session started from a
// subfolder that is not a repository of its own — a monorepo package, a
// scratch workspace under a checkout — could read and write its siblings.
// nav-pilot's promise is the working directory, and this makes cplt keep it.
// The wider scope is still one step away: start from the repository root, or
// pass --project-dir.
//
// No check for $HOME or / here: cplt refuses both itself ("too broad"), and an
// explicit --project-dir makes sure that refusal is reached.
func cpltProjectDir(explicit string) (string, error) {
	if explicit == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("could not read the working directory to scope the cplt sandbox: %w", err)
		}
		return wd, nil
	}
	return filepath.Abs(explicit)
}

// repoInstructionPaths are the entries at a repository root that the clients
// read instructions, agents and skills from: .github (copilot-instructions.md,
// instructions/, agents/, skills/, hooks/), .nav-pilot (the pin and the
// agentpakke manifest), .opencode and opencode.json(c) for opencode, and the
// AGENTS.md family that copilot, opencode and pi look for at the root.
var repoInstructionPaths = []string{
	".github", ".nav-pilot", ".opencode",
	"AGENTS.md", "CLAUDE.md", "GEMINI.md", "opencode.json", "opencode.jsonc",
}

// repoInstructionReads returns the repository-level instruction paths a
// sandbox scoped to dir cannot see: those at the root of the git repository
// dir sits in, when dir is a subfolder of it. Empty when dir is the
// repository root or is in no repository.
//
// Only real files and directories are granted. A symlink is skipped: the
// checkout decides where it points, and a grant that follows it would let a
// branch hand the sandbox read access to anything the user can read. A
// repository rooted at $HOME gets nothing, because <home>/.nav-pilot is
// nav-pilot's own state directory, not a repository's.
func repoInstructionReads(dir string) (root string, paths []string) {
	root = source.FindGitRoot(dir)
	if root == "" || filepath.Clean(root) == filepath.Clean(dir) {
		return "", nil
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(home) == filepath.Clean(root) {
		return "", nil
	}
	for _, name := range repoInstructionPaths {
		p := filepath.Join(root, name)
		if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink == 0 {
			paths = append(paths, p)
		}
	}
	return root, paths
}

// withCpltProjectDir prefixes cplt's --project-dir, resolved by
// [cpltProjectDir], and says once what the sandbox covers.
//
// Scoping to a subfolder of a repository (#969) put the repository's own
// instructions outside the sandbox: copilot got "Operation not permitted" on
// <root>/.github/copilot-instructions.md, the file nav-pilot had just
// installed. Writes stay scoped to the directory; the instruction paths at the
// root are granted read-only with --allow-read.
func withCpltProjectDir(args []string, explicit string) ([]string, error) {
	dir, err := cpltProjectDir(explicit)
	if err != nil {
		return nil, err
	}
	pre := []string{"--project-dir", dir}
	root, reads := repoInstructionReads(dir)
	for _, p := range reads {
		pre = append(pre, "--allow-read", p)
	}
	printSandboxScope(dir, root, reads)
	return append(pre, args...), nil
}

// printSandboxScope prints the sandbox's write scope, and the repository
// instructions it may read outside it, on stderr.
//
// The plain case, the directory the user is in, is what they expect and is
// said only with --verbose. A subfolder of a repository is not: the sandbox
// writes there, and reads the repository's instructions from its root.
func printSandboxScope(dir, root string, reads []string) {
	if len(reads) == 0 {
		if Verbose {
			fmt.Fprintf(os.Stderr, "%s Sandbox: %s\n", domain.Dim("ℹ"), dir)
		}
		return
	}
	names := make([]string, len(reads))
	for i, p := range reads {
		names[i] = filepath.Base(p)
	}
	line := fmt.Sprintf("%s (reads repo instructions from %s: %s)", dir, root, strings.Join(names, ", "))
	if SeenChanged("sandbox-scope", line) || Verbose {
		fmt.Fprintf(os.Stderr, "%s Sandbox: %s\n", domain.Dim("ℹ"), line)
	}
}

// ErrCpltMissing is the error every launch without cplt fails with:
// nav-pilot never runs a client outside the sandbox.
func ErrCpltMissing(client string) error {
	return fmt.Errorf("cplt not found in PATH: nav-pilot launches clients inside the cplt sandbox; install cplt to launch %s: %s",
		client, domain.Bold(domain.CpltInstallHint(domain.PkgForInstall())))
}

// launchViaCplt runs the given client agent inside the cplt sandbox, wiring
// stdio to the current process. cplt is required: if it is not found on PATH the
// launch fails with guidance instead of falling back to an unsandboxed binary.
func launchViaCplt(spec cpltLaunch) error {
	cliPath, cliName := FindCopilotCLI()
	if cliPath == "" || cliName != "cplt" {
		telemetryRecorder.RecordLaunchError(spec.agent, "client_not_found", "na")
		return ErrCpltMissing(spec.displayName)
	}
	var checked checkedCplt
	if supervision != nil {
		var err error
		checked, err = checkCpltSupervision(cliPath)
		if err != nil {
			return err
		}
	}
	// Every cplt launch on a terminal marks the autonomy notice as seen, so
	// someone who starts on OpenCode or pi and later switches to Copilot is
	// not told Copilot "now" runs on its own. Copilot prints it before this.
	if IsTerminal(os.Stdin) {
		FirstTime("autonomy-notice")
	}
	spec.env = withSkillsDirEnv(spec.env, spec.skillsDir)
	// The flags stay even with the managed file: cplt may still refuse the
	// file (a passwd home nav-pilot cannot see, e.g. CGO-less LDAP lookups),
	// and the lists union, so a duplicate costs nothing.
	spec.proposal = append([]string{}, cpltProposalFlags()...)
	// An inherited value may name another set's file: drop it on every path.
	spec.env = slices.DeleteFunc(spec.env, func(e string) bool { return strings.HasPrefix(e, CpltManagedEnv+"=") })
	if path, _ := cpltManagedConfig(proposalPrivateHosts(spec.proposal)); path != "" {
		spec.env, _ = telemetry.SetEnvValue(spec.env, CpltManagedEnv, path)
	}
	args, err := withCpltProjectDir(withCpltConfirmation(cpltArgv(spec), IsTerminal(os.Stdin)), spec.projectDir)
	if err != nil {
		return err
	}
	// Before the recommended notice, so a blocked cplt prints one line.
	if err := checkCpltFlagFloor(args); err != nil {
		return err
	}
	warnCpltRecommended(spec.agent)

	if Verbose {
		banner := spec.banner
		if banner == "" {
			banner = domain.Bold(spec.displayName) + " via " + domain.Bold("cplt sandbox") + spec.messageSuffix
		}
		fmt.Printf("Launching %s...\n\n", banner)
		printCpltSessionFlags(spec.sessionFlags)
	}

	if supervision != nil && checked.path == "" {
		fmt.Fprintln(os.Stderr, cpltSupervisorWarning())
	}
	cmd := exec.Command(cliPath, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = spec.env

	if checked.path != "" {
		err = checked.start(cmd, supervision.reader)
		if err == nil {
			err = cmd.Wait()
		}
	} else {
		err = cmd.Run()
	}
	if err != nil {
		var exitErr *exec.ExitError
		// ErrCpltChanged is complete on its own and the CLI prints it.
		if !errors.As(err, &exitErr) && !errors.Is(err, ErrCpltChanged) {
			fmt.Fprintf(os.Stderr, "%s Could not launch %s via cplt: %v\n", domain.Yellow("⚠"), spec.displayName, err)
		}
		if kind := classifyLaunchError(err); kind != "" {
			telemetryRecorder.RecordLaunchError(spec.agent, kind, exitGroup(err))
		}
		return err
	}
	return nil
}

// classifyLaunchError maps a launch error to a normalized error_type label for
// nav_pilot_launch_error_total. "" means do not record this at all.
//
// The distinction that matters: did the client start? cmd.Run returns an
// *exec.ExitError whenever the launched client exits non-zero, and that
// includes a developer pressing Ctrl-C. Classifying every ExitError as
// launch_failed made a counter described as "client launch failures" mostly a
// count of normal session endings, so the panel measured how much people used
// the tool and called it a failure rate.
//
// A signalled exit is the developer quitting, which is not an event worth a
// data point at all. Any other non-zero exit is the client failing after it
// started, which is worth knowing and is not a launch failure either — the real
// launch failure is the one where nothing ever ran.
func classifyLaunchError(err error) string {
	if err == nil {
		return ""
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return ""
		}
		// 128+n is how a shell reports a signalled child, and some clients pass
		// their own child's status through that way rather than being signalled
		// themselves. 130 is SIGINT, 143 is SIGTERM.
		if code := exitErr.ExitCode(); code == 130 || code == 143 {
			return ""
		}
		return "client_exit"
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "client_not_found"
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return "client_not_found"
	}
	return "unknown"
}

// exitGroup maps how a launched client ended to a bounded label for
// launch_error's exit_group and opencode's shutdown_type. Only the exit codes
// with a shared meaning get their own value, so no path or message leaks in.
func exitGroup(err error) string {
	if err == nil {
		return "routine"
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return "start_failed"
	}
	if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return "signal"
	}
	switch code := exitErr.ExitCode(); code {
	case 1, 2, 126, 127:
		return fmt.Sprintf("exit_%d", code)
	case 130, 143:
		return "signal"
	}
	return "exit_other"
}
