package cli

import (
	"slices"
	"strings"
	"testing"
)

func TestValidateCpltArg(t *testing.T) {
	for _, v := range []string{"--allow-clipboard", "--allow-port=8080", "--preset=permissive"} {
		if err := validateCpltArg(v); err != nil {
			t.Errorf("%q refused: %v", v, err)
		}
	}
	for _, v := range []string{"--", "--agent", "--agent=copilot", "8080", "-d", "--project-dir=/x", "--yes", "--no-audit"} {
		if err := validateCpltArg(v); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}

func TestCpltSupervisorPassthroughRejectedBeforeProbes(t *testing.T) {
	for _, flag := range []string{"--supervisor-fd=3", "--supervisor-fd"} {
		args := []string{"--cplt", flag, "--cplt", flag, "--", "-p", "test"}
		err := runWithStartup(args, func() { t.Fatal("probes ran before rejecting --supervisor-fd") })
		if err == nil || !strings.Contains(err.Error(), "Du kan ikke sette --supervisor-fd med --cplt.") {
			t.Fatalf("%s: %v", flag, err)
		}
	}
}

// A value as its own word gets the "=" hint, not "unknown command".
func TestCpltValueAsSeparateWord(t *testing.T) {
	err := run([]string{"--cplt", "--pass-env", "FOO"})
	if err == nil || !strings.Contains(err.Error(), "--cplt --pass-env=FOO") {
		t.Errorf("err = %v", err)
	}
}

// --allow-clipboard goes first, then each --cplt value in the order given.
func TestResolveCpltFlagsOrder(t *testing.T) {
	t.Parallel()
	r := resolve(&Config{}, CLIOverrides{AllowClipboard: true, CpltArgs: []string{"--allow-port=8080", "--allow-env-files"}})
	want := []string{"--allow-clipboard", "--allow-port=8080", "--allow-env-files"}
	if !slices.Equal(r.CpltFlags, want) {
		t.Errorf("CpltFlags = %q, want %q", r.CpltFlags, want)
	}
}
