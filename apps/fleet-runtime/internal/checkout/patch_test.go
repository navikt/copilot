package checkout

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// baseRepo builds a bare repo whose base commit has plain files, a symlink
// docs/link and a gitlink sub, and returns a validator against it.
func baseRepo(t *testing.T) func(diff string) error {
	t.Helper()
	work := t.TempDir()
	run(t, work, "init", "-q", "-b", "main")
	must(t, os.MkdirAll(filepath.Join(work, "src"), 0o755))
	must(t, os.MkdirAll(filepath.Join(work, "docs"), 0o755))
	must(t, os.WriteFile(filepath.Join(work, "src", "main.go"), []byte("package main\n// old\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(work, "docs", "other"), []byte("a\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(work, "x"), []byte("a\n"), 0o644))
	must(t, os.Symlink("../.github", filepath.Join(work, "docs", "link")))
	run(t, work, "add", "-A")
	run(t, work, "update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,sub")
	run(t, work, "commit", "-q", "-m", "base")
	out, err := exec.Command("git", "-C", work, "rev-parse", "HEAD").Output()
	must(t, err)
	commit := strings.TrimSpace(string(out))
	base := BaseTree{"docs/link": "120000", "sub": "160000"}
	gitDir := filepath.Join(work, ".git")
	return func(diff string) error {
		return Patch{Base: commit, Diff: []byte(diff)}.Validate(context.Background(), gitDir, commit, base)
	}
}

const okDiff = `diff --git a/src/main.go b/src/main.go
index 1111111..2222222 100644
--- a/src/main.go
+++ b/src/main.go
@@ -1,2 +1,2 @@
 package main
-// old
+// new
`

func TestPatchValidate(t *testing.T) {
	validate := baseRepo(t)
	if err := validate(okDiff); err != nil {
		t.Fatalf("valid patch rejected: %v", err)
	}
	newFile := "diff --git a/newf b/newf\nnew file mode 100644\nindex 0000000..1111111\n--- /dev/null\n+++ b/newf\n@@ -0,0 +1 @@\n+hi\n"
	if err := validate(newFile); err != nil {
		t.Fatalf("new file rejected: %v", err)
	}
	bad := map[string]string{
		"empty":       "",
		"too large":   okDiff + "+" + strings.Repeat("a", MaxPatchBytes) + "\n",
		"traversal":   strings.ReplaceAll(okDiff, "src/main.go", "../main.go"),
		"absolute":    "diff --git a//etc/x b//etc/x\n",
		"dot git":     strings.ReplaceAll(okDiff, "src/main.go", ".git/config"),
		"github":      strings.ReplaceAll(okDiff, "src/main.go", ".github/workflows/ci.yml"),
		"gitmodules":  strings.ReplaceAll(okDiff, "src/main.go", ".gitmodules"),
		"case git":    strings.ReplaceAll(okDiff, "src/main.go", "a/.GIT/hooks/x"),
		"binary":      "diff --git a/x b/x\nindex 1..2 100644\nGIT binary patch\nliteral 1\n",
		"binary2":     "diff --git a/x b/x\nindex 1..2 100644\nBinary files a/x and b/x differ\n",
		"symlink":     "diff --git a/l b/l\nnew file mode 120000\n--- /dev/null\n+++ b/l\n@@ -0,0 +1 @@\n+/etc/passwd\n",
		"submodule":   "diff --git a/s b/s\nnew file mode 160000\n",
		"rename out":  "diff --git a/x b/y\nsimilarity index 100%\nrename from x\nrename to ../y\n",
		"plusplus":    strings.ReplaceAll(okDiff, "+++ b/src/main.go", "+++ b/../evil"),
		"quoted":      "diff --git \"a/x\\n\" \"b/x\\n\"\n",
		"junk":        "hello\n" + okDiff,
		"nul":         okDiff + "+\x00\n",
		"no header":   "@@ -1 +1 @@\n-a\n+b\n",
		"double b":    "diff --git a/x b/y b/z\n",
		"attributes":  strings.ReplaceAll(okDiff, "src/main.go", ".gitattributes"),
		"gitleaksign": strings.ReplaceAll(okDiff, "src/main.go", ".gitleaksignore"),
		"mismatch":    strings.ReplaceAll(okDiff, "+++ b/src/main.go", "+++ b/other.go"),
		"tab suffix":  strings.ReplaceAll(okDiff, "+++ b/src/main.go", "+++ b/src/main.go\t.txt"),
		"smuggle":     "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n+diff --git a/.github/w b/.github/w\n+c\n",
		"short hunk":  "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n-a\n+b\n",
		"dash first":  "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n",
		"combined":    "diff --cc x\n",
		"long hunk":   "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -0,0 +1,2 @@\n a\n+b\n",
		"hidden hdr":  "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n-a\n+b\ndiff --git a/.github/w b/.github/w\n",
		"index first": "index 1111111..2222222 100644\n" + okDiff,
		"mode junk":   "diff --git a/l b/l\nnew file mode 120000 100644\n--- /dev/null\n+++ b/l\n@@ -0,0 +1 @@\n+x\n",
		"index mode":  "diff --git a/l b/l\nindex 1111111..2222222 120000\n--- a/l\n+++ b/l\n@@ -1 +1 @@\n-a\n+b\n",
		"copy":        "diff --git a/x b/y\nsimilarity index 100%\ncopy from x\ncopy to y\n",
		"rename":      "diff --git a/x b/y\nsimilarity index 100%\nrename from x\nrename to y\n",
		"unclean dot": strings.ReplaceAll(okDiff, "src/main.go", "src/./main.go"),
	}
	for name, d := range bad {
		if err := validate(d); !errors.Is(err, ErrPatch) {
			t.Errorf("%s: err = %v, want ErrPatch", name, err)
		}
	}
}

func TestPatchValidateBaseAndRenames(t *testing.T) {
	validate := baseRepo(t)
	mod := func(p string) string {
		return "diff --git a/" + p + " b/" + p + "\nindex 1111111..2222222 100644\n--- a/" + p + "\n+++ b/" + p + "\n@@ -1 +1 @@\n-a\n+b\n"
	}
	if err := validate(mod("docs/other")); err != nil {
		t.Fatalf("plain file rejected: %v", err)
	}
	bad := map[string]string{
		"retarget symlink": mod("docs/link"),
		"write under link": mod("docs/link/x"),
		"bump submodule":   "diff --git a/sub b/sub\n--- a/sub\n+++ b/sub\n@@ -1 +1 @@\n-Subproject commit 1111111\n+Subproject commit 2222222\n",
		"implicit rename":  "diff --git a/x b/y\n--- a/x\n+++ b/y\n@@ -1 +1 @@\n-a\n+b\n",
		"index junk":       strings.Replace(mod("x"), "index 1111111..2222222 100644", "index foo", 1),
		"index tab mode":   strings.Replace(mod("x"), "index 1111111..2222222 100644", "index 1111111..2222222\t120000", 1),
		"dot path":         mod("."),
		"too deep":         mod(strings.Repeat("d/", 65) + "x"),
		"too long":         mod(strings.Repeat("a", 4097)),
	}
	for name, d := range bad {
		if err := validate(d); !errors.Is(err, ErrPatch) {
			t.Errorf("%s: err = %v, want ErrPatch", name, err)
		}
	}
}

// Payloads a lax line parser lets through but git apply reads as a
// traditional diff. git's own reading must refuse them even when the strict
// parser is skipped, so each goes straight to gitCheck as well.
func TestPatchGitDecides(t *testing.T) {
	work := t.TempDir()
	run(t, work, "init", "-q", "-b", "main")
	must(t, os.MkdirAll(filepath.Join(work, ".github", "workflows"), 0o755))
	must(t, os.WriteFile(filepath.Join(work, ".github", "workflows", "ci.yml"), []byte("name: ci\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0o644))
	must(t, os.Symlink("target", filepath.Join(work, "link")))
	run(t, work, "add", "-A")
	run(t, work, "commit", "-q", "-m", "base")
	out, err := exec.Command("git", "-C", work, "rev-parse", "HEAD").Output()
	must(t, err)
	commit := strings.TrimSpace(string(out))
	p := func(d string) Patch { return Patch{Base: commit, Diff: []byte(d)} }
	base := BaseTree{"link": "120000"}
	gitDir := filepath.Join(work, ".git")
	smuggle := func(hdr, target, minus, plus string) string {
		return "diff --git a/a.txt b/a.txt\n" + hdr + "\n--- a/" + target + "\n+++ b/" + target + "\n@@ -1,1 +1,1 @@\n-" + minus + "\n+" + plus + "\n"
	}
	payloads := map[string]string{
		"double space": smuggle("@@ -1,1  +1,1 @@", ".github/workflows/ci.yml", "name: ci", "name: pwned"),
		"tab":          smuggle("@@ -1,1\t+1,1 @@", ".github/workflows/ci.yml", "name: ci", "name: pwned"),
		"plus sign":    smuggle("@@ -1,+1 +1,1 @@", ".github/workflows/ci.yml", "name: ci", "name: pwned"),
		"symlink":      smuggle("@@ -1,1  +1,1 @@", "link", "target\n\\ No newline at end of file", "/etc/shadow\n\\ No newline at end of file"),
		"traditional":  "--- a/.github/workflows/ci.yml\n+++ b/.github/workflows/ci.yml\n@@ -1 +1 @@\n-name: ci\n+name: pwned\n",
		"missing ---":  "diff --git a/a.txt b/a.txt\n@@ -1 +1 @@\n-a\n+b\n",
	}
	for name, d := range payloads {
		if err := p(d).Validate(context.Background(), gitDir, commit, base); !errors.Is(err, ErrPatch) {
			t.Errorf("%s: Validate err = %v, want ErrPatch", name, err)
		}
		if name == "missing ---" {
			continue // a valid patch to git; only the strict parser's order check refuses it
		}
		if err := p(d).gitCheck(context.Background(), gitDir, commit, base); !errors.Is(err, ErrPatch) {
			t.Errorf("%s: gitCheck err = %v, want ErrPatch", name, err)
		}
	}
	if err := p("diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-a\n+b\n").Validate(context.Background(), gitDir, commit, base); err != nil {
		t.Fatalf("plain patch rejected: %v", err)
	}
}

// Each strict-parser rule on its own, since git's check also refuses most of
// these and would hide a reverted rule.
func TestPatchStrictParse(t *testing.T) {
	bad := map[string]string{
		"double space": "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1  +1 @@\n-a\n+b\n",
		"tab":          "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1\t+1 @@\n-a\n+b\n",
		"plus sign":    "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,+1 +1 @@\n-a\n+b\n",
		"hunk first":   "diff --git a/x b/x\n@@ -1 +1 @@\n-a\n+b\n--- a/x\n+++ b/x\n",
		"index late":   "diff --git a/x b/x\n--- a/x\nindex 1111111..2222222\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n",
	}
	for name, d := range bad {
		if err := (Patch{Diff: []byte(d)}).strictParse(nil); !errors.Is(err, ErrPatch) {
			t.Errorf("%s: err = %v, want ErrPatch", name, err)
		}
	}
}

// Cases only git's reading catches: a stale preimage and a mode change to a
// symlink that the line parser would never see as such.
func TestPatchGitOnly(t *testing.T) {
	validate := baseRepo(t)
	if err := validate(strings.Replace(okDiff, "-// old", "-// stale", 1)); !errors.Is(err, ErrPatch) {
		t.Errorf("stale preimage: err = %v, want ErrPatch", err)
	}
	work := t.TempDir()
	run(t, work, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(work, "x"), []byte("a"), 0o644))
	run(t, work, "add", "-A")
	run(t, work, "commit", "-q", "-m", "base")
	out, err := exec.Command("git", "-C", work, "rev-parse", "HEAD").Output()
	must(t, err)
	c2 := strings.TrimSpace(string(out))
	p := Patch{Base: c2, Diff: []byte("diff --git a/x b/x\nold mode 100644\nnew mode 120000\n")}
	if err := p.gitCheck(context.Background(), filepath.Join(work, ".git"), c2, nil); !errors.Is(err, ErrPatch) {
		t.Errorf("mode change to symlink: err = %v, want ErrPatch", err)
	}
	p.Diff = []byte("diff --git a/l b/l\nnew file mode 120000\n--- /dev/null\n+++ b/l\n@@ -0,0 +1 @@\n+/etc/shadow\n\\ No newline at end of file\n")
	if err := p.gitCheck(context.Background(), filepath.Join(work, ".git"), c2, nil); !errors.Is(err, ErrPatch) {
		t.Errorf("new symlink: err = %v, want ErrPatch", err)
	}
}

// The patch names its own base; only the fetched commit may be used.
func TestPatchBaseMustBeFetchedCommit(t *testing.T) {
	work := t.TempDir()
	run(t, work, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(work, "x"), []byte("a\n"), 0o644))
	run(t, work, "add", "-A")
	run(t, work, "commit", "-q", "-m", "one")
	first, err := exec.Command("git", "-C", work, "rev-parse", "HEAD").Output()
	must(t, err)
	must(t, os.WriteFile(filepath.Join(work, "x"), []byte("b\n"), 0o644))
	run(t, work, "commit", "-qam", "two")
	second, err := exec.Command("git", "-C", work, "rev-parse", "HEAD").Output()
	must(t, err)
	d := []byte("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-b\n+c\n") // applies to the fetched commit
	p := Patch{Base: strings.TrimSpace(string(first)), Diff: d}
	if err := p.Validate(context.Background(), filepath.Join(work, ".git"), strings.TrimSpace(string(second)), nil); !errors.Is(err, ErrPatch) {
		t.Fatalf("err = %v, want ErrPatch for a base other than the fetched commit", err)
	}
}

// "--- /dev/null" without "new file mode" is a rename from dev/null to git
// apply. With dev/null a symlink or gitlink in the base, numstat and summary
// see nothing; the end state after applying must catch it.
func TestPatchDevNullRename(t *testing.T) {
	payload := "diff --git a/innocent.txt b/innocent.txt\n--- /dev/null\n+++ b/innocent.txt\n@@ -1 +1 @@\n-placeholder\n\\ No newline at end of file\n+/etc/passwd\n\\ No newline at end of file\n"
	for _, kind := range []string{"symlink", "gitlink"} {
		work := t.TempDir()
		run(t, work, "init", "-q", "-b", "main")
		must(t, os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0o644))
		if kind == "symlink" {
			must(t, os.MkdirAll(filepath.Join(work, "dev"), 0o755))
			must(t, os.Symlink("placeholder", filepath.Join(work, "dev", "null")))
		}
		run(t, work, "add", "-A")
		if kind == "gitlink" {
			run(t, work, "update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,dev/null")
		}
		run(t, work, "commit", "-q", "-m", "base")
		out, err := exec.Command("git", "-C", work, "rev-parse", "HEAD").Output()
		must(t, err)
		commit, gitDir := strings.TrimSpace(string(out)), filepath.Join(work, ".git")
		diff := payload
		if kind == "gitlink" { // git apply reads a gitlink as "Subproject commit <sha>"
			diff = "diff --git a/innocent.txt b/innocent.txt\n--- /dev/null\n+++ b/innocent.txt\n@@ -1 +1 @@\n" +
				"-Subproject commit 1111111111111111111111111111111111111111\n+Subproject commit 2222222222222222222222222222222222222222\n"
		}
		p := Patch{Base: commit, Diff: []byte(diff)}
		// The base list is left empty on purpose: the end state must catch it alone.
		if err := p.gitCheck(context.Background(), gitDir, commit, nil); !errors.Is(err, ErrPatch) ||
			!strings.Contains(err.Error(), "result has mode") {
			t.Errorf("%s: gitCheck err = %v, want ErrPatch", kind, err)
		}
		if err := p.Validate(context.Background(), gitDir, commit, nil); !errors.Is(err, ErrPatch) {
			t.Errorf("%s: Validate err = %v, want ErrPatch", kind, err)
		}
	}
	if err := (Patch{Diff: []byte(payload)}).strictParse(nil); !errors.Is(err, ErrPatch) {
		t.Errorf("strictParse err = %v, want ErrPatch", err)
	}
}

// checkEndState on its own: earlier layers would hide a reverted rule.
func TestCheckEndState(t *testing.T) {
	rec := func(old, new, status, name string) []byte {
		return []byte(":" + old + " " + new + " 1111111111111111111111111111111111111111 2222222222222222222222222222222222222222 " + status + "\x00" + name + "\x00")
	}
	if err := checkEndState(rec("100644", "100644", "M", "src/a.go"), nil); err != nil {
		t.Fatalf("plain change rejected: %v", err)
	}
	bad := map[string][]byte{
		"github path": rec("100644", "100644", "M", ".github/workflows/ci.yml"),
		"type change": rec("100644", "100644", "T", "x"),
		"to symlink":  rec("100644", "120000", "M", "x"),
		"gitlink":     rec("160000", "000000", "D", "sub"),
		"under link":  rec("000000", "100644", "A", "docs/link/x"),
		"empty":       nil,
	}
	for name, raw := range bad {
		if err := checkEndState(raw, BaseTree{"docs/link": "120000"}); !errors.Is(err, ErrPatch) {
			t.Errorf("%s: err = %v, want ErrPatch", name, err)
		}
	}
}

// Small edits to many copies of one big file make applying write far more
// than the patch size; the temp dir cap must stop it.
func TestPatchApplySizeCapped(t *testing.T) {
	work := t.TempDir()
	run(t, work, "init", "-q", "-b", "main")
	noise := make([]byte, 512<<10)
	_, _ = rand.Read(noise)
	big := "first\n0123456789abcdef\n" + hex.EncodeToString(noise) + "\n" // ~1 MiB, incompressible, one blob
	var diff strings.Builder
	for i := range 6 {
		name := "copy" + string(rune('a'+i))
		must(t, os.WriteFile(filepath.Join(work, name), []byte(big), 0o644))
		diff.WriteString("diff --git a/" + name + " b/" + name + "\n--- a/" + name + "\n+++ b/" + name + "\n@@ -1,2 +1,2 @@\n-first\n+changed " + name + "\n 0123456789abcdef\n") // distinct results
	}
	run(t, work, "add", "-A")
	run(t, work, "commit", "-q", "-m", "base")
	out, err := exec.Command("git", "-C", work, "rev-parse", "HEAD").Output()
	must(t, err)
	commit, gitDir := strings.TrimSpace(string(out)), filepath.Join(work, ".git")
	p := Patch{Base: commit, Diff: []byte(diff.String())}
	if err := p.Validate(context.Background(), gitDir, commit, nil); err != nil {
		t.Fatalf("under the default cap: %v", err)
	}
	old := maxApplyBytes
	maxApplyBytes = 2 << 20
	t.Cleanup(func() { maxApplyBytes = old })
	if err := p.Validate(context.Background(), gitDir, commit, nil); !errors.Is(err, ErrPatch) {
		t.Fatalf("err = %v, want ErrPatch for a result over the cap", err)
	}
}

func TestPatchFileCountCapped(t *testing.T) {
	var d strings.Builder
	for i := range maxPatchFiles + 1 {
		n := "f" + strconv.Itoa(i)
		d.WriteString("diff --git a/" + n + " b/" + n + "\n--- a/" + n + "\n+++ b/" + n + "\n@@ -1 +1 @@\n-a\n+b\n")
	}
	if err := (Patch{Diff: []byte(d.String())}).strictParse(nil); !errors.Is(err, ErrPatch) {
		t.Fatalf("err = %v, want ErrPatch", err)
	}
}
