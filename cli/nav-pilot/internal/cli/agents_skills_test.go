package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTeamSkill(t *testing.T, root, name string) {
	t.Helper()
	dir := filepath.Join(root, ".agents", "skills", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAgentsSkillShadowWarnsOnSameName(t *testing.T) {
	root := t.TempDir()
	writeTeamSkill(t, root, "aksel")
	writeTeamSkill(t, root, "teamets-egen")
	if err := os.MkdirAll(filepath.Join(root, ".agents", "skills", "uten-skill-md"), 0o755); err != nil {
		t.Fatal(err)
	}
	state := &StateFile{Files: []InstalledFile{{Path: ".github/skills/aksel/"}, {Path: ".github/skills/nais/"}}}

	var buf bytes.Buffer
	warnAgentsSkillShadows(&buf, ScopeRepo(root), state)
	out := buf.String()
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, ": aksel.") {
		t.Errorf("want one line naming aksel only, got %q", out)
	}
	if got := teamAgentsSkills(root); len(got) != 2 {
		t.Errorf("teamAgentsSkills = %v, want the two dirs with SKILL.md", got)
	}

	buf.Reset()
	warnAgentsSkillShadows(&buf, ScopeRepo(root), &StateFile{Files: []InstalledFile{{Path: ".github/skills/nais/"}}})
	if buf.Len() != 0 {
		t.Errorf("warned without a shared name: %q", buf.String())
	}
}

// The state can never name .agents/skills, so sync, uninstall and orphan
// cleanup cannot remove a team skill there.
func TestRepoStateRejectsAgentsSkills(t *testing.T) {
	if err := ScopeRepo(t.TempDir()).ValidateStatePath(".agents/skills/aksel/"); err == nil {
		t.Error("repo scope accepted a state path under .agents/skills")
	}
}
