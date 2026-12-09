package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/navikt/copilot/cli/nav-pilot/internal/artifacts"
	providerpkg "github.com/navikt/copilot/cli/nav-pilot/internal/provider"
)

// teamAgentsSkills lists the skills a team keeps in <root>/.agents/skills, the
// directory gh skill install, Copilot CLI and OpenCode share. nav-pilot only
// reads it: repo-scope installs still go to .github/skills, because VS Code's
// default Copilot harness does not read .agents/skills, and ValidateStatePath
// keeps every state entry under .github/ so no sync or uninstall can remove a
// file here.
func teamAgentsSkills(root string) []string {
	dir := filepath.Join(root, ".agents", "skills")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if fi, err := os.Stat(filepath.Join(dir, e.Name(), "SKILL.md")); err == nil && fi.Mode().IsRegular() {
			names = append(names, e.Name())
		}
	}
	return names
}

// agentsSkillShadows names the team skills in .agents/skills that share a name
// with a skill nav-pilot tracks in .github/skills. Copilot CLI and OpenCode
// read both directories and then see two skills with one name. Names compare
// case-insensitively: on macOS and Windows Foo and foo are one directory.
func agentsSkillShadows(scope *InstallScope, state *StateFile) []string {
	if scope == nil || scope.IsUser() || state == nil {
		return nil
	}
	tracked := map[string]bool{}
	for _, f := range state.Files {
		if f.Status == fileStatusIgnored {
			continue
		}
		// Whole-directory entries (.github/skills/x/) and the per-file
		// entries older versions wrote (.github/skills/x/SKILL.md).
		rest, ok := strings.CutPrefix(filepath.ToSlash(f.Path), ".github/skills/")
		if name, _, _ := strings.Cut(rest, "/"); ok && name != "" {
			tracked[strings.ToLower(name)] = true
		}
	}
	var out []string
	for _, n := range teamAgentsSkills(scope.RootDir) {
		if tracked[strings.ToLower(n)] {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// warnAgentsSkillShadows prints one act-now line when a team skill in
// .agents/skills has the name of a nav-pilot skill in .github/skills. On a
// launch it is said once per set of names; a command the user ran says it
// every time. Nothing in JSON mode.
func warnAgentsSkillShadows(w io.Writer, scope *InstallScope, state *StateFile, jsonOutput bool) {
	if jsonOutput || scope == nil || scope.IsUser() || artifacts.FirstRun {
		return
	}
	names := agentsSkillShadows(scope, state)
	sum := sha256.Sum256([]byte(scope.RootDir))
	// Recorded when empty too, so the notice returns if a name comes back.
	changed := artifacts.SeenChanged("agents-skill-shadow-"+hex.EncodeToString(sum[:8]), strings.Join(names, ","))
	if len(names) == 0 || !(changed || providerpkg.Verbose || !artifacts.LaunchNotices) {
		return
	}
	fmt.Fprintf(w, "%s Disse skillene finnes både i .agents/skills/ og .github/skills/: %s. Copilot CLI og OpenCode laster da to med samme navn. Gi skillen i .agents/skills/ et nytt navn.\n",
		yellow("⚠"), strings.Join(names, ", "))
}
