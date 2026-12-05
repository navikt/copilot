package cli

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/navikt/copilot/cli/nav-pilot/internal/domain"
	providerpkg "github.com/navikt/copilot/cli/nav-pilot/internal/provider"
)

const feedbackRepo = "navikt/copilot"

// openBrowserFn is the function used to open a URL in the browser.
// It is a variable so tests can override it.
var openBrowserFn = openBrowser

func maybeFeedbackNotice() {
	if !isTerminal(os.Stderr) || !newsAllowed("") || !providerpkg.FirstTime("feedback-"+url.PathEscape(Version)) {
		return
	}
	fmt.Fprintln(os.Stderr, "Gi tilbakemelding på nav-pilot: https://ki-utvikling.nav.no/nav-pilot")
}

func cmdFeedback(targetDir string, featureRequest bool) error {
	diag := collectDiagnostics(targetDir)

	kind := "bug report"
	if featureRequest {
		kind = "feature request"
	}

	issueURL := buildFeedbackURL(featureRequest, diag)

	fmt.Printf("Opening %s in browser...\n\n", kind)
	fmt.Println(dim("Diagnostics (included automatically):"))
	for _, line := range strings.Split(diag, "\n") {
		if line != "" {
			fmt.Printf("  %s\n", line)
		}
	}
	fmt.Println()

	if err := openBrowserFn(issueURL); err != nil {
		fmt.Println(dim("Could not open browser. Open this URL manually:"))
		fmt.Println()
		fmt.Println(issueURL)
	}
	return nil
}

// collectDiagnostics gathers system and installation info for bug reports.
func collectDiagnostics(targetDir string) string {
	var b strings.Builder

	fmt.Fprintf(&b, "nav-pilot  %s (%s)\n", Version, buildInfo.Commit)
	fmt.Fprintf(&b, "OS         %s/%s\n", runtime.GOOS, runtime.GOARCH)

	install := "binary"
	if mgr := packageManager(); mgr.Name != "" {
		install = mgr.Name
	}
	fmt.Fprintf(&b, "Install    %s\n", install)

	state, err := readState(targetDir)
	if err == nil && state != nil {
		// Count file integrity
		ok, modified, missing, _, _ := countFileIntegrity(targetDir, state)
		fmt.Fprintf(&b, "Installed  %s (%s, %s)\n", state.Collection, state.Version, shortSHA(state.SourceSHA))
		fmt.Fprintf(&b, "Files      %d ok, %d modified, %d missing\n", ok, modified, missing)
	} else {
		fmt.Fprintf(&b, "Installed  (none)\n")
	}

	return strings.TrimRight(b.String(), "\n")
}

// countFileIntegrity checks installed files and returns ok/modified/missing counts
// plus the relative paths of any modified files.
func countFileIntegrity(rootDir string, state *StateFile) (ok, modified, missing, ignored int, modifiedPaths []string) {
	for _, f := range state.Files {
		if f.Status == fileStatusIgnored {
			ignored++
			continue
		}
		currentHash, hashErr := installedHash(rootDir, f.Path)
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

// installedHash is the hash of an installed file or directory as it is on
// disk now. An error is what countFileIntegrity counts as missing.
func installedHash(rootDir, relPath string) (string, error) {
	path := filepath.Join(rootDir, relPath)
	if strings.HasSuffix(relPath, "/") {
		return dirHash(path)
	}
	return fileHash(path)
}

// missingPaths are the files countFileIntegrity counts as missing, so a list
// of them always matches its count.
func missingPaths(rootDir string, state *StateFile) []string {
	var out []string
	for _, f := range state.Files {
		if f.Status == fileStatusIgnored {
			continue
		}
		if _, err := installedHash(rootDir, f.Path); err != nil {
			out = append(out, f.Path)
		}
	}
	return out
}

// shortSHA returns the first 7 characters of a SHA, or the full string if shorter.
func shortSHA(sha string) string { return domain.ShortSHA(sha) }

// sameSHA reports whether two commit ids name the same revision when one of
// them is abbreviated.
//
// #597 lengthened every recorded revision from seven characters to forty,
// because git will not fetch an abbreviated object id. But the state files
// already on disk still hold the short form — they have since #306 — and
// comparing those byte for byte made every pre-upgrade pin look one revision
// behind, with a message that printed the same seven characters on both sides
// and a re-fetch of the revision already installed (#605). A declaration can
// hold a short one too, though only by hand: it arrived in the same commit as
// the full-length SHA.
//
// The shorter side is treated as a prefix of the longer, which is what git
// itself does with an abbreviated id. That can in principle hide a real
// difference: two commits in one repository sharing the recorded prefix. It is
// accepted, because `rev-parse --short` emitted a length git guaranteed
// unambiguous in that repository when it was written, so hiding one needs a
// *later* commit to land on the same prefix — and the cost of that is one
// missed update notice, against a false one that is certain for every install
// that exists today.
//
// An empty id is nobody's prefix: "" would otherwise match everything.
func sameSHA(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	return strings.HasPrefix(b, a)
}

// buildFeedbackURL constructs a GitHub issue URL with pre-filled template and diagnostics.
func buildFeedbackURL(featureRequest bool, diagnostics string) string {
	var template, labels string
	if featureRequest {
		template = "nav-pilot-feature.yml"
		labels = "nav-pilot,enhancement"
	} else {
		template = "nav-pilot-bug.yml"
		labels = "nav-pilot"
	}

	params := url.Values{}
	params.Set("template", template)
	params.Set("labels", labels)
	if diagnostics != "" {
		params.Set("diagnostics", diagnostics)
	}

	return fmt.Sprintf("https://github.com/%s/issues/new?%s", feedbackRepo, params.Encode())
}

// openBrowser opens a URL in the system default browser.
func openBrowser(rawURL string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", rawURL).Start()
	case "linux":
		return exec.Command("xdg-open", rawURL).Start()
	default:
		return fmt.Errorf("unsupported platform %s", runtime.GOOS)
	}
}
