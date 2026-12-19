//go:build docker && linux

package server_test

// The integration test of stend server with real Docker (make test-docker):
// a project of the fixture of the compose driver (package internal/standtest,
// which keeps each stand a compose project of its own and removes it when the
// test ends), a temporary STEND_HOME, and stend server --agent of this
// checkout on a free port of 127.0.0.1.
//
// Linux only: the test finds the processes of its runs in /proc, by the mark
// of its run that each child of the agent carries (STEND_AGENT_RUN) or by its
// STEND_HOME, and the children of the agent die with it there (Pdeathsig).
// It signals no process but those: the server it started, and what is left
// of its own runs.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/standtest"
)

func TestMain(m *testing.M) {
	standtest.Main(m)
}

// slowTest waits ten minutes on the sidecar: a run with it is still going
// when the test cancels it or kills the server.
const slowTest = `# Ten minutes on the sleep of the sidecar: the run
# is still going when the test cancels it, or kills the server.
GET http://{{stend_host}}/api/sleep?pause=600
HTTP 200
`

// fixtureTests are the test ids of a run of the fixture, sorted.
var fixtureTests = []string{"feature/feature[FEATURE=off]",
	"feature/feature[FEATURE=on]", "orders/create"}

// TestIntegration_Server records a run of stend suite, has the agent rerun
// it on its stand brought down, opens the UI of the stand through the
// proxy, cancels a run, kills the server during a run and starts it again,
// and checks that nothing of the test is left: no process, no stand.
func TestIntegration_Server(t *testing.T) {
	p := standtest.NewProject(t)
	p.Up(t, "") // the stand is removed when the test ends
	home := "STEND_HOME=" + p.Home
	// After the servers have stopped, which their cleanups do first.
	t.Cleanup(func() { killLeft(t, home) })
	s := startServer(t, p)

	cli := checkRecorded(t, p, s)
	checkAgentRun(t, p, s, cli)
	checkProxy(t, p, s)

	standtest.WriteFile(t, filepath.Join(p.Dir, "e2e", "tests", "02.slow",
		"01.sleep.hurl"), slowTest)
	canceled := checkCancel(t, p, s, cli)
	killed, s := checkKill(t, p, s, cli)

	s.stop(t)
	waitGone(t, home, 30*time.Second)
	list := p.Must(t, "runs", "list", "--project", p.Name).Stdout
	for id, status := range map[string]string{cli: "passed",
		canceled: "canceled", killed: "interrupted"} {
		if !listed(list, id, status) {
			t.Errorf("stend runs list: no run %s %s in\n%s", id, status, list)
		}
	}
	p.Must(t, "down", "-v")
	standtest.CheckGone(t, p.ID(""))
	// The history is in a directory of the test, removed when it ends.
}

// checkRecorded runs the suites of p with stend suite and checks that the
// history of the server s holds the run, with its report and coverage
// report. It returns the id of the run.
func checkRecorded(t *testing.T, p *standtest.Project, s *server) string {
	t.Helper()
	p.Must(t, "suite", "--report")
	var list struct {
		Runs []run `json:"runs"`
	}
	s.getJSON(t, s.url("/api/runs?project="+p.Name), &list)
	if len(list.Runs) != 1 {
		t.Fatalf("runs of %s: %+v, want the one of stend suite", p.Name,
			list.Runs)
	}
	r := s.run(t, list.Runs[0].ID)
	checkPassed(t, p, r, "cli")
	checkFiles(t, filepath.Join(p.Home, "runs", r.ID),
		filepath.Join("report", "index.html"),
		filepath.Join("coverage", "index.html"))
	return r.ID
}

// checkAgentRun brings the stand of p down and reruns the run cli through
// the agent of s: the agent brings the stand up and runs the suites, and
// the run keeps its report, coverage report and log.
func checkAgentRun(t *testing.T, p *standtest.Project, s *server, cli string) {
	t.Helper()
	p.Must(t, "down", "-v")
	id := rerun(t, p, s, cli)
	r := s.wait(t, p, id, standtest.Timeout, nil)
	checkPassed(t, p, r, "rerun")
	if r.RerunOf != cli {
		t.Errorf("run %s: rerun of %q, want %s", id, r.RerunOf, cli)
	}
	dir := filepath.Join(p.Home, "runs", id)
	checkFiles(t, dir, filepath.Join("report", "index.html"),
		filepath.Join("coverage", "index.html"), "log.txt")
	log := runLog(p, id)
	for _, want := range []string{
		"[AGENT] stend -C " + r.Dir + " up\n",
		"[AGENT] stend up exited with status 0\n",
		"[AGENT] stend -C " + r.Dir + " suite --run " + id + " --report\n",
		"[AGENT] stend suite exited with status 0\n",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log of the run %s has no %q:\n%s", id, want, log)
		}
	}
	for path, ct := range map[string]string{
		"/runs/" + id + "/report/": "text/html",
		"/runs/" + id + "/log.txt": "text/plain",
	} {
		resp, body := s.get(t, s.client, s.url(path))
		if resp.StatusCode != http.StatusOK ||
			!strings.HasPrefix(resp.Header.Get("Content-Type"), ct) {
			t.Errorf("GET %s: %s %s, want 200 %s:\n%s", path, resp.Status,
				resp.Header.Get("Content-Type"), ct, body)
		}
	}
}

// checkPassed checks that the run r of p passed every test of the fixture
// on its default stand, started by trigger.
func checkPassed(t *testing.T, p *standtest.Project, r run, trigger string) {
	t.Helper()
	var tests []string
	for _, res := range r.Results {
		if !res.OK {
			t.Errorf("run %s: %s failed", r.ID, res.TestID)
		}
		tests = append(tests, res.TestID)
	}
	slices.Sort(tests)
	if r.Status != "passed" || r.Trigger != trigger || r.Project != p.Name ||
		r.Stand != p.ID("") || r.Passed != len(fixtureTests) ||
		r.Failed != 0 || !slices.Equal(tests, fixtureTests) {
		t.Errorf("run %s: %s by %s of %s on %s, %d passed, %d failed, "+
			"tests %q; want passed by %s of %s on %s, the tests %q\n%s",
			r.ID, r.Status, r.Trigger, r.Project, r.Stand, r.Passed,
			r.Failed, tests, trigger, p.Name, p.ID(""), fixtureTests,
			runLog(p, r.ID))
	}
}

// checkProxy checks that the UI of the stand of p answers through the
// server s at <project>.localhost, and that /envs/<id>/ leads there.
func checkProxy(t *testing.T, p *standtest.Project, s *server) {
	t.Helper()
	_, port, err := net.SplitHostPort(s.addr)
	if err != nil {
		t.Fatal(err)
	}
	host := p.Name + ".localhost:" + port
	var info struct {
		Name string `json:"name"`
	}
	s.getJSON(t, "http://"+host+"/api/info", &info)
	if info.Name != "stend" {
		t.Errorf("GET /api/info at %s: %+v, want the sidecar's", host, info)
	}
	// The sidecar sends / to the first page of its UI.
	resp, body := s.get(t, s.client, "http://"+host+"/")
	if resp.StatusCode != http.StatusOK ||
		resp.Request.URL.Host != host ||
		!strings.Contains(string(body), " - stend</title>") {
		t.Errorf("GET / at %s: %s at %s, want a page of the sidecar's "+
			"UI:\n%s", host, resp.Status, resp.Request.URL, body)
	}
	noFollow := *s.client
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	path := "/envs/" + p.ID("") + "/"
	resp, body = s.get(t, &noFollow, s.url(path))
	loc := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusFound || loc != "http://"+host+"/" {
		t.Errorf("GET %s: %s to %q, want 302 to http://%s/:\n%s", path,
			resp.Status, loc, host, body)
	}
}

// checkCancel reruns the run cli, now with the slow test, and cancels it
// while it goes: it ends canceled, its children are gone, and its stand is
// up and not held. It returns the id of the run.
func checkCancel(t *testing.T, p *standtest.Project, s *server,
	cli string) string {
	t.Helper()
	id := rerun(t, p, s, cli)
	s.wait(t, p, id, standtest.Timeout, inSlowTest)
	mark := runMark(id)
	if pids := procs(t, mark); len(pids) == 0 {
		t.Errorf("no process of the run %s carries %s", id, mark)
	}
	out := p.Must(t, "cancel", id).Stdout
	want := "cancel of run " + id + " requested"
	if !strings.Contains(out, want) {
		t.Errorf("stend cancel %s: %q, want %q", id, out, want)
	}
	if r := s.wait(t, p, id, 2*time.Minute, nil); r.Status != "canceled" {
		t.Errorf("run %s: %s (%s) after cancel, want canceled\n%s", id,
			r.Status, r.Error, runLog(p, id))
	}
	waitGone(t, mark, time.Minute)

	var envs struct {
		Envs []env `json:"envs"`
	}
	s.getJSON(t, s.url("/api/envs"), &envs)
	i := slices.IndexFunc(envs.Envs, func(e env) bool {
		return e.ID == p.ID("")
	})
	if i < 0 {
		t.Fatalf("GET /api/envs: no %s in %+v", p.ID(""), envs.Envs)
	}
	if e := envs.Envs[i]; e.State != "up" || string(e.Hold) != "null" {
		t.Errorf("the stand %s after a canceled run: %s, held %s; want up, "+
			"not held", e.ID, e.State, e.Hold)
	}
	return id
}

// checkKill reruns the run cli, with the slow test, and kills the server s
// with SIGKILL while the run goes: its stend suite dies with the server.
// It starts the server again, which ends the run interrupted and stops what
// the child left. It returns the id of the run and the new server.
func checkKill(t *testing.T, p *standtest.Project, s *server,
	cli string) (string, *server) {
	t.Helper()
	id := rerun(t, p, s, cli)
	s.wait(t, p, id, standtest.Timeout, inSlowTest)
	mark := runMark(id)
	suite := -1
	for _, pid := range procs(t, mark) {
		if args := cmdline(pid); len(args) > 0 &&
			filepath.Base(args[0]) == "stend" &&
			slices.Contains(args, "suite") {
			suite = pid
		}
	}
	if suite < 0 {
		t.Fatalf("no stend suite of the run %s among the processes that "+
			"carry %s", id, mark)
	}
	t.Logf("the processes of the run %s:%s", id, describe(procs(t, mark)))
	s.kill(t)
	deadline := time.Now().Add(30 * time.Second)
	for slices.Contains(procs(t, mark), suite) {
		if time.Now().After(deadline) {
			t.Fatalf("stend suite of the run %s (pid %d) outlived the "+
				"server", id, suite)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("left when stend suite has died with the server:%s",
		describe(procs(t, mark)))

	s = startServer(t, p)
	// Without a heartbeat for history.StaleAfter, a minute.
	r := s.wait(t, p, id, 3*time.Minute, nil)
	if r.Status != "interrupted" ||
		!strings.Contains(r.Error, "gave no heartbeat") {
		t.Errorf("run %s: %s (%s) after the server was killed, want "+
			"interrupted for its heartbeat\n%s", id, r.Status, r.Error,
			runLog(p, id))
	}
	waitGone(t, mark, time.Minute)
	return id, s
}

// inSlowTest tells whether the run r runs the slow test: every test of the
// fixture has its result.
func inSlowTest(r run) bool {
	return r.Status == "running" &&
		r.Passed+r.Failed >= len(fixtureTests)
}

// rerun queues a rerun of the run id with stend rerun, which asks the
// server s whether an agent runs, and returns the id of the new run.
func rerun(t *testing.T, p *standtest.Project, s *server, id string) string {
	t.Helper()
	r := p.Must(t, "rerun", id, "--addr", s.addr)
	if strings.Contains(r.Stderr, "no stend server --agent answers") {
		t.Errorf("stend rerun %s finds no agent at %s:\n%s", id, s.addr,
			r.Stderr)
	}
	next := strings.TrimSpace(r.Stdout)
	if next == "" || next == id {
		t.Fatalf("stend rerun %s: %s", id, r)
	}
	return next
}

// runLog returns the log of the run id of the agent, or why there is none.
func runLog(p *standtest.Project, id string) string {
	data, err := os.ReadFile(filepath.Join(p.Home, "runs", id, "log.txt"))
	if err != nil {
		return err.Error()
	}
	return string(data)
}

// listed tells whether the output of stend runs list has the run id with
// status.
func listed(out, id, status string) bool {
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) > 2 && f[0] == id && f[2] == status {
			return true
		}
	}
	return false
}

// checkFiles checks that the files exist, relative to dir.
func checkFiles(t *testing.T, dir string, files ...string) {
	t.Helper()
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Error(err)
		}
	}
}

// run is a run as the API of stend server shows it.
type run struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Dir     string `json:"dir"`
	Stand   string `json:"stand"`
	Status  string `json:"status"`
	Trigger string `json:"trigger"`
	RerunOf string `json:"rerun_of"`
	Passed  int    `json:"passed"`
	Failed  int    `json:"failed"`
	Error   string `json:"error"`
	Results []struct {
		TestID string `json:"test_id"`
		OK     bool   `json:"ok"`
	} `json:"results"`
}

// env is a stand as the API of stend server shows it.
type env struct {
	ID    string          `json:"id"`
	State string          `json:"state"`
	Hold  json.RawMessage `json:"hold"` // null: not held
}

// ended tells whether a run in status has ended.
func ended(status string) bool {
	switch status {
	case "queued", "running":
		return false
	}
	return true
}

// server is a stend server --agent the test started, on a free port.
type server struct {
	cmd    *exec.Cmd
	addr   string // host:port it listens on
	out    string // the file of its output
	client *http.Client
	exited chan struct{} // closed once it has exited
	err    error         // how it exited, once exited is closed
}

// startServer starts stend server --agent with the home of p on a free
// port of 127.0.0.1 and waits until it listens. It is stopped when the
// test ends, and its output shows when the test failed.
func startServer(t *testing.T, p *standtest.Project) *server {
	t.Helper()
	s := &server{out: filepath.Join(t.TempDir(), "server.log"),
		exited: make(chan struct{})}
	f, err := os.Create(s.out)
	if err != nil {
		t.Fatal(err)
	}
	s.cmd = p.Command(context.Background(), "server", "--agent", "--addr",
		"127.0.0.1:0")
	s.cmd.Stdout, s.cmd.Stderr = f, f
	err = s.cmd.Start()
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		s.err = s.cmd.Wait()
		close(s.exited)
	}()
	t.Cleanup(func() {
		s.stop(t)
		if t.Failed() {
			t.Logf("stend server (%s), the end of its output:\n%s", s.addr,
				tail(s.out, 60))
		}
	})
	s.addr = s.listening(t)
	// Every host is dialed at the server, as a browser resolves
	// *.localhost to the loopback address.
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, s.addr)
	}
	s.client = &http.Client{Timeout: 30 * time.Second,
		Transport: &http.Transport{DialContext: dial}}
	return s
}

// listening waits until the server logs that it listens and returns its
// address.
func (s *server) listening(t *testing.T) string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		data, _ := os.ReadFile(s.out)
		for line := range strings.Lines(string(data)) {
			var l struct{ Msg, URL string }
			if json.Unmarshal([]byte(line), &l) == nil &&
				l.Msg == "stend server listening" {
				return strings.TrimPrefix(l.URL, "http://")
			}
		}
		select {
		case <-s.exited:
			t.Fatalf("stend server exited: %v\n%s", s.err, data)
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("stend server does not listen after 30 s:\n%s", data)
		}
	}
}

// url returns the URL of path on the server.
func (s *server) url(path string) string {
	return "http://" + s.addr + path
}

// get asks for url with c and returns the answer and its body.
func (s *server) get(t *testing.T, c *http.Client, url string) (
	*http.Response, []byte) {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

// getJSON decodes the JSON answer of a GET of url into v.
func (s *server) getJSON(t *testing.T, url string, v any) {
	t.Helper()
	resp, body := s.get(t, s.client, url)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s: %s", url, resp.Status, body)
	}
	if err := json.Unmarshal(body, v); err != nil {
		t.Fatalf("GET %s: %v: %s", url, err, body)
	}
}

// run returns the run id with its results.
func (s *server) run(t *testing.T, id string) run {
	t.Helper()
	var r run
	s.getJSON(t, s.url("/api/runs/"+id), &r)
	return r
}

// wait waits until the run id of p has ended, or until until tells that it
// is as the test wants (nil: only its end), and returns it. It fails the
// test after within, or when the server exits.
func (s *server) wait(t *testing.T, p *standtest.Project, id string,
	within time.Duration, until func(run) bool) run {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		r := s.run(t, id)
		switch {
		case until != nil && until(r):
			return r
		case ended(r.Status) && until != nil:
			t.Fatalf("run %s: %s (%s) before the test could see it go\n%s",
				id, r.Status, r.Error, runLog(p, id))
		case ended(r.Status):
			return r
		case time.Now().After(deadline):
			t.Fatalf("run %s: %s after %s\n%s", id, r.Status, within,
				runLog(p, id))
		}
		select {
		case <-s.exited:
			t.Fatalf("stend server exited: %v", s.err)
		case <-time.After(time.Second):
		}
	}
}

// stop stops the server with SIGTERM, unless it has exited, and checks
// that it exits well within a minute.
func (s *server) stop(t *testing.T) {
	t.Helper()
	select {
	case <-s.exited:
		return
	default:
	}
	if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Errorf("stop stend server: %v", err)
	}
	select {
	case <-s.exited:
		if s.err != nil {
			t.Errorf("stend server after SIGTERM: %v", s.err)
		}
	case <-time.After(time.Minute):
		t.Errorf("stend server did not stop a minute after SIGTERM")
		_ = s.cmd.Process.Kill()
		<-s.exited
	}
}

// kill kills the server with SIGKILL and waits until it has exited.
func (s *server) kill(t *testing.T) {
	t.Helper()
	if err := s.cmd.Process.Kill(); err != nil {
		t.Fatalf("kill stend server: %v", err)
	}
	<-s.exited
	var exit *exec.ExitError
	if !errors.As(s.err, &exit) {
		t.Fatalf("stend server: %v, want killed", s.err)
	}
	if ws, ok := exit.Sys().(syscall.WaitStatus); !ok ||
		ws.Signal() != syscall.SIGKILL {
		t.Fatalf("stend server: %v, want killed", s.err)
	}
}

// tail returns the last n lines of the file path.
func tail(path string, n int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	lines := strings.SplitAfter(string(data), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "")
}

// runMark returns the mark that the children of the agent carry in their
// environment for the run id, and what they start inherits.
func runMark(id string) string {
	return "STEND_AGENT_RUN=" + id
}

// procs returns the processes of this user that carry kv in their
// environment: a mark of a run, or the STEND_HOME of the test. A process
// that has exited carries none.
func procs(t *testing.T, kv string) []int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		// Unreadable when it is another user's, empty for a zombie.
		env, err := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		if err != nil {
			continue
		}
		for v := range bytes.SplitSeq(env, []byte{0}) {
			if string(v) == kv {
				pids = append(pids, pid)
				break
			}
		}
	}
	return pids
}

// cmdline returns the arguments of the process pid; none once it is gone.
func cmdline(pid int) []string {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}

// describe returns the processes pids with their arguments, a line each.
func describe(pids []int) string {
	var b strings.Builder
	for _, pid := range pids {
		fmt.Fprintf(&b, "\n%d %q", pid, cmdline(pid))
	}
	return b.String()
}

// waitGone waits until no process carries kv in its environment, and
// fails the test, naming those left, after within.
func waitGone(t *testing.T, kv string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		pids := procs(t, kv)
		if len(pids) == 0 {
			return
		}
		if time.Now().After(deadline) {
			for _, pid := range pids {
				t.Errorf("a process with %s is left after %s: %d %q", kv,
					within, pid, cmdline(pid))
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// killLeft kills the processes that carry kv in their environment, the
// STEND_HOME of the test, once it is over: nothing of it may be left
// running. A process left fails the test.
func killLeft(t *testing.T, kv string) {
	for _, pid := range procs(t, kv) {
		t.Errorf("a process of the test is left: %d %q", pid, cmdline(pid))
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}
