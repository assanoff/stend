package compose

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/hurl"
)

// sidecarRunning answers the ps of the sidecar with a running container and
// every other command with r.
func sidecarRunning(r reply) func(line string) reply {
	return func(line string) reply {
		if strings.HasPrefix(line, "compose ps ") {
			return reply{stdout: psLines("running", "healthy", "stend")}
		}
		return r
	}
}

// sidecarExited answers the ps of the sidecar with an exited container.
func sidecarExited(line string) reply {
	if strings.HasPrefix(line, "compose ps ") {
		return reply{stdout: psLines("exited", "", "stend")}
	}
	return reply{}
}

func TestNewHurl(t *testing.T) {
	env := driverStand(t.TempDir())
	a, b := NewHurl(&Driver{}, env), NewHurl(&Driver{}, env)
	if !strings.HasPrefix(a.dir, hurlDir+"/") || a.dir == b.dir {
		t.Errorf("directories %q and %q: want two under %s", a.dir, b.dir,
			hurlDir)
	}
	if a.workDir != "/opt/stend" {
		t.Errorf("workDir = %q", a.workDir)
	}
}

func TestHurl_Path(t *testing.T) {
	root := t.TempDir()
	env := driverStand(root)
	env.Manifest.Dir = "e2e"
	dir := filepath.Join(root, "e2e")
	writeFile(t, filepath.Join(dir, "tests", "01.s", "01.a.hurl"), "")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	h := NewHurl(&Driver{}, env)

	tests := []struct {
		name, path, want, err string
	}{
		{name: "file in dir",
			path: filepath.Join(dir, "tests", "01.s", "01.a.hurl"),
			want: "tests/01.s/01.a.hurl"},
		{name: "relative to the working directory",
			path: filepath.Join("tests", "01.s", "vars.env"),
			want: "tests/01.s/vars.env"},
		{name: "through a symbolic link",
			path: filepath.Join(link, "e2e", "tests", "01.s", "01.a.hurl"),
			want: "tests/01.s/01.a.hurl"},
		{name: "mocks", path: filepath.Join(dir, "mocks", "mocks.yml"),
			want: "mocks/mocks.yml"},
		{name: "dir itself", path: dir,
			err: dir + " is not in tests/, mocks/ or scenarios/ of " + dir},
		{name: "in dir, but not mounted",
			path: filepath.Join(dir, "env", "local.env"),
			err: "env/local.env is not in tests/, mocks/ or scenarios/ of " +
				dir + ", the dir of the manifest: the sidecar sees only " +
				"the files there"},
		{name: "outside dir", path: filepath.Join(root, "a.hurl"),
			err: filepath.Join(root, "a.hurl") + " is not in " + dir +
				", the dir of the manifest"},
		{name: "above dir", path: filepath.Join("..", "a.hurl"),
			err: "is not in " + dir},
	}
	t.Chdir(dir)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := h.Path(tt.path)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("Path = %q, %v; want error %q", got, err, tt.err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("Path = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestHurl_Run(t *testing.T) {
	env := driverStand(t.TempDir())
	s := &script{answer: sidecarRunning(reply{stdout: "out\n",
		stderr: "error: assert\n", code: 4})}
	h := NewHurl(&Driver{Runner: s.run}, env)
	var stdout, stderr bytes.Buffer
	code, _, err := h.Run(t.Context(), hurl.RemoteRun{Args: []string{
		"--test", "tests/01.s/01.a.hurl"}, Stdout: &stdout, Stderr: &stderr})
	if err != nil || code != 4 {
		t.Fatalf("Run = %d, %v; want 4, nil", code, err)
	}
	if stdout.String() != "out\n" || stderr.String() != "error: assert\n" {
		t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
	if _, _, err := h.Run(t.Context(), hurl.RemoteRun{
		Args: []string{"b.hurl"}}); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"compose ps --all --format json stend",
		"exec id-stend sh -c " + h.runScript(1) +
			" hurl --test tests/01.s/01.a.hurl",
		"exec id-stend sh -c " + h.runScript(2) + " hurl b.hurl",
	}
	if got := s.lines(); !slices.Equal(got, want) {
		t.Errorf("commands:\n got %q\nwant %q", got, want)
	}
	args := s.calls[1].cmd.Args
	if i := slices.Index(args, "sh"); i < 0 || args[i+2] != h.runScript(1) {
		t.Errorf("the script is not one argument: %q", args)
	}
	wantScript := "mkdir -p " + h.dir + " && echo $$ >" + h.dir +
		"/1.pid || exit 126\n[ -e " + h.dir + "/1.stop ] && exit 130\n" +
		"cd /opt/stend || exit 126\nexec hurl \"$@\""
	if h.runScript(1) != wantScript {
		t.Errorf("script:\n got %q\nwant %q", h.runScript(1), wantScript)
	}
}

func TestHurl_Run_Fails(t *testing.T) {
	tests := []struct {
		name    string
		answer  func(line string) reply
		code    int
		is      error
		want    string
		noExec  bool
		service string
	}{
		{
			name: "sidecar not running", answer: sidecarExited,
			code: -1, is: environ.ErrNotRunning, noExec: true,
			want: "stend of the stand stend-orders-api is not running",
		},
		{
			name: "no hurl in the sidecar", code: 127,
			answer: sidecarRunning(reply{code: 127}),
			want: "hurl could not start in stend of the stand stend-orders-api " +
				"(exit status 127): the sidecar needs an image of stend",
		},
		{
			name: "no shell in the sidecar", code: 126,
			answer: sidecarRunning(reply{code: 126}),
			want:   "hurl could not start in stend of the stand stend-orders-api",
		},
		{
			name: "no docker", code: -1, is: ErrNoDocker,
			answer: func(string) reply {
				return reply{code: -1, err: exec.ErrNotFound}
			},
			want: "docker compose ps: docker not found", noExec: true,
		},
		{
			name: "another sidecar service", service: "mocks", code: -1,
			answer: sidecarExited, is: environ.ErrNotRunning,
			want: "mocks of the stand stend-orders-api is not running",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := driverStand(t.TempDir())
			if tt.service != "" {
				env.Manifest.Stend.Service = tt.service
			}
			s := &script{answer: tt.answer}
			h := NewHurl(&Driver{Runner: s.run}, env)
			code, _, err := h.Run(t.Context(), hurl.RemoteRun{
				Args: []string{"a.hurl"}})
			if code != tt.code || err == nil ||
				!strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Run = %d, %v; want %d, %q", code, err, tt.code,
					tt.want)
			}
			if tt.is != nil && !errors.Is(err, tt.is) {
				t.Errorf("error %v is not %v", err, tt.is)
			}
			for _, line := range s.lines() {
				if tt.noExec && strings.HasPrefix(line, "exec ") {
					t.Errorf("exec ran: %q", line)
				}
			}
		})
	}
}

// blockingRun returns a Runner that answers with s, except that the exec of
// a run of hurl waits for the end of its context, as docker exec of
// a long test; started is closed when it does.
func blockingRun(s *script, started chan struct{}) Runner {
	var once sync.Once
	return func(ctx context.Context, c Cmd) (int, error) {
		code, err := s.run(ctx, c)
		if line, _ := commandLine(c.Args); strings.Contains(line,
			"exec hurl") {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return -1, ctx.Err()
		}
		return code, err
	}
}

func TestHurl_Run_Cancel(t *testing.T) {
	tests := []struct {
		name   string
		answer func(line string) reply
		want   string // the error; empty is context.Canceled
		gone   bool   // the sidecar is gone when the stop comes
	}{
		{
			name:   "stopped",
			answer: sidecarRunning(reply{}),
		},
		{
			name: "not stopped",
			answer: func(line string) reply {
				if strings.Contains(line, "kill") {
					return reply{code: 1, stderr: "touch: Read-only file system\n"}
				}
				return sidecarRunning(reply{})(line)
			},
			want: "stop hurl in stend of the stand stend-orders-api: exit status 1: " +
				"touch: Read-only file system",
		},
		{
			name:   "sidecar gone",
			answer: goneAfterRun(),
			gone:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := driverStand(t.TempDir())
			s := &script{answer: tt.answer}
			started := make(chan struct{})
			h := NewHurl(&Driver{Runner: blockingRun(s, started)}, env)
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				<-started
				cancel()
			}()
			code, _, err := h.Run(ctx, hurl.RemoteRun{Args: []string{"a.hurl"}})
			if code != -1 {
				t.Errorf("code = %d, want -1", code)
			}
			switch {
			case tt.want == "" && !errors.Is(err, context.Canceled):
				t.Fatalf("err = %v, want context.Canceled", err)
			case tt.want != "" && (err == nil ||
				!strings.Contains(err.Error(), tt.want)):
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			want := []string{
				"compose ps --all --format json stend",
				"exec id-stend sh -c " + h.runScript(1) + " hurl a.hurl",
				"exec id-stend sh -c " + h.stopScript(1),
			}
			if tt.gone {
				// the refusal of the stop makes the driver ask again
				want = append(want, "compose ps --all --format json stend")
			}
			if got := s.lines(); !slices.Equal(got, want) {
				t.Errorf("commands:\n got %q\nwant %q", got, want)
			}
		})
	}
}

// TestHurl_Run_EndsWithContext: a run whose exec returns as its context
// ends, with exit code 0, is stopped as one that the end of its context
// interrupts: the hurl it started may still run in the sidecar.
func TestHurl_Run_EndsWithContext(t *testing.T) {
	for range 50 {
		env := driverStand(t.TempDir())
		s := &script{answer: sidecarRunning(reply{})}
		ctx, cancel := context.WithCancel(context.Background())
		run := func(ctx context.Context, c Cmd) (int, error) {
			code, err := s.run(ctx, c)
			if line, _ := commandLine(c.Args); strings.Contains(line,
				"exec hurl") {
				cancel()
				return 0, nil
			}
			return code, err
		}
		h := NewHurl(&Driver{Runner: run}, env)
		code, _, err := h.Run(ctx, hurl.RemoteRun{Args: []string{"a.hurl"}})
		if code != -1 || !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %d, %v; want -1, context.Canceled", code, err)
		}
		want := []string{
			"compose ps --all --format json stend",
			"exec id-stend sh -c " + h.runScript(1) + " hurl a.hurl",
			"exec id-stend sh -c " + h.stopScript(1),
		}
		if got := s.lines(); !slices.Equal(got, want) {
			t.Fatalf("commands:\n got %q\nwant %q", got, want)
		}
	}
}

// goneAfterRun answers the first ps of the sidecar with a running
// container and the next ones with an exited one; docker exec refuses the
// stop, as the container has stopped by then.
func goneAfterRun() func(line string) reply {
	var mu sync.Mutex
	runs := 0
	return func(line string) reply {
		if strings.HasPrefix(line, "exec ") && strings.Contains(line, "kill") {
			return refusal("container id-stend0123 is not running")
		}
		if !strings.HasPrefix(line, "compose ps ") {
			return reply{}
		}
		mu.Lock()
		defer mu.Unlock()
		runs++
		if runs == 1 {
			return reply{stdout: psLines("running", "", "stend")}
		}
		return reply{stdout: psLines("exited", "", "stend")}
	}
}

// fakeHurl puts a hurl on PATH that writes its working directory and
// arguments into out, and report.json where they ask for it, then sleeps with
// FAKE_HURL_SLEEP=1 or exits with FAKE_HURL_CODE.
func fakeHurl(t *testing.T, out string) {
	t.Helper()
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "hurl"), "#!/bin/sh\n"+
		"pwd >"+out+"/pwd\nprintf '%s\\n' \"$@\" >"+out+"/args\n"+
		"[ \"$1\" = --report-html ] && echo out && printf '[]' "+
		">\"$2/report.json\"\n"+
		"[ \"$FAKE_HURL_SLEEP\" = 1 ] && exec sleep 30\n"+
		"exit \"${FAKE_HURL_CODE:-0}\"\n")
	if err := os.Chmod(filepath.Join(bin, "hurl"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// shell runs a script of h with sh on this machine and returns its exit
// code.
func shell(t *testing.T, script string, args ...string) int {
	t.Helper()
	cmd := exec.Command("sh", append([]string{"-c", script, "hurl"},
		args...)...)
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.ExitCode()
	}
	t.Fatal(err)
	return -1
}

// TestHurl_Scripts runs the scripts of a run and of its stop with sh on this
// machine, as the sidecar runs them.
func TestHurl_Scripts(t *testing.T) {
	out := t.TempDir()
	fakeHurl(t, out)
	h := &Hurl{dir: filepath.Join(t.TempDir(), "run"), workDir: t.TempDir()}

	t.Run("run", func(t *testing.T) {
		t.Setenv("FAKE_HURL_CODE", "4")
		if code := shell(t, h.runScript(1), "--test", "a b.hurl"); code != 4 {
			t.Fatalf("exit code %d, want 4", code)
		}
		if got := string(mustRead(t, filepath.Join(out, "args"))); got !=
			"--test\na b.hurl\n" {
			t.Errorf("args %q", got)
		}
		if got := strings.TrimSpace(string(mustRead(t,
			filepath.Join(out, "pwd")))); got != h.workDir {
			t.Errorf("working directory %q, want %q", got, h.workDir)
		}
		pid := strings.TrimSpace(string(mustRead(t, h.file(1, "pid"))))
		if _, err := strconv.Atoi(pid); err != nil {
			t.Errorf("pid file holds %q", pid)
		}
	})

	t.Run("run with a report", func(t *testing.T) {
		t.Setenv("FAKE_HURL_CODE", "4")
		var stdout, stderr bytes.Buffer
		cmd := exec.Command("sh", append([]string{"-c", h.reportScript(4),
			"hurl"}, hurl.ReportArgs(h.report(4))...)...)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); cmd.ProcessState.ExitCode() != 4 {
			t.Fatalf("run = %v, want the exit code 4 of hurl", err)
		}
		if stdout.String() != "[]" || stderr.String() != "out\n" {
			t.Errorf("stdout %q, stderr %q; want report.json, and what hurl "+
				"writes", stdout.String(), stderr.String())
		}
	})

	t.Run("stop before the run", func(t *testing.T) {
		if err := os.Remove(filepath.Join(out, "args")); err != nil &&
			!errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if code := shell(t, h.stopScript(2)); code != 0 {
			t.Fatalf("stop: exit code %d", code)
		}
		if code := shell(t, h.runScript(2), "a.hurl"); code != 130 {
			t.Fatalf("run after its stop: exit code %d, want 130", code)
		}
		if _, err := os.Stat(filepath.Join(out, "args")); err == nil {
			t.Errorf("hurl ran after its stop")
		}
	})

	t.Run("stop of a running hurl", func(t *testing.T) {
		t.Setenv("FAKE_HURL_SLEEP", "1")
		cmd := exec.Command("sh", "-c", h.runScript(3), "hurl", "a.hurl")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		waitFile(t, h.file(3, "pid"))
		if code := shell(t, h.stopScript(3)); code != 0 {
			t.Fatalf("stop: exit code %d", code)
		}
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("hurl ended without an error, want killed")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("hurl still runs after its stop")
		}
	})

	t.Run("stop of a run that ended", func(t *testing.T) {
		if code := shell(t, h.stopScript(1)); code != 0 {
			t.Fatalf("stop: exit code %d", code)
		}
	})
}

// waitFile waits until the file exists and is not empty.
func waitFile(t *testing.T, file string) {
	t.Helper()
	for range 500 {
		if fi, err := os.Stat(file); err == nil && fi.Size() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s", file)
}

// localDriver is an environ.Driver whose Exec runs the command on this
// machine as docker exec runs it in a container: the end of ctx
// ends Exec at once and leaves the command running.
type localDriver struct {
	environ.Driver
	mu   sync.Mutex
	left []chan error // the ends of the commands left running
}

func (d *localDriver) Exec(ctx context.Context, _ *environ.Env, _ string,
	cmd []string, s environ.Stdio) (int, error) {
	c := exec.Command(cmd[0], cmd[1:]...)
	c.Stdout, c.Stderr = s.Stdout, s.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		return -1, err
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return exit.ExitCode(), nil
		}
		return 0, err
	case <-ctx.Done():
		d.mu.Lock()
		d.left = append(d.left, done)
		d.mu.Unlock()
		return -1, ctx.Err()
	}
}

// TestHurl_Run_StopsHurl: the end of the context of a run stops the hurl
// that the end of its exec left running in the sidecar.
func TestHurl_Run_StopsHurl(t *testing.T) {
	for _, withReport := range []bool{false, true} {
		t.Run(fmt.Sprintf("report %t", withReport), func(t *testing.T) {
			stopsHurl(t, withReport)
		})
	}
}

func stopsHurl(t *testing.T, withReport bool) {
	t.Helper()
	out := t.TempDir()
	fakeHurl(t, out)
	t.Setenv("FAKE_HURL_SLEEP", "1")
	d := &localDriver{}
	h := NewHurl(d, driverStand(t.TempDir()))
	h.dir, h.workDir = filepath.Join(t.TempDir(), "run"), t.TempDir()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// once hurl runs, or soon anyway
		for range 500 {
			if fi, err := os.Stat(filepath.Join(out, "args")); err == nil &&
				fi.Size() > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	began := time.Now()
	code, _, err := h.Run(ctx, hurl.RemoteRun{Args: []string{"a.hurl"},
		Report: withReport})
	if code != -1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %d, %v; want -1, context.Canceled", code, err)
	}
	if elapsed := time.Since(began); elapsed > 10*time.Second {
		t.Errorf("Run took %v", elapsed)
	}
	d.mu.Lock()
	left := slices.Clone(d.left)
	d.mu.Unlock()
	if len(left) != 1 {
		t.Fatalf("%d commands left running, want the run", len(left))
	}
	select {
	case err := <-left[0]:
		if err == nil {
			t.Errorf("hurl ended without an error, want killed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hurl still runs in the sidecar")
	}
}

// report is a tar stream of a report as tar in the sidecar writes it, with
// the padding after the end of the archive.
func report(t *testing.T, entries ...tarEntry) string {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o600, Typeflag: e.kind,
			Size: int64(len(e.body)), Linkname: e.link}
		if e.kind == 0 {
			hdr.Typeflag = tar.TypeReg
		}
		if hdr.Typeflag != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Size > 0 {
			if _, err := io.WriteString(tw, e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	b.Write(make([]byte, 8192))
	return b.String()
}

type tarEntry struct {
	name, body, link string
	kind             byte
}

// files returns the files under dir with their contents, by slash paths.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		data, err := os.ReadFile(p)
		got[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// oldReport writes the report of an earlier run into dir, with the coverage
// report and the leftover of a copy that was stopped.
func oldReport(t *testing.T, dir string) map[string]string {
	t.Helper()
	old := map[string]string{
		"index.html":          "old index",
		"old.html":            "old page",
		"store/old.html":      "old store",
		"coverage/index.html": "coverage",
	}
	for name, body := range old {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(name)), body)
	}
	return old
}

// runReportEntries are the entries of a tar stream with the report of the run
// n, of file, as hurl leaves it in the sidecar.
func runReportEntries(n, file string) []tarEntry {
	return []tarEntry{
		{name: "./" + n + "/", kind: tar.TypeDir},
		{name: "./" + n + "/index.html", body: "<table><tbody><tr><td>" + file +
			"</td></tr></tbody></table>"},
		{name: "./" + n + "/report.json", body: `[{"filename":"` + file +
			`","success":true}]`},
		{name: "./" + n + "/junit.xml", body: `<testsuites><testsuite tests="1" ` +
			`errors="0" failures="0"><testcase id="` + file + `" name="` + file +
			`" time="0.001"></testcase></testsuite></testsuites>`},
		{name: "./" + n + "/store/", kind: tar.TypeDir},
		{name: "./" + n + "/store/" + n + ".html", body: "page " + n},
	}
}

// runWithReports makes h run hurl n times with a report, in the matrix
// variant v<number>.
func runWithReports(t *testing.T, h *Hurl, n int) {
	t.Helper()
	for i := range n {
		_, _, err := h.Run(t.Context(), hurl.RemoteRun{Report: true,
			Args: []string{"a.hurl"}, Variant: "v" + strconv.Itoa(i+1)})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestHurl_CopyReport: the runs leave a report each in the sidecar, and one
// tar brings them all, however many there are: one report in the order of
// the runs.
func TestHurl_CopyReport(t *testing.T) {
	root := t.TempDir()
	env := driverStand(root)
	dir := filepath.Join(root, "report")
	oldReport(t, dir)
	writeFile(t, filepath.Join(dir, ".copy-123", "x"), "stopped copy")
	// the order of tar is not that of the runs, and the run 3 left no report
	stream := report(t, slices.Concat([]tarEntry{{name: "./", kind: tar.TypeDir}},
		runReportEntries("10", "tests/02.s/b.hurl"),
		runReportEntries("2", "tests/01.s/a.hurl"),
		[]tarEntry{
			{name: "./3/", kind: tar.TypeDir},
			{name: "./link", kind: tar.TypeSymlink, link: "/etc/passwd"},
		})...)
	s := &script{answer: func(line string) reply {
		if strings.HasPrefix(line, "exec id-stend tar ") {
			return reply{stdout: stream}
		}
		return sidecarRunning(reply{stdout: "[]"})(line)
	}}
	h := NewHurl(&Driver{Runner: s.run}, env)
	if err := h.CopyReport(t.Context(), dir); err != nil ||
		len(s.lines()) != 0 {
		t.Fatalf("CopyReport without runs = %v, commands %q", err, s.lines())
	}
	if _, err := os.Stat(filepath.Join(dir, "index.html")); !os.IsNotExist(err) {
		t.Errorf("the report of an earlier run stays: %v", err)
	}
	runWithReports(t, h, 10)
	if err := h.CopyReport(t.Context(), dir); err != nil {
		t.Fatal(err)
	}

	junit := func(file, variant string) string {
		return `<testsuite name="` + filepath.Dir(file) + `" tests="1" ` +
			`errors="0" failures="0" time="0.001"><testcase id="` + file +
			`" name="` + file + " [" + variant +
			`]" time="0.001"></testcase></testsuite>`
	}
	// old.html is not stend's: a report has no such entry
	want := map[string]string{
		"index.html": "<table><tbody>\n        " +
			"<tr><td>tests/01.s/a.hurl</td></tr>\n" +
			"<tr><td>tests/02.s/b.hurl</td></tr>\n\n        " +
			"</tbody></table>",
		"report.json": `[{"filename":"tests/01.s/a.hurl","success":true},` +
			`{"filename":"tests/02.s/b.hurl","success":true}]` + "\n",
		"junit.xml": `<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
			"<testsuites>" + junit("tests/01.s/a.hurl", "v2") +
			junit("tests/02.s/b.hurl", "v10") + "</testsuites>",
		"store/2.html":        "page 2",
		"store/10.html":       "page 10",
		"coverage/index.html": "coverage",
		"old.html":            "old page",
	}
	if got := files(t, dir); !maps.Equal(got, want) {
		t.Errorf("report:\n got %q\nwant %q", got, want)
	}
	fi, err := os.Stat(filepath.Join(dir, "store", "2.html"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fi.Mode().Perm(), 0o644&^umask(t); got != want {
		t.Errorf("mode of a file: %v, want %v", got, want)
	}
	// one exec for a file, and one for the report of all of them
	lines := s.lines()
	if len(lines) != 1+10+1 || lines[0] != "compose ps --all --format json stend" ||
		lines[11] != "exec id-stend tar -c -f - -C "+h.dir+"/report ." {
		t.Fatalf("commands: %q", lines)
	}
	if want := "exec id-stend sh -c " + h.reportScript(10) + " hurl " +
		strings.Join(hurl.ReportArgs(h.dir+"/report/10"), " ") +
		" a.hurl"; lines[10] != want {
		t.Errorf("the last run:\n got %q\nwant %q", lines[10], want)
	}

	// the first report, into a directory that is not there yet
	dir = filepath.Join(root, "new", "report")
	if err := h.CopyReport(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	delete(want, "coverage/index.html")
	delete(want, "old.html")
	if got := files(t, dir); !maps.Equal(got, want) {
		t.Errorf("new report:\n got %q\nwant %q", got, want)
	}
}

// umask returns the umask of the process: a file made with mode m gets
// m &^ umask.
func umask(t *testing.T) fs.FileMode {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, nil, 0o777); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return 0o777 &^ fi.Mode().Perm()
}

func TestHurl_CopyReport_Fails(t *testing.T) {
	good := report(t, tarEntry{name: "./index.html", body: "new index"})
	tests := []struct {
		name   string
		answer func(line string) reply
		is     error
		want   string
		gone   []string // of the earlier report
	}{
		{
			name:   "no report",
			answer: sidecarRunning(reply{code: 2, stderr: "tar: /tmp/x: Cannot open\n"}),
			want: "copy the report out of the sidecar: tar: exit status 2: " +
				"tar: /tmp/x: Cannot open",
		},
		{
			name: "entry outside",
			answer: sidecarRunning(reply{stdout: report(t,
				tarEntry{name: "./ok.html", body: "ok"},
				tarEntry{name: "../evil", body: "evil"})}),
			want: `copy the report out of the sidecar: tar: "../evil" is ` +
				"outside the report",
		},
		{
			name: "absolute entry",
			answer: sidecarRunning(reply{stdout: report(t,
				tarEntry{name: "/etc/evil", body: "evil"})}),
			want: `tar: "/etc/evil" is outside the report`,
		},
		{
			name:   "stream cut in a file",
			answer: sidecarRunning(reply{stdout: good[:520]}),
			want:   "copy the report out of the sidecar: unexpected EOF",
		},
		{
			name:   "sidecar not running",
			answer: sidecarExited,
			is:     environ.ErrNotRunning,
			want:   "stend of the stand stend-orders-api is not running",
		},
		{
			name: "runs without a report",
			answer: sidecarRunning(reply{stdout: report(t,
				tarEntry{name: "./1/", kind: tar.TypeDir})}),
			gone: []string{"index.html"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "report")
			old := oldReport(t, dir)
			s := &script{answer: tt.answer}
			h := NewHurl(&Driver{Runner: s.run}, driverStand(root))
			h.reports = []runReport{{n: 1}}
			err := h.CopyReport(t.Context(), dir)
			if (err == nil) != (tt.want == "") ||
				err != nil && !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("CopyReport = %v, want %q", err, tt.want)
			}
			if tt.is != nil && !errors.Is(err, tt.is) {
				t.Errorf("error %v is not %v", err, tt.is)
			}
			for _, name := range tt.gone {
				delete(old, name)
			}
			if got := files(t, dir); !maps.Equal(got, old) {
				t.Errorf("report changed:\n got %q\nwant %q", got, old)
			}
			if _, err := os.Stat(filepath.Join(root, "evil")); err == nil {
				t.Errorf("an entry was written outside the report")
			}
		})
	}
}

func TestHurl_Close(t *testing.T) {
	tests := []struct {
		name   string
		answer func(line string) reply
		want   string // the error; empty is none
	}{
		{name: "removed", answer: sidecarRunning(reply{})},
		{name: "sidecar not running", answer: sidecarExited},
		{
			name:   "not removed",
			answer: sidecarRunning(reply{code: 1, stderr: "rm: busy\n"}),
			want:   "exit status 1: rm: busy",
		},
		{
			name: "no docker",
			answer: func(string) reply {
				return reply{code: -1, err: exec.ErrNotFound}
			},
			want: "docker not found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &script{answer: tt.answer}
			h := NewHurl(&Driver{Runner: s.run}, driverStand(t.TempDir()))
			err := h.Close(context.Background())
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("Close = %v", err)
			case tt.want != "" && (err == nil ||
				!strings.Contains(err.Error(), tt.want)):
				t.Fatalf("Close = %v, want %q", err, tt.want)
			}
			if tt.name == "removed" {
				want := "exec id-stend rm -rf " + h.dir
				if got := s.lines(); len(got) != 2 || got[1] != want {
					t.Errorf("commands %q, want %q last", got, want)
				}
			}
		})
	}
}
