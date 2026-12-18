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
// test ends, also when the test fails. Nothing else on the machine is
// touched.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fixture is the project every stand is made of.
const fixture = "testdata/orders-api"

// timeout bounds one command of stend, docker or git.
const timeout = 10 * time.Minute

// projectLabel is the label of the compose project on its containers,
// networks, volumes and built images.
const projectLabel = "com.docker.compose.project"

// The stend binary of this checkout and the image of the sidecars, built
// once by the first test that needs them (see setup).
var (
	setupOnce sync.Once
	setupErr  error
	stendBin  string
	image     string
	// tmpDir holds the binary and the context of the image.
	tmpDir string
	// emptyDir is the working directory of the commands: no compose file
	// or .env is read there.
	emptyDir string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if image != "" {
		out, err := docker(context.Background(), "image", "rm", image)
		if err != nil {
			fmt.Fprintf(os.Stderr, "remove the image %s: %v\n%s", image,
				err, out)
		}
	}
	if tmpDir != "" {
		_ = os.RemoveAll(tmpDir)
	}
	os.Exit(code)
}

// setup builds the stend binary of this checkout and its image, tagged
// stend-test:<random>, from Dockerfile.local, or fails the test.
func setup(t *testing.T) {
	t.Helper()
	setupOnce.Do(func() { setupErr = build() })
	if setupErr != nil {
		t.Fatal(setupErr)
	}
}

func build() error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		return err
	}
	if tmpDir, err = os.MkdirTemp("", "stend-docker-"); err != nil {
		return err
	}
	emptyDir = filepath.Join(tmpDir, "empty")
	if err := os.Mkdir(emptyDir, 0o755); err != nil {
		return err
	}
	bin := filepath.Join(tmpDir, "stend")
	if err := goBuild(ctx, root, bin); err != nil {
		return err
	}
	arch, err := docker(ctx, "version", "--format", "{{.Server.Arch}}")
	if err != nil {
		return fmt.Errorf("docker version: %w\n%s", err, arch)
	}
	imageDir := filepath.Join(tmpDir, "image")
	err = goBuild(ctx, root, filepath.Join(imageDir, "build", "stend"),
		"GOOS=linux", "GOARCH="+strings.TrimSpace(arch), "CGO_ENABLED=0")
	if err != nil {
		return err
	}
	tag := "stend-test:" + random()
	out, err := docker(ctx, "build", "--quiet", "--file",
		filepath.Join(root, "Dockerfile.local"), "--tag", tag, imageDir)
	if err != nil {
		return fmt.Errorf("docker build: %w\n%s", err, out)
	}
	stendBin, image = bin, tag
	return nil
}

// goBuild builds stend from the module in root into out, with env added.
func goBuild(ctx context.Context, root, out string, env ...string) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", out,
		"./cmd/stend")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), env...)
	if data, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build %s: %w\n%s", out, err, data)
	}
	return nil
}

// docker runs docker with args in emptyDir and returns its output, stdout
// and stderr.
func docker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = emptyDir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// random returns 8 random hex digits.
func random() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// project is a copy of the fixture whose stands run on this machine.
type project struct {
	dir  string // of the project
	name string // the project name, orders-api-<random>
	home string // STEND_HOME of its commands
}

// newProject copies the fixture into a new directory. .stend/local.yaml
// gives it a name of its own and the image of the sidecar.
func newProject(t *testing.T) *project {
	t.Helper()
	setup(t)
	tmp := t.TempDir()
	p := &project{dir: filepath.Join(tmp, "orders-api"),
		name: "orders-api-" + random(), home: filepath.Join(tmp, "home")}
	copyFixture(t, p.dir)
	writeFile(t, filepath.Join(p.dir, ".stend", "local.yaml"),
		"# This checkout: a project name of its own, and the image of\n"+
			"# stend built from the checkout under test.\n"+
			"project: "+p.name+"\n"+
			"stend:\n  image: "+image+"\n")
	return p
}

// copyFixture copies the fixture into dir, which must not exist.
func copyFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.CopyFS(dir, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}
}

// writeFile writes a file and the directories above it.
func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// id returns the compose project of the stand name: stend-<project>, or
// stend-<project>_<name> for a copy.
func (p *project) id(name string) string {
	if name == "" {
		return "stend-" + p.name
	}
	return "stend-" + p.name + "_" + name
}

// result is what a command of stend did.
type result struct {
	stdout, stderr string
	err            error
}

// String shows the result for a failure message.
func (r result) String() string {
	return fmt.Sprintf("%v\nstdout:\n%s\nstderr:\n%s", r.err, r.stdout,
		r.stderr)
}

// command returns the command of stend with args in the project
// directory (-C).
func (p *project) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, stendBin,
		append([]string{"-C", p.dir}, args...)...)
	cmd.Dir = emptyDir
	cmd.Env = environ(p.home)
	return cmd
}

// run runs stend with args in the project directory. The log of the test
// gets what it shows on stdout; stderr, with the output of the builds and
// of compose, only goes into a failure message.
func (p *project) run(t *testing.T, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := p.command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	t.Logf("stend %s: %v\n%s", strings.Join(args, " "), err, stdout.String())
	return result{stdout: stdout.String(), stderr: stderr.String(), err: err}
}

// must runs stend with args in the project directory and fails the test
// when it fails.
func (p *project) must(t *testing.T, args ...string) result {
	t.Helper()
	r := p.run(t, args...)
	if r.err != nil {
		t.Fatalf("stend %s: %s", strings.Join(args, " "), r)
	}
	return r
}

// environ returns the environment of stend: that of the test without the
// variables of stend and compose a shell may have set, with home as
// STEND_HOME.
func environ(home string) []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "STEND_") ||
			strings.HasPrefix(kv, "COMPOSE_")
	})
	return append(env, "STEND_HOME="+home)
}

// up starts the stand name ("" is the default stand) with args added to
// stend up. The stand is removed when the test ends, also when it fails.
func (p *project) up(t *testing.T, name string, args ...string) result {
	t.Helper()
	id := p.id(name)
	t.Cleanup(func() { remove(t, id) })
	if name != "" {
		args = append(args, "--name", name)
	}
	r := p.must(t, append([]string{"up"}, args...)...)
	if !strings.Contains(r.stdout, id+" is up") {
		t.Errorf("stend up: want %q in the output:\n%s", id+" is up",
			r.stdout)
	}
	return r
}

// remove removes the compose project id with its containers, networks and
// volumes and the images compose built for it, whatever state a failed
// test left it in: by its name, without compose files, as stend prune
// does.
func remove(t *testing.T, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := docker(ctx, "compose", "--project-name", id, "down",
		"--volumes", "--remove-orphans")
	if err != nil {
		t.Errorf("remove the stand %s: %v\n%s", id, err, out)
	}
	out, err = docker(ctx, "image", "ls", "--filter",
		"label="+projectLabel+"="+id, "--format", "{{.Repository}}:{{.Tag}}")
	if err != nil {
		t.Errorf("images of the stand %s: %v\n%s", id, err, out)
		return
	}
	if images := strings.Fields(out); len(images) > 0 {
		out, err := docker(ctx, append([]string{"image", "rm"}, images...)...)
		if err != nil {
			t.Errorf("remove the images of the stand %s: %v\n%s", id, err,
				out)
		}
	}
}

// checkGone checks that no container, network or volume of the compose
// project id is left.
func checkGone(t *testing.T, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	filter := "label=" + projectLabel + "=" + id
	for _, args := range [][]string{
		{"container", "ls", "--all", "--quiet", "--filter", filter},
		{"network", "ls", "--quiet", "--filter", filter},
		{"volume", "ls", "--quiet", "--filter", filter},
	} {
		out, err := docker(ctx, args...)
		if err != nil {
			t.Errorf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
			continue
		}
		if left := strings.Fields(out); len(left) > 0 {
			t.Errorf("the stand %s left %d %s(s): %v", id, len(left),
				args[0], left)
		}
	}
}

// fixedPorts are the host ports of the fixture's docker-compose.yml.
var fixedPorts = []string{"48080", "45432"}

// checkReplaced checks that the stand id uses none of the fixed names and
// host ports of the fixture's docker-compose.yml: its containers, networks
// and volumes are named after the compose project, and its ports are
// published on ephemeral ports of 127.0.0.1.
func checkReplaced(t *testing.T, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	filter := "label=" + projectLabel + "=" + id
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
		out, err := docker(ctx, c.args...)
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
	out, err := docker(ctx, "container", "ls", "--filter", filter, "--format",
		"{{.Ports}}")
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
	out := p.must(t, "ps").stdout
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
	r := p.up(t, "")
	for _, want := range []string{"UI", "app"} {
		if !strings.Contains(r.stdout, "  "+want+" ") {
			t.Errorf("stend up: no %s in the output:\n%s", want, r.stdout)
		}
	}
	checkReplaced(t, p.id(""))

	p.must(t, "suite", "--report")
	checkFiles(t, filepath.Join(p.dir, ".stend", "state", "report"),
		"index.html", "report.json", filepath.Join("coverage", "index.html"))
	if got := p.customers(t, p.id("")); len(got) != 1 {
		t.Errorf("payments of %q, want one", got)
	}
	// The matrix of 00.feature started the application with FEATURE of
	// each pass, and with its own environment after the suite.
	_, app := p.addrs(t, p.id(""))
	var f struct {
		Feature string `json:"feature"`
	}
	getJSON(t, app+"/feature", &f)
	if f.Feature != "" {
		t.Errorf("FEATURE = %q after the suite, want none", f.Feature)
	}
	// Again: 00.feature finds the order of the first run gone, truncated
	// through the querier of the sidecar.
	p.must(t, "suite")
	p.commands(t)

	p.must(t, "down", "-v")
	checkGone(t, p.id(""))
	p.checkNoState(t, "default")
}

// commands checks the commands of the default stand, which is up: exec
// exits with the code of its command, logs shows the log of a service, up
// again keeps the data, and another checkout of the project cannot touch
// the stand.
func (p *project) commands(t *testing.T) {
	t.Helper()
	r := p.run(t, "exec", "app", "--", "sh", "-c", "exit 3")
	var ee *exec.ExitError
	if !errors.As(r.err, &ee) || ee.ExitCode() != 3 {
		t.Errorf("stend exec: %s\nwant exit status 3", r)
	}
	logs := p.must(t, "logs", "-n", "20", "app").stdout
	if !strings.Contains(logs, "orders-api listens on :8080") {
		t.Errorf("stend logs -n 20 app:\n%s", logs)
	}

	p.up(t, "")
	_, app := p.addrs(t, p.id(""))
	var orders []struct {
		ID int `json:"id"`
	}
	getJSON(t, app+"/orders", &orders)
	if len(orders) != 1 {
		t.Errorf("after up again: orders %v, want the one of the suite",
			orders)
	}

	other := &project{dir: filepath.Join(t.TempDir(), "orders-api"),
		name: p.name, home: p.home}
	copyFixture(t, other.dir)
	local, err := os.ReadFile(filepath.Join(p.dir, ".stend", "local.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(other.dir, ".stend", "local.yaml"),
		string(local))
	r = other.run(t, "down", "-v")
	want := "the stand " + p.id("") + " belongs to " + p.dir
	if r.err == nil || !strings.Contains(r.stderr, want) {
		t.Errorf("stend down in another checkout: %s\nwant %q", r, want)
	}
}

// checkNoState checks that the state directory of the stand name is gone,
// as down -v leaves it.
func (p *project) checkNoState(t *testing.T, name string) {
	t.Helper()
	state := filepath.Join(p.dir, ".stend", "state", "envs", name)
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
	p.up(t, "a")
	p.up(t, "b")
	checkReplaced(t, p.id("a"))
	checkReplaced(t, p.id("b"))

	names := []string{"a", "b"}
	results := make([]result, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			results[i] = p.run(t, "suite", "--report", "--name", name)
		})
	}
	wg.Wait()
	for i, r := range results {
		if r.err != nil {
			t.Errorf("stend suite --name %s: %s", names[i], r)
		}
	}
	if t.Failed() {
		return
	}

	var paid []string
	for _, name := range names {
		report := filepath.Join(p.dir, ".stend", "state", "envs", name,
			"report")
		checkFiles(t, report, "index.html", "report.json",
			filepath.Join("coverage", "index.html"))
		got := p.customers(t, p.id(name))
		if len(got) != 1 {
			t.Errorf("%s: payments of %q, want one", p.id(name), got)
		}
		paid = append(paid, got...)
	}
	if len(paid) == 2 && paid[0] == paid[1] {
		t.Errorf("both copies paid for the customer %s", paid[0])
	}

	for _, name := range names {
		p.must(t, "down", "-v", "--name", name)
		checkGone(t, p.id(name))
		p.checkNoState(t, name)
	}
}

// TestIntegration_GitSource runs the same tests from a shared repository of
// tests, whose manifest names the sources by a git URL: they are built from
// the clone in sources_dir.
func TestIntegration_GitSource(t *testing.T) {
	setup(t)
	tmp := t.TempDir()

	// The repository of the application, a bare one in a directory: no
	// network.
	app := filepath.Join(tmp, "app")
	copyFixture(t, app)
	git(t, app, "init", "--quiet", "--initial-branch=main")
	git(t, app, "add", "--all", "--force")
	git(t, app, "commit", "--quiet", "--message", "orders-api")
	remote := filepath.Join(tmp, "remote", "orders-api.git")
	git(t, tmp, "clone", "--quiet", "--bare", app, remote)
	repo := "file://" + remote

	// stend does not clone: the clone of this machine is in sources_dir.
	src := filepath.Join(tmp, "src")
	git(t, tmp, "clone", "--quiet", repo, filepath.Join(src, "orders-api"))
	p := &project{name: "orders-api-" + random(),
		home: filepath.Join(tmp, "home")}
	writeFile(t, filepath.Join(p.home, "config.yaml"),
		"sources_dir: "+src+"\n")

	// The shared repository: a workspace whose projects hold the tests of
	// applications kept elsewhere.
	shared := filepath.Join(tmp, "e2e")
	writeFile(t, filepath.Join(shared, ".stend", "workspace.yaml"),
		"# The image of stend for every project of the workspace.\n"+
			"stend:\n  image: "+image+"\n")
	p.dir = filepath.Join(shared, "orders-api")
	if err := os.CopyFS(filepath.Join(p.dir, "e2e"),
		os.DirFS(filepath.Join(fixture, "e2e"))); err != nil {
		t.Fatal(err)
	}
	compose, err := os.ReadFile(filepath.Join(fixture, "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(p.dir, "docker-compose.yml"), string(compose))
	writeFile(t, filepath.Join(p.dir, ".stend", "stend.yaml"),
		manifest(t, "project: "+p.name, `source: { git: "`+repo+`" }`))

	r := p.up(t, "")
	want := "[INFO] sources: " + filepath.Join(src, "orders-api")
	if !strings.Contains(r.stderr, want) {
		t.Errorf("stend up: no %q in the output:\n%s", want, r.stderr)
	}
	checkFiles(t, src, filepath.Join("orders-api", "bin", "orders-api"))
	p.must(t, "suite")
	if got := p.customers(t, p.id("")); len(got) != 1 {
		t.Errorf("payments of %q, want one", got)
	}

	// stend ps in the root of the workspace shows its stands.
	ps := (&project{dir: shared, home: p.home}).must(t, "ps").stdout
	if want := p.id("") + " (orders-api)"; !strings.Contains(ps, want) {
		t.Errorf("stend ps in the workspace: no %q in\n%s", want, ps)
	}

	p.must(t, "down", "-v")
	checkGone(t, p.id(""))
	p.checkNoState(t, "default")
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
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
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
	p.up(t, "", "--no-cover")
	if err := os.RemoveAll(p.dir); err != nil {
		t.Fatalf("delete the checkout: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, stendBin, "prune")
	cmd.Dir = emptyDir
	cmd.Env = environ(p.home)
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
	if asked && slices.Equal(listed, []string{p.id("")}) {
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
			"stdout:\n%s\nstderr:\n%s", listed, p.id(""),
			strings.TrimSpace(answer), err, out, stderr.String())
	}
	if !strings.Contains(out, p.id("")+" removed") {
		t.Errorf("stend prune: no %q in\n%s", p.id("")+" removed", out)
	}
	checkGone(t, p.id(""))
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
