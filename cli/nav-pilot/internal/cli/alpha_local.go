package cli

// `nav-pilot alpha local` — running a model on the developer's own machine.
//
// Under `alpha` because it is not the supported path and should not read as
// one. Every command here is inert for a developer who has not run init: the
// group provisions and enables, and until it has, [local.IsLocal] answers false
// everywhere and no other command behaves differently.
//
// The commands split along what each one costs. init spends an afternoon
// of bandwidth and says so first. start loads the weights and blocks until the
// server has answered a real completion, because a port bind proves nothing.
// status spends one probe. models and use read the cached manifest and the
// disk. stop and off spend nothing.
//
// Raising the wired-memory limit is the one privileged action in the
// neighbourhood. init and start run it through sudo, and only after saying so
// and, for start, asking; without a terminal to ask on they print the command
// instead. A launch's autostart never runs it.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/huh"

	"github.com/navikt/copilot/cli/nav-pilot/internal/local"
	providerpkg "github.com/navikt/copilot/cli/nav-pilot/internal/provider"
)

// envDownloadGB is roughly what the Python environment costs to fetch: a
// managed 3.12 interpreter plus the mlx and mlx-lm wheels. Approximate on
// purpose — it is stated so a developer can decide whether to start this on a
// hotel connection, and the weights beside it are twenty times larger.
const envDownloadGB = 1

// alphaUsage goes to stdout when asked for (help, --help) and to stderr when a
// bare `nav-pilot alpha` gets it in place of a command.
func alphaUsage(w io.Writer) {
	fmt.Fprint(w, `nav-pilot alpha: features that are not supported yet

Usage:
  nav-pilot alpha local <command>
  nav-pilot alpha decide "<question>" --options a,b   (see: nav-pilot alpha decide --help)

Local inference. Run a model on this machine instead of sending prompts to a
hosted one. Off until you run init, and invisible everywhere until then.

  init      Set it all up: environment, weights, memory limit, and a running server.
            Asks before it downloads or runs sudo; --yes answers for a script
  start     Start the server and wait until it answers a real completion
  restart   Stop the server and start one on local_model, the config key use sets
  stop      Stop the server
  status    Model, health, resident memory, the wired-memory limit, the log and what it has done
  models    The local models on offer: size, context, downloaded, running, and which is in use
  use       Pick the model the server loads: use <key|model-id>
  ask       Put one question straight to the local model: ask -p "..." (or pipe stdin)
  on        Turn dispatch back on after off. Dispatch is nav-pilot handing
            sessions or tasks to the local model. Downloads nothing
  off       Stop dispatching: sessions go to the hosted model; the weights stay on disk
  purge     Remove the environment and the chosen model's weights, after showing what and how big (--yes deletes, --all: every model's)
  setup     Use a server you run yourself (Ollama, llama-server, LM Studio): finds it, picks a model,
            fixes Ollama's context, checks it and saves it. Asks first; without a terminal:
            --pull, --fix-context, --yes (save), --endpoint <url>, --model <id>
  doctor    Check your own server (local_endpoint): tool calls, logprobs, context, time to first token

Your own server instead (Linux, Ollama, llama-server; unsupported, unmeasured):
  nav-pilot alpha local setup                       guided: finds a running server and sets it up
  nav-pilot config set local_endpoint http://127.0.0.1:11434/v1
  nav-pilot config set local_endpoint_model qwen3.6:35b
  nav-pilot alpha local init                        checks it and turns it on; downloads nothing

Switching model:
  nav-pilot alpha local models                      what is offered, and which is in use
  nav-pilot alpha local use <key>                   pick one (sets local_model)
  nav-pilot alpha local init                        download its weights, then start

The list refreshes on init and start, and on first use; not on every command.

Run nav-pilot alpha local <command> --help for a command's own flags.
`)
}

// localCommands is every alpha local subcommand cmdAlpha dispatches.
var localCommands = []string{"init", "start", "restart", "stop", "status", "models", "use", "ask", "on", "off", "purge", "doctor", "setup"}

// cmdAlpha dispatches the alpha groups. There is one.
func cmdAlpha(args []string) error {
	if len(args) == 0 {
		alphaUsage(os.Stderr)
		return nil
	}
	if args[0] == "help" {
		alphaUsage(os.Stdout)
		return nil
	}
	if args[0] == "decide" {
		return cmdDecide(args[1:])
	}
	if args[0] != "local" {
		return fmt.Errorf("unknown alpha group: %s. Usage: %s", args[0], bold("nav-pilot alpha help"))
	}
	sub := ""
	if len(args) > 1 {
		sub = args[1]
	}
	// ask and setup reach here with their flags unparsed, so --help too.
	if _, ok := localHelp[sub]; ok && wantsHelp(sub, args[2:]) {
		alphaHelp(os.Stdout, args)
		return nil
	}
	switch sub {
	case "init":
		return cmdLocalInit(args[2:])
	case "start":
		return cmdLocalStart()
	case "stop":
		return cmdLocalStop()
	case "restart":
		return cmdLocalRestart()
	case "status":
		return cmdLocalStatus()
	case "models":
		return cmdLocalModels()
	case "use":
		return cmdLocalUse(args[2:])
	case "on":
		return cmdLocalOn()
	case "off":
		return cmdLocalOff()
	case "ask":
		return cmdLocalAsk(args[2:])
	case "purge":
		return cmdLocalPurge(args[1:])
	case "doctor":
		return cmdLocalDoctor()
	case "setup":
		return cmdLocalSetup(args[2:])
	case "":
		alphaUsage(os.Stderr)
		return nil
	case "help":
		alphaUsage(os.Stdout)
		return nil
	default:
		if hint := suggest(sub, localCommands); hint != "" {
			return fmt.Errorf("unknown command: nav-pilot alpha local %s. Did you mean %s?", sub, hint)
		}
		return fmt.Errorf("unknown command: nav-pilot alpha local %s. Usage: %s", sub, bold("nav-pilot alpha help"))
	}
}

// resolveLocalManifest is the manifest lookup, a var so tests get the manifest
// without a fetch from raw.githubusercontent.com — [local.Cached] is the same
// resolution minus the network. #830.
var resolveLocalManifest = local.Resolve

// activeManifest resolves the served manifest and installs it as the one the
// predicates answer from. Only init and start call it: they act on the
// manifest, so they should have the freshest one. status and off answer
// questions about this machine and read [local.Active] instead, so neither
// waits on a network. The resolve error is advisory — it says which
// fallback was used — so it is printed and the manifest is used anyway. A nil
// manifest is the only fatal case, and it means the copy built into this binary
// is broken.
func activeManifest() (*local.Manifest, error) {
	m, src, err := resolveLocalManifest()
	if m == nil {
		return nil, err
	}
	local.SetActive(m)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s %v\n", yellow("⚠"), err)
	} else if src != local.SourceNetwork {
		fmt.Fprintf(os.Stderr, "%s Using the %s local-model manifest.\n", dim("ℹ"), src)
	}
	return m, nil
}

// printWithheld names the manifest entries this binary does not offer, with
// why: an entry that needs a newer nav-pilot, or one whose min_nav_pilot could
// not be read. Only models prints it, under its table: it used to print on
// every status, start and init, twice in init, whether or not anyone wanted
// that model.
func printWithheld(out io.Writer, m *local.Manifest) {
	for _, w := range m.Withheld {
		fmt.Fprintf(out, "  %s %s\n", yellow("⚠"), wrapIndent(w.Reason, "    ", 76))
	}
}

// withheldReason is why local_model is withheld, or "" when it is not.
func withheldReason(m *local.Manifest, configured string) string {
	if w, ok := m.WithheldEntry(configured); ok {
		return w.Reason
	}
	return ""
}

// localModel picks the model these commands act on: the configured one when it
// is a manifest entry, otherwise the manifest's default. Lookup rather than
// IsLocal — this runs before anything is enabled, which is exactly when init
// needs to read the manifest.
func localModel(m *local.Manifest) (local.Model, error) {
	entry, configured, why, err := localSelection(m)
	if why != "" {
		fmt.Fprintf(os.Stderr, "%s local_model is %s, %s. Using the default %s instead.%s\n",
			yellow("⚠"), bold(configured), why, bold(entry.Model), pickOne(why))
		if reason := withheldReason(m, configured); reason != "" {
			fmt.Fprintf(os.Stderr, "  %s\n", wrapIndent(reason, "  ", 76))
		}
	}
	nudge(local.ReplacedNotice(m))
	return entry, err
}

const whyNotOffered = "which this manifest does not offer"

// pickOne names the fix for a local_model the manifest dropped, which
// otherwise warns on every run.
func pickOne(why string) string {
	if why != whyNotOffered {
		return ""
	}
	return " Pick one to silence this: " + bold("nav-pilot alpha local use <key>")
}

// stderrIsTerminal is a var so tests can be the developer at a terminal.
var stderrIsTerminal = func() bool { return providerpkg.IsTerminal(os.Stderr) }

// nudge shows a manifest nudge ([local.ReplacedNotice], [local.PinnedAdvisory])
// once per distinct line, on stderr, and only when someone is there to read
// it: a line marked seen while piped into a script would never reach a person.
// Called by start, status and models; never by launches or `alpha decide`.
func nudge(line string) {
	if line == "" || !stderrIsTerminal() || !nudgeOnce(line) {
		return
	}
	fmt.Fprintf(os.Stderr, "%s %s\n", dim("ℹ"), wrapIndent(line, "  ", 78))
}

// nudgeOnce reports whether line has not been shown on this machine, and marks
// it shown: a SeenChanged marker per line, plus the legacy list for nudges
// shown before the marker existed.
func nudgeOnce(line string) bool {
	sum := sha256.Sum256([]byte(line))
	return line != "" && !local.ShownBefore(line) && providerpkg.SeenChanged("local-nudge-"+hex.EncodeToString(sum[:8]), "")
}

// localSelection is localModel without the printing, for the commands that
// show the choice rather than act on it: the entry a start would load, the
// configured local_model ("" when unset), and why that one was passed over (""
// when it was used or nothing is configured).
func localSelection(m *local.Manifest) (entry local.Model, configured, why string, err error) {
	if cfg, err := readConfig(); err == nil && cfg != nil && cfg.LocalModel != nil {
		configured = strings.TrimSpace(*cfg.LocalModel)
		local.SetSelectedModel(configured)
	}
	entry, ok := local.Chosen(m)
	if !ok {
		// Unreachable: Parse refuses a manifest without exactly one default.
		return local.Model{}, configured, "", errors.New("the local-model manifest names no default model")
	}
	if configured == "" || entry.Model == configured || local.ReplacedNotice(m) != "" {
		return entry, configured, "", nil
	}
	// Withheld for this version: the callers print the reason beside this.
	if _, ok := m.WithheldEntry(configured); ok {
		return entry, configured, "which needs a newer nav-pilot", nil
	}
	return entry, configured, whyNotOffered, nil
}

// ─── init ────────────────────────────────────────────────────────────────────

func cmdLocalInit(args []string) error {
	ctx := context.Background()
	yes := slices.Contains(args, "--yes")
	if _, _, set, _ := configuredEndpoint(); set {
		return endpointInit()
	}
	m, err := activeManifest()
	if err != nil {
		return err
	}
	model, err := localModel(m)
	if err != nil {
		return err
	}

	// Before anything is downloaded: a machine that cannot run the model must
	// not spend an afternoon of bandwidth finding out.
	wired, err := checkWiredLimit(model)
	if err != nil {
		return err
	}

	present, err := local.WeightsPresent(model.Model, model.Revision)
	if err != nil {
		return err
	}
	download := envDownloadGB
	if !present {
		download += model.WeightsGB
	}
	// A model on its own runtime needs that environment too; the shared one
	// is still provisioned, since the weights download runs from it.
	envReady := local.Installed() && local.RuntimeInstalled(model)
	if model.Runtime != "" && !local.RuntimeInstalled(model) {
		download += envDownloadGB
	}
	if present && envReady {
		download = 0
	}

	// Without a terminal nobody can say no, so init refuses rather than
	// spending the download and a sudo on a script's behalf. --yes is the
	// script saying yes. The refusal comes before the plan: a script's
	// stdout gets nothing, and its log ends on the one line that matters.
	// The plan prints when init actually runs, with --yes or in a terminal.
	//
	// The kernel's answer, not the file mode's. isInteractive reads
	// os.ModeCharDevice, which is set for /dev/null too — so a scripted init
	// put its question to /dev/null, got an error back, printed "Cancelled" and
	// exited 0.
	consent := initConsent(download, wired)
	if consent != "" && !yes && !providerpkg.IsTerminal(os.Stdin) {
		return &exitCode{code: 2, err: fmt.Errorf("init would %s. Run it in a terminal, or pass --yes", consent)}
	}

	fmt.Printf("%s  %s\n\n", bold("nav-pilot alpha local init"), dim("(alpha, unsupported)"))
	fmt.Printf("  Model    %s\n", bold(model.Name))
	fmt.Printf("           %s\n", dim(model.Model))
	if model.Role != "" {
		fmt.Printf("  For      %s\n", model.Role)
	}
	if model.Expect != "" {
		fmt.Printf("  Expect   %s\n", wrapIndent(model.Expect, "           ", 78))
	}
	fmt.Printf("  Needs    %d GB RAM, a %d GB wired-memory limit (this machine has %d GB)\n",
		model.MinRAMGB, wired.RequiredGB, wired.MachineRAMGB)
	if !wired.Sufficient {
		fmt.Printf("           Needs sudo once to raise the wired-memory limit to %d GB (resets at reboot).\n", wired.RequiredGB)
	}

	switch {
	case present && envReady:
		fmt.Printf("\n  %s Environment and weights are already here. Nothing to download.\n", green("✓"))
	case present:
		fmt.Printf("\n  %s Weights are already here. Download: about %d GB (the Python environment).\n",
			green("✓"), download)
	default:
		fmt.Printf("\n  %s Download: about %d GB (%d GB of weights plus the Python environment).\n",
			yellow("⚠"), download, model.WeightsGB)
		fmt.Printf("    %s\n", dim("The weights need huggingface.co, cas-server.xethub.hf.co and transfer.xethub.hf.co."))
		fmt.Printf("    %s\n", dim("Behind a TLS-inspecting proxy the first works and the other two hang at 0%."))
	}
	fmt.Println()

	// Said before the confirmation, and before 26 GB is spent, because on the
	// default client this is the whole shape of what the developer is buying.
	// It used to print after the download and after local inference was already
	// enabled, which told people what they had only once they had it.
	//
	// The client is reported, not set. Writing it looks like automation and is a
	// trap: config validation requires an opencode model in provider/model form,
	// so setting the client on a config whose model is a bare cloud id makes
	// every launch fail validation until someone edits the file by hand. The
	// launch converts bare ids on its own, so nothing needs writing here.
	if cfg, err := readConfig(); err == nil && cfg != nil && cfg.Client != nil && *cfg.Client == "copilot" {
		fmt.Printf("  %s\n", bold("Your client is the Copilot CLI, which has no sub-agent dispatch:"))
		fmt.Printf("    %s\n", dim("a local session runs entirely on the local model, or not at all."))
		fmt.Printf("    %s\n", dim("The Copilot CLI takes one model provider per process, so a cloud"))
		fmt.Printf("    %s\n", dim("main agent cannot hand scoped tasks to a local worker there."))
		fmt.Printf("  %s\n", dim("For a cloud agent with a local worker, switch clients first:"))
		fmt.Printf("    %s\n\n", dim("nav-pilot config set client opencode"))
	}

	// Said before the confirmation, not after it, and before anything is
	// downloaded. Collecting more than usual during an alpha is defensible only
	// if the developer is told what "more" means while they can still decline.
	fmt.Printf("  %s\n", bold("While this is alpha we measure it more closely than the rest of nav-pilot:"))
	fmt.Printf("    %s\n", dim("how many tasks each session hands to the local model, including none"))
	fmt.Printf("    %s\n", dim("which local model, how long it took to start, and when the server hangs"))
	fmt.Printf("  %s\n", dim("Never your prompts, your code, your file names or the model's output."))
	fmt.Printf("  %s\n", dim("DO_NOT_TRACK=1 turns all of it off, local included, as does"))
	fmt.Printf("  %s\n\n", dim("NAV_PILOT_TELEMETRY_ENABLED=false if you would rather set it per tool."))

	// A terminal here: the refusal above has already handled a script.
	if consent != "" && !yes {
		if err := confirmDownload(download, func() (bool, error) {
			var proceed bool
			err := huh.NewConfirm().
				Title(strings.ToUpper(consent[:1]) + consent[1:] + "?").
				Value(&proceed).
				WithTheme(navTheme()).
				Run()
			return proceed, err
		}); err != nil {
			return err
		}
	}

	fmt.Printf("%s Provisioning the Python environment…\n", dim("→"))
	if err := local.SupportedPlatform(); err != nil {
		return err
	}
	if err := local.EnsureEnv(ctx); err != nil {
		return err
	}
	if err := local.EnsureRuntime(ctx, model); err != nil {
		return err
	}
	fmt.Printf("%s Environment ready.\n", green("✓"))

	if present {
		fmt.Printf("%s Weights already on disk. Nothing downloaded.\n", green("✓"))
	} else {
		fmt.Printf("%s Downloading weights…\n", dim("→"))
		if err := local.DownloadWeights(ctx, model.Model, model.Revision, progressLine); err != nil {
			fmt.Println()
			return err
		}
		fmt.Printf("\r%s\r%s Weights downloaded (about %d GB).\n", strings.Repeat(" ", 78), green("✓"), model.WeightsGB)
	}

	if err := enableLocal(); err != nil {
		return err
	}
	fmt.Printf("%s Local inference enabled.\n\n", green("✓"))

	// Setup is one command or it is not automated. The rest of this used to be a
	// list of four more for the developer to paste, which is a worse experience
	// than it looks: each one is a place to stop, and the sysctl in particular
	// arrived after a 25 GB download with no explanation of why it was needed.
	//
	// Everything below is announced as it happens rather than done silently, and
	// every part of it is reversible with `alpha local off` or `purge`.
	if !wired.Sufficient {
		fmt.Printf("%s Raising the wired-memory limit to %d GB (sudo; it resets at reboot)…\n",
			dim("→"), wired.RequiredGB)
		if err := raiseWiredLimit(ctx, wired); err != nil {
			return err
		}
		fmt.Printf("%s Wired-memory limit raised.\n", green("✓"))
	}

	fmt.Printf("%s Starting the server (measured starts have been under a minute)…\n", dim("→"))
	if err := cmdLocalStart(); err != nil {
		return err
	}
	// start left a server on another model running and said so. "Ready"
	// under that would be about a model nothing serves.
	if running := runningModel(); running != "" && running != model.Model {
		fmt.Println()
		return nil
	}

	// "the local worker" is only true on a client that has one. On the Copilot
	// CLI the session either runs on the local model or does not, and telling
	// that developer about a worker is the promise this whole change exists to
	// stop making.
	ready := "Ready. Run nav-pilot in a repository and it will use the local worker."
	if cfg, err := readConfig(); err == nil && cfg != nil && cfg.Client != nil && *cfg.Client == "copilot" {
		ready = "Ready. Run nav-pilot with a local model to put the whole session on it."
	}
	fmt.Printf("\n  %s\n", bold(ready))
	fmt.Printf("  %s\n\n", dim("nav-pilot alpha local status  ·  nav-pilot alpha local off  ·  nav-pilot alpha local purge"))
	return nil
}

// initConsent is what init is about to do that needs a yes: the download, the
// sudo, both, or "" for neither.
func initConsent(downloadGB int, wired local.WiredLimit) string {
	var parts []string
	if downloadGB > 0 {
		parts = append(parts, fmt.Sprintf("download about %d GB", downloadGB))
	}
	if !wired.Sufficient {
		parts = append(parts, "raise the wired-memory limit with sudo")
	}
	return strings.Join(parts, " and ")
}

// confirmDownload reports a refusal as an error rather than as a clean exit.
// init used to print "Cancelled. Nothing was downloaded." and return nil, so a
// script that ran init and carried on carried on regardless — and every command
// after it behaved as though an environment existed that did not.
//
// ask is a parameter so a test can be the developer who says no, without a
// terminal to say it from.
func confirmDownload(gb int, ask func() (bool, error)) error {
	proceed, err := ask()
	if err != nil || !proceed {
		if gb == 0 {
			return errors.New("cancelled. Local inference was not enabled")
		}
		return fmt.Errorf("cancelled. The %d GB was not downloaded and local inference was not enabled", gb)
	}
	return nil
}

// progressLine redraws one line of downloader output in place. The downloader
// already redraws with \r, so this only has to keep it inside one terminal
// line.
func progressLine(line string) {
	const width = 78
	if len(line) > width {
		line = line[:width]
	}
	fmt.Printf("\r  %-*s", width, line)
}

// wrapIndent breaks prose onto continuation lines under a fixed indent. The
// manifest's Expect field is a paragraph, and a paragraph printed as one line
// is a paragraph nobody reads.
func wrapIndent(s, indent string, width int) string {
	var out strings.Builder
	col := 0
	for i, word := range strings.Fields(s) {
		if i > 0 {
			if col+1+len(word) > width {
				out.WriteString("\n" + indent)
				col = 0
			} else {
				out.WriteString(" ")
				col++
			}
		}
		out.WriteString(word)
		col += len(word)
	}
	return out.String()
}

// ─── start ───────────────────────────────────────────────────────────────────

func cmdLocalStart() error {
	// Interrupt has to reach the child. A start that wedges sits until the ten
	// minute readyTimeout, so an impatient Ctrl-C is the normal case, and
	// without this it killed nav-pilot while the server carried on loading: 21 GB
	// of resident memory holding a port, with no state file written yet, so
	// `stop` and `status` both reported nothing recorded. Cancelling here makes
	// Start return, and the cleanup below was already there waiting for it.
	if endpointMode("start") {
		return nil
	}
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	if !local.Installed() {
		return fmt.Errorf("the local-inference environment is not provisioned. Set it up: %s", bold("nav-pilot alpha local init"))
	}
	m, err := activeManifest()
	if err != nil {
		return err
	}
	model, err := localModel(m)
	if err != nil {
		return err
	}
	nudge(local.PinnedAdvisory(m))

	// An already-running server is reported, not replaced. Two mlx-lm processes
	// on one machine is two copies of the weights resident at once, which on a
	// machine sized for one is the memory failure this feature is trying to
	// stay under.
	if st, ok, err := local.LoadState(); err != nil {
		return err
	} else if ok {
		if local.Attach(st).Status().Health != local.HealthCrashed {
			if st.Model != model.Model {
				// Reported, not replaced, as above, but not as a success:
				// every answer still comes from the old model.
				fmt.Printf("%s The server still runs %s. Load %s: %s\n",
					yellow("⚠"), bold(st.Model), model.Key, bold("nav-pilot alpha local restart"))
				return nil
			}
			if msg := local.StaleRevision(st, model); msg != "" {
				fmt.Printf("%s %s\n", yellow("⚠"), msg)
				return nil
			}
			fmt.Printf("%s A local server is already running: %s (pid %d, %s)\n",
				green("✓"), bold(st.Model), st.PID, local.ServerURL())
			return nil
		}
		if err := local.ClearState(); err != nil {
			return err
		}
	}

	// mlx-lm fetches a model it does not find, so without this `start` on a
	// machine that never ran init begins a 23 GB download with nothing on
	// screen saying so, and either finishes inside readyTimeout as a start that
	// looks pathologically slow or dies at ten minutes naming neither cause.
	// The autostart path has always refused this; `start` only claimed to.
	if present, err := local.WeightsPresent(model.Model, model.Revision); err != nil {
		return err
	} else if !present {
		return local.MissingWeightsError(model)
	}

	wired, err := checkWiredLimit(model)
	if err != nil {
		return err
	}
	if !wired.Sufficient {
		var ask func() (bool, error)
		if providerpkg.IsTerminal(os.Stdin) {
			ask = func() (bool, error) {
				raise := true
				err := huh.NewConfirm().
					Title(fmt.Sprintf("Raise it to %d GB with sudo? It resets at reboot.", wired.RequiredGB)).
					Value(&raise).
					WithTheme(navTheme()).
					Run()
				return raise, err
			}
		}
		if err := raiseWiredForStart(ctx, model, &wired, ask); err != nil {
			return err
		}
	}

	fmt.Printf("%s Starting %s…\n", dim("→"), bold(model.Name))
	fmt.Printf("  %s\n", dim("Ready means it answered a real completion, not that the port is open."))
	started := timeNow()
	srv := &local.Server{} // Port 0: Start asks the kernel for a free one.
	if err := srv.Start(ctx, model); err != nil {
		// The process may be up but not answering; do not leave it behind. This
		// is also the interrupt path: a cancelled context lands here.
		_ = srv.Stop()
		// Recorded here as well as on the way out. Measuring only the starts
		// that came up hides exactly the ones worth seeing: a start that runs
		// into readyTimeout is the slow tail, and leaving it out turned the
		// histogram into a distribution of the starts that worked, which is
		// how the docs came to quote a startup time the fleet contradicts.
		outcome := "failed"
		if ctx.Err() != nil {
			outcome = "interrupted"
		}
		telemetry.RecordLocalReadySeconds(model.Model, outcome, int64(timeNow().Sub(started).Seconds()))
		if ctx.Err() != nil {
			return fmt.Errorf("interrupted before the server was ready; it has been stopped")
		}
		return err
	}
	// Record only what actually came up. A pid written for a server that is
	// not ready is a pid `status` reports as crashed hours later, which reads
	// as "it died" rather than "it never started".
	status := srv.Status()
	// One closed vocabulary for the outcome: ready, failed, interrupted. This
	// is now the only record of how a start ended — nav_pilot_local_server_total
	// carried the same event from the same call site and was removed, since its
	// one distinctive value, `hung`, could never arrive here: Status() cannot
	// return it, only Health(ctx) produces it, and that is never fed in.
	readyOutcome := "ready"
	if status.Health != local.HealthReady || status.PID <= 0 {
		readyOutcome = "failed"
	}
	telemetry.RecordLocalReadySeconds(model.Model, readyOutcome, int64(timeNow().Sub(started).Seconds()))
	if status.Health != local.HealthReady || status.PID <= 0 {
		_ = srv.Stop()
		return fmt.Errorf("the local %s server did not come up (%s); nothing was recorded.\n\n  What it printed is in %s", model.Model, status.Health, local.LogPath())
	}
	if err := local.SaveState(local.State{
		PID:      status.PID,
		Model:    model.Model,
		Revision: model.Revision,
		Started:  started,
		// The port the kernel handed this server. Every other process that
		// wants to reach it, the loop guard included, reads it from here.
		Port: srv.Port,
	}); err != nil {
		return err
	}

	// The opencode provider block is not written here any more. It carries the
	// loop guard's address, and the guard now takes a port per session, so a
	// block written at start time would name a port no guard is listening on by
	// the time anyone launches. Every launch writes it, which is where the live
	// address is known.

	fmt.Print(startSummary(model, srv.URL(), status.PID, wired, timeNow().Sub(started)))
	return nil
}

// startSummary is what start reports once the server is up.
//
// It builds a string rather than printing as it goes so a test can hold it to
// the rule it used to break: every address named here is one a client can
// connect to right now. It named the loop guard's port, and the guard is
// started by the launch — an in-process listener that lives exactly as long as
// the client session, with no daemon to keep it up between commands. So the
// address was never live when start printed it, and a developer who pasted it
// into curl reached nothing, or worse, went to the unguarded server instead.
//
// The guard is still named, because a developer needs to know a turn can be
// ended for them. It is named as something the launch does, which is what it
// is.
func startSummary(model local.Model, serverURL string, pid int, wired local.WiredLimit, took time.Duration) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s %s is ready after %s.\n", green("✓"), bold(model.Name), took.Round(time.Second))
	fmt.Fprintf(&b, "  Serving  %s (pid %d)\n", serverURL, pid)
	fmt.Fprintf(&b, "  Guard    %s\n", dim(wrapIndent(fmt.Sprintf(
		"started by the launch below, not by this command. It ends a turn after %d identical tool calls in a row that return the same result, or %d whatever they return, and a client pointed straight at the address above goes unguarded",
		local.SameResultRepeat(), local.LoopGuardRepeat()), "           ", 78)))
	fmt.Fprintf(&b, "  Wired    %d GB required, %s\n\n", wired.RequiredGB, wired.Label())
	fmt.Fprintf(&b, "  Launch:  %s\n", bold("nav-pilot --client opencode --model "+model.Model))
	fmt.Fprintf(&b, "  Stop:    %s\n\n", bold("nav-pilot alpha local stop"))
	return b.String()
}

// raiseWiredLimit is the sudo sysctl, a var so a test can say yes without
// running it.
var raiseWiredLimit = local.RaiseWiredLimit

// checkWiredLimit is the memory check init, start, models and use share, a var
// so a test can be a 48 GB machine without running sysctl.
var checkWiredLimit = local.CheckWiredLimit

// raiseWiredForStart does what init does about a low wired-memory limit, once
// the developer agrees: a reboot resets the limit, and start used to answer that
// with an error and a command to paste. ask is nil when there is no terminal to
// ask on, and then the command is printed as before. It is never warned past:
// a model over the cap is refused by its own server before it produces a token.
// A cap that would starve the rest of the machine never gets this far, because
// CheckWiredLimit refuses it.
//
// On success wired is updated to the raised limit, so start's summary reports
// what is set now rather than what it found.
func raiseWiredForStart(ctx context.Context, model local.Model, wired *local.WiredLimit, ask func() (bool, error)) error {
	refuse := fmt.Errorf(
		"%s cannot start: %s\n\n  Raise the limit (it resets at reboot), then start again: %s",
		model.Model, wired.Shortfall(), bold(wired.Command))
	if ask == nil {
		return refuse
	}
	fmt.Printf("%s %s\n", yellow("⚠"), wired.Shortfall())
	if ok, err := ask(); err != nil || !ok {
		return refuse
	}
	fmt.Printf("%s Raising the wired-memory limit to %d GB (sudo; it resets at reboot)…\n", dim("→"), wired.RequiredGB)
	if err := raiseWiredLimit(ctx, *wired); err != nil {
		return err
	}
	wired.CurrentGB, wired.Sufficient = wired.RequiredGB, true
	fmt.Printf("%s Wired-memory limit raised.\n", green("✓"))
	return nil
}

// ─── stop ────────────────────────────────────────────────────────────────────

// cmdLocalRestart stops a running server and starts one on the model the
// config names now. Changing local_model does not move a server that is
// already up, and there was no single command for it: stop, then start, with
// nothing to say the second half failed.
func cmdLocalRestart() error {
	if endpointMode("restart") {
		return nil
	}
	if _, running, err := local.LoadState(); err == nil && running {
		if err := cmdLocalStop(); err != nil {
			return err
		}
	} else {
		fmt.Printf("%s No server was running.\n", dim("\u2192"))
	}
	return cmdLocalStart()
}

func cmdLocalStop() error {
	// A managed server started before the switch to local_endpoint can still
	// be running; stop stops it rather than leaving 20 GB resident unseen.
	if endpointMode("stop") {
		if _, ok, _ := local.LoadState(); !ok {
			return nil
		}
	}
	st, ok, err := local.LoadState()
	if err != nil {
		return err
	}
	if !ok {
		fmt.Printf("%s No local server is recorded as running.\n", dim("ℹ"))
		return nil
	}
	srv := local.Attach(st)
	if srv.Status().Health == local.HealthCrashed {
		fmt.Printf("%s The recorded server (pid %d) is already gone.\n", yellow("⚠"), st.PID)
	} else if err := srv.Stop(); err != nil {
		return err
	} else {
		fmt.Printf("%s Stopped %s (pid %d).\n", green("✓"), bold(st.Model), st.PID)
	}
	return local.ClearState()
}

// ─── status ──────────────────────────────────────────────────────────────────

func cmdLocalStatus() error {
	if err := benchManifestErr(); err != nil {
		return err
	}
	if _, _, set, _ := configuredEndpoint(); set {
		return endpointStatus()
	}
	ctx := context.Background()
	fmt.Printf("%s  %s\n\n", bold("nav-pilot alpha local status"), dim("(alpha, unsupported)"))

	cfg, _ := readConfig()
	enabled := cfg != nil && cfg.LocalEnabled != nil && *cfg.LocalEnabled
	fmt.Printf("  Environment  %s\n", installedLabel())
	fmt.Printf("  Dispatch     %s\n", enabledLabel(enabled))
	// Cached, not Active: Active can still be the embedded copy parsed before
	// the version was set, when local dispatch is off or not provisioned.
	m, _, _ := local.Cached()
	var configured local.Model
	if m != nil {
		configured = printConfiguredModel(m)
	}

	st, ok, err := local.LoadState()
	if err != nil {
		return err
	}
	if !ok {
		fmt.Printf("  Server       %s %s\n\n", local.HealthNotStarted, dim("(nothing recorded)"))
		// start refuses an unprovisioned machine, so it is not the next step
		// there; the Environment line already names init.
		if local.Installed() {
			fmt.Printf("  Start it: %s\n\n", bold("nav-pilot alpha local start"))
		}
		return nil
	}

	srv := local.Attach(st)
	health := srv.Health(ctx)
	if stats, err := local.ReadStats(); err == nil && stats.Requests > 0 {
		defer printLocalStats(stats)
	}
	if health == local.HealthCrashed {
		fmt.Printf("  Last served  %s\n", bold(st.Model))
	} else {
		fmt.Printf("  Serving      %s\n", bold(st.Model))
	}
	// A server keeps serving what it loaded. Changing local_model under a
	// running one leaves the config and the process disagreeing, and every
	// answer comes from the old model with nothing on screen to say so.
	if configured.Model != "" && configured.Model != st.Model && health != local.HealthCrashed {
		fmt.Printf("               %s Not the configured model. Serve it: %s\n",
			yellow("⚠"), bold("nav-pilot alpha local restart"))
	}
	fmt.Printf("  Server       %s, %s\n", healthColour(health), dim(healthMeaning(health)))
	fmt.Printf("  Process      pid %d, up %s, listening on %s\n",
		st.PID, timeNow().Sub(st.Started).Round(time.Second), local.ServerURL())
	if rss := local.ResidentMemoryMB(ctx, st.PID); rss > 0 {
		fmt.Printf("  Resident     %.1f GB\n", float64(rss)/1024)
	} else {
		fmt.Printf("  Resident     %s\n", dim("unreadable"))
	}
	// Everything the server printed is here, and it is where a hang or a
	// refusal to load explains itself. Naming it in status saves the developer
	// finding out that nav-pilot keeps one at all.
	if lp := local.LogPath(); lp != "" {
		fmt.Printf("  Log          %s\n", dim(lp))
	}

	// The wired limit is per model and measured, so it is only meaningful for a
	// model still in the manifest. Read from the manifest already in hand, not
	// a fresh one: status answers a question about this machine, and it should
	// not wait on a network to do it.
	if model, found := local.Lookup(st.Model); found {
		if wired, werr := checkWiredLimit(model); werr == nil {
			fmt.Printf("  Wired limit  %d GB required, %s\n", wired.RequiredGB, wired.Label())
			if !wired.Sufficient {
				fmt.Printf("               %s %s\n", yellow("⚠"), bold(wired.Command))
			}
		}
	}

	if s := srv.Status(); s.ZeroTokenReplies > 0 {
		// Counted because it climbs before the signal death, so it is worth
		// acting on before the crash rather than after.
		fmt.Printf("  Degraded     %d empty completions so far. Restart before it dies mid-request.\n", s.ZeroTokenReplies)
	}
	fmt.Println()
	return nil
}

// printConfiguredModel is status's Model line: the model a start would load,
// and whether local_model or the manifest default chose it. A local_model the
// manifest passed over is said here, since otherwise status is where a
// developer would look for it and find nothing.
func printConfiguredModel(m *local.Manifest) local.Model {
	entry, configured, why, err := localSelection(m)
	if err != nil {
		return local.Model{}
	}
	via := "manifest default"
	switch {
	case configured != "" && entry.Model != configured && why == "":
		via = "replaces local_model"
	case configured != "" && why == "":
		via = "set via local_model"
	}
	fmt.Printf("  Model        %s %s\n", bold(entry.Key), dim("("+entry.Name+", "+via+")"))
	if why != "" {
		fmt.Printf("               %s local_model is %s, %s. Using the default.%s\n", yellow("⚠"), bold(configured), why, pickOne(why))
		if reason := withheldReason(m, configured); reason != "" {
			fmt.Printf("                 %s\n", wrapIndent(reason, "                 ", 62))
		}
	}
	nudge(local.ReplacedNotice(m))
	nudge(local.PinnedAdvisory(m))
	return entry
}

func installedLabel() string {
	if local.Installed() {
		return green("provisioned")
	}
	return dim("not provisioned. Set it up: ") + bold("nav-pilot alpha local init")
}

func enabledLabel(on bool) string {
	if on {
		return green("enabled")
	}
	return dim("off. Local models are hidden and never launched")
}

func healthColour(h local.Health) string {
	switch h {
	case local.HealthReady, local.HealthBusy:
		return green(string(h))
	case local.HealthCrashed, local.HealthHung:
		return red(string(h))
	default:
		return yellow(string(h))
	}
}

// healthMeaning says what to do, because the six states differ in exactly that
// and a colour does not carry it.
func healthMeaning(h local.Health) string {
	switch h {
	case local.HealthNotStarted:
		return "nothing is running"
	case local.HealthStarting:
		return "alive, still mapping weights; the port opens before the model is loaded"
	case local.HealthReady:
		return "answered a real completion"
	case local.HealthBusy:
		return "answering another request; requests are served one at a time"
	case local.HealthCrashed:
		// The log path belongs here and not in a footnote: this is the one
		// state where the developer has nothing else to go on, and a crash
		// report that quotes only "the process is gone" is a report nobody can
		// act on.
		return "the process is gone; start it again. What it printed is in the log below"
	case local.HealthHung:
		return "alive and accepting connections but not answering; it will not recover, restart it"
	}
	return ""
}

// enableLocal writes local_enabled = true, for every path that turns local
// inference on. local_dispatch is left alone: without the key the built-in
// aggressive applies, and an explicit value wins.
func enableLocal() error {
	_, err := writeConfigKey("local_enabled", "true")
	return err
}

// ─── off ─────────────────────────────────────────────────────────────────────

// cmdLocalOn is the other half of off.
//
// `init` already brought dispatch back, and said so, but a developer who has just
// run `off` reaches for `on` and had to be told that provisioning is how you
// re-enable. Reprovisioning is a no-op on a machine that already has everything,
// so this was only ever a naming problem, and the fix is the name.
func cmdLocalOn() error {
	if _, _, set, err := configuredEndpoint(); set {
		if err != nil {
			return err
		}
		if err := enableLocal(); err != nil {
			return err
		}
		fmt.Printf("%s Local dispatch is on, to local_endpoint. Check it: %s\n", green("✓"), bold("nav-pilot alpha local doctor"))
		return nil
	}
	if !local.Installed() {
		return fmt.Errorf("local inference is not provisioned on this machine. Set it up: %s",
			bold("nav-pilot alpha local init"))
	}
	if err := enableLocal(); err != nil {
		return err
	}
	fmt.Printf("%s Local dispatch is on.\n", green("✓"))

	// The same liveness check off uses: a server that is up but not yet
	// ready is still up, and starting another would load a second copy.
	if st, ok, _ := local.LoadState(); ok && local.Attach(st).Status().Health != local.HealthCrashed {
		fmt.Printf("%s The server is still running (pid %d).\n", dim("ℹ"), st.PID)
		return nil
	}
	fmt.Printf("%s Start the server when you need it: %s\n", dim("ℹ"), bold("nav-pilot alpha local start"))
	return nil
}

func cmdLocalOff() error {
	if _, err := writeConfigKey("local_enabled", "false"); err != nil {
		return err
	}
	fmt.Printf("%s Local dispatch is off. Launches go to the hosted model again.\n", green("✓"))

	// A configured local model with dispatch off would be sent to a hosted
	// provider as a model id it has never heard of, which fails somewhere
	// downstream with an error about something else. Reset it here, against the
	// manifest already in hand: turning local off must work on a train.
	if cfg, err := readConfig(); err == nil && cfg != nil && cfg.Model != nil {
		if _, isLocalModel := local.Lookup(*cfg.Model); isLocalModel {
			if _, err := writeConfigKey("model", "auto"); err != nil {
				return err
			}
			fmt.Printf("%s model was %s, which only exists locally. Set back to %s.\n",
				green("✓"), *cfg.Model, bold("auto"))
		}
	}

	// And out of opencode's config — the claim first, then the thing it rests
	// on. nav-pilot's own config only decides what nav-pilot launches; both of
	// these live in a file opencode reads by itself, and they are two separate
	// writes to it. The dispatch policy tells every session that the worker
	// draws no AI credits, and only the binding taken out below makes
	// that true, so a crash between the two writes must not be able to leave
	// the fragment registered with the worker unbound: that is a session still
	// dispatching to a "free" worker that now bills every task to the session
	// model. It is the state the launch's fused write exists to rule out, and
	// unwinding in this order rules it out on the way back down. The reverse
	// leftover — a binding with nothing pointing at it — costs nothing.
	if err := providerpkg.RemoveOpenCodeLocalPolicy(); err != nil {
		fmt.Fprintf(os.Stderr, "%s Could not remove the local dispatch policy from opencode: %v\n", yellow("⚠"), err)
	}
	if err := providerpkg.RemoveDispatchGatePlugin(); err != nil {
		fmt.Fprintf(os.Stderr, "%s Could not remove the dispatch gate plugin from opencode: %v\n", yellow("⚠"), err)
	}

	// Then the provider block and the worker's binding that start wrote. Left
	// there, the model stays selectable and pointed at the guard's port — which
	// after `off` is whatever is listening on it. start writes it back.
	if err := providerpkg.RemoveOpenCodeLocalProvider(); err != nil {
		fmt.Fprintf(os.Stderr, "%s Could not remove the local model from opencode: %v\n", yellow("⚠"), err)
	}

	if st, ok, _ := local.LoadState(); ok && local.Attach(st).Status().Health != local.HealthCrashed {
		fmt.Printf("%s The server is still running (pid %d). Free the memory: %s\n",
			yellow("⚠"), st.PID, bold("nav-pilot alpha local stop"))
	}
	fmt.Printf("%s Weights are left on disk. Turn it back on: %s\n\n",
		dim("ℹ"), bold("nav-pilot alpha local on"))
	return nil
}

// ─── config ──────────────────────────────────────────────────────────────────

// localLoopGuard is the configured loop-guard threshold, or the built-in
// default. Unset and out-of-range both mean the default: validateConfig refuses
// a value below 2, so this only has to answer for a config that was never set.
func localLoopGuard(r ResolvedConfig) int {
	if r.LocalLoopGuard >= 2 {
		return r.LocalLoopGuard
	}
	return local.DefaultLoopGuardRepeat
}

// applyLocalConfig arms local dispatch for this process, and is the only place
// that does. Both halves have to hold: the developer enabled it, and the
// environment is actually on disk. Either missing means [local.IsLocal] stays
// false and nothing anywhere behaves differently — which is the promise made to
// everyone who never runs the alpha.
func applyLocalConfig() {
	local.SetDepUpgrade(false)
	cfg, err := readConfig()
	if err != nil {
		return
	}
	r := resolve(cfg, CLIOverrides{})
	local.SetLoopGuardRepeat(localLoopGuard(r))
	local.SetDispatchLevel(r.LocalDispatch)
	if r.LocalEndpoint != "" {
		applyEndpointConfig(r)
		return
	}
	if !r.LocalEnabled || !local.Installed() {
		// Said out loud, because the two halves come apart on their own: the
		// stamp pins exact mlx and mlx-lm versions, so a nav-pilot upgrade that
		// bumps a pin turns Installed() false while the config still says yes.
		// Silence there sends a local model id down the hosted path, where it
		// fails with an error about something else entirely.
		if r.LocalEnabled {
			fmt.Fprintf(os.Stderr, "%s %s\n", yellow("⚠"), wrapIndent(
				"Local dispatch is on but the environment is not provisioned to the versions this nav-pilot pins. Local models are hidden and launches go hosted. Provision it: "+
					bold("nav-pilot alpha local init"), "  ", 76))
		}
		return
	}
	// Cached, never Resolve: this runs on every nav-pilot invocation, including
	// `config get`, and the package doc's "never blocking" is a promise about
	// exactly that. A fetch here put a connect timeout on the front of every
	// command for anyone behind a captive portal. init and start act on the
	// manifest and pay for a fresh one; nothing else does.
	activateCachedManifest()
	local.SetEnabled(true)
	local.SetAutostart(r.LocalAutostart)
	local.SetDepUpgrade(r.LocalDepUpgrade)
	if cfg.LocalModel != nil {
		local.SetSelectedModel(strings.TrimSpace(*cfg.LocalModel))
	}
}

// applyEndpointConfig is applyLocalConfig for local_endpoint: the developer's
// own server, so no environment has to be on disk and no manifest applies. An
// endpoint that fails validation leaves local dispatch off, which is the
// closed side: the config file can be edited by hand past `config set`.
func applyEndpointConfig(r ResolvedConfig) {
	base, err := endpointFromConfig(r)
	if err != nil {
		if r.LocalEnabled {
			fmt.Fprintf(os.Stderr, "%s %s\n", yellow("⚠"), wrapIndent(
				"Local dispatch is off this run: "+err.Error()+". "+endpointFix, "  ", 76))
		}
		return
	}
	if !r.LocalEnabled {
		return
	}
	local.SetEndpoint(base, r.LocalEndpointModel)
	local.SetActive(local.EndpointManifest(r.LocalEndpointModel))
	local.SetSelectedModel(r.LocalEndpointModel)
	local.SetEnabled(true)
	local.SetDepUpgrade(r.LocalDepUpgrade)
}

// endpointFix is the way out of an unusable local_endpoint.
var endpointFix = "Fix it: " + bold("nav-pilot config set local_endpoint http://127.0.0.1:11434/v1") +
	" (this machine or a private IP), or go back to the managed server: " + bold("nav-pilot config unset local_endpoint")

// endpointNotApplied says why this run does not use a local_endpoint that is
// set: it is unusable, or dispatch is off. Direct requests (decide, ask) check
// it first, so a server recorded from before the switch never answers in the
// endpoint's place. nil when local_endpoint is unset or in use.
func endpointNotApplied() error {
	_, _, set, err := configuredEndpoint()
	switch {
	case !set:
		return nil
	case err != nil:
		return fmt.Errorf("local_endpoint is set but unusable: %v. %s", err, endpointFix)
	}
	if base, _ := local.Endpoint(); base == "" {
		return fmt.Errorf("%w: local_endpoint is set, but local dispatch is off. Check the server and turn it on: %s",
			local.ErrNoServerRecorded, bold("nav-pilot alpha local init"))
	}
	return nil
}

// endpointFromConfig validates local_endpoint and local_endpoint_model and
// returns the endpoint's base URL.
func endpointFromConfig(r ResolvedConfig) (string, error) {
	base, err := local.ValidateEndpoint(r.LocalEndpoint)
	if err != nil {
		return "", err
	}
	if r.LocalEndpointModel == "" {
		return "", fmt.Errorf("local_endpoint is set but local_endpoint_model is not. Set it: %s", bold("nav-pilot config set local_endpoint_model <model id>"))
	}
	if err := validateModelValue(r.LocalEndpointModel); err != nil {
		return "", fmt.Errorf("local_endpoint_model: %w", err)
	}
	return base, nil
}

// configuredEndpoint reads local_endpoint from the config file whether or not
// dispatch is on: init, doctor and status act on it before it is. set is false
// when the key is absent; err is set when it is present and unusable.
func configuredEndpoint() (base, model string, set bool, err error) {
	cfg, err := readConfig()
	if err != nil {
		return "", "", false, err
	}
	r := resolve(cfg, CLIOverrides{})
	if r.LocalEndpoint == "" {
		return "", "", false, nil
	}
	base, err = endpointFromConfig(r)
	return base, r.LocalEndpointModel, true, err
}

// endpointMode reports whether local_endpoint is set, and when it is, says
// what the managed-server command (start, stop, restart) would have done.
func endpointMode(command string) bool {
	base, model, set, err := configuredEndpoint()
	if !set {
		return false
	}
	if err != nil {
		fmt.Printf("%s local_endpoint is set, so nav-pilot does not %s a server, and it is not usable: %v\n", yellow("⚠"), command, err)
		return true
	}
	fmt.Printf("%s local_endpoint is set, so nav-pilot does not %s a server: %s serves %s and is yours to run.\n",
		dim("ℹ"), command, base, bold(model))
	fmt.Printf("  Check it: %s\n", bold("nav-pilot alpha local doctor"))
	return true
}

// activateCachedManifest installs the cached manifest as the active one. A
// refused bench manifest (local/bench.go) has no fallback here either:
// answering from the built-in copy would bench a model nobody asked for, so
// nothing is local this run, and stderr says why.
func activateCachedManifest() {
	switch m, src, err := local.Cached(); {
	case m != nil:
		local.SetActive(m)
	case src == local.SourceBench:
		local.SetActive(&local.Manifest{})
		fmt.Fprintf(os.Stderr, "%s %v; no local models this run\n", yellow("⚠"), err)
	}
}

// benchManifestErr is why NAV_PILOT_BENCH_MANIFEST was refused, or nil. status
// and purge read the manifest without failing on a missing one, and a bench
// file that is refused must not look like a machine with nothing on it.
func benchManifestErr() error {
	if m, src, err := local.Cached(); m == nil && src == local.SourceBench {
		return err
	}
	return nil
}

// ─── purge ───────────────────────────────────────────────────────────────────

// cmdLocalPurge removes what init put on this machine, after saying what it is.
//
// It exists because `off` deliberately leaves the weights: turning dispatch off
// and back on should not cost a 23 GB download. That is right for a developer
// pausing and wrong for one leaving, who was otherwise left to find the Hugging
// Face cache layout themselves and delete it by hand.
//
// Lists first and deletes only with --yes, because the weights live in a shared
// cache that another MLX tool on the machine may be using.
func cmdLocalPurge(args []string) error {
	confirmed := slices.Contains(args, "--yes")
	all := slices.Contains(args, "--all")
	if err := benchManifestErr(); err != nil {
		return err
	}

	if st, ok, _ := local.LoadState(); ok && local.Attach(st).Status().Health != local.HealthCrashed {
		return fmt.Errorf("the local server is still running (pid %d). Stop it first: %s",
			st.PID, bold("nav-pilot alpha local stop"))
	}

	remove, kept := purgeModels(all)
	items := local.Removables(remove...)
	if len(items) == 0 && len(kept) == 0 {
		fmt.Printf("%s Nothing to remove. Local inference is not provisioned on this machine.\n", dim("ℹ"))
		return nil
	}
	if len(items) == 0 {
		// Only other models' downloads are here: name them and the way to
		// remove them, rather than claiming there is nothing.
		for _, k := range kept {
			fmt.Printf("  %s %s %s\n", dim("kept:"), k, dim("(not chosen)"))
		}
		fmt.Printf("\n%s Nothing else to remove. To remove the kept models too: %s\n", dim("ℹ"), bold("nav-pilot alpha local purge --all"))
		return nil
	}

	var total int64
	for _, it := range items {
		total += it.Bytes
		fmt.Printf("  %s  %s\n      %s\n", bold(humanBytes(it.Bytes)), it.Path, dim(it.What))
	}
	fmt.Printf("\n  %s in total.\n\n", bold(humanBytes(total)))
	for _, k := range kept {
		fmt.Printf("  %s %s %s\n", dim("kept:"), k, dim("(not chosen; purge --all removes it)"))
	}
	if len(kept) > 0 {
		fmt.Println()
	}

	if !confirmed {
		cmd := "nav-pilot alpha local purge --yes"
		if all {
			cmd = "nav-pilot alpha local purge --all --yes"
		}
		fmt.Printf("%s Nothing was deleted. To go ahead: %s\n\n", dim("ℹ"), bold(cmd))
		return nil
	}

	if err := cmdLocalOff(); err != nil {
		return err
	}
	for _, it := range items {
		if err := os.RemoveAll(it.Path); err != nil {
			return fmt.Errorf("removing %s: %w", it.Path, err)
		}
	}
	fmt.Printf("%s Removed %s. %s puts it back.\n",
		green("✓"), bold(humanBytes(total)), bold("nav-pilot alpha local init"))
	return nil
}

// purgeModels splits the model ids whose weights purge may remove from those it
// keeps. By default it removes the chosen model (a kept replaced pin included)
// and every replaced id, the obvious leftovers; the other models with weights
// on disk are named as kept, by key where they have one. all removes every
// model the manifest knows, plus whatever the recorded server loaded.
func purgeModels(all bool) (remove, kept []string) {
	m, _, _ := local.Cached()
	if m == nil {
		return nil, nil
	}
	if chosen, _, _, err := localSelection(m); err == nil {
		remove = append(remove, chosen.Model)
	}
	remove = append(remove, m.ReplacedIDs()...)
	others := map[string]string{}
	for _, e := range m.Models {
		others[e.Model] = e.Key
	}
	for _, w := range m.Withheld {
		others[w.Model.Model] = w.Model.Key
	}
	if st, ok, _ := local.LoadState(); ok {
		if _, known := others[st.Model]; !known {
			others[st.Model] = st.Model
		}
	}
	for _, id := range slices.Sorted(maps.Keys(others)) {
		if slices.Contains(remove, id) {
			continue
		}
		if all {
			remove = append(remove, id)
		} else if _, onDisk := local.WeightsOnDisk(id); onDisk {
			kept = append(kept, others[id])
		}
	}
	return remove, kept
}

// humanBytes is for a developer deciding whether to reclaim the space, so it is
// the unit their disk is measured in rather than an exact count.
func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n/(1<<20))
	default:
		return fmt.Sprintf("%d kB", n/(1<<10))
	}
}

// printLocalStats shows what the local model has actually done on this
// machine. It is the developer's own number rather than the fleet's: how many
// requests it took, how many tokens it generated at no cost, and how long it
// spent.
//
// Requests without a usage block are named rather than hidden. A streaming
// client that never asks for stream_options.include_usage reports no tokens,
// and a token total that silently excluded those runs would read as "the model
// has barely done anything" when it had done all of it.
func printLocalStats(s local.Stats) {
	fmt.Printf("\n  %s\n", bold("On this machine"))
	fmt.Printf("  Requests     %d", s.Requests)
	if !s.Since.IsZero() {
		fmt.Printf(" %s", dim("since "+s.Since.Format("2 Jan 15:04")))
	}
	fmt.Println()
	if s.TokensOut > 0 || s.TokensIn > 0 {
		fmt.Printf("  Tokens       %s in, %s out, %s\n",
			thousands(s.TokensIn), thousands(s.TokensOut), dim("none of them billed"))
	}
	if s.Seconds > 0 {
		fmt.Printf("  Time         %s\n", dim(compactDuration(s.Seconds)))
	}
	if s.WithoutUsage > 0 {
		fmt.Printf("  %s\n", dim(fmt.Sprintf("%d of those reported no token count, so the totals are a floor",
			s.WithoutUsage)))
	}
}

func thousands(n int64) string {
	out := fmt.Sprintf("%d", n)
	for i := len(out) - 3; i > 0; i -= 3 {
		out = out[:i] + " " + out[i:]
	}
	return out
}

func compactDuration(seconds float64) string {
	d := time.Duration(seconds * float64(time.Second)).Round(time.Second)
	if d < time.Minute {
		return d.String()
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}
