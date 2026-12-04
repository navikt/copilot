// Package pgtest shares the Postgres test setup rules across gateway packages.
package pgtest

import (
	"os"
	"testing"
)

// URL returns the test DSN. A missing DSN fails required runs and skips local runs.
func URL(t *testing.T) string {
	t.Helper()
	if raw := os.Getenv("FGW_TEST_PG_URL"); raw != "" {
		return raw
	}
	if os.Getenv("CI") != "" || os.Getenv("FGW_REQUIRE_PG") == "1" {
		t.Fatal("FGW_TEST_PG_URL is required in CI or when FGW_REQUIRE_PG=1")
	}
	t.Skip("FGW_TEST_PG_URL not set")
	return ""
}
