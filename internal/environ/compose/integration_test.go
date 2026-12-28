//go:build docker

package compose_test

// The integration test of the compose driver with real Docker: stands of
// testdata/orders-api, a small service with PostgreSQL that charges orders at
// a payments service stubbed by the mock engine, started, tested and removed
// by the stend binary of this checkout. The sidecars run an image of stend
// built from the same checkout. make test-docker runs it.
//
// Every stand is a compose project of its own, stend-orders-api-<random>
// with _<copy> for a copy, with ephemeral ports, and is removed when its
// test ends, also when the test fails (package internal/standtest, which
// the integration test of stend server shares). Nothing else on the machine
// is touched.

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/standtest"
)

// fixture is the project every stand is made of.
const fixture = "testdata/orders-api"

func TestMain(m *testing.M) {
	standtest.Main(m)
}

// project is a copy of the fixture whose stands run on this machine.
type project struct {
	*standtest.Project
}

// newProject copies the fixture into a new directory, under a name of its
// own (see standtest.NewProject).
func newProject(t *testing.T) *project {
	t.Helper()
	return &project{standtest.NewProject(t)}
}

// fixedPorts are the host ports of the fixture's docker-compose.yml.
var fixedPorts = []string{"48080", "45432"}

// checkReplaced checks that the stand id uses none of the fixed names and
// host ports of the fixture's docker-compose.yml: its containers, networks
// and volumes are named after the compose project, and its ports are
// published on ephemeral ports of 127.0.0.1.
func checkReplaced(t *testing.T, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), standtest.Timeout)
	defer cancel()
	filter := "label=" + standtest.ProjectLabel + "=" + id
	for _, c := range []struct {
		args   []string
		prefix string
	}{
		{[]string{"container", "ls", "--all", "--filter", filter, "--format",
			"{{.Names}}"}, id + "-"},
		{[]string{"network", "ls", "--filter", filter, "--format",
			"{{.Name}}"}, id + "_"},
		{[]string{"volume", "ls", "--filter", filter, "--format",
			"{{.Name}}"}, id + "_"},
	} {
		out, err := standtest.Docker(ctx, c.args...)
		if err != nil {
			t.Errorf("docker %s: %v\n%s", strings.Join(c.args, " "), err, out)
			continue
		}
		names := strings.Fields(out)
		if len(names) == 0 {
			t.Errorf("the stand %s has no %s", id, c.args[0])
		}
		for _, name := range names {
			if !strings.HasPrefix(name, c.prefix) {
				t.Errorf("the stand %s has the %s %s, a name of the "+
					"compose file", id, c.args[0], name)
			}
		}
	}
	out, err := standtest.Docker(ctx, "container", "ls", "--filter", filter,
		"--format", "{{.Ports}}")
	if err != nil {
		t.Fatalf("docker container ls: %v\n%s", err, out)
	}
	for _, port := range strings.FieldsFunc(out, func(r rune) bool {
		return r == ',' || r == '\n'
	}) {
		host, _, ok := strings.Cut(strings.TrimSpace(port), "->")
		if !ok {
			continue // not published
		}
		ip, p, _ := strings.Cut(host, ":")
		if ip != "127.0.0.1" || slices.Contains(fixedPorts, p) {
			t.Errorf("the stand %s publishes %s", id, port)
		}
	}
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

// addrs returns the addresses that stend ps shows for the stand id: those
// of the UI and of the application.
func (p *project) addrs(t *testing.T, id string) (ui, app string) {
	t.Helper()
	out := p.Must(t, "ps").Stdout
	in := false
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		switch {
		case !strings.HasPrefix(line, " "):
			in = len(f) > 0 && f[0] == id
		case in && len(f) >= 2 && f[0] == "UI":
			ui = f[1]
		case in && len(f) >= 2 && f[0] == "app":
			app = f[1]
		}
	}
	if ui == "" || app == "" {
		t.Fatalf("stend ps: no UI and app of %s:\n%s", id, out)
	}
	return ui, app
}

// client asks the stands; a stand that does not answer fails the test.
var client = &http.Client{Timeout: 30 * time.Second}

// getJSON decodes the JSON answer of a GET of url into v.
func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s: %s", url, resp.Status, data)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("GET %s: %v: %s", url, err, data)
	}
}

// customers checks that the mock engine of the stand id was asked for
// payments by its own application and nobody else: the customers of the
// orders the application stored are those of the payments in the history.
// It returns them.
func (p *project) customers(t *testing.T, id string) []string {
	t.Helper()
	ui, app := p.addrs(t, id)
	var orders []struct {
		Customer string `json:"customer"`
	}
	getJSON(t, app+"/orders", &orders)
	var history []struct {
		Request struct {
			Body struct {
				Customer string `json:"customer"`
			} `json:"body"`
		} `json:"request"`
	}
	getJSON(t, ui+"/api/mockserver/api/history?path="+
		url.QueryEscape("^/v1/payments$"), &history)
	var stored, paid []string
	for _, o := range orders {
		stored = append(stored, o.Customer)
	}
	for _, h := range history {
		paid = append(paid, h.Request.Body.Customer)
	}
	slices.Sort(stored)
	slices.Sort(paid)
	if len(stored) == 0 || !slices.Equal(stored, paid) {
		t.Errorf("%s: orders of customers %q, payments of %q", id, stored,
			paid)
	}
	return paid
}

// TestIntegration_Stand starts the default stand of a project, runs its
// suites with a report and coverage, among them a matrix that starts the
// application again with other environment, runs them again on the data
// of the first run, and removes the stand with down -v.
func TestIntegration_Stand(t *testing.T) {
	p := newProject(t)
	r := p.Up(t, "")
	for _, want := range []string{"UI", "app"} {
		if !strings.Contains(r.Stdout, "  "+want+" ") {
			t.Errorf("stend up: no %s in the output:\n%s", want, r.Stdout)
		}
	}
	checkReplaced(t, p.ID(""))

	p.Must(t, "suite", "--report")
	checkFiles(t, filepath.Join(p.Dir, ".stend", "state", "report"),
		"index.html", "report.json", filepath.Join("coverage", "index.html"))
	if got := p.customers(t, p.ID("")); len(got) != 1 {
		t.Errorf("payments of %q, want one", got)
	}
	// The matrix of 00.feature started the application with FEATURE of
	// each pass, and with its own environment after the suite.
	_, app := p.addrs(t, p.ID(""))
	var f struct {
		Feature string `json:"feature"`
	}
	getJSON(t, app+"/feature", &f)
	if f.Feature != "" {
		t.Errorf("FEATURE = %q after the suite, want none", f.Feature)
	}
	// Again: 00.feature finds the order of the first run gone, truncated
	// through the querier of the sidecar.
	p.Must(t, "suite")
	p.commands(t)

	// the volumes go by their label, also when no container is left
	p.Must(t, "down")
	p.Must(t, "down", "-v")
	standtest.CheckGone(t, p.ID(""))
	p.checkNoState(t, "default")
}

// commands checks the commands of the default stand, which is up: exec
// exits with the code of its command, logs shows the log of a service, up
// again keeps the data, and another checkout of the project cannot touch
// the stand.
func (p *project) commands(t *testing.T) {
	t.Helper()
	r := p.Run(t, "exec", "app", "--", "sh", "-c", "exit 3")
	var ee *exec.ExitError
	if !errors.As(r.Err, &ee) || ee.ExitCode() != 3 {
		t.Errorf("stend exec: %s\nwant exit status 3", r)
	}
	logs := p.Must(t, "logs", "-n", "20", "app").Stdout
	if !strings.Contains(logs, "orders-api listens on :8080") {
		t.Errorf("stend logs -n 20 app:\n%s", logs)
	}

	p.Up(t, "")
	_, app := p.addrs(t, p.ID(""))
	var orders []struct {
		ID int `json:"id"`
	}
	getJSON(t, app+"/orders", &orders)
	if len(orders) != 1 {
		t.Errorf("after up again: orders %v, want the one of the suite",
			orders)
	}

	other := &standtest.Project{Dir: filepath.Join(t.TempDir(), "orders-api"),
		Name: p.Name, Home: p.Home}
	standtest.CopyFixture(t, other.Dir)
	local, err := os.ReadFile(filepath.Join(p.Dir, ".stend", "local.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	standtest.WriteFile(t, filepath.Join(other.Dir, ".stend", "local.yaml"),
		string(local))
	r = other.Run(t, "down", "-v")
	want := "the stand " + p.ID("") + " belongs to " + p.Dir
	if r.Err == nil || !strings.Contains(r.Stderr, want) {
		t.Errorf("stend down in another checkout: %s\nwant %q", r, want)
	}
}

// checkNoState checks that the state directory of the stand name is gone,
// as down -v leaves it.
func (p *project) checkNoState(t *testing.T, name string) {
	t.Helper()
	state := filepath.Join(p.Dir, ".stend", "state", "envs", name)
	if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("down -v left %s: %v", state, err)
	}
}

// TestIntegration_Copies runs the suites of two copies of one stand at the
// same time: both pass, and the mock engine of each copy holds only the
// calls of its own application.
func TestIntegration_Copies(t *testing.T) {
	p := newProject(t)
	// One after the other: both build in the same source directory.
	p.Up(t, "a")
	p.Up(t, "b")
	checkReplaced(t, p.ID("a"))
	checkReplaced(t, p.ID("b"))

	names := []string{"a", "b"}
	results := make([]standtest.Result, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			results[i] = p.Run(t, "suite", "--report", "--name", name)
		})
	}
	wg.Wait()
	for i, r := range results {
		if r.Err != nil {
			t.Errorf("stend suite --name %s: %s", names[i], r)
		}
	}
	if t.Failed() {
		return
	}

	var paid []string
	for _, name := range names {
		report := filepath.Join(p.Dir, ".stend", "state", "envs", name,
			"report")
		checkFiles(t, report, "index.html", "report.json",
			filepath.Join("coverage", "index.html"))
		got := p.customers(t, p.ID(name))
		if len(got) != 1 {
			t.Errorf("%s: payments of %q, want one", p.ID(name), got)
		}
		paid = append(paid, got...)
	}
	if len(paid) == 2 && paid[0] == paid[1] {
		t.Errorf("both copies paid for the customer %s", paid[0])
	}

	for _, name := range names {
		p.Must(t, "down", "-v", "--name", name)
		standtest.CheckGone(t, p.ID(name))
		p.checkNoState(t, name)
	}
}

// TestIntegration_Parallel runs the two suites of the project on two copies
// of the stand, twice: from nothing, then with both copies up and left as
// they run. One stend down then removes both.
func TestIntegration_Parallel(t *testing.T) {
	p := newProject(t)
	names := []string{"", "default--2"}
	for _, name := range names {
		t.Cleanup(func() { standtest.Remove(t, p.ID(name)) })
	}
	for _, args := range [][]string{
		{"test", "--parallel", "2"},
		{"test", "--parallel", "2", "--no-build"},
	} {
		r := p.Must(t, args...)
		// 00.feature is a file in two variants, 01.orders a file
		if !strings.HasPrefix(r.Stdout,
			"SUITE: passed=3 failed=0 (files=3)\n") {
			t.Errorf("stend %s:\n%s", strings.Join(args, " "), r.Stdout)
		}
		for _, name := range []string{"default", "default--2"} {
			if !strings.Contains(r.Stderr, "["+name+"] [INFO] Running ") {
				t.Errorf("no suite ran on %s: %s", name, r)
			}
		}
	}
	for _, name := range names {
		checkReplaced(t, p.ID(name))
	}
	// down of the stand takes its copies along
	p.Must(t, "down", "-v")
	for _, name := range names {
		standtest.CheckGone(t, p.ID(name))
		p.checkNoState(t, cmp.Or(name, environ.DefaultName))
	}
}

// TestIntegration_Profiles starts a stand with a service of a compose
// profile, which COMPOSE_PROFILES turns on for stend up alone. The commands
// after it, without the variable, see the service, and down removes it with
// its network and volume: by the compose files, and by the project name
// when the sources they need are not known.
func TestIntegration_Profiles(t *testing.T) {
	p := newProject(t)
	id := p.ID("")
	t.Cleanup(func() { standtest.Remove(t, id) })
	path := filepath.Join(p.Dir, "docker-compose.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const networks = "\nnetworks:\n"
	if strings.Count(string(data), networks) != 1 {
		t.Fatalf("%s: want one %q", path, networks)
	}
	// The file ends with its volumes. The one of the watcher is mounted at the
	// VOLUME of its image: otherwise docker makes an anonymous volume there,
	// which the down without -v below would leave with nothing to find it by.
	file := strings.Replace(string(data), networks, `
  watcher:
    image: postgres:17-alpine
    profiles: [observability]
    init: true
    entrypoint: [sh, -c, "echo watcher is here; exec sleep 3600"]
    networks: [watching]
    volumes: ["observed:/var/lib/postgresql/data"]

networks:
  watching: {}
`, 1) + "  observed: {}\n"
	standtest.WriteFile(t, path, file)

	up := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), standtest.Timeout)
		defer cancel()
		cmd := p.Command(ctx, "up", "--no-cover")
		cmd.Env = append(cmd.Env, "COMPOSE_PROFILES=observability")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("stend up: %v\n%s", err, out)
		}
	}
	const line = "watcher is here"
	up()
	for _, args := range [][]string{{"logs"}, {"logs", "watcher"}} {
		if out := p.Must(t, args...).Stdout; !strings.Contains(out, line) {
			t.Errorf("stend %s: no %q in\n%s", strings.Join(args, " "),
				line, out)
		}
	}
	p.Must(t, "restart", "watcher")
	if n := strings.Count(p.Must(t, "logs", "watcher").Stdout, line); n != 2 {
		t.Errorf("the watcher started %d times after restart, want 2", n)
	}
	p.Must(t, "exec", "watcher", "--", "true")
	p.Must(t, "down", "-v")
	standtest.CheckGone(t, id)

	up()
	p.Must(t, "down") // keeps the volumes
	ctx, cancel := context.WithTimeout(t.Context(), standtest.Timeout)
	defer cancel()
	left, err := standtest.Docker(ctx, "container", "ls", "--all", "--quiet",
		"--filter", "label="+standtest.ProjectLabel+"="+id)
	if err != nil || strings.TrimSpace(left) != "" {
		t.Errorf("stend down left containers %q: %v", left, err)
	}

	up()
	standtest.WriteFile(t, path, strings.ReplaceAll(file,
		"${STEND_SOURCE:-.}", "${STEND_SOURCE:?the sources are missing}"))
	standtest.WriteFile(t, filepath.Join(p.Dir, ".stend", "stend.yaml"),
		manifest(t, "project: orders-api",
			`source: { git: "https://git.example.invalid/orders-api.git" }`))
	started := filepath.Join(p.Dir, ".stend", "state", "envs", "default",
		"started.json")
	if err := os.Remove(started); err != nil {
		t.Fatal(err)
	}
	p.Must(t, "down", "-v")
	standtest.CheckGone(t, id)
}

// runReport is what stend test --report leaves of a run.
type runReport struct {
	files    []string // of report.json, in its order
	rows     int      // of index.html
	coverage string   // the COVERAGE line
	profile  string   // coverage.out
}

// report runs stend test --report with args and returns its report.
func (p *project) report(t *testing.T, args ...string) runReport {
	t.Helper()
	out := p.Must(t, append([]string{"test", "--report"}, args...)...).Stdout
	dir := filepath.Join(p.Dir, ".stend", "state", "report")
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	r := runReport{profile: read("coverage/coverage.out")}
	var results []struct {
		Filename string `json:"filename"`
	}
	if err := json.Unmarshal([]byte(read("report.json")), &results); err != nil {
		t.Fatal(err)
	}
	for _, f := range results {
		r.files = append(r.files, f.Filename)
	}
	var junit struct {
		Suites []struct {
			Name  string `xml:"name,attr"`
			Cases []struct {
				Name string `xml:"name,attr"`
				Time string `xml:"time,attr"`
			} `xml:"testcase"`
		} `xml:"testsuite"`
	}
	if err := xml.Unmarshal([]byte(read("junit.xml")), &junit); err != nil {
		t.Fatal(err)
	}
	var cases []string
	for _, s := range junit.Suites {
		for _, c := range s.Cases {
			// in a matrix variant: tests/01.s/01.a.hurl [name=value]
			file, _, _ := strings.Cut(c.Name, " [")
			if path.Dir(file) != s.Name || c.Time == "" {
				t.Errorf("junit.xml: testcase %+v in %q", c, s.Name)
			}
			cases = append(cases, file)
		}
	}
	if !slices.Equal(cases, r.files) {
		t.Errorf("junit.xml has %q, report.json %q", cases, r.files)
	}
	// every link of the page leads to a file
	for i, link := range strings.Split(read("index.html"), `<a href="`) {
		if i == 0 {
			continue
		}
		link, _, _ = strings.Cut(link, `"`)
		checkFiles(t, dir, link)
		if strings.HasSuffix(link, "-source.html") {
			r.rows++
		}
	}
	for line := range strings.Lines(out) {
		if strings.HasPrefix(line, "COVERAGE: ") {
			r.coverage += line
		}
	}
	if n := strings.Count(out, "[REPORT] "); n != 2 {
		t.Errorf("%d links to reports, want 2:\n%s", n, out)
	}
	return r
}

// TestIntegration_Parallel_Report: two copies leave the reports that one
// stand leaves: the same files in the same order, and the same coverage.
func TestIntegration_Parallel_Report(t *testing.T) {
	p := newProject(t)
	for _, name := range []string{"", "default--2"} {
		t.Cleanup(func() { standtest.Remove(t, p.ID(name)) })
	}
	one := p.report(t)
	p.Must(t, "down", "-v") // with its counters
	two := p.report(t, "--parallel", "2")
	if len(one.files) != 3 || !slices.Equal(one.files, two.files) ||
		one.rows != 3 || two.rows != 3 {
		t.Errorf("report of two copies: %q, %d rows; of one: %q, %d rows",
			two.files, two.rows, one.files, one.rows)
	}
	if one.coverage == "" || one.coverage != two.coverage {
		t.Errorf("coverage of two copies: %q, of one: %q", two.coverage,
			one.coverage)
	}
	if one.profile != two.profile {
		t.Errorf("coverage.out of two copies:\n%s\nof one:\n%s",
			two.profile, one.profile)
	}
	p.Must(t, "down", "-v")
}

// TestIntegration_OneShot: the coverage report restarts the application
// without the one-shot service it depends on, as migrations. stend ps --json
// names the addresses, and stend db finds the sidecar.
func TestIntegration_OneShot(t *testing.T) {
	p := newProject(t)
	t.Cleanup(func() { standtest.Remove(t, p.ID("")) })
	file := filepath.Join(p.Dir, "docker-compose.yml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	const deps, database = "    depends_on:\n", "\n  postgres:\n"
	if strings.Count(string(data), deps) != 1 ||
		strings.Count(string(data), database) != 1 {
		t.Fatalf("%s: want one depends_on and one postgres", file)
	}
	standtest.WriteFile(t, file, strings.NewReplacer(
		deps, deps+"      seed: { condition: service_completed_successfully }\n",
		database, "\n  seed:\n    image: postgres:17-alpine\n"+
			"    command: [\"echo\", \"seed ran\"]\n"+
			"    networks: [orders]\n"+database).Replace(string(data)))
	if r := p.report(t); r.coverage == "" {
		t.Error("no coverage report")
	}
	if log := p.Must(t, "logs", "seed").Stdout; strings.Count(log,
		"seed ran") != 1 {
		t.Errorf("the one-shot service did not run once:\n%s", log)
	}

	var stands []struct{ ID, UI, App string }
	out := p.Must(t, "ps", "--json").Stdout
	if err := json.Unmarshal([]byte(out), &stands); err != nil {
		t.Fatalf("stend ps --json: %v\n%s", err, out)
	}
	ui, app := p.addrs(t, p.ID(""))
	if len(stands) != 1 || stands[0].ID != p.ID("") || stands[0].UI != ui ||
		stands[0].App != app {
		t.Errorf("stend ps --json: %+v, want %s at %s, %s", stands, p.ID(""),
			ui, app)
	}
	if out := p.Must(t, "db", "query", "SELECT 41+1 AS n").Stdout; !strings.
		Contains(out, "42") {
		t.Errorf("stend db query: %s", out)
	}
	p.Must(t, "down", "-v")
}

// TestIntegration_GitSource runs the same tests from a shared repository of
// tests, whose manifest names the sources by a git URL: they are built from
// the clone in sources_dir.
func TestIntegration_GitSource(t *testing.T) {
	b := standtest.Setup(t)
	tmp := t.TempDir()

	// The repository of the application, a bare one in a directory: no
	// network.
	app := filepath.Join(tmp, "app")
	standtest.CopyFixture(t, app)
	git(t, app, "init", "--quiet", "--initial-branch=main")
	git(t, app, "add", "--all", "--force")
	git(t, app, "commit", "--quiet", "--message", "orders-api")
	remote := filepath.Join(tmp, "remote", "orders-api.git")
	git(t, tmp, "clone", "--quiet", "--bare", app, remote)
	repo := "file://" + remote

	// stend does not clone: the clone of this machine is in sources_dir.
	src := filepath.Join(tmp, "src")
	git(t, tmp, "clone", "--quiet", repo, filepath.Join(src, "orders-api"))
	p := &project{&standtest.Project{Name: "orders-api-" + standtest.Random(),
		Home: filepath.Join(tmp, "home")}}
	standtest.WriteFile(t, filepath.Join(p.Home, "config.yaml"),
		"sources_dir: "+src+"\n")

	// The shared repository: a workspace whose projects hold the tests of
	// applications kept elsewhere.
	shared := filepath.Join(tmp, "e2e")
	standtest.WriteFile(t, filepath.Join(shared, ".stend", "workspace.yaml"),
		"# The image of stend for every project of the workspace.\n"+
			"stend:\n  image: "+b.Image+"\n")
	p.Dir = filepath.Join(shared, "orders-api")
	if err := os.CopyFS(filepath.Join(p.Dir, "e2e"),
		os.DirFS(filepath.Join(fixture, "e2e"))); err != nil {
		t.Fatal(err)
	}
	compose, err := os.ReadFile(filepath.Join(fixture, "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	standtest.WriteFile(t, filepath.Join(p.Dir, "docker-compose.yml"),
		string(compose))
	standtest.WriteFile(t, filepath.Join(p.Dir, ".stend", "stend.yaml"),
		manifest(t, "project: "+p.Name, `source: { git: "`+repo+`" }`))

	r := p.Up(t, "")
	want := "[INFO] sources: " + filepath.Join(src, "orders-api")
	if !strings.Contains(r.Stderr, want) {
		t.Errorf("stend up: no %q in the output:\n%s", want, r.Stderr)
	}
	checkFiles(t, src, filepath.Join("orders-api", "bin", "orders-api"))
	p.Must(t, "suite")
	if got := p.customers(t, p.ID("")); len(got) != 1 {
		t.Errorf("payments of %q, want one", got)
	}

	// stend ps in the root of the workspace shows its stands.
	ps := (&standtest.Project{Dir: shared, Home: p.Home}).Must(t, "ps").Stdout
	if want := p.ID("") + " (orders-api)"; !strings.Contains(ps, want) {
		t.Errorf("stend ps in the workspace: no %q in\n%s", want, ps)
	}

	p.Must(t, "down", "-v")
	standtest.CheckGone(t, p.ID(""))
	p.checkNoState(t, "default")
}

// TestIntegration_NoSource works on a stand whose compose file requires
// sources that this machine no longer knows: ps, logs, exec, restart,
// remigrate and down do without them. The restart keeps the data and
// remigrate drops it. Without a stand down has nothing to remove, and logs
// says that the stand is not up.
func TestIntegration_NoSource(t *testing.T) {
	p := newProject(t)
	src := filepath.Join(t.TempDir(), "orders-api")
	standtest.CopyFixture(t, src)
	standtest.WriteFile(t, filepath.Join(p.Dir, ".stend", "stend.yaml"),
		manifest(t, "project: orders-api",
			`source: { git: "https://git.example.invalid/orders-api.git" }`))
	path := filepath.Join(p.Dir, "docker-compose.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const optional, required = "${STEND_SOURCE:-.}",
		"${STEND_SOURCE:?the sources are missing}"
	if !strings.Contains(string(data), optional) {
		t.Fatalf("%s: want %s", path, optional)
	}
	standtest.WriteFile(t, path,
		strings.ReplaceAll(string(data), optional, required))

	down := func(want string) {
		t.Helper()
		if got := p.Must(t, "down", "-v").Stdout; got != want {
			t.Errorf("stend down -v: %q, want %q", got, want)
		}
	}
	id := p.ID("")
	none := "no stand " + id + " here: nothing to remove\n"
	down(none)
	r := p.Run(t, "logs")
	if r.Err == nil || !strings.Contains(r.Stderr, "the stand "+id+
		" is not up") {
		t.Errorf("stend logs without a stand: %s", r)
	}

	p.Up(t, "", "--source", src)
	started := filepath.Join(p.Dir, ".stend", "state", "envs", "default",
		"started.json")
	if err := os.Remove(started); err != nil {
		t.Fatal(err)
	}
	psql := func(query string) string {
		t.Helper()
		return strings.TrimSpace(p.Must(t, "exec", "postgres", "--", "psql",
			"-U", "orders", "-d", "orders", "-qtAc", query).Stdout)
	}
	const count = "SELECT count(*) FROM orders"
	psql("INSERT INTO orders (customer, amount, status) " +
		"VALUES ('c', 1, 'new')")
	const ready = "orders-api listens on :8080"
	if logs := p.Must(t, "logs", "app").Stdout; strings.Count(logs,
		ready) != 1 {
		t.Errorf("stend logs app: want one %q in\n%s", ready, logs)
	}

	out := p.Must(t, "restart").Stdout
	if !strings.HasPrefix(out, id+": app is restarted\n") {
		t.Errorf("stend restart:\n%s", out)
	}
	_, app := p.addrs(t, id)
	if !strings.Contains(out, app) {
		t.Errorf("stend restart: no address %s in\n%s", app, out)
	}
	var orders []struct{}
	getJSON(t, app+"/orders", &orders)
	if len(orders) != 1 {
		t.Errorf("%d orders after restart, want 1", len(orders))
	}
	if logs := p.Must(t, "logs", "app").Stdout; strings.Count(logs,
		ready) != 2 {
		t.Errorf("stend logs app after restart: want two %q in\n%s", ready,
			logs)
	}

	out = p.Must(t, "remigrate").Stdout
	if want := id + ": the database is remigrated\n"; out != want {
		t.Errorf("stend remigrate: %q, want %q", out, want)
	}
	if got := psql(count); got != "0" {
		t.Errorf("%s orders after remigrate, want 0", got)
	}

	down(id + " is down, its volumes and state removed\n")
	standtest.CheckGone(t, id)
	down(none)
}

// manifest returns .stend/stend.yaml of the fixture for a project of a
// shared repository: its project and source lines replaced by project and
// source.
func manifest(t *testing.T, project, source string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixture, ".stend", "stend.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m := string(data)
	for old, line := range map[string]string{
		"project: orders-api\n": project + "\n",
		"source: .\n":           source + "\n",
	} {
		if strings.Count(m, old) != 1 {
			t.Fatalf("%s/.stend/stend.yaml: want one line %q", fixture, old)
		}
		m = strings.Replace(m, old, line, 1)
	}
	return m
}

// git runs git with args in dir, without the settings of this machine.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), standtest.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=stend",
		"GIT_AUTHOR_EMAIL=stend@example.invalid", "GIT_COMMITTER_NAME=stend",
		"GIT_COMMITTER_EMAIL=stend@example.invalid")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// TestIntegration_Prune removes the stand of a checkout that was deleted
// while the stand ran. stend prune looks at every stand of the machine: the
// test answers yes only when the stand of this test is the only one it
// lists, and no otherwise.
func TestIntegration_Prune(t *testing.T) {
	p := newProject(t)
	p.Up(t, "", "--no-cover")
	if err := os.RemoveAll(p.Dir); err != nil {
		t.Fatalf("delete the checkout: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), standtest.Timeout)
	defer cancel()
	b := standtest.Setup(t)
	cmd := exec.CommandContext(ctx, b.Bin, "prune")
	cmd.Dir = b.Dir
	cmd.Env = standtest.Environ(p.Home)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(stdout)
	listed, out, asked := pruneList(br)
	answer := "n\n"
	if asked && slices.Equal(listed, []string{p.ID("")}) {
		answer = "y\n"
	}
	_, _ = io.WriteString(stdin, answer)
	_ = stdin.Close()
	rest, _ := io.ReadAll(br)
	out += string(rest)
	err = cmd.Wait()
	t.Logf("stend prune: %v, answered %q\n%s", err, strings.TrimSpace(answer),
		out)
	if answer != "y\n" || err != nil {
		t.Fatalf("stend prune lists %q, want only %s; answered %q: %v\n"+
			"stdout:\n%s\nstderr:\n%s", listed, p.ID(""),
			strings.TrimSpace(answer), err, out, stderr.String())
	}
	if !strings.Contains(out, p.ID("")+" removed") {
		t.Errorf("stend prune: no %q in\n%s", p.ID("")+" removed", out)
	}
	standtest.CheckGone(t, p.ID(""))
}

// pruneList reads the output of stend prune up to its question and returns
// the stands it lists, the output so far, and whether it asked.
func pruneList(br *bufio.Reader) (listed []string, out string,
	asked bool) {
	var b strings.Builder
	for {
		line, err := br.ReadString('\n')
		b.WriteString(line)
		if strings.Contains(line, "[y/N]") {
			return listed, b.String(), true
		}
		if f := strings.Fields(line); strings.HasPrefix(line, "  ") &&
			len(f) > 0 {
			listed = append(listed, f[0])
		}
		if err != nil {
			return listed, b.String(), false
		}
	}
}
