package checkout

import (
	"errors"
	"strings"
	"testing"
)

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
	if err := (Patch{Diff: []byte(okDiff)}).Validate(nil); err != nil {
		t.Fatalf("valid patch rejected: %v", err)
	}
	newFile := "diff --git a/x b/x\nnew file mode 100644\nindex 0000000..1111111\n--- /dev/null\n+++ b/x\n@@ -0,0 +1 @@\n+hi\n"
	if err := (Patch{Diff: []byte(newFile)}).Validate(nil); err != nil {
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
		if err := (Patch{Diff: []byte(d)}).Validate(nil); !errors.Is(err, ErrPatch) {
			t.Errorf("%s: err = %v, want ErrPatch", name, err)
		}
	}
}

func TestPatchValidateBaseAndRenames(t *testing.T) {
	base := BaseTree{"docs/link": "120000", "sub": "160000"}
	mod := func(p string) string {
		return "diff --git a/" + p + " b/" + p + "\nindex 1111111..2222222 100644\n--- a/" + p + "\n+++ b/" + p + "\n@@ -1 +1 @@\n-a\n+b\n"
	}
	if err := (Patch{Diff: []byte(mod("docs/other"))}).Validate(base); err != nil {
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
		if err := (Patch{Diff: []byte(d)}).Validate(base); !errors.Is(err, ErrPatch) {
			t.Errorf("%s: err = %v, want ErrPatch", name, err)
		}
	}
}
