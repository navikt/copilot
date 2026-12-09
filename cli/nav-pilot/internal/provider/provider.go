package provider

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/navikt/copilot/cli/nav-pilot/internal/artifacts"
	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/local"
	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
	"github.com/navikt/copilot/cli/nav-pilot/internal/telemetry"
)

// FetchLatestVersion can be injected by package main for staleness checks.
var FetchLatestVersion func() (string, string, error)

var telemetryRecorder telemetry.Recorder = telemetry.NoopRecorder{}

// ProviderSyncResult captures the outcome of a provider-driven context sync.
// Managed is true when the provider has existing managed context and ran the sync.
// Err is non-nil when the sync ran but encountered an error.
type ProviderSyncResult struct {
	Managed bool
	Err     error
	// Removed and Kept are files an earlier sync wrote that the source no
	// longer ships: removed, or on a dry run to be removed, and kept because
	// they changed since. Paths are relative to the provider's context dir.
	Removed []string
	Kept    []string
	// Skipped are repo skills not copied because the client reads the
	// project's own copy.
	Skipped []string
}

// ProviderContextStatus holds the data needed to display provider context status.
// Returned by Provider.ContextStatus; nil means the provider has no managed context.
type ProviderContextStatus struct {
	State     *domain.StateFile
	OutputDir string
	ScopeName string
}

// Provider is the strategy abstraction for a coding-agent backend.
type Provider interface {
	ID() string
	DisplayName() string
	Available() bool
	Launch(resolved domain.ResolvedConfig) error
	DefaultModel() string
	KnownModels() []domain.ModelChoice
	ValidateModel(model string) error
	ModelAdvisory(model string) string
	UnsupportedConfigWarnings(resolved domain.ResolvedConfig) []string
	// Bootstrap materializes the provider's context for a config that has not
	// launched yet. It takes the resolved config rather than a bare source
	// string because ResolvedConfig.Source is the *effective* source — flag over
	// config file over built-in default — and a provider that is handed the raw
	// --source flag resolves the built-in default whenever nobody typed one
	// (#813).
	Bootstrap(resolved domain.ResolvedConfig) (string, error)
	// SyncContext writes nothing unless apply is set.
	SyncContext(ref, sourceRepo string, apply, jsonOutput, hasPrevOutput bool) ProviderSyncResult
	ContextStatus() *ProviderContextStatus
	PrintContextStatus()
	PrintSystemDiagnostics()
}

// openCodeModelFormatExample is a valid provider/model id shown in error and
// advisory text. It is not a default: opencode gets no forced model unless a
// user or an agentpakke names one (see [ToOpenCodeModel]), so there is no
// single id to point to — this is just a well-formed example.
const openCodeModelFormatExample = openCodeProviderPrefix + "claude-opus-5.5"

// openCodeProviderPrefix is the opencode provider that cplt authenticates
// opencode against. Bare Copilot-style model ids are mapped under it.
const openCodeProviderPrefix = domain.OpenCodeProviderPrefix

// knownCopilotModels is the curated model list. It lives in internal/domain
// rather than here because internal/artifacts needs the same Label-to-ID
// pairing when it materializes an agent's model line, and artifacts cannot
// import this package (provider imports artifacts). domain is the leaf both
// already depend on, and it is where domain.ModelChoice is declared.
var knownCopilotModels = domain.KnownCopilotModels

// knownOpenCodeModels mirrors knownCopilotModels under the github-copilot
// provider prefix, so a bare Copilot id never triggers the opencode advisory
// after ToOpenCodeModel mapping.
var knownOpenCodeModels = func() []domain.ModelChoice {
	models := make([]domain.ModelChoice, 0, len(knownCopilotModels))
	for _, m := range knownCopilotModels {
		if m.ID == "auto" {
			continue
		}
		models = append(models, domain.ModelChoice{ID: openCodeProviderPrefix + m.ID, Label: m.Label})
	}
	return models
}()

// legacyOpenCodeAutoAlias was the documented Nav default for opencode before
// opencode's rejection of "auto" was discovered. opencode has no auto-routing
// and rejects it as an unknown model, so every path that can produce or
// receive it — a user's own config, an agentpakke's declaration — treats it
// as equivalent to unset. A fourth path, an agent's own materialized
// frontmatter model (opencode TUI: that overrides the session flag), does not
// go through this constant at all — it is excluded separately in
// domain.OpenCodeModelForLabel, the only place that writes it.
const legacyOpenCodeAutoAlias = openCodeProviderPrefix + "auto"

// isOpenCodeUnsetModel reports whether model names nothing meaningful for
// opencode: empty, "auto" (a Copilot CLI concept opencode doesn't have), or
// the legacy alias. Trimmed first, so callers do not have to. Shared between
// ToOpenCodeModel (what actually resolves the flag) and resolvedModelOrigin
// (what the launch notice attributes it to), so the two cannot drift apart on
// which inputs count as "the user didn't really name a model".
func isOpenCodeUnsetModel(model string) bool {
	model = strings.TrimSpace(model)
	return model == "" || model == "auto" || model == legacyOpenCodeAutoAlias
}

// ToOpenCodeModel maps a configured model id to an opencode model id for the
// github-copilot provider that cplt connects opencode to. Empty, "auto", and
// the legacy alias all resolve through openCodeDefaultModel, which returns ""
// unless an agentpakke names a concrete model — opencode picks a sensible,
// account-aware model on its own when given none (verified live), so
// nav-pilot no longer forces one. Ids that already carry a provider ("/")
// pass through; bare Copilot-style ids (e.g. "claude-opus-5.5") gain the
// github-copilot prefix.
func ToOpenCodeModel(model string) string {
	if isOpenCodeUnsetModel(model) {
		return openCodeDefaultModel()
	}
	model = domain.ReplaceRetiredCopilotModel(strings.TrimSpace(model))
	// Before the provider-qualified pass-through below: a local model id is
	// publisher/repo, so it already contains a slash and would otherwise be
	// handed to opencode as a provider it does not have. False whenever local
	// dispatch is off, which is what keeps every existing mapping intact.
	if local.IsLocal(model) {
		return LocalProviderID + "/" + model
	}
	if strings.Contains(model, "/") {
		return model
	}
	return openCodeProviderPrefix + model
}

// openCodeSessionModelForLocalDispatch returns the effective session model in
// the form local dispatch understands. ToOpenCodeModel resolves an unset user
// model through the active agentpakke, but qualifies known local models as
// mlx/<id> for opencode. The local package catalogue stores the underlying id.
func openCodeSessionModelForLocalDispatch(model string) string {
	effective := ToOpenCodeModel(model)
	if id, ok := strings.CutPrefix(effective, LocalProviderID+"/"); ok {
		if _, known := local.Lookup(id); known {
			return id
		}
	}
	return effective
}

func isKnownCopilotModel(id string) bool {
	return domain.IsKnownCopilotModel(id)
}

func knownCopilotModelIDs() string {
	ids := make([]string, len(knownCopilotModels))
	for i, m := range knownCopilotModels {
		ids[i] = m.ID
	}
	return strings.Join(ids, ", ")
}

// IsKnownCopilotModel reports whether id is in the curated Copilot model list.
func IsKnownCopilotModel(id string) bool { return isKnownCopilotModel(id) }

// KnownCopilotModelIDs returns the curated Copilot model ids as a comma-separated list.
func KnownCopilotModelIDs() string { return knownCopilotModelIDs() }

func isKnownOpenCodeModel(id string) bool {
	if local.IsLocal(id) {
		return true
	}
	for _, m := range knownOpenCodeModels {
		if strings.EqualFold(m.ID, id) {
			return true
		}
	}
	return false
}

func knownOpenCodeModelIDs() string {
	ids := make([]string, len(knownOpenCodeModels))
	for i, m := range knownOpenCodeModels {
		ids[i] = m.ID
	}
	return strings.Join(ids, ", ")
}

// IsKnownOpenCodeModel reports whether id is in the curated opencode model list.
func IsKnownOpenCodeModel(id string) bool { return isKnownOpenCodeModel(id) }

// KnownOpenCodeModelIDs returns the curated opencode model ids as a comma-separated list.
func KnownOpenCodeModelIDs() string { return knownOpenCodeModelIDs() }

type copilotProvider struct{}

func (copilotProvider) ID() string { return "copilot" }

func (copilotProvider) DisplayName() string {
	_, name := FindCopilotCLI()
	return CLIDisplayName(name)
}

func (copilotProvider) Available() bool {
	path, name := FindCopilotCLI()
	return name == "copilot" || (name == "cplt" && CopilotBesideCplt(path))
}

func (copilotProvider) Launch(r domain.ResolvedConfig) error { return LaunchCopilotResolved(r) }
func (copilotProvider) DefaultModel() string                 { return "" }
func (copilotProvider) KnownModels() []domain.ModelChoice {
	return withLocalModels(knownCopilotModels)
}
func (copilotProvider) ValidateModel(model string) error { return domain.ValidateModelValue(model) }

func (copilotProvider) ModelAdvisory(model string) string {
	// A local model is recognised — by the manifest rather than by GitHub's
	// catalogue — and the launch points the client at it. Advising the
	// developer that the server may reject it would be advice about a server
	// this session never talks to.
	if domain.ValidateModelValue(model) != nil || isKnownCopilotModel(model) || local.IsLocal(model) {
		return ""
	}
	// github-copilot/<known id> is translated at launch, which says so in one
	// line (CopilotModelNote); an advisory on top of it contradicted that line.
	if id, dropped := CopilotModelID(model); dropped && isKnownCopilotModel(id) {
		return ""
	}
	return fmt.Sprintf(
		"model %q is not a recognized Copilot model id; it will be sent as-is and may be rejected by the server (known ids: %s)",
		model, knownCopilotModelIDs())
}

func (copilotProvider) UnsupportedConfigWarnings(_ domain.ResolvedConfig) []string { return nil }
func (copilotProvider) Bootstrap(_ domain.ResolvedConfig) (string, error)          { return "", nil }
func (copilotProvider) SyncContext(_, _ string, _, _, _ bool) ProviderSyncResult {
	return ProviderSyncResult{}
}
func (copilotProvider) ContextStatus() *ProviderContextStatus { return nil }
func (copilotProvider) PrintContextStatus()                   {}
func (copilotProvider) PrintSystemDiagnostics()               { printCopilotDiagnostics() }

type openCodeProvider struct{}

func (openCodeProvider) ID() string          { return "opencode" }
func (openCodeProvider) DisplayName() string { return "opencode" }

// Available reports whether opencode is on PATH; whether cplt is there is
// the launch's question, not this one's.
func (openCodeProvider) Available() bool {
	_, err := exec.LookPath("opencode")
	return err == nil
}

func (openCodeProvider) Launch(r domain.ResolvedConfig) error { return LaunchOpenCode(r) }

// DefaultModel reports the model an opencode launch falls back to, read from
// the active agentpakke, or "" when it names none — opencode then picks for
// itself, and modelPickerOptions' "Unset (agent default)" label already
// covers that case correctly.
func (openCodeProvider) DefaultModel() string { return openCodeDefaultModel() }

// KnownModels is the curated list plus the models this machine can serve
// itself. See [withLocalModels].
func (openCodeProvider) KnownModels() []domain.ModelChoice {
	return withLocalModels(knownOpenCodeModels)
}

// withLocalModels appends the models this machine can serve itself, and only
// when local inference is both installed and enabled. A developer who has never
// run `nav-pilot alpha local init` sees exactly the curated list, which is the
// alpha's whole contract: [local.IsLocal] is false for them, so this appends
// nothing and no launch path branches.
//
// Both clients that can reach a local server offer them. opencode selects the
// backend through a provider block, the Copilot CLI through the BYOK
// environment ([copilotLocalEnv]), and neither is something a developer should
// have to know to find the model in the picker.
func withLocalModels(curated []domain.ModelChoice) []domain.ModelChoice {
	models := curated
	for _, m := range local.Active().Models {
		if !local.IsLocal(m.Model) {
			continue
		}
		models = append(slices.Clip(models), domain.ModelChoice{ID: m.Model, Label: m.Name + " (local)"})
	}
	return models
}

func (openCodeProvider) ValidateModel(model string) error {
	if err := domain.ValidateModelValue(model); err != nil {
		return err
	}
	// A bare id is a Copilot id: ToOpenCodeModel runs it as github-copilot/<id>.
	if strings.Count(model, "/") > 1 || strings.HasPrefix(model, "/") || strings.HasSuffix(model, "/") {
		return fmt.Errorf("model %q must be a Copilot id (claude-opus-5.5) or provider/model for opencode (e.g. %q)", model, openCodeModelFormatExample)
	}
	return nil
}

func (p openCodeProvider) ModelAdvisory(model string) string {
	// The legacy alias isn't in knownOpenCodeModels, but ToOpenCodeModel maps
	// it to "" (opencode picks) rather than passing it through, so it must
	// not get the "will be passed as-is" warning below — that would be false.
	if isOpenCodeUnsetModel(model) {
		return ""
	}
	id := model
	if !strings.Contains(id, "/") {
		id = openCodeProviderPrefix + id // what ToOpenCodeModel runs
	}
	if p.ValidateModel(model) != nil || isKnownOpenCodeModel(id) {
		return ""
	}
	return fmt.Sprintf(
		"model %q is not a Nav-curated opencode model id; it will be passed as-is (known ids: %s)",
		model, knownOpenCodeModelIDs())
}

func (openCodeProvider) UnsupportedConfigWarnings(r domain.ResolvedConfig) []string {
	return OpenCodeUnsupportedConfigWarnings(r)
}

func (openCodeProvider) Bootstrap(r domain.ResolvedConfig) (string, error) {
	if _, err := EnsureOpenCodeConfig(); err != nil {
		fmt.Fprintf(os.Stderr, "%s Could not update opencode.json: %v\n", domain.Yellow("⚠"), err)
	}
	summary, err := EnsureOpenCodeNavContext("", r.Source)
	if err != nil {
		return "", err
	}
	return summary, nil
}

func (openCodeProvider) SyncContext(ref, sourceRepo string, apply, jsonOutput, hasPrevOutput bool) ProviderSyncResult {
	ocOutputDir := openCodeNavContextDir()
	ocState, _ := artifacts.ReadOpenCodeState(ocOutputDir)
	if ocState == nil {
		return ProviderSyncResult{}
	}

	if !jsonOutput && !QuietLaunchSync() {
		if hasPrevOutput {
			fmt.Println()
		}
		fmt.Printf("%s Syncing %s scope...\n", domain.Dim("→"), domain.Bold("opencode"))
	}

	assessment := assessStaleness(ocState.Version)
	recordFreshness("opencode", artifacts.OpenCodeScopeName, assessment)

	sRepo := sourceRepo
	if sRepo == "" && ocState.SourceRepo != "" {
		sRepo = ocState.SourceRepo
	}
	ocSrc, ocSrcErr := source.ResolveSourceForSync(ref, sRepo, cliVersion)
	if ocSrcErr != nil {
		if !jsonOutput {
			fmt.Fprintf(os.Stderr, "%s Opencode sync failed: could not resolve source: %v\n", domain.Yellow("⚠"), ocSrcErr)
			fmt.Printf("%s Opencode scope sync failed.\n", domain.Yellow("⚠"))
		}
		return ProviderSyncResult{Managed: true, Err: ocSrcErr}
	}
	defer ocSrc.Cleanup()

	report, ocErr := artifacts.SyncOpenCodeArtifactsReport("opencode", ocSrc.Dir, repoScopeDir(), ocOutputDir, ocSrc.Version, ocSrc.SHA, ocSrc.Repo, !apply)
	ocConflicts := report.Conflicts
	if ocErr != nil {
		if !jsonOutput {
			fmt.Fprintf(os.Stderr, "%s Opencode sync error: %v\n", domain.Yellow("⚠"), ocErr)
			fmt.Printf("%s Opencode scope sync failed.\n", domain.Yellow("⚠"))
		}
		return ProviderSyncResult{Managed: true, Err: ocErr}
	}

	if !jsonOutput {
		for _, c := range ocConflicts {
			fmt.Printf("  %s %s (conflict — not overwritten)\n", domain.Yellow("⊘"), c)
		}
		// What the source dropped, the way the Copilot scopes list it. A kept
		// file is one the user changed; it stays until they delete it.
		for _, p := range report.Removed {
			label := "(deleted)"
			if !apply {
				label = "(deleted in source; will be removed)"
			}
			fmt.Printf("  %s %s %s\n", domain.Red("-"), p, domain.Dim(label))
		}
		for _, p := range report.Kept {
			fmt.Printf("  %s %s %s\n", domain.Dim("⊘"), p, domain.Dim("(deleted in source, changed here: kept)"))
		}
		for _, p := range report.Skipped {
			fmt.Printf("  %s %s %s\n", domain.Dim("⊘"), p, domain.Dim("(OpenCode leser prosjektets egen kopi: ikke kopiert)"))
		}
		if !apply && Verbose {
			// The mirror of the repo's own .github/ is compared with the repo as
			// it is now; what the repo scope is about to remove goes here too
			// on --apply, but is not listed yet.
			fmt.Printf("  %s\n", domain.Dim("(skills and agents mirrored from this repo's .github/ follow the repo scope; they are not listed here)"))
		}
		switch {
		case !apply && len(report.Removed) > 0:
			fmt.Printf("%s Opencode scope has %d file(s) to remove. Run %s to apply.\n", domain.Yellow("⚠"), len(report.Removed), domain.Bold("nav-pilot sync --apply"))
		case !apply && report.Unchanged && len(ocConflicts) == 0:
			fmt.Printf("%s Opencode scope up to date.\n", domain.Green("✓"))
		case !apply:
			fmt.Printf("%s Opencode scope checked; %s refreshes it.\n", domain.Dim("→"), domain.Bold("nav-pilot sync --apply"))
		case len(ocConflicts) > 0:
			fmt.Printf("%s Opencode scope synced (%d conflict(s)).\n", domain.Yellow("⚠"), len(ocConflicts))
		default:
			if !QuietLaunchSync() {
				fmt.Printf("%s Opencode scope synced.\n", domain.Green("✓"))
			}
		}
	}

	return ProviderSyncResult{Managed: true, Removed: report.Removed, Kept: report.Kept, Skipped: report.Skipped}
}

func (openCodeProvider) ContextStatus() *ProviderContextStatus {
	ocOutputDir := openCodeNavContextDir()
	ocState, _ := artifacts.ReadOpenCodeState(ocOutputDir)
	if ocState == nil {
		return nil
	}
	return &ProviderContextStatus{
		State:     ocState,
		OutputDir: ocOutputDir,
		ScopeName: artifacts.OpenCodeScopeName,
	}
}

func (openCodeProvider) PrintContextStatus() {
	ocOutputDir := openCodeNavContextDir()
	if ocState, _ := artifacts.ReadOpenCodeState(ocOutputDir); ocState != nil {
		artifacts.PrintOpenCodeStatusBlock(ocOutputDir, ocState)
	}
}

func (openCodeProvider) PrintSystemDiagnostics() {}

type piProvider struct{}

func (piProvider) ID() string                           { return "pi" }
func (piProvider) DisplayName() string                  { return "pi" }
func (piProvider) Launch(r domain.ResolvedConfig) error { return LaunchPi(r) }
func (piProvider) DefaultModel() string                 { return "" }
func (piProvider) KnownModels() []domain.ModelChoice    { return nil }
func (piProvider) ValidateModel(model string) error     { return domain.ValidateModelValue(model) }
func (piProvider) ModelAdvisory(_ string) string        { return "" }
func (piProvider) UnsupportedConfigWarnings(r domain.ResolvedConfig) []string {
	return PiUnsupportedConfigWarnings(r)
}

// Bootstrap materializes the active agentpakke for pi. Nothing is written when
// the pakke does not declare pi as a Tier 1 client: pi's own directories are not
// ours to fill, and a pakke that says nothing about pi gets nothing.
func (piProvider) Bootstrap(r domain.ResolvedConfig) (string, error) {
	if !piDeclaresTier1() {
		return "", nil
	}
	return EnsurePiNavContext("", r.Source)
}

// SyncContext refreshes pi's materialized context, and only that: the sync
// loop's contract is that a provider with no managed state skips silently
// (internal/cli/sync.go), so a pakke merely declaring pi must not make an
// ordinary `nav-pilot sync` create ~/.nav-pilot/pi. The state file is what
// Bootstrap or a launch writes, so its absence means pi was never launched.
// That is the whole gate: the active pakke is set by launches only, so a
// plain sync would otherwise skip pi's scope every time, as opencode's does
// not.
func (piProvider) SyncContext(ref, sourceRepo string, apply, jsonOutput, hasPrevOutput bool) ProviderSyncResult {
	outputDir := piNavContextDir()
	state, _ := artifacts.ReadOpenCodeState(outputDir)
	if state == nil {
		return ProviderSyncResult{}
	}
	recordFreshness("pi", piScopeName, assessStaleness(state.Version))
	// jsonOutput is honoured the way the opencode provider honours it: nothing
	// this path prints may land on stdout while a JSON document is being
	// written there.
	if !jsonOutput && !QuietLaunchSync() {
		if hasPrevOutput {
			fmt.Println()
		}
		fmt.Printf("%s Syncing %s scope...\n", domain.Dim("→"), domain.Bold("pi"))
	}
	// A check writes nothing and lists what --apply would remove, as the
	// opencode scope does (#1032, #1043).
	if sourceRepo == "" {
		sourceRepo = state.SourceRepo
	}
	src, err := source.ResolveSourceForSync(ref, sourceRepo, cliVersion)
	if err != nil {
		if !jsonOutput {
			fmt.Fprintf(os.Stderr, "%s Pi sync failed: could not resolve source: %v\n", domain.Yellow("⚠"), err)
			fmt.Printf("%s Pi scope sync failed.\n", domain.Yellow("⚠"))
		}
		return ProviderSyncResult{Managed: true, Err: err}
	}
	defer src.Cleanup()
	report, err := artifacts.SyncOpenCodeArtifactsReport("pi", src.Dir, "", outputDir, src.Version, src.SHA, src.Repo, !apply)
	if err != nil {
		if !jsonOutput {
			fmt.Fprintf(os.Stderr, "%s Pi sync error: %v\n", domain.Yellow("⚠"), err)
			fmt.Printf("%s Pi scope sync failed.\n", domain.Yellow("⚠"))
		}
		return ProviderSyncResult{Managed: true, Err: err}
	}
	if !jsonOutput {
		for _, c := range report.Conflicts {
			fmt.Printf("  %s %s (conflict — not overwritten)\n", domain.Yellow("⊘"), c)
		}
		for _, p := range report.Removed {
			label := "(deleted)"
			if !apply {
				label = "(deleted in source; will be removed)"
			}
			fmt.Printf("  %s %s %s\n", domain.Red("-"), p, domain.Dim(label))
		}
		for _, p := range report.Kept {
			fmt.Printf("  %s %s %s\n", domain.Dim("⊘"), p, domain.Dim("(deleted in source, changed here: kept)"))
		}
		switch {
		case !apply && len(report.Removed) > 0:
			fmt.Printf("%s Pi scope has %d file(s) to remove. Run %s to apply.\n", domain.Yellow("⚠"), len(report.Removed), domain.Bold("nav-pilot sync --apply"))
		case !apply && report.Unchanged && len(report.Conflicts) == 0:
			fmt.Printf("%s Pi scope up to date.\n", domain.Green("✓"))
		case !apply:
			fmt.Printf("%s Pi scope checked; %s refreshes it.\n", domain.Dim("→"), domain.Bold("nav-pilot sync --apply"))
		case len(report.Conflicts) > 0:
			fmt.Printf("%s Pi scope synced (%d conflict(s)).\n", domain.Yellow("⚠"), len(report.Conflicts))
		default:
			if !QuietLaunchSync() {
				fmt.Printf("%s Pi scope synced.\n", domain.Green("✓"))
			}
		}
	}
	return ProviderSyncResult{Managed: true, Removed: report.Removed, Kept: report.Kept}
}

// ContextStatus reports pi's materialized context. Nil when nothing has been
// written, which callers rely on: they dereference State, so a status without one
// is worse than no status.
func (piProvider) ContextStatus() *ProviderContextStatus {
	dir := piNavContextDir()
	state, _ := artifacts.ReadOpenCodeState(dir)
	if state == nil {
		return nil
	}
	return &ProviderContextStatus{State: state, OutputDir: dir, ScopeName: "pi"}
}

func (piProvider) PrintContextStatus() {
	st := piProvider{}.ContextStatus()
	if st == nil {
		return
	}
	fmt.Printf("  %s pi context: %s\n", domain.Dim("ℹ"), st.OutputDir)
}
func (piProvider) PrintSystemDiagnostics() {}

// Available reports whether pi can be launched: like opencode, pi only ever
// launches inside cplt, so both must be on PATH.
func (piProvider) Available() bool {
	if _, err := exec.LookPath("pi"); err != nil {
		return false
	}
	_, name := FindCopilotCLI()
	return name == "cplt"
}

var providerRegistry = []Provider{
	copilotProvider{},
	openCodeProvider{},
	piProvider{},
}

// ProviderFor returns the Provider implementation for the given id.
func ProviderFor(id string) (Provider, error) {
	for _, p := range providerRegistry {
		if p.ID() == id {
			return p, nil
		}
	}
	return nil, fmt.Errorf("unknown client %q", id)
}

// AllProviders returns all registered providers in registry order.
func AllProviders() []Provider {
	return providerRegistry
}

// ValidProviderIDs is derived from the registry and used for validation/help text.
var ValidProviderIDs = func() []string {
	ids := make([]string, len(providerRegistry))
	for i, p := range providerRegistry {
		ids[i] = p.ID()
	}
	return ids
}()

func assessStaleness(installedVersion string) artifacts.StalenessAssessment {
	fetchFn := FetchLatestVersion
	if fetchFn == nil {
		fetchFn = func() (string, string, error) {
			return "", "", fmt.Errorf("no fetch function")
		}
	}
	return artifacts.AssessStalenessCached(installedVersion, fetchFn)
}

func recordFreshness(component, scope string, a artifacts.StalenessAssessment) {
	telemetryRecorder.RecordStalenessCheck(component, scope, a.Result)
	switch a.Result {
	case "lookup_failed", "dev", "no_install", "corrupted":
		return
	}
	if a.LatestVersion == "" {
		return
	}
	telemetryRecorder.RecordUpToDate(component, scope, a.UpToDate)
	if a.HasSkew {
		telemetryRecorder.RecordVersionSkewDays(component, scope, a.SkewDays)
	}
}

// RecordFreshness records freshness telemetry for provider-managed artifacts.
func RecordFreshness(component, scope string, a artifacts.StalenessAssessment) {
	recordFreshness(component, scope, a)
}

// SetTelemetry sets the recorder used for provider freshness telemetry.
func SetTelemetry(r telemetry.Recorder) {
	if r == nil {
		telemetryRecorder = telemetry.NoopRecorder{}
		return
	}
	telemetryRecorder = r
}

// QuietLaunchSync is true for the sync in front of a launch (--sync): its
// progress lines are --verbose detail there. Conflicts and failures still show;
// an explicit nav-pilot sync shows everything.
func QuietLaunchSync() bool { return artifacts.LaunchNotices && !Verbose }
