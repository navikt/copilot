package checkout

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxPatchBytes caps a patch from the sandbox.
const MaxPatchBytes = 1 << 20

// Patch is what the sandbox hands back: a unified git diff against Base.
// It is untrusted until Validate passes.
type Patch struct {
	Base string // commit the diff applies to
	Diff []byte
}

var ErrPatch = errors.New("patch rejected")

func reject(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrPatch, fmt.Sprintf(format, a...))
}

// Validate accepts only strict git-format text diffs: no binary changes,
// symlinks or submodules, no oversized diff, and no path that is absolute,
// quoted, unclean, renamed or copied, climbs out of the repository or touches .git, .github,
// .gitmodules, .gitattributes or .gitleaks*. Writes through a symlink already
// in the base tree are the applier's job (R6b).
//
// base lists the symlinks and gitlinks of the base tree (Result.Base). A
// patch that touches one, or a path under one, is refused whatever modes it
// claims: git apply keeps an existing entry's mode when the diff omits it.
func (p Patch) Validate(base BaseTree) error {
	if len(p.Diff) == 0 {
		return reject("empty")
	}
	if len(p.Diff) > MaxPatchBytes {
		return reject("larger than %d bytes", MaxPatchBytes)
	}
	if !utf8.Valid(p.Diff) {
		return reject("not UTF-8")
	}
	if bytes.IndexByte(p.Diff, 0) >= 0 {
		return reject("NUL byte")
	}
	files, oldLeft, newLeft := 0, 0, 0
	var a, b string
	sc := bufio.NewScanner(bytes.NewReader(p.Diff))
	sc.Buffer(make([]byte, 64<<10), MaxPatchBytes)
	for sc.Scan() {
		line := sc.Text()
		// Inside a hunk, count lines exactly as git apply does, so a short
		// hunk cannot hide a second header from this parser.
		if oldLeft > 0 || newLeft > 0 {
			switch {
			case strings.HasPrefix(line, " ") || line == "":
				oldLeft--
				newLeft--
			case strings.HasPrefix(line, "-"):
				oldLeft--
			case strings.HasPrefix(line, "+"):
				newLeft--
			case strings.HasPrefix(line, "\\"):
				continue
			default:
				return reject("hunk too short")
			}
			if oldLeft < 0 || newLeft < 0 {
				return reject("hunk too long")
			}
			continue
		}
		if strings.HasPrefix(line, "\\ No newline") {
			continue
		}
		var ok bool
		switch {
		case strings.HasPrefix(line, "diff --git "):
			files++
			if a, b, ok = splitGitHeader(strings.TrimPrefix(line, "diff --git ")); !ok {
				return reject("unparsable header")
			}
			if err := checkPath(a); err != nil {
				return err
			}
			if err := base.check(a); err != nil {
				return err
			}
			if err := checkPath(b); err != nil {
				return err
			}
		case files == 0:
			return reject("line before first header")
		case line == "--- /dev/null", line == "+++ /dev/null":
		case strings.HasPrefix(line, "--- "):
			if line != "--- a/"+a {
				return reject("--- does not match header")
			}
		case strings.HasPrefix(line, "+++ "):
			if line != "+++ b/"+b {
				return reject("+++ does not match header")
			}
		case strings.HasPrefix(line, "old mode "), strings.HasPrefix(line, "new mode "),
			strings.HasPrefix(line, "new file mode "), strings.HasPrefix(line, "deleted file mode "):
			// Exactly one mode field: git apply reads the first, so trailing junk is refused.
			f, want := strings.Split(line, " "), 3 // "old mode X", "new mode X"
			if strings.Contains(line, " file mode ") {
				want = 4
			}
			if len(f) != want || !okMode(f[want-1]) {
				return reject("mode line")
			}
		case strings.HasPrefix(line, "index "):
			f := strings.Split(line, " ")
			if !indexRe.MatchString(line) || len(f) == 3 && !okMode(f[2]) {
				return reject("index line")
			}
		case strings.HasPrefix(line, "@@ -"):
			var o1, o2, n1, n2 int
			if !parseHunk(line, &o1, &o2, &n1, &n2) || o2+n2 == 0 {
				return reject("bad hunk header")
			}
			oldLeft, newLeft = o2, n2
		default:
			// Includes "GIT binary patch" and "Binary files ... differ".
			return reject("unexpected line")
		}
	}
	if err := sc.Err(); err != nil {
		return reject("%v", err)
	}
	if files == 0 || oldLeft > 0 || newLeft > 0 {
		return reject("no files or truncated hunk")
	}
	return nil
}

// parseHunk reads "@@ -o1[,o2] +n1[,n2] @@..."; a missing count is 1.
func parseHunk(line string, o1, o2, n1, n2 *int) bool {
	f := strings.Fields(line)
	if len(f) < 4 || f[0] != "@@" || f[3] != "@@" || f[1][0] != '-' || f[2][0] != '+' {
		return false
	}
	return rng(f[1][1:], o1, o2) && rng(f[2][1:], n1, n2)
}

func rng(s string, start, count *int) bool {
	a, c, has := strings.Cut(s, ",")
	var err error
	if *start, err = strconv.Atoi(a); err != nil || *start < 0 {
		return false
	}
	*count = 1
	if has {
		if *count, err = strconv.Atoi(c); err != nil || *count < 0 {
			return false
		}
	}
	return true
}

// A rename or copy inherits the source's type, which may be a symlink in the
// base tree, so both are refused: the sandbox sends delete plus add instead.
func okMode(m string) bool { return m == "100644" || m == "100755" }

// maxPath is git's PATH_MAX; longer paths cannot be applied anyway.
const maxPath, maxDepth = 4096, 64

var indexRe = regexp.MustCompile(`^index [0-9a-f]{7,64}\.\.[0-9a-f]{7,64}( [0-7]{6})?$`)

// BaseTree maps the symlinks and gitlinks of the base commit to their mode.
type BaseTree map[string]string

// check refuses f if it, or any directory above it, is a symlink or gitlink.
func (t BaseTree) check(f string) error {
	if _, ok := t[f]; ok {
		return reject("touches a symlink or submodule in the base tree")
	}
	for i := range len(f) { // checkPath caps length and depth, so at most maxDepth lookups
		if f[i] != '/' {
			continue
		}
		if _, ok := t[f[:i]]; ok {
			return reject("touches a symlink or submodule in the base tree")
		}
	}
	return nil
}

// splitGitHeader splits "a/X b/Y". Quoted (escaped) names are refused.
func splitGitHeader(s string) (string, string, bool) {
	if strings.ContainsRune(s, '"') || !strings.HasPrefix(s, "a/") {
		return "", "", false
	}
	i := strings.Index(s, " b/")
	if i < 0 || strings.Count(s, " b/") != 1 || s[2:i] != s[i+3:] {
		return "", "", false // a != b is a rename, and renames are refused
	}
	return s[2:i], s[i+3:], true
}

func checkPath(f string) error {
	if f == "" || f == "." || len(f) > maxPath || strings.Count(f, "/") > maxDepth || strings.ContainsAny(f, "\\\"\t\r") || strings.HasPrefix(f, "/") ||
		path.Clean(f) != f {
		return reject("path not clean")
	}
	for _, part := range strings.Split(f, "/") {
		low := strings.ToLower(part)
		if part == ".." || low == ".git" || low == ".github" || low == ".gitmodules" ||
			low == ".gitattributes" || strings.HasPrefix(low, ".gitleaks") {
			return reject("forbidden path")
		}
	}
	return nil
}
