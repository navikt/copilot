package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/source"
)

func TestFrontmatterModel(t *testing.T) {
	tests := []struct {
		name string
		doc  string
		want string
	}{
		{"plain pin", "---\nname: a\nmodel: Claude Sonnet 5\n---\n\nbody\n", "Claude Sonnet 5"},
		{"quoted pin", "---\nmodel: \"GPT-5.6 Sol\"\n---\n", "GPT-5.6 Sol"},
		{"no pin means inherit", "---\nname: a\ntools:\n  - read\n---\n\nbody\n", ""},
		{"not frontmatter at all", "# Overskrift\n\nmodel: noe\n", ""},
		// The reason this reads the delimiter rather than grepping the file: a
		// persona that discusses model choice in its prose must not be read as
		// pinning one.
		{"model: in the body is not a pin", "---\nname: a\n---\n\nmodel: Claude Sonnet 5\n", ""},
		{"unterminated frontmatter", "---\nmodel: Claude Sonnet 5\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := frontmatterModel([]byte(tt.doc)); got != tt.want {
				t.Errorf("frontmatterModel = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClassifyPins(t *testing.T) {
	catalogue := []string{"claude-sonnet-5", "gpt-5.6-sol"}
	pins := []pinnedModel{
		{Agent: "ok-label", Label: "Claude Sonnet 5", ID: "claude-sonnet-5"},
		{Agent: "dead", Label: "Claude Sonnet 4.6", ID: "claude-sonnet-4.6"},
		{Agent: "auto", Label: "Auto (let Copilot pick)", ID: "auto"},
		// A label the picker has not learned resolves to no id. The catalogue is
		// a list of ids, so there is nothing to compare it against: reporting it
		// as unavailable would cry wolf on every model GitHub adds before the
		// next models:sync. Unverified is a different claim, and the true one.
		{Agent: "unknown-label", Label: "Fantasimodell 9", ID: ""},
		{Agent: "case", Label: "GPT-5.6 Sol", ID: "GPT-5.6-SOL"},
	}
	unavailable, unverified := classifyPins(pins, catalogue)

	names := func(ps []pinnedModel) []string {
		var out []string
		for _, p := range ps {
			out = append(out, p.Agent)
		}
		return out
	}
	if want := []string{"dead"}; !reflect.DeepEqual(names(unavailable), want) {
		t.Errorf("unavailable = %v, want %v", names(unavailable), want)
	}
	if want := []string{"unknown-label"}; !reflect.DeepEqual(names(unverified), want) {
		t.Errorf("unverified = %v, want %v", names(unverified), want)
	}
}

func TestInstalledModelPins(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	scope, err := ScopeUser()
	if err != nil {
		t.Fatal(err)
	}
	dir := scope.DstPath(source.KindAgent.Dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("pinned.agent.md", "---\nname: pinned\nmodel: Claude Sonnet 5.5\n---\n")
	write("inherits.agent.md", "---\nname: inherits\n---\n")
	write("notanagent.md", "---\nmodel: Claude Sonnet 5.5\n---\n")

	pins := installedModelPins(scope)
	if len(pins) != 1 {
		t.Fatalf("installedModelPins = %+v, want exactly the one pinned agent", pins)
	}
	if pins[0].Agent != "pinned" || pins[0].Label != "Claude Sonnet 5.5" {
		t.Errorf("pin = %+v, want agent \"pinned\" on \"Claude Sonnet 5.5\"", pins[0])
	}
	if pins[0].ID != "claude-sonnet-5.5" {
		t.Errorf("pin id = %q, want the resolved Copilot id", pins[0].ID)
	}
}

func TestInstalledModelPinsRecognizesCopilotAuto(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	scope, err := ScopeUser()
	if err != nil {
		t.Fatal(err)
	}
	dir := scope.DstPath(source.KindAgent.Dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auto.agent.md"), []byte(
		"---\nname: auto\nmodel: Auto (let Copilot pick)\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pins := installedModelPins(scope)
	if len(pins) != 1 || pins[0].ID != "auto" {
		t.Fatalf("installedModelPins = %+v, want one pin resolved to auto", pins)
	}
}

// The parser is measured against a real client debug line, not against the
// shape the format is assumed to have. Anchoring on "type":"chat" is what keeps
// embedding models out; without it they are reported as launchable chat models.
func TestChatModelIDSkipsEmbeddings(t *testing.T) {
	line := `x \"type\":\"chat\",\"id\":\"claude-sonnet-5\",y ` +
		`\"type\":\"embeddings\",\"id\":\"text-embedding-3-small\",z ` +
		`\"type\":\"chat\",\"id\":\"gpt-5.6-luna\",w`
	var got []string
	for _, m := range chatModelID.FindAllStringSubmatch(line, -1) {
		got = append(got, m[1])
	}
	want := []string{"claude-sonnet-5", "gpt-5.6-luna"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("chat model ids = %v, want %v", got, want)
	}
}

func TestReportClientAgentModels(t *testing.T) {
	tests := []struct {
		name      string
		installed string
		onDisk    string
		wantSub   string
	}{
		{
			name:      "untouched agent with source model",
			installed: "---\nname: nav-pilot\nmodel: Claude Opus 5.5\n---\n\nBody\n",
			onDisk:    "---\nname: nav-pilot\nmodel: Claude Opus 5.5\n---\n\nBody\n",
			wantSub:   "",
		},
		{
			name:      "client set model",
			installed: "---\nname: nav-pilot\n---\n\nBody\n",
			onDisk:    "---\nname: nav-pilot\nmodel: mai-code-2-flash\n---\n\nBody\n",
			wantSub:   "nav-pilot: model set by client: mai-code-2-flash",
		},
		{
			name:      "client removed model",
			installed: "---\nname: nav-pilot\nmodel: Claude Opus 5.5\n---\n\nBody\n",
			onDisk:    "---\nname: nav-pilot\n---\n\nBody\n",
			wantSub:   "",
		},
		{
			name:      "body edit plus model is not reported as client-only",
			installed: "---\nname: nav-pilot\n---\n\nBody\n",
			onDisk:    "---\nname: nav-pilot\nmodel: mai-code-2-flash\n---\n\nEdited body\n",
			wantSub:   "",
		},
		{
			name:      "duplicate model lines are rejected by strict reader",
			installed: "---\nname: nav-pilot\n---\n\nBody\n",
			onDisk:    "---\nname: nav-pilot\nmodel: \"\"\nmodel: mai-code-2-flash\n---\n\nBody\n",
			wantSub:   "",
		},
		{
			name:      "bare CR smuggling is rejected by strict reader",
			installed: "---\nname: nav-pilot\n---\n\nBody\n",
			onDisk:    "---\nname: nav-pilot\nmodel: mai-code-2-flash\rtools: [execute]\n---\n\nBody\n",
			wantSub:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolatedConfig(t)
			scope, err := ScopeUser()
			if err != nil {
				t.Fatal(err)
			}
			relPath := "agents/nav-pilot.agent.md"
			localPath := filepath.Join(scope.RootDir, relPath)
			if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(localPath, []byte(tt.installed), 0o644); err != nil {
				t.Fatal(err)
			}
			rawHash, err := rawArtifactHash(localPath, false)
			if err != nil {
				t.Fatal(err)
			}
			baseHash, err := source.StrippedAgentHash(localPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := writeScopedState(scope, &StateFile{
				Collection: "nav-pilot",
				Scope:      scope.Name,
				Files:      []InstalledFile{{Path: relPath, Hash: rawHash, BaseHash: baseHash}},
			}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(localPath, []byte(tt.onDisk), 0o644); err != nil {
				t.Fatal(err)
			}

			var buf strings.Builder
			reportClientAgentModels(&buf, scope)
			got := buf.String()
			if tt.wantSub == "" {
				if got != "" {
					t.Errorf("expected no output, got %q", got)
				}
				return
			}
			if !strings.Contains(got, tt.wantSub) {
				t.Errorf("output %q does not contain %q", got, tt.wantSub)
			}
		})
	}
}
