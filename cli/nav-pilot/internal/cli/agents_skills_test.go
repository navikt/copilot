package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/artifacts"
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

func shadowWarning(root string, state *StateFile, json bool) string {
	var buf bytes.Buffer
	warnAgentsSkillShadows(&buf, ScopeRepo(root), state, json)
	return buf.String()
}

func TestAgentsSkillShadowNames(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"Aksel", "legacy", "ignored", "teamets-egen"} {
		writeTeamSkill(t, root, n)
	}
	if err := os.MkdirAll(filepath.Join(root, ".agents", "skills", "uten-skill-md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".agents", "skills", "mappe-som-skill-md", "SKILL.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	state := &StateFile{Files: []InstalledFile{
		{Path: ".github/skills/aksel/"},
		{Path: ".github/skills/legacy/SKILL.md"},
		{Path: ".github/skills/ignored/", Status: fileStatusIgnored},
		{Path: ".github/skills/nais/"},
	}}
	got := strings.Join(agentsSkillShadows(ScopeRepo(root), state), ",")
	if got != "Aksel,legacy" {
		t.Errorf("shadows = %q, want Aksel,legacy (case-insensitive, per-file entry, ignored skipped)", got)
	}
	if got := teamAgentsSkills(root); len(got) != 4 {
		t.Errorf("teamAgentsSkills = %v, want only dirs with a SKILL.md file", got)
	}
	if out := shadowWarning(root, state, false); strings.Count(out, "\n") != 1 || !strings.Contains(out, "Aksel, legacy") {
		t.Errorf("want one line naming both, got %q", out)
	}
	if out := shadowWarning(root, state, true); out != "" {
		t.Errorf("warned in JSON mode: %q", out)
	}
}

// On a launch the warning is said once per set of names.
func TestAgentsSkillShadowOncePerChangeOnLaunch(t *testing.T) {
	isolatedConfig(t)
	prev := artifacts.LaunchNotices
	artifacts.LaunchNotices = true
	t.Cleanup(func() { artifacts.LaunchNotices = prev })

	root := t.TempDir()
	writeTeamSkill(t, root, "aksel")
	state := &StateFile{Files: []InstalledFile{{Path: ".github/skills/aksel/"}}}
	if shadowWarning(root, state, false) == "" {
		t.Fatal("first launch said nothing")
	}
	if out := shadowWarning(root, state, false); out != "" {
		t.Errorf("second launch repeated it: %q", out)
	}
	artifacts.LaunchNotices = false
	if shadowWarning(root, state, false) == "" {
		t.Error("a command the user ran must say it every time")
	}
}

// The state can never name .agents/skills, so sync, uninstall and orphan
// cleanup cannot remove a team skill there.
func TestRepoStateRejectsAgentsSkills(t *testing.T) {
	if err := ScopeRepo(t.TempDir()).ValidateStatePath(".agents/skills/aksel/"); err == nil {
		t.Error("repo scope accepted a state path under .agents/skills")
	}
}

// Fixed, then re-added: the notice comes back on the next launch.
func TestAgentsSkillShadowReturnsAfterFix(t *testing.T) {
	isolatedConfig(t)
	prev := artifacts.LaunchNotices
	artifacts.LaunchNotices = true
	t.Cleanup(func() { artifacts.LaunchNotices = prev })

	root := t.TempDir()
	writeTeamSkill(t, root, "aksel")
	shadowed := &StateFile{Files: []InstalledFile{{Path: ".github/skills/aksel/"}}}
	clean := &StateFile{Files: []InstalledFile{{Path: ".github/skills/nais/"}}}
	if shadowWarning(root, shadowed, false) == "" {
		t.Fatal("first launch said nothing")
	}
	_ = shadowWarning(root, clean, false)
	if shadowWarning(root, shadowed, false) == "" {
		t.Error("the clash came back, the notice did not")
	}
}

// A launch from a subdirectory still finds the repo scope's state.
func TestWarnRepoSkillShadowsFromSubdirectory(t *testing.T) {
	isolatedConfig(t)
	root := t.TempDir()
	writeTeamSkill(t, root, "aksel")
	scope := ScopeRepo(root)
	if err := writeScopedState(scope, &StateFile{Files: []InstalledFile{{Path: ".github/skills/aksel/"}}}); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "src", "app")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	var buf bytes.Buffer
	warnRepoSkillShadows(&buf, scope)
	if !strings.Contains(buf.String(), "aksel") {
		t.Errorf("no warning from a subdirectory: %q", buf.String())
	}
}
