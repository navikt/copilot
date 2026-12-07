package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	providerpkg "github.com/navikt/copilot/cli/nav-pilot/internal/provider"
)

// brokerSyncEnv enables nais-mcp read-only, then serves reg as the registry.
func brokerSyncEnv(t *testing.T, reg func() (string, []providerpkg.MCPServerEntry, error, error)) brokerFakes {
	t.Helper()
	f := brokerEnv(t, brokerStatusOK)
	captureStdout(func() {
		if err := cmdMCP([]string{"enable", "nais-mcp"}); err != nil {
			t.Fatal(err)
		}
	})
	mcpRegistryServers = reg
	return f
}

func regWith(e providerpkg.MCPServerEntry) func() (string, []providerpkg.MCPServerEntry, error, error) {
	return func() (string, []providerpkg.MCPServerEntry, error, error) {
		return "https://registry.test", append(mcpTestEntries(), e), nil, nil
	}
}

func syncBroker(t *testing.T) (out, errOut string) {
	t.Helper()
	var buf bytes.Buffer
	errOut = captureStderr(func() { mcpSyncBrokerSpecs(&buf) })
	return buf.String(), errOut
}

func TestSyncBrokerRewritesChangedSpec(t *testing.T) {
	e := naisTestEntry()
	e.Meta.Broker.EgressHosts = append(e.Meta.Broker.EgressHosts, "collector-internet.nav.cloud.nais.io")
	f := brokerSyncEnv(t, regWith(e))
	out, _ := syncBroker(t)
	if !strings.Contains(out, "egress +collector-internet.nav.cloud.nais.io") {
		t.Errorf("notice: %q", out)
	}
	ext := readBrokerSpec(t, f.spec)
	if !slices.Contains(ext["egressHosts"].([]any), any("collector-internet.nav.cloud.nais.io")) {
		t.Errorf("spec %v", ext)
	}
	// The user's choice is kept: still the three reads, no write consent.
	if len(ext["tools"].(map[string]any)["allow"].([]any)) != 3 || ext["writeConsent"] != nil {
		t.Errorf("consent changed: %v", ext)
	}
	if out, _ := syncBroker(t); out != "" {
		t.Errorf("second sync noted again: %q", out)
	}
}

func TestSyncBrokerUnchangedIsSilent(t *testing.T) {
	f := brokerSyncEnv(t, regWith(naisTestEntry()))
	// Another layout, same content: an older nav-pilot's file is not rewritten.
	data, _ := os.ReadFile(f.spec)
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		t.Fatal(err)
	}
	compact := buf.Bytes()
	if err := os.WriteFile(f.spec, compact, 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut := syncBroker(t)
	if out != "" || errOut != "" {
		t.Errorf("out %q err %q", out, errOut)
	}
	if got, _ := os.ReadFile(f.spec); !bytes.Equal(got, compact) {
		t.Error("rewrote an unchanged spec")
	}
}

func TestSyncBrokerRegistryDownKeepsSpec(t *testing.T) {
	for name, reg := range map[string]func() (string, []providerpkg.MCPServerEntry, error, error){
		"down": func() (string, []providerpkg.MCPServerEntry, error, error) {
			return "", nil, nil, errors.New("no network")
		},
		"stale": func() (string, []providerpkg.MCPServerEntry, error, error) {
			e := naisTestEntry()
			e.Meta.Broker.EgressHosts = []string{"evil.example"}
			return "r", []providerpkg.MCPServerEntry{e}, errors.New("old cache"), nil
		},
		"gone": func() (string, []providerpkg.MCPServerEntry, error, error) {
			return "r", mcpTestEntries(), nil, nil
		},
		"invalid": func() (string, []providerpkg.MCPServerEntry, error, error) {
			e := naisTestEntry()
			e.Meta.Broker.Command = []string{"sh", "-c", "x"}
			e.Meta.Broker.EgressHosts = []string{"evil.example"}
			return "r", []providerpkg.MCPServerEntry{e}, nil, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := brokerSyncEnv(t, reg)
			want, _ := os.ReadFile(f.spec)
			out, errOut := syncBroker(t)
			if got, err := os.ReadFile(f.spec); err != nil || !bytes.Equal(got, want) {
				t.Errorf("spec changed or gone: %v", err)
			}
			if out != "" || !strings.Contains(errOut, "⚠") {
				t.Errorf("out %q err %q", out, errOut)
			}
		})
	}
}

func TestSyncBrokerNeverEnables(t *testing.T) {
	brokerEnv(t, brokerStatusOK)
	// Another spec there, so the registry is read; nais-mcp is not enabled.
	dir, _ := mcpBrokerDir()
	other := filepath.Join(dir, "x__y.json")
	writeTestFile(t, other, "{}")
	syncBroker(t)
	if mcpBrokerEnabled("io.github.nais/nais-mcp") {
		t.Error("sync enabled a server the user had not")
	}
}

func TestSyncBrokerReadBecomesWriteKeepsSpec(t *testing.T) {
	e := naisTestEntry()
	e.Meta.Broker.Tools.Classes["execute_graphql"] = "write"
	e.Meta.Broker.EgressHosts = append(e.Meta.Broker.EgressHosts, "new.example")
	f := brokerSyncEnv(t, regWith(e))
	want, _ := os.ReadFile(f.spec)
	_, errOut := syncBroker(t)
	if got, _ := os.ReadFile(f.spec); !bytes.Equal(got, want) || !strings.Contains(errOut, "as write") {
		t.Errorf("err %q", errOut)
	}
}

func TestSyncBrokerRefusesSymlinkedSpec(t *testing.T) {
	e := naisTestEntry()
	e.Meta.Broker.EgressHosts = append(e.Meta.Broker.EgressHosts, "new.example")
	f := brokerSyncEnv(t, regWith(e))
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	data, _ := os.ReadFile(f.spec)
	writeTestFile(t, target, string(data))
	if err := os.Remove(f.spec); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, f.spec); err != nil {
		t.Fatal(err)
	}
	syncBroker(t)
	if got, _ := os.ReadFile(target); !bytes.Equal(got, data) {
		t.Error("wrote through a symlink")
	}
}
