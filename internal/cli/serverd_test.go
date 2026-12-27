//go:build !windows

package cli

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// serverURLRe finds the URL stend server -d and status print.
var serverURLRe = regexp.MustCompile(`running at (http://127\.0\.0\.1:\d+/)`)

// detachedHome returns a home for stend server -d and the environment that
// gives it to stend; the server of -d that the test leaves running is
// killed at its end.
func detachedHome(t *testing.T) (string, []string) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	t.Cleanup(func() {
		if st, err := readState(home); err == nil {
			if p, err := os.FindProcess(st.PID); err == nil {
				_ = p.Kill()
			}
		}
	})
	return home, []string{"STEND_HOME=" + home}
}

// startedURL returns the URL of the server of r, the result of stend
// server -d or restart, and fails the test without it.
func startedURL(t *testing.T, r result) string {
	t.Helper()
	m := serverURLRe.FindStringSubmatch(r.stdout)
	if r.code != 0 || m == nil {
		t.Fatalf("exit %d, want 0 and the address\nstdout:\n%s\nstderr:\n%s",
			r.code, r.stdout, r.stderr)
	}
	return m[1]
}

// healthOf returns the answer of GET /health at url; ok is false when it
// does not answer.
func healthOf(url string) (h serverHealth, ok bool) {
	c := &http.Client{Timeout: time.Second}
	resp, err := c.Get(url + "health")
	if err != nil {
		return h, false
	}
	defer func() { _ = resp.Body.Close() }()
	return h, json.NewDecoder(resp.Body).Decode(&h) == nil
}

// TestServerDetach: stend server -d returns once the server answers and
// prints its address and log; the server outlives it. A second stend
// server finds it: -d says so, in a terminal it is refused. status and
// stop reach it from another directory; after stop it does not answer and
// status exits 1.
func TestServerDetach(t *testing.T) {
	home, env := detachedHome(t)
	dir := t.TempDir()
	r := runStend(t, dir, env, "server", "-d", "--addr", "127.0.0.1:0")
	url := startedURL(t, r)
	logPath := filepath.Join(home, serverLogName)
	if !strings.Contains(r.stdout, "log: "+logPath) {
		t.Errorf("stdout:\n%s\nwant the log %s", r.stdout, logPath)
	}
	st, err := readState(home)
	if err != nil {
		t.Fatal(err)
	}
	if h, ok := healthOf(url); !ok || h.PID != st.PID {
		t.Fatalf("GET /health: %+v %t, want pid %d", h, ok, st.PID)
	}

	again := runStend(t, dir, env, "server", "-d")
	if again.code != 0 ||
		!strings.Contains(again.stdout, "already running at "+url) {
		t.Errorf("a second -d: exit %d\nstdout:\n%s\nstderr:\n%s",
			again.code, again.stdout, again.stderr)
	}
	fg := runStend(t, dir, env, "server", "--addr", "127.0.0.1:0")
	if fg.code != 1 || !strings.Contains(fg.stderr, "already running at "+url) {
		t.Errorf("a second in a terminal: exit %d, want 1\nstderr:\n%s",
			fg.code, fg.stderr)
	}

	elsewhere := t.TempDir()
	status := runStend(t, elsewhere, env, "server", "status")
	if status.code != 0 || !strings.Contains(status.stdout,
		"running at "+url) || strings.Contains(status.stdout, "agent") ||
		!strings.Contains(status.stdout, "log: "+logPath) {
		t.Errorf("status: exit %d\nstdout:\n%s\nstderr:\n%s", status.code,
			status.stdout, status.stderr)
	}
	stop := runStend(t, elsewhere, env, "server", "stop")
	if stop.code != 0 || !strings.Contains(stop.stdout, "stopped") {
		t.Errorf("stop: exit %d\nstdout:\n%s\nstderr:\n%s", stop.code,
			stop.stdout, stop.stderr)
	}
	if _, ok := healthOf(url); ok {
		t.Error("the server answers after stop")
	}
	status = runStend(t, elsewhere, env, "server", "status")
	if status.code != 1 || !strings.Contains(status.stdout, "not running") {
		t.Errorf("status after stop: exit %d, want 1\nstdout:\n%s",
			status.code, status.stdout)
	}
	stop = runStend(t, elsewhere, env, "server", "stop")
	if stop.code != 0 || !strings.Contains(stop.stdout, "not running") {
		t.Errorf("stop of none: exit %d\nstdout:\n%s", stop.code, stop.stdout)
	}
}

// TestServerRestart: restart starts the last server again in the
// background, at its address and with its flags: one that runs, one that
// was stopped and one killed. Without a server before, it is refused.
func TestServerRestart(t *testing.T) {
	home, env := detachedHome(t)
	dir := t.TempDir()
	url := startedURL(t, runStend(t, dir, env, "server", "-d", "--addr",
		"127.0.0.1:0", "--retention", "48h"))
	first, _ := healthOf(url)

	for _, before := range []string{"running", "stopped", "killed"} {
		switch before {
		case "stopped":
			runStend(t, dir, env, "server", "stop")
		case "killed":
			h, _ := healthOf(url)
			if err := syscall.Kill(h.PID, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			for range 100 {
				if _, ok := healthOf(url); !ok {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		r := runStend(t, dir, env, "server", "restart")
		if got := startedURL(t, r); got != url {
			t.Errorf("restart of a server %s: at %s, want %s", before, got,
				url)
		}
		h, ok := healthOf(url)
		if !ok || h.PID == first.PID {
			t.Errorf("after the restart of a server %s: %+v %t, want a new "+
				"process", before, h, ok)
		}
		st, err := readState(home)
		if err != nil || !slices.Contains(st.Args, "48h0m0s") {
			t.Errorf("the server after the restart of one %s: %+v, %v; "+
				"want its flags", before, st, err)
		}
		first = h
	}
	runStend(t, dir, env, "server", "stop")

	_, none := detachedHome(t)
	r := runStend(t, dir, none, "server", "restart")
	if r.code != 1 || !strings.Contains(r.stderr, "no server to restart") {
		t.Errorf("restart of none: exit %d, want 1\nstderr:\n%s", r.code,
			r.stderr)
	}
}

// TestServerRestart_BadState: a server.json that cannot be parsed is the
// error of restart, not a server that was never started.
func TestServerRestart_BadState(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, serverStateName)
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runStend(t, t.TempDir(), []string{"STEND_HOME=" + home}, "server",
		"restart")
	if r.code != 1 || !strings.Contains(r.stderr, "parse "+path+": ") {
		t.Errorf("exit %d, want 1 with the error of %s\nstderr:\n%s", r.code,
			path, r.stderr)
	}
}

// TestServerRestart_Agent: a server that v0.7 started with --agent is
// started again without the flags of the agent, which are no more.
func TestServerRestart_Agent(t *testing.T) {
	home, env := detachedHome(t)
	dir := t.TempDir()
	url := startedURL(t, runStend(t, dir, env, "server", "-d", "--addr",
		"127.0.0.1:0"))
	st, err := readState(home)
	if err != nil {
		t.Fatal(err)
	}
	flags := st.Args
	st.Args = slices.Concat(flags, []string{"--agent", "--workers", "2",
		"--hold-on-failure", "30m0s"})
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(home, serverStateName), data, 0o644)
	if err != nil {
		t.Fatal(err)
	}

	r := runStend(t, dir, env, "server", "restart")
	if got := startedURL(t, r); got != url {
		t.Errorf("restarted at %s, want %s", got, url)
	}
	if st, err = readState(home); err != nil ||
		!slices.Equal(st.Args, flags) {
		t.Errorf("the restarted server: %+v, %v; want the flags %q", st, err,
			flags)
	}
}

// TestServerDetachFails: a server of -d that cannot listen exits, and stend
// server -d exits 1 with the end of its log; flags that are refused are
// refused before anything starts, and the home is not made.
func TestServerDetachFails(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	_, env := detachedHome(t)
	r := runStend(t, t.TempDir(), env, "server", "-d", "--addr",
		ln.Addr().String())
	if r.code != 1 || !strings.Contains(r.stderr, "exited at once") ||
		!strings.Contains(r.stderr, "address already in use") {
		t.Errorf("exit %d, want 1 with the log\nstderr:\n%s", r.code, r.stderr)
	}

	home, env := detachedHome(t)
	r = runStend(t, t.TempDir(), env, "server", "-d", "--addr",
		"0.0.0.0:7070")
	if r.code != 1 || !strings.Contains(r.stderr, "not a loopback address") {
		t.Errorf("exit %d, want 1\nstderr:\n%s", r.code, r.stderr)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("the home is made: %v", err)
	}
}

// TestServerStopForeground: stend server stop stops a server in a terminal
// too, which then exits 0.
func TestServerStopForeground(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperExecute$", "--",
		"server", "--addr", "127.0.0.1:0")
	cmd.Dir = dir
	cmd.Env = []string{"STEND_TEST_EXECUTE=1", "STEND_HOME=" + home,
		"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	go func() { _, _ = io.Copy(io.Discard, stdout) }()
	env := []string{"STEND_HOME=" + home}
	deadline := time.Now().Add(startWait)
	for {
		r := runStend(t, t.TempDir(), env, "server", "status")
		if r.code == 0 {
			if strings.Contains(r.stdout, "log:") {
				t.Errorf("status of a server in a terminal:\n%s\nwant no "+
					"log", r.stdout)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status: %s", r.stdout)
		}
		time.Sleep(pollEvery)
	}
	if r := runStend(t, t.TempDir(), env, "server", "stop"); r.code != 0 {
		t.Fatalf("stop: exit %d\n%s", r.code, r.stderr)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stend server after stop: %v", err)
		}
	case <-time.After(stopWait):
		t.Fatal("stend server did not stop")
	}
}
