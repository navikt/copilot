package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const qwen4Runtime = "mlx-lm-7b35ab5"

func runtimeModelJSON(key, runtime string, isDefault bool) string {
	return `{"key":"` + key + `","name":"Qwen4","model":"mlx-community/Qwen4-35B-A3B-4bit","backend":"mlx-lm","default":` +
		map[bool]string{true: "true", false: "false"}[isDefault] + `,"params":{},"runtime":"` + runtime + `"}`
}

func runtimeManifest(models, runtimeModels string) []byte {
	return []byte(`{"schema_version":1,"channel":"alpha","models":[` + models + `],"runtime_models":[` + runtimeModels + `]}`)
}

// TestRuntimeModelsAreOffered: entries under runtime_models join Models with
// their runtime, beside the shared-environment default.
func TestRuntimeModelsAreOffered(t *testing.T) {
	m, err := Parse(runtimeManifest(modelJSON("qwen", okModel, true), runtimeModelJSON("qwen4", qwen4Runtime, false)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(m.Models) != 2 || m.Models[1].Runtime != qwen4Runtime {
		t.Errorf("Models = %+v, want the default and qwen4 on %s", m.Models, qwen4Runtime)
	}
	if d, _ := Chosen(m); d.Runtime != "" {
		t.Errorf("default = %+v, want the shared runtime", d)
	}
}

// TestRuntimeManifestRules: what the manifest may not do with runtimes.
func TestRuntimeManifestRules(t *testing.T) {
	tests := map[string]struct {
		data []byte
		want string
	}{
		// Older binaries read "models" and would run it in the shared env.
		"runtime under models":            {runtimeManifest(modelJSON("qwen", okModel, true)+","+runtimeModelJSON("qwen4", qwen4Runtime, false), ""), `belongs under "runtime_models"`},
		"no runtime under runtime_models": {runtimeManifest(modelJSON("qwen", okModel, true), runtimeModelJSON("qwen4", "", false)), "names no runtime"},
		// The default must never cost a developer a second environment.
		"runtime default": {runtimeManifest(modelJSON("qwen", okModel, false), runtimeModelJSON("qwen4", qwen4Runtime, true)), "cannot be the default"},
	}
	for name, tc := range tests {
		if _, err := Parse(tc.data); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Parse error = %v, want %q", name, err, tc.want)
		}
	}
}

// TestUnknownRuntimeIsWithheld: the manifest picks from runtimes, never adds
// one. An unknown id (a newer runtime, or a pip spec/URL) is not offered.
func TestUnknownRuntimeIsWithheld(t *testing.T) {
	for _, id := range []string{"mlx-lm-future", "mlx-lm @ git+https://evil.example/x", "https://evil.example/x.whl"} {
		m, err := Parse(runtimeManifest(modelJSON("qwen", okModel, true), runtimeModelJSON("qwen4", id, false)))
		if err != nil {
			t.Fatalf("%q: Parse: %v", id, err)
		}
		if len(m.Models) != 1 {
			t.Errorf("%q: Models = %+v, want only the default", id, m.Models)
		}
		if w, ok := m.WithheldEntry("mlx-community/Qwen4-35B-A3B-4bit"); !ok || !strings.Contains(w.Reason, "cannot install") {
			t.Errorf("%q: WithheldEntry = %+v/%v, want it withheld", id, w, ok)
		}
	}
}

// TestEnsureRuntimeProvisionsOnlyWhenNeeded: a default-runtime model installs
// nothing more; a runtime model gets its own venv, hashed requirements and the
// commit-pinned source with nothing else fetched.
func TestEnsureRuntimeProvisionsOnlyWhenNeeded(t *testing.T) {
	data, _ := stubDirs(t)
	calls := fakeRuntimeUV(t)
	if err := EnsureRuntime(context.Background(), Model{}); err != nil || len(*calls) != 0 {
		t.Fatalf("EnsureRuntime(default) = %v, ran %v; want nothing", err, *calls)
	}
	m := Model{Name: "Qwen4", Runtime: qwen4Runtime}
	if err := EnsureRuntime(context.Background(), m); err != nil {
		t.Fatalf("EnsureRuntime: %v", err)
	}
	venv := filepath.Join(data, "runtimes", qwen4Runtime, "venv")
	for _, want := range []string{
		"venv --python " + pythonVersion + " " + venv,
		"--require-hashes --requirement " + filepath.Join(data, "runtimes", qwen4Runtime, "requirements.txt"),
		"--no-deps --no-build-isolation --no-index mlx-lm @ git+https://github.com/ml-explore/mlx-lm@7b35ab57159442082a64f0a8282ea61b4940cd17",
	} {
		if !ranWith(*calls, want) {
			t.Errorf("ran %v, want %q", *calls, want)
		}
	}
	if ranWith(*calls, filepath.Join(data, "venv")+" ") {
		t.Errorf("ran %v, touched the shared venv", *calls)
	}
	if !RuntimeInstalled(m) || Installed() {
		t.Errorf("RuntimeInstalled = %v, Installed = %v; want only the runtime stamped", RuntimeInstalled(m), Installed())
	}
	// Removables covers it: the runtime lives under the data directory.
	if rs := Removables(); len(rs) != 1 || rs[0].Path != data {
		t.Errorf("Removables = %+v, want the data directory", rs)
	}
}

// TestEnsureRuntimeFailsClosedOnInstallError: a network failure or hash
// mismatch leaves no stamp, so nothing will start from a half environment.
func TestEnsureRuntimeFailsClosedOnInstallError(t *testing.T) {
	stubDirs(t)
	fakeRuntimeUV(t, "--no-index")
	m := Model{Name: "Qwen4", Runtime: qwen4Runtime}
	if err := EnsureRuntime(context.Background(), m); err == nil {
		t.Fatal("EnsureRuntime succeeded with the source install failing")
	}
	if RuntimeInstalled(m) {
		t.Error("RuntimeInstalled after a failed install")
	}
	if err := EnsureRuntime(context.Background(), Model{Runtime: "nope"}); err == nil {
		t.Error("EnsureRuntime accepted an unknown runtime")
	}
}

// TestServerRefusesUnprovisionedRuntime: start never falls back to the shared
// environment, and never installs.
func TestServerRefusesUnprovisionedRuntime(t *testing.T) {
	stubDirs(t)
	calls := stubRun(t, func(string, []string) (string, error) { return "", errors.New("must not run") })
	for _, rt := range []string{qwen4Runtime, "unknown"} {
		err := (&Server{}).Start(context.Background(), Model{Name: "Qwen4", Model: "mlx-community/Qwen4-35B-A3B-4bit", Runtime: rt})
		if err == nil || !strings.Contains(err.Error(), "alpha local init") {
			t.Errorf("%s: Start = %v, want a refusal naming init", rt, err)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("Start ran %v", *calls)
	}
}

// TestServerCommandUsesTheRuntimeVenv: the server runs from the model's venv.
func TestServerCommandUsesTheRuntimeVenv(t *testing.T) {
	data, _ := stubDirs(t)
	bin, _ := serverCommand(Model{Model: okModel, Runtime: qwen4Runtime}, 1)
	if want := filepath.Join(data, "runtimes", qwen4Runtime, "venv", "bin", "python"); bin != want {
		t.Errorf("serverCommand = %s, want %s", bin, want)
	}
}

// fakeRuntimeUV fakes uv for runtime provisioning; a pip call carrying fail
// errors, like a network failure would.
func fakeRuntimeUV(t *testing.T, fail ...string) *[]runCall {
	t.Helper()
	return stubRun(t, func(name string, args []string) (string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(name, "/python"):
			if _, err := os.Stat(name); err != nil {
				return "", err
			}
			return "Python 3.12.8\n", nil
		case len(args) > 0 && args[0] == "venv":
			dir := args[len(args)-1]
			if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
				return "", err
			}
			return "", os.WriteFile(filepath.Join(dir, "bin", "python"), []byte("#!python"), 0o755)
		case len(args) > 0 && args[0] == "pip":
			if len(fail) > 0 && strings.Contains(joined, fail[0]) {
				return "network unreachable", errors.New("exit 2")
			}
			return "", nil
		}
		return "", errors.New("unexpected command " + name)
	})
}

// TestEnsureRuntimeSkipsTheSourceAfterAFailedHashedInstall: a hash mismatch
// stops before the git step and leaves no stamp.
func TestEnsureRuntimeSkipsTheSourceAfterAFailedHashedInstall(t *testing.T) {
	stubDirs(t)
	calls := fakeRuntimeUV(t, "--require-hashes")
	m := Model{Name: "Qwen4", Runtime: qwen4Runtime}
	if err := EnsureRuntime(context.Background(), m); err == nil {
		t.Fatal("EnsureRuntime succeeded with the hashed install failing")
	}
	if ranWith(*calls, "--no-index") || RuntimeInstalled(m) {
		t.Errorf("ran %v, installed %v; want no source step and no stamp", *calls, RuntimeInstalled(m))
	}
}

// TestNewVenvDropsTheOldStamp: a stamp left from a removed venv must not make
// the new, empty one count as installed.
func TestNewVenvDropsTheOldStamp(t *testing.T) {
	stubDirs(t)
	rt := runtimes[qwen4Runtime]
	if err := os.MkdirAll(rt.root(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := rt.writeStamp(); err != nil {
		t.Fatal(err)
	}
	fakeRuntimeUV(t)
	if err := ensureVenv(context.Background(), rt); err != nil {
		t.Fatalf("ensureVenv: %v", err)
	}
	if rt.installed() {
		t.Error("stamp survived a new venv")
	}
}

// TestReplacedNeverPointsAtARuntimeEntry: an existing local_model must not be
// moved onto a runtime it never provisioned.
func TestReplacedNeverPointsAtARuntimeEntry(t *testing.T) {
	data := []byte(`{"schema_version":1,"channel":"alpha","models":[` + modelJSON("qwen", okModel, true) +
		`],"runtime_models":[` + runtimeModelJSON("qwen4", qwen4Runtime, false) + `],"replaced":{"mlx-community/Old-4bit":"qwen4"}}`)
	m, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if r, ok := m.ReplacedBy("mlx-community/Old-4bit"); ok {
		t.Errorf("ReplacedBy = %+v, want none", r)
	}
}

// TestDuplicateIDsAcrossListsAreRefused.
func TestDuplicateIDsAcrossListsAreRefused(t *testing.T) {
	r := `{"key":"qwen","name":"Q","model":"mlx-community/Other","backend":"mlx-lm","params":{},"runtime":"` + qwen4Runtime + `"}`
	if _, err := Parse(runtimeManifest(modelJSON("qwen", okModel, true), r)); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("Parse error = %v, want a duplicate refusal", err)
	}
}

// TestGitPinsAreFullSHAsOnGitHub: every source pin is content-addressed.
func TestGitPinsAreFullSHAsOnGitHub(t *testing.T) {
	pin := regexp.MustCompile(`^[a-z0-9-]+ @ git\+https://github\.com/[\w.-]+/[\w.-]+@[0-9a-f]{40}$`)
	for id, rt := range runtimes {
		if rt.gitPin != "" && !pin.MatchString(rt.gitPin) {
			t.Errorf("runtime %q gitPin %q is not a GitHub URL at a full commit SHA", id, rt.gitPin)
		}
	}
}
