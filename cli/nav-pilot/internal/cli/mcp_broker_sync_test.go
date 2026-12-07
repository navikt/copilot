package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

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
	msg := map[string]string{"down": "Could not read the MCP registry", "stale": "Could not read the MCP registry", "gone": "is not a brokered server", "invalid": "Kept the broker spec"}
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
			if out != "" || !strings.Contains(errOut, msg[name]) {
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
	if got, _ := os.ReadFile(f.spec); !bytes.Equal(got, want) || !strings.Contains(errOut, "no longer classes execute_graphql (write) as read") {
		t.Errorf("err %q", errOut)
	}
}

// changedNais is the registry entry with one more egress host.
func changedNais() providerpkg.MCPServerEntry {
	e := naisTestEntry()
	e.Meta.Broker.EgressHosts = append(e.Meta.Broker.EgressHosts, "new.example")
	return e
}

func TestSyncBrokerRefusesSymlinkedSpec(t *testing.T) {
	for name, e := range map[string]providerpkg.MCPServerEntry{"changed": changedNais(), "unchanged": naisTestEntry()} {
		t.Run(name, func(t *testing.T) {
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
			out, errOut := syncBroker(t)
			if st, err := os.Lstat(f.spec); err != nil || st.Mode()&os.ModeSymlink == 0 {
				t.Error("the link was replaced")
			}
			if got, _ := os.ReadFile(target); !bytes.Equal(got, data) {
				t.Error("wrote through a symlink")
			}
			if out != "" || !strings.Contains(errOut, "symlink") {
				t.Errorf("out %q err %q", out, errOut)
			}
		})
	}
}

func TestSyncBrokerRefusesSymlinkedDir(t *testing.T) {
	for _, rel := range []string{"cplt", "cplt/mcp"} {
		t.Run(rel, func(t *testing.T) {
			asked := false
			f := brokerSyncEnv(t, func() (string, []providerpkg.MCPServerEntry, error, error) {
				asked = true
				return regWith(changedNais())()
			})
			link := filepath.Join(os.Getenv("HOME"), "xdg", rel)
			elsewhere := filepath.Join(t.TempDir(), "real")
			if err := os.Rename(link, elsewhere); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, link); err != nil {
				t.Fatal(err)
			}
			want, _ := os.ReadFile(f.spec)
			out, errOut := syncBroker(t)
			if got, _ := os.ReadFile(f.spec); !bytes.Equal(got, want) {
				t.Error("wrote into the link's target")
			}
			if asked {
				t.Error("read the registry through a symlinked directory")
			}
			if out != "" || !strings.Contains(errOut, "symlink") {
				t.Errorf("out %q err %q", out, errOut)
			}
		})
	}
}

// A tool already allowed with write consent for another: a read that turns
// into external still needs a yes.
func TestSyncBrokerEscalationWithConsentKeepsSpec(t *testing.T) {
	f := brokerEnv(t, brokerStatusOK)
	captureStdout(func() {
		if err := cmdMCP([]string{"enable", "nais-mcp", "--tools", "execute_graphql,mutate_thing"}); err != nil {
			t.Fatal(err)
		}
	})
	e := naisTestEntry()
	e.Meta.Broker.Tools.Classes["execute_graphql"] = "external"
	mcpRegistryServers = regWith(e)
	want, _ := os.ReadFile(f.spec)
	if readBrokerSpec(t, f.spec)["writeConsent"] != true {
		t.Fatal("setup: no write consent")
	}
	out, errOut := syncBroker(t)
	if got, _ := os.ReadFile(f.spec); !bytes.Equal(got, want) || out != "" || !strings.Contains(errOut, "execute_graphql (external)") {
		t.Errorf("out %q err %q", out, errOut)
	}
}

// A disable that lands while sync waits on the lock: sync does not bring
// the spec back.
func TestSyncBrokerDisabledMeanwhileStaysGone(t *testing.T) {
	f := brokerSyncEnv(t, regWith(changedNais()))
	unlock, err := mcpBrokerLock(false)
	if err != nil {
		t.Fatal(err)
	}
	reached := make(chan struct{})
	var released atomic.Bool
	prev := mcpSyncLockHook
	t.Cleanup(func() { mcpSyncLockHook = prev })
	mcpSyncLockHook = func(at string) {
		switch {
		case at == "before":
			close(reached)
		case !released.Load():
			t.Error("sync went past the lock while it was held")
		}
	}
	done := make(chan string)
	go func() { o, e := syncBroker(t); done <- o + e }()
	<-reached
	if err := os.Remove(f.spec); err != nil {
		t.Fatal(err)
	}
	released.Store(true)
	unlock()
	if out := <-done; out != "" {
		t.Errorf("output %q", out)
	}
	if _, err := os.Lstat(f.spec); err == nil {
		t.Error("sync recreated a disabled spec")
	}
}

func TestMCPReadBrokerSpecRefusesLinkAndFIFO(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	writeTestFile(t, real, "{}")
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := mcpReadBrokerSpec(link); err == nil {
		t.Error("followed a symlink")
	}
	fifo := filepath.Join(dir, "fifo.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := mcpReadBrokerSpec(fifo); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("read a FIFO")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked on a FIFO")
	}
}

// A control sequence from the registry never reaches the terminal raw.
func TestSyncBrokerNoticeIsSanitised(t *testing.T) {
	e := naisTestEntry()
	e.Meta.Broker.EgressHosts = append(e.Meta.Broker.EgressHosts, "x\x1b[2K\rforged.example")
	brokerSyncEnv(t, regWith(e))
	out, _ := syncBroker(t)
	if strings.ContainsAny(out, "\x1b\r") || out == "" {
		t.Errorf("notice %q", out)
	}
}

// An old spec that allows a write without consent is never given consent.
func TestSyncBrokerWriteWithoutConsentKeepsSpec(t *testing.T) {
	f := brokerEnv(t, brokerStatusOK)
	captureStdout(func() {
		if err := cmdMCP([]string{"enable", "nais-mcp", "--tools", "mutate_thing"}); err != nil {
			t.Fatal(err)
		}
	})
	data, _ := os.ReadFile(f.spec)
	data = bytes.Replace(data, []byte(`"writeConsent": true`), []byte(`"writeConsent": false`), 1)
	writeTestFile(t, f.spec, string(data))
	mcpRegistryServers = regWith(changedNais())
	out, errOut := syncBroker(t)
	if got, _ := os.ReadFile(f.spec); !bytes.Equal(got, data) || out != "" || !strings.Contains(errOut, "without your consent") {
		t.Errorf("out %q err %q", out, errOut)
	}
}
