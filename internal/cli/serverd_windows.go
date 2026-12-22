//go:build windows

package cli

import (
	"os"
	"syscall"
)

// detachedProcess is DETACHED_PROCESS: the process has no console.
const detachedProcess = 0x00000008

// detachAttr starts the server of -d without the console of the terminal
// that started it, so that it outlives it.
func detachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess,
	}
}

// terminate stops the process p: Windows has no signal to ask it.
func terminate(p *os.Process) error { return p.Kill() }

// processAlive reports whether the process pid still exists.
func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	_ = p.Release()
	return true
}
