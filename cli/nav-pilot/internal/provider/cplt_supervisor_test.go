package provider

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

func TestCpltSupervisorVersionFailsClosed(t *testing.T) {
	for name, answer := range map[string]string{
		"old":        "echo 'cplt 2026.12.08-081232-8c7c175'",
		"unstamped":  "echo 'cplt 0.0.0'",
		"malformed":  "echo 'cplt 2027.13.08-081233-8c7c175'",
		"unreadable": "echo '" + supervisorVersion + "'; exit 1",
	} {
		t.Run(name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "launched")
			t.Setenv("CPLT_LAUNCHED", marker)
			fakeSupervisorCplt(t, `if [ "$1" = --version ]; then `+answer+`; exit; fi
: > "$CPLT_LAUNCHED"`)
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			supervision = &cpltSupervision{reader: reader, writer: writer}
			t.Cleanup(func() { supervision = nil; _ = reader.Close(); _ = writer.Close() })
			err = launchViaCplt(cpltLaunch{agent: "pi", displayName: "pi"})
			if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
				t.Fatalf("cplt was launched despite the failed version check (%v)", statErr)
			}
			if err == nil || err.Error() != "Oppstart uten terminal krever cplt 2026.12.08-081233 eller nyere. Oppdater cplt og prøv igjen." {
				t.Fatalf("wrong version error: %v", err)
			}
		})
	}
}
