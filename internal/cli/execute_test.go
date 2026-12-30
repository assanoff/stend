package cli

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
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
		"TMPDIR=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}, env...)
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

func TestExecute_CoverageOpenMissingReport(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "custom-coverage")
	r := runStend(t, dir, []string{"PATH=" + t.TempDir()},
		"coverage", "open", "--out", out)
	want := "coverage report not found: " + filepath.Join(out, "index.html") +
		" (run `stend coverage report` first)"
	if r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, want) {
		t.Errorf("exit %d, want 1; stdout %q, want empty; stderr %q, want %q",
			r.code, r.stdout, r.stderr, want)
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

// TestExecute_TooManyArgumentsClient: so do the commands that take a set number
// of them. `stend db truncate a b`, typed for a,b, emptied a alone and said
// nothing.
func TestExecute_TooManyArgumentsClient(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			_, _ = w.Write([]byte("{}"))
		}))
	defer srv.Close()
	const row = `{"table":"a"}`
	for _, tt := range []struct {
		command string
		args    []string // the ones it takes
	}{
		{"serve", nil},
		{"version", nil},
		{"db query", []string{"SELECT"}},
		{"db exec", []string{"DELETE"}},
		{"db truncate", []string{"a"}},
		{"db insert", []string{row}},
		{"db update", []string{row}},
		{"mocks list", nil},
		{"mocks load", []string{"mocks.yaml"}},
		{"mocks reset", nil},
		{"publish", []string{"-e", "x", "-k", "k", "-p", "{}"}},
		{"scenario run", []string{"a.json"}},
		{"scenario compile", []string{"a.json"}},
		{"scenario import", []string{"a.hurl"}},
		{"report open", nil},
		{"coverage report", nil},
		{"coverage open", nil},
	} {
		t.Run(tt.command, func(t *testing.T) {
			args := slices.Concat(strings.Fields(tt.command), tt.args, []string{"b"})
			r := runStend(t, t.TempDir(), []string{"STEND_URL=" + srv.URL}, args...)
			want := tt.command + ": too many arguments: b"
			if r.code != 1 || !strings.Contains(r.stderr, want) {
				t.Errorf("exit %d, want 1 and %q\nstdout:\n%s\nstderr:\n%s",
					r.code, want, r.stdout, r.stderr)
			}
		})
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("stend got %d requests, want none", n)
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

// TestExecute_ServicePort: the STEND_PORT that Kubernetes gives the pods
// beside a Service named stend is no port: stend starts without it, in the
// directory of -C, and says so. Any other value that is no number is an error.
func TestExecute_ServicePort(t *testing.T) {
	root := filepath.Join(t.TempDir(), "orders-api")
	writeProject(t, root, map[string]string{".stend/stend.yaml": minimal})
	args := []string{"-C", "orders-api", "config"}

	r := runStend(t, filepath.Dir(root),
		[]string{"STEND_PORT=tcp://10.0.0.1:8081"}, args...)
	const want = "[WARN] STEND_PORT=tcp://10.0.0.1:8081 is not used: " +
		"Kubernetes sets it for a Service named stend"
	if r.code != 0 || !strings.HasPrefix(r.stderr, want) ||
		strings.Count(r.stderr, "[WARN]") != 1 {
		t.Errorf("exit %d, want 0 and %q\nstderr:\n%s", r.code, want, r.stderr)
	}

	r = runStend(t, root, []string{"STEND_PORT=http"}, "version")
	if r.code != 1 || !strings.Contains(r.stderr, "--port") {
		t.Errorf("exit %d, want 1 and an error of --port\nstderr:\n%s",
			r.code, r.stderr)
	}
}

// TestExecute_ServeHost: stend serve follows STEND_HOST, and --host before it.
// No machine has the addresses, which are for documentation (RFC 5737), so the
// port of the mocks, the first one, cannot be opened: the command says where it
// would listen and ends. The API has the same address (TestServer_Host).
func TestExecute_ServeHost(t *testing.T) {
	env := []string{"STEND_HOST=192.0.2.1"}
	for _, tt := range []struct {
		name, host string
		args       []string
	}{
		{"variable", "192.0.2.1", nil},
		{"flag", "192.0.2.2", []string{"--host", "192.0.2.2"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := runStend(t, t.TempDir(), env,
				append([]string{"serve", "--port", "18081"}, tt.args...)...)
			want := "open the port of the mocks: listen tcp " + tt.host + ":8080: "
			if r.code != 1 || !strings.Contains(r.stderr, want) {
				t.Errorf("exit %d, want 1 and %q on stderr\nstderr:\n%s",
					r.code, want, r.stderr)
			}
		})
	}
}

// TestExecute_SuiteURL: the suites of a project with a manifest run in its
// stand, so --url is an error before anything runs, also with STEND_URL of the
// same value, and STEND_URL alone, which the client commands take, is a
// warning. docker is a script that knows no stand.
func TestExecute_SuiteURL(t *testing.T) {
	root := filepath.Join(t.TempDir(), "orders-api")
	writeProject(t, root, map[string]string{
		".stend/stend.yaml":     minimal,
		"docker-compose.yml":    "services: {}\n",
		"tests/01.s/01.a.hurl":  "GET http://localhost:1/\nHTTP 200\n",
		"tests/01.s/suite.conf": "before = none\n",
	})
	bin := t.TempDir()
	writeProject(t, bin, map[string]string{
		"docker": "#!/bin/sh\necho called >>\"$0.log\"\n"})
	docker := filepath.Join(bin, "docker")
	if err := os.Chmod(docker, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	const (
		url     = "http://localhost:1"
		refused = "--url " + url + ": the suites of a project with " +
			".stend/stend.yaml run in its stand; STEND_MANIFEST=0 tests the " +
			"stend at --url"
		warning = "[WARN] STEND_URL=" + url + " is not used"
		notUp   = "is not up: stend up starts it"
	)
	env := []string{"STEND_URL=" + url}
	tests := []struct {
		name   string
		env    []string
		args   []string
		stderr string
		warned bool
		docker bool // stend looked for the stand
	}{
		{name: "flag", args: []string{"suite", "--url", url},
			stderr: refused},
		{name: "flag and variable", env: env,
			args: []string{"suite", "--url", url}, stderr: refused},
		{name: "variable", env: env, args: []string{"suite"}, stderr: notUp,
			warned: true, docker: true},
		{name: "neither", args: []string{"suite"}, stderr: notUp,
			docker: true},
		{name: "flag of test", args: []string{"test", "--url", url},
			stderr: "unknown flag `url'"},
		{name: "variable of test", env: env,
			args: []string{"test", "--parallel", "9"}, stderr: "--parallel 9",
			warned: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := docker + ".log"
			if err := os.RemoveAll(log); err != nil {
				t.Fatal(err)
			}
			r := runStend(t, root, tt.env, tt.args...)
			if r.code != 1 || !strings.Contains(r.stderr, tt.stderr) {
				t.Errorf("exit %d, want 1 and %q\nstderr:\n%s", r.code,
					tt.stderr, r.stderr)
			}
			warnings := 0
			if tt.warned {
				warnings = 1
			}
			if n := strings.Count(r.stderr, warning); n != warnings {
				t.Errorf("%d warnings, want %d\nstderr:\n%s", n, warnings,
					r.stderr)
			}
			if _, err := os.Stat(log); (err == nil) != tt.docker {
				t.Errorf("docker ran: %v, want %v", err == nil, tt.docker)
			}
		})
	}
}
