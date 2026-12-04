package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func testPostgresURL(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("FGW_TEST_PG_URL")
	if raw == "" {
		if os.Getenv("CI") != "" || os.Getenv("FGW_REQUIRE_PG") == "1" {
			t.Fatal("FGW_TEST_PG_URL is required in CI or when FGW_REQUIRE_PG=1")
		}
		t.Skip("FGW_TEST_PG_URL not set")
	}
	return raw
}

func TestMissingPostgresURLFailsInCI(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestPostgresStore_FromPGEnv$") //nolint:gosec // current test binary, fixed arguments
	cmd.Env = append(cmd.Environ(), "CI=true", "FGW_TEST_PG_URL=", "FGW_REQUIRE_PG=")
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(output), "FGW_TEST_PG_URL is required in CI") {
		t.Fatalf("expected the Postgres test to fail for missing FGW_TEST_PG_URL, got %v", err)
	}
}

// Nais Postgres hands out libpq PG* variables; an empty DATABASE_URL must work from them.
func TestPostgresStore_FromPGEnv(t *testing.T) {
	raw := testPostgresURL(t)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	pw, _ := u.User.Password()
	t.Setenv("PGHOST", u.Hostname())
	t.Setenv("PGPORT", u.Port())
	t.Setenv("PGUSER", u.User.Username())
	t.Setenv("PGPASSWORD", pw)
	t.Setenv("PGDATABASE", u.Path[1:])
	t.Setenv("PGSSLMODE", u.Query().Get("sslmode"))

	ctx := context.Background()
	s, err := newPostgresStore(ctx, "", time.Now, map[string]int{kindSession: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Pool().Config().ConnConfig.DefaultQueryExecMode.String() == "" {
		t.Fatal("exec mode unset")
	}
	const duration = "fleet_gateway_session_postgres_duration_seconds"
	put, pop := labelled(duration, "operation", "put"), labelled(duration, "operation", "pop")
	beforePut, beforePop := put.sampleCount(), pop.sampleCount()
	if err := s.Put(ctx, kindSession, "env-k", []byte("v"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := s.Pop(ctx, kindSession, "env-k"); err != nil || !ok || string(v) != "v" {
		t.Fatalf("pop = %q %v %v", v, ok, err)
	}
	if gotPut, gotPop := put.sampleCount(), pop.sampleCount(); gotPut != beforePut+1 || gotPop != beforePop+1 {
		t.Errorf("Postgres histogram counts put=%d pop=%d, want put=%d pop=%d", gotPut, gotPop, beforePut+1, beforePop+1)
	}
}

func TestPGEnvDSN(t *testing.T) {
	t.Setenv("READWRITE_PGHOST", "db.local")
	t.Setenv("READWRITE_PGUSER", `u'1\x`)
	if got, want := pgEnvDSN("READWRITE_"), `host='db.local' user='u\'1\\x'`; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestCheckPGRuntimeTables_IncludesRevoked(t *testing.T) {
	var queries []string
	if err := checkPGRuntimeTables(context.Background(), func(_ context.Context, q string) error {
		queries = append(queries, q)
		return nil
	}); err != nil {
		t.Fatalf("checkPGRuntimeTables failed: %v", err)
	}
	for _, want := range []string{
		"SELECT 1 FROM items LIMIT 1",
		"SELECT 1 FROM revoked LIMIT 1",
		"SELECT 1 FROM counters LIMIT 1",
	} {
		if !slices.Contains(queries, want) {
			t.Fatalf("missing startup check query %q in %v", want, queries)
		}
	}

	err := checkPGRuntimeTables(context.Background(), func(_ context.Context, q string) error {
		if strings.Contains(q, "revoked") {
			return errors.New("permission denied for table revoked")
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("expected error naming revoked table, got %v", err)
	}
}
