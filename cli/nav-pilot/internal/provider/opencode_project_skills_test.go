package provider

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/artifacts"
)

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	fn()
	os.Stderr = old
	_ = w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

// On a launch the OpenCode project-skill notice comes once per change.
func TestSayOpenCodeProjectSkillsOncePerChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	prev := artifacts.LaunchNotices
	artifacts.LaunchNotices = true
	t.Cleanup(func() { artifacts.LaunchNotices = prev })

	r := artifacts.OpenCodeSyncReport{Skipped: []string{"skills/a/"}, Shadowed: []string{"skills/b/"}}
	out := captureStderr(t, func() { sayOpenCodeProjectSkills(r) })
	if !strings.Contains(out, ": a.") || !strings.Contains(out, ": b.") {
		t.Fatalf("first launch: %q", out)
	}
	if out := captureStderr(t, func() { sayOpenCodeProjectSkills(r) }); out != "" {
		t.Errorf("repeated on an unchanged launch: %q", out)
	}
}
