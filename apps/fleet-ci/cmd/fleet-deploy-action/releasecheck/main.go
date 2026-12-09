// Command releasecheck refuses to let a release admin move the v1 tag to a commit
// that is not ready: see docs/fleet/release.md.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

const (
	devConfig   = "apps/fleet-control/.nais/dev-gcp.yaml"
	e2eRepo     = "navikt/fleet-e2e-dev"
	e2eWorkflow = "fleet.yaml"
	fleetJob    = "fleet / fleet"
	// A run's referenced_workflows entry for the reusable workflow; its sha is the
	// job_workflow_sha, which is the commit the client was built from.
	workflowPath = "navikt/copilot/.github/workflows/fleet-deploy.yaml@"
)

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// runner runs a command and returns stdout. Tests replace it.
type runner func(name string, args ...string) ([]byte, error)

func execRunner(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...) // #nosec G204 G702 -- name is git or gh from check; the sha is validated as 40 hex first
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "bruk: mise run fleet-deploy:release-check <sha>")
		os.Exit(2)
	}
	if err := check(execRunner, os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "release-check avviser:", err)
		os.Exit(1)
	}
	fmt.Println("release-check: alt i orden for", os.Args[1])
}

func check(run runner, sha string) error {
	if !fullSHA.MatchString(sha) {
		return fmt.Errorf("%q er ikke en full commit-SHA (40 små hex-tegn)", sha)
	}
	if _, err := run("git", "fetch", "--quiet", "origin", "main"); err != nil {
		return fmt.Errorf("git fetch origin main feilet: %w", err)
	}
	if _, err := run("git", "merge-base", "--is-ancestor", sha, "origin/main"); err != nil {
		return fmt.Errorf("%s er ikke en commit på origin/main", sha)
	}
	cfg, err := run("git", "show", "origin/main:"+devConfig)
	if err != nil {
		return fmt.Errorf("kunne ikke lese %s fra origin/main: %w", devConfig, err)
	}
	if !allowed(string(cfg), sha) {
		return fmt.Errorf("%s står ikke i FLEET_CI_WORKFLOW_SHAS i %s på origin/main", sha, devConfig)
	}
	return e2eGreen(run, sha)
}

// allowed reports whether sha is an entry (optionally sha@date) of fleet_ci_workflow_shas,
// the Nais variable app.yaml puts in FLEET_CI_WORKFLOW_SHAS.
func allowed(cfg, sha string) bool {
	for _, l := range strings.Split(cfg, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(l), "fleet_ci_workflow_shas:")
		if !ok {
			continue
		}
		for _, e := range strings.Split(strings.Trim(strings.TrimSpace(v), `"'`), ",") {
			if strings.SplitN(strings.TrimSpace(e), "@", 2)[0] == sha {
				return true
			}
		}
	}
	return false
}

type workflowRun struct {
	ID                  int64  `json:"id"`
	HTMLURL             string `json:"html_url"`
	Status              string `json:"status"`
	ReferencedWorkflows []struct {
		Path string `json:"path"`
		SHA  string `json:"sha"`
	} `json:"referenced_workflows"`
}

func e2eGreen(run runner, sha string) error {
	out, err := run("gh", "api", "repos/"+e2eRepo+"/actions/workflows/"+e2eWorkflow+"/runs?per_page=100", "--jq", ".workflow_runs")
	if err != nil {
		return fmt.Errorf("kunne ikke hente e2e-kjøringer fra %s: %w", e2eRepo, err)
	}
	var runs []workflowRun
	if err := json.Unmarshal(out, &runs); err != nil {
		return fmt.Errorf("uventet svar fra GitHub om e2e-kjøringer: %w", err)
	}
	for _, r := range runs { // newest first
		if r.Status != "completed" || !usesClient(r, sha) {
			continue
		}
		jobs, err := run("gh", "api", fmt.Sprintf("repos/%s/actions/runs/%d/jobs", e2eRepo, r.ID), "--jq", `[.jobs[]|select(.name=="`+fleetJob+`")|.conclusion]`)
		if err != nil {
			return fmt.Errorf("kunne ikke hente jobbene i %s: %w", r.HTMLURL, err)
		}
		var concl []string
		if err := json.Unmarshal(jobs, &concl); err != nil {
			return fmt.Errorf("uventet svar fra GitHub om jobbene i %s: %w", r.HTMLURL, err)
		}
		if len(concl) == 1 && concl[0] == "success" {
			fmt.Println("e2e grønn:", r.HTMLURL)
			return nil
		}
		return fmt.Errorf("siste e2e-kjøring med klient %s er ikke grønn: %s", sha, r.HTMLURL)
	}
	return errors.New("ingen fullført e2e-kjøring i " + e2eRepo + " har brukt klient " + sha + " (blant de 100 siste)")
}

func usesClient(r workflowRun, sha string) bool {
	for _, w := range r.ReferencedWorkflows {
		if strings.HasPrefix(w.Path, workflowPath) && w.SHA == sha {
			return true
		}
	}
	return false
}
