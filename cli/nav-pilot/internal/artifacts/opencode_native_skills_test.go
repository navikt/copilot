package artifacts

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
)

func teamSkill(t *testing.T, repo, name string) {
	t.Helper()
	mustWrite(t, filepath.Join(repo, ".agents", "skills", name, "SKILL.md"), "---\nname: "+name+"\ndescription: team\n---\n")
}

func readSkill(t *testing.T, outputDir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(outputDir, "skills", name, "SKILL.md"))
	if err != nil {
		t.Fatalf("global copy of %s missing: %v", name, err)
	}
	return string(data)
}

// A repo skill (scope extra) that OpenCode also reads from .agents/skills is
// not written, compared case-insensitively. A source skill is always written.
func TestSyncOpenCodeSkipsExtraOpenCodeReadsItself(t *testing.T) {
	sourceDir := setupTestSource(t)
	scopeDir := setupTestScope(t)
	outputDir := t.TempDir()
	teamSkill(t, filepath.Dir(scopeDir), "Watson-Setup")
	teamSkill(t, filepath.Dir(scopeDir), "security-review")

	r, err := SyncOpenCodeArtifactsReport("opencode", sourceDir, scopeDir, outputDir, "v", "abc", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outputDir, "skills", "watson-setup")); !os.IsNotExist(err) {
		t.Errorf("repo skill OpenCode reads itself was copied (err=%v)", err)
	}
	// A source skill is never skipped: the global copy serves every repo.
	readSkill(t, outputDir, "security-review")
	if !slices.Contains(r.Skipped, "skills/watson-setup/") {
		t.Errorf("Skipped = %v, want watson-setup reported", r.Skipped)
	}
}

// pi does not read OpenCode's project directories, so it keeps the extra.
func TestSyncPiKeepsExtraWithProjectCopy(t *testing.T) {
	sourceDir := setupTestSource(t)
	scopeDir := setupTestScope(t)
	outputDir := t.TempDir()
	teamSkill(t, filepath.Dir(scopeDir), "watson-setup")
	if _, _, _, _, _, err := SyncOpenCodeArtifacts("pi", sourceDir, scopeDir, outputDir, "v", "abc", ""); err != nil {
		t.Fatal(err)
	}
	readSkill(t, outputDir, "watson-setup")
}

// The skip only skips the write. A copy an earlier sync wrote stays, with its
// state entry, and a source skill is never skipped: switching between repo A
// (team copies of both) and repo B (none) deletes and rewrites nothing.
func TestSyncOpenCodeSkipNeverDeletesAcrossRepos(t *testing.T) {
	sourceDir := setupTestSource(t)
	scopeA := setupTestScope(t)
	scopeB := setupTestScope(t)
	outputDir := t.TempDir()

	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, scopeA, outputDir, "v", "abc", ""); err != nil {
		t.Fatal(err)
	}
	extra := readSkill(t, outputDir, "watson-setup")
	src := readSkill(t, outputDir, "security-review")
	teamSkill(t, filepath.Dir(scopeA), "watson-setup")
	teamSkill(t, filepath.Dir(scopeA), "security-review")

	for i, scope := range []string{scopeA, scopeB, scopeA} {
		if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, scope, outputDir, "v", "abc", ""); err != nil {
			t.Fatal(err)
		}
		if got := readSkill(t, outputDir, "watson-setup"); got != extra {
			t.Errorf("run %d: earlier copy of the skipped extra changed", i)
		}
		if got := readSkill(t, outputDir, "security-review"); got != src {
			t.Errorf("run %d: source skill changed", i)
		}
		state, _ := ReadOpenCodeState(outputDir)
		if !slices.ContainsFunc(state.Files, func(f domain.InstalledFile) bool { return f.Path == "skills/watson-setup/" }) {
			t.Errorf("run %d: state lost the kept copy's entry", i)
		}
	}
}

// A sync waits for another holder of the outputDir lock.
func TestSyncOpenCodeWaitsForLock(t *testing.T) {
	sourceDir := setupTestSource(t)
	outputDir := t.TempDir()
	lock, err := os.Open(outputDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, "", outputDir, "v", "abc", "")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("sync ran while another process held the lock (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A dry run only reads, so it shares the lock with another reader.
func TestSyncOpenCodeDryRunSharesLock(t *testing.T) {
	sourceDir := setupTestSource(t)
	outputDir := t.TempDir()
	lock, err := os.Open(outputDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := SyncOpenCodeArtifactsReport("opencode", sourceDir, "", outputDir, "v", "abc", "", true)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		<-done
		t.Fatal("dry run waited for a shared lock")
	}
}

func scopeWithSkill(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), ".github")
	mustWrite(t, filepath.Join(dir, "skills", name, "SKILL.md"), "---\nname: "+name+"\ndescription: repo\n---\n")
	return dir
}

// Names differ only in case between repos: A skips its Watson-Setup because
// OpenCode reads it, and B's watson-setup copy must survive the trip.
func TestSyncOpenCodeSkipMixedCaseAcrossRepos(t *testing.T) {
	sourceDir := setupTestSource(t)
	scopeA := scopeWithSkill(t, "Watson-Setup")
	teamSkill(t, filepath.Dir(scopeA), "watson-setup")
	scopeB := scopeWithSkill(t, "watson-setup")
	outputDir := t.TempDir()

	if _, err := SyncOpenCodeArtifactsReport("opencode", sourceDir, scopeB, outputDir, "v", "abc", "", false); err != nil {
		t.Fatal(err)
	}
	want := readSkill(t, outputDir, "watson-setup")
	r, err := SyncOpenCodeArtifactsReport("opencode", sourceDir, scopeA, outputDir, "v", "abc", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Skipped, "skills/Watson-Setup/") || len(r.Removed) != 0 {
		t.Errorf("report = skipped %v removed %v, want Watson-Setup skipped and nothing removed", r.Skipped, r.Removed)
	}
	if got := readSkill(t, outputDir, "watson-setup"); got != want {
		t.Error("repo B's copy changed while syncing repo A")
	}
}

// An agentpakke skill the repo also has is written, and reported as shadowed.
func TestSyncOpenCodeWritesShadowedSourceSkill(t *testing.T) {
	sourceDir := setupTestSource(t)
	scopeDir := scopeWithSkill(t, "unrelated")
	teamSkill(t, filepath.Dir(scopeDir), "Security-Review")
	r, err := SyncOpenCodeArtifactsReport("opencode", sourceDir, scopeDir, t.TempDir(), "v", "abc", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Shadowed, "skills/security-review/") {
		t.Errorf("Shadowed = %v, want security-review", r.Shadowed)
	}
}

// Only the repo root counts, and a symlinked SKILL.md does not.
func TestOpenCodeProjectSkillsRepoRootOnly(t *testing.T) {
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	teamSkill(t, parent, "outside")
	teamSkill(t, repo, "inside")
	target := filepath.Join(parent, "target.md")
	mustWrite(t, target, "x")
	mustMkdir(t, filepath.Join(repo, ".agents", "skills", "linked"))
	if err := os.Symlink(target, filepath.Join(repo, ".agents", "skills", "linked", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	teamSkill(t, parent, "elsewhere")
	if err := os.Symlink(filepath.Join(parent, ".agents", "skills", "elsewhere"), filepath.Join(repo, ".agents", "skills", "linkeddir")); err != nil {
		t.Fatal(err)
	}
	got := openCodeProjectSkills(filepath.Join(repo, ".github"))
	if !got["inside"] || got["outside"] || got["linked"] || got["linkeddir"] {
		t.Errorf("openCodeProjectSkills = %v, want only inside", got)
	}
}

// A scope skill that differs from a source skill only in case is the same
// directory on macOS and Windows, so it is not an extra.
func TestWithScopeExtrasIgnoresCase(t *testing.T) {
	scopeDir := scopeWithSkill(t, "Security-Review")
	src := []source.Resolved{{Name: "security-review"}}
	if got := withScopeExtras(src, scopeDir, source.KindSkill); len(got) != 1 {
		t.Errorf("withScopeExtras = %v, want the source entry only", got)
	}
}
