package checkout

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxPatchBytes caps a patch from the sandbox, maxPatchFiles the files it
// touches. maxApplyBytes caps what applying it may write; a var for tests.
const MaxPatchBytes, maxPatchFiles = 1 << 20, 500

var maxApplyBytes int64 = 64 << 20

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
//
// The decision rests on git's own reading of the patch: git apply reports
// the paths, modes, renames and binary changes, and must apply the patch to
// a temporary index of p.Base in gitDir. The line parser below is an extra
// strict check, so a gap between it and git apply cannot let a patch through.
//
// commit and base come from the trusted Result (Result.Commit, Result.Base),
// never from the patch: p.Base must equal commit, and git reads only commit.
func (p Patch) Validate(ctx context.Context, gitDir, commit string, base BaseTree) error {
	if p.Base != commit || !shaRe.MatchString(commit) {
		return reject("base is not the fetched commit")
	}
	if err := p.strictParse(base); err != nil {
		return err
	}
	return p.gitCheck(ctx, gitDir, commit, base)
}

func (p Patch) strictParse(base BaseTree) error {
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
	stage := 0 // per file: 0 header, 1 after ---, 2 after +++ (hunks allowed)
	// /dev/null only with its file mode line: without it git apply reads
	// "--- /dev/null" as a rename from a repository path named dev/null.
	created, deleted := false, false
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
			if files++; files > maxPatchFiles {
				return reject("more than %d files", maxPatchFiles)
			}
			stage, created, deleted = 0, false, false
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
		case strings.HasPrefix(line, "--- "):
			if stage != 0 || line != "--- a/"+a && (line != "--- /dev/null" || !created) {
				return reject("--- out of order or does not match header")
			}
			stage = 1
		case strings.HasPrefix(line, "+++ "):
			if stage != 1 || line != "+++ b/"+b && (line != "+++ /dev/null" || !deleted) {
				return reject("+++ out of order or does not match header")
			}
			stage = 2
		case stage != 0 && !strings.HasPrefix(line, "@@ "):
			return reject("header line after ---/+++")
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
			created = created || f[0] == "new" && f[1] == "file"
			deleted = deleted || f[0] == "deleted"
		case strings.HasPrefix(line, "index "):
			f := strings.Split(line, " ")
			if !indexRe.MatchString(line) || len(f) == 3 && !okMode(f[2]) {
				return reject("index line")
			}
		case strings.HasPrefix(line, "@@ "):
			o, n, ok := parseHunk(line)
			if stage != 2 || !ok || o+n == 0 {
				return reject("bad or misplaced hunk header")
			}
			oldLeft, newLeft = o, n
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

// hunkRe is git apply's own header format: single spaces, unsigned digits.
var hunkRe = regexp.MustCompile(`^@@ -[0-9]+(?:,([0-9]+))? \+[0-9]+(?:,([0-9]+))? @@(?: .*)?$`)

// parseHunk returns the old and new line counts; a missing count is 1.
func parseHunk(line string) (int, int, bool) {
	m := hunkRe.FindStringSubmatch(line)
	if m == nil {
		return 0, 0, false
	}
	count := func(s string) int {
		if s == "" {
			return 1
		}
		n, err := strconv.Atoi(s)
		if err != nil || n > MaxPatchBytes {
			return -1
		}
		return n
	}
	o, n := count(m[1]), count(m[2])
	return o, n, o >= 0 && n >= 0
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// gitCheck asks git what the patch does and checks that answer.
func (p Patch) gitCheck(ctx context.Context, gitDir, commit string, base BaseTree) error {
	tmp, err := os.MkdirTemp("", "patch-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	// Own index and object dir: applying writes blobs, never into gitDir.
	objects := filepath.Join(tmp, "objects")
	if err := os.Mkdir(objects, 0o700); err != nil {
		return err
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + tmp, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_INDEX_FILE=" + filepath.Join(tmp, "index"),
		"GIT_OBJECT_DIRECTORY=" + objects, "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + filepath.Join(gitDir, "objects"),
		"TMPDIR=" + tmp, "GIT_NO_REPLACE_OBJECTS=1", "GIT_CONFIG_COUNT=5",
		"GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=" + os.DevNull,
		"GIT_CONFIG_KEY_1=core.fsmonitor", "GIT_CONFIG_VALUE_1=false",
		"GIT_CONFIG_KEY_2=core.attributesFile", "GIT_CONFIG_VALUE_2=" + os.DevNull,
		"GIT_CONFIG_KEY_3=diff.external", "GIT_CONFIG_VALUE_3=",
		"GIT_CONFIG_KEY_4=gc.auto", "GIT_CONFIG_VALUE_4=0"}
	git := func(stdin []byte, args ...string) ([]byte, error) {
		c := command(ctx, "git", append([]string{"--git-dir=" + gitDir}, args...)...)
		c.Env, c.Dir = env, tmp
		if stdin != nil {
			c.Stdin = bytes.NewReader(stdin)
		}
		return c.Output()
	}
	if _, err := git(nil, "read-tree", commit); err != nil {
		return reject("base tree not readable")
	}
	numstat, err := git(p.Diff, "apply", "--numstat", "-z", "-")
	if err != nil {
		return reject("git apply cannot parse it")
	}
	files := 0
	for rec := range strings.SplitSeq(strings.TrimSuffix(string(numstat), "\x00"), "\x00") {
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 || f[2] == "" { // empty path: git's rename form
			return reject("git sees a rename or copy")
		}
		if f[0] == "-" || f[1] == "-" {
			return reject("git sees a binary change")
		}
		if err := checkPath(f[2]); err != nil {
			return err
		}
		if err := base.check(f[2]); err != nil {
			return err
		}
		files++
	}
	if files == 0 {
		return reject("git sees no files")
	}
	summary, err := git(p.Diff, "apply", "--summary", "-")
	if err != nil {
		return reject("git apply cannot parse it")
	}
	for line := range strings.Lines(string(summary)) {
		f := strings.Fields(line)
		switch {
		case len(f) >= 4 && (f[0] == "create" || f[0] == "delete") && f[1] == "mode":
			if !okMode(f[2]) {
				return reject("git sees mode %s", f[2])
			}
		case len(f) >= 5 && f[0] == "mode" && f[1] == "change":
			if !okMode(f[2]) || !okMode(f[4]) {
				return reject("git sees a mode change to a special type")
			}
		default: // rename, copy, rewrite or anything unknown
			return reject("git summary line not allowed")
		}
	}
	// The end state decides: apply to the index, then check every changed
	// entry git reports against the base commit.
	// Applying writes whole result blobs: small edits to many copies of one
	// big file can be far larger than the patch, so the temp dir is capped.
	switch err := runCapped(ctx, env, tmp, maxApplyBytes, bytes.NewReader(p.Diff), nil, "git", "--git-dir="+gitDir, "apply", "--cached", "-"); {
	case errors.Is(err, ErrTooLarge):
		return reject("result larger than %d bytes", maxApplyBytes)
	case err != nil:
		return reject("does not apply to the base tree")
	}
	raw, err := git(nil, "diff-index", "--cached", "--raw", "-z", "--no-renames", commit)
	if err != nil {
		return reject("cannot read the result")
	}
	return checkEndState(raw, base)
}

// checkEndState reads diff-index -z records (":old new oldsha newsha S\0path\0").
func checkEndState(raw []byte, base BaseTree) error {
	f := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	if len(f) < 2 || len(f)%2 != 0 {
		return reject("git sees no change")
	}
	for i := 0; i < len(f); i += 2 {
		meta := strings.Fields(strings.TrimPrefix(f[i], ":"))
		if len(meta) != 5 {
			return reject("unreadable result")
		}
		oldMode, newMode, status, name := meta[0], meta[1], meta[4], f[i+1]
		if status != "M" && status != "A" && status != "D" {
			return reject("result has change type %s", status)
		}
		if oldMode != "000000" && !okMode(oldMode) || newMode != "000000" && !okMode(newMode) {
			return reject("result has mode %s -> %s", oldMode, newMode)
		}
		if err := checkPath(name); err != nil {
			return err
		}
		if err := base.check(name); err != nil {
			return err
		}
	}
	return nil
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
