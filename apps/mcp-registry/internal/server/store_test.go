package server

import (
	"testing"
	"time"
)

func TestStore_SnapshotPostSubstitutionValidation(t *testing.T) {
	snapshotWithURL := func(url string) []byte {
		return []byte(`{"servers":[{"name":"io.github.navikt/test-mcp","description":"Test MCP server","version":"1.0.0","remotes":[{"type":"streamable-http","url":"` + url + `"}]}]}`)
	}

	tests := []struct {
		name           string
		rawURL         string
		domainInternal string
		domainExternal string
		wantErr        bool
		wantURL        string
	}{
		{
			name:           "(a) template domain_internal with intern.nav.no loads OK",
			rawURL:         "https://mcp.{{domain_internal}}/mcp",
			domainInternal: "intern.nav.no",
			domainExternal: "ekstern.nav.no",
			wantErr:        false,
			wantURL:        "https://mcp.intern.nav.no/mcp",
		},
		{
			name:           "(a) template domain_internal with intern.dev.nav.no loads OK",
			rawURL:         "https://mcp.{{domain_internal}}/mcp",
			domainInternal: "intern.dev.nav.no",
			domainExternal: "ekstern.dev.nav.no",
			wantErr:        false,
			wantURL:        "https://mcp.intern.dev.nav.no/mcp",
		},
		{
			name:           "(b) non-template literal x.intern.nav.no is rejected",
			rawURL:         "https://x.intern.nav.no/mcp",
			domainInternal: "intern.nav.no",
			domainExternal: "ekstern.nav.no",
			wantErr:        true,
		},
		{
			name:           "(c) template with slash in DomainInternal is rejected",
			rawURL:         "https://mcp.{{domain_internal}}/mcp",
			domainInternal: "evil.example.com/x",
			domainExternal: "ekstern.nav.no",
			wantErr:        true,
		},
		{
			name:           "(c) template with spaces in DomainInternal is rejected",
			rawURL:         "https://mcp.{{domain_internal}}/mcp",
			domainInternal: "bad host.nav.no",
			domainExternal: "ekstern.nav.no",
			wantErr:        true,
		},
		{
			name:           "(c) template with scheme in DomainInternal is rejected",
			rawURL:         "https://{{domain_internal}}/mcp",
			domainInternal: "http://evil.example.com",
			domainExternal: "ekstern.nav.no",
			wantErr:        true,
		},
		{
			name:           "(c) template with empty DomainInternal is rejected",
			rawURL:         "https://mcp.{{domain_internal}}/mcp",
			domainInternal: "",
			domainExternal: "ekstern.nav.no",
			wantErr:        true,
		},
		{
			name:           "(d) domain_external resolving to intern.nav.no is rejected",
			rawURL:         "https://mcp.{{domain_external}}/mcp",
			domainInternal: "intern.nav.no",
			domainExternal: "intern.nav.no",
			wantErr:        true,
		},
		{
			name:           "(d) domain_external resolving to intern.dev.nav.no is rejected",
			rawURL:         "https://mcp.{{domain_external}}/mcp",
			domainInternal: "intern.dev.nav.no",
			domainExternal: "x.intern.dev.nav.no",
			wantErr:        true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{
				DomainInternal: tc.domainInternal,
				DomainExternal: tc.domainExternal,
			}
			store := NewStore(cfg, nil)
			servers, err := store.parseSnapshot(snapshotWithURL(tc.rawURL), time.Now())
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error on invalid snapshot, got %d servers", len(servers))
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected snapshot error: %v", err)
			}
			if len(servers) != 1 || len(servers[0].Server.Remotes) != 1 {
				t.Fatalf("unexpected servers shape: %+v", servers)
			}
			if got := servers[0].Server.Remotes[0].URL; got != tc.wantURL {
				t.Errorf("remote URL = %q, want %q", got, tc.wantURL)
			}
		})
	}

}
