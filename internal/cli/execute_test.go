package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestHelperExecute is stend itself when runStend starts the test binary:
// it runs the command line after -- through Execute, which exits.
func TestHelperExecute(*testing.T) {
	if os.Getenv("STEND_TEST_EXECUTE") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	// stend server -d starts stend again: this binary as stend, too.
	exe := os.Args[0]
	selfCommand = func() (string, []string, error) {
		return exe, []string{"-test.run=^TestHelperExecute$", "--"}, nil
	}
	os.Args = append([]string{"stend"}, args...)
	Execute()
	os.Exit(0)
}

// result is the end of a process of stend.
type result struct {
	stdout, stderr string
	code           int
}

// runStend runs stend with args in dir, in a process of its own with the
// environment env and PATH: Execute exits.
func runStend(t *testing.T, dir string, env []string,
	args ...string) result {
	t.Helper()
	cmd := exec.Command(os.Args[0],
		append([]string{"-test.run=^TestHelperExecute$", "--"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append([]string{"STEND_TEST_EXECUTE=1",
		"STEND_HOME=" + t.TempDir(), "HOME=" + t.TempDir(),
		"PATH=" + os.Getenv("PATH")}, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		t.Fatal(err)
	}
	return result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

// TestExecute_Exit: stend exits 0 after help and a command that works, 1
// after an error of the command line or of the command, printed on stderr.
func TestExecute_Exit(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{name: "help", args: []string{"--help"}, stdout: "Usage:"},
		{name: "help of a command", args: []string{"up", "--help"},
			stdout: "--fixed-ports"},
		{name: "version", args: []string{"version"}},
		{name: "suite with a suite", args: []string{"suite", "tests/01.s"},
			code: 1, stderr: "suite: too many arguments: tests/01.s: stend " +
				"suite runs every suite of the project, or those of --only " +
				"<suite|file.hurl>; stend run <suite|dir|file.hurl> runs one"},
		{name: "test with two arguments", args: []string{"test", ".", "01.s"},
			code: 1, stderr: "test: too many arguments: 01.s: stend test " +
				"runs every suite"},
		{name: "run with two files", args: []string{"run", "a.hurl",
			"b.hurl"}, code: 1, stderr: "run: too many arguments: b.hurl"},
		{name: "unknown command", args: []string{"nope"}, code: 1,
			stderr: "Unknown command `nope'"},
		{name: "error of the command", args: []string{"config"}, code: 1,
			stderr: "no .stend/stend.yaml here or above"},
		{name: "-C to nowhere", args: []string{"-C", "nowhere", "config"},
			code: 1, stderr: "-C nowhere: no such file or directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := runStend(t, dir, nil, tt.args...)
			if r.code != tt.code || !strings.Contains(r.stdout, tt.stdout) ||
				!strings.Contains(r.stderr, tt.stderr) {
				t.Errorf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s",
					r.code, tt.code, r.stdout, r.stderr)
			}
		})
	}
}

// TestExecute_TooManyArguments: the commands that take no argument refuse
// one before they look for the project, so that `stend down -v b`, typed
// for --name b, does not remove the default stand, nor `stend init b`
// write a project here.
func TestExecute_TooManyArguments(t *testing.T) {
	tests := [][]string{
		{"up", "b"},
		{"down", "-v", "b"},
		{"ps", "b"},
		{"remigrate", "b"},
		{"test", ".", "b"},
		{"check", "b"},
		{"config", "b"},
		{"prune", "-y", "b"},
		{"init", "b"},
	}
	for _, args := range tests {
		t.Run(args[0], func(t *testing.T) {
			dir := t.TempDir()
			r := runStend(t, dir, nil, args...)
			want := args[0] + ": too many arguments: b"
			if r.code != 1 || !strings.Contains(r.stderr, want) {
				t.Errorf("exit %d, want 1 and %q\nstdout:\n%s\nstderr:\n%s",
					r.code, want, r.stdout, r.stderr)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) > 0 {
				t.Errorf("%s wrote %s", args[0], entries[0].Name())
			}
		})
	}
}

// TestExecute_Environment: ${VAR} of the manifest takes the environment
// stend started with, then env_files; the ./.env that every command loads
// is not part of it. -C runs stend in the project from elsewhere.
func TestExecute_Environment(t *testing.T) {
	root := filepath.Join(t.TempDir(), "orders-api")
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": minimal + "env_files: [.env.local]\n" +
			`vars: { a: "${A:-unset}", b: "${B}", c: "${C}" }` + "\n",
		".env":       "A=dotenv\nB=dotenv\nC=dotenv\n",
		".env.local": "B=local\nC=local\n",
	})
	want := map[string]string{"vars.a": "unset", "vars.b": "local",
		"vars.c": "process"}
	for _, dir := range []string{root, filepath.Dir(root)} {
		args := []string{"config"}
		if dir != root {
			args = []string{"-C", "orders-api", "config"}
		}
		r := runStend(t, dir, []string{"C=process"}, args...)
		if r.code != 0 {
			t.Fatalf("%q: exit %d:\n%s", args, r.code, r.stderr)
		}
		got := map[string]string{}
		for line := range strings.Lines(r.stdout) {
			if f := strings.Fields(line); len(f) == 3 {
				got[f[1]] = f[2]
			}
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%q: %s = %q, want %q\n%s", args, k, got[k], v,
					r.stdout)
			}
		}
	}
}

// TestExecute_ExitCode: stend exec exits with the exit code of the command
// it ran, and prints nothing of it. docker is a script that answers for a
// stand that is up.
func TestExecute_ExitCode(t *testing.T) {
	root := filepath.Join(t.TempDir(), "orders-api")
	writeProject(t, root, map[string]string{
		".stend/stend.yaml":  minimal,
		"docker-compose.yml": "services: {}\n",
	})
	bin := t.TempDir()
	writeProject(t, bin, map[string]string{"docker": `#!/bin/sh
case " $* " in
*" exec "*) echo "in app: $*" >&2; exit 3 ;;
*" compose "*" ps "*) echo '{"ID": "a1", "Service": "app", "State": "running"}' ;;
" ps "*) printf 'true\t%s\n' "$STEND_TEST_ROOT" ;;
esac
`})
	if err := os.Chmod(filepath.Join(bin, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := runStend(t, root, []string{"STEND_TEST_ROOT=" + root},
		"exec", "app", "--", "sh", "-c", "exit 3")
	if r.code != 3 {
		t.Fatalf("exit %d, want 3\nstdout:\n%s\nstderr:\n%s", r.code,
			r.stdout, r.stderr)
	}
	if !strings.Contains(r.stderr, "in app: ") ||
		strings.Contains(r.stderr, "exit status") {
		t.Errorf("stderr:\n%s\nwant the command's own output alone",
			r.stderr)
	}
}
