package provider

import (
	"errors"
	"fmt"
	"io"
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

// ErrCpltChanged is reported when the probed cplt binary is replaced before it starts.
//
//lint:ignore ST1005 This is the complete message printed by the CLI.
var ErrCpltChanged = errors.New("cplt ble byttet ut under oppstart. Prøv igjen.")

func (c checkedCplt) warning() string {
	if c.skipReason == cpltVersionUnverified {
		return "Nav-pilot kunne ikke bekrefte cplt-versjonen. Prosesser kan fortsette å kjøre etter at nav-pilot avsluttes."
	}
	return "cplt er eldre enn " + cpltSupervisorFloor + ", så kjøring uten terminal er ikke beskyttet mot foreldreløse prosesser. Oppdater med: " + cpltUpgradeHint()
}

type cpltSupervision struct {
	reader *os.File
	writer *os.File
	err    error
	// The first check's answer, keyed by the PATH entry it checked, so one
	// launch probes cplt once.
	checkedFor string
	checked    *checkedCplt
}

// openTTY opens and closes the controlling terminal. A variable so tests can inject an error.
var openTTY = func() error {
	tty, err := os.OpenFile("/dev/tty", os.O_RDONLY|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err == nil {
		_ = tty.Close()
	}
	return err
}

// Only Main's synchronous launch path uses this pipe. It is never session config.
var supervision *cpltSupervision

func IsCpltSupervisorFlag(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == cpltSupervisorFlag
}

// PrepareCpltSupervision reserves the pipe before Main starts any probes.
// cplt accepts the pipe only when ENXIO confirms there is no controlling terminal.
func PrepareCpltSupervision() func() {
	if !errors.Is(openTTY(), unix.ENXIO) {
		return nil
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

type cpltSupervisorSkipReason uint8

const (
	cpltVersionUnverified cpltSupervisorSkipReason = iota
	cpltVersionTooOld
)

// checkedCplt carries a verified binary or, if path is empty, why it cannot be supervised.
type checkedCplt struct {
	path       string
	info       os.FileInfo
	skipReason cpltSupervisorSkipReason
}

func checkCpltSupervision(path string) (checkedCplt, error) {
	if supervision.err != nil {
		return checkedCplt{}, supervision.err
	}
	if supervision.checked != nil && supervision.checkedFor == path {
		return *supervision.checked, nil
	}
	checked := probeCpltSupervision(path)
	supervision.checkedFor, supervision.checked = path, &checked
	return checked, nil
}

func probeCpltSupervision(path string) checkedCplt {
	if path == "" {
		return checkedCplt{}
	}
	argv0 := path
	path, err := filepath.Abs(path)
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return checkedCplt{}
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return checkedCplt{}
	}
	// A version-manager shim picks its cplt by working directory, and the probe
	// cannot run in the untrusted project (#2789), so its answer may not hold for
	// the launch. Only a file named cplt that is not a script is
	// trusted to be cplt itself; anything else launches without the pipe.
	// shortcut: a compiled shim named cplt passes this, revisit if one ships.
	if cpltIsShim(path) {
		return checkedCplt{}
	}
	// Cached versions can belong to a binary that was replaced since startup.
	out, err := runStagedProbeAs(cpltProbeTimeout, path, argv0, "--version")
	if err != nil {
		return checkedCplt{}
	}
	// Share the answer with the staged floor check, so it does not probe again.
	cpltVersionMu.Lock()
	if cpltVersionOut == "" {
		cpltVersionOut = out
	}
	cpltVersionMu.Unlock()
	stamp := cpltStamp(out)
	if _, err := time.Parse("2006.01.02-150405", stamp); err != nil {
		return checkedCplt{}
	}
	if stamp < cpltSupervisorFloor {
		return checkedCplt{skipReason: cpltVersionTooOld}
	}
	return checkedCplt{path: path, info: info}
}

// cpltIsShim reports whether the resolved cplt may be a version-manager shim. A
// variable so tests can launch shell-script stand-ins.
var cpltIsShim = func(resolved string) bool {
	return filepath.Base(resolved) != "cplt" || isScript(resolved)
}

func isScript(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	head := make([]byte, 2)
	_, err = io.ReadFull(f, head)
	return err != nil || string(head) == "#!"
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
		return ErrCpltChanged
	}
	return cmd.Start()
}
