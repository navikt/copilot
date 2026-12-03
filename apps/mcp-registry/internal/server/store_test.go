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

func subJSON(name, desc, version string) []byte {
	return []byte(`{"name":"` + name + `","description":"` + desc + `","version":"` + version + `","owner":"team-registry","remotes":[{"type":"streamable-http","url":"https://mcp.example.com/mcp"}]}`)
}

func TestGetDatabaseURL(t *testing.T) {
	t.Run("returns DB_URL when set", func(t *testing.T) {
		t.Setenv("DB_URL", "postgres://localhost/testdb")
		if got := getDatabaseURL(); got != "postgres://localhost/testdb" {
			t.Errorf("expected postgres://localhost/testdb, got %s", got)
		}
	})

	t.Run("empty when DB_URL not set", func(t *testing.T) {
		t.Setenv("DB_URL", "")
		if got := getDatabaseURL(); got != "" {
			t.Errorf("expected empty string, got %s", got)
		}
	})

	t.Run("ignores NAIS_DATABASE env vars", func(t *testing.T) {
		t.Setenv("DB_URL", "")
		t.Setenv("NAIS_DATABASE_MCP_REGISTRY_URL", "postgres://cloudsql/naisdb")
		if got := getDatabaseURL(); got != "" {
			t.Errorf("expected empty string, got %s", got)
		}
	})
}

func TestLoadConfig_DatabaseEnabled(t *testing.T) {
	t.Run("disabled when DB_URL and PGHOST are unset", func(t *testing.T) {
		t.Setenv("DB_URL", "")
		t.Setenv("PGHOST", "")
		if cfg := LoadConfig(); cfg.DatabaseEnabled {
			t.Error("expected DatabaseEnabled to be false")
		}
	})

	t.Run("enabled when DB_URL is set", func(t *testing.T) {
		t.Setenv("DB_URL", "postgres://localhost/testdb")
		t.Setenv("PGHOST", "")
		if cfg := LoadConfig(); !cfg.DatabaseEnabled {
			t.Error("expected DatabaseEnabled to be true")
		}
	})

	t.Run("enabled when PGHOST is set", func(t *testing.T) {
		t.Setenv("DB_URL", "")
		t.Setenv("PGHOST", "127.0.0.1")
		if cfg := LoadConfig(); !cfg.DatabaseEnabled {
			t.Error("expected DatabaseEnabled to be true")
		}
	})
}
