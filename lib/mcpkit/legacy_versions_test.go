package mcpkit

import (
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// Servers read LegacyVersions instead of keeping a copy, so every entry must
// be what the negotiation, the window and the request check act on.
func TestLegacyVersionsDriveNegotiation(t *testing.T) {
	t.Setenv(LegacyUntilEnv, "2999-01-01")
	if len(LegacyVersions) == 0 {
		t.Fatal("LegacyVersions is empty")
	}
	supported := SupportedVersions(time.Now())
	for _, v := range LegacyVersions {
		if got := NegotiateLegacyVersion(v); got != v {
			t.Errorf("NegotiateLegacyVersion(%q) = %q", v, got)
		}
		if !slices.Contains(supported, v) {
			t.Errorf("SupportedVersions lacks %q", v)
		}
		r := httptest.NewRequest("POST", "/mcp", nil)
		r.Header.Set("MCP-Protocol-Version", v)
		if !IsLegacyRequest(r, Envelope{}) {
			t.Errorf("IsLegacyRequest(%q) = false", v)
		}
	}
}
