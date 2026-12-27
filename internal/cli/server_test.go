package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestServerCommand_Refused: stend server refuses an address that is not
// a loopback one, from the flag and from STEND_SERVER_ADDR, an argument
// and a negative retention, before it opens the history.
func TestServerCommand_Refused(t *testing.T) {
	tests := []struct {
		name   string
		env    []string
		args   []string
		stderr string
	}{
		{name: "flag", args: []string{"--addr", "0.0.0.0:7070"},
			stderr: "listen on 0.0.0.0:7070: not a loopback address"},
		{name: "environment", env: []string{"STEND_SERVER_ADDR=:7070"},
			stderr: "listen on :7070: not a loopback address"},
		{name: "argument", args: []string{"now"},
			stderr: "server: too many arguments: now"},
		{name: "retention", args: []string{"--retention", "-1h"},
			stderr: "retention -1h0m0s: want 0 or more"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "home")
			env := append([]string{"STEND_HOME=" + home}, tt.env...)
			r := runStend(t, t.TempDir(), env,
				append([]string{"server"}, tt.args...)...)
			if r.code != 1 || !strings.Contains(r.stderr, tt.stderr) {
				t.Errorf("exit %d, want 1 with %q\nstdout:\n%s\nstderr:\n%s",
					r.code, tt.stderr, r.stdout, r.stderr)
			}
			if _, err := os.Stat(home); !os.IsNotExist(err) {
				t.Errorf("the home is made: %v", err)
			}
		})
	}
}

// TestServerCommand: stend server listens on the address of --addr with
// the history of STEND_HOME, made absolute, answers /health and stops
// on SIGTERM with exit 0.
func TestServerCommand(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperExecute$", "--",
		"server", "--addr", "127.0.0.1:0")
	cmd.Dir = dir
	cmd.Env = []string{"STEND_TEST_EXECUTE=1", "STEND_HOME=home",
		"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()

	var started struct{ URL, Home string }
	lines := bufio.NewScanner(stdout)
	for lines.Scan() {
		var l struct{ Msg, URL, Home string }
		if json.Unmarshal(lines.Bytes(), &l) == nil &&
			l.Msg == "stend server listening" {
			started.URL, started.Home = l.URL, l.Home
			break
		}
	}
	if started.URL == "" {
		t.Fatalf("no line of the start: %v\nstderr:\n%s", lines.Err(),
			stderr.String())
	}
	go func() { _, _ = io.Copy(io.Discard, stdout) }()
	if want := filepath.Join(dir, "home"); started.Home != want {
		t.Errorf("home %s, want %s", started.Home, want)
	}

	resp, err := http.Get(started.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	want := fmt.Sprintf(`{"pid":%d}`, cmd.Process.Pid)
	if string(body) != want {
		t.Errorf("GET /health: %s %s, want %s", resp.Status, body, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "home", "stend.db")); err != nil {
		t.Errorf("the history: %v", err)
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stend server after SIGTERM: %v\nstderr:\n%s", err,
				stderr.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("stend server did not stop on SIGTERM")
	}
}
