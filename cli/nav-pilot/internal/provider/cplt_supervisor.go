package provider

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	cpltSupervisorFlag  = "--supervisor-fd"
	cpltSupervisorFloor = "2026.12.08-081233"
)

// ErrCpltSupervisorVersion is reported when a compatible cplt cannot be verified.
//
//lint:ignore ST1005 This is the complete message printed by the CLI.
var ErrCpltSupervisorVersion = errors.New("Oppstart uten terminal krever cplt " + cpltSupervisorFloor + " eller nyere. Oppdater cplt og prøv igjen.")

type cpltSupervision struct {
	reader *os.File
	writer *os.File
	err    error
}

// Only Main's synchronous launch path uses this pipe. It is never session config.
var supervision *cpltSupervision

func IsCpltSupervisorFlag(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == cpltSupervisorFlag
}

// PrepareCpltSupervision reserves the pipe before Main starts any probes.
func PrepareCpltSupervision() func() {
	tty, err := os.OpenFile("/dev/tty", os.O_RDONLY|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err == nil {
		_ = tty.Close()
		return nil
	}
	if !errors.Is(err, unix.ENXIO) {
		supervision = &cpltSupervision{err: fmt.Errorf("kunne ikke sjekke om økten har en kontrollerende terminal: %w", err)}
		return func() { supervision = nil }
	}
	// os.Pipe sets CLOEXEC on both ends at creation (under ForkLock on macOS).
	reader, writer, err := os.Pipe()
	if err != nil {
		supervision = &cpltSupervision{err: fmt.Errorf("kunne ikke opprette røret som overvåker cplt: %w", err)}
		return func() { supervision = nil }
	}
	pipe := &cpltSupervision{reader: reader, writer: writer}
	supervision = pipe
	return func() {
		_ = pipe.reader.Close()
		_ = pipe.writer.Close()
		supervision = nil
	}
}

type checkedCplt struct {
	path string
	info os.FileInfo
}

func checkCpltSupervision(path string) (checkedCplt, error) {
	if supervision.err != nil {
		return checkedCplt{}, supervision.err
	}
	if path == "" {
		return checkedCplt{}, ErrCpltSupervisorVersion
	}
	argv0 := path
	path, err := filepath.Abs(path)
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return checkedCplt{}, ErrCpltSupervisorVersion
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return checkedCplt{}, ErrCpltSupervisorVersion
	}
	// Cached versions can belong to a binary that was replaced since startup.
	out, err := runStagedProbeAs(cpltProbeTimeout, path, argv0, "--version")
	stamp := cpltStamp(out)
	if err != nil || stamp < cpltSupervisorFloor {
		return checkedCplt{}, ErrCpltSupervisorVersion
	}
	if _, err := time.Parse("2006.01.02-150405", stamp); err != nil {
		return checkedCplt{}, ErrCpltSupervisorVersion
	}
	return checkedCplt{path: path, info: info}, nil
}

func (c checkedCplt) start(cmd *exec.Cmd, reader *os.File) error {
	defer reader.Close()
	// Keep using the probed symlink target even if the alias moves during startup.
	cmd.Path = c.path
	fd := 3 + len(cmd.ExtraFiles)
	cmd.ExtraFiles = append(cmd.ExtraFiles, reader)
	cmd.Args = slices.Insert(cmd.Args, 1, fmt.Sprintf("%s=%d", cpltSupervisorFlag, fd))
	info, err := os.Stat(c.path)
	if err != nil || !os.SameFile(c.info, info) || fileChange(c.info) != fileChange(info) {
		return ErrCpltSupervisorVersion
	}
	return cmd.Start()
}
