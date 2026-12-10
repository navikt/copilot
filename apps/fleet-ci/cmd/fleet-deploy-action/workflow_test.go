package main

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type wfStep struct {
	Name             string            `yaml:"name"`
	WorkingDirectory string            `yaml:"working-directory"`
	Uses             string            `yaml:"uses"`
	Run              string            `yaml:"run"`
	With             map[string]any    `yaml:"with"`
	Env              map[string]string `yaml:"env"`
}

type wfJob struct {
	If          string         `yaml:"if"`
	RunsOn      string         `yaml:"runs-on"`
	Permissions map[string]any `yaml:"permissions"`
	Steps       []wfStep       `yaml:"steps"`
	Uses        string         `yaml:"uses"`
}

func loadWorkflow(t *testing.T) (map[string]any, map[string]wfJob) {
	t.Helper()
	b, err := os.ReadFile("../../../../.github/workflows/fleet-deploy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	var jobs struct {
		Jobs map[string]wfJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(b, &jobs); err != nil {
		t.Fatal(err)
	}
	return raw, jobs.Jobs
}

var pinned = regexp.MustCompile(`^[\w.-]+/[\w./-]+@[0-9a-f]{40}$`)

func TestWorkflowShape(t *testing.T) {
	raw, jobs := loadWorkflow(t)
	call := raw["on"].(map[string]any)["workflow_call"].(map[string]any)
	if _, ok := call["secrets"]; ok {
		t.Error("workflow takes secrets")
	}
	inputs := call["inputs"].(map[string]any)
	if len(inputs) != 1 {
		t.Errorf("inputs %v", inputs)
	}
	c := inputs["cluster"].(map[string]any)
	if c["required"] != true || c["type"] != "string" {
		t.Errorf("cluster input %v", c)
	}
	if _, ok := c["default"]; ok {
		t.Error("cluster has a default")
	}
	if len(jobs) != 2 {
		t.Fatalf("jobs %v", jobs)
	}

	if p, ok := raw["permissions"].(map[string]any); !ok || len(p) != 0 {
		t.Errorf("top-level permissions %v, want {}", raw["permissions"])
	}
	fleet := jobs["fleet"]
	if fleet.If != fleetGate {
		t.Errorf("fleet gate changed:\n%s\nwant\n%s", fleet.If, fleetGate)
	}
	if len(fleet.Permissions) != 2 || fleet.Permissions["id-token"] != "write" || fleet.Permissions["contents"] != "read" {
		t.Errorf("fleet permissions %v", fleet.Permissions)
	}
	if len(fleet.Steps) != 5 {
		t.Fatalf("fleet steps %d", len(fleet.Steps))
	}
	fetch, setup, build, co, bin := fleet.Steps[0], fleet.Steps[1], fleet.Steps[2], fleet.Steps[3], fleet.Steps[4]
	if fetch.Uses != "" || fetch.Env["WSHA"] != "${{ job.workflow_sha }}" || len(fetch.Env) != 1 ||
		!strings.Contains(fetch.Run, `[[ "$WSHA" =~ ^[0-9a-f]{40}$ ]]`) ||
		!strings.Contains(fetch.Run, `fetch -q --depth=1 https://github.com/navikt/copilot.git "$WSHA"`) ||
		!strings.Contains(fetch.Run, `checkout -q --detach FETCH_HEAD`) ||
		strings.Index(fetch.Run, "=~") > strings.Index(fetch.Run, "git init") {
		t.Errorf("source fetch %+v", fetch)
	}
	if !strings.HasPrefix(setup.Uses, "actions/setup-go@") || setup.With["go-version"] != "1.26.9" || setup.With["cache"] != false || len(setup.With) != 2 {
		t.Errorf("setup-go %+v", setup)
	}
	wantBuildEnv := map[string]string{
		"WSHA": "${{ job.workflow_sha }}", "GOWORK": "off", "GOTOOLCHAIN": "local", "CGO_ENABLED": "0",
		"GOFLAGS": "-mod=readonly", "GOPROXY": "https://proxy.golang.org,direct", "GOSUMDB": "sum.golang.org",
		"GONOSUMDB": "", "GOPRIVATE": "", "GONOSUMCHECK": "", "GOINSECURE": "",
	}
	if len(build.Env) != len(wantBuildEnv) {
		t.Errorf("build env %v", build.Env)
	}
	for k, v := range wantBuildEnv {
		if got, ok := build.Env[k]; !ok || got != v {
			t.Errorf("build env %s=%q, want %q", k, got, v)
		}
	}
	if build.WorkingDirectory != "${{ runner.temp }}/fleet-client/apps/fleet-ci/cmd/fleet-deploy-action" || build.Uses != "" || !strings.Contains(build.Run, `go build -trimpath -buildvcs=false -ldflags "-X main.builtFrom=$WSHA" -o "$RUNNER_TEMP/fleet-deploy" .`) {
		t.Errorf("build %+v", build)
	}
	if !strings.HasPrefix(co.Uses, "actions/checkout@") || co.With["persist-credentials"] != false || len(co.With) != 1 {
		t.Errorf("caller checkout %+v, want only persist-credentials", co)
	}
	if bin.Uses != "" || strings.TrimSpace(bin.Run) != `"$RUNNER_TEMP/fleet-deploy"` || bin.Env["FLEET_CLUSTER"] != "${{ inputs.cluster }}" || len(bin.Env) != 1 {
		t.Errorf("binary step %+v", bin)
	}
	b, err := os.ReadFile("../../../../.github/workflows/fleet-deploy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"actions/cache", "docker://", "vars."} {
		if strings.Contains(string(b), bad) {
			t.Errorf("workflow contains %q", bad)
		}
	}

	fork := jobs["fork-notice"]
	if fork.If != forkGate || fork.Permissions == nil || len(fork.Permissions) != 0 {
		t.Errorf("fork-notice %+v", fork)
	}
	for _, s := range fork.Steps {
		if s.Uses != "" {
			t.Errorf("fork-notice uses %q", s.Uses)
		}
	}

	for name, j := range jobs {
		if j.RunsOn != "ubuntu-latest" {
			t.Errorf("%s runs on %q", name, j.RunsOn)
		}
		if j.Uses != "" {
			t.Errorf("%s calls %s", name, j.Uses)
		}
		for _, s := range j.Steps {
			if s.Uses != "" && !pinned.MatchString(s.Uses) {
				t.Errorf("%s: %q is not pinned to a full SHA", name, s.Uses)
			}
			if strings.HasPrefix(s.Uses, "./") {
				t.Errorf("%s: local action %q", name, s.Uses)
			}
			if strings.Contains(s.Run, "${{") {
				t.Errorf("%s: expression inside run: %q", name, s.Run)
			}
		}
	}
}

// Every anchor the summary links to must exist in the team guide.
func TestDocsAnchorsExist(t *testing.T) {
	b, err := os.ReadFile("../../../../docs/fleet/team-workflow.md")
	if err != nil {
		t.Fatal(err)
	}
	all := []reasonText{txtCluster, txtProdClosed, txtPermissions, txtToken, txtInventory, txtUnexpected, txtLost, txtUnavailable, txtRateLimited, txtProtocol, txtClient}
	for _, r := range byCode {
		all = append(all, r)
	}
	for _, m := range byReason {
		for _, r := range m {
			all = append(all, r)
		}
	}
	for _, r := range byReason422 {
		all = append(all, r)
	}
	for _, r := range all {
		if r.anchor != "" && !strings.Contains(string(b), `<a id="`+r.anchor+`"></a>`) {
			t.Errorf("docs lack anchor %s", r.anchor)
		}
	}
	if !strings.Contains(string(b), "\n## Agentbrancher\n") {
		t.Error("docs lack #agentbrancher")
	}
}
