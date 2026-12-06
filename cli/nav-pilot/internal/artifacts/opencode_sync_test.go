package artifacts

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/local"
)

func TestValidateOpenCodeStatePath(t *testing.T) {
	valid := []string{
		"AGENTS.md",
		"skills/security-review/",
		"commands/aksel-component.md",
		"agents/nav-pilot.md",
		"instructions/accessibility.md",
	}
	for _, p := range valid {
		if err := ValidateOpenCodeStatePath(p); err != nil {
			t.Errorf("ValidateOpenCodeStatePath(%q) unexpected error: %v", p, err)
		}
	}

	invalid := []string{
		"/absolute/path",
		"../traversal",
		"some/other/path.md",
		".github/agents/foo.agent.md",
	}
	for _, p := range invalid {
		if err := ValidateOpenCodeStatePath(p); err == nil {
			t.Errorf("ValidateOpenCodeStatePath(%q) expected error, got nil", p)
		}
	}
}

func TestReadWriteOpenCodeState(t *testing.T) {
	dir := t.TempDir()

	state := &domain.StateFile{
		Collection: OpenCodeCollection,
		Version:    "2026.06.16-120000",
		Scope:      OpenCodeScopeName,
		SourceSHA:  "abc123",
		Files: []domain.InstalledFile{
			{Path: "AGENTS.md", Hash: "deadbeef"},
			{Path: "skills/foo/", Hash: "baadf00d"},
		},
	}

	if err := WriteOpenCodeState(dir, state); err != nil {
		t.Fatalf("WriteOpenCodeState: %v", err)
	}

	got, err := ReadOpenCodeState(dir)
	if err != nil {
		t.Fatalf("ReadOpenCodeState: %v", err)
	}
	if got == nil {
		t.Fatal("expected non-nil state")
	}
	if got.Version != state.Version {
		t.Errorf("Version = %q, want %q", got.Version, state.Version)
	}
	if got.SourceSHA != state.SourceSHA {
		t.Errorf("SourceSHA = %q, want %q", got.SourceSHA, state.SourceSHA)
	}
	if len(got.Files) != 2 {
		t.Errorf("Files count = %d, want 2", len(got.Files))
	}
}

func TestReadOpenCodeState_ScopeMismatch(t *testing.T) {
	dir := t.TempDir()
	state := &domain.StateFile{
		Collection: "other",
		Version:    "1.0",
		Scope:      "user",
	}
	if err := WriteOpenCodeState(dir, state); err != nil {
		t.Fatalf("WriteOpenCodeState: %v", err)
	}
	_, err := ReadOpenCodeState(dir)
	if err == nil {
		t.Fatal("expected scope mismatch error, got nil")
	}
	if !strings.Contains(err.Error(), "scope mismatch") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestReadOpenCodeState_MissingFile(t *testing.T) {
	dir := t.TempDir()
	got, err := ReadOpenCodeState(dir)
	if err != nil {
		t.Fatalf("unexpected error on missing state: %v", err)
	}
	if got != nil {
		t.Error("expected nil state when file missing")
	}
}

func TestSyncOpenCodeArtifacts_FirstRun(t *testing.T) {
	sourceDir := setupTestSource(t)
	outputDir := t.TempDir()

	skills, commands, agents, instructions, conflicts, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "2026.06.16-120000", "abc123", "")
	if err != nil {
		t.Fatalf("SyncOpenCodeArtifacts error: %v", err)
	}
	if len(conflicts) != 0 {
		t.Errorf("expected no conflicts on first run, got: %v", conflicts)
	}
	if skills != 1 {
		t.Errorf("skills = %d, want 1", skills)
	}
	if commands != 1 {
		t.Errorf("commands = %d, want 1", commands)
	}
	if agents != 2 {
		t.Errorf("agents = %d, want 2", agents)
	}
	if instructions != 3 {
		t.Errorf("instructions = %d, want 3", instructions)
	}

	state, err := ReadOpenCodeState(outputDir)
	if err != nil {
		t.Fatalf("ReadOpenCodeState: %v", err)
	}
	if state == nil {
		t.Fatal("state not written after first run")
	}
	if state.Version != "2026.06.16-120000" {
		t.Errorf("state.Version = %q, want 2026.06.16-120000", state.Version)
	}
	if state.SourceSHA != "abc123" {
		t.Errorf("state.SourceSHA = %q, want abc123", state.SourceSHA)
	}

	if _, err := os.Stat(filepath.Join(outputDir, "AGENTS.md")); err != nil {
		t.Errorf("AGENTS.md not created: %v", err)
	}
}

func TestSyncOpenCodeArtifacts_Idempotent(t *testing.T) {
	sourceDir := setupTestSource(t)
	outputDir := t.TempDir()

	s1, c1, a1, i1, conf1, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "2026.06.16-120000", "abc", "")
	if err != nil {
		t.Fatalf("SyncOpenCodeArtifacts run 1 error: %v", err)
	}

	agentsMD1, _ := os.ReadFile(filepath.Join(outputDir, "AGENTS.md"))

	s2, c2, a2, i2, conf2, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "2026.06.16-120000", "abc", "")
	if err != nil {
		t.Fatalf("second run error: %v", err)
	}

	if s1 != s2 || c1 != c2 || a1 != a2 || i1 != i2 {
		t.Errorf("counts differ: %d/%d/%d/%d vs %d/%d/%d/%d", s1, c1, a1, i1, s2, c2, a2, i2)
	}
	if len(conf1) != 0 || len(conf2) != 0 {
		t.Errorf("unexpected conflicts: %v / %v", conf1, conf2)
	}

	agentsMD2, _ := os.ReadFile(filepath.Join(outputDir, "AGENTS.md"))
	if string(agentsMD1) != string(agentsMD2) {
		t.Error("AGENTS.md changed between identical runs — not idempotent")
	}
}

func TestSyncOpenCodeArtifacts_ConflictNotOverwritten(t *testing.T) {
	sourceDir := setupTestSource(t)
	outputDir := t.TempDir()

	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "2026.06.01-120000", "old", ""); err != nil {
		t.Fatalf("setup SyncOpenCodeArtifacts: %v", err)
	}

	agentsMDPath := filepath.Join(outputDir, "AGENTS.md")
	userContent := "# My custom AGENTS.md — do not overwrite\n"
	if err := os.WriteFile(agentsMDPath, []byte(userContent), 0o644); err != nil {
		t.Fatalf("writing user AGENTS.md: %v", err)
	}

	_, _, _, _, conflicts, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "2026.06.16-120000", "new", "")
	if err != nil {
		t.Fatalf("second run error: %v", err)
	}

	found := false
	for _, c := range conflicts {
		if c == "AGENTS.md" {
			found = true
		}
	}
	if !found {
		t.Errorf("AGENTS.md not in conflicts: %v", conflicts)
	}

	got, _ := os.ReadFile(agentsMDPath)
	if string(got) != userContent {
		t.Errorf("AGENTS.md was overwritten; got %q, want %q", string(got), userContent)
	}

	state, err := ReadOpenCodeState(outputDir)
	if err != nil {
		t.Fatalf("reading state: %v", err)
	}
	conflictInState := false
	for _, f := range state.Files {
		if f.Path == "AGENTS.md" && f.Status == domain.FileStatusConflict {
			conflictInState = true
		}
	}
	if !conflictInState {
		t.Error("AGENTS.md not recorded as conflict in state")
	}
}

func TestSyncOpenCodeArtifacts_UpdatesStaleFile(t *testing.T) {
	sourceV1 := setupTestSource(t)
	sourceV2 := t.TempDir()
	mustMkdir(t, filepath.Join(sourceV2, "agents"))
	mustWrite(t, filepath.Join(sourceV2, "agents", "nav-pilot.agent.md"), `---
name: nav-pilot
description: Updated Nav-pilot agent
tools:
  - read
---

Updated content.
`)

	outputDir := t.TempDir()

	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceV1, "", outputDir, "2026.06.01-120000", "v1sha", ""); err != nil {
		t.Fatalf("setup SyncOpenCodeArtifacts: %v", err)
	}
	agentV1, _ := os.ReadFile(filepath.Join(outputDir, "agents", "nav-pilot.md"))

	_, _, _, _, conflicts, err := SyncOpenCodeArtifacts("opencode", sourceV2, "", outputDir, "2026.06.16-120000", "v2sha", "")
	if err != nil {
		t.Fatalf("v2 run error: %v", err)
	}
	if len(conflicts) != 0 {
		t.Errorf("unexpected conflicts on stale update: %v", conflicts)
	}

	agentV2, _ := os.ReadFile(filepath.Join(outputDir, "agents", "nav-pilot.md"))
	if string(agentV1) == string(agentV2) {
		t.Error("agent file was not updated when source advanced")
	}
	if !strings.Contains(string(agentV2), "Updated Nav-pilot agent") {
		t.Error("agent file missing updated description")
	}

	state, _ := ReadOpenCodeState(outputDir)
	if state == nil || state.Version != "2026.06.16-120000" {
		t.Errorf("state version not updated: %v", state)
	}
}

// The status block names the install without calling it a collection
// (navikt/copilot#878). This package is outside internal/cli, so the vocabulary
// scan there does not cover this line and an assertion has to.
func TestPrintOpenCodeStatusBlockNamesTheInstall(t *testing.T) {
	sourceDir := setupTestSource(t)
	outputDir := t.TempDir()

	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "2026.06.16-120000", "abc", ""); err != nil {
		t.Fatalf("sync error: %v", err)
	}

	state, _ := ReadOpenCodeState(outputDir)
	if state == nil {
		t.Fatal("no state to print")
	}

	out := captureStdout(t, func() { PrintOpenCodeStatusBlock(outputDir, state) })

	if strings.Contains(strings.ToLower(out), "collection") {
		t.Errorf("the status block still says \"collection\":\n%s", out)
	}
	if !strings.Contains(out, "Name:") {
		t.Errorf("the status block never names the install:\n%s", out)
	}
}

// captureStdout runs fn with stdout redirected to a pipe and returns what it
// printed.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		var b strings.Builder
		io.Copy(&b, r)
		done <- b.String()
	}()
	fn()
	w.Close()
	os.Stdout = orig
	return <-done
}

func TestSyncOpenCodeArtifacts_RejectsSymlink(t *testing.T) {
	sourceDir := setupTestSource(t)
	outputDir := t.TempDir()
	outside := t.TempDir()

	// Create a symlink inside outputDir pointing outside the boundary.
	agentsDir := filepath.Join(outputDir, "agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatalf("mkdir agents: %v", err)
	}
	symlinkPath := filepath.Join(agentsDir, "nav-pilot.md")
	if err := os.Symlink(filepath.Join(outside, "nav-pilot.md"), symlinkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	_, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "2026.06.16-120000", "abc", "")
	if err == nil {
		t.Error("SyncOpenCodeArtifacts() = nil, want error when writing through symlink")
	}
}

// setupTestScope builds an installed repo scope (.github/) holding one artifact
// of each kind that the source does not have, plus a skill whose name collides
// with a source skill.
func setupTestScope(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), ".github")

	handAdded := filepath.Join(dir, "skills", "watson-setup")
	mustMkdir(t, handAdded)
	mustWrite(t, filepath.Join(handAdded, "SKILL.md"), "---\nname: watson-setup\ndescription: Set up Watson\n---\n\n# Watson Setup\n")

	collides := filepath.Join(dir, "skills", "security-review")
	mustMkdir(t, collides)
	mustWrite(t, filepath.Join(collides, "SKILL.md"), "---\nname: security-review\ndescription: Scope copy\n---\n\nScope copy.\n")

	mustMkdir(t, filepath.Join(dir, "prompts"))
	mustWrite(t, filepath.Join(dir, "prompts", "watson-report.prompt.md"), "---\nmode: agent\ndescription: Watson report\n---\n\nWrite a report.\n")

	mustMkdir(t, filepath.Join(dir, "agents"))
	mustWrite(t, filepath.Join(dir, "agents", "watson.agent.md"), "---\nname: watson\ndescription: Watson expert\n---\n\nYou are Watson.\n")

	mustMkdir(t, filepath.Join(dir, "instructions"))
	mustWrite(t, filepath.Join(dir, "instructions", "watson.instructions.md"), "---\napplyTo: \"**/*.ts\"\n---\n\nTeam rules.\n")

	return dir
}

func TestSyncOpenCodeArtifacts_ScopeExtras(t *testing.T) {
	sourceDir := setupTestSource(t)
	scopeDir := setupTestScope(t)
	outputDir := t.TempDir()

	skills, commands, agents, instructions, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, scopeDir, outputDir, "2026.06.16-120000", "abc123", "")
	if err != nil {
		t.Fatalf("SyncOpenCodeArtifacts error: %v", err)
	}
	if skills != 2 {
		t.Errorf("skills = %d, want 2 (1 source + 1 hand-added)", skills)
	}
	if commands != 2 {
		t.Errorf("commands = %d, want 2", commands)
	}
	if agents != 3 {
		t.Errorf("agents = %d, want 3", agents)
	}
	if instructions != 3 {
		t.Errorf("instructions = %d, want 3 (scope instructions are not merged)", instructions)
	}

	for _, p := range []string{
		filepath.Join("skills", "watson-setup", "SKILL.md"),
		filepath.Join("commands", "watson-report.md"),
		filepath.Join("agents", "watson.md"),
	} {
		if _, err := os.Stat(filepath.Join(outputDir, p)); err != nil {
			t.Errorf("hand-added %s never reached opencode: %v", p, err)
		}
	}

	if _, err := os.Stat(filepath.Join(outputDir, "instructions", "watson.md")); err == nil {
		t.Error("scope instructions were merged into the global opencode config")
	}

	// A name the source also has stays the source's.
	data, err := os.ReadFile(filepath.Join(outputDir, "skills", "security-review", "SKILL.md"))
	if err != nil {
		t.Fatalf("reading materialized skill: %v", err)
	}
	if strings.Contains(string(data), "Scope copy") {
		t.Error("scope copy overrode the source skill; source must stay authoritative")
	}

	state, err := ReadOpenCodeState(outputDir)
	if err != nil || state == nil {
		t.Fatalf("ReadOpenCodeState: %v", err)
	}
	var found bool
	for _, f := range state.Files {
		if f.Path == "skills/watson-setup/" {
			found = true
		}
	}
	if !found {
		t.Error("hand-added skill is not tracked in the opencode state")
	}
}

// A scope that holds nothing but an install of the same source must produce
// byte-for-byte what no scope at all produces, which is the ordinary user with
// nothing hand-added. An empty .github/ would pass trivially, so the scope is
// populated with a copy of the source: the merge has to add nothing and drop
// nothing across every kind. The copy is byte-identical, so this cannot observe
// which side won a name collision; that is what ScopeExtras is for.
func TestSyncOpenCodeArtifacts_InstalledScopeUnchanged(t *testing.T) {
	sourceDir := setupTestSource(t)

	installedScope := filepath.Join(t.TempDir(), ".github")
	if err := copyDirSimple(sourceDir, installedScope); err != nil {
		t.Fatalf("populating scope: %v", err)
	}
	emptyScope := filepath.Join(t.TempDir(), ".github")
	mustMkdir(t, emptyScope)

	tree := func(scopeDir string) map[string]string {
		out := t.TempDir()
		if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, scopeDir, out, "2026.06.16-120000", "abc", ""); err != nil {
			t.Fatalf("SyncOpenCodeArtifacts(%q): %v", scopeDir, err)
		}
		files := map[string]string{}
		if err := filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(out, p)
			if rel == openCodeStateFileName {
				return nil // holds a timestamp
			}
			data, err := os.ReadFile(p)
			// AGENTS.md names the scoped instructions by absolute path,
			// and each run writes to its own directory.
			files[rel] = strings.ReplaceAll(string(data), out, "$OUT")
			return err
		}); err != nil {
			t.Fatalf("walking output: %v", err)
		}
		return files
	}

	baseline := tree("")
	if len(baseline) == 0 {
		t.Fatal("baseline output is empty; the comparison would prove nothing")
	}
	for _, scopeDir := range []string{emptyScope, installedScope} {
		if got := tree(scopeDir); !reflect.DeepEqual(got, baseline) {
			t.Errorf("scope %q changed the output: got %d files, want %d", scopeDir, len(got), len(baseline))
		}
	}
}

// Switching repos shrinks the file set, and the delete loop must not take a
// locally edited file with it.
func TestSyncOpenCodeArtifacts_KeepsEditedFileOnScopeSwitch(t *testing.T) {
	sourceDir := setupTestSource(t)
	scopeDir := setupTestScope(t)
	outputDir := t.TempDir()

	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, scopeDir, outputDir, "2026.06.16-120000", "abc", ""); err != nil {
		t.Fatalf("first sync: %v", err)
	}

	edited := filepath.Join(outputDir, "skills", "watson-setup", "SKILL.md")
	mustWrite(t, edited, "---\nname: watson-setup\ndescription: Edited by hand\n---\n\nMine now.\n")
	untouched := filepath.Join(outputDir, "agents", "watson.md")

	// Second run from another repo: the extras are no longer in the file set.
	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "2026.06.16-120000", "abc", ""); err != nil {
		t.Fatalf("second sync: %v", err)
	}

	data, err := os.ReadFile(edited)
	if err != nil {
		t.Fatalf("locally edited file was deleted on a scope switch: %v", err)
	}
	if !strings.Contains(string(data), "Mine now") {
		t.Error("locally edited file was overwritten")
	}
	if _, err := os.Stat(untouched); err == nil {
		t.Error("an untouched extra was kept; only user-modified files should survive")
	}

	// Back in the first repo. The kept file must still be the user's: keeping it
	// on the way out is worthless if the return trip overwrites it.
	_, _, _, _, conflicts, err := SyncOpenCodeArtifacts("opencode", sourceDir, scopeDir, outputDir, "2026.06.16-120000", "abc", "")
	if err != nil {
		t.Fatalf("third sync: %v", err)
	}
	data, err = os.ReadFile(edited)
	if err != nil {
		t.Fatalf("locally edited file was deleted on the way back: %v", err)
	}
	if !strings.Contains(string(data), "Mine now") {
		t.Error("locally edited file was overwritten by the scope copy on the way back")
	}
	if !slices.Contains(conflicts, "skills/watson-setup/") {
		t.Errorf("conflicts = %v, want the edited skill reported", conflicts)
	}
}

// En konflikt står til brukeren rydder opp (#580).
//
// Konfliktoppføringer ble utelatt fra stateHashes, så neste synk fant ingen
// lagret hash, isConflict returnerte false, og skrivingen gikk gjennom. Første
// synk etter en endring rapporterte konflikten og lot fila stå; den andre
// overskrev den i stillhet. Sekvensen fra saken er nøyaktig den under.
func TestSyncOpenCodeArtifacts_ConflictSurvivesASecondSync(t *testing.T) {
	sourceDir := setupTestSource(t)
	outputDir := t.TempDir()

	// Synk 1: alt skrives, ingen konflikt.
	if _, _, _, _, conflicts, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "v1", "sha1", ""); err != nil {
		t.Fatalf("første synk: %v", err)
	} else if len(conflicts) != 0 {
		t.Fatalf("konflikter på første synk: %v", conflicts)
	}

	// Brukeren endrer en fil nav-pilot skrev.
	agents := filepath.Join(outputDir, "AGENTS.md")
	mine := "# min egen versjon\n"
	if err := os.WriteFile(agents, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}

	// Synk 2: konflikt rapporteres, fila står.
	_, _, _, _, conflicts, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "v1", "sha1", "")
	if err != nil {
		t.Fatalf("andre synk: %v", err)
	}
	if len(conflicts) == 0 {
		t.Fatal("andre synk meldte ingen konflikt")
	}
	if body, _ := os.ReadFile(agents); string(body) != mine {
		t.Fatalf("andre synk overskrev brukerens fil:\n%s", body)
	}

	// Synk 3: den som pleide å overskrive i stillhet.
	_, _, _, _, conflicts, err = SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "v1", "sha1", "")
	if err != nil {
		t.Fatalf("tredje synk: %v", err)
	}
	body, _ := os.ReadFile(agents)
	if string(body) != mine {
		t.Errorf("tredje synk overskrev brukerens fil:\n%s", body)
	}
	if len(conflicts) == 0 {
		t.Error("tredje synk meldte ingen konflikt, så brukeren får ingen beskjed om at fila fortsatt avviker")
	}
}

// TestLocalWorkerShipsUnderAPakkeWithoutOne: with dispatch on, a pakke that
// has no local-worker (nais/pilot) still gets nav-pilot's own, with its
// description, so opencode does not list the worker as manual-only. Turning
// local off prunes it, a pakke that ships its own keeps it, and a copy the
// developer wrote by hand before nav-pilot shipped one is left alone.
func TestLocalWorkerShipsUnderAPakkeWithoutOne(t *testing.T) {
	sourceDir := t.TempDir()
	mustWrite(t, filepath.Join(sourceDir, "agents", "auth.agent.md"),
		"---\nname: auth\ndescription: Authentication expert\n---\n\nYou handle auth.\n")
	outputDir := t.TempDir()
	worker := filepath.Join(outputDir, "agents", local.WorkerAgent+".md")
	sync := func() []string {
		t.Helper()
		_, _, _, _, conflicts, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "v1", "abc", "")
		if err != nil {
			t.Fatal(err)
		}
		return conflicts
	}

	local.SetEnabled(true)
	t.Cleanup(func() { local.SetEnabled(false) })
	sync()
	got, err := os.ReadFile(worker)
	if err != nil {
		t.Fatalf("no local-worker under a pakke without one: %v", err)
	}
	for _, want := range []string{"Kjører avgrensede oppgaver på en lokal modell", "mode: subagent", "# Local worker"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("materialized local-worker lacks %q:\n%s", want, got)
		}
	}

	local.SetEnabled(false)
	sync()
	if _, err := os.Stat(worker); !os.IsNotExist(err) {
		t.Errorf("the built-in local-worker survived turning dispatch off: %v", err)
	}

	local.SetEnabled(true)
	own := filepath.Join(sourceDir, "agents", local.WorkerAgent+".agent.md")
	mustWrite(t, own, "---\nname: "+local.WorkerAgent+"\ndescription: The pakke's own worker\n---\n\nPakke body.\n")
	sync()
	if got, _ := os.ReadFile(worker); !strings.Contains(string(got), "Pakke body.") {
		t.Errorf("the built-in worker replaced the pakke's own:\n%s", got)
	}

	fresh := t.TempDir()
	os.Remove(own)
	mustWrite(t, filepath.Join(fresh, "agents", local.WorkerAgent+".md"), "---\ndescription: mine\n---\n\nHand-written.\n")
	outputDir, worker = fresh, filepath.Join(fresh, "agents", local.WorkerAgent+".md")
	if c := sync(); !slices.Contains(c, "agents/"+local.WorkerAgent+".md") {
		t.Errorf("a hand-written local-worker was not reported as a conflict: %v", c)
	}
	if got, _ := os.ReadFile(worker); !strings.Contains(string(got), "Hand-written.") {
		t.Errorf("the built-in worker overwrote a hand-written one:\n%s", got)
	}
}

func TestOpenCodeSyncRejectsSymlinks(t *testing.T) {
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.md")
	mustWrite(t, victim, "do not touch")

	outputDir := t.TempDir()
	mustMkdir(t, filepath.Join(outputDir, "agents"))
	link := filepath.Join(outputDir, "agents", "nav-pilot.md")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}

	if NavPilotOwns(outputDir, domain.InstalledFile{Path: "agents/nav-pilot.md"}) {
		t.Error("NavPilotOwns returned true for a symlink")
	}

	// SyncOpenCodeArtifacts must refuse to overwrite a symlink in outputDir.
	sourceDir := setupTestSource(t)
	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "v1", "sha", ""); err == nil {
		t.Fatal("expected error refusing to overwrite symlink in outputDir")
	}
	if got, _ := os.ReadFile(victim); string(got) != "do not touch" {
		t.Errorf("victim modified through symlink: %q", got)
	}

	// Replacing a previously synced file with a symlink must also be refused,
	// not hashed through the symlink as a user edit conflict.
	trackedOut := t.TempDir()
	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", trackedOut, "v1", "sha", ""); err != nil {
		t.Fatal(err)
	}
	trackedAgent := filepath.Join(trackedOut, "agents", "nav-pilot.md")
	if err := os.Remove(trackedAgent); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, trackedAgent); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", trackedOut, "v2", "sha2", ""); err == nil {
		t.Fatal("expected error refusing symlink that replaced a tracked file")
	}

	// Symlink inside sourceDir is skipped during export rather than followed.
	srcWithLink := t.TempDir()
	mustMkdir(t, filepath.Join(srcWithLink, "agents"))
	if err := os.Symlink(victim, filepath.Join(srcWithLink, "agents", "leak.agent.md")); err != nil {
		t.Fatal(err)
	}
	exportOut := t.TempDir()
	_, _, agents, _, _, err := SyncOpenCodeArtifacts("opencode", srcWithLink, "", exportOut, "v1", "sha", "")
	if err != nil {
		t.Fatal(err)
	}
	if agents != 0 {
		t.Errorf("SyncOpenCodeArtifacts exported %d symlinked agents, want 0", agents)
	}
}

// During the first-run wizard the install right after it adds the hooks, so
// the seeding does not tell the user to run nav-pilot install (#1962 F9). The
// control is the same sync outside the wizard.
func TestMissingHooksNoticeQuietOnFirstRun(t *testing.T) {
	sourceDir := setupTestSource(t)
	mustMkdir(t, filepath.Join(sourceDir, "hooks"))
	mustWrite(t, filepath.Join(sourceDir, "hooks", "vakt.hook.json"), `{"matcher": "bash", "timeoutSec": 5}`)
	mustWrite(t, filepath.Join(sourceDir, "hooks", "vakt.py"), `print("{}")`)
	sync := func(firstRun bool) string {
		hookWarningSaid.Delete("opencode")
		FirstRun = firstRun
		t.Cleanup(func() { FirstRun = false; hookWarningSaid.Delete("opencode") })
		return captureStderr(t, func() {
			if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", t.TempDir(), "v", "abc123", ""); err != nil {
				t.Fatal(err)
			}
		})
	}
	if out := sync(true); strings.Contains(out, "not installed") {
		t.Errorf("first run names the hooks the install is about to add:\n%s", out)
	}
	if out := sync(false); !strings.Contains(out, "1 hook(s) the source ships are not installed") {
		t.Errorf("control: a later launch does not name the missing hook:\n%s", out)
	}
}
