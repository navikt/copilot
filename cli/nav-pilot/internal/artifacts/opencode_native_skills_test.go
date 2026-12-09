package artifacts

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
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
	case <-done:
		t.Fatal("sync ran while another process held the lock")
	case <-time.After(300 * time.Millisecond):
	}
	_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
