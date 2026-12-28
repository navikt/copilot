package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/navikt/copilot/cli/nav-pilot/internal/agentpakke"
	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	providerpkg "github.com/navikt/copilot/cli/nav-pilot/internal/provider"
)

// errInstallCancelled reports that an interactive install ended because the
// user cancelled a prompt, rather than because it succeeded.
//
// Cancelling used to be indistinguishable from success (both returned nil),
// which made `install --source X` persist X as the user's source even though
// nothing was installed. The sentinel never reaches the user: run() maps it
// back to a clean exit, and the TUI flows swallow it where they already print
// "Cancelled."
var errInstallCancelled = errors.New("install cancelled")

// cancelledError is Ctrl-C at a prompt of the bare interactive run. One press
// ends the run: exitCodeFor prints it and exits 130, the shell's code for
// SIGINT. nothingWritten says so when the run had not written anything yet.
type cancelledError struct{ nothingWritten bool }

func (c cancelledError) Error() string {
	if c.nothingWritten {
		return "Cancelled. Nothing was written."
	}
	return "Cancelled."
}

// isInteractive reports whether a person can answer a prompt: stdin and
// stdout are both terminals, by the kernel's answer (providerpkg.IsTerminal).
// It is a variable so a test can assert what a flag does *in* a terminal —
// refusing to prompt is only meaningful where there would have been a prompt.
//
// Not the file mode: os.ModeCharDevice is set for /dev/null too, so a run
// with stdin from /dev/null counted as interactive, opened a prompt, and
// crashed in huh on "open /dev/tty". And stdout too, since a prompt drawn into
// a pipe is one nobody sees.
var isInteractive = func() bool {
	if forceNonInteractive {
		return false
	}
	if os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") != "" {
		return false
	}
	return isTerminal(os.Stdin) && isTerminal(os.Stdout)
}

var isTerminal = providerpkg.IsTerminal

// forceNonInteractive makes isInteractive answer false. Tests set it to keep
// huh from blocking, and run() sets it for an explicit launch (client args
// after --), which must ask nothing even in a terminal.
var forceNonInteractive bool

// navTheme returns a huh theme with radio-button-style indicators (● / blank)
// instead of the default "> " cursor.
func navTheme() *huh.Theme {
	t := huh.ThemeBase()
	t.Focused.SelectSelector = lipgloss.NewStyle().SetString("● ").Foreground(lipgloss.Color("6"))
	return t
}

// customModelSentinel marks the "type it yourself" entry in the model picker.
// No real model id can collide with it.
const customModelSentinel = "\x00custom"

// Select layout constants for pickers with long option lists: huh grows the
// field to fit every option when no height is set, which pushes the list past
// the terminal height. selectChromeLines accounts for the title and
// description lines that huh subtracts from WithHeight to size the viewport.
const (
	maxVisibleSelectOptions = 14
	selectChromeLines       = 2
)

// modelPickerOptions builds the curated model picker for a provider: unset
// first, then the known models, then a custom entry for anything else.
func modelPickerOptions(p Provider, available map[string]bool) []huh.Option[string] {
	// Unset means the agentpakke's default model, and only when it names none
	// the client's own: that is what the launch does (resolvedModelOrigin).
	defLabel := "Unset (agentpakke default)"
	if def := p.DefaultModel(); def != "" {
		defLabel = "Nav default (recommended)  " + dim(def)
	}
	// "Other…" second, not last: at the end of a 35-entry list nobody found it
	// and typed the id into the filter instead.
	opts := []huh.Option[string]{huh.NewOption(defLabel, ""), huh.NewOption("Other… (type a model id)", customModelSentinel)}
	var unavailable []huh.Option[string]
	for _, m := range p.KnownModels() {
		// Marked and sorted last, not hidden (#717, #1962 F11). The list is
		// generated from a global catalogue while availability follows the
		// account, so an entry missing here may work for a colleague. Hiding
		// it would take that away; greying it at the end keeps it out of the
		// way without claiming anything about anyone else. Unknown
		// availability annotates nothing.
		if suffix := unavailableSuffix(available, m.ID); suffix != "" {
			unavailable = append(unavailable, huh.NewOption(dim(m.Label+"  "+m.ID+suffix), m.ID))
			continue
		}
		opts = append(opts, huh.NewOption(m.Label+"  "+dim(m.ID), m.ID))
	}
	return append(opts, unavailable...)
}

// validateCustomModelInput validates the "Custom model id" input, blank
// included: always provider-specific, not gated on whether the provider has a
// concrete default. Empty is accepted regardless, matching "leave blank for
// the default"; for copilot and pi this is the same check validateOptionalModel
// already ran on non-blank input, and for opencode it adds the provider/model
// shape check that a concrete default being unset must not skip.
//
// Trimmed before validation, not just before the final save the caller does:
// ValidateModelValue rejects surrounding whitespace outright, so an untrimmed
// "gpt-5.5 " would otherwise fail here even though the save path trims it to
// a perfectly valid id.
func validateCustomModelInput(p Provider, s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return p.ValidateModel(s)
}

// promptModel asks for a provider's model: a curated picker when the provider
// ships a known-model list, free text otherwise. A non-empty current
// preselects the matching option, or the custom entry when the id is unknown.
// Returns the chosen model id; "" means unset (agent/Nav default). Cancel
// propagates as huh.ErrUserAborted so callers can treat it as a no-op.
func promptModel(p Provider, title, description, current string) (string, error) {
	if p == nil || len(p.KnownModels()) == 0 {
		value := current
		err := runField(huh.NewInput().
			Title(title).
			Description(description).
			Placeholder("model-id").
			Value(&value).
			Validate(validateOptionalModel))
		return strings.TrimSpace(value), err
	}

	opts := modelPickerOptions(p, availableModelIDs())
	choice := current
	if current != "" {
		known := false
		for _, m := range p.KnownModels() {
			if m.ID == current {
				known = true
				break
			}
		}
		if !known {
			choice = customModelSentinel
		}
	}

	sel := huh.NewSelect[string]().
		Title(title).
		Description(description).
		Options(opts...).
		Value(&choice).
		WithTheme(navTheme())
	if len(opts) > maxVisibleSelectOptions {
		sel = sel.WithHeight(maxVisibleSelectOptions + selectChromeLines)
	}
	if err := runField(sel); err != nil {
		return "", err
	}
	if choice != customModelSentinel {
		return choice, nil
	}

	validator := func(s string) error { return validateCustomModelInput(p, s) }
	// The picker calls the empty choice "Nav default" when the provider has
	// one, so this prompt has to say the same thing. Saying "agent default"
	// under a list that just said "Nav default" reads as two different
	// fallbacks, and a developer choosing between them cannot tell which they
	// are about to get.
	blankMeans := "Leave blank for the agentpakke default."
	if def := p.DefaultModel(); def != "" {
		blankMeans = "Leave blank for the Nav default (" + def + ")."
	}
	value := current
	err := runField(huh.NewInput().
		Title("Custom model id").
		Description(blankMeans).
		Value(&value).
		Validate(validator))
	return strings.TrimSpace(value), err
}

// isGitRepo returns true if dir contains a .git directory.
func isGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// cmdInteractive runs an interactive flow based on current state:
//  1. Not installed → prompt to pick and install a collection (repo or user home)
//  2. Installed but outdated → sync all detected scopes
//  3. Installed and up-to-date → launch Copilot Sandbox / copilot
//
// Safety: huh prompts are guarded by isInteractive() at each call site.
// In tests, forceNonInteractive=true causes isInteractive() to return false,
// which makes prompt-guarded functions (offerLaunchCopilot, etc.) return early.
// The run() entry point also gates cmdInteractive behind isInteractive().
func cmdInteractive(overrides CLIOverrides) error {
	// On first interactive run without a config, offer the setup wizard.
	if err := firstRunSetup(overrides.Source); err != nil {
		return err
	}

	// Resolve config once for the entire interactive session. Refuses to start
	// on a hard-invalid config; warns (non-fatal) on unknown keys / unrecognized
	// model ids.
	resolved, cfgErr := loadConfigForLaunch(overrides)
	if cfgErr != nil {
		return cfgErr
	}

	// Check user-scope state (always available regardless of git repo)
	var userScope *InstallScope
	var userState *StateFile
	if s, err := ScopeUser(); err == nil {
		userScope = s
		var readErr error
		userState, readErr = readScopedState(userScope)
		if readErr != nil {
			fmt.Fprintf(os.Stderr, "⚠  Warning: user-scope state may be corrupted: %v\n", readErr)
		}
		recordInstallState(userScope.Name, userState, readErr)
	}

	// Check repo-scope state (only if in a git repo)
	targetDir := findGitRoot(".")
	var repoScope *InstallScope
	var repoState *StateFile
	if targetDir != "" {
		repoScope = ScopeRepo(targetDir)
		var err error
		repoState, err = readScopedState(repoScope)
		if err != nil {
			recordInstallState(repoScope.Name, nil, err)
			return fmt.Errorf("reading repo state: %w", err)
		}
		recordInstallState(repoScope.Name, repoState, nil)
	}

	hasRepo := repoState != nil
	hasUser := userState != nil

	if hasRepo || hasUser {
		return interactiveSyncAndLaunch(repoScope, repoState, userScope, userState, resolved)
	}

	// Fresh install — git repo determines available scopes
	if targetDir != "" {
		return interactiveFreshInstall(targetDir, resolved)
	}

	// Not in a git repo — only user-home scope is possible
	return interactiveUserOnlyInstall(resolved)
}

// firstRunSetup runs the first-run wizard for the launch paths. Ctrl-C in it
// ends the run; any other failure is a warning and the run goes on.
func firstRunSetup(flagSource string) error {
	err := maybeRunFirstRunSetup(flagSource)
	var c cancelledError
	if errors.As(err, &c) {
		return err
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s Config setup failed: %v\n", yellow("⚠"), err)
	}
	recordEffectiveClient()
	return nil
}

// staleScope pairs a scope with the newer nav-pilot release found for it.
type staleScope struct {
	scope  *InstallScope
	state  *StateFile
	latest string
}

// scopeStaleness returns the newer nav-pilot release available for a scope's
// install, or "" when the scope is current — or when staleness is not a
// question that can be asked about it.
//
// The release feed it consults publishes navikt/copilot's nav-pilot/<version>
// tags, so it only describes installs that came from there. A scope installed
// from another agentpakke has that agentpakke's versions, and offering to sync
// it to "nav-pilot/<latest>" would pull the default source's content into a
// scope that never came from it (B3/B4). Such a scope is measured against its
// own source instead ([pakkeScopeUpdate]), and synced from it.
func scopeStaleness(scope *InstallScope, state *StateFile) string {
	if !tracksDefaultSource(state) {
		return pakkeScopeUpdate(state)
	}
	assessment := assessStaleness(state.Version)
	recordFreshness("collection", scope.Name, assessment)
	if assessment.LatestVersion == "" {
		return ""
	}
	// A scope that still records a collection has a migration waiting for it,
	// and only a sync performs it. Without this a user who never syncs is
	// never asked — the startup offers a sync for a newer release and nothing
	// else, so the scope sits on the retired identity indefinitely. The
	// existing "Sync now?" prompt is the one that covers it; no new dialog.
	if versionNewer(assessment.LatestVersion, state.Version) || pendingPakkeAdoption(state) {
		return assessment.LatestVersion
	}
	return ""
}

// pendingPakkeAdoption reports whether a scope still carries a collection-era
// identity that [adoptPakkeIdentity] would rewrite onto the agentpakke name.
//
// Only the retired collections and the synthetic "(all)" count. A scope whose
// Collection is already a pakke name has nothing to migrate, and an à-la-carte
// install never claimed a collection.
func pendingPakkeAdoption(state *StateFile) bool {
	if state == nil {
		return false
	}
	return state.Collection == CollectionAll || agentpakke.IsLegacyCollection(state.Collection)
}

// syncPromptOutcome maps the sync prompt's result to what the run does next.
//
// Declining the sync skips the sync, not the launch. People run bare nav-pilot
// to get their client started, and every install goes stale the moment a
// release lands, so treating "No" as "stop" turned one release into "nav-pilot
// does nothing" for every user at once. Only Ctrl-C, a real abort, stops the
// run; any other prompt error falls through to the launch, which is what the
// user came for.
func syncPromptOutcome(err error, choice string) (sync, abort bool) {
	if errors.Is(err, huh.ErrUserAborted) {
		return false, true
	}
	return err == nil && choice == "yes", false
}

// interactiveSyncAndLaunch handles the case where at least one scope has an install.
// Checks for staleness in all scopes and offers to sync, then launches Copilot.
func interactiveSyncAndLaunch(repoScope *InstallScope, repoState *StateFile, userScope *InstallScope, userState *StateFile, resolved ResolvedConfig) error {
	// Single-line greeting with discovered scopes
	var scopeParts []string
	if repoState != nil {
		scopeParts = append(scopeParts, fmt.Sprintf("repo: %s", repoState.Collection))
	}
	if userState != nil {
		label := userState.Collection
		if label == CollectionAll {
			label = "all"
		}
		scopeParts = append(scopeParts, fmt.Sprintf("user: %s", label))
	}
	// The scopes are said when there is a question about them, or with
	// --verbose: a launch with nothing to ask says nothing.
	greeting := fmt.Sprintf("%s  %s\n", bold("🧭 nav-pilot"), dim(strings.Join(scopeParts, "  ·  ")))
	if providerpkg.Verbose {
		fmt.Print(greeting)
	}

	var stale []staleScope
	var allAgents []string

	if repoState != nil {
		if latest := scopeStaleness(repoScope, repoState); latest != "" {
			stale = append(stale, staleScope{repoScope, repoState, latest})
		}
		allAgents = append(allAgents, installedAgents(repoState)...)
	}
	if userState != nil {
		if latest := scopeStaleness(userScope, userState); latest != "" {
			stale = append(stale, staleScope{userScope, userState, latest})
		}
		allAgents = append(allAgents, installedAgents(userState)...)
	}
	allAgents = uniqueStrings(allAgents)
	// A No holds the question off for a day, as the upgrade prompt does:
	// with several releases a day, "not now" asked again on every launch
	// (#1275). The launch says nothing meanwhile.
	if markedWithin(syncDeclinedPath(), 24*time.Hour, time.Now()) {
		stale = nil
	}

	if len(stale) > 0 {
		if !providerpkg.Verbose {
			fmt.Print(greeting)
		}
		for _, s := range stale {
			if !tracksDefaultSource(s.state) {
				fmt.Printf("%s Update available for %s (%s): %s → %s\n  %s\n",
					yellow("⚠"), bold(s.state.SourceRepo), s.scope.Name, shortSHA(s.state.SourceSHA), s.latest,
					dim("Files you changed are kept as <file>.orig."))
				continue
			}
			if versionNewer(s.latest, s.state.Version) {
				fmt.Printf("%s Update available for %s (%s): %s → %s\n",
					yellow("⚠"), bold(s.state.Collection), s.scope.Name, s.state.Version, s.latest)
				continue
			}
			fmt.Printf("%s %s is retired; a sync moves the %s scope over.\n",
				yellow("⚠"), bold(s.state.Collection), s.scope.Name)
		}
		fmt.Println()

		label := "Sync now?"
		if len(stale) > 1 {
			label = "Sync all?"
		}

		var choice string
		err := huh.NewSelect[string]().
			Title(label).
			Options(
				huh.NewOption("Yes", "yes"),
				huh.NewOption("No", "no"),
			).
			Value(&choice).
			WithTheme(navTheme()).
			Run()
		doSync, abort := syncPromptOutcome(err, choice)
		if abort {
			return nil
		}
		if err == nil && !doSync {
			if p := syncDeclinedPath(); p != "" {
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				_ = os.WriteFile(p, []byte(stale[0].latest+"\n"), 0o644)
			}
			fmt.Printf("%s\n\n", dim("Not synced. Asked again in 24 hours; run nav-pilot sync --apply to do it sooner."))
		}
		if doSync {
			for _, s := range stale {
				fmt.Println()
				fmt.Printf("%s Syncing %s scope...\n", dim("→"), s.scope.Name)
				ref := "nav-pilot/" + s.latest
				if !tracksDefaultSource(s.state) {
					ref = "" // sync takes the pakke's newest release, or its default branch
				}
				if err := runWithCommandTelemetry("sync", "interactive", s.scope.Name, func() error {
					return cmdSync(s.scope, ref, "", true, false)
				}); err != nil {
					fmt.Fprintf(os.Stderr, "%s Sync failed for %s scope: %v\n", yellow("⚠"), s.scope.Name, err)
				}
			}
		}
	}

	warnRepoSkillShadows(os.Stderr, repoScope)
	return offerLaunchCopilotWithAgents(allAgents, resolved)
}

// warnRepoSkillShadows reads the repo scope's state again, since a sync may
// just have changed it, and warns about same-name skills in .agents/skills.
func warnRepoSkillShadows(w io.Writer, repoScope *InstallScope) {
	if repoScope == nil {
		return
	}
	if st, _ := readScopedState(repoScope); st != nil {
		warnAgentsSkillShadows(w, repoScope, st, false)
	}
}

// installThenLaunch is set when the install runs as the first step of a
// launch: its closing lines then say only what is left for the user, not
// "start nav-pilot", which is already happening (#1962 F13).
var installThenLaunch bool

// interactiveFreshInstall handles the case where no install exists and we're in a git repo.
// Prompts for scope first, then collection (repo) or installs everything (user).
func interactiveFreshInstall(targetDir string, resolved ResolvedConfig) error {
	installThenLaunch = true
	defer func() { installThenLaunch = false }()
	if !wizardShown {
		fmt.Println(bold("nav-pilot") + dim(" — Nav's toolkit for coding agents"))
		fmt.Println()
	}
	// Scope first, then source: the repo's declaration is one rung of the
	// source ladder, and it is only readable once we know which scope (and so
	// which repository root) the install is for.
	scope, err := promptInstallScope(targetDir)
	if err != nil {
		return err
	}
	if scope == nil {
		return cancelledError{}
	}

	fmt.Fprintln(os.Stderr, dim("Resolving source..."))
	src, err := resolveDeclaredSource(scope, "", "")
	if err != nil {
		return err
	}
	defer src.Cleanup()

	if scope.IsUser() {
		return interactiveUserInstall(src, resolved)
	}

	// Repo scope: pick a collection
	if err := interactiveRepoInstall(src, scope, "", false); err != nil {
		if errors.Is(err, errInstallCancelled) {
			return nil
		}
		return err
	}
	return offerLaunchAfterInstall(resolved)
}

// interactiveUserOnlyInstall handles fresh install when not in a git repo.
// Skips the scope picker and goes straight to user-home install.
func interactiveUserOnlyInstall(resolved ResolvedConfig) error {
	installThenLaunch = true
	defer func() { installThenLaunch = false }()
	if !wizardShown {
		fmt.Println(bold("nav-pilot") + dim(" — Nav's toolkit for coding agents"))
		fmt.Println()
	}
	fmt.Println(dim("Not in a git repository — installing to user home."))
	fmt.Fprintln(os.Stderr, dim("Resolving source..."))

	src, err := resolveSource("", "")
	if err != nil {
		return err
	}
	defer src.Cleanup()

	return interactiveUserInstall(src, resolved)
}

// interactiveUserInstall installs agents, skills & instructions to user home.
// Offers a two-step flow: install everything or customize selection.
// Called from interactiveFreshInstall and interactiveUserOnlyInstall (root command only).
//
// The root TUI has no --source flag to thread, so the cross-source guard runs
// against the configured source (B3), exactly as a bare `nav-pilot install`
// would.
func interactiveUserInstall(src *Source, resolved ResolvedConfig) error {
	scope, err := ScopeUser()
	if err != nil {
		return err
	}
	if err := interactiveUserInstallFromSource(scope, src, ""); err != nil {
		if errors.Is(err, errInstallCancelled) {
			return nil
		}
		return err
	}
	return offerLaunchAfterInstall(resolved)
}

// pickerDeclined reports whether the install picker's outcome is a user who
// said no: the explicit Cancel option, or Ctrl-C, which huh reports as
// huh.ErrUserAborted. Every other error is a picker that could not run, which
// is a failure rather than a cancellation (#802).
func pickerDeclined(choice string, err error) bool {
	return choice == "cancel" || errors.Is(err, huh.ErrUserAborted)
}

// hasManagedFiles reports whether a scope's state records files nav-pilot
// installed, which is what makes an install a re-install: the installer then
// force-updates its own files instead of treating them as conflicts.
func hasManagedFiles(state *StateFile) bool {
	return state != nil && len(state.Files) > 0
}

// interactiveUserInstallFn is the user-scope install picker, overridable in
// tests so a path that must not prompt can prove it never reaches one.
var interactiveUserInstallFn = interactiveUserInstallFromSource

// interactiveUserInstallFromSource is the shared implementation for user-scope interactive install.
// Used by both the root `nav-pilot` command and `nav-pilot install --user`.
//
// flagSource is the raw --source value, or "" when the caller is a TUI flow
// that has none: the B3 guard must see the same input here as it does on the
// non-interactive install paths, or picking a scope in a prompt would be a way
// around it.
func interactiveUserInstallFromSource(scope *InstallScope, src *Source, flagSource string) error {
	if err := guardScopeSource(scope, flagSource); err != nil {
		return err
	}
	// Before the item picker: a payload-only agentpakke has nothing to select
	// from — what it installs is a pinned revision of its payloads, not files.
	if payloadOnly(src) {
		return installPakkePin(scope, src, false, false)
	}

	// The picker offers what the install installs: what the pakke reuses is on
	// the list, and what the repo's declaration leaves out is not. Listing only
	// the top pakke's items meant the inherited ones could not be deselected
	// because they were never on the list (#844); offering the items the
	// declaration excludes meant the picker showed a set the install was not
	// going to deliver (#869).
	_, bases, manifest, err := composedContentsFor(scope, src, CollectionAll)
	if err != nil {
		return err
	}
	defer bases.cleanup()

	if scopeItemCount(scope, manifest) == 0 {
		return fmt.Errorf("nothing in the source that %s can hold", scope.Label())
	}
	total := len(manifest.Agents) + len(manifest.Skills) + len(manifest.Instructions)

	// Check for existing install to pre-select items
	existingState, _ := readScopedState(scope)

	var skippedItems []InstalledFile

	if isInteractive() && freshInstall() {
		// A new install takes the whole agentpakke without the picker
		// (#2781). Nav's own hooks need no question; hooks from another
		// source are asked about unless the command line already said yes.
		incoming := installConsentRequired
		defer func() { installConsentRequired = incoming }()
		installConsentRequired = len(manifest.Hooks) > 0 &&
			!sameSourceRepo(src.Repo, defaultSourceRepo) && !installConsentGiven
	} else if isInteractive() {
		fmt.Println()
		// Hooks are named in the question: they are scripts the client runs
		// on every matching tool call, outside the cplt sandbox.
		title := fmt.Sprintf("Install %d agents, skills & instructions to ~/.copilot?", total)
		description := ""
		everything := total
		if n := len(manifest.Hooks); n > 0 {
			title = fmt.Sprintf("Install %d agents, skills & instructions and %d hooks to ~/.copilot?", total, n)
			description = fmt.Sprintf("Hooks run outside the sandbox on every matching tool call: %s", strings.Join(manifest.Hooks, ", "))
			everything += n
		}
		var installChoice string
		err = runField(huh.NewSelect[string]().
			Title(title).
			Description(description).
			Options(
				huh.NewOption(fmt.Sprintf("Install everything (%d items)", everything), "all"),
				huh.NewOption("Customize selection", "custom"),
				huh.NewOption("Cancel", "cancel"),
			).
			Value(&installChoice))
		if pickerDeclined(installChoice, err) {
			fmt.Println(dim("Cancelled."))
			return errInstallCancelled
		}
		// A picker that could not run is not a user who declined. Reporting it
		// as "Cancelled." installed nothing and exited zero, so a CI job or a
		// backgrounded shell where isInteractive() is true but nothing can
		// answer looked like a successful no-op (#802).
		if err != nil {
			return fmt.Errorf("could not show the install picker: %w\n\n  Install without it:  %s",
				err, bold("nav-pilot install <name> --user"))
		}

		// The question above named the hooks, and this was the answer.
		installConsentRequired = false
		if installChoice == "custom" {
			selected, skipped, pickerErr := interactiveItemPicker(manifest, existingState, scope)
			if pickerErr != nil {
				return pickerErr
			}
			if selected == nil {
				fmt.Println(dim("Cancelled."))
				return errInstallCancelled
			}
			manifest = selected
			skippedItems = skipped
		}
	}

	// If re-installing (existing state), force-update managed files
	forceUpdate := hasManagedFiles(existingState)

	fmt.Println()
	return installAllFromSource(scope, src, manifest, false, forceUpdate, false, skippedItems...)
}

// buildPickerDefaults determines which items should be pre-selected in the picker.
// For a fresh install (no existing state): all items are selected.
// For a re-install: items active in state are selected, ignored items are not,
// and new items not in state are selected (so users discover new additions).
func buildPickerDefaults(full *Manifest, existingState *StateFile, scope *InstallScope) map[string][]string {
	defaults := make(map[string][]string)

	hasExisting := hasManagedFiles(existingState)
	if !hasExisting {
		// Fresh install: all selected
		defaults["agents"] = append([]string{}, full.Agents...)
		defaults["skills"] = append([]string{}, full.Skills...)
		defaults["instructions"] = append([]string{}, full.Instructions...)
		return defaults
	}

	// Build sets of active and ignored paths from state
	activeSet := make(map[string]bool)
	ignoredSet := make(map[string]bool)
	for _, f := range existingState.Files {
		if f.Status == fileStatusIgnored {
			ignoredSet[f.Path] = true
		} else {
			activeSet[f.Path] = true
		}
	}

	// Helper: check if an item should be selected
	isSelected := func(kind *ArtifactKind, name string) bool {
		relPath := kind.RelPathForName(scope, name)
		if ignoredSet[relPath] {
			return false // explicitly ignored
		}
		if activeSet[relPath] {
			return true // actively installed
		}
		return true // new item not in state: default to selected
	}

	type group struct {
		key   string
		kind  *ArtifactKind
		names []string
	}
	for _, g := range []group{
		{"agents", KindAgent, full.Agents},
		{"skills", KindSkill, full.Skills},
		{"instructions", KindInstruction, full.Instructions},
	} {
		for _, name := range g.names {
			if isSelected(g.kind, name) {
				defaults[g.key] = append(defaults[g.key], name)
			}
		}
	}
	return defaults
}

// interactiveItemPicker shows multiselect pickers for each artifact category.
// Returns a manifest containing only the selected items, ignored entries for
// deselected items, or (nil, nil, nil) if cancelled.
// Must be called from an interactive context (isInteractive() == true).
func interactiveItemPicker(full *Manifest, existingState *StateFile, scope *InstallScope) (*Manifest, []InstalledFile, error) {
	if !isInteractive() {
		return nil, nil, fmt.Errorf("interactive item picker requires a terminal")
	}

	defaults := buildPickerDefaults(full, existingState, scope)

	type pickerGroup struct {
		label string
		key   string
		kind  *ArtifactKind
		names []string
	}
	groups := []pickerGroup{
		{"Agents", "agents", KindAgent, full.Agents},
		{"Skills", "skills", KindSkill, full.Skills},
		{"Instructions", "instructions", KindInstruction, full.Instructions},
	}

	selected := &Manifest{
		Name:        full.Name,
		Description: full.Description,
	}

	for _, g := range groups {
		if len(g.names) == 0 {
			continue
		}

		var options []huh.Option[string]
		for _, name := range g.names {
			options = append(options, huh.NewOption(name, name))
		}

		chosen := defaults[g.key]
		err := huh.NewMultiSelect[string]().
			Title(fmt.Sprintf("%s (%d available)", g.label, len(g.names))).
			Options(options...).
			Value(&chosen).
			WithTheme(navTheme()).
			Run()
		if err != nil {
			return nil, nil, nil // user cancelled
		}

		switch g.kind {
		case KindAgent:
			selected.Agents = chosen
		case KindSkill:
			selected.Skills = chosen
		case KindInstruction:
			selected.Instructions = chosen
		}
	}

	totalSelected := len(selected.Agents) + len(selected.Skills) + len(selected.Instructions)
	totalAvailable := len(full.Agents) + len(full.Skills) + len(full.Instructions)

	if totalSelected == 0 {
		fmt.Println(dim("No items selected."))
		return nil, nil, nil
	}

	fmt.Println()
	fmt.Printf("%s Selected %d of %d items.\n", dim("→"), totalSelected, totalAvailable)

	skippedItems := computeSkippedItems(full, selected, scope)
	return selected, skippedItems, nil
}

// computeSkippedItems returns InstalledFile entries for items in full but not in selected.
// These are stored as ignored in the state file so sync and detectNewItems skip them.
func computeSkippedItems(full, selected *Manifest, scope *InstallScope) []InstalledFile {
	selectedSet := make(map[string]bool)
	for _, name := range selected.Agents {
		selectedSet["agent:"+name] = true
	}
	for _, name := range selected.Skills {
		selectedSet["skill:"+name] = true
	}
	for _, name := range selected.Instructions {
		selectedSet["instruction:"+name] = true
	}

	var skipped []InstalledFile
	addSkipped := func(kind *ArtifactKind, names []string) {
		for _, name := range names {
			if selectedSet[kind.Name+":"+name] {
				continue
			}
			skipped = append(skipped, InstalledFile{
				Path:   kind.RelPathForName(scope, name),
				Hash:   "",
				Status: fileStatusIgnored,
			})
		}
	}
	addSkipped(KindAgent, full.Agents)
	addSkipped(KindSkill, full.Skills)
	addSkipped(KindInstruction, full.Instructions)
	return skipped
}

// interactiveRepoInstall handles repo-scope collection picker flow.
//
// flagSource is the raw --source value, or "" for the root TUI, which has none
// (see interactiveUserInstallFromSource).
func interactiveRepoInstall(src *Source, scope *InstallScope, flagSource string, force bool) error {
	if err := guardScopeSource(scope, flagSource); err != nil {
		return err
	}

	// The same rule interactiveUserInstallFromSource applies, and the same trap
	// #814 hit on the --all bypass: a re-install refreshes the files nav-pilot
	// already manages. Taking only --force here would let `install --repo`
	// quietly stop updating them once it stopped asking for a scope (#820).
	state, _ := readScopedState(scope)
	force = force || hasManagedFiles(state)

	// A manifest-bearing source supersedes collections: there is exactly one
	// thing to install, so there is nothing to pick.
	if name := pakkeInstallName(src); name != "" {
		return cmdInstallFromSource(name, src, scope, false, force, false)
	}

	names, err := listCollectionDirs(src.Dir)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("no collections found")
	}

	// Build collection options
	var options []huh.Option[string]
	for _, name := range names {
		m, err := loadManifest(src.Dir, name)
		if err != nil {
			continue
		}
		total := manifestItemCount(m)
		label := fmt.Sprintf("%-20s %s (%d items)", name, m.Description, total)
		options = append(options, huh.NewOption(label, name))
	}

	if len(options) == 0 {
		return fmt.Errorf("no valid collections found")
	}

	// Select collection
	var selected string
	err = huh.NewSelect[string]().
		Title("Choose collection").
		Options(options...).
		Value(&selected).
		WithTheme(navTheme()).
		Run()
	if err != nil {
		return errInstallCancelled // user cancelled
	}

	// Show preview with contents
	m, err := loadManifest(src.Dir, selected)
	if err != nil {
		return err
	}
	fmt.Println()
	fmt.Printf("%s %s — %s\n", dim("→"), bold(selected), m.Description)
	printManifestContents(m)
	fmt.Println()

	// Confirm install
	var installChoice string
	err = huh.NewSelect[string]().
		Title(fmt.Sprintf("Install %s to %s?", selected, scope.Label())).
		Options(
			huh.NewOption("Yes", "yes"),
			huh.NewOption("No", "no"),
		).
		Value(&installChoice).
		WithTheme(navTheme()).
		Run()
	if err != nil || installChoice != "yes" {
		fmt.Println(dim("Cancelled."))
		return errInstallCancelled
	}

	// Install using the already-resolved source (avoid redundant git clone)
	fmt.Println()
	return cmdInstallFromSource(selected, src, scope, false, force, false)
}

// promptInstallScopeFn is the scope prompt, overridable in tests so a cancelled
// prompt can be exercised without a terminal.
var promptInstallScopeFn = promptInstallScope

// askInstallScope is "where to install?": a new install's own answer without
// a question (#2781), else the prompt.
func askInstallScope(targetDir string) (*InstallScope, error) {
	if freshInstall() {
		return freshInstallScope(targetDir)
	}
	return promptInstallScopeFn(targetDir)
}

// promptInstallScope asks the user where to install: repo or user home.
// Returns (nil, nil) only when the user cancels; a prompt that could not run
// (no usable TTY) returns its error so callers can fall back instead of
// pretending the user said no.
// freshInstallScope is a new install's answer to "where to install?": user
// scope, unless the repo has a lock file (#2781). --repo never reaches here.
// A lock file that does not parse picks repo too, so its error is reported
// instead of skipped.
func freshInstallScope(targetDir string) (*InstallScope, error) {
	repo := ScopeRepo(targetDir)
	if d, err := scopeDeclaration(repo); d != nil || err != nil {
		return repo, nil
	}
	return ScopeUser()
}

func promptInstallScope(targetDir string) (*InstallScope, error) {
	if !isInteractive() {
		// Non-interactive: default to repo scope
		return ScopeRepo(targetDir), nil
	}
	if freshInstall() {
		return freshInstallScope(targetDir)
	}
	var choice string
	err := runField(huh.NewSelect[string]().
		Title("Where to install?").
		Options(
			huh.NewOption("This repo (.github/) — agents and prompts, commit and push to enable", "repo"),
			huh.NewOption("User home (~/.copilot/) — agents, skills & instructions across all repos", "user"),
		).
		Value(&choice))
	if err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return nil, nil // user cancelled
		}
		return nil, err
	}

	switch choice {
	case "repo":
		return ScopeRepo(targetDir), nil
	case "user":
		return ScopeUser()
	default:
		return nil, fmt.Errorf("invalid selection: %q", choice)
	}
}

func uniqueStrings(s []string) []string {
	seen := make(map[string]bool)
	var result []string
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			result = append(result, v)
		}
	}
	sort.Strings(result)
	return result
}

// printManifestContents prints the contents of a manifest in a readable format.
// Shows each category with names, truncating long lists with "...".
func printManifestContents(m *Manifest) {
	const maxItems = 8
	printCategory := func(label string, items []string) {
		if len(items) == 0 {
			return
		}
		display := items
		suffix := ""
		if len(items) > maxItems {
			display = items[:maxItems]
			suffix = fmt.Sprintf(", … (%d total)", len(items))
		}
		fmt.Printf("  %-16s %s%s\n", dim(fmt.Sprintf("%d %s:", len(items), label)),
			strings.Join(display, ", "), dim(suffix))
	}
	printCategory("agents", m.Agents)
	printCategory("skills", m.Skills)
	printCategory("instructions", m.Instructions)
	printCategory("prompts", m.Prompts)
	printCategory("hooks", m.Hooks)
	printCategory("extensions", m.Extensions)
}

// installedAgents extracts agent names from the state file's installed files.
// Agent files follow the pattern .github/agents/<name>.agent.md.
func installedAgents(state *StateFile) []string {
	var agents []string
	for _, f := range state.Files {
		base := filepath.Base(f.Path)
		if !strings.HasSuffix(base, ".agent.md") {
			continue
		}
		dir := filepath.Dir(f.Path)
		if dir == filepath.Join(".github", "agents") || dir == "agents" {
			name := strings.TrimSuffix(base, ".agent.md")
			agents = append(agents, name)
		}
	}
	sort.Strings(agents)
	return agents
}

func launchClient(resolved ResolvedConfig) (err error) {
	providerpkg.DevMCPWarn()
	// Before anything is touched: a refusal here launches nothing.
	if resolved.ExtraArgs, err = sessionClientArgs(resolved.Client, resolved.Session, resolved.ExtraArgs); err != nil {
		return err
	}
	if err := removeUnusableRtkHook(resolved.Client); err != nil {
		return fmt.Errorf("removing unusable rtk hook: %w", err)
	}
	syncBuiltinHooks(resolved)
	if resolved.Client == "copilot" {
		id, add := copilotSessionArgs(resolved.ExtraArgs)
		if add != nil && !providerpkg.CopilotTakesSessionID() {
			// Before 1.0.51 the flag is unknown and the launch would fail:
			// launch as before, and count no session.
			id, add = "", nil
		}
		resolved.ExtraArgs = append(slices.Clone(resolved.ExtraArgs), add...)
		// Counted only once the client ran, exit status aside: a launch
		// refused before it starts has no session of its own, and a resumed
		// session without its baseline would count its history (#1639).
		if id != "" && baselineCopilotSession(hookStateDir(), id) {
			defer func() {
				var exit *exec.ExitError
				if err == nil || errors.As(err, &exit) {
					copilotSessionIDs = append(copilotSessionIDs, id)
				}
			}()
		}
	}
	defer func() { stopSourceRefresh() }()
	// Before the launch vector is built: the flags derive from the record
	// this may write (provider/mcp_hosts.go).
	// One question per launch: the trust review first, strict next time.
	maybeTrustNudge(resolved.ProjectDir)
	maybeGradleLocalhost(resolved.ProjectDir)
	offerLeaveStrict()
	noteMCPHostConsent(resolved.Client, false)
	probeMCPLoopback(os.Stderr, "", resolved.Client)
	handled, err := tryPakkeLaunch(resolved)
	if err != nil {
		return err
	}
	if handled {
		return nil
	}
	// One boundary for every launch that reaches a client: tryPakkeLaunch has
	// either handled the launch itself or set the active pakke, so the roster
	// is whatever this launch will really use. Checking inside a single branch
	// left the legacy paths — no source configured, a manifest-less source —
	// passing an undeclared --persona straight to the client (#798).
	// Same boundary, and first of the three: an agentpakke that declares no
	// agent for this client has no persona to resolve, and saying that in its
	// own words beats ResolvePersona's answer about a --persona the user may
	// never have passed (#799).
	if err := providerpkg.CheckPakkeAgentless(resolved.Client); err != nil {
		return err
	}
	if _, err := providerpkg.ResolvePersona(resolved.Client, resolved.Persona); err != nil {
		return err
	}
	// Same boundary, same reason: a Tier 1 pakke declaring a client version range
	// had it validated and then ignored, because only the staged Tier 2 path
	// enforced it (#800).
	if err := providerpkg.CheckPakkeClientCompatibility(resolved.Client); err != nil {
		return err
	}
	p, err := providerFor(resolved.Client)
	if err != nil {
		return err
	}
	persona := resolved.Persona
	if persona == "" {
		persona = providerpkg.PrimaryAgent(resolved.Client)
	}
	// Inside the provider launch, once this launch has written the client's
	// context: before that the agent file on disk is the previous launch's,
	// and a changed pin would be asked about one launch late (#1931).
	resolved.BeforeClientStart = func(r ResolvedConfig) ResolvedConfig {
		r = maybeModelNudge(r, persona, "")
		printModelNotice(r)
		return r
	}
	beginSession(resolved.Client)
	return p.Launch(resolved)
}

// sessionClient is the client a coding session was started with in this
// process, "" when none was: the survey prompt follows only a real session.
var sessionClient string

// armNudges is set by the interactive launch, the one path that ends with the
// survey prompt and the news line; nudgesReady is set once such a session
// starts (see startNudgePrep).
var (
	armNudges   bool
	nudgesReady func() bool
)

// beginSession records that a coding session is starting with client, and
// starts the survey and news fetches it ends with.
func beginSession(client string) {
	sessionClient = client
	// Send what the launch recorded while the session starts, not ten
	// seconds into it.
	if f, ok := telemetry.(interface{ ForceFlush(context.Context) error }); ok {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = f.ForceFlush(ctx)
		}()
	}
	if armNudges && nudgesReady == nil {
		nudgesReady = startNudgePrep(client)
	}
}

// cpltInstallHint is how to get the sandbox, on either package manager.
var cpltInstallHint = domain.CpltInstallHint(domain.PkgBrew) + " (or " + domain.CpltInstallHint(domain.PkgApt) + ")"

// launchDirTooBroad reports whether the launch would sandbox the home
// directory or /, which cplt refuses as too broad.
func launchDirTooBroad(projectDir string) bool {
	dir := projectDir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	dir, _ = filepath.Abs(dir)
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	if dir == "/" {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	if h, err := filepath.EvalSymlinks(home); err == nil {
		home = h
	}
	return dir == home
}

// launchDecision is what offerLaunchCopilot should do about launching.
type launchDecision int

const (
	launchSkipUnavailable launchDecision = iota // client binary missing: warn, don't launch
	launchSkipOptedOut                          // auto_launch = false: name the command, don't launch
	launchSkipQuiet                             // no terminal: do nothing
	launchGo                                    // launch
)

// decideLaunch maps the post-install state to a launch decision. autoLaunch is
// the resolved auto_launch setting; false means the user opted out and nothing
// is ever launched, only the command to run is printed. sandboxed is false
// when cplt is missing: nav-pilot never launches a client without it.
// Without a terminal nothing is ever launched — and nothing is printed either,
// so scripted runs stay as quiet as they were before the launch warnings.
func decideLaunch(available, autoLaunch, sandboxed, interactive bool) launchDecision {
	switch {
	case !interactive:
		return launchSkipQuiet
	case !available, !sandboxed:
		return launchSkipUnavailable
	case !autoLaunch:
		return launchSkipOptedOut
	default:
		return launchGo
	}
}

// offerLaunchCopilot launches the configured agent after install. Nothing here
// asks: a healthy setup launches, a missing binary or a missing cplt is
// warned about and not launched, and auto_launch = false
// prints the command to run instead of launching anything.
//
// A launch that fails is returned, not only printed: the launch is the last
// step of every path that reaches here, and a warning with exit status 0 left
// scripts unable to tell a client that never started from one that ran. A
// client that ran and exited non-zero comes back as its *exec.ExitError, so
// exitCodeFor passes its status through; anything else exits 1.
func offerLaunchCopilot(resolved ResolvedConfig) error {
	return offerLaunch(resolved, false)
}

func offerLaunch(resolved ResolvedConfig, installed bool) error {
	p, err := providerFor(resolved.Client)
	if err != nil {
		return err
	}

	sandboxed := true
	cmdName := resolved.Client // opencode and pi are launched under their own name
	if resolved.Client == "opencode" || resolved.Client == "copilot" {
		_, name := findCopilotCLI()
		sandboxed = name == "cplt"
		if resolved.Client == "copilot" {
			cmdName = "cplt"
			if name != "" {
				cmdName = name
			}
		}
	}

	// No terminal (or an explicit launch, which asks nothing), but a prompt
	// after "--": `nav-pilot -- -p "…"` or `nav-pilot --sync -- -p "…"` from
	// CI or a script. That launches, sandboxed, with cplt's --yes standing in
	// for the confirmation nobody can answer (withCpltConfirmation). Anything
	// short of that launch is an error: the caller asked for a prompt to run,
	// and exit 0 without running it read as success.
	interactive := isInteractive()
	headless := !interactive && resolved.DashDash
	decision := decideLaunch(p.Available(), resolved.AutoLaunch, sandboxed, interactive || headless)
	if decision == launchSkipQuiet {
		return nil
	}
	if headless && decision != launchGo {
		return headlessRefusal(decision, p, missingCommand(resolved.Client, cmdName), startCommand(resolved))
	}
	// Launching from $HOME (or /): cplt refuses it as too broad, and a first
	// run from a fresh terminal lands exactly there. Say where to go instead.
	if decision == launchGo && launchDirTooBroad(resolved.ProjectDir) {
		msg := "cd into a project and run nav-pilot, or pass --project-dir <dir>."
		if installed {
			fmt.Printf("\n%s Installed. %s\n", green("✓"), msg)
			return nil
		}
		fmt.Fprintf(os.Stderr, "Not launching from your home directory: the sandbox would cover all of it. %s\n", msg)
		if headless {
			return &exitCode{code: ExitError}
		}
		return nil
	}

	// A line apart from what came before, for what follows: nothing does on a
	// plain launch.
	if providerpkg.Verbose || decision != launchGo {
		fmt.Println()
	}
	switch decision {
	case launchSkipUnavailable:
		// A prompt after "--" asked for a run that cannot happen: fail, so a
		// script does not read exit 0 as success. Bare nav-pilot stays exit 0.
		var skipped error
		if resolved.DashDash {
			skipped = &exitCode{code: ExitError}
		}
		if resolved.Client == "copilot" {
			switch _, name := providerpkg.FindCopilotCLI(); name {
			case "cplt":
				fmt.Fprintf(os.Stderr, "%s Nothing was launched: %s\n", yellow("⚠"), providerpkg.CopilotMissingBehindCplt())
				return skipped
			case "":
				fmt.Fprintf(os.Stderr, "%s Neither copilot nor cplt is installed, so nothing was launched.\n%s\n", yellow("⚠"), copilotInstallHint())
				if !opencodeInstalled() && opencodePlatform() {
					if cmd := opencodeInstallCommand(); cmd != "" {
						fmt.Fprintf(os.Stderr, "  Or use opencode: %s, then %s\n", bold(cmd), bold("nav-pilot config set client opencode"))
					} else {
						fmt.Fprintf(os.Stderr, "  Or use opencode: install %s, run %s, then %s\n", opencodeNeeds(), opencodeCommands(), bold("nav-pilot config set client opencode"))
					}
				}
				return skipped
			}
		}
		if missingCommand(resolved.Client, resolved.Client) == "cplt" {
			fmt.Fprintf(os.Stderr, "%s cplt (the sandbox) is not installed, and %s only launches inside it. Install it: %s\n",
				yellow("⚠"), resolved.Client, bold(cpltInstallHint))
			return skipped
		}
		if resolved.Client == "opencode" && !opencodePlatform() {
			fmt.Fprintf(os.Stderr, "%s %s, so nothing was launched.\n", yellow("⚠"), opencodeOffPlatform)
			return skipped
		}
		fmt.Fprintf(os.Stderr, "%s %s is not installed, so nothing was launched. %s\n",
			yellow("⚠"), resolved.Client, installAdvice(resolved.Client))
		return skipped
	case launchSkipOptedOut:
		fmt.Println(dim(fmt.Sprintf("Not launching (auto_launch = false). Start it yourself with: %s", startCommand(resolved))))
		return nil
	}

	// The provider prints the --verbose "Launching …" line; a second one here
	// said the same thing twice.
	if err := runWithCommandTelemetry("launch", telemetryMode(), "none", func() error {
		return launchClient(resolved)
	}); err != nil {
		var c cancelledError
		var ec *exitCode
		if errors.As(err, &c) || errors.As(err, &ec) {
			return err
		}
		return fmt.Errorf("launch failed: %w", err)
	}
	return nil
}

// installAdvice is the sentence that tells how to install client. For opencode
// on a machine with no installer it names what to install first.
func installAdvice(client string) string {
	if client == "opencode" && opencodeInstallCommand() == "" {
		return "Install " + opencodeNeeds() + ", then run " + opencodeCommands() + "."
	}
	return "Install it: " + bold(clientInstallCommand(client))
}

func clientInstallCommand(client string) string {
	switch client {
	case "opencode":
		return opencodeInstallCommand()
	case "pi":
		return "npm i -g @earendil-works/pi-coding-agent"
	default:
		return cpltInstallHint
	}
}

// copilotInstallHint names both installs a copilot launch needs when neither
// is there, one indented line each so each command pastes on its own. cplt
// does not bring copilot: it starts the copilot on PATH.
func copilotInstallHint() string {
	return fmt.Sprintf("  Install the Copilot CLI: %s\n  Install cplt (the sandbox): %s",
		bold(providerpkg.CopilotInstallCommand), bold(cpltInstallHint))
}

// startCommand is the command that starts what auto_launch = false did not:
// nav-pilot itself for the session it would have launched, or the client in
// the same sandbox scope, with the agent it would have started.
func startCommand(resolved ResolvedConfig) string {
	// Always cplt, even when it is missing: naming the bare client would
	// point at a session without the sandbox.
	dir := resolved.ProjectDir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	dir, _ = filepath.Abs(dir)
	cmd := fmt.Sprintf("cplt --project-dir %s --agent %s", shellQuote(dir), resolved.Client)
	self := "nav-pilot --auto-launch"
	for _, f := range resolved.CpltFlags {
		if providerpkg.IsCpltSupervisorFlag(f) {
			continue
		}
		cmd += " " + shellQuote(f)
		self += " --cplt " + shellQuote(f)
	}
	// The client arguments too: a hint that drops them starts another session.
	if resolved.DashDash {
		self += " --"
	}
	for _, a := range resolved.ExtraArgs {
		if resolved.DashDash {
			self += " " + shellQuote(a)
		} else {
			self += " --client-arg " + shellQuote(a)
		}
	}
	persona := resolved.Persona
	if persona == "" {
		persona = providerpkg.PrimaryAgent(resolved.Client)
	}
	var client []string
	if persona != "" && resolved.Client != "pi" {
		client = append(client, "--agent", persona)
	}
	client = append(client, resolved.ExtraArgs...)
	if len(client) > 0 {
		cmd += " --"
		for _, a := range client {
			cmd += " " + shellQuote(a)
		}
	}
	return self + ", or " + cmd
}

// shellQuote makes s one word for a POSIX shell, quoting it only when it
// needs it.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-:+@") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// missingCommand is what to name when client cannot launch: cplt when the
// client's own binary is there, since every client needs cplt; otherwise name.
func missingCommand(client, name string) string {
	if _, err := exec.LookPath(client); err == nil {
		return "cplt"
	}
	return name
}

// offerLaunchAfterInstall is offerLaunchCopilot at the end of an install:
// the same launch, and from $HOME it says the install worked before saying
// where to launch from.
func offerLaunchAfterInstall(resolved ResolvedConfig) error {
	return offerLaunch(resolved, true)
}

// headlessRefusal says why a launch with no terminal and a prompt after "--"
// does not run, and exits 1, so a CI job cannot mistake a dropped prompt for
// one that ran.
func headlessRefusal(decision launchDecision, p Provider, missing, start string) error {
	switch decision {
	case launchSkipUnavailable:
		if p.ID() == "copilot" {
			_, name := providerpkg.FindCopilotCLI()
			if name == "cplt" {
				fmt.Fprintf(os.Stderr, "Not launching: %s\n", providerpkg.CopilotMissingBehindCplt())
				break
			}
			if name == "" {
				fmt.Fprintf(os.Stderr, "Not launching: neither copilot nor cplt is installed.\n%s\n", copilotInstallHint())
				break
			}
		}
		if missing == "opencode" && !opencodePlatform() {
			fmt.Fprintf(os.Stderr, "%s, so nothing was launched.\n", opencodeOffPlatform)
			break
		}
		fmt.Fprintf(os.Stderr, "Not launching: %s is not installed. %s\n", missing, installAdvice(missing))
	case launchSkipOptedOut:
		fmt.Fprintf(os.Stderr, "Not launching: auto_launch = false. Start it yourself with: %s\n", start)
	}
	return &exitCode{code: ExitError}
}

// offerLaunchCopilotWithAgents is offerLaunchCopilot for callers that have the
// installed agent list at hand; the launch config already carries the persona,
// so the list is unused.
func offerLaunchCopilotWithAgents(agents []string, resolved ResolvedConfig) error {
	_ = agents
	return offerLaunchCopilot(resolved)
}
