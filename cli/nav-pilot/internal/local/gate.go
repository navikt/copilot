package local

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// The dispatch gate: what makes local_dispatch = balanced and aggressive
// more than a sentence in a prompt. docs/local-dispatch.md has the design and the review
// that shaped it.
//
// A plugin nav-pilot writes into opencode's plugin directory asks this route
// before each tool call of the cloud orchestrator, and throws the deny text it
// gets back, which opencode hands to the model as the tool's result. It lives
// on the loop guard because the guard is the nav-pilot process that started
// the session: it lives exactly as long as the session, listens on a port cplt
// already lets opencode reach, and keeps the state in memory.
//
// Everything unexpected answers "allow". The gate exists to move work to the
// worker, and a gate that breaks a session to do it is worse than none.

// Dispatch levels, the values of the local_dispatch config key.
const (
	DispatchOff          = "off"
	DispatchConservative = "conservative"
	DispatchBalanced     = "balanced"
	DispatchAggressive   = "aggressive"
)

var dispatchLevel = DispatchAggressive

// SetDispatchLevel records the local_dispatch level for this process. An
// unknown value leaves aggressive: config validation has already said so.
func SetDispatchLevel(level string) {
	switch level {
	case DispatchOff, DispatchConservative, DispatchBalanced, DispatchAggressive:
		dispatchLevel = level
	default:
		dispatchLevel = DispatchAggressive
	}
}

// DispatchLevel is the local_dispatch level for this process.
func DispatchLevel() string { return dispatchLevel }

// WorkerOffered reports whether a cloud orchestrator is offered the local
// worker at all: local inference on, and local_dispatch not off.
func WorkerOffered() bool { return enabled && dispatchLevel != DispatchOff }

// GatePath is the route the plugin asks. Not under /v1, so the guard's
// request counter, which separates a declining orchestrator from broken
// wiring, never counts it.
const GatePath = "/nav-pilot/dispatch-gate"

// Gate thresholds. The sizes are the policy's own (splitMulti): 5 files or 10
// call sites. The budget bounds what a misfire costs.
const (
	gateFiles = 5
	gateCalls = 10
)

// GateDenyText is what the orchestrator reads when the gate stops an edit.
const GateDenyText = "nav-pilot (local_dispatch): this is a mechanical change across several files. " +
	"Send it to `local-worker` first: one task per file, naming each place that changes and exactly what it becomes, " +
	"with a check such as a grep. Once a file has been sent to `local-worker`, your own edits to it pass, " +
	"so you can fix or finish what it returns."

// GateCheckpointText replaces GateDenyText at a checkpoint (balanced).
const GateCheckpointText = "nav-pilot (local_dispatch): this looks like a mechanical change across several files. " +
	"Send the rest to `local-worker`: one task per file, naming each place that changes and exactly what it becomes, " +
	"with a check such as a grep. If this change needs a judgement per file, make the same edit again and it goes through."

func (g *dispatchGate) denyText() string {
	if g.rules.Checkpoint {
		return GateCheckpointText
	}
	return GateDenyText
}

// GateCreateText is what the orchestrator reads when it would write a new
// file itself.
const GateCreateText = "nav-pilot (local_dispatch = aggressive): new files go to `local-worker` first. " +
	"Send it a task naming the file, what it must contain and how to check it, such as the test command. " +
	"Once a file has been sent to `local-worker`, your own edits to it pass, so you can fix or finish what it returns. " +
	"Keep any draft inside the project, not in /tmp."

// GateHighRiskText is what the orchestrator reads when it would send
// high-risk work to `local-worker`. Once a session has touched high-risk work,
// the gate never pushes any of it to the worker (zone rules, deliberate-ai-use).
const GateHighRiskText = "nav-pilot (local_dispatch): this task contains high-risk work (auth, access, secrets, crypto, migrations, CI or deploy config). " +
	"High-risk work never goes to `local-worker`, not even its low-risk parts. Write it yourself and end with «Krever menneskelig review før merge»."

// reHighRisk matches paths, briefs and commands that touch high-risk work,
// after highRiskWords has split identifiers into words. It errs toward high
// risk: a false match keeps work with the orchestrator.
var reHighRisk = regexp.MustCompile(`(?i)crypt|krypt|\b(auth|oauth|jwt|oidc|secur|sikkerhet|token|tilgang|access|sign|secret|hemmelig|passord|password|keys?\b|cert|rbac|migrat|migrer|sql\b|nais|github|deploy|dockerfile|høy risiko|high risk|personopplysning|fnr\b|fødselsnummer)`)

var (
	reCamel     = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	reAcronym   = regexp.MustCompile(`([A-Z])([A-Z][a-z])`)
	reSeparator = regexp.MustCompile(`[_\-./\\]+`)
)

// highRiskWords splits camelCase, snake_case and paths into words, so
// RequireAuth, user_auth.go and api_key all match on a word boundary.
func highRiskWords(s string) string {
	s = reAcronym.ReplaceAllString(reCamel.ReplaceAllString(s, "$1 $2"), "$1 $2")
	return reSeparator.ReplaceAllString(s, " ")
}

// HighRisk reports whether s names high-risk work.
func HighRisk(s string) bool { return reHighRisk.MatchString(highRiskWords(s)) }

// GateVerifyText is appended to what `local-worker` returns, so the
// orchestrator reads it at the moment it decides whether to accept the work.
// Probe 6 (mlx-workspace §8.8): a grep passed a broken definition, and a new
// test file that was green but caught nothing was accepted.
// GatePinnedText is the worker's refusal for a pinned file. The task fails
// with it, and the orchestrator reads it as the task's result.
const GatePinnedText = "nav-pilot (local_dep_upgrade): local-worker may not change tool pins, container images, CI workflows or nais manifests. " +
	"Nothing in the repo checks a version there. Stop and report which file needed the change; the orchestrator handles it."

const GateVerifyText = "nav-pilot (local_dispatch): before you accept this, build the project and run the tests that cover the change, once every file you sent is done. " +
	"A grep is not a check. If `local-worker` wrote a test, show that it can fail: break the code it tests on purpose, " +
	"for example make the function return a constant, run the test, see it fail, and undo the break. " +
	"Undo it by reversing your own edit. Do not copy files to /tmp or anywhere else outside the project."

// GateTmpText is what the orchestrator reads when a tool call would touch a
// temp directory outside the project. opencode asks for external_directory
// there, and `opencode run` rejects the request and ends the session, which
// in re-probe 7 left a deliberate break in production code (#1237). A refusal
// from the gate is a tool result instead: the session goes on.
const GateTmpText = "nav-pilot (local_dispatch): this path is outside the project, and opencode would end a headless session here. " +
	"Keep backups and drafts inside the project. To undo a change, reverse your own edit."

// GateNudgeText is added once per turn as a message when the orchestrator
// writes text after `local-worker` returned and no build or test command has
// run since. Worded for the case where it is about to run one.
const GateNudgeText = "nav-pilot (local_dispatch): no build or test command has run since `local-worker` returned. " +
	"Unless you are about to run one, build the project and run the tests that cover the change before you answer, " +
	"and fix or redo what fails."

// GateInterpreterText is what the orchestrator reads when it would write a
// file with an inline python, node, ruby or perl script (#1915).
const GateInterpreterText = "nav-pilot (local_dispatch): this script writes files from the shell, around the edit tools and the dispatch rule. " +
	"Send the change to `local-worker` instead: one task per file, naming each place that changes and exactly what it becomes, " +
	"with a check such as a grep. For a small change, use the edit tool."

// GateRetryText is appended to a build or test that failed after
// `local-worker` created or edited a file this turn. One retry with the check's output
// is the lever bench-frontier measures as retry2: on create-file it took
// verified results from 5/20 to 15/20, at 322 s against 618 s per verified
// result (mlx-workspace #126).
const GateRetryText = "nav-pilot (local_dispatch): this check failed after `local-worker` created or edited a file. Send it back to `local-worker` once, in the same task (pass its task_id), with the failing output above and the words: The change is not done yet. Fix it. Change nothing else. If the check fails again, fix it yourself."

// GateRetryDoneText is appended when the check fails again after that one
// retry: two attempts is the bound.
const GateRetryDoneText = "nav-pilot (local_dispatch): the check failed again after the retry. Fix it yourself, and do not send it to `local-worker` again."

// GateRequest is what the plugin sends for one tool call. No file contents:
// the path, the shell command, and a task's prompt when it goes to the worker.
// The one exception is an edit's oldString when it replaces every match,
// which the gate counts in the file.
type GateRequest struct {
	Session  string `json:"session"`
	Turn     int    `json:"turn"`
	Agent    string `json:"agent"`
	Tool     string `json:"tool"`
	Path     string `json:"path"`
	Command  string `json:"command"`
	Subagent string `json:"subagent"`
	Prompt   string `json:"prompt"`
	// Create: the call would create a file (a write, or an edit with an
	// empty oldString). An edit of a path that is not there is a mistake
	// opencode reports itself.
	Create bool `json:"create"`
	// ReplaceAll and Old: an edit that replaces every match of Old.
	ReplaceAll bool   `json:"replaceAll"`
	Old        string `json:"old"`
	// Patch: the patchText of a patch call. Its files count like edits and
	// writes, including for models without those tools (#1008).
	Patch string `json:"patch"`
	// Phase is "" before a tool call, "after" once a task to the worker or a
	// bash command has returned, "text" when the orchestrator has written
	// text, and "worker" when the worker is about to create or edit a file.
	Phase string `json:"phase"`
	// Worker is the worker's session, on a task's "after".
	Worker string `json:"worker"`
	// Exit is a bash command's exit code, on its "after"; nil when unknown.
	Exit *int `json:"exit"`
}

type gateTurn struct {
	turn       int
	files      map[string]bool
	sites      int // call sites edited: 1 per edit, the matches of a replacement
	denies     int
	refused    map[string]bool // files refused this turn, for a checkpoint retry
	dispatched bool
	sent       []string // prompts sent to the worker this turn
	unverified bool     // the worker returned, and no build or test has run since
	nudged     bool
	wrote      bool   // the worker created or edited a file this turn
	checking   string // the build or test that runs since the worker returned
	retried    bool   // the worker has had its one retry this turn
	settled    bool   // the retry's check has run and been counted
}

// GateRules says which rules a session's gate runs. Each needs its class
// trusted in delegate mode: the gate never denies on an untrusted class's
// account.
type GateRules struct {
	// Multi: the edit that reaches a 5th file or a 10th call site in a turn,
	// and scripted per-file shell edits (edit-multi-mechanical).
	Multi bool
	// Create: a file the orchestrator would create itself (create-file).
	Create bool
	// Verify: the verify reminder and the one retry after the worker's edit or
	// new file (retry2). Not a refusal rule: on whenever any class is trusted
	// in delegate mode, since every trusted verdict was measured with the retry.
	Verify bool
	// Root is the session's project directory. The gate stats only paths
	// under it: the route listens on localhost, and must not answer "is this
	// file there" about the rest of the disk.
	Root string
	// Checkpoint: a refused file passes when the orchestrator makes the same
	// edit again, and one refusal per turn is the budget. balanced runs this:
	// the default cannot tell an ordinary five-file feature from a mechanical
	// change, and must not hold one hostage. Without it (aggressive), a
	// refused file passes only once it has been sent to the worker.
	Checkpoint bool
	// Pinned: the worker may not create or edit a file PinnedFile names
	// (local_dep_upgrade, depupgrade.go). Its write is refused, which fails
	// the task, and the orchestrator keeps the change.
	Pinned bool
}

func (r GateRules) budget() int {
	if r.Checkpoint {
		return 1
	}
	return 2
}

// Any reports whether there is a rule to run at all.
func (r GateRules) Any() bool { return r.Multi || r.Create || r.Verify || r.Pinned }

// under returns path cleaned when it lies under root, and false otherwise.
func under(root, path string) (string, bool) {
	if root == "" || !filepath.IsAbs(path) {
		return "", false
	}
	clean := filepath.Clean(path)
	prefix := filepath.Clean(root) + string(filepath.Separator)
	if !strings.HasPrefix(clean, prefix) {
		return "", false
	}
	return clean, true
}

// dispatchGate is one session's gate state, keyed by opencode session.
type dispatchGate struct {
	mu       sync.Mutex
	rules    GateRules
	sessions map[string]*gateTurn
	// highRisk: orchestrator sessions that have touched high-risk work. From
	// then on nothing in them is sent to, or pushed toward, `local-worker`.
	highRisk map[string]bool
	// workerWrote: worker sessions that created or edited a file, until the task
	// that ran them returns. Reported before the write runs: a write that
	// then fails still counts. ponytail: files the worker creates with a
	// shell command are not seen; add a post-tool report if that matters. ponytail: a task that fails or runs in the
	// background never returns here, so its entry stays; one bool per worker
	// session.
	workerWrote map[string]bool
	// serverUp is the liveness check, asked only before a deny. A var in the
	// struct so a test can take the server down.
	serverUp func() bool
	counts   map[string]int64
}

func newDispatchGate(target string, rules GateRules) *dispatchGate {
	return &dispatchGate{
		rules:       rules,
		sessions:    map[string]*gateTurn{},
		highRisk:    map[string]bool{},
		workerWrote: map[string]bool{},
		counts:      map[string]int64{},
		serverUp:    func() bool { return tcpUp(target) },
	}
}

// tcpUp is the whole liveness check: the server's port accepts a connection.
// Not the ownership proof the completions take (ps and lsof, seconds when the
// cache is cold), which would outlast the plugin's 2 s budget and turn every
// deny into an allow. A dead server refuses at once; a live one that is not
// ours is caught where it matters, on the completion itself.
func tcpUp(target string) bool {
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return false
	}
	c, err := net.DialTimeout("tcp", u.Host, 200*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// decide returns the deny text, or "" to allow, and the telemetry outcome.
func (g *dispatchGate) decide(r GateRequest) (deny, outcome string) {
	if r.Session == "" || r.Agent == "" || r.Agent == WorkerAgent {
		return "", ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.turn(r)
	if g.outsideTemp(r) {
		g.counts["deny_tmp"]++
		return GateTmpText, "deny_tmp"
	}

	// Judged relative to the project: its own path must not make everything high risk.
	inProject := func(s string) string {
		if g.rules.Root == "" {
			return s
		}
		return strings.ReplaceAll(s, filepath.Clean(g.rules.Root), "")
	}
	if r.Tool != "task" && (HighRisk(inProject(r.Command)) || slices.ContainsFunc(g.targets(r), func(t gateTarget) bool { return HighRisk(inProject(t.path)) })) {
		g.highRisk[r.Session] = true
	}
	if r.Tool == "task" && r.Subagent == WorkerAgent && (g.highRisk[r.Session] || HighRisk(r.Prompt)) {
		g.highRisk[r.Session] = true
		g.counts["deny_high_risk"]++
		return GateHighRiskText, "deny_high_risk"
	}
	if g.highRisk[r.Session] {
		return "", ""
	}

	var edits []shellEdit
	scripted := false
	switch r.Tool {
	case "task":
		if r.Subagent != WorkerAgent {
			return "", ""
		}
		st.sent = append(st.sent, r.Prompt)
		first := !st.dispatched
		st.dispatched = true
		if first && st.denies > 0 {
			g.counts["dispatched_after_deny"]++
			return "", "dispatched_after_deny"
		}
		return "", ""
	case "edit", "write", "patch", "apply_patch":
		for _, t := range g.targets(r) {
			if t.path == "" || g.rules.Pinned && PinnedFile(t.path) {
				continue
			}
			switch exists(g.rules.Root, t.path) {
			case statError:
				// Outside the project or unreadable: not counted, and it
				// does not shield the patch's other files.
				continue
			case statMissing:
				// A new file: create-file, not a mechanical edit. An edit of
				// a path that is not there is a mistake opencode reports.
				if !t.create || !g.rules.Create || st.exempt(t.path) || st.passes(t.path, g.rules) || st.denies >= g.rules.budget() || !g.serverUp() {
					continue
				}
				st.refused[t.path] = true
				st.denies++
				g.counts["deny_create"]++
				return GateCreateText, "deny_create"
			}
			e := shellEdit{file: t.path}
			if r.Tool == "edit" && r.ReplaceAll && r.Old != "" {
				if re, err := regexp.Compile(regexp.QuoteMeta(r.Old)); err == nil {
					e.re, e.global = re, true
				}
			}
			edits = append(edits, e)
		}
		if len(edits) == 0 {
			return "", ""
		}
	case "bash":
		if st.unverified && Verifies(r.Command) {
			st.unverified = false
			if st.wrote {
				st.checking = r.Command
			}
		}
		if InterpreterWrites(r.Command) {
			if !g.rules.Multi || st.dispatched || st.passes(r.Command, g.rules) || st.denies >= g.rules.budget() || !g.serverUp() {
				return "", ""
			}
			st.refused[r.Command] = true
			st.denies++
			g.counts["deny_interpreter"]++
			return GateInterpreterText, "deny_interpreter"
		}
		scripted, edits = shellEdits(r.Command)
		for _, f := range RedirectFiles(r.Command) {
			// Outside the project: the temp rule above, or not the project's file.
			if filepath.IsAbs(f) {
				if _, ok := under(g.rules.Root, f); !ok {
					continue
				}
			}
			edits = append(edits, shellEdit{file: f})
		}
	default:
		return "", ""
	}
	if !g.rules.Multi {
		return "", ""
	}

	if scripted {
		if st.dispatched || st.passes(r.Command, g.rules) || st.denies >= g.rules.budget() || !g.serverUp() {
			return "", ""
		}
		st.refused[r.Command] = true
		st.denies++
		g.counts["deny_scripted"]++
		return g.denyText(), "deny_scripted"
	}
	// Keyed by name: an edit names a file by its absolute path, a sed in the
	// shell by a relative one (after any cd), and one file must not count
	// twice. Two different files with one name count once, which errs
	// toward allowing.
	var counted []string
	sites := 0
	for _, e := range edits {
		if g.rules.Pinned && PinnedFile(e.path(g.rules.Root)) {
			continue
		}
		if !st.exempt(e.file) {
			counted = append(counted, filepath.Base(e.file))
			sites += e.sites(g.rules.Root)
		}
	}
	if len(counted) == 0 {
		return "", ""
	}
	newFiles := 0
	for _, f := range counted {
		if !st.files[f] {
			newFiles++
		}
	}
	// The site count needs two files already: ten edits of one file is
	// someone fixing a test, not a mechanical change across files. A
	// replacement counts each place it changes, so a job of 60 call sites in
	// 3 files (probe 6, r6: two edits, then one sed with /g) reaches it too.
	byFiles := newFiles > 0 && len(st.files)+newFiles >= gateFiles
	bySites := len(st.files) >= 2 && st.sites+sites >= gateCalls
	if (byFiles || bySites) && !passesAll(st, counted, g.rules) && st.denies < g.rules.budget() && g.serverUp() {
		for _, f := range counted {
			st.refused[f] = true
		}
		st.denies++
		outcome := "deny_files"
		if !byFiles {
			outcome = "deny_sites"
		}
		g.counts[outcome]++
		return g.denyText(), outcome
	}
	st.sites += sites
	for _, f := range counted {
		st.files[f] = true
	}
	return "", ""
}

// outsideTemp: an edit, a write or a shell command names a path in a temp
// directory (/tmp, /var/tmp, $TMPDIR) that is not under the project, or one in
// the home directory as the target of a redirect or an argument of a command
// opencode checks (cd, rm, cp, mv, mkdir, touch, chmod, chown, cat, and a few
// more that write). opencode asks external_directory for those, and a headless
// session ends there (#1237, #1273). Other commands may read from home: a build
// reads the JDK and the Gradle and Maven caches there.
// ponytail: a path built at run time (mktemp, a variable other than $HOME or
// $TMPDIR) is not seen; add those if a probe shows them.
func (g *dispatchGate) outsideTemp(r GateRequest) bool {
	type named struct {
		path  string
		write bool
	}
	var paths []named
	switch r.Tool {
	case "edit", "write", "patch", "apply_patch":
		for _, t := range g.targets(r) {
			paths = append(paths, named{t.path, true})
		}
	case "bash":
		for _, seg := range splitSegments(r.Command) {
			words := shellWords(seg.text)
			cmd := commandWords(words)
			writer := len(cmd) > 0 && homeWriters[filepath.Base(cmd[0])]
			redirect := false
			for _, t := range words {
				// A redirect (>/tmp/x, 2>>/tmp/x, > ~/x) or a flag's value (--out=/tmp/x).
				op := strings.TrimLeft(t, "0123456789&")
				into := redirect || strings.HasPrefix(op, ">")
				t = strings.TrimLeft(t, "0123456789<>&")
				redirect = t == "" && strings.HasPrefix(op, ">")
				if i := strings.IndexByte(t, '='); i > 0 && !strings.HasPrefix(t, "/") {
					t = t[i+1:]
				}
				paths = append(paths, named{expandShellPath(t), writer || into})
			}
		}
	}
	project := resolvedForms(g.rules.Root)
	temps := resolvedForms("/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp", os.TempDir())
	var home []string
	if h, err := os.UserHomeDir(); err == nil && h != "/" {
		home = resolvedForms(h)
	}
	for _, p := range paths {
		if !filepath.IsAbs(p.path) || within(project, p.path) {
			continue
		}
		if within(temps, p.path) || p.write && within(home, p.path) {
			return true
		}
	}
	return false
}

// homeWriters marks commands whose path arguments [dispatchGate.outsideTemp]
// checks against the home directory.
var homeWriters = map[string]bool{
	"cd": true, "chdir": true, "pushd": true, "popd": true,
	"rm": true, "cp": true, "mv": true, "mkdir": true, "touch": true,
	"chmod": true, "chown": true, "cat": true,
	"tee": true, "ln": true, "rsync": true, "install": true,
}

// expandShellPath expands what the shell would for a literal ~, $HOME or
// $TMPDIR at the start of a word, and leaves anything else alone.
func expandShellPath(w string) string {
	home, _ := os.UserHomeDir()
	for _, v := range []struct{ prefix, dir string }{
		{"~", home}, {"$HOME", home}, {"${HOME}", home},
		{"$TMPDIR", os.TempDir()}, {"${TMPDIR}", os.TempDir()},
	} {
		if rest, ok := strings.CutPrefix(w, v.prefix); ok && v.dir != "" && (rest == "" || rest[0] == '/') {
			return filepath.Join(v.dir, rest)
		}
	}
	return w
}

// resolvedForms is each dir as given and with symlinks resolved: on macOS
// /var/tmp is /private/var/tmp and $TMPDIR is under /private/var/folders, and a
// command can name either.
func resolvedForms(dirs ...string) []string {
	var out []string
	for _, d := range dirs {
		if d == "" {
			continue
		}
		out = append(out, filepath.Clean(d))
		if r, err := filepath.EvalSymlinks(d); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// within reports whether path is one of dirs or under one.
func within(dirs []string, path string) bool {
	for _, d := range dirs {
		if _, in := under(d, path); in || filepath.Clean(path) == d {
			return true
		}
	}
	return false
}

// turn returns the session's state for this turn, fresh when the turn has
// changed. The caller holds g.mu.
func (g *dispatchGate) turn(r GateRequest) *gateTurn {
	st := g.sessions[r.Session]
	if st == nil || st.turn != r.Turn {
		st = &gateTurn{turn: r.Turn, files: map[string]bool{}, refused: map[string]bool{}}
		g.sessions[r.Session] = st
	}
	return st
}

// verify answers the plugin's calls after the fact: the text to append to
// what the worker returned ("after"), and, once per turn, the reminder to
// send when the orchestrator writes text while the worker's work is
// unverified ("text"). The key is the JSON field the plugin reads.
func (g *dispatchGate) verify(r GateRequest) (key, text string) {
	if r.Phase == "worker" {
		if r.Session == "" {
			return "", ""
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		switch r.Tool {
		case "write", "edit", "patch", "apply_patch":
			for _, t := range g.targets(r) {
				if g.rules.Pinned && PinnedFile(t.path) {
					g.counts["pinned_deny"]++
					return "deny", GatePinnedText
				}
			}
			g.workerWrote[r.Session] = true
		case "bash":
			if g.rules.Pinned && pinnedShellEdit(g.rules.Root, r.Command) {
				g.counts["pinned_deny"]++
				return "deny", GatePinnedText
			}
		}
		return "", ""
	}
	if r.Session == "" || r.Agent == "" || r.Agent == WorkerAgent {
		return "", ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.turn(r)
	switch {
	case r.Phase == "after" && r.Tool == "task" && r.Subagent == WorkerAgent:
		st.unverified = true
		if g.workerWrote[r.Worker] {
			st.wrote = true
			delete(g.workerWrote, r.Worker)
		}
		return "append", GateVerifyText
	case r.Phase == "after" && r.Tool == "bash" && st.checking != "" && r.Command == st.checking:
		// Cleared on any return of the check, so a timed-out one (no exit
		// code) does not hang over a later run of the same command.
		st.checking = ""
		if r.Exit == nil || st.settled {
			break
		}
		switch {
		case *r.Exit != 0 && !st.retried:
			st.retried = true
			g.counts["create_retry"]++
			return "append", GateRetryText
		case *r.Exit != 0:
			st.settled = true
			g.counts["create_retry_failed"]++
			return "append", GateRetryDoneText
		case st.retried:
			st.settled = true
			g.counts["create_retry_passed"]++
		}
	case r.Phase == "text" && st.unverified && !st.nudged:
		st.nudged = true
		g.counts["verify_nudge"]++
		return "nudge", GateNudgeText
	}
	return "", ""
}

type statResult int

const (
	statFound statResult = iota
	statMissing
	statError
)

// exists: the path is there. The plugin sends absolute paths, and the guard
// runs on the same machine as the session. Anything but "not there" (a
// relative path, one outside the project, a permission error) is an error,
// which allows the call.
func exists(root, path string) statResult {
	clean, ok := under(root, path)
	if !ok {
		return statError
	}
	_, err := os.Stat(clean)
	switch {
	case err == nil:
		return statFound
	case errors.Is(err, fs.ErrNotExist):
		return statMissing
	}
	return statError
}

// passes: at a checkpoint, the same call again after a refusal goes through.
func (t *gateTurn) passes(key string, r GateRules) bool {
	return r.Checkpoint && t.refused[key]
}

func passesAll(t *gateTurn, keys []string, r GateRules) bool {
	if !r.Checkpoint || len(keys) == 0 {
		return false
	}
	for _, k := range keys {
		if !t.refused[k] {
			return false
		}
	}
	return true
}

// exempt: a file whose name was in a prompt sent to the worker this turn. The
// orchestrator is finishing or fixing what the worker returned, or taking the
// task back after the worker failed, which is what the policy tells it to do.
//
// ponytail: matched by file name as a whole word, not by path. A prompt
// naming src/Foo.kt also exempts test/Foo.kt; the gate errs toward letting
// work through, and the orchestrator names files as it pleases (relative,
// absolute, bare).
func (t *gateTurn) exempt(path string) bool {
	name := regexp.MustCompile(`(^|[^\w.-])` + regexp.QuoteMeta(filepath.Base(path)) + `($|[^\w.-])`)
	for _, p := range t.sent {
		if name.MatchString(p) {
			return true
		}
	}
	return false
}

// serve is the route. Always 200 with {"deny": "..."} or {}.
func (g *dispatchGate) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req GateRequest
	if r.Method != http.MethodPost || json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req) != nil {
		_, _ = w.Write([]byte("{}"))
		return
	}
	key, text := "deny", ""
	if req.Phase == "" {
		text, _ = g.decide(req)
	} else {
		key, text = g.verify(req)
	}
	if text == "" {
		_, _ = w.Write([]byte("{}"))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{key: text})
}

// snapshot returns the gate's outcomes so far, for the exit-time telemetry.
func (g *dispatchGate) snapshot() map[string]int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make(map[string]int64, len(g.counts))
	for k, v := range g.counts {
		out[k] = v
	}
	return out
}

var perlInline = regexp.MustCompile(`^-[a-zA-Z0-9]*i`)

// ShellEdits reads a bash command for in-place edits. scripted is an in-place
// sed or perl whose script or files are computed per file: inside a for,
// while or until loop, or with a $ or a backtick outside single quotes. That
// is the form Sonnet 5 used to do a 12-call-site job in one call (probe 4:
// grep -rl … | while read f; do sed -i … "$f"; done). files are the single
// literal files of the other in-place segments. A segment naming several
// files, or taking them from xargs or find -exec, is one search-and-replace,
// which the policy keeps with the orchestrator, so it contributes nothing.
//
// ponytail: a lexer, not a shell parser. Redirects and interpreter writes are
// read by RedirectFiles and InterpreterWrites (#1915).
func ShellEdits(cmd string) (scripted bool, files []string) {
	scripted, edits := shellEdits(cmd)
	for _, e := range edits {
		files = append(files, e.file)
	}
	return scripted, files
}

// shellEdit is one in-place edit of one file. re is its substitution's
// pattern when the gate could read it, and global its /g flag.
type shellEdit struct {
	file   string
	dir    string // the directory a relative file is in, from a cd before it; relative to the root unless absolute
	re     *regexp.Regexp
	global bool
}

func (e shellEdit) path(root string) string {
	path := filepath.Clean(e.file)
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, e.dir, path)
		if filepath.IsAbs(e.dir) {
			path = filepath.Join(e.dir, e.file)
		}
	}
	return path
}

// sites is the number of places the edit changes: the matches of its
// pattern in the file, per line as sed and perl -p work, and 1 when the gate
// cannot tell. Only a file under root is read.
//
// ponytail: the file is read before the edit runs, once per edit call. A
// pattern RE2 cannot compile (a backreference, a lookaround) counts 1.
func (e shellEdit) sites(root string) int {
	if e.re == nil {
		return 1
	}
	path := e.path(root)
	// Resolved first, so a link cannot lead the read out of the project.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	clean, ok := under(root, path)
	if !ok {
		return 1
	}
	// A regular file only: a FIFO would block the read, and the gate's lock.
	if fi, err := os.Stat(clean); err != nil || !fi.Mode().IsRegular() {
		return 1
	}
	f, err := os.Open(clean)
	if err != nil {
		return 1
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return 1
	}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		if e.global {
			n += len(e.re.FindAllStringIndex(line, -1))
		} else if e.re.MatchString(line) {
			n++
		}
	}
	return max(1, n)
}

func shellEdits(cmd string) (scripted bool, edits []shellEdit) {
	loop := 0
	dir := ""
	for _, seg := range splitSegments(cmd) {
		toks := shellWords(seg.text)
		for len(toks) > 0 && (toks[0] == "do" || toks[0] == "then" || toks[0] == "{" || toks[0] == "(") {
			toks = toks[1:]
		}
		if len(toks) == 0 {
			continue
		}
		switch toks[0] {
		case "for", "while", "until":
			loop++
		case "done":
			loop = max(0, loop-1)
		case "cd":
			// Where a relative file is, for counting its sites: relative to
			// the project root unless a cd made it absolute.
			switch {
			case len(toks) != 2 || seg.dynamic:
				dir = ""
			case filepath.IsAbs(toks[1]):
				dir = toks[1]
			default:
				dir = filepath.Join(dir, toks[1])
			}
		}
		at := -1
		for j, t := range toks {
			if b := filepath.Base(t); b == "sed" || b == "gsed" || b == "perl" {
				at = j
				break
			}
		}
		if at < 0 {
			continue
		}
		var fs, scripts []string
		var inPlace, ere bool
		if filepath.Base(toks[at]) == "perl" {
			fs, scripts, inPlace = perlFiles(toks[at+1:])
			ere = true
		} else {
			fs, scripts, inPlace, ere = sedFiles(toks[at+1:])
		}
		if !inPlace {
			continue
		}
		// A computed value on one literal file is one edit of that file (a
		// version bump from $NEW). A loop, or a file that is itself computed,
		// is one edit per file.
		if loop > 0 || seg.dynamic && (len(fs) != 1 || strings.ContainsAny(fs[0], "$`")) {
			return true, nil
		}
		indirect := false
		for _, t := range toks[:at] {
			if t == "xargs" || t == "-exec" || t == "-execdir" {
				indirect = true
			}
		}
		if !indirect && len(fs) == 1 {
			e := shellEdit{file: fs[0], dir: dir}
			// One substitution only, and none with a computed value, whose
			// pattern may hold the value.
			if len(scripts) == 1 && !seg.dynamic {
				e.re, e.global = substitution(scripts[0], ere)
			}
			edits = append(edits, e)
		}
	}
	return false, edits
}

// heredocOp is the start of a heredoc on a raw line: <<EOF, <<-'EOF', << "EOF".
// A here-string (<<<) is not one.
var heredocOp = regexp.MustCompile(`(^|[^<])<<-?[ \t]*\\?['"]?([A-Za-z_][A-Za-z0-9_]*)['"]?`)

// splitHeredocs takes the heredoc bodies out of a command, so a quote or a >
// in a body does not change how the rest is read. bodies are in the order of
// the heredocs that start them.
func splitHeredocs(cmd string) (rest string, bodies []string) {
	var keep []string
	lines := strings.Split(cmd, "\n")
	for i := 0; i < len(lines); i++ {
		keep = append(keep, lines[i])
		for _, m := range heredocOp.FindAllStringSubmatch(lines[i], -1) {
			var body []string
			for i++; i < len(lines) && strings.TrimSpace(lines[i]) != m[2]; i++ {
				body = append(body, lines[i])
			}
			bodies = append(bodies, strings.Join(body, "\n"))
		}
	}
	return strings.Join(keep, "\n"), bodies
}

// RedirectFiles reads the files a bash command writes by redirecting output
// into them: > f, >> f, &> f, 1> f, tee [-a] f. Heredoc bodies are skipped,
// so cat > f <<EOF counts f once. Not edits: a redirect of stderr (2> f, which
// is a log), a dup (2>&1, >&2), /dev/* (/dev/null, /dev/stderr), process
// substitution (>(cmd)) and a comparison in [[ ]], [ ], test or (( )).
//
// ponytail: a lexer, not a shell parser. A path built at run time ($f, a
// loop's variable) is counted by its literal text, a quoted word that starts
// with > is read as a redirect, and exec > f, a file a program writes itself
// (cp, mv, an output flag) and a here-string are not seen.
func RedirectFiles(cmd string) []string {
	var out []string
	add := func(f string) {
		// A NUL cannot be in a bash word; drop it rather than hand a bad path on.
		if f != "" && !strings.ContainsRune(f, 0) && !strings.HasPrefix(f, "&") && !strings.HasPrefix(f, "(") && !strings.HasPrefix(f, "/dev/") && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	rest, _ := splitHeredocs(cmd)
	for _, seg := range splitSegments(rest) {
		words := shellWords(spaceRedirects(seg.text))
		head := words
		for len(head) > 0 && slices.Contains([]string{"if", "while", "until", "!", "do", "then", "{", "("}, head[0]) {
			head = head[1:]
		}
		if len(head) > 0 && (slices.Contains([]string{"[[", "[", "test"}, head[0]) || strings.HasPrefix(head[0], "((")) {
			continue
		}
		for i := 0; i < len(words); i++ {
			w := words[i]
			if strings.HasPrefix(w, "<<") {
				// A heredoc's delimiter, as its own word, is not a file.
				if strings.TrimLeft(w, "<-") == "" {
					i++
				}
				continue
			}
			op := strings.TrimPrefix(strings.TrimPrefix(w, "&"), "1")
			if !strings.HasPrefix(op, ">") {
				continue
			}
			f := strings.TrimLeft(op, ">|")
			if f == "" && i+1 < len(words) {
				i++
				f = words[i]
			}
			add(f)
		}
		if cmdw := commandWords(words); len(cmdw) > 0 && cmdw[0] == "tee" {
			// Skip redirections and their operands; the rest are files.
			for i := 1; i < len(cmdw); i++ {
				a := cmdw[i]
				if op := strings.TrimLeft(a, "0123456789&"); strings.HasPrefix(op, "<") || strings.HasPrefix(op, ">") {
					if strings.TrimLeft(op, "<>&|-") == "" {
						i++
					}
					continue
				}
				if !strings.HasPrefix(a, "-") {
					add(a)
				}
			}
		}
	}
	return out
}

// spaceRedirects puts a space before an unquoted > that is glued to a word,
// as bash reads echo x>f: the word x, then >f. A file descriptor (2>f, &>f)
// stays glued, and so does a > inside parentheses ($((a>b)), >(cmd)).
func spaceRedirects(s string) string {
	var b strings.Builder
	var q byte
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case q != 0:
			if c == '\\' && q == '"' && i+1 < len(s) {
				b.WriteByte(c)
				i++
				c = s[i]
			} else if c == q {
				q = 0
			}
		case c == '\\' && i+1 < len(s):
			b.WriteByte(c)
			i++
			c = s[i]
		case c == '\'' || c == '"':
			q = c
		case c == '(':
			depth++
		case c == ')':
			depth = max(0, depth-1)
		case c == ' ' || c == '\t':
			start = b.Len() + 1
		case c == '>' && depth == 0:
			if w := b.String()[min(start, b.Len()):]; w != "" && strings.Trim(w, "0123456789&>") != "" {
				b.WriteByte(' ')
				start = b.Len()
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

// interpreter runs an inline script: python -c, node -e, ruby -e, perl -e,
// deno eval, bun -e, or any of them reading a heredoc.
var interpreter = regexp.MustCompile(`^(python[0-9.]*|node|ruby|perl|deno|bun)$`)

// fileWrite is a script that opens a file for writing. open( allows one
// level of nested parentheses, as in open(Path("a"), "w").
var fileWrite = regexp.MustCompile(`open\((?:[^()]|\([^()]*\))*,\s*['"][wax][bt+]*['"]|mode\s*=\s*['"][wax]|write_(text|bytes)\(|(writeFile|appendFile)(Sync)?\(|createWriteStream\(|File\.(write|open\((?:[^()]|\([^()]*\))*,\s*['"][wa])|IO\.write\(|Deno\.write(Text)?File|Bun\.write\(|open\s*\(?\s*(my\s+)?\$?\w+\s*,\s*['"](\+?>|>>)`)

// InterpreterWrites reports whether a bash command runs an interpreter with
// an inline script (-c, -e, --eval, eval, - or a heredoc) that writes a file.
// Only the interpreter's own words and its heredoc bodies are read, so a grep
// for open(f, 'w') next to it does not count. A read-only one-liner passes.
//
// ponytail: a pattern list, not a parser. A write through a library (shutil,
// os.rename, fs.cp), a script file (python x.py) and a mode held in a
// variable are not seen.
func InterpreterWrites(cmd string) bool {
	rest, bodies := splitHeredocs(cmd)
	next := 0
	for _, seg := range splitSegments(rest) {
		n := len(heredocOp.FindAllStringIndex(seg.text, -1))
		mine := bodies[min(next, len(bodies)):min(next+n, len(bodies))]
		next += n
		toks := commandWords(shellWords(seg.text))
		if len(toks) == 0 || !interpreter.MatchString(filepath.Base(toks[0])) {
			continue
		}
		inline := n > 0
		var script []string
		for _, t := range toks[1:] {
			if strings.HasPrefix(t, "#") {
				break
			}
			if slices.Contains([]string{"-", "eval"}, t) || strings.HasPrefix(t, "-c") || strings.HasPrefix(t, "-e") || strings.HasPrefix(t, "-E") ||
				strings.HasPrefix(t, "--eval") || strings.HasPrefix(t, "-pe") || strings.HasPrefix(t, "-ne") {
				inline = true
			}
			script = append(script, t)
		}
		if inline && fileWrite.MatchString(strings.Join(append(script, mine...), "\n")) {
			return true
		}
	}
	return false
}

// pinnedShellEdit reports whether cmd modifies a pinned file via in-place
// sed/perl, output redirection, file-writer utilities (cp, mv, tee, ln, rm,
// touch, install), or tool-pin CLIs (gradlew wrapper, mise use/pin, corepack
// use), after any preceding cd, or when in-place targets cannot be resolved
// statically.
func pinnedShellEdit(root, cmd string) bool {
	loop := 0
	dir := ""
	unknownDir := false
	for _, seg := range splitSegments(cmd) {
		toks := shellWords(seg.text)
		for len(toks) > 0 && (toks[0] == "do" || toks[0] == "then" || toks[0] == "{" || toks[0] == "(") {
			toks = toks[1:]
		}
		if len(toks) == 0 {
			continue
		}
		badTarget := func(f string) bool {
			if strings.ContainsAny(f, "$`*?[]") || (!filepath.IsAbs(f) && (unknownDir || loop > 0 && seg.dynamic)) {
				return true
			}
			return PinnedFile((shellEdit{file: f, dir: dir}).path(root))
		}
		redirect := false
		for _, t := range toks {
			op := strings.TrimLeft(t, "0123456789&")
			into := redirect || strings.HasPrefix(op, ">")
			target := strings.TrimLeft(t, "0123456789<>&")
			redirect = target == "" && strings.HasPrefix(op, ">")
			if into && target != "" && target != "/dev/null" && !strings.HasPrefix(target, "&") && badTarget(target) {
				return true
			}
		}
		switch toks[0] {
		case "for", "while", "until":
			loop++
		case "done":
			loop = max(0, loop-1)
		case "cd":
			switch {
			case len(toks) != 2 || seg.dynamic:
				dir = ""
				unknownDir = true
			case filepath.IsAbs(toks[1]):
				dir = toks[1]
				unknownDir = false
			default:
				dir = filepath.Join(dir, toks[1])
			}
		}
		cw := commandWords(toks)
		if len(cw) > 0 {
			switch filepath.Base(cw[0]) {
			case "cp", "mv", "ln", "install", "tee", "touch", "rm":
				for _, a := range cw[1:] {
					if !strings.HasPrefix(a, "-") && PinnedFile((shellEdit{file: a, dir: dir}).path(root)) {
						return true
					}
				}
			case "gradle", "gradlew":
				if slices.Contains(cw[1:], "wrapper") {
					return true
				}
			case "mise":
				if slices.Contains(cw[1:], "use") || slices.Contains(cw[1:], "pin") {
					return true
				}
			case "corepack":
				if slices.Contains(cw[1:], "use") || slices.Contains(cw[1:], "up") {
					return true
				}
			}
		}
		at := -1
		for j, t := range toks {
			if b := filepath.Base(t); b == "sed" || b == "gsed" || b == "perl" {
				at = j
				break
			}
		}
		if at < 0 {
			continue
		}
		var fs []string
		var inPlace bool
		if filepath.Base(toks[at]) == "perl" {
			fs, _, inPlace = perlFiles(toks[at+1:])
		} else {
			fs, _, inPlace, _ = sedFiles(toks[at+1:])
		}
		if !inPlace {
			continue
		}
		for _, t := range toks[:at] {
			if t == "xargs" || t == "-exec" || t == "-execdir" {
				return true
			}
		}
		if len(fs) == 0 {
			return true
		}
		for _, f := range fs {
			if badTarget(f) {
				return true
			}
		}
	}
	return false
}

// substitution reads an s command with no address (s/pat/repl/flags, any
// delimiter) and returns its pattern as RE2, and whether it has the g flag.
// nil when it is anything else or does not compile.
func substitution(script string, ere bool) (*regexp.Regexp, bool) {
	script = strings.TrimSpace(script)
	if len(script) < 4 || script[0] != 's' {
		return nil, false
	}
	delim := script[1]
	if delim == '\\' || delim == '\n' || delim == ' ' {
		return nil, false
	}
	var parts []string
	var cur strings.Builder
	for i := 2; i < len(script); i++ {
		c := script[i]
		switch {
		case c == '\\' && i+1 < len(script) && script[i+1] == delim:
			cur.WriteString(regexp.QuoteMeta(string(delim)))
			i++
		case c == '\\' && i+1 < len(script):
			cur.WriteByte(c)
			cur.WriteByte(script[i+1])
			i++
		case c == delim:
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	if len(parts) != 2 || strings.ContainsAny(cur.String(), ";}\n") {
		return nil, false
	}
	pat := parts[0]
	if !ere {
		pat = breToRE2(pat)
	}
	pat = strings.NewReplacer(`\<`, `\b`, `\>`, `\b`).Replace(pat)
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, false
	}
	return re, strings.Contains(cur.String(), "g")
}

// breToRE2 turns a POSIX basic regex into RE2: in a BRE, ( ) { } + ? | are
// literal, and escaped they are operators (+ ? | as GNU extensions).
func breToRE2(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '\\' && i+1 < len(p) && strings.IndexByte("(){}+?|", p[i+1]) >= 0:
			b.WriteByte(p[i+1])
			i++
		case c == '\\' && i+1 < len(p):
			b.WriteByte(c)
			b.WriteByte(p[i+1])
			i++
		case strings.IndexByte("(){}+?|", c) >= 0:
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// sedFiles returns the files and scripts of an in-place sed, whether it is
// in place, and whether its regexes are extended (-E, -r).
func sedFiles(args []string) (files, scripts []string, inPlace, ere bool) {
	script := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--in-place" || strings.HasPrefix(a, "--in-place="):
			inPlace = true
		case a == "--regexp-extended":
			ere = true
		case a == "-i":
			inPlace = true
			// BSD sed: -i takes the backup suffix as the next word, '' for none.
			if i+1 < len(args) && args[i+1] == "" {
				i++
			}
		case a == "-e" || a == "--expression":
			script = true
			if i+1 < len(args) {
				scripts = append(scripts, args[i+1])
			}
			i++
		case strings.HasPrefix(a, "--expression="):
			script = true
			scripts = append(scripts, strings.TrimPrefix(a, "--expression="))
		case a == "-f" || a == "--file":
			script = true
			scripts = append(scripts, "") // unreadable here
			i++
		case strings.HasPrefix(a, "--file="):
			script = true
			scripts = append(scripts, "")
		case strings.HasPrefix(a, "-") && len(a) > 1:
			if !strings.HasPrefix(a, "--") {
				// What follows an i, e or f is its argument (-i.orig, -es/a/b/), not flags.
				flags := a[1:]
				if k := strings.IndexAny(flags, "ief"); k >= 0 {
					switch flags[k] {
					case 'i':
						inPlace = true
					case 'e':
						script = true
						if rest := flags[k+1:]; rest != "" {
							scripts = append(scripts, rest)
						} else if i+1 < len(args) {
							scripts = append(scripts, args[i+1])
							i++
						}
					case 'f':
						script = true
						scripts = append(scripts, "")
						if flags[k+1:] == "" {
							i++
						}
					}
					flags = flags[:k]
				}
				if strings.ContainsAny(flags, "Er") {
					ere = true
				}
			}
		case !script:
			script = true
			scripts = append(scripts, a)
		default:
			files = append(files, a)
		}
	}
	return files, scripts, inPlace, ere
}

// perlFiles returns the files and scripts of an in-place perl (-i, -pi,
// -pie, -i.bak), and whether it is in place.
func perlFiles(args []string) (files, scripts []string, inPlace bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "-M") || strings.HasPrefix(a, "-I") || strings.HasPrefix(a, "-m"):
			// A module or an include dir, whose name may hold an i.
		case strings.HasPrefix(a, "-") && len(a) > 1:
			flags := strings.TrimPrefix(a, "-")
			if perlInline.MatchString(a) {
				inPlace = true
			}
			if strings.HasSuffix(flags, "e") || strings.HasSuffix(flags, "E") {
				if i+1 < len(args) {
					scripts = append(scripts, args[i+1])
				}
				i++ // the script
			}
		default:
			files = append(files, a)
		}
	}
	return files, scripts, inPlace
}

// commandWords drops what comes before the command itself: assignments
// (FOO=1), keywords and wrappers (do, env, time, timeout 60, …).
func commandWords(toks []string) []string {
	for len(toks) > 0 && (strings.Contains(toks[0], "=") || slices.Contains([]string{"do", "then", "{", "(", "time", "env", "command", "nice"}, toks[0])) {
		toks = toks[1:]
	}
	if len(toks) > 1 && toks[0] == "timeout" {
		toks = toks[2:]
	}
	return toks
}

// Verifies reports whether a bash command builds the project or runs its
// tests: a segment that runs a build tool or test runner.
//
// ponytail: a list of the common tools, not every build system. One missing
// here costs one reminder too many (verify_nudge), never a refusal.
func Verifies(cmd string) bool {
	for _, seg := range splitSegments(cmd) {
		toks := commandWords(shellWords(seg.text))
		if len(toks) == 0 {
			continue
		}
		arg := func(i int) string {
			if i < len(toks) {
				return toks[i]
			}
			return ""
		}
		switch filepath.Base(toks[0]) {
		case "gradle", "gradlew", "mvn", "mvnw", "tsc", "pytest", "jest", "vitest", "make", "sbt", "bazel", "bazelisk":
			return true
		case "go", "cargo", "dotnet", "swift", "deno", "mix":
			if slices.Contains([]string{"test", "build", "vet", "check"}, arg(1)) {
				return true
			}
		case "npm", "pnpm", "yarn", "bun":
			s := arg(1)
			if s == "run" || s == "run-script" {
				s = arg(2)
			}
			if strings.Contains(s, "test") || strings.Contains(s, "build") || strings.Contains(s, "check") || s == "tsc" {
				return true
			}
		case "npx", "pnpx", "bunx":
			if slices.Contains([]string{"tsc", "jest", "vitest", "playwright"}, arg(1)) {
				return true
			}
		case "python", "python3", "uv", "poetry":
			if slices.Contains(toks, "pytest") {
				return true
			}
		}
	}
	return false
}

// segment is one simple command. dynamic: it holds a $ or a backtick outside
// single quotes, so what it runs is computed when it runs.
type segment struct {
	text    string
	dynamic bool
}

// splitSegments splits a command on ; & | and newlines, outside quotes.
func splitSegments(cmd string) []segment {
	var out []segment
	var cur strings.Builder
	dynamic := false
	var q byte
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, segment{text: s, dynamic: dynamic})
		}
		cur.Reset()
		dynamic = false
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case q == '\'':
			if c == q {
				q = 0
			}
		case q == '"':
			if c == q {
				q = 0
			} else if c == '$' || c == '`' {
				dynamic = true
			} else if c == '\\' && i+1 < len(cmd) {
				cur.WriteByte(c)
				i++
				c = cmd[i]
			}
		case c == '\'' || c == '"':
			q = c
		case c == '$' || c == '`':
			dynamic = true
		case c == ';' || c == '\n' || c == '|' || c == '&':
			flush()
			continue
		}
		cur.WriteByte(c)
	}
	flush()
	return out
}

// shellWords splits one segment into words, removing quotes. An empty quoted
// word, such as the empty backup suffix after BSD sed's -i, is kept as an
// empty string.
func shellWords(s string) []string {
	var out []string
	var cur strings.Builder
	inWord := false
	var q byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case q == '"' && c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
		case q != 0:
			if c == q {
				q = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '\'' || c == '"':
			q, inWord = c, true
		case c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			inWord = true
		case c == ' ' || c == '\t':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out
}

// DispatchGateRules is which gate rules a level runs for a model: balanced
// enforces the multi-file split, aggressive also new files. Only classes the
// manifest trusts in delegate mode, so the policy text and the gate are cut
// from the same decision.
func DispatchGateRules(level string, c *Capabilities) GateRules {
	send, _ := c.DelegateTrusted()
	multi := slices.Contains(send, "edit-multi-mechanical")
	verify := len(send) > 0
	switch level {
	case DispatchBalanced:
		return GateRules{Multi: multi, Verify: verify, Checkpoint: true}
	case DispatchAggressive:
		return GateRules{Multi: multi, Create: slices.Contains(send, "create-file"), Verify: verify}
	}
	return GateRules{}
}

type gateTarget struct {
	path   string
	create bool
}

// targets: the files an edit, a write or a patch call names. A patch's paths
// are relative to the project root.
func (g *dispatchGate) targets(r GateRequest) []gateTarget {
	if r.Tool != "patch" && r.Tool != "apply_patch" {
		return []gateTarget{{r.Path, r.Create}}
	}
	abs := func(p string) string {
		if filepath.IsAbs(p) || g.rules.Root == "" {
			return p
		}
		return filepath.Join(g.rules.Root, p)
	}
	added, changed := PatchFiles(r.Patch)
	var out []gateTarget
	for _, f := range added {
		out = append(out, gateTarget{abs(f), true})
	}
	for _, f := range changed {
		out = append(out, gateTarget{abs(f), false})
	}
	return out
}

// PatchFiles reads the files a patch adds and changes, from opencode's
// "*** Begin Patch" text: *** Add File: is added; *** Update File:, ***
// Delete File: and *** Move to: are changed (a move is an edit, not a new
// file). opencode sends no other format.
func PatchFiles(text string) (added, changed []string) {
	// Each file once: five update blocks of one file are one file.
	seen := map[string]bool{}
	add := func(list *[]string, f string) {
		// A NUL is not a path; drop it.
		if f = strings.TrimSpace(f); f != "" && !strings.ContainsRune(f, 0) && !seen[f] {
			seen[f] = true
			*list = append(*list, f)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		// As opencode 2.1.3 (packages/util/src/patch.ts): a file header is
		// trimmed on both sides, a move line only at the end.
		header := strings.TrimSpace(line)
		if f, ok := strings.CutPrefix(header, "*** Add File: "); ok {
			add(&added, f)
		} else if f, ok := strings.CutPrefix(header, "*** Update File: "); ok {
			add(&changed, f)
		} else if f, ok := strings.CutPrefix(header, "*** Delete File: "); ok {
			add(&changed, f)
		} else if f, ok := strings.CutPrefix(strings.TrimRight(line, " \t\r"), "*** Move to: "); ok {
			add(&changed, f)
		}
	}
	return added, changed
}
