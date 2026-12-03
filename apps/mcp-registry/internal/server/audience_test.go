package server

import (
	"encoding/json"
	"testing"
)

// TestAudience_ServedUnchanged checks the snapshot serves audience as given
// under _meta."io.github.navikt/registry", and that entries without one have
// no audience key.
func TestAudience_ServedUnchanged(t *testing.T) {
	static := `{"servers":[
		{"name":"io.github.navikt/aud-static","description":"Static with audience","version":"1","audience":{"teams":["team-b","team-a"]},"remotes":[{"type":"streamable-http","url":"https://mcp.example.com/mcp"}]},
		{"name":"io.github.navikt/plain-static","description":"Static without audience","version":"1","tools":["x"],"remotes":[{"type":"streamable-http","url":"https://mcp.example.com/mcp"}]}]}`
	servers := configWithSnapshot(t, []byte(static)).Store.GetServers()
	want := map[string]string{
		"io.github.navikt/aud-static": `{"teams":["team-b","team-a"]}`,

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
		if aud := string(got.Meta["io.github.navikt/registry"]["audience"]); aud != w {
			t.Errorf("%s: served audience %q, want %q", s.Server.Name, aud, w)
		}
	}
	if len(want) != 0 {
		t.Errorf("servers missing from response: %v", want)
	}
}
