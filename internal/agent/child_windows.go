//go:build windows

package agent

import (
	"os"
	"syscall"

	"github.com/assanoff/stend/internal/history"
)

// procAttr leaves a child as it is: Windows has no process groups to
// signal.
func procAttr() *syscall.SysProcAttr {
	return nil
}

// signalGroup stops the child pgid: Windows cannot ask it to stop, so any
// signal kills it, without the processes it started.
func signalGroup(pgid int, _ syscall.Signal) error {
	p, err := os.FindProcess(pgid)
	if err != nil {
		return err
	}
	return p.Kill()
}

// ownsGroup tells that no group is the run's: the agent cannot tell a
// child of a run that is left over from another process.
func ownsGroup(int, history.Run) (bool, error) {
	return false, nil
}
