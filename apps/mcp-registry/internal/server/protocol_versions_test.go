package server

import (
	"encoding/json"
	"testing"
)

// TestProtocolVersions_ServedUnchanged checks the snapshot serves the list as
// given under _meta."io.github.navikt/registry".
func TestProtocolVersions_ServedUnchanged(t *testing.T) {
	static := `{"servers":[
		{"name":"io.github.navikt/pv-static","description":"Static with versions","version":"1","protocolVersions":["2026-07-28","2025-11-25"],"remotes":[{"type":"streamable-http","url":"https://mcp.example.com/mcp"}]},
		{"name":"io.github.navikt/plain-static","description":"Static without","version":"1","tools":["x"],"remotes":[{"type":"streamable-http","url":"https://mcp.example.com/mcp"}]}]}`
	servers := configWithSnapshot(t, []byte(static)).Store.GetServers()
	want := map[string]string{
		"io.github.navikt/pv-static": `["2026-07-28","2025-11-25"]`,

		"io.github.navikt/plain-static": ``,
	}
	for _, s := range servers {
		w, ok := want[s.Server.Name]
		if !ok {
			continue
		}
		delete(want, s.Server.Name)
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Meta map[string]map[string]json.RawMessage `json:"_meta"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if pv := string(got.Meta["io.github.navikt/registry"]["protocolVersions"]); pv != w {
			t.Errorf("%s: served protocolVersions %q, want %q", s.Server.Name, pv, w)
		}
	}
	if len(want) != 0 {
		t.Errorf("servers missing from response: %v", want)
	}
}
