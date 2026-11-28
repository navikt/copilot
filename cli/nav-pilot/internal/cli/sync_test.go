package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
)

func TestResolveSyncFiles_WithState(t *testing.T) {
	dir := t.TempDir()
	sourceDir := t.TempDir()

	// Create source with legacy layout
	os.MkdirAll(filepath.Join(sourceDir, "agents"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "agents", "nais.agent.md"), []byte("# Nais"), 0o644)
	os.MkdirAll(filepath.Join(sourceDir, "skills", "api-design"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "skills", "api-design", "SKILL.md"), []byte("# API"), 0o644)

	state := &StateFile{
		Collection: "kotlin-backend",
		Version:    "2025.07",
		Files: []InstalledFile{
			{Path: ".github/agents/nais.agent.md", Hash: "abc123"},
			{Path: ".github/skills/api-design/", Hash: "def456"},
		},
	}

	writeState(dir, state)

	files, collection, err := resolveSyncFiles(ScopeRepo(dir), NewSourceResolver(sourceDir), false)
	if err != nil {
		t.Fatal(err)
	}
	if collection != "kotlin-backend" {
		t.Errorf("collection = %q, want %q", collection, "kotlin-backend")
	}
	if len(files) != 2 {
		t.Fatalf("files count = %d, want 2", len(files))
	}
	if !files[1].isDir {
		t.Error("skill path should be detected as dir")
	}
}

func TestResolveSyncFiles_ConflictHandling(t *testing.T) {
	dir := t.TempDir()
	sourceDir := t.TempDir()

	os.MkdirAll(filepath.Join(sourceDir, "agents"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "agents", "nav-pilot.agent.md"), []byte("# New"), 0o644)

	state := &StateFile{
		Collection: "fullstack",
		Version:    "2025.07",
		Files: []InstalledFile{
			{Path: ".github/agents/nav-pilot.agent.md", Hash: "abc123", Status: fileStatusConflict},
		},
	}
	writeState(dir, state)

	// Default sync check should skip conflicts
	files, _, err := resolveSyncFiles(ScopeRepo(dir), NewSourceResolver(sourceDir), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("files count (exclude conflicts) = %d, want 0", len(files))
	}

	// Apply mode should include conflicts so they can be overwritten
	files, _, err = resolveSyncFiles(ScopeRepo(dir), NewSourceResolver(sourceDir), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("files count (include conflicts) = %d, want 1", len(files))
	}
}

func TestResolveSyncFiles_AutoDetect(t *testing.T) {
	// Setup target repo with some customization files
	targetDir := t.TempDir()
	os.MkdirAll(filepath.Join(targetDir, ".github", "agents"), 0o755)
	os.WriteFile(filepath.Join(targetDir, ".github", "agents", "nais.agent.md"), []byte("# Nais"), 0o644)
	os.WriteFile(filepath.Join(targetDir, ".github", "agents", "auth.agent.md"), []byte("# Auth"), 0o644)

	os.MkdirAll(filepath.Join(targetDir, ".github", "skills", "api-design"), 0o755)
	os.WriteFile(filepath.Join(targetDir, ".github", "skills", "api-design", "SKILL.md"), []byte("# API"), 0o644)

	// Setup source repo with matching files (nais exists, auth does not)
	sourceDir := t.TempDir()
	os.MkdirAll(filepath.Join(sourceDir, "agents"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "agents", "nais.agent.md"), []byte("# Nais v2"), 0o644)
	// auth.agent.md intentionally missing in source

	os.MkdirAll(filepath.Join(sourceDir, "skills", "api-design"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "skills", "api-design", "SKILL.md"), []byte("# API"), 0o644)

	files, collection, err := resolveSyncFiles(ScopeRepo(targetDir), NewSourceResolver(sourceDir), false)
	if err != nil {
		t.Fatal(err)
	}
	if collection != "" {
		t.Errorf("collection should be empty for auto-detect, got %q", collection)
	}

	// Should find nais.agent.md and api-design skill (not auth.agent.md since it's not in source)
	foundNais := false
	foundAuth := false
	foundSkill := false
	for _, f := range files {
		switch {
		case f.localPath == filepath.Join(".github", "agents", "nais.agent.md"):
			foundNais = true
		case f.localPath == filepath.Join(".github", "agents", "auth.agent.md"):
			foundAuth = true
		case f.localPath == filepath.Join(".github", "skills", "api-design")+"/":
			foundSkill = true
		}
	}
	if !foundNais {
		t.Error("should find nais.agent.md")
	}
	if foundAuth {
		t.Error("should NOT find auth.agent.md (not in source)")
	}
	if !foundSkill {
		t.Error("should find api-design skill")
	}
}

func TestResolveSyncFiles_AutoDetect_RootLevelSource(t *testing.T) {
	targetDir := t.TempDir()
	sourceDir := t.TempDir()

	// Target has skill at .github/skills/api-design/
	os.MkdirAll(filepath.Join(targetDir, ".github", "skills", "api-design"), 0o755)
	os.WriteFile(filepath.Join(targetDir, ".github", "skills", "api-design", "SKILL.md"), []byte("old"), 0o644)

	// Source has skill at ROOT skills/api-design/ (post-migration)
	os.MkdirAll(filepath.Join(sourceDir, "skills", "api-design"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "skills", "api-design", "SKILL.md"), []byte("new"), 0o644)

	files, _, err := resolveSyncFiles(ScopeRepo(targetDir), NewSourceResolver(sourceDir), false)
	if err != nil {
		t.Fatal(err)
	}

	var found bool
	for _, f := range files {
		if f.localPath == filepath.Join(".github", "skills", "api-design")+"/" {
			found = true
			wantSource := filepath.Join("skills", "api-design") + "/"
			if f.sourcePath != wantSource {
				t.Errorf("sourcePath = %q, want %q (should point to root-level source)", f.sourcePath, wantSource)
			}
		}
	}
	if !found {
		t.Error("should find api-design skill with root-level source")
	}
}

func TestCheckSyncFile_CarriesSourcePath(t *testing.T) {
	targetDir := t.TempDir()
	sourceDir := t.TempDir()

	// Target has skill at .github/skills/s/ — source at root skills/s/
	os.MkdirAll(filepath.Join(targetDir, ".github", "skills", "s"), 0o755)
	os.MkdirAll(filepath.Join(sourceDir, "skills", "s"), 0o755)
	os.WriteFile(filepath.Join(targetDir, ".github", "skills", "s", "SKILL.md"), []byte("old"), 0o644)
	os.WriteFile(filepath.Join(sourceDir, "skills", "s", "SKILL.md"), []byte("new"), 0o644)

	sf := syncFile{
		localPath:  filepath.Join(".github", "skills", "s") + "/",
		sourcePath: filepath.Join("skills", "s") + "/",
		isDir:      true,
	}
	u, err := checkSyncFile(targetDir, sourceDir, sf)
	if err != nil {
		t.Fatal(err)
	}
	if u == nil {
		t.Fatal("expected update")
	}
	if u.SourcePath != sf.sourcePath {
		t.Errorf("SourcePath = %q, want %q (should carry through from syncFile)", u.SourcePath, sf.sourcePath)
	}
}

func TestApplySyncUpdate_RootLevelSource(t *testing.T) {
	targetDir := t.TempDir()
	sourceDir := t.TempDir()

	// Source skill at root level
	os.MkdirAll(filepath.Join(sourceDir, "skills", "s"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "skills", "s", "SKILL.md"), []byte("root content"), 0o644)

	// Target skill at .github/skills/s/
	os.MkdirAll(filepath.Join(targetDir, ".github", "skills", "s"), 0o755)
	os.WriteFile(filepath.Join(targetDir, ".github", "skills", "s", "SKILL.md"), []byte("old"), 0o644)

	u := syncUpdate{
		Path:        filepath.Join(".github", "skills", "s") + "/",
		SourcePath:  filepath.Join("skills", "s") + "/",
		CurrentHash: "a",
		SourceHash:  "b",
	}
	if err := applySyncUpdate(ScopeRepo(targetDir), sourceDir, u); err != nil {
		t.Fatal(err)
	}

	got, _ := os.ReadFile(filepath.Join(targetDir, ".github", "skills", "s", "SKILL.md"))
	if string(got) != "root content" {
		t.Errorf("skill not updated from root source, got %q", string(got))
	}
}

func TestUpdateStateHashes(t *testing.T) {
	dir := t.TempDir()

	// Create a file
	rel := filepath.Join(".github", "agents", "x.agent.md")
	os.MkdirAll(filepath.Join(dir, ".github", "agents"), 0o755)
	os.WriteFile(filepath.Join(dir, rel), []byte("updated content"), 0o644)

	// Write state with old hash
	state := &StateFile{
		Collection: "test",
		Files: []InstalledFile{
			{Path: rel, Hash: "oldhash"},
		},
	}
	writeState(dir, state)

	newHash, _ := fileHash(filepath.Join(dir, rel))
	updates := []syncUpdate{{Path: rel, CurrentHash: "oldhash", SourceHash: newHash}}

	if err := updateStateHashes(dir, updates, "rev1234"); err != nil {
		t.Fatal(err)
	}

	// Read back and verify hash was updated
	got, _ := readState(dir)
	if got.Files[0].Hash != newHash {
		t.Errorf("hash = %q, want %q", got.Files[0].Hash, newHash)
	}
}

func TestUpdateStateHashes_ClearsConflictStatus(t *testing.T) {
	dir := t.TempDir()

	rel := filepath.Join(".github", "agents", "x.agent.md")
	os.MkdirAll(filepath.Join(dir, ".github", "agents"), 0o755)
	os.WriteFile(filepath.Join(dir, rel), []byte("updated content"), 0o644)

	state := &StateFile{
		Collection: "test",
		Files: []InstalledFile{
			{Path: rel, Hash: "oldhash", Status: fileStatusConflict},
		},
	}
	writeState(dir, state)

	newHash, _ := fileHash(filepath.Join(dir, rel))
	updates := []syncUpdate{{Path: rel, CurrentHash: "oldhash", SourceHash: newHash}}

	if err := updateStateHashes(dir, updates, "rev1234"); err != nil {
		t.Fatal(err)
	}

	got, _ := readState(dir)
	if got.Files[0].Status != "" {
		t.Errorf("status = %q, want empty", got.Files[0].Status)
	}
}

func TestUpdateStateHashes_NoState(t *testing.T) {
	dir := t.TempDir()
	// Should not error when no state file exists
	err := updateStateHashes(dir, []syncUpdate{{Path: "x", CurrentHash: "a", SourceHash: "b"}}, "rev1234")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSyncResultJSON(t *testing.T) {
	result := syncResult{
		UpToDate: false,
		Source:   "abc1234",
		Updates: []syncUpdate{
			{Path: ".github/agents/x.agent.md", CurrentHash: "aaa", SourceHash: "bbb"},
		},
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var got syncResult
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.UpToDate {
		t.Error("expected up_to_date=false")
	}
	if len(got.Updates) != 1 {
		t.Errorf("updates count = %d, want 1", len(got.Updates))
	}
}

// TestSyncJSON_StdoutIsCleanJSON is a regression test for the sync workflow
// failure where git's detached HEAD advice polluted the JSON output.
// It verifies that outputJSON writes only valid JSON to stdout.
func TestSyncJSON_StdoutIsCleanJSON(t *testing.T) {
	result := syncResult{
		UpToDate: false,
		Source:   "abc1234",
		Updates: []syncUpdate{
			{Path: ".github/agents/test.agent.md", CurrentHash: "aaa", SourceHash: "bbb"},
			{Path: ".github/skills/test-skill/", CurrentHash: "ccc", SourceHash: "ddd"},
		},
	}

	// Capture stdout
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w

	if err := outputJSON(result); err != nil {
		w.Close()
		os.Stdout = oldStdout
		t.Fatal(err)
	}

	w.Close()
	os.Stdout = oldStdout
	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}

	// stdout must be valid JSON — no git advice, no progress messages
	output := strings.TrimSpace(string(captured))
	var got syncResult
	if err := json.Unmarshal([]byte(output), &got); err != nil {
		t.Fatalf("stdout is not valid JSON:\n---\n%s\n---\nerror: %v", output, err)
	}

	if got.UpToDate {
		t.Error("expected up_to_date=false")
	}
	if len(got.Updates) != 2 {
		t.Errorf("expected 2 updates, got %d", len(got.Updates))
	}
	if got.Source != "abc1234" {
		t.Errorf("expected source abc1234, got %s", got.Source)
	}
}

// ─── User-scope sync tests ──────────────────────────────────────────────────

func TestUpdateScopedStateHashes(t *testing.T) {
	dir := t.TempDir()
	scope := ScopeRepo(dir)

	rel := filepath.Join(".github", "agents", "x.agent.md")
	os.MkdirAll(filepath.Join(dir, ".github", "agents"), 0o755)
	os.WriteFile(filepath.Join(dir, rel), []byte("updated"), 0o644)

	state := &StateFile{
		Collection: "test",
		Scope:      "repo",
		Files:      []InstalledFile{{Path: rel, Hash: "oldhash"}},
	}
	writeScopedState(scope, state)

	newHash, _ := fileHash(filepath.Join(dir, rel))
	updates := []syncUpdate{{Path: rel, CurrentHash: "oldhash", SourceHash: newHash}}

	if err := updateScopedStateHashes(scope, updates, "rev1234"); err != nil {
		t.Fatal(err)
	}

	got, _ := readScopedState(scope)
	if got.Files[0].Hash != newHash {
		t.Errorf("hash = %q, want %q", got.Files[0].Hash, newHash)
	}
}

func TestResolveSyncFiles_UserScope_NoState_ReturnsEmpty(t *testing.T) {
	homeDir := t.TempDir()
	scope := &InstallScope{
		Name:           "user",
		RootDir:        homeDir,
		StateFile:      ".nav-pilot-state.json",
		SupportedTypes: []string{"agent", "skill", "instruction"},
	}

	files, collection, err := resolveSyncFiles(scope, NewSourceResolver(""), false)
	if err != nil {
		t.Fatal(err)
	}
	if collection != "" {
		t.Errorf("collection should be empty, got %q", collection)
	}
	if len(files) != 0 {
		t.Errorf("expected 0 files for user scope without state, got %d", len(files))
	}
}

// ─── Override tests ─────────────────────────────────────────────────────────

func TestOverrideSet_FiltersMatchingFiles(t *testing.T) {
	targetDir := t.TempDir()
	sourceDir := t.TempDir()

	// Create two files in both target and source with different content
	agentRel := filepath.Join(".github", "agents", "nais.agent.md")
	instrRel := filepath.Join(".github", "instructions", "security.instructions.md")
	for _, dir := range []string{targetDir, sourceDir} {
		os.MkdirAll(filepath.Join(dir, ".github", "agents"), 0o755)
		os.MkdirAll(filepath.Join(dir, ".github", "instructions"), 0o755)
	}
	os.WriteFile(filepath.Join(targetDir, agentRel), []byte("local agent"), 0o644)
	os.WriteFile(filepath.Join(sourceDir, agentRel), []byte("source agent"), 0o644)
	os.WriteFile(filepath.Join(targetDir, instrRel), []byte("local instr"), 0o644)
	os.WriteFile(filepath.Join(sourceDir, instrRel), []byte("source instr"), 0o644)

	// Mark agent as overridden
	cfg := &SyncConfig{Overrides: []string{agentRel}}
	overrides := overrideSet(cfg)

	files := []syncFile{
		{localPath: agentRel, sourcePath: agentRel},
		{localPath: instrRel, sourcePath: instrRel},
	}

	var filtered []syncFile
	for _, sf := range files {
		if !overrides[sf.localPath] {
			filtered = append(filtered, sf)
		}
	}

	if len(filtered) != 1 {
		t.Fatalf("filtered count = %d, want 1", len(filtered))
	}
	if filtered[0].localPath != instrRel {
		t.Errorf("expected instruction file, got %q", filtered[0].localPath)
	}
}

func TestOverrideSet_DirPath(t *testing.T) {
	cfg := &SyncConfig{Overrides: []string{".github/skills/api-design/"}}
	overrides := overrideSet(cfg)

	files := []syncFile{
		{localPath: ".github/skills/api-design/", sourcePath: ".github/skills/api-design/", isDir: true},
		{localPath: ".github/skills/other/", sourcePath: ".github/skills/other/", isDir: true},
	}

	var filtered []syncFile
	for _, sf := range files {
		if !overrides[sf.localPath] {
			filtered = append(filtered, sf)
		}
	}

	if len(filtered) != 1 {
		t.Fatalf("filtered count = %d, want 1", len(filtered))
	}
	if filtered[0].localPath != ".github/skills/other/" {
		t.Errorf("expected other skill, got %q", filtered[0].localPath)
	}
}

func TestSyncResultJSON_WithOverrides(t *testing.T) {
	result := syncResult{
		UpToDate:  true,
		Source:    "abc1234",
		Overrides: []string{".github/agents/custom.agent.md"},
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var got syncResult
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Overrides) != 1 {
		t.Errorf("overrides count = %d, want 1", len(got.Overrides))
	}
	if got.Overrides[0] != ".github/agents/custom.agent.md" {
		t.Errorf("overrides[0] = %q", got.Overrides[0])
	}
}

// ─── Formatting-tolerant comparison tests ───────────────────────────────────

func TestResolveSyncFiles_SkipsIgnoredFiles(t *testing.T) {
	dir := t.TempDir()
	sourceDir := t.TempDir()

	// Create source with legacy layout
	os.MkdirAll(filepath.Join(sourceDir, "agents"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "agents", "nais.agent.md"), []byte("# Nais"), 0o644)
	os.MkdirAll(filepath.Join(sourceDir, "instructions"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "instructions", "nextjs-aksel.instructions.md"), []byte("# NJS"), 0o644)
	os.MkdirAll(filepath.Join(sourceDir, "skills", "api-design"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "skills", "api-design", "SKILL.md"), []byte("# API"), 0o644)

	state := &StateFile{
		Collection: "nextjs-frontend",
		Version:    "2025.07",
		Scope:      "repo",
		Files: []InstalledFile{
			{Path: ".github/agents/nais.agent.md", Hash: "abc123"},
			{Path: ".github/instructions/nextjs-aksel.instructions.md", Hash: "def456", Status: fileStatusIgnored},
			{Path: ".github/skills/api-design/", Hash: "ghi789"},
		},
	}
	writeState(dir, state)

	files, _, err := resolveSyncFiles(ScopeRepo(dir), NewSourceResolver(sourceDir), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("files count = %d, want 2 (ignored file should be excluded)", len(files))
	}
	for _, f := range files {
		if f.localPath == ".github/instructions/nextjs-aksel.instructions.md" {
			t.Error("ignored file should not appear in sync file list")
		}
	}
}

func TestResolveSyncFiles_SkipsConflictedFiles(t *testing.T) {
	dir := t.TempDir()
	sourceDir := t.TempDir()

	// Create source
	os.MkdirAll(filepath.Join(sourceDir, "agents"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "agents", "nais.agent.md"), []byte("# Nais"), 0o644)
	os.WriteFile(filepath.Join(sourceDir, "agents", "auth.agent.md"), []byte("# Auth"), 0o644)

	state := &StateFile{
		Collection: "(all)",
		Version:    "2025.07",
		Scope:      "repo",
		Files: []InstalledFile{
			{Path: ".github/agents/nais.agent.md", Hash: "abc123"},
			{Path: ".github/agents/auth.agent.md", Hash: "def456", Status: fileStatusConflict},
		},
	}
	writeState(dir, state)

	files, _, err := resolveSyncFiles(ScopeRepo(dir), NewSourceResolver(sourceDir), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("files count = %d, want 1 (conflicted file should be excluded)", len(files))
	}
	if files[0].localPath != ".github/agents/nais.agent.md" {
		t.Errorf("expected nais agent, got %s", files[0].localPath)
	}
}

func TestMarkFilesIgnored(t *testing.T) {
	dir := t.TempDir()
	scope := ScopeRepo(dir)

	state := &StateFile{
		Collection: "nextjs-frontend",
		Version:    "2025.07",
		Scope:      "repo",
		Files: []InstalledFile{
			{Path: ".github/agents/nais.agent.md", Hash: "abc123"},
			{Path: ".github/instructions/nextjs-aksel.instructions.md", Hash: "def456"},
			{Path: ".github/skills/api-design/", Hash: "ghi789"},
		},
	}
	writeScopedState(scope, state)

	err := markFilesIgnored(scope, []string{".github/instructions/nextjs-aksel.instructions.md"})
	if err != nil {
		t.Fatal(err)
	}

	// Re-read state and verify
	updated, err := readScopedState(scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range updated.Files {
		switch f.Path {
		case ".github/instructions/nextjs-aksel.instructions.md":
			if f.Status != fileStatusIgnored {
				t.Errorf("expected status 'ignored', got %q", f.Status)
			}
		default:
			if f.Status != "" {
				t.Errorf("unexpected status %q for %s", f.Status, f.Path)
			}
		}
	}
}

func TestStateFile_BackwardsCompat_NoStatusField(t *testing.T) {
	// Simulate a state file written by an older version of nav-pilot (no status field)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".github"), 0o755)
	stateJSON := `{
		"collection": "kotlin-backend",
		"version": "2025.07",
		"scope": "repo",
		"source_sha": "abc123",
		"installed_at": "2025-07-01T00:00:00Z",
		"files": [
			{"path": ".github/agents/nais.agent.md", "hash": "abc123"},
			{"path": ".github/skills/api-design/", "hash": "def456"}
		]
	}`
	os.WriteFile(filepath.Join(dir, stateFilePath), []byte(stateJSON), 0o644)

	state, err := readScopedState(ScopeRepo(dir))
	if err != nil {
		t.Fatal(err)
	}
	if state == nil {
		t.Fatal("expected non-nil state")
	}
	// All files should have empty Status (active)
	for _, f := range state.Files {
		if f.Status != "" {
			t.Errorf("expected empty status for %s, got %q", f.Path, f.Status)
		}
	}

	// resolveSyncFiles should include all files (none ignored)
	files, _, err := resolveSyncFiles(ScopeRepo(dir), NewSourceResolver(""), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("files count = %d, want 2", len(files))
	}
}

func TestCountFileIntegrity_IgnoredFiles(t *testing.T) {
	tmp := t.TempDir()
	os.MkdirAll(filepath.Join(tmp, ".github"), 0o755)
	f1 := filepath.Join(tmp, ".github", "a.md")
	os.WriteFile(f1, []byte("hello"), 0o644)
	hash1, _ := fileHash(f1)

	state := &StateFile{
		Files: []InstalledFile{
			{Path: ".github/a.md", Hash: hash1},                                // ok
			{Path: ".github/ignored.md", Hash: "x", Status: fileStatusIgnored}, // ignored
			{Path: ".github/missing.md", Hash: "x"},                            // missing
		},
	}

	ok, modified, missing, ignored, _ := countFileIntegrity(tmp, state)
	if ok != 1 {
		t.Errorf("ok = %d, want 1", ok)
	}
	if modified != 0 {
		t.Errorf("modified = %d, want 0", modified)
	}
	if missing != 1 {
		t.Errorf("missing = %d, want 1", missing)
	}
	if ignored != 1 {
		t.Errorf("ignored = %d, want 1", ignored)
	}
}

func TestResolveSyncFiles_AutoDetect_RootLevelAgents(t *testing.T) {
	targetDir := t.TempDir()
	sourceDir := t.TempDir()

	// Target has agent at .github/agents/
	os.MkdirAll(filepath.Join(targetDir, ".github", "agents"), 0o755)
	os.WriteFile(filepath.Join(targetDir, ".github", "agents", "nais.agent.md"), []byte("old"), 0o644)

	// Source has agent at ROOT agents/ (post-migration)
	os.MkdirAll(filepath.Join(sourceDir, "agents"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "agents", "nais.agent.md"), []byte("new"), 0o644)

	files, _, err := resolveSyncFiles(ScopeRepo(targetDir), NewSourceResolver(sourceDir), false)
	if err != nil {
		t.Fatal(err)
	}

	var found bool
	for _, f := range files {
		if f.localPath == filepath.Join(".github", "agents", "nais.agent.md") {
			found = true
			wantSource := filepath.Join("agents", "nais.agent.md")
			if f.sourcePath != wantSource {
				t.Errorf("sourcePath = %q, want %q (should point to root-level source)", f.sourcePath, wantSource)
			}
		}
	}
	if !found {
		t.Error("should find nais.agent.md with root-level source")
	}
}

func TestResolveSyncFiles_AutoDetect_RootLevelInstructions(t *testing.T) {
	targetDir := t.TempDir()
	sourceDir := t.TempDir()

	// Target has instruction at .github/instructions/
	os.MkdirAll(filepath.Join(targetDir, ".github", "instructions"), 0o755)
	os.WriteFile(filepath.Join(targetDir, ".github", "instructions", "go.instructions.md"), []byte("old"), 0o644)

	// Source has instruction at ROOT instructions/ (post-migration)
	os.MkdirAll(filepath.Join(sourceDir, "instructions"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "instructions", "go.instructions.md"), []byte("new"), 0o644)

	files, _, err := resolveSyncFiles(ScopeRepo(targetDir), NewSourceResolver(sourceDir), false)
	if err != nil {
		t.Fatal(err)
	}

	var found bool
	for _, f := range files {
		if f.localPath == filepath.Join(".github", "instructions", "go.instructions.md") {
			found = true
			wantSource := filepath.Join("instructions", "go.instructions.md")
			if f.sourcePath != wantSource {
				t.Errorf("sourcePath = %q, want %q (should point to root-level source)", f.sourcePath, wantSource)
			}
		}
	}
	if !found {
		t.Error("should find go.instructions.md with root-level source")
	}
}

func TestResolveSyncFiles_AutoDetect_RootLevelPromptDir(t *testing.T) {
	targetDir := t.TempDir()
	sourceDir := t.TempDir()

	// Target has prompt dir at .github/prompts/review/
	os.MkdirAll(filepath.Join(targetDir, ".github", "prompts", "review"), 0o755)
	os.WriteFile(filepath.Join(targetDir, ".github", "prompts", "review", "prompt.md"), []byte("old"), 0o644)

	// Source has prompt dir at ROOT prompts/review/
	os.MkdirAll(filepath.Join(sourceDir, "prompts", "review"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "prompts", "review", "prompt.md"), []byte("new"), 0o644)

	files, _, err := resolveSyncFiles(ScopeRepo(targetDir), NewSourceResolver(sourceDir), false)
	if err != nil {
		t.Fatal(err)
	}

	var found bool
	for _, f := range files {
		if f.localPath == filepath.Join(".github", "prompts", "review")+"/" {
			found = true
			wantSource := filepath.Join("prompts", "review") + "/"
			if f.sourcePath != wantSource {
				t.Errorf("sourcePath = %q, want %q (should point to root-level source)", f.sourcePath, wantSource)
			}
		}
	}
	if !found {
		t.Error("should find review prompt dir with root-level source")
	}
}

func TestCmdSyncAuto_BothScopes(t *testing.T) {
	// Isolate HOME so user-scope state is not found
	t.Setenv("HOME", t.TempDir())

	// cmdSyncAuto with no installed scopes should report nothing
	emptyDir := t.TempDir()
	os.MkdirAll(filepath.Join(emptyDir, ".git"), 0o755)
	err := cmdSyncAuto(emptyDir, "", "", false, false)
	if err != nil {
		t.Fatalf("expected nil for empty scopes, got: %v", err)
	}
}

func TestCmdSyncAuto_NoInstall(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)

	// Isolate HOME so user-scope state is not found
	t.Setenv("HOME", t.TempDir())

	// Capture output
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	err := cmdSyncAuto(dir, "", "", false, false)

	w.Close()
	out, _ := io.ReadAll(r)
	os.Stdout = old

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(out), "The agentpakke is not installed") {
		t.Errorf("expected the not-installed message, got: %s", out)
	}
}

func TestCmdSyncAuto_BothScopes_PrintsScopeFeedback(t *testing.T) {
	repoDir := t.TempDir()
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	// Repo scope state
	os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755)
	repoScope := ScopeRepo(repoDir)
	if err := writeScopedState(repoScope, &StateFile{Collection: "fullstack", Scope: "repo"}); err != nil {
		t.Fatal(err)
	}

	// User scope state
	userScope, err := ScopeUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeScopedState(userScope, &StateFile{Collection: CollectionAll, Scope: "user"}); err != nil {
		t.Fatal(err)
	}

	origCmdSyncFn := cmdSyncFn
	t.Cleanup(func() { cmdSyncFn = origCmdSyncFn })
	cmdSyncFn = func(scope *InstallScope, ref, sourceRepo string, apply, jsonOutput bool) error {
		return nil
	}

	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	err = cmdSyncAuto(repoDir, "", "", false, false)

	w.Close()
	out, _ := io.ReadAll(r)
	os.Stdout = oldStdout

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	output := string(out)
	if !strings.Contains(output, "Repo scope synced") {
		t.Errorf("expected repo synced feedback, got: %s", output)
	}
	if !strings.Contains(output, "User scope synced") {
		t.Errorf("expected user synced feedback, got: %s", output)
	}
}

// TestSync_RemoteDeletions: a file the source dropped, which nav-pilot wrote
// and nobody has touched since, is removed by sync --apply.
//
// The recorded hashes used to be the placeholders "nais-hash" and
// "deprecated-hash", and the test passed while sync deleted a file whose bytes
// matched nothing nav-pilot had ever recorded. That was the proof the delete
// path consulted no ownership predicate at all (#729). They are the files' own
// hashes now, so the deletion this asserts is one nav-pilot is entitled to
// make; TestSyncKeepsALocallyEditedFileDeletedUpstream covers the other half.
func TestSync_RemoteDeletions(t *testing.T) {
	dir := t.TempDir()
	sourceDir := t.TempDir()

	// 1. Setup target directory (with files installed and tracked in state)
	targetScope := ScopeRepo(dir)
	os.MkdirAll(filepath.Join(dir, ".github", "agents"), 0o755)
	naisPath := filepath.Join(dir, ".github", "agents", "nais.agent.md")
	deprecatedPath := filepath.Join(dir, ".github", "agents", "deprecated.agent.md")
	os.WriteFile(naisPath, []byte("# Nais"), 0o644)
	os.WriteFile(deprecatedPath, []byte("# Deprecated"), 0o644)

	naisHash, err := rawArtifactHash(naisPath, false)
	if err != nil {
		t.Fatal(err)
	}
	deprecatedHash, err := rawArtifactHash(deprecatedPath, false)
	if err != nil {
		t.Fatal(err)
	}

	state := &StateFile{
		Collection: "kotlin-backend",
		Version:    "2026.06",
		SourceRepo: "my-custom/repo",
		Files: []InstalledFile{
			{Path: ".github/agents/nais.agent.md", Hash: naisHash},
			{Path: ".github/agents/deprecated.agent.md", Hash: deprecatedHash},
		},
	}
	writeState(dir, state)

	// 2. Setup source directory (only has nais, deprecated.agent.md is DELETED)
	os.MkdirAll(filepath.Join(sourceDir, "agents"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "agents", "nais.agent.md"), []byte("# Nais"), 0o644)

	// Override resolveSourceForSync to point to our sourceDir
	origResolveSourceForSync := resolveSourceForSync
	t.Cleanup(func() { resolveSourceForSync = origResolveSourceForSync })
	resolveSourceForSync = func(ref, sourceRepo string) (*source.Source, error) {
		if sourceRepo != "my-custom/repo" {
			t.Errorf("expected sourceRepo %q, got %q", "my-custom/repo", sourceRepo)
		}
		return &source.Source{Dir: sourceDir, SHA: "new-sha", Version: "2026.07", Repo: sourceRepo}, nil
	}

	// 3. Sync check (dry run): should report deletion and return errUpdatesAvailable
	err = cmdSync(targetScope, "", "", false, false)
	if err != errUpdatesAvailable {
		t.Fatalf("expected errUpdatesAvailable, got %v", err)
	}

	// Check that target files still exist
	if _, err := os.Stat(filepath.Join(dir, ".github", "agents", "deprecated.agent.md")); os.IsNotExist(err) {
		t.Error("deprecated file should not be removed in dry run")
	}

	// 4. Sync apply: should delete the deprecated file and update the state
	err = cmdSync(targetScope, "", "", true, false)
	if err != nil {
		t.Fatalf("sync apply failed: %v", err)
	}

	// Check that target file is removed
	if _, err := os.Stat(filepath.Join(dir, ".github", "agents", "deprecated.agent.md")); !os.IsNotExist(err) {
		t.Error("deprecated file should have been removed in apply run")
	}

	// Check that state has been updated (deprecated file removed, sourceRepo preserved)
	newState, err := readScopedState(targetScope)
	if err != nil {
		t.Fatal(err)
	}
	if newState.SourceRepo != "my-custom/repo" {
		t.Errorf("expected SourceRepo to be %q, got %q", "my-custom/repo", newState.SourceRepo)
	}
	if len(newState.Files) != 1 || newState.Files[0].Path != ".github/agents/nais.agent.md" {
		t.Errorf("state files = %v, expected only nais.agent.md", newState.Files)
	}
}

func TestSync_DirectoryPromptAndLocalSource(t *testing.T) {
	dir := t.TempDir()
	sourceDir := t.TempDir()

	// 1. Setup local source repo
	os.MkdirAll(filepath.Join(sourceDir, "prompts", "my-prompt"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "prompts", "my-prompt", "custom.md"), []byte("# Prompt"), 0o644)

	// Resolve local source (simulating dev mode)
	src, err := source.ResolveSource("", sourceDir, "2026.07")
	if err != nil {
		t.Fatal(err)
	}
	if src.Repo != sourceDir {
		t.Errorf("expected Repo to be sourceDir path %q, got %q", sourceDir, src.Repo)
	}

	// 2. Install directory prompt to target
	targetScope := ScopeRepo(dir)
	resolver, _, err := composedResolverFor(src, "my-prompt")
	if err != nil {
		t.Fatal(err)
	}
	err = cmdAddFromSource(resolver, "prompt", "my-prompt", src, targetScope, src.Repo, false, false, false)
	if err != nil {
		t.Fatal(err)
	}

	// Check that prompt dir exists locally in target
	targetPromptDir := filepath.Join(dir, ".github", "prompts", "my-prompt")
	if info, err := os.Stat(targetPromptDir); err != nil || !info.IsDir() {
		t.Error("prompt should have been installed as directory")
	}

	// Verify that state path includes trailing slash for prompt dir
	state, err := readScopedState(targetScope)
	if err != nil {
		t.Fatal(err)
	}
	foundSlash := false
	for _, f := range state.Files {
		if f.Path == ".github/prompts/my-prompt/" {
			foundSlash = true
		}
	}
	if !foundSlash {
		t.Errorf("state files did not contain directory prompt path with trailing slash: %v", state.Files)
	}

	// 3. Test that sync works correctly using the tracked local source path
	err = cmdSync(targetScope, "", "", false, false)
	if err != nil && err != errUpdatesAvailable {
		t.Fatalf("sync check failed: %v", err)
	}
}

// TestSync_ForeignSourceFileSurvivesApply is #571: `add --source <other>`
// installed a file the scope's own source has never had, and the next
// `sync --apply` read that absence as an upstream deletion and removed it.
func TestSync_ForeignSourceFileSurvivesApply(t *testing.T) {
	isolatedConfig(t)
	dir := t.TempDir()
	ownSource := t.TempDir()
	otherSource := t.TempDir()

	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	os.MkdirAll(filepath.Join(ownSource, "agents"), 0o755)
	os.WriteFile(filepath.Join(ownSource, "agents", "nais.agent.md"), []byte("# Nais"), 0o644)
	os.MkdirAll(filepath.Join(otherSource, "agents"), 0o755)
	os.WriteFile(filepath.Join(otherSource, "agents", "teamting.agent.md"), []byte("# Teamting"), 0o644)

	scope := ScopeRepo(dir)
	os.MkdirAll(filepath.Join(dir, ".github", "agents"), 0o755)
	os.WriteFile(filepath.Join(dir, ".github", "agents", "nais.agent.md"), []byte("# Nais"), 0o644)
	ownHash, _ := fileHash(filepath.Join(dir, ".github", "agents", "nais.agent.md"))
	writeState(dir, &StateFile{
		Collection: "kotlin-backend",
		SourceRepo: "navikt/copilot",
		Files:      []InstalledFile{{Path: ".github/agents/nais.agent.md", Hash: ownHash}},
	})

	origResolve := resolveSource
	t.Cleanup(func() { resolveSource = origResolve })
	resolveSource = func(ref, sourceRepo string) (*Source, error) {
		return &source.Source{Dir: otherSource, SHA: "other-sha", Repo: "team/agentpakke"}, nil
	}
	if err := cmdAdd("agent", "teamting", scope, "", "team/agentpakke", false, false, false); err != nil {
		t.Fatalf("add --source: %v", err)
	}

	added := filepath.Join(dir, ".github", "agents", "teamting.agent.md")
	if _, err := os.Stat(added); err != nil {
		t.Fatalf("add did not install the file: %v", err)
	}
	state, _ := readScopedState(scope)
	var foreign string
	for _, f := range state.Files {
		if f.Path == ".github/agents/teamting.agent.md" {
			foreign = f.Source
		}
	}
	if foreign != "team/agentpakke" {
		t.Fatalf("state records source %q, want %q", foreign, "team/agentpakke")
	}

	origSync := resolveSourceForSync
	t.Cleanup(func() { resolveSourceForSync = origSync })
	resolveSourceForSync = func(ref, sourceRepo string) (*Source, error) {
		return &source.Source{Dir: ownSource, SHA: "own-sha", Repo: "navikt/copilot"}, nil
	}
	if err := cmdSync(scope, "", "", true, false); err != nil {
		t.Fatalf("sync --apply: %v", err)
	}

	if _, err := os.Stat(added); err != nil {
		t.Fatalf("sync deleted a file from another source: %v", err)
	}
	state, _ = readScopedState(scope)
	found := false
	for _, f := range state.Files {
		if f.Path == ".github/agents/teamting.agent.md" {
			found = true
		}
	}
	if !found {
		t.Error("sync dropped the foreign file from state")
	}
}

// TestSync_StatePredatingPerFileSource is the upgrade path: a state file
// written before InstalledFile had a source records none for any file, which
// must keep meaning "this scope's source" rather than "belongs to nothing".
func TestSync_StatePredatingPerFileSource(t *testing.T) {
	isolatedConfig(t)
	dir := t.TempDir()
	sourceDir := t.TempDir()

	os.MkdirAll(filepath.Join(sourceDir, "agents"), 0o755)
	os.WriteFile(filepath.Join(sourceDir, "agents", "nais.agent.md"), []byte("# Nais"), 0o644)
	os.MkdirAll(filepath.Join(dir, ".github", "agents"), 0o755)
	os.WriteFile(filepath.Join(dir, ".github", "agents", "nais.agent.md"), []byte("# Nais"), 0o644)
	hash, _ := fileHash(filepath.Join(dir, ".github", "agents", "nais.agent.md"))

	// Written by hand in the pre-change shape: no "source" key anywhere.
	statePath := ScopeRepo(dir).StatePath()
	os.MkdirAll(filepath.Dir(statePath), 0o755)
	os.WriteFile(statePath, []byte(`{
  "collection": "kotlin-backend",
  "version": "2026.06",
  "source_repo": "navikt/copilot",
  "source_sha": "old-sha",
  "installed_at": "2026-06-01T00:00:00Z",
  "files": [{"path": ".github/agents/nais.agent.md", "hash": "`+hash+`"}]
}`), 0o644)

	origSync := resolveSourceForSync
	t.Cleanup(func() { resolveSourceForSync = origSync })
	resolveSourceForSync = func(ref, sourceRepo string) (*Source, error) {
		return &source.Source{Dir: sourceDir, SHA: "new-sha", Repo: "navikt/copilot"}, nil
	}

	scope := ScopeRepo(dir)
	if err := cmdSync(scope, "", "", true, false); err != nil {
		t.Fatalf("sync --apply over a pre-source state: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".github", "agents", "nais.agent.md")); err != nil {
		t.Fatalf("sync deleted a file from a state that predates per-file sources: %v", err)
	}
	state, _ := readScopedState(scope)
	if state == nil || len(state.Files) != 1 {
		t.Fatalf("state after sync = %+v, want the one file kept", state)
	}
}

// TestAdd_LocalCheckoutIsNotForeign guards the other half of #571: without an
// explicit --source, an add resolves the scope's own source, and a dev running
// from a local checkout gets an absolute path as the source label. Stamping
// that as foreign would make sync skip the file forever, in a scope whose own
// source it actually is.
func TestAdd_LocalCheckoutIsNotForeign(t *testing.T) {
	isolatedConfig(t)
	dir := t.TempDir()
	checkout := t.TempDir()

	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	os.MkdirAll(filepath.Join(checkout, "agents"), 0o755)
	os.WriteFile(filepath.Join(checkout, "agents", "teamting.agent.md"), []byte("# Teamting"), 0o644)

	scope := ScopeRepo(dir)
	writeState(dir, &StateFile{Collection: "kotlin-backend", SourceRepo: "navikt/copilot"})

	origResolve := resolveSource
	t.Cleanup(func() { resolveSource = origResolve })
	resolveSource = func(ref, sourceRepo string) (*Source, error) {
		return &source.Source{Dir: checkout, SHA: "local-sha", Repo: checkout}, nil
	}
	if err := cmdAdd("agent", "teamting", scope, "", "", false, false, false); err != nil {
		t.Fatalf("add: %v", err)
	}

	state, _ := readScopedState(scope)
	for _, f := range state.Files {
		if f.Path == ".github/agents/teamting.agent.md" && f.Source != "" {
			t.Fatalf("local checkout stamped as foreign source %q", f.Source)
		}
	}
	if state.SourceSHA != "local-sha" {
		t.Errorf("SourceSHA = %q, want the scope's own %q", state.SourceSHA, "local-sha")
	}
}

// TestAdd_ForeignSourceKeepsScopeSHA is the Copilot review comment on #586: a
// foreign add must not overwrite the scope's SourceSHA with another repo's,
// which would leave status and the Tier 2 launch pin pointing at a revision
// this scope's source has never had.
func TestAdd_ForeignSourceKeepsScopeSHA(t *testing.T) {
	isolatedConfig(t)
	dir := t.TempDir()
	otherSource := t.TempDir()

	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	os.MkdirAll(filepath.Join(otherSource, "agents"), 0o755)
	os.WriteFile(filepath.Join(otherSource, "agents", "teamting.agent.md"), []byte("# Teamting"), 0o644)

	scope := ScopeRepo(dir)
	writeState(dir, &StateFile{Collection: "kotlin-backend", SourceRepo: "navikt/copilot", SourceSHA: "own-sha"})

	origResolve := resolveSource
	t.Cleanup(func() { resolveSource = origResolve })
	resolveSource = func(ref, sourceRepo string) (*Source, error) {
		return &source.Source{Dir: otherSource, SHA: "other-sha", Repo: "team/agentpakke"}, nil
	}
	if err := cmdAdd("agent", "teamting", scope, "", "team/agentpakke", false, false, false); err != nil {
		t.Fatalf("add --source: %v", err)
	}

	state, _ := readScopedState(scope)
	if state.SourceSHA != "own-sha" {
		t.Errorf("foreign add rewrote SourceSHA to %q, want %q", state.SourceSHA, "own-sha")
	}
}

// TestAdd_PlainAddIntoForeignScopeIsStamped is the hole the first attempt at
// the local-checkout fix opened: guardScopeSource does not fire when the config
// source is unset, so a plain `add` into a scope installed from another
// agentpakke resolves the default source. That file is not the scope's, and an
// unstamped one is deleted by the next sync --apply.
func TestAdd_PlainAddIntoForeignScopeIsStamped(t *testing.T) {
	isolatedConfig(t)
	dir := t.TempDir()
	defaultSource := t.TempDir()

	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	os.MkdirAll(filepath.Join(defaultSource, "agents"), 0o755)
	os.WriteFile(filepath.Join(defaultSource, "agents", "nais.agent.md"), []byte("# Nais"), 0o644)

	scope := ScopeRepo(dir)
	writeState(dir, &StateFile{Collection: "(à la carte)", SourceRepo: "team/agentpakke", SourceSHA: "team-sha"})

	origResolve := resolveSource
	t.Cleanup(func() { resolveSource = origResolve })
	resolveSource = func(ref, sourceRepo string) (*Source, error) {
		return &source.Source{Dir: defaultSource, SHA: "default-sha", Repo: "navikt/copilot"}, nil
	}
	if err := cmdAdd("agent", "nais", scope, "", "", false, false, false); err != nil {
		t.Fatalf("add: %v", err)
	}

	state, _ := readScopedState(scope)
	for _, f := range state.Files {
		if f.Path == ".github/agents/nais.agent.md" && f.Source != "navikt/copilot" {
			t.Fatalf("file from the default source stamped %q, want %q", f.Source, "navikt/copilot")
		}
	}
	if state.SourceSHA != "team-sha" {
		t.Errorf("SourceSHA = %q, want the scope's own %q", state.SourceSHA, "team-sha")
	}
}

// TestRefuseSourceSwitch covers #691: sync moves the pin within one source, and
// changing source is an install. Without the guard, sync wrote the new source's
// SHA into a state still naming the old source, and the next plain sync read
// the old source and offered to roll every file back.
func TestRefuseSourceSwitch(t *testing.T) {
	newScope := func(t *testing.T, recorded string) *InstallScope {
		t.Helper()
		scope := ScopeRepo(t.TempDir())
		if recorded == "" {
			return scope
		}
		state := &StateFile{
			Collection: "pakke",
			Scope:      scope.Name,
			SourceRepo: recorded,
			SourceSHA:  "abc1234",
		}
		if err := writeScopedState(scope, state); err != nil {
			t.Fatal(err)
		}
		return scope
	}

	t.Run("a different source is refused and names install", func(t *testing.T) {
		err := refuseSourceSwitch(newScope(t, "navikt/copilot"), "navikt/grillmester")
		if err == nil {
			t.Fatal("refuseSourceSwitch = nil for a different source, want a refusal")
		}
		for _, want := range []string{"navikt/copilot", "navikt/grillmester", "install"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("refusal %q does not mention %q", err, want)
			}
		}
	})

	t.Run("the recorded source is allowed", func(t *testing.T) {
		if err := refuseSourceSwitch(newScope(t, "navikt/copilot"), "navikt/copilot"); err != nil {
			t.Errorf("refuseSourceSwitch over the recorded source = %v, want nil", err)
		}
	})

	t.Run("case does not make it a different source", func(t *testing.T) {
		if err := refuseSourceSwitch(newScope(t, "navikt/copilot"), "Navikt/Copilot"); err != nil {
			t.Errorf("refuseSourceSwitch = %v for the same source in another case, want nil", err)
		}
	})

	t.Run("no --source is allowed", func(t *testing.T) {
		if err := refuseSourceSwitch(newScope(t, "navikt/copilot"), ""); err != nil {
			t.Errorf("refuseSourceSwitch with no --source = %v, want nil", err)
		}
	})

	// The adoption path (B3): a scope with no recorded source has nothing to
	// switch away from, and refusing there would break the sync that teaches
	// the scope which source it belongs to.
	t.Run("a scope with no recorded source adopts", func(t *testing.T) {
		if err := refuseSourceSwitch(newScope(t, ""), "navikt/grillmester"); err != nil {
			t.Errorf("refuseSourceSwitch on an unsourced scope = %v, want nil", err)
		}
	})

	// The guard has to be wired in, not merely written. Removing the call from
	// syncScope leaves every subtest above green, because they call the guard
	// directly — so this one goes through cmdSync, which is the door a user
	// comes in by. It must refuse before resolving anything: a source switch
	// that clones first has already paid for the answer it is about to refuse.
	t.Run("cmdSync refuses before it resolves", func(t *testing.T) {
		scope := newScope(t, "navikt/copilot")
		// resolveSourceForSync, not resolveSource: sync goes through the
		// former, and hooking the wrong seam makes this test pass with the
		// guard removed, which is exactly the vacuum it exists to avoid.
		orig := resolveSourceForSync
		t.Cleanup(func() { resolveSourceForSync = orig })
		resolved := false
		resolveSourceForSync = func(string, string) (*source.Source, error) {
			resolved = true
			return nil, fmt.Errorf("resolved-anyway")
		}

		err := cmdSync(scope, "", "navikt/grillmester", false, false)
		if err == nil {
			t.Fatal("cmdSync = nil for a source switch, want a refusal")
		}
		if !strings.Contains(err.Error(), "install") {
			t.Errorf("refusal %q does not name install as the way to switch", err)
		}
		if resolved {
			t.Error("the refusal came after resolving, which is the clone this guard exists to skip")
		}
	})
}

func TestSyncClientOwnedAgentFrontmatter(t *testing.T) {
	tests := []struct {
		name           string
		sourceV1       string
		localAfterEdit string
		sourceV2       string
		sourceV3       string // optional second sync to verify client choice persists
		legacyState    bool   // omit BaseHash in initial state to test pre-upgrade state files
		wantAfterV2    string
		wantAfterV3    string
		wantConflict   bool
	}{
		{
			name:           "client sets model and source changes",
			sourceV1:       "---\nname: nav-pilot\ndescription: v1\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\ndescription: v1\nmodel: mai-code-2-flash\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			sourceV3:       "---\nname: nav-pilot\ndescription: v3\n---\n\nBody v3\n",
			wantAfterV2:    "---\nname: nav-pilot\ndescription: v2\nmodel: mai-code-2-flash\n---\n\nBody v2\n",
			wantAfterV3:    "---\nname: nav-pilot\ndescription: v3\nmodel: mai-code-2-flash\n---\n\nBody v3\n",
			wantConflict:   false,
		},
		{
			name:           "client removes model and source changes",
			sourceV1:       "---\nname: nav-pilot\nmodel: Claude Opus 5.5\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\nmodel: Claude Opus 5.5\n---\n\nBody v2\n",
			sourceV3:       "---\nname: nav-pilot\nmodel: Claude Sonnet 5.5\n---\n\nBody v3\n",
			wantAfterV2:    "---\nname: nav-pilot\n---\n\nBody v2\n",
			wantAfterV3:    "---\nname: nav-pilot\n---\n\nBody v3\n",
			wantConflict:   false,
		},
		{
			name:           "body edit is still a conflict",
			sourceV1:       "---\nname: nav-pilot\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\n---\n\nMy local body edit\n",
			sourceV2:       "---\nname: nav-pilot\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\n---\n\nBody v2\n",
			wantConflict:   true,
		},
		{
			name:           "model plus body edit is still a conflict",
			sourceV1:       "---\nname: nav-pilot\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\nmodel: mai-code-2-flash\n---\n\nMy local body edit\n",
			sourceV2:       "---\nname: nav-pilot\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\n---\n\nBody v2\n",
			wantConflict:   true,
		},
		{
			name:           "source sets model, client value wins",
			sourceV1:       "---\nname: nav-pilot\nmodel: Claude Opus 5.5\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\nmodel: mai-code-2-flash\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\nmodel: Claude Sonnet 5.5\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\nmodel: mai-code-2-flash\n---\n\nBody v2\n",
			wantConflict:   false,
		},
		{
			name:           "legacy state without BaseHash keeps client model",
			sourceV1:       "---\nname: nav-pilot\ndescription: v1\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\ndescription: v1\nmodel: mai-code-2-flash\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			legacyState:    true,
			wantAfterV2:    "---\nname: nav-pilot\ndescription: v2\nmodel: mai-code-2-flash\n---\n\nBody v2\n",
			wantConflict:   false,
		},
		{
			name:           "quoted client model is accepted",
			sourceV1:       "---\nname: nav-pilot\ndescription: v1\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\ndescription: v1\nmodel: \"mai-code-2-flash\"\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\ndescription: v2\nmodel: mai-code-2-flash\n---\n\nBody v2\n",
			wantConflict:   false,
		},
		{
			name:           "smuggling bare CR is a conflict",
			sourceV1:       "---\nname: nav-pilot\ndescription: v1\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\ndescription: v1\nmodel: x\rtools: [execute]\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantConflict:   true,
		},
		{
			name:           "smuggling u2028 line break is a conflict",
			sourceV1:       "---\nname: nav-pilot\ndescription: v1\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\ndescription: v1\nmodel: x\u2028tools: [execute]\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantConflict:   true,
		},
		{
			name:           "smuggling duplicate model line is a conflict",
			sourceV1:       "---\nname: nav-pilot\ndescription: v1\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\ndescription: v1\nmodel: \"\"\nmodel: mai-code-2-flash\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantConflict:   true,
		},
		{
			name:           "smuggling block scalar is a conflict",
			sourceV1:       "---\nname: nav-pilot\ndescription: v1\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\ndescription: v1\nmodel: |\n  mai-code-2-flash\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantConflict:   true,
		},
		{
			name:           "smuggling indented continuation is a conflict",
			sourceV1:       "---\nname: nav-pilot\ndescription: v1\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\ndescription: v1\nmodel: mai-code-2-flash\n  tools: [execute]\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantConflict:   true,
		},
		{
			name:           "model value with spaces is a conflict",
			sourceV1:       "---\nname: nav-pilot\ndescription: v1\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\ndescription: v1\nmodel: Claude Opus 5.5\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantConflict:   true,
		},
		{
			name:           "model value with newline is a conflict",
			sourceV1:       "---\nname: nav-pilot\ndescription: v1\n---\n\nBody v1\n",
			localAfterEdit: "---\nname: nav-pilot\ndescription: v1\nmodel: \"mai-code\n-2-flash\"\n---\n\nBody v1\n",
			sourceV2:       "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantAfterV2:    "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			wantConflict:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolatedConfig(t)

			srcDir := t.TempDir()
			agentSrc := filepath.Join(srcDir, "agents", "nav-pilot.agent.md")
			if err := os.MkdirAll(filepath.Dir(agentSrc), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(agentSrc, []byte(tt.sourceV1), 0o644); err != nil {
				t.Fatal(err)
			}

			scope, err := ScopeUser()
			if err != nil {
				t.Fatal(err)
			}
			relPath := "agents/nav-pilot.agent.md"
			localPath := filepath.Join(scope.RootDir, relPath)
			if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(localPath, []byte(tt.sourceV1), 0o644); err != nil {
				t.Fatal(err)
			}

			rawHash, err := rawArtifactHash(localPath, false)
			if err != nil {
				t.Fatal(err)
			}
			entry := InstalledFile{Path: relPath, Hash: rawHash}
			if !tt.legacyState {
				bh, err := source.StrippedAgentHash(localPath)
				if err != nil {
					t.Fatal(err)
				}
				entry.BaseHash = bh
			}
			if err := writeScopedState(scope, &StateFile{
				Collection: "nav-pilot",
				Scope:      scope.Name,
				SourceRepo: defaultSourceRepo,
				SourceSHA:  "sha-v1",
				Files:      []InstalledFile{entry},
			}); err != nil {
				t.Fatal(err)
			}

			// Simulate client/user editing the installed agent file.
			if err := os.WriteFile(localPath, []byte(tt.localAfterEdit), 0o644); err != nil {
				t.Fatal(err)
			}

			origResolve := resolveSourceForSync
			t.Cleanup(func() { resolveSourceForSync = origResolve })
			currentSHA := "sha-v1"
			resolveSourceForSync = func(string, string) (*source.Source, error) {
				return &source.Source{Dir: srcDir, SHA: currentSHA, Version: "dev", Repo: defaultSourceRepo}, nil
			}

			// Before source changes: client-only edit must report up to date silently.
			if !tt.wantConflict {
				var checkErr error
				checkOut := captureStdout(func() {
					checkErr = cmdSync(scope, "", "", false, true)
				})
				if checkErr != nil {
					t.Fatalf("sync check before source change: err = %v, out = %s", checkErr, checkOut)
				}
				var doc syncResult
				if err := json.Unmarshal([]byte(checkOut), &doc); err != nil {
					t.Fatalf("unmarshal check json: %v (out=%q)", err, checkOut)
				}
				if !doc.UpToDate || len(doc.Updates) != 0 || len(doc.ReplacedLocalEdits) != 0 {
					t.Fatalf("expected up to date with no conflict before source change, got %+v", doc)
				}
			}

			// Source moves to v2.
			currentSHA = "sha-v2"
			if err := os.WriteFile(agentSrc, []byte(tt.sourceV2), 0o644); err != nil {
				t.Fatal(err)
			}

			var applyErr error
			applyOut := captureStdout(func() {
				applyErr = cmdSync(scope, "", "", true, true)
			})
			if applyErr != nil {
				t.Fatalf("sync --apply v2: err = %v, out = %s", applyErr, applyOut)
			}
			jsonStart := strings.Index(applyOut, "{")
			if jsonStart < 0 {
				t.Fatalf("no JSON in apply output: %q", applyOut)
			}
			var doc syncResult
			if err := json.Unmarshal([]byte(applyOut[jsonStart:]), &doc); err != nil {
				t.Fatalf("unmarshal apply json: %v (out=%q)", err, applyOut)
			}

			gotConflict := len(doc.ReplacedLocalEdits) > 0
			if gotConflict != tt.wantConflict {
				t.Errorf("ReplacedLocalEdits = %v, wantConflict = %v", doc.ReplacedLocalEdits, tt.wantConflict)
			}
			_, origErr := os.Stat(localPath + source.OrigSuffix)
			if (origErr == nil) != tt.wantConflict {
				t.Errorf(".orig exists = %v, wantConflict = %v", origErr == nil, tt.wantConflict)
			}

			gotBytes, err := os.ReadFile(localPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(gotBytes) != tt.wantAfterV2 {
				t.Errorf("content after v2:\ngot:  %q\nwant: %q", string(gotBytes), tt.wantAfterV2)
			}

			// If sourceV3 is set, run a second sync to verify the client setting survives across syncs.
			if tt.sourceV3 != "" {
				currentSHA = "sha-v3"
				if err := os.WriteFile(agentSrc, []byte(tt.sourceV3), 0o644); err != nil {
					t.Fatal(err)
				}
				applyOut3 := captureStdout(func() {
					applyErr = cmdSync(scope, "", "", true, true)
				})
				if applyErr != nil {
					t.Fatalf("sync --apply v3: err = %v, out = %s", applyErr, applyOut3)
				}
				gotBytes3, err := os.ReadFile(localPath)
				if err != nil {
					t.Fatal(err)
				}
				if string(gotBytes3) != tt.wantAfterV3 {
					t.Errorf("content after v3:\ngot:  %q\nwant: %q", string(gotBytes3), tt.wantAfterV3)
				}
				if _, err := os.Stat(localPath + source.OrigSuffix); err == nil {
					t.Errorf("unexpected .orig file after v3 sync")
				}
			}
		})
	}
}

func TestSyncClientOwnedAgentFrontmatter_EndToEndInstall(t *testing.T) {
	isolatedConfig(t)

	srcDir := t.TempDir()
	agentSrc := filepath.Join(srcDir, "agents", "nav-pilot.agent.md")
	if err := os.MkdirAll(filepath.Dir(agentSrc), 0o755); err != nil {
		t.Fatal(err)
	}
	sourceV1 := "---\nname: nav-pilot\ndescription: v1\nmodel: Claude Opus 5.5\n---\n\nBody v1\n"
	if err := os.WriteFile(agentSrc, []byte(sourceV1), 0o644); err != nil {
		t.Fatal(err)
	}

	scope, err := ScopeUser()
	if err != nil {
		t.Fatal(err)
	}

	// Real install sets BaseHash in result.Files; no hand-populated state hashes.
	result := &installResult{quiet: true}
	if err := installArtifact(NewSourceResolver(srcDir), scope, nil, KindAgent, "nav-pilot", false, false, result); err != nil {
		t.Fatalf("installArtifact: %v", err)
	}
	if len(result.Files) != 1 || result.Files[0].BaseHash == "" {
		t.Fatalf("installArtifact did not record BaseHash: %+v", result.Files)
	}
	if err := writeScopedState(scope, &StateFile{
		Collection: "nav-pilot",
		Scope:      scope.Name,
		SourceRepo: defaultSourceRepo,
		SourceSHA:  "sha-v1",
		Files:      result.Files,
	}); err != nil {
		t.Fatal(err)
	}

	// Client changes model on disk.
	localPath := filepath.Join(scope.RootDir, "agents", "nav-pilot.agent.md")
	localEdited := "---\nname: nav-pilot\ndescription: v1\nmodel: mai-code-2-flash\n---\n\nBody v1\n"
	if err := os.WriteFile(localPath, []byte(localEdited), 0o644); err != nil {
		t.Fatal(err)
	}

	// Source updates to v2.
	sourceV2 := "---\nname: nav-pilot\ndescription: v2\nmodel: Claude Sonnet 5.5\n---\n\nBody v2\n"
	if err := os.WriteFile(agentSrc, []byte(sourceV2), 0o644); err != nil {
		t.Fatal(err)
	}

	origResolve := resolveSourceForSync
	t.Cleanup(func() { resolveSourceForSync = origResolve })
	resolveSourceForSync = func(string, string) (*source.Source, error) {
		return &source.Source{Dir: srcDir, SHA: "sha-v2", Version: "dev", Repo: defaultSourceRepo}, nil
	}

	var applyErr error
	applyOut := captureStdout(func() {
		applyErr = cmdSync(scope, "", "", true, true)
	})
	if applyErr != nil {
		t.Fatalf("cmdSync --apply: err = %v, out = %s", applyErr, applyOut)
	}
	jsonStart := strings.Index(applyOut, "{")
	if jsonStart < 0 {
		t.Fatalf("no JSON in apply output: %q", applyOut)
	}
	var doc syncResult
	if err := json.Unmarshal([]byte(applyOut[jsonStart:]), &doc); err != nil {
		t.Fatalf("unmarshal apply json: %v (out=%q)", err, applyOut)
	}
	if len(doc.ReplacedLocalEdits) != 0 {
		t.Errorf("unexpected ReplacedLocalEdits: %v", doc.ReplacedLocalEdits)
	}
	if _, err := os.Stat(localPath + source.OrigSuffix); err == nil {
		t.Errorf("unexpected .orig file created")
	}
	got, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nname: nav-pilot\ndescription: v2\nmodel: mai-code-2-flash\n---\n\nBody v2\n"
	if string(got) != want {
		t.Errorf("synced content:\ngot:  %q\nwant: %q", string(got), want)
	}
}

func TestIsClientOnlyAgentEdit_NonAgentRejected(t *testing.T) {
	rootDir := t.TempDir()
	relPath := "instructions/guide.instructions.md"
	fullPath := filepath.Join(rootDir, relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := "---\nname: guide\n---\n\nBody\n"
	if err := os.WriteFile(fullPath, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	rawHash, err := rawArtifactHash(fullPath, false)
	if err != nil {
		t.Fatal(err)
	}
	baseHash, err := source.StrippedAgentHash(fullPath)
	if err != nil {
		t.Fatal(err)
	}

	// Add only model: to a non-agent file; !source.IsAgentFile must reject it.
	edited := "---\nname: guide\nmodel: mai-code-2-flash\n---\n\nBody\n"
	if err := os.WriteFile(fullPath, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if isClientOnlyAgentEdit(rootDir, InstalledFile{Path: relPath, Hash: rawHash, BaseHash: baseHash}) {
		t.Errorf("isClientOnlyAgentEdit returned true for non-agent file %s", relPath)
	}
}

func TestInstallArtifact_UntrackedModelOnlyDiffIsNotOverwritten(t *testing.T) {
	isolatedConfig(t)

	srcDir := t.TempDir()
	agentSrc := filepath.Join(srcDir, "agents", "nav-pilot.agent.md")
	if err := os.MkdirAll(filepath.Dir(agentSrc), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentSrc, []byte("---\nname: nav-pilot\n---\n\nBody\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	scope, err := ScopeUser()
	if err != nil {
		t.Fatal(err)
	}
	localPath := filepath.Join(scope.RootDir, "agents", "nav-pilot.agent.md")
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		t.Fatal(err)
	}
	localContent := "---\nname: nav-pilot\nmodel: mai-code-2-flash\n---\n\nBody\n"
	if err := os.WriteFile(localPath, []byte(localContent), 0o644); err != nil {
		t.Fatal(err)
	}

	result := &installResult{quiet: true}
	if err := installArtifact(NewSourceResolver(srcDir), scope, nil, KindAgent, "nav-pilot", false, false, result); err != nil {
		t.Fatalf("installArtifact: %v", err)
	}
	if len(result.Existing) != 1 || result.Installed != 0 {
		t.Errorf("expected untracked file to be skipped as existing, got Existing=%v Installed=%d", result.Existing, result.Installed)
	}
	got, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != localContent {
		t.Errorf("untracked file was overwritten:\ngot:  %q\nwant: %q", string(got), localContent)
	}
}
