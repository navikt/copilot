package source

import (
	"slices"
	"strings"
	"testing"
)

func TestSplitFrontmatter(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		wantFM string
		wantBd string
		wantOK bool
	}{
		{
			name:   "standard frontmatter",
			input:  "---\nname: test\ndescription: hello\n---\n\nBody content here.\n",
			wantFM: "name: test\ndescription: hello\n",
			wantBd: "\nBody content here.\n",
			wantOK: true,
		},
		{
			name:   "no frontmatter",
			input:  "Just a regular file.\nNo frontmatter here.\n",
			wantFM: "",
			wantBd: "Just a regular file.\nNo frontmatter here.\n",
			wantOK: false,
		},
		{
			name:   "empty frontmatter",
			input:  "---\n---\n\nBody only.\n",
			wantFM: "",
			wantBd: "\nBody only.\n",
			wantOK: true,
		},
		{
			name:   "frontmatter with nested YAML",
			input:  "---\nname: skill\nmetadata:\n  domain: auth\n  tags:\n    - security\n---\n\n# Content\n",
			wantFM: "name: skill\nmetadata:\n  domain: auth\n  tags:\n    - security\n",
			wantBd: "\n# Content\n",
			wantOK: true,
		},
		{
			name:   "frontmatter only no body",
			input:  "---\nname: test\n---\n",
			wantFM: "name: test\n",
			wantBd: "",
			wantOK: true,
		},
		{
			name:   "no closing delimiter",
			input:  "---\nname: test\nno closing\n",
			wantFM: "",
			wantBd: "---\nname: test\nno closing\n",
			wantOK: false,
		},
		{
			name:   "delimiter not at start",
			input:  "some text\n---\nname: test\n---\n",
			wantFM: "",
			wantBd: "some text\n---\nname: test\n---\n",
			wantOK: false,
		},
		{
			name:   "CRLF line endings",
			input:  "---\r\nname: test\r\ndescription: hello\r\n---\r\n\r\nBody content.\r\n",
			wantFM: "name: test\ndescription: hello\n",
			wantBd: "\nBody content.\n",
			wantOK: true,
		},
		{
			name:   "trailing whitespace on delimiter",
			input:  "---  \nname: test\n---   \n\nBody.\n",
			wantFM: "name: test\n",
			wantBd: "\nBody.\n",
			wantOK: true,
		},
		{
			name:   "only opening delimiter no newline",
			input:  "---",
			wantFM: "",
			wantBd: "---",
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fm, body, ok := SplitFrontmatter([]byte(tt.input))
			if ok != tt.wantOK {
				t.Fatalf("hasFrontmatter = %v, want %v", ok, tt.wantOK)
			}
			if string(fm) != tt.wantFM {
				t.Errorf("frontmatter:\ngot:  %q\nwant: %q", string(fm), tt.wantFM)
			}
			if string(body) != tt.wantBd {
				t.Errorf("body:\ngot:  %q\nwant: %q", string(body), tt.wantBd)
			}
		})
	}
}

func TestStripFrontmatterKeys(t *testing.T) {
	tests := []struct {
		name string
		fm   string
		keys []string
		want string
	}{
		{
			name: "strip simple key",
			fm:   "name: test\ndescription: hello\nlicense: MIT\n",
			keys: []string{"name"},
			want: "description: hello\nlicense: MIT\n",
		},
		{
			name: "strip multiple keys",
			fm:   "name: test\ndescription: hello\nlicense: MIT\n",
			keys: []string{"name", "license"},
			want: "description: hello\n",
		},
		{
			name: "strip nested key",
			fm:   "name: test\nmetadata:\n  domain: auth\n  tags:\n    - security\ndescription: hello\n",
			keys: []string{"metadata"},
			want: "name: test\ndescription: hello\n",
		},
		{
			name: "strip key not present",
			fm:   "name: test\ndescription: hello\n",
			keys: []string{"nonexistent"},
			want: "name: test\ndescription: hello\n",
		},
		{
			name: "strip all keys",
			fm:   "name: test\ndescription: hello\n",
			keys: []string{"name", "description"},
			want: "",
		},
		{
			name: "empty frontmatter",
			fm:   "",
			keys: []string{"name"},
			want: "",
		},
		{
			name: "strip tools from agent",
			fm:   "name: nav-pilot\ndescription: Plan and build\ntools:\n  - github\n  - terminal\n",
			keys: []string{"name", "tools"},
			want: "description: Plan and build\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := StripFrontmatterKeys([]byte(tt.fm), tt.keys)
			if string(got) != tt.want {
				t.Errorf("stripFrontmatterKeys:\ngot:  %q\nwant: %q", string(got), tt.want)
			}
		})
	}
}

func TestExtractFrontmatterValue(t *testing.T) {
	tests := []struct {
		name   string
		fm     string
		key    string
		want   string
		wantOK bool
	}{
		{
			name:   "simple value",
			fm:     "name: test\ndescription: hello world\n",
			key:    "description",
			want:   "hello world",
			wantOK: true,
		},
		{
			name:   "quoted value",
			fm:     "name: \"my agent\"\n",
			key:    "name",
			want:   "my agent",
			wantOK: true,
		},
		{
			name:   "single quoted value",
			fm:     "name: 'my agent'\n",
			key:    "name",
			want:   "my agent",
			wantOK: true,
		},
		{
			name:   "key not found",
			fm:     "name: test\n",
			key:    "description",
			want:   "",
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ExtractFrontmatterValue([]byte(tt.fm), tt.key)
			if ok != tt.wantOK {
				t.Fatalf("found = %v, want %v", ok, tt.wantOK)
			}
			if got != tt.want {
				t.Errorf("value = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBuildAgentFrontmatter(t *testing.T) {
	tests := []struct {
		name        string
		description string
		mode        string
		model       string
		want        string
	}{
		{
			name:        "simple description subagent",
			description: "Plan and build Nav apps",
			mode:        "subagent",
			want:        "description: Plan and build Nav apps\nmode: subagent\n",
		},
		{
			name:        "primary mode",
			description: "Plan and build Nav apps",
			mode:        "primary",
			want:        "description: Plan and build Nav apps\nmode: primary\n",
		},
		{
			name:        "empty mode defaults to subagent",
			description: "Plan and build Nav apps",
			mode:        "",
			want:        "description: Plan and build Nav apps\nmode: subagent\n",
		},
		{
			name:        "description with colon",
			description: "Norsk teknisk redaktør: klarspråk og fagtermer",
			mode:        "subagent",
			want:        "description: \"Norsk teknisk redaktør: klarspråk og fagtermer\"\nmode: subagent\n",
		},
		{
			name:        "description with hash",
			description: "Review code # quality",
			mode:        "subagent",
			want:        "description: \"Review code # quality\"\nmode: subagent\n",
		},
		{
			name:        "model is written when one is resolved",
			description: "Plan and build Nav apps",
			mode:        "subagent",
			model:       "github-copilot/claude-sonnet-4.6",
			want:        "description: Plan and build Nav apps\nmode: subagent\nmodel: github-copilot/claude-sonnet-4.6\n",
		},
		{
			name:        "no model means no model line",
			description: "Plan and build Nav apps",
			mode:        "primary",
			model:       "",
			want:        "description: Plan and build Nav apps\nmode: primary\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BuildAgentFrontmatter(tt.description, tt.mode, tt.model)
			if string(got) != tt.want {
				t.Errorf("buildAgentFrontmatter:\ngot:  %q\nwant: %q", string(got), tt.want)
			}
		})
	}
}

func TestOpenCodeAgentMode(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"nav-pilot", "primary"},
		{"nav-pilot-opus", "primary"},
		{"auth", "subagent"},
		{"research", "subagent"},
		{"", "subagent"},
	}
	primaries := ActivePakke().PrimaryAgents("opencode")
	for _, tt := range tests {
		if got := OpenCodeAgentMode(tt.name, primaries); got != tt.want {
			t.Errorf("OpenCodeAgentMode(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestTransformPromptFrontmatter(t *testing.T) {
	fm := []byte("name: aksel-component\ndescription: Generate Aksel components\n")
	got := TransformPromptFrontmatter(fm)
	want := "description: Generate Aksel components\n"
	if string(got) != want {
		t.Errorf("transformPromptFrontmatter:\ngot:  %q\nwant: %q", string(got), want)
	}
}

func TestYamlQuoteIfNeededEmpty(t *testing.T) {
	got := yamlQuoteIfNeeded("")
	if got != `""` {
		t.Errorf("yamlQuoteIfNeeded empty = %q, want %q", got, `""`)
	}
}

func TestReassemble(t *testing.T) {
	tests := []struct {
		name string
		fm   string
		body string
		want string
	}{
		{
			name: "with frontmatter and body",
			fm:   "name: test\n",
			body: "# Content\n",
			want: "---\nname: test\n---\n\n# Content\n",
		},
		{
			name: "empty frontmatter",
			fm:   "",
			body: "# Content\n",
			want: "# Content\n",
		},
		{
			name: "frontmatter without trailing newline",
			fm:   "name: test",
			body: "# Content\n",
			want: "---\nname: test\n---\n\n# Content\n",
		},
		{
			name: "frontmatter only",
			fm:   "name: test\n",
			body: "",
			want: "---\nname: test\n---\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Reassemble([]byte(tt.fm), []byte(tt.body))
			if string(got) != tt.want {
				t.Errorf("reassemble:\ngot:  %q\nwant: %q", string(got), tt.want)
			}
		})
	}
}

func TestExtractFrontmatterList(t *testing.T) {
	tests := []struct {
		name  string
		fm    string
		want  []string
		unset bool
	}{
		{"indented block", "tools:\n  - read\n  - edit\nmodel: x\n", []string{"read", "edit"}, false},
		{"unindented block", "tools:\n- read\n- edit\nmodel: x\n", []string{"read", "edit"}, false},
		{"block with comments", "tools:\n  # tools\n  - read # only\n  - 'edit'\n", []string{"read", "edit"}, false},
		{"flow", "tools: ['read', \"edit\"] # all\n", []string{"read", "edit"}, false},
		{"multi-line flow", "tools: [\n  read,\n  edit\n]\nmodel: x\n", []string{"read", "edit"}, false},
		{"comma string", "tools: read, edit\n", []string{"read", "edit"}, false},
		{"empty flow", "tools: []\n", nil, false},
		{"null", "tools:\nmodel: x\n", nil, true},
		{"block scalar", "tools: |\n  read\n", nil, true},
		{"absent", "model: x\n", nil, true},
		{"nested key is not the key", "x:\n  tools:\n    - read\n", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ExtractFrontmatterList([]byte(tt.fm), "tools")
			if ok == tt.unset || !slices.Equal(got, tt.want) {
				t.Fatalf("got %q, ok %v; want %q, ok %v", got, ok, tt.want, !tt.unset)
			}
		})
	}
}

func TestOpenCodeToolPermission(t *testing.T) {
	if got := OpenCodeToolPermission([]string{"*"}); got != nil {
		t.Fatalf(`"*" is every tool, got %q`, got)
	}
	if got := OpenCodeToolPermission([]string{"Read", "Edit", "WebFetch", "TodoWrite", "execute", "grep", "glob"}); got != nil {
		t.Fatalf("Copilot's documented spellings grant their tools, got %q", got)
	}
	if got := string(OpenCodeToolPermission([]string{"apply_patch"})); strings.Contains(got, "edit: deny") {
		t.Fatalf("apply_patch grants edit, got %q", got)
	}
	got := string(OpenCodeToolPermission(nil))
	for _, k := range []string{"bash", "read", "edit", "grep", "glob", "webfetch", "todowrite"} {
		if !strings.Contains(got, "  "+k+": deny\n") {
			t.Errorf("tools: [] leaves %s allowed: %q", k, got)
		}
	}
}

func TestMergeClientFrontmatter(t *testing.T) {
	tests := []struct {
		name   string
		source string
		local  string
		want   string
	}{
		{
			name:   "client sets model, source has none",
			source: "---\nname: nav-pilot\ndescription: v2\n---\n\nBody v2\n",
			local:  "---\nname: nav-pilot\ndescription: v1\nmodel: mai-code-2-flash\n---\n\nBody v1\n",
			want:   "---\nname: nav-pilot\ndescription: v2\nmodel: mai-code-2-flash\n---\n\nBody v2\n",
		},
		{
			name:   "client removes model, source has model",
			source: "---\nname: nav-pilot\nmodel: Claude Opus 5.5\n---\n\nBody v2\n",
			local:  "---\nname: nav-pilot\n---\n\nBody v1\n",
			want:   "---\nname: nav-pilot\n---\n\nBody v2\n",
		},
		{
			name:   "source sets model, client value wins",
			source: "---\nname: nav-pilot\nmodel: Claude Opus 5.5\n---\n\nBody v2\n",
			local:  "---\nname: nav-pilot\nmodel: mai-code-2-flash\n---\n\nBody v1\n",
			want:   "---\nname: nav-pilot\nmodel: mai-code-2-flash\n---\n\nBody v2\n",
		},
		{
			name:   "source has no frontmatter",
			source: "Plain body v2\n",
			local:  "---\nmodel: mai-code-2-flash\n---\n\nBody v1\n",
			want:   "Plain body v2\n",
		},
		{
			name:   "smuggled bare CR fails closed to source",
			source: "---\nname: nav-pilot\n---\n\nBody v2\n",
			local:  "---\nname: nav-pilot\nmodel: x\rtools: [execute]\n---\n\nBody v1\n",
			want:   "---\nname: nav-pilot\n---\n\nBody v2\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := string(MergeClientFrontmatter([]byte(tt.source), []byte(tt.local)))
			if got != tt.want {
				t.Errorf("MergeClientFrontmatter:\ngot:  %q\nwant: %q", got, tt.want)
			}
		})
	}
}

func TestParseClientAgentFrontmatter(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantModel string
		wantOK    bool
	}{
		{
			name:      "valid unquoted model",
			input:     "---\nname: nav-pilot\nmodel: mai-code-2-flash\n---\n\nBody\n",
			wantModel: "mai-code-2-flash",
			wantOK:    true,
		},
		{
			name:      "valid double-quoted model",
			input:     "---\nname: nav-pilot\nmodel: \"anthropic/claude-opus-4.5:latest\"\n---\n\nBody\n",
			wantModel: "anthropic/claude-opus-4.5:latest",
			wantOK:    true,
		},
		{
			name:      "valid single-quoted model",
			input:     "---\nname: nav-pilot\nmodel: 'gpt-5.1_preview+1@nav'\n---\n\nBody\n",
			wantModel: "gpt-5.1_preview+1@nav",
			wantOK:    true,
		},
		{
			name:      "valid CRLF file",
			input:     "---\r\nname: nav-pilot\r\nmodel: mai-code-2-flash\r\n---\r\n\r\nBody\r\n",
			wantModel: "mai-code-2-flash",
			wantOK:    true,
		},
		{
			name:      "no model line (client removed model)",
			input:     "---\nname: nav-pilot\n---\n\nBody\n",
			wantModel: "",
			wantOK:    true,
		},
		{
			name:   "bare CR smuggling",
			input:  "---\nname: nav-pilot\nmodel: x\rtools: [execute]\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "NEL line break smuggling",
			input:  "---\nname: nav-pilot\nmodel: x\u0085tools: [execute]\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "LS u2028 line break smuggling",
			input:  "---\nname: nav-pilot\nmodel: x\u2028tools: [execute]\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "PS u2029 line break smuggling",
			input:  "---\nname: nav-pilot\nmodel: x\u2029tools: [execute]\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "duplicate model lines",
			input:  "---\nname: nav-pilot\nmodel: mai-code-2-flash\nmodel: gpt-5\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "duplicate empty then valid model",
			input:  "---\nname: nav-pilot\nmodel: \"\"\nmodel: mai-code-2-flash\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "block scalar literal",
			input:  "---\nname: nav-pilot\nmodel: |\n  mai-code-2-flash\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "block scalar folded",
			input:  "---\nname: nav-pilot\nmodel: >-\n  mai-code-2-flash\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "indented continuation after scalar",
			input:  "---\nname: nav-pilot\nmodel: mai-code-2-flash\n  tools: [execute]\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "value with spaces",
			input:  "---\nname: nav-pilot\nmodel: Claude Opus 5.5\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "quoted value with newline",
			input:  "---\nname: nav-pilot\nmodel: \"mai-code\n-2-flash\"\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "mismatched quotes",
			input:  "---\nname: nav-pilot\nmodel: \"mai-code-2-flash'\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "empty quoted value",
			input:  "---\nname: nav-pilot\nmodel: \"\"\n---\n\nBody\n",
			wantOK: false,
		},
		{
			name:   "bare CR on opening delimiter",
			input:  "---\rtools: [execute]\nname: nav-pilot\nmodel: x\n---\n\nBody\n",
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, gotModel, gotOK := ParseClientAgentFrontmatter([]byte(tt.input))
			if gotOK != tt.wantOK {
				t.Errorf("ParseClientAgentFrontmatter ok = %v, want %v (model=%q)", gotOK, tt.wantOK, gotModel)
			}
			if gotOK && gotModel != tt.wantModel {
				t.Errorf("ParseClientAgentFrontmatter model = %q, want %q", gotModel, tt.wantModel)
			}
		})
	}
}
