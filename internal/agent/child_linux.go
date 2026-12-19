//go:build linux

package agent

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/assanoff/stend/internal/history"
)

// procAttr puts a child in a process group of its own and kills it when
// the agent dies: SIGKILL, so that its run is left running and ends
// interrupted, as a run whose agent went away does.
func procAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

// signalGroup sends sig to the processes of the group pgid.
func signalGroup(pgid int, sig syscall.Signal) error {
	return syscall.Kill(-pgid, sig)
}

// ownsGroup tells whether the process group pgid is still that of the
// children of the run r: one of its processes carries the mark of r in its
// environment. The leader of the group is gone after the agent died
// (Pdeathsig), what it started may not be.
func ownsGroup(pgid int, r history.Run) (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	mark := []byte(runVar + "=" + r.ID)
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		stat, err := os.ReadFile(filepath.Join(dir, "stat"))
		if err != nil { // gone
			continue
		}
		if g, ok := statGroup(stat); !ok || g != pgid {
			continue
		}
		// Unreadable when it is another user's: not a child of the agent.
		env, err := os.ReadFile(filepath.Join(dir, "environ"))
		if err != nil {
			continue
		}
		for kv := range bytes.SplitSeq(env, []byte{0}) {
			if bytes.Equal(kv, mark) {
				return true, nil
			}
		}
	}
	return false, nil
}

// statGroup returns the process group of a process from its /proc/<pid>/
// stat: the fifth field. The second, the name of the command in
// parentheses, may hold spaces and parentheses itself.
func statGroup(stat []byte) (int, bool) {
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(string(stat[i+1:])) // state, ppid, pgrp, ...
	if len(f) < 3 {
		return 0, false
	}
	g, err := strconv.Atoi(f[2])
	return g, err == nil
}
