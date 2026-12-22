//go:build !windows

package cli

import (
	"errors"
	"os"
	"syscall"
)

// detachAttr starts the server of -d in a session of its own, so that it
// outlives the terminal that started it.
func detachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// terminate asks the process p to stop, as Ctrl-C would.
func terminate(p *os.Process) error { return p.Signal(syscall.SIGTERM) }

// processAlive reports whether the process pid still exists: one of
// another user too.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
