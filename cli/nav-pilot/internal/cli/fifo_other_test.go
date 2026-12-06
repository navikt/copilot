//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package cli

import "errors"

func mkfifo(string) error { return errors.New("no FIFOs here") }
