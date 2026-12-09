package e2e

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/navikt/copilot/cli/nav-pilot/internal/testhome"
	"golang.org/x/sys/unix"
)

func TestCpltSupervisorEOFOnDeath(t *testing.T) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDONLY|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err == nil {
		_ = tty.Close()
	} else if !errors.Is(err, unix.ENXIO) {
		t.Skipf("cannot verify absence of a controlling terminal: %v", err)
	}
	bin := binary(t)
	e := newEnv(t)
	src := e.pakke("plattform", "grillmester")
	repo := e.consumer("repo")
	fakeDir := filepath.Join(e.root, "fake")
	if err := os.Mkdir(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for name, script := range map[string]string{
		"copilot": "echo 'GitHub Copilot CLI 1.0.95'",
		"cplt": `for arg do last=$arg; done
if [ "$last" = --version ]; then echo 'cplt 2026.12.08-081233-8c7c175'; exit; fi
case "$1" in --supervisor-fd=*)
  NAV_PILOT_TEST_CPLT_FD=${1#*=} exec "$NAV_PILOT_TEST_BINARY" -test.run=^TestCpltSupervisorReader$
esac
printf '%s\n' 'cplt started without a supervisor fd' >&2
exit 1`,
	} {
		var err error
		if name == "cplt" {
			err = linkFakeCplt(fakeDir, "#!/bin/sh\n"+script+"\n")
		} else {
			err = testhome.WriteExec(filepath.Join(fakeDir, name), "#!/bin/sh\n"+script+"\n")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if out, code := e.run(repo, "install", "plattform", "--source", src, "--repo", "--yes"); code != 0 {
		t.Fatalf("install: %d\n%s", code, out)
	}
	if out, code := e.run(repo, "--source", src, "--client", "copilot", "--no-auto-launch", "--", "-p", "hei"); code != 1 ||
		!strings.Contains(out, "auto_launch = false") || strings.Contains(out, "supervisor-fd") {
		t.Fatalf("no-launch replay: %d\n%s", code, out)
	}
	cmd := exec.Command(bin, "--source", src, "--client", "copilot", "--", "-p", "hei")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "NO_COLOR=1", "DO_NOT_TRACK=1", "NAV_PILOT_TEST_BINARY="+self)
	for k, v := range e.commandEnv() {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	cmd.Stdout, cmd.Stderr = writer, writer
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if t.Failed() {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	_ = writer.Close()
	if err := reader.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	scan := bufio.NewScanner(reader)
	for scan.Scan() && strings.TrimSpace(scan.Text()) != "READY" {
		t.Log(scan.Text())
	}
	if strings.TrimSpace(scan.Text()) != "READY" {
		t.Fatalf("fake cplt did not see an open pipe: %v", scan.Err())
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if !scan.Scan() || scan.Text() != "EOF" {
		t.Fatalf("fake cplt did not see EOF after nav-pilot died: %q (%v)", scan.Text(), scan.Err())
	}
}

func TestCpltSupervisorReaderRejectsControllingTerminal(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("cannot allocate a controlling terminal: %v", err)
	}
	defer master.Close()
	name, err := ptsName(master)
	if err != nil {
		t.Fatal(err)
	}
	tty, err := os.OpenFile(name, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "-test.run=^TestCpltSupervisorReader$")
	cmd.Stdin = tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	cmd.ExtraFiles = []*os.File{reader}
	cmd.Env = append(os.Environ(), "NAV_PILOT_TEST_CPLT_FD=3")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || strings.Contains(string(out), "READY") ||
		!strings.Contains(string(out), "cannot verify absence of a controlling terminal: <nil>") {
		t.Fatalf("fake cplt must reject a controlling terminal before READY: %v\n%s", err, out)
	}
}

func TestCpltSupervisorReader(t *testing.T) {
	value := os.Getenv("NAV_PILOT_TEST_CPLT_FD")
	if value == "" {
		return
	}
	tty, ttyErr := os.OpenFile("/dev/tty", os.O_RDONLY|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if ttyErr == nil {
		_ = tty.Close()
	}
	if !fakeCpltAcceptsSupervisor(ttyErr) {
		t.Fatalf("cannot verify absence of a controlling terminal: %v", ttyErr)
	}
	fd, err := strconv.Atoi(value)
	if err != nil {
		t.Fatal(err)
	}
	var data [1]byte
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	if n, err := unix.Read(fd, data[:]); !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("read before parent death = %d, %v; want EAGAIN", n, err)
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		t.Fatal(err)
	}
	fmt.Println("READY")
	if n, err := unix.Read(fd, data[:]); n != 0 || err != nil {
		t.Fatalf("read after parent death = %d, %v; want EOF", n, err)
	}
	fmt.Println("EOF")
}

// cplt's src/supervisor.rs accepts only ENXIO as proof there is no controlling terminal.
func fakeCpltAcceptsSupervisor(ttyErr error) bool {
	return errors.Is(ttyErr, unix.ENXIO)
}

func TestFakeCpltSupervisorRequiresENXIO(t *testing.T) {
	for _, errno := range []unix.Errno{unix.ENXIO, unix.ENOENT, unix.ENODEV, unix.EACCES} {
		err := &os.PathError{Op: "open", Path: "/dev/tty", Err: errno}
		if want := errno == unix.ENXIO; fakeCpltAcceptsSupervisor(err) != want {
			t.Errorf("fake cplt accepts %v: want %t", errno, want)
		}
	}
	if fakeCpltAcceptsSupervisor(nil) {
		t.Fatal("fake cplt accepted a controlling terminal")
	}
}
