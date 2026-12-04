package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
)

// Å slette hook-skriptet uten å fjerne aktiveringsoppføringa lot Copilot CLI
// kjøre en fil som ikke finnes, ved hvert verktøykall som traff matcheren.
func TestRemovingAHookScriptAlsoDeactivatesIt(t *testing.T) {
	root := t.TempDir()
	scope := ScopeRepo(root)
	hooksDir := scope.DstPath(KindHook.Dir)
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := source.MergeRepoHooks(hooksDir, []source.HookEntry{
		{Name: "vakt", Matcher: "Bash", Command: "python3 vakt.py"},
		{Name: "annen", Matcher: "Bash", Command: "python3 annen.py"},
	}); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(hooksDir, "vakt"+KindHook.Suffix)
	if err := os.WriteFile(script, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	os.Remove(script)
	afterArtifactRemoved(scope, script, false)

	names := source.HookNamesIn(filepath.Join(hooksDir, source.RepoHooksConfig))
	if len(names) != 1 || names[0] != "annen" {
		t.Errorf("oppføringer igjen = %v, ventet bare [annen]", names)
	}
}

// Kontroll: bare den navngitte hooken skal ut. Fjernet vi alle, ville en
// pensjonering av én hook slått av hele teamets øvrige hooks.
func TestRemovingOneHookLeavesTheOthers(t *testing.T) {
	root := t.TempDir()
	scope := ScopeRepo(root)
	hooksDir := scope.DstPath(KindHook.Dir)
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := source.MergeRepoHooks(hooksDir, []source.HookEntry{
		{Name: "en", Matcher: "Bash", Command: "x"},
		{Name: "to", Matcher: "Bash", Command: "x"},
		{Name: "tre", Matcher: "Bash", Command: "x"},
	}); err != nil {
		t.Fatal(err)
	}
	afterArtifactRemoved(scope, filepath.Join(hooksDir, "to"+KindHook.Suffix), false)

	names := source.HookNamesIn(filepath.Join(hooksDir, source.RepoHooksConfig))
	if strings.Join(names, ",") != "en,tre" {
		t.Errorf("oppføringer igjen = %v, ventet [en tre]", names)
	}
}

// SKILL.md er det som gjør katalogen til en skill. Fjernet vi bare markøren,
// ble en katalog liggende som ikke lenger er en skill og som ingenting rydder.
func TestRemovingASkillMarkerTakesTheDirectory(t *testing.T) {
	root := t.TempDir()
	scope := ScopeRepo(root)
	skillDir := filepath.Join(scope.DstPath(KindSkill.Dir), "gammel")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(skillDir, KindSkill.Marker)
	if err := os.WriteFile(marker, []byte("# skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "helper.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	os.Remove(marker)
	afterArtifactRemoved(scope, marker, false)

	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		rest, _ := os.ReadDir(skillDir)
		names := make([]string, 0, len(rest))
		for _, e := range rest {
			names = append(names, e.Name())
		}
		t.Errorf("skill-katalogen ble liggende igjen med %v", names)
	}
}

// Kontroll: en vanlig fil skal ikke dra med seg katalogen sin.
func TestRemovingAnAgentLeavesItsDirectory(t *testing.T) {
	root := t.TempDir()
	scope := ScopeRepo(root)
	agentsDir := scope.DstPath(KindAgent.Dir)
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(agentsDir, "annen.agent.md")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	afterArtifactRemoved(scope, filepath.Join(agentsDir, "borte.agent.md"), false)

	if _, err := os.Stat(other); err != nil {
		t.Errorf("naboartefaktet forsvant: %v", err)
	}
}

// Et artefakt som både er sporet og pensjonert ble talt to ganger: sletteløkka
// tok fila, og pensjoneringssveipet talte den som fjernet igjen fordi
// IsNotExist ikke var en grunn til å la være.
func TestRetiredSweepDoesNotCountAlreadyDeletedFiles(t *testing.T) {
	root := t.TempDir()
	scope := ScopeRepo(root)
	agentsDir := scope.DstPath(KindAgent.Dir)
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	finnes := filepath.Join(agentsDir, "finnes.agent.md")
	if err := os.WriteFile(finnes, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	orphans := []retiredOrphan{
		{Path: "agents/finnes.agent.md", Local: finnes, Blob: blobHash([]byte("x"))},
		{Path: "agents/alt-slettet.agent.md", Local: filepath.Join(agentsDir, "alt-slettet.agent.md")},
	}
	if got, _ := removeRetiredOrphans(scope, orphans, true); got != 1 {
		t.Errorf("telte %d fjernede, ventet 1: den andre var borte fra før", got)
	}
}

// En fil som endres mellom skanning og sletting er brukerens og skal stå (#3331).
func TestRetiredSweepKeepsFileChangedAfterScan(t *testing.T) {
	scope, agentDir := userScopeWithAgents(t)
	published := []byte("published body\n")
	local := filepath.Join(agentDir, "auth.agent.md")
	if err := os.WriteFile(local, published, 0o644); err != nil {
		t.Fatal(err)
	}
	sourceDir := t.TempDir()
	writeRetired(t, sourceDir, `{"paths":{"agents/auth.agent.md":["`+blobHash(published)+`"]}}`)
	orphans := findRetiredOrphans(scope, sourceDir, nil)
	if len(orphans) != 1 {
		t.Fatalf("orphans = %+v, want one", orphans)
	}
	if err := os.WriteFile(local, []byte("my edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, kept := removeRetiredOrphans(scope, orphans, true)
	if got != 0 || !slices.Equal(kept, []string{"agents/auth.agent.md"}) {
		t.Errorf("removed %d, kept %v; want 0 removed and the file kept", got, kept)
	}
	if _, err := os.Stat(local); err != nil {
		t.Errorf("edited file was deleted: %v", err)
	}
}

// Med --json skal stdout bare inneholde JSON-dokumentet; framdriften går til
// stderr (#3363).
func TestSyncApplyJSONSendsProgressToStderr(t *testing.T) {
	dir, _, _ := deletionScope(t)
	t.Chdir(dir)
	var err error
	out, progress := captureRun(t, func() {
		err = run([]string{"sync", "--repo", "--apply", "--json"})
	})
	if err != nil {
		t.Fatalf("sync --apply --json: %v", err)
	}
	if !json.Valid([]byte(out)) {
		t.Errorf("stdout = %q, want one JSON document", out)
	}
	if !strings.Contains(progress, "Removed 2 file(s).") {
		t.Errorf("stderr = %q, want removal progress", progress)
	}
}

// Samme for den sporede slettestien, gjennom hele sync --apply --json: fila
// endres etter skanningen, blir stående, står under kept, og neste sync
// lagrer kopien som .orig før den fjerner fila.
func TestSyncKeepsTrackedFileChangedAfterScan(t *testing.T) {
	dir, scope, _ := deletionScope(t)
	t.Chdir(dir)
	gone := filepath.Join(dir, ".github", "agents", "gone.agent.md")
	afterSyncScan = func() { mustWrite(t, gone, "# edited mid-sync\n") }
	t.Cleanup(func() { afterSyncScan = nil })

	var err error
	out, _ := captureRun(t, func() { err = run([]string{"sync", "--repo", "--apply", "--json"}) })
	if err != nil {
		t.Fatalf("sync --apply --json: %v\n%s", err, out)
	}
	if got, readErr := os.ReadFile(gone); readErr != nil || string(got) != "# edited mid-sync\n" {
		t.Fatalf("the file edited mid-sync was lost: %q, %v", got, readErr)
	}
	var doc struct {
		Deletions []string `json:"deletions"`
		Kept      []string `json:"kept"`
	}
	if jsonErr := json.Unmarshal([]byte(out), &doc); jsonErr != nil {
		t.Fatalf("sync --json: %v\n%s", jsonErr, out)
	}
	if !slices.Contains(doc.Kept, ".github/agents/gone.agent.md") || slices.Contains(doc.Deletions, ".github/agents/gone.agent.md") {
		t.Errorf("kept = %v, deletions = %v; want the file under kept only", doc.Kept, doc.Deletions)
	}

	afterSyncScan = nil
	out = captureStdoutFor(t, func() { err = cmdSync(scope, "", "", true, false) })
	if err != nil {
		t.Fatalf("second sync --apply: %v\n%s", err, out)
	}
	if got, readErr := os.ReadFile(gone + ".orig"); readErr != nil || string(got) != "# edited mid-sync\n" {
		t.Errorf("next sync did not save the edit as .orig: %q, %v", got, readErr)
	}
	if _, statErr := os.Stat(gone); !os.IsNotExist(statErr) {
		t.Errorf("next sync left the file in place: %v", statErr)
	}
}

// Gjenkontrollen åpner aldri en symlenke eller FIFO, og sletter dem ikke (#3331).
func TestRetiredSweepSkipsSymlinkAndFIFO(t *testing.T) {
	scope, agentDir := userScopeWithAgents(t)
	target := filepath.Join(t.TempDir(), "target")
	mustWrite(t, target, "x")
	link := filepath.Join(agentDir, "link.agent.md")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	orphans := []retiredOrphan{{Path: "agents/link.agent.md", Local: link, Blob: blobHash([]byte("x"))}}
	fifo := filepath.Join(agentDir, "fifo.agent.md")
	if mkfifo(fifo) == nil {
		// Reading a FIFO with no writer blocks: a hang here is the failure.
		orphans = append(orphans, retiredOrphan{Path: "agents/fifo.agent.md", Local: fifo, Blob: blobHash(nil)})
	}
	got, kept := removeRetiredOrphans(scope, orphans, true)
	if got != 0 || len(kept) != len(orphans) {
		t.Errorf("removed %d, kept %v; want none removed", got, kept)
	}
	for _, o := range orphans {
		if _, err := os.Lstat(o.Local); err != nil {
			t.Errorf("%s was deleted: %v", o.Path, err)
		}
	}
}
