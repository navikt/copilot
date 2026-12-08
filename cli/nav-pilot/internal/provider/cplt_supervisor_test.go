package provider

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/testhome"
	"golang.org/x/sys/unix"
)

const supervisorVersion = "cplt 2026.12.08-081233-8c7c175"
const wantUnverifiedSupervisorWarning = "Nav-pilot kunne ikke bekrefte cplt-versjonen. Prosesser kan fortsette å kjøre etter at nav-pilot avsluttes.\n"

func fakeSupervisorCplt(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "cplt")
	if err := testhome.WriteExec(path, "#!/bin/sh\n"+body+"\n"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	// The stand-ins are shell scripts; TestCpltSupervisorShimNotTrusted covers the real check.
	prevShim := cpltIsShim
	cpltIsShim = func(string) bool { return false }
	cpltVersionMu.Lock()
	prevOut := cpltVersionOut
	cpltVersionOut = ""
	cpltVersionMu.Unlock()
	t.Cleanup(func() {
		cpltIsShim = prevShim
		cpltVersionMu.Lock()
		cpltVersionOut = prevOut
		cpltVersionMu.Unlock()
	})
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
	if err := (checkedCplt{path: path, info: info}).start(cmd, reader); err != nil {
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
		openTTY = func() error { return unix.ENXIO }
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

// captureLaunchStderr runs launchViaCplt with os.Stderr redirected to w.
func captureLaunchStderr(t *testing.T, w, r *os.File) ([]byte, error) {
	t.Helper()
	orig := os.Stderr
	os.Stderr = w
	err := func() error {
		defer func() { os.Stderr = orig }()
		return launchViaCplt(cpltLaunch{agent: "pi", displayName: "pi", projectDir: t.TempDir()})
	}()
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return out, err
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
	out, err := runSupervisorLaunch(t, headless)
	if err != nil {
		t.Fatalf("launch failed: %v (stderr %s)", err, out)
	}
	got, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("cplt was not launched: %v", err)
	}
	return string(got), string(out)
}

func runSupervisorLaunch(t *testing.T, headless bool) ([]byte, error) {
	t.Helper()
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
	defer r.Close()
	return captureLaunchStderr(t, w, r)
}

func TestRunSupervisorLaunchClosesStderrPipe(t *testing.T) {
	fakeSupervisorCplt(t, "exit 0")
	// A GC cycle could close a leaked reader before /dev/fd is inspected.
	previous := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(previous)
	if _, err := runSupervisorLaunch(t, false); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runSupervisorLaunch(t, false); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("open descriptors before launch: %d, after: %d", len(before), len(after))
	}
}

func TestCpltSupervisorWithoutCplt(t *testing.T) {
	previous := cpltVersionOut
	cpltVersionOut = ""
	t.Cleanup(func() { cpltVersionOut = previous })
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	marker := filepath.Join(dir, "version-probed")
	t.Setenv("CPLT_TEST_PROBE", marker)
	if err := testhome.WriteExec(filepath.Join(dir, "copilot"), `#!/bin/sh
if [ "$1" = --version ]; then
    : > "$CPLT_TEST_PROBE"
    echo 'GitHub Copilot CLI 1.0.81'
fi`); err != nil {
		t.Fatal(err)
	}
	stderr, err := runSupervisorLaunch(t, true)
	if err == nil || !strings.Contains(err.Error(), "cplt not found in PATH") || len(stderr) != 0 {
		t.Errorf("want only the missing-cplt error, got %v (stderr %q)", err, stderr)
	}
	for _, cached := range []string{"", supervisorVersion} {
		cpltVersionOut = cached
		if err := checkCpltFloor(); err == nil || !strings.Contains(err.Error(), "cplt not found in PATH") || strings.Contains(err.Error(), minStagedCpltStamp) {
			t.Errorf("want a missing-cplt error without the version floor, got %v (cache %q)", err, cached)
		}
		if supervision.checked != nil {
			t.Fatal("floor check tried to check supervision without cplt")
		}
		if cpltVersionOut != cached {
			t.Errorf("cplt version cache changed to %q without cplt", cpltVersionOut)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("plain copilot was probed: %v", err)
	}
}

func TestCpltSupervisorSymlinks(t *testing.T) {
	for _, tc := range []struct {
		entry, target string
		wantFD        bool
	}{
		{entry: "copilot", target: "cplt", wantFD: true},
		{entry: "cplt", target: "mise"},
	} {
		t.Run(tc.entry+"-to-"+tc.target, func(t *testing.T) {
			previous := cpltVersionOut
			cpltVersionOut = ""
			t.Cleanup(func() { cpltVersionOut = previous })
			bin, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			contents, err := os.ReadFile(bin)
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), tc.target)
			if err := os.WriteFile(target, contents, 0o755); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := os.Symlink(target, filepath.Join(dir, tc.entry)); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			t.Setenv("NAV_PILOT_TEST_SUPERVISOR_BINARY", "1")
			stderr, err := runSupervisorLaunch(t, true)
			if err != nil {
				t.Fatalf("launch failed: %v (stderr %s)", err, stderr)
			}
			want := "supervisor fd open\n"
			if !tc.wantFD {
				want = wantUnverifiedSupervisorWarning
			}
			if string(stderr) != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

// runSupervisorTestBinary makes a copy of the test executable stand in for cplt.
func runSupervisorTestBinary() int {
	if len(os.Args) < 2 {
		return 1
	}
	if os.Args[1] == "--version" {
		fmt.Println(supervisorVersion)
		return 0
	}
	if value, ok := strings.CutPrefix(os.Args[1], "--supervisor-fd="); ok {
		fd, err := strconv.Atoi(value)
		var stat unix.Stat_t
		if err != nil || unix.Fstat(fd, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFIFO {
			return 1
		}
		fmt.Fprintln(os.Stderr, "supervisor fd open")
	}
	return 0
}

func TestCpltSupervisorNewCpltGetsPipe(t *testing.T) {
	args, stderr := launchSupervised(t, "echo '"+supervisorVersion+"'", true)
	if !strings.HasPrefix(args, "--supervisor-fd=") {
		t.Fatalf("pipe not passed: %q", args)
	}
	if strings.Contains(stderr, "foreldreløse prosesser") {
		t.Fatalf("unexpected warning: %q", stderr)
	}
}

func TestCpltSupervisorWarnsAndLaunchesWithoutPipe(t *testing.T) {
	for _, tc := range []struct{ name, answer, want string }{
		{"old", "echo 'cplt 2026.12.08-081232-8c7c175'", "cplt er eldre enn 2026.12.08-081233, så kjøring uten terminal er ikke beskyttet mot foreldreløse prosesser. Oppdater med: "},
		{"unstamped", "echo 'cplt 0.0.0'", wantUnverifiedSupervisorWarning},
		{"invalid old date", "echo 'cplt 2026.11.31-081233-8c7c175'", wantUnverifiedSupervisorWarning},
		{"failed", "echo '" + supervisorVersion + "'; exit 1", wantUnverifiedSupervisorWarning},
		{"timed out", "exec /bin/sleep 30", wantUnverifiedSupervisorWarning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "timed out" {
				t.Cleanup(StubCpltVersion(supervisorVersion))
			}
			args, stderr := launchSupervised(t, tc.answer, true)
			if strings.Contains(args, cpltSupervisorFlag) {
				t.Fatalf("cplt got the supervisor flag: %q", args)
			}
			want := tc.want
			if tc.name == "old" {
				want += cpltUpgradeHint() + "\n"
			}
			if stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

func TestCpltSupervisorTTYLaunchUnchanged(t *testing.T) {
	args, stderr := launchSupervised(t, "echo 'cplt 0.0.0'", false)
	if strings.Contains(args, cpltSupervisorFlag) || strings.Contains(stderr, "foreldreløse prosesser") {
		t.Fatalf("TTY launch changed: args %q stderr %q", args, stderr)
	}
}

func TestCpltSupervisorChangedBinaryStops(t *testing.T) {
	path := fakeSupervisorCplt(t, "exit 0")
	other := fakeSupervisorCplt(t, "exit 0")
	info, err := os.Stat(other)
	if err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	cmd := exec.Command(path)
	if err := (checkedCplt{path: path, info: info}).start(cmd, reader); !errors.Is(err, ErrCpltChanged) || cmd.Process != nil {
		t.Fatalf("start = %v, process %v; want ErrCpltChanged and no process", err, cmd.Process)
	}
}

func TestCpltSupervisionErrorStopsLaunch(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "launched")
	t.Setenv("CPLT_LAUNCHED", marker)
	fakeSupervisorCplt(t, `: > "$CPLT_LAUNCHED"`)
	want := errors.New("pipe failed")
	supervision = &cpltSupervision{err: want}
	t.Cleanup(func() { supervision = nil })
	if err := launchViaCplt(cpltLaunch{agent: "pi", displayName: "pi"}); !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("cplt launched despite the supervision error (%v)", err)
	}
}

func TestCpltSupervisionRequiresENXIO(t *testing.T) {
	for _, tc := range []struct {
		name     string
		errno    error
		wantPipe bool
	}{
		{"ENXIO", unix.ENXIO, true},
		{"EACCES", unix.EACCES, false},
		{"ENOENT", unix.ENOENT, false},
		{"ENODEV", unix.ENODEV, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := openTTY
			openTTY = func() error { return &os.PathError{Op: "open", Path: "/dev/tty", Err: tc.errno} }
			t.Cleanup(func() { openTTY = prev })
			closeSupervision := PrepareCpltSupervision()
			if closeSupervision != nil {
				t.Cleanup(closeSupervision)
			}
			args, stderr := launchSupervised(t, "echo '"+supervisorVersion+"'", false)
			if (closeSupervision != nil) != tc.wantPipe || strings.Contains(args, cpltSupervisorFlag) != tc.wantPipe {
				t.Fatalf("want pipe %t, got cleanup=%t and args %q", tc.wantPipe, closeSupervision != nil, args)
			}
			if strings.Contains(stderr, "foreldreløse prosesser") {
				t.Fatalf("unexpected warning: %q", stderr)
			}
		})
	}
}

func TestCpltSupervisorProbesOncePerLaunch(t *testing.T) {
	count := filepath.Join(t.TempDir(), "probes")
	t.Setenv("CPLT_PROBES", count)
	for _, version := range []string{"cplt 2026.12.08-081232-8c7c175", supervisorVersion} {
		_ = os.Remove(count)
		fakeSupervisorCplt(t, `if [ "$1" = --version ]; then echo x >> "$CPLT_PROBES"; echo '`+version+`'; exit; fi`)
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_ = writer.Close()
		supervision = &cpltSupervision{reader: reader, writer: writer}
		if err := checkCpltFloor(); err != nil {
			t.Fatal(err)
		}
		if err := launchViaCplt(cpltLaunch{agent: "pi", displayName: "pi"}); err != nil {
			t.Fatal(err)
		}
		supervision = nil
		_ = reader.Close()
		data, _ := os.ReadFile(count)
		if n := strings.Count(string(data), "x"); n != 1 {
			t.Fatalf("%s: cplt --version ran %d times, want 1", version, n)
		}
	}
}

func TestCpltFloorRunsWithSupervisor(t *testing.T) {
	fakeSupervisorCplt(t, `echo '`+supervisorVersion+`'`)
	supervision = &cpltSupervision{}
	t.Cleanup(func() { supervision = nil })
	prev := probeCpltVersion
	t.Cleanup(func() { probeCpltVersion = prev })
	probeCpltVersion = func() (string, error) { return "cplt 2026.01.01-000000-8c7c175\n", nil }
	if err := checkCpltFloor(); err == nil || !strings.Contains(err.Error(), "older than") {
		t.Fatalf("floor check skipped: %v", err)
	}
}

func TestCpltSupervisorShimNotTrusted(t *testing.T) {
	// A directory-dependent shim: new cplt in the probe's temp dir, old in the project.
	shim := cpltIsShim
	path := fakeSupervisorCplt(t, `if [ "$1" = --version ]; then echo '`+supervisorVersion+`'; fi`)
	cpltIsShim = shim
	got, err := checkCpltSupervisionFresh(path)
	if err != nil || got.path != "" {
		t.Fatalf("script shim trusted: %+v %v", got, err)
	}
}

func checkCpltSupervisionFresh(path string) (checkedCplt, error) {
	supervision = &cpltSupervision{}
	defer func() { supervision = nil }()
	return checkCpltSupervision(path)
}

func TestCpltSupervisorOverwrittenInPlaceStops(t *testing.T) {
	path := fakeSupervisorCplt(t, "exit 0")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A rewrite in the same filesystem clock tick can leave ctime unchanged.
	deadline := time.Now().Add(time.Second)
	for {
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		current, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fileChange(current) != fileChange(info) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("overwriting the fake cplt did not change ctime")
		}
		time.Sleep(time.Millisecond)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	cmd := exec.Command(path)
	if err := (checkedCplt{path: path, info: info}).start(cmd, reader); !errors.Is(err, ErrCpltChanged) || cmd.Process != nil {
		if cmd.Process != nil {
			_ = cmd.Wait()
		}
		t.Fatalf("start = %v, process %v; want ErrCpltChanged and no process", err, cmd.Process)
	}
}
