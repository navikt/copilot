package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const (
	goodSHA  = "7180b2872b2a19fed64a20855628a8d5b768d060"
	otherSHA = "715196fa57c1d025c8e6419610749d1ec0bd104a"
)

type fake struct {
	onMain  bool
	runsErr bool
	config  string
	runs    string
	jobs    map[string]string // run id -> fleet job conclusions
	fetched bool
}

func (f *fake) run(name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	switch {
	case strings.HasPrefix(cmd, "git fetch"):
		f.fetched = true
		return nil, nil
	case strings.HasPrefix(cmd, "git merge-base"):
		if f.onMain {
			return nil, nil
		}
		return nil, errors.New("exit status 1")
	case strings.HasPrefix(cmd, "git show origin/main:"+devConfig):
		return []byte(f.config), nil
	case strings.Contains(cmd, "/workflows/"+e2eWorkflow+"/runs"):
		if f.runsErr {
			return nil, errors.New("HTTP 403")
		}
		return []byte(f.runs), nil
	case strings.Contains(cmd, "/actions/runs/") && strings.Contains(cmd, "/jobs"):
		id := strings.SplitN(strings.SplitN(cmd, "/actions/runs/", 2)[1], "/", 2)[0]
		return []byte(f.jobs[id]), nil
	}
	return nil, errors.New("unexpected command: " + cmd)
}

func runJSON(id, status, sha string) string {
	return runPathJSON(id, status, "navikt/copilot/.github/workflows/fleet-deploy.yaml@v1", sha)
}

func runPathJSON(id, status, path, sha string) string {
	return runFullJSON(id, status, path, sha, "push", "main", "navikt/fleet-e2e-dev")
}

func runFullJSON(id, status, path, sha, event, branch, repo string) string {
	return `{"id":` + id + `,"html_url":"https://github.com/navikt/fleet-e2e-dev/actions/runs/` + id + `","status":"` + status +
		`","event":"` + event + `","head_branch":"` + branch + `","head_repository":{"full_name":"` + repo +
		`"},"referenced_workflows":[{"path":"` + path + `","sha":"` + sha + `"}]}`
}

const v1Path = "navikt/copilot/.github/workflows/fleet-deploy.yaml@v1"

func ready() *fake {
	return &fake{
		onMain: true,
		config: "fleet_ci_workflow_ref: refs/tags/v1\nfleet_ci_workflow_shas: " + otherSHA + "@2027-01-08," + goodSHA + "\n",
		runs:   "[" + runJSON("3", "completed", otherSHA) + "," + runJSON("2", "completed", goodSHA) + "," + runJSON("1", "completed", goodSHA) + "]",
		jobs:   map[string]string{"3": `["success"]`, "2": `["success"]`, "1": `["failure"]`},
	}
}

func TestCheck(t *testing.T) {
	now = func() time.Time { return time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = time.Now })
	for _, tc := range []struct {
		name, sha, want string
		mod             func(*fake)
	}{
		{name: "pass", sha: goodSHA},
		{name: "short sha", sha: goodSHA[:12], want: "ikke en full commit-SHA"},
		{name: "upper case", sha: strings.ToUpper(goodSHA), want: "ikke en full commit-SHA"},
		{name: "not on main", sha: goodSHA, mod: func(f *fake) { f.onMain = false }, want: "ikke en commit på origin/main"},
		{name: "not allowed", sha: goodSHA, mod: func(f *fake) { f.config = "fleet_ci_workflow_shas: " + otherSHA + "\n" }, want: "står ikke i FLEET_CI_WORKFLOW_SHAS"},
		{name: "allowed only in a comment", sha: goodSHA, mod: func(f *fake) { f.config = "# fleet_ci_workflow_shas: " + goodSHA + "\n" }, want: "står ikke i"},
		{name: "e2e missing", sha: goodSHA, mod: func(f *fake) { f.runs = "[" + runJSON("3", "completed", otherSHA) + "]" }, want: "ingen fullført e2e-kjøring"},
		{name: "e2e only in progress", sha: goodSHA, mod: func(f *fake) { f.runs = "[" + runJSON("3", "in_progress", goodSHA) + "]" }, want: "ingen fullført e2e-kjøring"},
		{name: "e2e red", sha: goodSHA, mod: func(f *fake) { f.jobs["2"] = `["failure"]` }, want: "er ikke grønn"},
		{name: "e2e newest red beats older green", sha: goodSHA, mod: func(f *fake) { f.jobs["2"], f.jobs["1"] = `["failure"]`, `["success"]` }, want: "runs/2"},
		{name: "e2e in progress skipped for older green", sha: goodSHA, mod: func(f *fake) {
			f.runs = "[" + runJSON("4", "in_progress", goodSHA) + "," + runJSON("2", "completed", goodSHA) + "]"
		}},
		{name: "e2e fleet job absent", sha: goodSHA, mod: func(f *fake) { f.jobs["2"] = `[]` }, want: "er ikke grønn"},
		{name: "e2e other workflow path", sha: goodSHA, mod: func(f *fake) {
			f.runs = "[" + runPathJSON("2", "completed", "navikt/copilot/.github/workflows/other.yaml@v1", goodSHA) + "]"
		}, want: "ingen fullført e2e-kjøring"},
		{name: "e2e pull_request run does not count", sha: goodSHA, mod: func(f *fake) {
			f.runs = "[" + runFullJSON("2", "completed", v1Path, goodSHA, "pull_request", "main", "navikt/fleet-e2e-dev") + "]"
		}, want: "ingen fullført e2e-kjøring"},
		{name: "e2e fork run does not count", sha: goodSHA, mod: func(f *fake) {
			f.runs = "[" + runFullJSON("2", "completed", v1Path, goodSHA, "push", "main", "someone/fleet-e2e-dev") + "]"
		}, want: "ingen fullført e2e-kjøring"},
		{name: "e2e non-main branch does not count", sha: goodSHA, mod: func(f *fake) {
			f.runs = "[" + runFullJSON("2", "completed", v1Path, goodSHA, "workflow_dispatch", "e2e-oppsett", "navikt/fleet-e2e-dev") + "]"
		}, want: "ingen fullført e2e-kjøring"},
		{name: "e2e api error", sha: goodSHA, mod: func(f *fake) { f.runsErr = true }, want: "kunne ikke hente e2e-kjøringer"},
		{name: "e2e empty json", sha: goodSHA, mod: func(f *fake) { f.runs = "" }, want: "uventet svar"},
		{name: "allowed only after inline comment with comma", sha: goodSHA, mod: func(f *fake) {
			f.config = "fleet_ci_workflow_shas: " + otherSHA + " # old ," + goodSHA + "\n"
		}, want: "står ikke i"},
		{name: "allowed only under nested key", sha: goodSHA, mod: func(f *fake) {
			f.config = "fleet_ci_workflow_shas: " + otherSHA + "\nold:\n  fleet_ci_workflow_shas: " + goodSHA + "\n"
		}, want: "står ikke i"},
		{name: "allowed until date", sha: goodSHA, mod: func(f *fake) { f.config = "fleet_ci_workflow_shas: " + goodSHA + "@2026-12-09\n" }},
		{name: "allowed but expired", sha: goodSHA, mod: func(f *fake) { f.config = "fleet_ci_workflow_shas: " + goodSHA + "@2026-12-08\n" }, want: "står ikke i"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ready()
			if tc.mod != nil {
				tc.mod(f)
			}
			err := check(f.run, tc.sha)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("want pass, got %v", err)
				}
				if !f.fetched {
					t.Error("origin/main was not fetched first")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}
