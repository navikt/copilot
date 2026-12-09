package artifacts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
)

const (
	openCodeStateFileName = ".nav-pilot-state.json"
	OpenCodeCollection    = "opencode-export"
	OpenCodeScopeName     = "opencode"
)

func openCodeStateFilePath(outputDir string) string {
	return filepath.Join(outputDir, openCodeStateFileName)
}

// ReadOpenCodeState reads the nav-pilot state from the opencode output directory.
// Uses ReadStateRaw (no InstallScope validation) because opencode paths follow
// different conventions (skills/, commands/, agents/, AGENTS.md) than .github/.
func ReadOpenCodeState(outputDir string) (*domain.StateFile, error) {
	s, err := ReadStateRaw(openCodeStateFilePath(outputDir))
	if err != nil || s == nil {
		return s, err
	}
	if s.Scope != OpenCodeScopeName {
		return nil, fmt.Errorf("state file scope mismatch: expected %q, got %q", OpenCodeScopeName, s.Scope)
	}
	for _, f := range s.Files {
		if err := ValidateOpenCodeStatePath(f.Path); err != nil {
			return nil, fmt.Errorf("unsafe opencode state file: %w", err)
		}
	}
	return s, nil
}

// WriteOpenCodeState writes the nav-pilot state to the opencode output directory.
// Uses WriteStateAt (atomic write + symlink guard) with outputDir as the boundary.
func WriteOpenCodeState(outputDir string, state *domain.StateFile) error {
	return WriteStateAt(openCodeStateFilePath(outputDir), outputDir, state)
}

// ValidateOpenCodeStatePath checks that a path in the opencode state file is safe.
// OpenCode artifacts live outside .github/, so different prefix rules apply.
func ValidateOpenCodeStatePath(p string) error {
	if filepath.IsAbs(p) {
		return fmt.Errorf("absolute path not allowed: %s", p)
	}
	if strings.Contains(p, "..") {
		return fmt.Errorf("path traversal not allowed: %s", p)
	}
	normalized := filepath.ToSlash(p)
	if normalized == "AGENTS.md" {
		return nil
	}
	for _, prefix := range []string{"skills/", "commands/", "agents/", "instructions/"} {
		if strings.HasPrefix(normalized, prefix) {
			return nil
		}
	}
	return fmt.Errorf("path outside allowed opencode directories: %s", p)
}

// NavPilotOwns reports whether a tracked file is still byte-for-byte what
// nav-pilot wrote, and is therefore nav-pilot's to remove. A conflicted entry
// never is: its recorded hash is the user's own copy, so a hash comparison
// would call it untouched.
//
// Note that the write path disagrees about a conflicted entry: stateHashes in
// [SyncOpenCodeArtifacts] leaves it out, so the sync after a conflict is
// reported treats the path as untracked and overwrites it. This function treats
// it as the user's for good. The write path is the older half and the wrong
// one, but it is a separate bug with its own issue, not something to change
// under a fix for what the scope materializes.
func NavPilotOwns(outputDir string, f domain.InstalledFile) bool {
	if f.Status == domain.FileStatusConflict {
		return false
	}
	rel := filepath.Join(outputDir, f.Path)
	if err := source.CheckSymlink(rel, outputDir); err != nil {
		return false
	}
	current, err := source.RawArtifactHash(rel, strings.HasSuffix(f.Path, "/"))
	if os.IsNotExist(err) {
		return true // already gone; removing it is a no-op
	}
	if err != nil {
		return false // unreadable is not permission to delete
	}
	return current == f.Hash
}

// withScopeExtras appends the artifacts of a kind that the installed scope has
// and the source checkout does not. Names already present in entries are left
// alone, so the source stays authoritative and the order of the source entries
// is unchanged.
func withScopeExtras(entries []source.Resolved, scopeDir string, kind *source.ArtifactKind) []source.Resolved {
	if scopeDir == "" {
		return entries
	}
	seen := make(map[string]bool, len(entries))
	// Case-insensitive: on macOS and Windows Foo and foo are one directory.
	for _, e := range entries {
		seen[strings.ToLower(e.Name)] = true
	}
	for _, e := range source.NewSourceResolver(scopeDir).List(kind) {
		if !seen[strings.ToLower(e.Name)] {
			entries = append(entries, e)
		}
	}
	return entries
}

// openCodeProjectSkills names, lowercased, the skills OpenCode reads itself
// from the repo whose scope is scopeDir: .opencode/skills, .claude/skills and
// .agents/skills (opencode.ai/docs/skills, "Project skill directories";
// nav-pilot supports only opencode 2, see opencode_policy.go). OpenCode also
// walks above the repo, but only the repo root counts here: a directory
// outside the repo, such as /tmp/.agents/skills, must not stop nav-pilot from
// writing a copy. A missed name costs a duplicate, a wrong one a missing
// skill. Symlinks anywhere between the repo root and SKILL.md disqualify it.
// Lowercased because macOS and Windows file systems treat Foo and foo as one
// directory.
func openCodeProjectSkills(scopeDir string) map[string]bool {
	names := map[string]bool{}
	if scopeDir == "" {
		return names
	}
	abs, err := filepath.Abs(filepath.Clean(scopeDir))
	if err != nil {
		return names
	}
	repo := filepath.Dir(abs)
	for _, sub := range []string{".opencode", ".claude", ".agents"} {
		root := filepath.Join(repo, sub, "skills")
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			md := filepath.Join(root, e.Name(), "SKILL.md")
			if source.CheckSymlink(md, repo) != nil {
				continue
			}
			if fi, err := os.Lstat(md); err == nil && fi.Mode().IsRegular() {
				names[strings.ToLower(e.Name())] = true
			}
		}
	}
	return names
}

// lockOutputDir takes an flock on outputDir: shared for a dry run, which only
// reads, exclusive otherwise. EINTR is retried. Where the file system has no
// locks (ENOLCK on NFS without lockd, EOPNOTSUPP on some SMB and FUSE mounts)
// it warns and goes on unlocked, as telemetry's spool does. A dry run on a
// directory that does not exist yet has nothing to lock.
func lockOutputDir(outputDir string, dryRun bool) (func(), error) {
	f, err := os.Open(outputDir)
	if err != nil {
		if dryRun && os.IsNotExist(err) {
			return func() {}, nil
		}
		return nil, fmt.Errorf("opening %s to lock it: %w", outputDir, err)
	}
	how := syscall.LOCK_EX
	if dryRun {
		how = syscall.LOCK_SH
	}
	for {
		err = syscall.Flock(int(f.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if errors.Is(err, syscall.ENOLCK) || errors.Is(err, syscall.EOPNOTSUPP) {
		fmt.Fprintf(os.Stderr, "%s Kan ikke låse %s (filsystemet støtter ikke låser). Fortsetter uten lås.\n", domain.Yellow("⚠"), outputDir)
		err = nil
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("locking %s: %w", outputDir, err)
	}
	return func() { _ = f.Close() }, nil
}

// priorEntry is the state entry an earlier sync recorded for path.
func priorEntry(state *domain.StateFile, path string) (domain.InstalledFile, bool) {
	if state != nil {
		for _, f := range state.Files {
			if strings.EqualFold(f.Path, path) {
				return f, true
			}
		}
	}
	return domain.InstalledFile{}, false
}

// hookWarningSaid records the clients the skipped-hooks warning has been
// printed for in this process.
var hookWarningSaid sync.Map

// InstalledHookNames lists the hooks nav-pilot installed, user and repo
// scope (the repo of the working directory, as repoScopeDir uses), which an
// opencode launch runs through the hooks bridge. The cli
// package sets it, since the scopes are its business.
var InstalledHookNames func() []string

// SyncOpenCodeArtifacts materializes Nav context into outputDir with conflict detection
// and state tracking. It is the writer the opencode and pi launches use.
//
// scopeDir is the installed scope the session runs against (a repo's .github/),
// or "" when there is none. Skills, prompts and agents that live in the scope
// but not in the source checkout are materialized too: a team that adds a skill
// by hand under .github/skills/ gets it in Copilot because Copilot reads the
// scope directly, and used to lose it in opencode because only the source was
// read here. The source still wins on a name collision, so a scope with nothing
// hand-added produces exactly what it did before.
//
// Instructions are deliberately not merged from the scope. outputDir is the
// user's global opencode config, and AGENTS.md is always-on context: a repo's
// instructions would be in every prompt in every other repo until the next sync.
// A skill or an agent from another repo is visible there too, by name and
// description in the tool listing and the agent picker, but its body is only
// read when it is invoked. That is a smaller price than always-on prose, which
// is why the two are treated differently. [ExportOpenCode] writes project-local
// files instead, and merges instructions for that reason.
func SyncOpenCodeArtifacts(client, sourceDir, scopeDir, outputDir, sourceVersion, sourceSHA, sourceRepo string) (skills, commands, agents, instructions int, conflicts []string, err error) {
	return syncOpenCode(client, sourceDir, scopeDir, outputDir, sourceVersion, sourceSHA, sourceRepo, false, &OpenCodeSyncReport{})
}

// SyncOpenCodeArtifactsWithReport is [SyncOpenCodeArtifacts] that also
// returns the report, for a launch that has notices to give from it.
func SyncOpenCodeArtifactsWithReport(client, sourceDir, scopeDir, outputDir, sourceVersion, sourceSHA, sourceRepo string) (skills, commands, agents, instructions int, report OpenCodeSyncReport, err error) {
	skills, commands, agents, instructions, report.Conflicts, err = syncOpenCode(client, sourceDir, scopeDir, outputDir, sourceVersion, sourceSHA, sourceRepo, false, &report)
	return skills, commands, agents, instructions, report, err
}

// OpenCodeSyncReport is what one materialization did, or on a dry run would
// do, to files a previous one wrote.
type OpenCodeSyncReport struct {
	Conflicts []string
	// Skipped names repo skills not written because OpenCode reads a project
	// copy with the same name itself.
	Skipped []string
	// Shadowed names agentpakke skills that were written although the repo
	// has its own skill with that name, which OpenCode uses instead.
	Shadowed []string
	// Removed names files nav-pilot wrote that the new set no longer has, and
	// that were still byte-for-byte nav-pilot's, so they went.
	Removed []string
	// Kept names files the new set no longer has that changed since nav-pilot
	// wrote them. They stay, and stay tracked (see the removal loop).
	Kept []string
	// Unchanged is true when the sync found nothing to write or remove.
	Unchanged bool
}

// SyncOpenCodeArtifactsReport is [SyncOpenCodeArtifacts] for `nav-pilot sync`:
// it says what it removed and what it kept, and with dryRun it writes and
// removes nothing and says what it would have done.
func SyncOpenCodeArtifactsReport(client, sourceDir, scopeDir, outputDir, sourceVersion, sourceSHA, sourceRepo string, dryRun bool) (OpenCodeSyncReport, error) {
	var r OpenCodeSyncReport
	_, _, _, _, conflicts, err := syncOpenCode(client, sourceDir, scopeDir, outputDir, sourceVersion, sourceSHA, sourceRepo, dryRun, &r)
	r.Conflicts = conflicts
	return r, err
}

func syncOpenCode(client, sourceDir, scopeDir, outputDir, sourceVersion, sourceSHA, sourceRepo string, dryRun bool, report *OpenCodeSyncReport) (skills, commands, agents, instructions int, conflicts []string, err error) {
	// Composing may fetch bases over git, so it runs before the lock.
	resolver, bases, err := composedContent(sourceDir, sourceRepo)
	if err != nil {
		return 0, 0, 0, 0, nil, err
	}
	defer bases.Cleanup()
	// Two launches, or a launch and a sync, read, write and prune the same
	// directory and state file; the lock orders them as withConsent does.
	if !dryRun {
		if err := os.MkdirAll(outputDir, 0o755); err != nil {
			return 0, 0, 0, 0, nil, err
		}
	}
	if unlock, err := lockOutputDir(outputDir, dryRun); err != nil {
		return 0, 0, 0, 0, nil, err
	} else {
		defer unlock()
	}
	existingState, _ := ReadOpenCodeState(outputDir)
	stateHashes := map[string]string{}
	stillConflicted := map[string]bool{}
	if existingState != nil {
		conflicted := map[string]bool{}
		for _, f := range existingState.Files {
			stateHashes[f.Path] = f.Hash
			if f.Status == domain.FileStatusConflict {
				// A conflict stands until the user resolves it (#580).
				//
				// Dropping the entry here meant the next sync found no stored
				// hash, isConflict returned false, and the write went through:
				// the first sync after an edit reported the conflict and left
				// the file alone, the second overwrote it in silence. That made
				// a conflicted file safer if its author left the repo than if
				// they stayed in it, and it disagreed with navPilotOwns, which
				// has treated a conflict entry as the user's for good since
				// #579.
				conflicted[f.Path] = true
			}
		}
		stillConflicted = conflicted
	}

	isConflict := func(relPath, dstPath string, isDir bool) (bool, string) {
		if source.CheckSymlink(dstPath, outputDir) != nil {
			return false, ""
		}
		// Already conflicted and not yet resolved: still the user's.
		if stillConflicted[relPath] {
			return true, ""
		}
		storedHash, inState := stateHashes[relPath]
		if !inState {
			return false, ""
		}
		if _, statErr := os.Stat(dstPath); os.IsNotExist(statErr) {
			return false, ""
		}
		currentHash, hashErr := source.RawArtifactHash(dstPath, isDir)
		if hashErr != nil {
			return false, ""
		}
		return currentHash != storedHash, currentHash
	}
	conflictHash := func(dstPath string, isDir bool, currentHash string) string {
		if currentHash != "" {
			return currentHash
		}
		h, _ := source.RawArtifactHash(dstPath, isDir)
		return h
	}
	// The hash is the file's after the write: on a dry run, what the write
	// would leave, so the state it builds says whether --apply has anything
	// to do.
	writeOpenCodeFile := func(dstPath string, data []byte, currentHash string) (string, error) {
		h := source.BytesHash(data)
		if dryRun {
			return h, nil
		}
		if currentHash != h {
			if err := writeFile(dstPath, data); err != nil {
				return "", err
			}
		}
		return h, nil
	}

	var files []domain.InstalledFile
	primaries, err := openCodePrimaries(sourceDir)
	if err != nil {
		return skills, commands, agents, instructions, conflicts, err
	}

	// Hooks are not materialized: they are code, and they run from where
	// `nav-pilot install` put them. An opencode launch hands the installed
	// gates, agentpakke hooks included, to the hooks bridge
	// (provider/hooks-bridge-v2.js, #1025, #709), which runs them from
	// tool.execute.before as Copilot CLI does. So for opencode the ones worth
	// a line are those the source ships and nobody installed. pi has no
	// bridge, so there every hook is named. Said out loud rather than skipped
	// in silence: a user would otherwise believe the gate came along.
	// ValidateOpenCodeStatePath keeps refusing hooks/ regardless, so nothing
	// can slip in through state either.
	var skipped, installed []string
	if client == "opencode" && InstalledHookNames != nil {
		installed = InstalledHookNames()
	}
	for _, h := range resolver.List(source.KindHook) {
		if client != "opencode" || !slices.Contains(installed, h.Name) {
			skipped = append(skipped, h.Name)
		}
	}
	// stderr, not stdout: this function also runs under `nav-pilot sync
	// --json`, and a source with hooks prepended this line to the JSON
	// document. Once per client per run: a launch materializes again.
	// And once per set of missing hooks, not on every launch: the next line
	// comes when the set changes.
	if len(skipped) > 0 {
		if FirstRun {
			// Not marked seen: the next launch says it if the install
			// that follows the wizard did not add them.
			skipped = nil
		} else if _, said := hookWarningSaid.LoadOrStore(client, true); said || (LaunchNotices && !SeenChanged("hooks-not-installed-"+client, strings.Join(skipped, ","))) {
			skipped = nil
		}
	}
	if len(skipped) > 0 {
		if client == "opencode" {
			fmt.Fprintf(os.Stderr, "  %s %d hook(s) the source ships are not installed, so they do not run: %s. Run nav-pilot install to add them.\n",
				domain.Yellow("⚠"), len(skipped), strings.Join(skipped, ", "))
		} else {
			fmt.Fprintf(os.Stderr, "  %s %d hook(s) not installed for %s: %s. Hooks run under copilot and opencode only; see navikt/copilot#709.\n",
				domain.Yellow("⚠"), len(skipped), client, strings.Join(skipped, ", "))
		}
	}

	var native map[string]bool
	if client == "opencode" {
		native = openCodeProjectSkills(scopeDir)
	}
	sourceSkills := resolver.List(source.KindSkill)
	for i, skill := range withScopeExtras(sourceSkills, scopeDir, source.KindSkill) {
		relPath := "skills/" + skill.Name + "/"
		dstDir := filepath.Join(outputDir, "skills", skill.Name)
		if i >= len(sourceSkills) && native[strings.ToLower(skill.Name)] {
			// A repo skill OpenCode also reads from the project is not written
			// to the global config. A copy an earlier sync wrote stays, with its
			// state entry: another repo's session may be using it.
			report.Skipped = append(report.Skipped, relPath)
			if prior, ok := priorEntry(existingState, relPath); ok {
				files = append(files, prior)
			}
			continue
		}
		if native[strings.ToLower(skill.Name)] {
			// The agentpakke skill is still written; OpenCode uses the repo's.
			report.Shadowed = append(report.Shadowed, relPath)
		}
		if conflict, currentHash := isConflict(relPath, dstDir, true); conflict {
			files = append(files, domain.InstalledFile{Path: relPath, Hash: conflictHash(dstDir, true, currentHash), Status: domain.FileStatusConflict})
			conflicts = append(conflicts, relPath)
			continue
		} else {
			if err := source.CheckSymlink(dstDir, outputDir); err != nil {
				return skills, commands, agents, instructions, conflicts, fmt.Errorf("skill %s: %w", skill.Name, err)
			}
			var changed bool
			if !dryRun {
				if mkErr := os.MkdirAll(filepath.Dir(dstDir), 0o755); mkErr != nil {
					return skills, commands, agents, instructions, conflicts, mkErr
				}
				var cpErr error
				if changed, cpErr = syncDirSimple(skill.AbsPath, dstDir); cpErr != nil {
					return skills, commands, agents, instructions, conflicts, fmt.Errorf("skill %s: %w", skill.Name, cpErr)
				}
			}
			h := currentHash
			if dryRun {
				h, _ = source.RawArtifactHash(skill.AbsPath, true)
			} else if changed || h == "" {
				h, _ = source.RawArtifactHash(dstDir, true)
			}
			files = append(files, domain.InstalledFile{Path: relPath, Hash: h})
			skills++
		}
	}

	for _, entry := range withScopeExtras(resolver.List(source.KindPrompt), scopeDir, source.KindPrompt) {
		if entry.IsDir {
			continue
		}
		relPath := "commands/" + entry.Name + ".md"
		dstPath := filepath.Join(outputDir, "commands", entry.Name+".md")
		conflict, currentHash := isConflict(relPath, dstPath, false)
		if conflict {
			files = append(files, domain.InstalledFile{Path: relPath, Hash: conflictHash(dstPath, false, currentHash), Status: domain.FileStatusConflict})
			conflicts = append(conflicts, relPath)
			continue
		}
		data, readErr := os.ReadFile(entry.AbsPath)
		if readErr != nil {
			return skills, commands, agents, instructions, conflicts, fmt.Errorf("prompt %s: %w", entry.Name, readErr)
		}
		if err := source.CheckSymlink(dstPath, outputDir); err != nil {
			return skills, commands, agents, instructions, conflicts, fmt.Errorf("command %s: %w", entry.Name, err)
		}
		h, wErr := writeOpenCodeFile(dstPath, transformPrompt(data), currentHash)
		if wErr != nil {
			return skills, commands, agents, instructions, conflicts, fmt.Errorf("command %s: %w", entry.Name, wErr)
		}
		files = append(files, domain.InstalledFile{Path: relPath, Hash: h})
		commands++
	}

	// The same layout the export path reads (#728): a pakke that declares where
	// its agents live is mirrored from there, not from the canonical names.
	for _, entry := range withLocalWorker(withScopeExtras(agentEntries(resolver), scopeDir, source.KindAgent)) {
		relPath := "agents/" + entry.Name + ".md"
		dstPath := filepath.Join(outputDir, "agents", entry.Name+".md")
		conflict, currentHash := isConflict(relPath, dstPath, false)
		if _, tracked := stateHashes[relPath]; entry.Data != nil && !tracked {
			// The built-in worker lands where no pakke put one, so a file already
			// there is the developer's own, likely written by hand for this gap.
			if _, statErr := os.Stat(dstPath); statErr == nil {
				conflict = true
			}
		}
		if conflict {
			files = append(files, domain.InstalledFile{Path: relPath, Hash: conflictHash(dstPath, false, currentHash), Status: domain.FileStatusConflict})
			conflicts = append(conflicts, relPath)
			continue
		}
		data, readErr := readEntry(entry)
		if readErr != nil {
			return skills, commands, agents, instructions, conflicts, fmt.Errorf("agent %s: %w", entry.Name, readErr)
		}
		if err := source.CheckSymlink(dstPath, outputDir); err != nil {
			return skills, commands, agents, instructions, conflicts, fmt.Errorf("agent %s: %w", entry.Name, err)
		}
		h, wErr := writeOpenCodeFile(dstPath, transformAgent(data, entry.Name, primaries), currentHash)
		if wErr != nil {
			return skills, commands, agents, instructions, conflicts, fmt.Errorf("agent %s: %w", entry.Name, wErr)
		}
		files = append(files, domain.InstalledFile{Path: relPath, Hash: h})
		agents++
	}

	globalSections, scopedRefs, collErr := collectInstructionData(resolver)
	if collErr != nil {
		return skills, commands, agents, instructions, conflicts, collErr
	}
	if len(globalSections) > 0 || len(scopedRefs) > 0 {
		for _, ref := range scopedRefs {
			relPath := "instructions/" + ref.Name + ".md"
			dstPath := filepath.Join(outputDir, "instructions", ref.Name+".md")
			conflict, currentHash := isConflict(relPath, dstPath, false)
			if conflict {
				files = append(files, domain.InstalledFile{Path: relPath, Hash: conflictHash(dstPath, false, currentHash), Status: domain.FileStatusConflict})
				conflicts = append(conflicts, relPath)
				continue
			}
			if err := source.CheckSymlink(dstPath, outputDir); err != nil {
				return skills, commands, agents, instructions, conflicts, fmt.Errorf("instruction %s: %w", ref.Name, err)
			}
			h, wErr := writeOpenCodeFile(dstPath, ref.Body, currentHash)
			if wErr != nil {
				return skills, commands, agents, instructions, conflicts, fmt.Errorf("instruction %s: %w", ref.Name, wErr)
			}
			files = append(files, domain.InstalledFile{Path: relPath, Hash: h})
		}

		agentsMDPath := filepath.Join(outputDir, "AGENTS.md")
		if conflict, currentHash := isConflict("AGENTS.md", agentsMDPath, false); conflict {
			files = append(files, domain.InstalledFile{Path: "AGENTS.md", Hash: conflictHash(agentsMDPath, false, currentHash), Status: domain.FileStatusConflict})
			conflicts = append(conflicts, "AGENTS.md")
		} else {
			agentsMD := buildLeanAGENTSmd(globalSections, scopedRefs, instructionsRefDir(outputDir, true))
			if err := source.CheckSymlink(agentsMDPath, outputDir); err != nil {
				return skills, commands, agents, instructions, conflicts, fmt.Errorf("AGENTS.md: %w", err)
			}
			h, wErr := writeOpenCodeFile(agentsMDPath, agentsMD, currentHash)
			if wErr != nil {
				return skills, commands, agents, instructions, conflicts, fmt.Errorf("AGENTS.md: %w", wErr)
			}
			files = append(files, domain.InstalledFile{Path: "AGENTS.md", Hash: h})
		}
		instructions = len(globalSections) + len(scopedRefs)
	}

	// Build map of new/updated files
	newFilesMap := make(map[string]bool)
	for _, f := range files {
		newFilesMap[f.Path] = true
	}

	// Delete old files that are not in the new file set, but only the ones
	// nav-pilot still owns: an entry marked conflict, or one whose bytes have
	// changed since nav-pilot wrote them, belongs to the user now. The set
	// shrinks for two reasons, and only one of them is a removal upstream. The
	// other is a scope that is no longer there, which happens on every switch to
	// another repo, so deleting on hash-blind absence would throw away a locally
	// edited file for no better reason than the working directory.
	//
	// A file that survives stays in the state, with the hash and status it had.
	// Dropping it would leave an untracked orphan that the next sync from the
	// scope it came from overwrites without a word, since isConflict only knows
	// paths the state names. Kept in state, that same sync sees the hash differ
	// and reports a conflict instead. The state therefore grows only by files
	// the user has edited, and `nav-pilot status` can show them.
	if existingState != nil {
		for _, f := range existingState.Files {
			if newFilesMap[f.Path] {
				continue
			}
			dst := filepath.Join(outputDir, f.Path)
			if err := source.CheckSymlink(dst, outputDir); err != nil {
				return skills, commands, agents, instructions, conflicts, fmt.Errorf("removing %s: %w", f.Path, err)
			}
			_, statErr := os.Lstat(dst)
			present := statErr == nil
			if !NavPilotOwns(outputDir, f) {
				files = append(files, f)
				if present {
					report.Kept = append(report.Kept, f.Path)
				}
				continue
			}
			if dryRun {
				if present {
					report.Removed = append(report.Removed, f.Path)
				}
				continue
			}
			var rmErr error
			if strings.HasSuffix(f.Path, "/") {
				rmErr = os.RemoveAll(dst)
			} else {
				rmErr = os.Remove(dst)
			}
			if rmErr != nil && !os.IsNotExist(rmErr) {
				// Still there, so still tracked: dropping the entry would leave
				// an orphan the next launch overwrites without a word.
				fmt.Fprintf(os.Stderr, "%s could not remove %s: %v\n", domain.Yellow("⚠"), dst, rmErr)
				files = append(files, f)
				report.Kept = append(report.Kept, f.Path)
				continue
			}
			if present {
				report.Removed = append(report.Removed, f.Path)
			}
		}
	}

	// The order WriteStateAt stores, so the comparison below is by content:
	// in build order it never matched a written state.
	slices.SortStableFunc(files, func(a, b domain.InstalledFile) int { return strings.Compare(a.Path, b.Path) })
	newState := &domain.StateFile{
		Collection:  OpenCodeCollection,
		Version:     sourceVersion,
		Scope:       OpenCodeScopeName,
		SourceRepo:  sourceRepo,
		SourceSHA:   sourceSHA,
		InstalledAt: time.Now().UTC().Format("2006-01-02T15:04:05Z07:00"),
		Files:       files,
	}
	// Entries carried over untouched above keep their own unknown keys; the
	// ones this sync rebuilt do not, and neither does the top level (#588).
	newState.PreserveUnknownFrom(existingState)
	unchanged := openCodeStateUnchanged(existingState, newState)
	if report != nil {
		report.Unchanged = unchanged
	}
	if dryRun || unchanged {
		return skills, commands, agents, instructions, conflicts, nil
	}
	if wErr := WriteOpenCodeState(outputDir, newState); wErr != nil {
		fmt.Fprintf(os.Stderr, "%s could not write opencode state: %v\n", domain.Yellow("⚠"), wErr)
	}

	return skills, commands, agents, instructions, conflicts, nil
}

func openCodeStateUnchanged(old, cur *domain.StateFile) bool {
	if old == nil || len(old.Unknown) > 0 {
		return false
	}
	if old.Collection != cur.Collection ||
		old.Version != cur.Version ||
		old.Scope != cur.Scope ||
		old.SourceRepo != cur.SourceRepo ||
		old.SourceSHA != cur.SourceSHA ||
		len(old.Files) != len(cur.Files) {
		return false
	}
	for i := range old.Files {
		a, b := old.Files[i], cur.Files[i]
		if a.Path != b.Path || a.Hash != b.Hash || a.Status != b.Status || len(a.Unknown) > 0 {
			return false
		}
	}
	return true
}

// PrintOpenCodeStatusBlock prints the integrity status of nav-pilot-managed opencode files.
func PrintOpenCodeStatusBlock(outputDir string, state *domain.StateFile) {
	ok, modified, missing, _, modifiedPaths := countFileIntegrity(outputDir, state)

	var conflictPaths []string
	for _, f := range state.Files {
		if f.Status == domain.FileStatusConflict {
			conflictPaths = append(conflictPaths, f.Path)
		}
	}

	fmt.Println(domain.Bold("nav-pilot opencode context status"))
	fmt.Println()
	fmt.Printf("  Name:        %s\n", domain.Bold(state.Collection))
	fmt.Printf("  Version:     %s\n", state.Version)
	fmt.Printf("  Scope:       %s\n", state.Scope)
	fmt.Printf("  Source:      %s\n", domain.ShortSHA(state.SourceSHA))
	fmt.Printf("  Location:    %s\n", domain.Dim(outputDir))
	fmt.Printf("  Files:       %d\n", len(state.Files))
	fmt.Println()

	for _, p := range modifiedPaths {
		fmt.Printf("  %s %s (modified locally)\n", domain.Yellow("~"), p)
	}
	for _, p := range conflictPaths {
		fmt.Printf("  %s %s (conflict — nav-pilot will not overwrite)\n", domain.Yellow("⊘"), p)
	}

	statusLine := fmt.Sprintf("\n  %s %d ok, %s %d modified, %s %d missing",
		domain.Green("✓"), ok, domain.Yellow("~"), modified, domain.Red("✗"), missing)
	if len(conflictPaths) > 0 {
		statusLine += fmt.Sprintf(", %s %d conflict(s)", domain.Yellow("⊘"), len(conflictPaths))
	}
	fmt.Println(statusLine)
}

func countFileIntegrity(rootDir string, state *domain.StateFile) (ok, modified, missing, ignored int, modifiedPaths []string) {
	for _, f := range state.Files {
		if f.Status == domain.FileStatusIgnored {
			ignored++
			continue
		}
		path := filepath.Join(rootDir, f.Path)
		var currentHash string
		var hashErr error
		if strings.HasSuffix(f.Path, "/") {
			currentHash, hashErr = source.DirHash(path)
		} else {
			currentHash, hashErr = source.FileHash(path)
		}
		if hashErr != nil {
			missing++
			continue
		}
		if currentHash != f.Hash {
			modified++
			modifiedPaths = append(modifiedPaths, f.Path)
		} else {
			ok++
		}
	}
	return
}
