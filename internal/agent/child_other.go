//go:build unix && !linux

package agent

import (
	"syscall"

	"github.com/assanoff/stend/internal/history"
)

// procAttr puts a child in a process group of its own. Without Pdeathsig
// it outlives an agent that is killed; the next agent stops it.
func procAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// signalGroup sends sig to the processes of the group pgid.
func signalGroup(pgid int, sig syscall.Signal) error {
	return syscall.Kill(-pgid, sig)
}

// ownsGroup tells whether the process group pgid is still that of the
// children of the run r: its leader, which outlives the agent here, still
// runs the command of the run.
func ownsGroup(pgid int, r history.Run) (bool, error) {
	return leaderRuns(pgid, r)
}
