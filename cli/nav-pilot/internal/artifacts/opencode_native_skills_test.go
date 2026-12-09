package artifacts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A skill OpenCode reads from the project (.agents/skills here) is not copied
// into the global config, and the copy an earlier sync wrote goes only while it
// is still nav-pilot's bytes.
func TestSyncOpenCodeSkipsProjectSkills(t *testing.T) {
	sourceDir := setupTestSource(t)
	scopeDir := setupTestScope(t)
	outputDir := t.TempDir()
	repo := t.TempDir()
	t.Chdir(repo)

	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, scopeDir, outputDir, "v", "abc", ""); err != nil {
		t.Fatal(err)
	}
	owned := filepath.Join(outputDir, "skills", "security-review")
	edited := filepath.Join(outputDir, "skills", "watson-setup", "SKILL.md")
	if _, err := os.Stat(owned); err != nil {
		t.Fatalf("first sync did not write the skill: %v", err)
	}
	mustWrite(t, edited, "---\nname: watson-setup\ndescription: mine\n---\n\nMine.\n")

	for _, n := range []string{"security-review", "watson-setup"} {
		mustWrite(t, filepath.Join(repo, ".agents", "skills", n, "SKILL.md"), "---\nname: "+n+"\ndescription: team\n---\n")
	}
	if _, _, _, _, _, err := SyncOpenCodeArtifacts("opencode", sourceDir, scopeDir, outputDir, "v", "abc", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(owned); !os.IsNotExist(err) {
		t.Errorf("unmodified global copy of a project skill was kept (err=%v)", err)
	}
	data, err := os.ReadFile(edited)
	if err != nil || !strings.Contains(string(data), "Mine.") {
		t.Errorf("edited global copy was removed or changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".agents", "skills", "security-review", "SKILL.md")); err != nil {
		t.Errorf("team skill touched: %v", err)
	}
}

// pi does not read OpenCode's project directories, so it keeps every skill.
func TestSyncPiKeepsProjectSkills(t *testing.T) {
	sourceDir := setupTestSource(t)
	outputDir := t.TempDir()
	repo := t.TempDir()
	t.Chdir(repo)
	mustWrite(t, filepath.Join(repo, ".agents", "skills", "security-review", "SKILL.md"), "---\nname: security-review\ndescription: team\n---\n")
	if _, _, _, _, _, err := SyncOpenCodeArtifacts("pi", sourceDir, "", outputDir, "v", "abc", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outputDir, "skills", "security-review")); err != nil {
		t.Errorf("pi lost a skill: %v", err)
	}
}
