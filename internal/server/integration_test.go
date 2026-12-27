//go:build docker

package server_test

// The integration test of stend server with real Docker (make test-docker):
// a project of the fixture of the compose driver (package internal/standtest,
// which keeps each stand a compose project of its own and removes it when the
// test ends), a temporary STEND_HOME, and stend server of this checkout on a
// free port of 127.0.0.1.

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/standtest"
)

func TestMain(m *testing.M) {
	standtest.Main(m)
}

// fixtureTests are the test ids of a run of the fixture, sorted.
var fixtureTests = []string{"feature/feature[FEATURE=off]",
	"feature/feature[FEATURE=on]", "orders/create"}

// TestIntegration_Server records a run of stend suite, shows it with its
// files, opens the UI of the stand through the proxy, and checks that
// nothing of the test is left: no server, no stand.
func TestIntegration_Server(t *testing.T) {
	p := standtest.NewProject(t)
	p.Up(t, "") // the stand is removed when the test ends
	s := startServer(t, p)

	id := checkRecorded(t, p, s)
	checkProxy(t, p, s)

	s.stop(t)
	list := p.Must(t, "runs", "list", "--project", p.Name).Stdout
	if !listed(list, id, "passed") {
		t.Errorf("stend runs list: no run %s passed in\n%s", id, list)
	}
	p.Must(t, "down", "-v")
	standtest.CheckGone(t, p.ID(""))
	// The history is in a directory of the test, removed when it ends.
}

// checkRecorded runs the suites of p with stend suite and checks that the
// history of the server s holds the run, and that s serves its page, its
// report and its coverage report. It returns the id of the run.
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
	checkPassed(t, p, r)
	checkFiles(t, filepath.Join(p.Home, "runs", r.ID),
		filepath.Join("report", "index.html"),
		filepath.Join("coverage", "index.html"))
	for _, path := range []string{"/runs/" + r.ID,
		"/runs/" + r.ID + "/report/", "/runs/" + r.ID + "/coverage/"} {
		resp, body := s.get(t, s.client, s.url(path))
		if resp.StatusCode != http.StatusOK ||
			!strings.HasPrefix(resp.Header.Get("Content-Type"),
				"text/html") {
			t.Errorf("GET %s: %s %s, want 200 text/html:\n%s", path,
				resp.Status, resp.Header.Get("Content-Type"), body)
		}
	}
	return r.ID
}

// checkPassed checks that the run r of p passed every test of the fixture
// on its default stand, started by stend suite.
func checkPassed(t *testing.T, p *standtest.Project, r run) {
	t.Helper()
	var tests []string
	for _, res := range r.Results {
		if !res.OK {
			t.Errorf("run %s: %s failed", r.ID, res.TestID)
		}
		tests = append(tests, res.TestID)
	}
	slices.Sort(tests)
	if r.Status != "passed" || r.Trigger != "cli" || r.Project != p.Name ||
		r.Stand != p.ID("") || r.Passed != len(fixtureTests) ||
		r.Failed != 0 || !slices.Equal(tests, fixtureTests) {
		t.Errorf("run %s: %s by %s of %s on %s, %d passed, %d failed, "+
			"tests %q; want passed by cli of %s on %s, the tests %q",
			r.ID, r.Status, r.Trigger, r.Project, r.Stand, r.Passed,
			r.Failed, tests, p.Name, p.ID(""), fixtureTests)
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
	Stand   string `json:"stand"`
	Status  string `json:"status"`
	Trigger string `json:"trigger"`
	Passed  int    `json:"passed"`
	Failed  int    `json:"failed"`
	Results []struct {
		TestID string `json:"test_id"`
		OK     bool   `json:"ok"`
	} `json:"results"`
}

// server is a stend server the test started, on a free port.
type server struct {
	cmd    *exec.Cmd
	addr   string // host:port it listens on
	out    string // the file of its output
	client *http.Client
	exited chan struct{} // closed once it has exited
	err    error         // how it exited, once exited is closed
}

// startServer starts stend server with the home of p on a free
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
	s.cmd = p.Command(context.Background(), "server", "--addr", "127.0.0.1:0")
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
	defer func() { _ = resp.Body.Close() }()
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

// tail returns the last n lines of the file path.
func tail(path string, n int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	lines := strings.SplitAfter(string(data), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "")
}
