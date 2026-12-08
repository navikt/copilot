package provider

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/navikt/copilot/cli/nav-pilot/internal/testhome"
	"golang.org/x/sys/unix"
)

const supervisorVersion = "cplt 2026.12.08-081233-8c7c175"

func fakeSupervisorCplt(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "cplt")
	if err := testhome.WriteExec(path, "#!/bin/sh\n"+body+"\n"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return path
}

func TestCpltSupervisorFDRemap(t *testing.T) {
	path := fakeSupervisorCplt(t, `test "$1" = --supervisor-fd=4 && : <&4`)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "--", "-p")
	cmd.ExtraFiles = []*os.File{os.Stdin}
	if err := (checkedCplt{path, info}).start(cmd, reader); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("fake cplt did not receive fd 4: %v", err)
	}
}

func TestCpltSupervisorWriterNotInherited(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.run=^TestCpltSupervisorProcess$")
	cmd.Env = append(os.Environ(), "NAV_PILOT_TEST_SUPERVISOR=check-writer", "NAV_PILOT_TEST_BINARY="+bin)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestCpltSupervisorProcess(t *testing.T) {
	switch os.Getenv("NAV_PILOT_TEST_SUPERVISOR") {
	case "check-writer":
		closeSupervision := PrepareCpltSupervision()
		if closeSupervision == nil || supervision.err != nil {
			t.Fatalf("headless supervision unavailable: %+v", supervision)
		}
		defer closeSupervision()
		fd := int(supervision.writer.Fd())
		var stat unix.Stat_t
		if err := unix.Fstat(fd, &stat); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Getenv("NAV_PILOT_TEST_BINARY"), "-test.run=^TestCpltSupervisorProcess$", "--", strconv.Itoa(fd), fmt.Sprint(stat.Dev), fmt.Sprint(stat.Ino))
		cmd.Env = append(os.Environ(), "NAV_PILOT_TEST_SUPERVISOR=unrelated")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	case "unrelated":
		args := os.Args[3:]
		fd, err := strconv.Atoi(args[0])
		if err != nil {
			t.Fatal(err)
		}
		var stat unix.Stat_t
		if unix.Fstat(fd, &stat) == nil && stat.Mode&unix.S_IFMT == unix.S_IFIFO && fmt.Sprint(stat.Dev) == args[1] && fmt.Sprint(stat.Ino) == args[2] {
			t.Fatal("unrelated child inherited the pipe writer")
		}
	}
}

// launchSupervised runs launchViaCplt against a fake cplt and returns the
// arguments it was launched with and what nav-pilot wrote to stderr.
func launchSupervised(t *testing.T, version string, headless bool) (args, stderr string) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "args")
	t.Setenv("CPLT_ARGS", marker)
	fakeSupervisorCplt(t, `if [ "$1" = --version ]; then `+version+`; exit; fi
echo "$@" > "$CPLT_ARGS"
case "$1" in --supervisor-fd=*) fd=${1#*=}; eval ": <&$fd" || exit 9;; esac`)
	if headless {
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		supervision = &cpltSupervision{reader: reader, writer: writer}
		t.Cleanup(func() { supervision = nil; _ = reader.Close(); _ = writer.Close() })
		// cplt reads the pipe until EOF, so no writer may stay open in this process.
		_ = writer.Close()
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	err = launchViaCplt(cpltLaunch{agent: "pi", displayName: "pi"})
	os.Stderr = orig
	_ = w.Close()
	out, _ := io.ReadAll(r)
	if err != nil {
		t.Fatalf("launch failed: %v (stderr %s)", err, out)
	}
	got, readErr := os.ReadFile(marker)
	if readErr != nil {
		t.Fatalf("cplt was not launched: %v", readErr)
	}
	return string(got), string(out)
}

func TestCpltSupervisorNewCpltGetsPipe(t *testing.T) {
	args, stderr := launchSupervised(t, "echo '"+supervisorVersion+"'", true)
	if !strings.HasPrefix(args, "--supervisor-fd=") {
		t.Fatalf("pipe not passed: %q", args)
	}
	if strings.Contains(stderr, cpltSupervisorWarning()) {
		t.Fatalf("unexpected warning: %q", stderr)
	}
}

func TestCpltSupervisorOldCpltWarnsAndLaunches(t *testing.T) {
	for name, answer := range map[string]string{
		"old":        "echo 'cplt 2026.12.08-081232-8c7c175'",
		"unstamped":  "echo 'cplt 0.0.0'",
		"malformed":  "echo 'cplt 2027.13.08-081233-8c7c175'",
		"unreadable": "echo '" + supervisorVersion + "'; exit 1",
	} {
		t.Run(name, func(t *testing.T) {
			args, stderr := launchSupervised(t, answer, true)
			if strings.Contains(args, cpltSupervisorFlag) {
				t.Fatalf("old cplt got the supervisor flag: %q", args)
			}
			if n := strings.Count(stderr, cpltSupervisorWarning()+"\n"); n != 1 {
				t.Fatalf("want the warning once, got %d: %q", n, stderr)
			}
		})
	}
}

func TestCpltSupervisorTTYLaunchUnchanged(t *testing.T) {
	args, stderr := launchSupervised(t, "echo 'cplt 2026.12.08-081232-8c7c175'", false)
	if strings.Contains(args, cpltSupervisorFlag) || strings.Contains(stderr, cpltSupervisorWarning()) {
		t.Fatalf("TTY launch changed: args %q stderr %q", args, stderr)
	}
}
