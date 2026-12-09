package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// teamAgentsSkills lists the skills a team keeps in <root>/.agents/skills, the
// directory gh skill install, Copilot CLI and OpenCode share. nav-pilot only
// reads it: repo-scope installs still go to .github/skills, because VS Code's
// default Copilot harness does not read .agents/skills, and ValidateStatePath
// keeps every state entry under .github/ so no sync or uninstall can remove a
// file here.
func teamAgentsSkills(root string) []string {
	entries, err := os.ReadDir(filepath.Join(root, ".agents", "skills"))
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, ".agents", "skills", e.Name(), "SKILL.md")); err == nil {
			names = append(names, e.Name())
		}
	}
	return names
}

// agentsSkillShadows names the team skills in .agents/skills that share a name
// with a skill nav-pilot tracks in .github/skills. Clients that read both
// directories then load two skills with one name.
func agentsSkillShadows(scope *InstallScope, state *StateFile) []string {
	if scope == nil || scope.IsUser() || state == nil {
		return nil
	}
	tracked := map[string]bool{}
	for _, f := range state.Files {
		p := filepath.ToSlash(f.Path)
		if name, ok := strings.CutPrefix(p, ".github/skills/"); ok {
			tracked[strings.TrimSuffix(name, "/")] = true
		}
	}
	var out []string
	for _, n := range teamAgentsSkills(scope.RootDir) {
		if tracked[n] {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// warnAgentsSkillShadows prints one act-now line when a team skill in
// .agents/skills has the name of a nav-pilot skill in .github/skills.
func warnAgentsSkillShadows(w io.Writer, scope *InstallScope, state *StateFile) {
	names := agentsSkillShadows(scope, state)
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(w, "%s Samme skill-navn i .agents/skills/ og .github/skills/: %s. Gi teamets skill et annet navn, ellers kan klienten laste begge.\n",
		yellow("⚠"), strings.Join(names, ", "))
}
