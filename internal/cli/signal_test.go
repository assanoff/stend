//go:build !windows

package cli

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestExecute_Terminated: SIGTERM to stend alone stops stend run and stend
// scenario run without a manifest: the hurl in flight is killed, and stend
// exits 1.
func TestExecute_Terminated(t *testing.T) {
	// hurl writes $STARTED and then runs until it is killed.
	bin := fakeBin(t, map[string]string{
		"hurl": "#!/bin/sh\n: >\"$STARTED\"\nexec sleep 60\n",
	})
	tests := []struct {
		name string
		args []string
		file string
		body string
	}{
		{name: "run", args: []string{"run", "a.hurl"}, file: "a.hurl",
			body: "GET http://localhost/\n"},
		{name: "scenario run", args: []string{"scenario", "run", "a.yaml"},
			file: "a.yaml",
			body: "name: a\nsteps:\n  - hurl: GET http://localhost/\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeProject(t, dir, map[string]string{tt.file: tt.body})
			started := dir + "/started"
			cmd := exec.CommandContext(t.Context(), os.Args[0], append(
				[]string{"-test.run=^TestHelperExecute$", "--"}, tt.args...)...)
			cmd.Dir = dir
			cmd.Env = []string{"STEND_TEST_EXECUTE=1", "STARTED=" + started,
				"STEND_HOME=" + t.TempDir(), "HOME=" + t.TempDir(),
				"TMPDIR=" + t.TempDir(),
				"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
			var stderr strings.Builder
			cmd.Stderr = &stderr
			// A hurl left running would hold the pipe of stderr.
			cmd.WaitDelay = 5 * time.Second
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			deadline := time.After(30 * time.Second)
			for !exists(started) {
				select {
				case <-deadline:
					t.Fatalf("hurl did not start\nstderr:\n%s", stderr.String())
				case <-time.After(10 * time.Millisecond):
				}
			}
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			err := cmd.Wait()
			if errors.Is(err, exec.ErrWaitDelay) {
				t.Error("hurl outlived stend")
			}
			if code := cmd.ProcessState.ExitCode(); code != 1 ||
				!strings.Contains(stderr.String(), "interrupted") {
				t.Errorf("exit %d, want 1 and \"interrupted\"\nstderr:\n%s",
					code, stderr.String())
			}
		})
	}
}

// exists tells whether there is a file at path.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
