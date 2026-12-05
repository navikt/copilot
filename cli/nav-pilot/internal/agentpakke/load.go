package agentpakke

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
)

// ErrNoManifest reports that a source checkout ships no agentpakke manifest.
// It is not a failure: callers substitute [SynthesizeLegacy] and install the
// source under the legacy collection conventions (see the package doc's
// migration path).
var ErrNoManifest = errors.New("no agentpakke manifest")

// Load reads and validates the agentpakke manifest of a resolved source
// checkout. sourceRoot is the checkout's root directory; the manifest is read
// from <sourceRoot>/.nav-pilot/agentpakke.json.
//
// A missing manifest returns an error matching [ErrNoManifest] via errors.Is.
// Every other failure is fail-closed and actionable: the manifest exists but
// does not conform, so nothing should be installed, synced, or launched from it.
func Load(sourceRoot string) (*Manifest, error) {
	file := filepath.Join(sourceRoot, ManifestDir, ManifestFile)
	data, err := readGuardedManifest(file, "agentpakke manifest")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", file, ErrNoManifest)
		}
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}
	m, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return m, nil
}

// Parse validates raw manifest bytes and returns the manifest. Validation runs
// schema-first (the published contract), then the semantic rules the schema
// cannot express.
func Parse(data []byte) (*Manifest, error) {
	return parse(data, cliVersion)
}

// Validate checks raw manifest bytes without returning the manifest — the entry
// point for `nav-pilot validate` and for agentpakke CI that only wants a verdict.
func Validate(data []byte) error {
	_, err := Parse(data)
	return err
}

// parse is Parse with the running version injected, so version gating is
// testable without mutating package state.
func parse(data []byte, runningVersion string) (*Manifest, error) {
	// The contract-version gate runs before the schema, or it never runs at
	// all: the v1 schema pins contractVersion to ^1(\.\d+)?$, so a manifest on
	// a future contract major would surface as a schema error telling the
	// author to fix the manifest, when the party that has to act is the user,
	// by upgrading nav-pilot. Only a numeric major is gated here; anything
	// else is a malformed manifest and stays the schema's to reject.
	var gate struct {
		ContractVersion string `json:"contractVersion"`
	}
	if err := json.Unmarshal(data, &gate); err == nil {
		if major, _, _ := strings.Cut(gate.ContractVersion, "."); isAllDigits(major) {
			if err := checkContractVersion(gate.ContractVersion); err != nil {
				return nil, err
			}
		}
	}
	if err := validateSchema(data); err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		// Unreachable in practice: the schema pass already parsed the JSON, so
		// only a type the schema permits but Go cannot decode lands here.
		return nil, fmt.Errorf("decoding manifest: %w", err)
	}
	if err := m.checkSemantics(runningVersion); err != nil {
		return nil, err
	}
	return &m, nil
}

// checkSemantics runs the fail-closed rules that JSON Schema cannot express:
// contract-version support, minimum binary version, Tier 1's dependence on
// layout, the compatibility-range grammar, what a proposed read grant may
// point at, and path containment for every repo-relative path in the manifest.
func (m *Manifest) checkSemantics(runningVersion string) error {
	if err := m.checkContractVersion(); err != nil {
		return err
	}
	if err := m.checkMinVersion(runningVersion); err != nil {
		return err
	}
	if err := m.checkTiers(); err != nil {
		return err
	}
	if err := m.checkAgentsDeclared(); err != nil {
		return err
	}
	if err := m.checkCompatibility(); err != nil {
		return err
	}
	if err := m.checkDefaultContext(); err != nil {
		return err
	}
	if err := m.checkPropose(); err != nil {
		return err
	}
	return m.checkPaths()
}

// ModelWarnings reports declared defaultModel ids this binary's Copilot catalog
// does not know. They are warnings, not findings from [checkSemantics]: the
// catalog in domain/known_models_gen.go is generated from models.dev and ages
// between syncs, so refusing an id it has not caught up with would reject a
// manifest that launches fine. A typo, which is what the author wants to hear
// about, reads the same way, hence saying it out loud but exiting 0 (#796).
//
// Each client is checked the way its own launcher treats the value.
// copilot forwards it verbatim as --model (BuildCopilotArgs), so the whole
// value has to be a catalog id and a provider-qualified one is a value copilot
// itself rejects. opencode and pi route it through provider.ToOpenCodeModel,
// which qualifies a bare id under github-copilot/ and passes any other
// provider's id through untouched, so there only the github-copilot half is
// ours to recognize. A client this binary cannot launch is skipped: nothing
// here knows what it would do with the value (A3/A4).
//
// [InheritModel] pins nothing and never warns. Retired ids with a launch
// replacement do not warn either.
func (m *Manifest) ModelWarnings() []string {
	var warnings []string
	for _, client := range m.ClientIDs() {
		declared := m.Clients[client].DefaultModel
		if declared == "" || declared == InheritModel || domain.ReplaceRetiredCopilotModel(declared) != declared {
			continue
		}
		id := declared
		switch client {
		case "copilot":
			// The declared value is the --model value, qualifier and all.
		case "opencode", "pi":
			if provider, model, qualified := strings.Cut(declared, "/"); qualified {
				if provider+"/" != domain.OpenCodeProviderPrefix {
					continue
				}
				id = model
			}
		default:
			continue
		}
		if domain.IsKnownCopilotModel(id) {
			continue
		}
		warnings = append(warnings, fmt.Sprintf(
			"clients.%s.defaultModel %q is not in this nav-pilot's Copilot model catalog. "+
				"That is a warning, not a violation: the catalog is synced from models.dev and may lag a new model. "+
				"If it is a typo, the client will reject it at launch, so check the id against `nav-pilot models`",
			client, declared))
	}
	return warnings
}

// checkDefaultContext requires that every payload-bearing client's default
// context names a payload the manifest actually declares (#704 T2). Without it
// the schema asks only for an identifier, `nav-pilot validate` passes, and the
// launch dies at [Manifest.DefaultContext]'s lookup instead — the same "green
// validate, dead launch" shape #504 U2 had.
//
// The lookup is the launch's own, [Manifest.Payload] over
// [Manifest.DefaultContext], so validation and launch cannot disagree. That
// also covers the implicit case: a client that declares payloads but no
// defaultContext falls back to "full", and a manifest that never declares a
// "full" payload is just as dead as one pointing at a typo.
//
// Every declared client, not just AvailableClients: a manifest is wrong for a
// client this binary cannot launch too, and the contract belongs to the
// contract version rather than to the client id — the same reasoning
// checkCompatibility is built on.
func (m *Manifest) checkDefaultContext() error {
	for _, client := range m.ClientIDs() {
		entry, ok := m.Client(client)
		if !ok || len(entry.Payloads) == 0 {
			continue
		}
		context := m.DefaultContext(client)
		if _, found := m.Payload(client, context); !found {
			declared := make([]string, 0, len(entry.Payloads))
			for name := range entry.Payloads {
				declared = append(declared, name)
			}
			sort.Strings(declared)
			return fmt.Errorf(
				"clients.%s resolves its default context to %q, which is not among the payloads it declares (%s). "+
					"Set clients.%s.defaultContext to one of those, or declare a %q payload",
				client, context, strings.Join(declared, ", "), client, context)
		}
	}
	return nil
}

// checkCompatibility parses every declared clients.<id>.compatibility with the
// grammar the launch gate enforces (#504 U2) — the same [ParseVersionRange],
// so validation and launch can never disagree. Without this the schema types
// the field as a bare string, `nav-pilot validate` passes ">=1.18.20 <2" or
// "^1.18", and every Tier 2 launch then dies on the runtime gate. Checked for
// every client entry, known or not, the way checkPaths is: the grammar belongs
// to the contract version, not to the client id.
func (m *Manifest) checkCompatibility() error {
	for _, client := range m.ClientIDs() {
		c := m.Clients[client].Compatibility
		if c == "" {
			continue
		}
		if _, err := ParseVersionRange(c); err != nil {
			return fmt.Errorf(
				"clients.%s.compatibility %q is not a valid version range (comma-separated comparators over semver, e.g. \">=1.18.20,<2\"): %w",
				client, c, err)
		}
	}
	return nil
}

// checkContractVersion rejects a contract major this binary does not implement,
// naming what it does support and how to proceed (A3/A4).
func (m *Manifest) checkContractVersion() error {
	return checkContractVersion(m.ContractVersion)
}

// checkContractVersion is the version gate itself, shared with the consumer
// side: a [Declaration] rides the same contract as the [Manifest] it pins, so
// it must be rejected by the same rule rather than by a second copy of it.
func checkContractVersion(version string) error {
	return checkContractVersionFor(version, "ask the agentpakke to publish a manifest on a supported contract version")
}

// checkContractVersionFor is the gate with the caller's own remedy, because a
// consumer holding an unreadable lock file cannot ask anyone to republish a
// manifest — the file it has to change is its own.
func checkContractVersionFor(version, remedy string) error {
	major, _, _ := strings.Cut(version, ".")
	for _, supported := range SupportedContractMajors {
		if major == supported {
			return nil
		}
	}
	return fmt.Errorf(
		"contractVersion %q is not supported by this nav-pilot; supported contract versions: %s. "+
			"Upgrade nav-pilot (nav-pilot upgrade) or %s",
		version, strings.Join(SupportedContractMajors, ", "), remedy)
}

// isAllDigits reports whether s is a non-empty run of ASCII digits — the shape
// of a contract major the version gate can meaningfully compare.
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// checkMinVersion enforces minNavPilotVersion against the running binary.
// Development and unset builds are exempt: they carry no comparable version,
// and gating them would block local work on an agentpakke.
func (m *Manifest) checkMinVersion(runningVersion string) error {
	// The raw value is checked, not a trimmed copy: padding is a malformed
	// declaration of a known field, and checkRelPath rejects it for paths too.
	required := m.MinNavPilotVersion
	if strings.TrimSpace(required) == "" {
		return nil
	}
	if !isReleaseVersionFormat(required) {
		return fmt.Errorf(
			"minNavPilotVersion %q is not a nav-pilot release version. "+
				"Use the YYYY.MM.DD-HHMMSS-sha7 format (for example 2026.09.01-120000-a1b2c3d); "+
				"a value nav-pilot cannot compare would silently disable the minimum-version gate instead of enforcing it",
			m.MinNavPilotVersion)
	}
	if !isReleaseVersion(runningVersion) {
		return nil
	}
	if versionOlder(runningVersion, required) {
		// Name the manager that owns this binary: "reinstall via Homebrew" is no
		// help on a machine that installed nav-pilot from the apt archive.
		return fmt.Errorf(
			"agentpakke %q requires nav-pilot %s or newer, but this binary is %s. "+
				"Run `nav-pilot upgrade` (or reinstall via %s) and try again",
			m.Name, required, runningVersion, domain.PkgSelf().Pick("Homebrew", "apt"))
	}
	return nil
}

// checkTiers verifies that every Tier 1 client has content to materialize:
// tier is derived from shape, so a client entry without payloads is a promise
// that the manifest's layout exists (D1).
//
// Only clients this binary knows are checked. A future client key is ignored
// per A3/A4 — it is unavailable here, and rejecting the manifest over content
// this binary would never materialize is exactly the breakage ignore-unknown
// exists to prevent.
func (m *Manifest) checkTiers() error {
	if m.Layout != nil {
		return nil
	}
	var tier1 []string
	for _, id := range m.AvailableClients() {
		if m.Tier(id) == TierLayout {
			tier1 = append(tier1, id)
		}
	}
	if len(tier1) == 0 {
		return nil
	}
	return fmt.Errorf(
		"client(s) %s declare no payloads, which makes them Tier 1, but the manifest has no \"layout\". "+
			"Add a layout naming the content directories this agentpakke ships, or declare payloads to make them Tier 2",
		strings.Join(tier1, ", "))
}

// checkAgentsDeclared requires a layout.agents directory from any Tier 1 client
// that declares primaryAgents.
//
// The schema stopped requiring either of them, so that a pakke shipping no
// agent can be represented at all (#799). Declaring one without the other is
// not that pakke: primaryAgents names agent files, and the cross-check that
// holds each name to a file (#796) reads layout.agents — so omitting only the
// directory would skip the check entirely and let a typo reach the client as
// --agent, which is the defect that check exists to remove. Caught here rather
// than on disk because it is answerable from the manifest alone.
func (m *Manifest) checkAgentsDeclared() error {
	if m.Layout != nil && strings.TrimSpace(m.Layout.Agents) != "" {
		return nil
	}
	// AvailableClients, like checkTiers: a roster for a client key this binary
	// does not recognize is ignored rather than rejected (A3/A4).
	for _, client := range m.AvailableClients() {
		entry := m.Clients[client]
		if m.Tier(client) != TierLayout || len(entry.PrimaryAgents) == 0 {
			continue
		}
		return fmt.Errorf(
			"clients.%s.primaryAgents names %q, but the manifest declares no layout.agents directory to hold its agent file. "+
				"Add layout.agents, or drop primaryAgents if this agentpakke ships no agent",
			client, entry.PrimaryAgents[0])
	}
	return nil
}

// checkPaths rejects any repo-relative path that is absolute or escapes the
// agentpakke checkout. Applied to every path the manifest can point at, not
// only payloads: all of them are resolved against a cloned repo at install and
// launch time.
func (m *Manifest) checkPaths() error {
	type ref struct{ field, value string }
	var refs []ref

	for _, client := range m.ClientIDs() {
		entry := m.Clients[client]
		contexts := make([]string, 0, len(entry.Payloads))
		for ctx := range entry.Payloads {
			contexts = append(contexts, ctx)
		}
		sort.Strings(contexts)
		for _, ctx := range contexts {
			p := entry.Payloads[ctx]
			base := fmt.Sprintf("clients.%s.payloads.%s", client, ctx)
			refs = append(refs, ref{base + ".path", p.Path})
			if p.Manifest != "" {
				refs = append(refs, ref{base + ".manifest", p.Manifest})
			}
		}
	}
	if m.Layout != nil {
		for _, d := range m.Layout.Dirs() {
			refs = append(refs, ref{d.Field, d.Value})
		}
	}
	if m.Policies != nil {
		refs = append(refs, ref{"policies.opencodePermissions", m.Policies.OpenCodePermissions})
	}
	if m.Profiles != nil {
		refs = append(refs, ref{"profiles.dir", m.Profiles.Dir})
	}

	for _, r := range refs {
		if r.value == "" {
			continue
		}
		if err := checkRelPath(r.value); err != nil {
			return fmt.Errorf("%s: %w", r.field, err)
		}
	}
	return nil
}

// checkRelPath validates a manifest path as repo-relative and contained.
// Manifest paths always use forward slashes, so this reasons in slash space and
// additionally rejects backslashes, which would otherwise pass on Linux and
// resolve as separators on Windows.
func checkRelPath(p string) error {
	if strings.TrimSpace(p) != p || p == "" {
		return fmt.Errorf("path %q must not be empty or padded with whitespace", p)
	}
	if strings.ContainsAny(p, `\`) {
		return fmt.Errorf("path %q must use forward slashes and be relative to the agentpakke repo root", p)
	}
	if path.IsAbs(p) || filepath.IsAbs(p) || strings.HasPrefix(p, "~") {
		return fmt.Errorf("path %q is absolute; agentpakke paths must be relative to the repo root", p)
	}
	clean := path.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("path %q escapes the agentpakke repo root; use a path inside the repo", p)
	}
	return nil
}

// ValidateSource runs the deeper conformance checks that need the agentpakke
// checkout on disk, and returns every violation it finds rather than the first
// — an agentpakke author fixing CI wants the whole list.
//
// It is the check `nav-pilot validate` performs on top of [Load]: referenced
// layout directories exist, payload trees exist, and every Tier 2 payload
// carries a payload manifest (A7).
//
// A nil/empty result means the checkout conforms. A missing manifest is
// reported as a single error matching [ErrNoManifest].
func ValidateSource(sourceRoot string) []error {
	m, err := Load(sourceRoot)
	if err != nil {
		return []error{err}
	}
	errs := m.validateContent(sourceRoot)
	// sync treats a malformed record as absent, silently; validate is where
	// its author hears about it.
	if data, err := os.ReadFile(filepath.Join(sourceRoot, RetiredRecordPath)); err == nil {
		if err := ValidateRetired(data); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// validateContent checks a validated manifest against the files on disk.
func (m *Manifest) validateContent(sourceRoot string) []error {
	var errs []error

	if m.Layout != nil && m.HasTier(TierLayout) {
		for _, d := range m.Layout.Dirs() {
			if d.Value == "" {
				continue
			}
			if err := requireDir(sourceRoot, d.Field, d.Value); err != nil {
				errs = append(errs, err)
				continue
			}
			if d.Field == "layout.agents" {
				errs = append(errs, checkAgentFiles(
					filepath.Join(sourceRoot, filepath.FromSlash(d.Value)),
					d.Field, m.tier1PrimaryAgents(), reusesAnotherPakke(sourceRoot))...)
			}
		}
	}

	for _, client := range m.ClientIDs() {
		entry := m.Clients[client]
		contexts := make([]string, 0, len(entry.Payloads))
		for ctx := range entry.Payloads {
			contexts = append(contexts, ctx)
		}
		sort.Strings(contexts)
		for _, ctx := range contexts {
			p := entry.Payloads[ctx]
			field := fmt.Sprintf("clients.%s.payloads.%s", client, ctx)
			if err := requireDir(sourceRoot, field+".path", p.Path); err != nil {
				errs = append(errs, err)
				continue
			}
			manifestRel := p.ManifestPath()
			if err := requireFile(sourceRoot, field, manifestRel); err != nil {
				errs = append(errs, fmt.Errorf(
					"%w; every Tier 2 payload must ship a payload manifest (A7) — nav-pilot refuses to stage an unmanifested payload",
					err))
				continue
			}
			// The payload manifest exists, so its files map can be verified
			// against the tree it describes (G1). Only Tier 2 entries reach
			// here: this loop iterates declared payloads, and a client without
			// payloads is Tier 1 by definition.
			if err := VerifyPayload(
				filepath.Join(sourceRoot, filepath.FromSlash(p.Path)),
				filepath.Join(sourceRoot, filepath.FromSlash(manifestRel)),
			); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", field, err))
			}
		}
	}

	if m.Policies != nil && m.Policies.OpenCodePermissions != "" {
		if err := requireFile(sourceRoot, "policies.opencodePermissions", m.Policies.OpenCodePermissions); err != nil {
			errs = append(errs, err)
		}
	}
	if m.Profiles != nil && m.Profiles.Dir != "" {
		if err := requireDir(sourceRoot, "profiles.dir", m.Profiles.Dir); err != nil {
			errs = append(errs, err)
		} else if m.Profiles.Default != "" {
			if err := requireFile(sourceRoot, "profiles.default",
				path.Join(m.Profiles.Dir, m.Profiles.Default+".json")); err != nil {
				errs = append(errs, err)
			}
		}
	}

	errs = append(errs, m.checkFailClosedMinVersion(sourceRoot)...)

	return errs
}

// FailClosedMinVersion is the first nav-pilot release that writes a hook
// sidecar's failClosed flag (#1498). An older binary running `install --repo`
// rewrites the hook without it, so the gate fails open.
const FailClosedMinVersion = "2026.10.08-214814-f2dcbbb"

// checkFailClosedMinVersion requires minNavPilotVersion at or above
// [FailClosedMinVersion] when any hook sidecar in the layout or a payload sets
// failClosed. Unreadable sidecars are skipped: install treats them as absent.
func (m *Manifest) checkFailClosedMinVersion(sourceRoot string) []error {
	var dirs []string
	if m.Layout != nil && m.Layout.Hooks != "" {
		dirs = append(dirs, m.Layout.Hooks)
	}
	for _, client := range m.ClientIDs() {
		for _, p := range m.Clients[client].Payloads {
			dirs = append(dirs, p.Path)
		}
	}
	var errs []error
	for _, dir := range dirs {
		// validateContent already reported an escaping path; never walk it.
		if requireContained(sourceRoot, "hooks", dir) != nil {
			continue
		}
		_ = filepath.WalkDir(filepath.Join(sourceRoot, filepath.FromSlash(dir)), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".hook.json") {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			var meta struct {
				FailClosed bool `json:"failClosed"`
			}
			if json.Unmarshal(data, &meta) != nil || !meta.FailClosed {
				return nil
			}
			rel, _ := filepath.Rel(sourceRoot, p)
			if !isReleaseVersionFormat(m.MinNavPilotVersion) || versionOlder(m.MinNavPilotVersion, FailClosedMinVersion) {
				errs = append(errs, fmt.Errorf(
					"%s sets \"failClosed\": true, which needs minNavPilotVersion %s or newer (have %q). "+
						"Set minNavPilotVersion to at least %s; an older nav-pilot rewrites the hook without the flag and the gate fails open",
					filepath.ToSlash(rel), FailClosedMinVersion, m.MinNavPilotVersion, FailClosedMinVersion))
			}
			return nil
		})
	}
	return errs
}

// requireDir reports a manifest-referenced directory that is missing, is not a
// directory, or is not really inside the repo.
func requireDir(sourceRoot, field, rel string) error {
	abs := filepath.Join(sourceRoot, filepath.FromSlash(rel))
	if err := requireContained(sourceRoot, field, rel); err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		// Anything but ErrNotExist is reported as itself. A permission error
		// told as "does not exist" sends the author looking for a path that is
		// right there, which is the one wrong turn this message can cause.
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s references %q, which cannot be read in the agentpakke repo: %w", field, rel, err)
		}
		return fmt.Errorf("%s references %q, which does not exist in the agentpakke repo", field, rel)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s references %q, which is not a directory", field, rel)
	}
	return nil
}

// requireFile reports a manifest-referenced file that is missing, is not a
// regular file, or is not really inside the repo.
func requireFile(sourceRoot, field, rel string) error {
	abs := filepath.Join(sourceRoot, filepath.FromSlash(rel))
	if err := requireContained(sourceRoot, field, rel); err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s expects the file %q, which cannot be read in the agentpakke repo: %w", field, rel, err)
		}
		return fmt.Errorf("%s expects the file %q, which does not exist in the agentpakke repo", field, rel)
	}
	if info.IsDir() {
		return fmt.Errorf("%s expects the file %q, but it is a directory", field, rel)
	}
	return nil
}

// requireContained is checkRelPath's on-disk counterpart. checkRelPath rules out
// paths that are textually outside the repo; this rules out paths that are
// textually inside it and physically elsewhere — a symlinked layout directory,
// or a link somewhere along the way to one. nav-pilot reads and copies from
// these paths, so what they resolve to is what matters, and os.Stat alone would
// follow the link and call it conforming.
func requireContained(sourceRoot, field, rel string) error {
	abs := filepath.Join(sourceRoot, filepath.FromSlash(rel))
	if info, err := os.Lstat(abs); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf(
			"%s references %q, which is a symlink; agentpakke content must be real files and directories inside the repo",
			field, rel)
	}
	if !domain.PathWithinRoot(sourceRoot, abs) {
		return fmt.Errorf(
			"%s references %q, which resolves outside the agentpakke repo through a symlinked parent directory",
			field, rel)
	}
	return nil
}

// checkAgentFiles verifies that the Tier 1 agents directory holds agent files
// and that each opens with YAML frontmatter, which the sync layer needs to read
// name/description/model from.
//
// The check stays shallow on purpose: the frontmatter parser lives in
// internal/source, which will itself consume this package's Manifest for the
// Tier 1 layout resolver — importing it here would close that cycle. Deep
// frontmatter conformance therefore belongs in the sync layer, where the parser
// already runs.
// checkAgentFiles validates the agent files on disk and cross-checks the
// primaryAgents each Tier 1 client declares against them. The cross-check lives
// here because this function already reads the directory: a separate os.Stat
// would accept names ReadDir does not — "../x", "sub/x", and a wrong-case name
// on a case-insensitive filesystem — while install materializes only the flat,
// ValidateName-clean entries this loop sees (#796).
func checkAgentFiles(agentsDir, field string, declared map[string][]string, composed bool) []error {
	entries, err := os.ReadDir(agentsDir)
	if err != nil {
		return []error{fmt.Errorf("%s: reading %q: %v", field, agentsDir, err)}
	}
	var errs []error
	var found int
	present := make(map[string]bool, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), agentFileSuffix) {
			continue
		}
		found++
		// Same two rules source.ValidateName applies, inlined because importing
		// internal/source here would cycle. Without them a stem install would
		// never materialize counts as present, and the typo it hides surfaces
		// at launch instead.
		if stem := strings.TrimSuffix(e.Name(), agentFileSuffix); !strings.Contains(stem, "..") && !strings.ContainsAny(stem, `/\`) {
			present[stem] = true
		}
		// A symlinked agent file reads whatever it points at — including files
		// outside the checkout — so it is refused rather than parsed.
		if e.Type()&os.ModeSymlink != 0 {
			errs = append(errs, fmt.Errorf(
				"%s: %q is a symlink; agent files must be real files inside the agentpakke repo", field, e.Name()))
			continue
		}
		data, err := os.ReadFile(filepath.Join(agentsDir, e.Name()))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: reading %q: %v", field, e.Name(), err))
			continue
		}
		if !hasFrontmatter(data) {
			errs = append(errs, fmt.Errorf(
				"%s: %q has no YAML frontmatter; agent files must open with a --- delimited block declaring at least name and description",
				field, e.Name()))
		}
	}
	if found == 0 {
		errs = append(errs, fmt.Errorf("%s: %q contains no *%s files", field, agentsDir, agentFileSuffix))
	}
	errs = append(errs, checkPrimaryAgentsPresent(present, declared, composed)...)
	return errs
}

// checkPrimaryAgentsPresent refuses a declared primary agent that no file
// provides. The name reaches the client verbatim as --agent, so an unchecked
// typo is caught nowhere: validate passed, install wrote the files, and the
// failure landed at launch on every consumer's machine.
//
// A composed pakke is exempt. It may legitimately name an agent inherited from
// the pakke it reuses, and neither validate nor the pre-install check composes,
// so enforcing here would refuse a documented, working shape.
func checkPrimaryAgentsPresent(present map[string]bool, declared map[string][]string, composed bool) []error {
	if composed {
		return nil
	}
	have := make([]string, 0, len(present))
	for name := range present {
		have = append(have, name)
	}
	sort.Strings(have)
	clients := make([]string, 0, len(declared))
	for c := range declared {
		clients = append(clients, c)
	}
	sort.Strings(clients)
	var errs []error
	for _, client := range clients {
		for _, name := range declared[client] {
			if name == "" || present[name] {
				continue
			}
			errs = append(errs, fmt.Errorf(
				"clients.%s.primaryAgents: %q has no agent file; this directory provides: %s",
				client, name, strings.Join(have, ", ")))
		}
	}
	return errs
}

// agentFileSuffix is the agent file extension in nav-pilot's content layout.
const agentFileSuffix = ".agent.md"

// hasFrontmatter reports whether a markdown file opens with a --- delimited
// block. It mirrors the opening condition of internal/source.SplitFrontmatter
// without importing it (see checkAgentFiles).
func hasFrontmatter(data []byte) bool {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimLeft(text, " \t\n")
	if !strings.HasPrefix(text, "---") {
		return false
	}
	rest := text[len("---"):]
	nl := strings.IndexByte(rest, '\n')
	if nl < 0 {
		return false
	}
	for _, line := range strings.Split(rest[nl+1:], "\n") {
		if strings.TrimRight(line, " \t") == "---" {
			return true
		}
	}
	return false
}

// tier1PrimaryAgents is the per-client roster the layout must provide. Tier 2 is
// excluded: its roster lives in the payload manifest, and a stale client-level
// list is documented as tolerated there.
func (m *Manifest) tier1PrimaryAgents() map[string][]string {
	out := map[string][]string{}
	for _, client := range m.ClientIDs() {
		if m.Tier(client) == TierLayout {
			out[client] = m.Clients[client].PrimaryAgents
		}
	}
	return out
}

// reusesAnotherPakke reports whether this checkout composes a base pakke, in
// which case agents it names may come from that base rather than from its own
// layout.
func reusesAnotherPakke(sourceRoot string) bool {
	d, err := LoadDeclaration(sourceRoot)
	return err == nil && d != nil && d.Source != ""
}
