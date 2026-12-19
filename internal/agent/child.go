package agent

// The children of the agent: stend up and stend suite --run, each in a
// process group of its own, so that a signal reaches what they start too
// (docker compose, hurl), and a Ctrl-C in the terminal of the server does
// not. On Linux a child dies with the agent (Pdeathsig, child_linux.go);
// elsewhere it outlives an agent that is killed, and the next agent stops
// it.
//
// The agent records the process group of a child on its run (pgid). An
// agent that starts after another went away stops the groups left on the
// runs of that agent (Orphans), but only a group that is still the run's:
// a process group id is a pid, which the system gives to another process
// once the group is gone. Each child carries the id of its run in its
// environment (runVar), and every process it starts inherits it: on Linux
// a group is the run's when one of its processes carries that mark
// (child_linux.go); elsewhere, where the leader of the group outlives the
// agent, when the leader still runs the command of the run (leaderRuns).

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/assanoff/stend/internal/history"
)

// runVar is the variable of the environment of a child of the agent that
// holds the id of the run it works for.
const runVar = "STEND_AGENT_RUN"

// child is a process the agent runs for a run, stend up or stend suite,
// in a process group of its own with its output on the log of the run.
type child struct {
	cmd    *exec.Cmd
	exited chan struct{} // closed once it has exited and is waited for

	mu sync.Mutex
	// done tells that it has exited and is waited for: its group may be
	// gone, and its id another's.
	done   bool
	killAt time.Time   // when it gets SIGKILL after a SIGTERM; zero before
	kill   *time.Timer // sends that SIGKILL
}

// startChild starts exe with args and the environment env, its output on
// out, in a process group of its own. On Linux the thread that calls it
// must stay until the child has exited (see Agent.runChild).
func startChild(exe string, args, env []string, out *os.File) (*child,
	error) {
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = procAttr()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &child{cmd: cmd, exited: make(chan struct{})}
	go c.wait()
	return c, nil
}

// pgid returns the process group of the child: its pid, as it leads it.
func (c *child) pgid() int {
	return c.cmd.Process.Pid
}

// state returns how the child ended, once it has exited.
func (c *child) state() *os.ProcessState {
	return c.cmd.ProcessState
}

// wait waits for the child to exit.
func (c *child) wait() {
	_ = c.cmd.Wait() // its end is in cmd.ProcessState
	c.mu.Lock()
	c.done = true
	if c.kill != nil {
		c.kill.Stop()
	}
	c.mu.Unlock()
	close(c.exited)
}

// stop asks the child to stop: SIGTERM to its group now, SIGKILL when it
// has not exited after grace. A later stop with a shorter grace brings the
// SIGKILL forward; a child that has exited gets nothing.
func (c *child) stop(grace time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return
	}
	at := time.Now().Add(grace)
	switch {
	case c.kill == nil:
		_ = signalGroup(c.pgid(), syscall.SIGTERM)
		c.kill = time.AfterFunc(grace, c.killGroup)
	case at.Before(c.killAt):
		c.kill.Reset(grace)
	default:
		return
	}
	c.killAt = at
}

// killGroup sends SIGKILL to the group of the child, unless it has exited:
// only while it has not been waited for is its group surely its own.
func (c *child) killGroup() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.done {
		_ = signalGroup(c.pgid(), syscall.SIGKILL)
	}
}

// exitText says how the child that ended in ps ended: "exited with status
// 2", or "ended (signal: killed)".
func exitText(ps *os.ProcessState) string {
	if code := ps.ExitCode(); code >= 0 {
		return fmt.Sprintf("exited with status %d", code)
	}
	return fmt.Sprintf("ended (%s)", ps)
}

// upArgs are the arguments of the child that brings up the stand of the
// run r: stend -C <dir> up [--name N], with the defaults of stend up.
func upArgs(r history.Run) []string {
	return withName([]string{"-C", r.Dir, "up"}, r.Name)
}

// suiteArgs are the arguments of the child that runs the suites of the run
// r into it: stend -C <dir> suite --run <id> --report [--name N].
func suiteArgs(r history.Run) []string {
	return withName([]string{"-C", r.Dir, "suite", "--run", r.ID,
		"--report"}, r.Name)
}

// withName adds --name of the copy name to args, when there is one.
func withName(args []string, name string) []string {
	if name == "" {
		return args
	}
	return append(args, "--name", name)
}

// childEnv returns the environment of a child of the run id: base without
// STEND_HISTORY and STEND_MANIFEST, which would change what it does, with
// STEND_HOME set to home and the mark of the run.
func childEnv(base []string, home, id string) []string {
	env := slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "STEND_HISTORY", "STEND_MANIFEST", "STEND_HOME", runVar:
			return true
		}
		return false
	})
	return append(env, "STEND_HOME="+home, runVar+"="+id)
}

// leaderRuns tells whether the process pgid still lives, leads its process
// group and runs a child of the run r, as ps shows it: its command line
// ends with the arguments of stend up or stend suite of r. A process that
// is gone is not.
func leaderRuns(pgid int, r history.Run) (bool, error) {
	out, err := exec.Command("ps", "-ww", "-o", "pgid=", "-o", "args=",
		"-p", strconv.Itoa(pgid)).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(out) == 0 { // no such process
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("ps: %w", err)
	}
	group, cmd, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	if group != strconv.Itoa(pgid) {
		return false, nil
	}
	cmd = strings.TrimSpace(cmd)
	for _, args := range [][]string{upArgs(r), suiteArgs(r)} {
		if strings.HasSuffix(cmd, " "+strings.Join(args, " ")) {
			return true, nil
		}
	}
	return false, nil
}
