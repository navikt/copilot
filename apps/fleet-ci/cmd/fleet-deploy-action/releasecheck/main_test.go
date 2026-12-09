package main

import (
	"errors"
	"strings"
	"testing"
)

const (
	goodSHA  = "7180b2872b2a19fed64a20855628a8d5b768d060"
	otherSHA = "715196fa57c1d025c8e6419610749d1ec0bd104a"
)

type fake struct {
	onMain  bool
	config  string
	runs    string
	jobs    string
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
		return []byte(f.runs), nil
	case strings.Contains(cmd, "/actions/runs/") && strings.Contains(cmd, "/jobs"):
		return []byte(f.jobs), nil
	}
	return nil, errors.New("unexpected command: " + cmd)
}

func runJSON(id, status, sha string) string {
	return `{"id":` + id + `,"html_url":"https://github.com/navikt/fleet-e2e-dev/actions/runs/` + id + `","status":"` + status +
		`","referenced_workflows":[{"path":"navikt/copilot/.github/workflows/fleet-deploy.yaml@v1","sha":"` + sha + `"}]}`
}

func ready() *fake {
	return &fake{
		onMain: true,
		config: "fleet_ci_workflow_ref: refs/tags/v1\nfleet_ci_workflow_shas: " + otherSHA + "@2027-01-08," + goodSHA + "\n",
		runs:   "[" + runJSON("3", "completed", otherSHA) + "," + runJSON("2", "completed", goodSHA) + "," + runJSON("1", "completed", goodSHA) + "]",
		jobs:   `["success"]`,
	}
}

func TestCheck(t *testing.T) {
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
		{name: "e2e red", sha: goodSHA, mod: func(f *fake) { f.jobs = `["failure"]` }, want: "er ikke grønn"},
		{name: "e2e fleet job absent", sha: goodSHA, mod: func(f *fake) { f.jobs = `[]` }, want: "er ikke grønn"},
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
