package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
)

// script is a Runner that answers each docker command by its line: the
// arguments without the global flags of compose, as "compose up -d" or
// "ps --all ..." for docker itself. It records the commands.
type script struct {
	mu     sync.Mutex
	calls  []call
	answer func(line string) reply
}

// call is a recorded command.
type call struct {
	line  string
	files []string // --file of compose
	env   []string
	cmd   Cmd
}

func (s *script) run(_ context.Context, c Cmd) (int, error) {
	line, files := commandLine(c.Args)
	s.mu.Lock()
	s.calls = append(s.calls, call{line: line, files: files, env: c.Env,
		cmd: c})
	s.mu.Unlock()
	var r reply
	if s.answer != nil {
		r = s.answer(line)
	}
	if c.Stdout != nil {
		_, _ = io.WriteString(c.Stdout, r.stdout)
	}
	if c.Stderr != nil {
		_, _ = io.WriteString(c.Stderr, r.stderr)
	}
	return r.code, r.err
}

// lines returns the lines of the recorded commands.
func (s *script) lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var lines []string
	for _, c := range s.calls {
		lines = append(lines, c.line)
	}
	return lines
}

// find returns the first recorded command whose line starts with prefix.
func (s *script) find(t *testing.T, prefix string) call {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.calls {
		if strings.HasPrefix(c.line, prefix) {
			return c
		}
	}
	t.Fatalf("no command %q in %q", prefix, s.lines())
	return call{}
}

// commandLine returns args of docker without the global flags of compose,
// joined by spaces, and the compose files they name.
func commandLine(args []string) (string, []string) {
	if len(args) == 0 || args[0] != "compose" {
		return strings.Join(args, " "), nil
	}
	var files []string
	i := 1
	for ; i < len(args); i++ {
		switch args[i] {
		case "--project-name", "--project-directory", "--env-file",
			"--profile":
			i++
			continue
		case "--file":
			i++
			files = append(files, args[i])
			continue
		}
		break
	}
	return strings.Join(append([]string{"compose"}, args[i:]...), " "), files
}

// ownerCheck is the line of the check of the stand's containers.
const ownerCheck = `ps --all --filter label=com.docker.compose.project=` +
	`stend-orders-api --format {{.Label "stend.io/managed"}}` + "\t" +
	`{{.Label "com.docker.compose.project.working_dir"}}`

// psLines returns the output of docker compose ps for containers of the
// services, each with state and health.
func psLines(state, health string, services ...string) string {
	return psLinesAt(state, health, "", services...)
}

// psLinesAt is psLines with the ports 8080 and 8081 of every service
// published at addr, host:port; none for an empty addr.
func psLinesAt(state, health, addr string, services ...string) string {
	var pubs []publisher
	if host, port, err := net.SplitHostPort(addr); err == nil {
		p, _ := strconv.Atoi(port)
		for _, target := range []int{8080, 8081} {
			pubs = append(pubs, publisher{URL: host, TargetPort: target,
				PublishedPort: p, Protocol: "tcp"})
		}
	}
	var b strings.Builder
	for _, s := range services {
		data, _ := json.Marshal(container{ID: "id-" + s,
			Name: "orders-api-" + s + "-1", Service: s, State: state, Health: health, Publishers: pubs})
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}

// healthy answers the commands of a stand whose services run and are
// healthy, with addr as the address of every published port and cfg as the
// config of its compose files. Other commands succeed without output.
func healthy(cfg, addr string) func(line string) reply {
	return func(line string) reply {
		switch {
		case line == "compose version --short":
			return reply{stdout: "2.30.0\n"}
		case line == "compose config --format json":
			return reply{stdout: cfg}
		case strings.HasPrefix(line, "compose ps "):
			services := strings.Fields(strings.TrimPrefix(line,
				"compose ps --all --format json"))
			return reply{stdout: psLinesAt("running", "healthy", addr,
				services...)}
		}
		return reply{}
	}
}

// healthServer is a test server of the health checks of the application
// and the sidecar: it answers status to every request and records the
// paths.
type healthServer struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	paths  []string
}

func newHealthServer(t *testing.T) *healthServer {
	h := &healthServer{status: http.StatusOK}
	h.Server = httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.paths = append(h.paths, r.URL.Path)
			w.WriteHeader(h.status)
		}))
	t.Cleanup(h.Close)
	return h
}

func (h *healthServer) addr() string {
	return strings.TrimPrefix(h.URL, "http://")
}

func (h *healthServer) seen() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.paths)
}

// driverStand returns the default stand of a project in root whose compose
// files are testdata/config.json: the application has a health check, the
// files do not describe the sidecar.
func driverStand(root string) *environ.Env {
	return &environ.Env{
		Manifest: &manifest.Manifest{
			Paths:   manifest.Paths{Root: root},
			Project: "orders-api",
			Dir:     ".",
			Compose: manifest.Compose{Files: []string{"docker-compose.yml"}},
			App: manifest.App{Service: "app", Port: 8080,
				Health: "/health"},
			Stend:  manifest.Stend{Service: "stend", Port: 8081},
			Report: ".stend/state/report",
		},
		Environ: []string{"PATH=/usr/bin"},
	}
}

func testConfig(t *testing.T) string {
	t.Helper()
	return string(mustRead(t, filepath.Join("testdata", "config.json")))
}

// describedConfig is the config of compose files that describe the sidecar.
const describedConfig = `{"name": "orders-api", "services": {
	"app": {"image": "orders-api", "ports": [{"target": 8080,
		"published": "8080"}]},
	"stend": {"image": "ghcr.io/assanoff/stend:1.4.0", "ports": [
		{"target": 8081, "published": "8081"}]}}}`

func TestDriver_Provision(t *testing.T) {
	root := t.TempDir()
	env := driverStand(root)
	env.Source = "/src/orders-api"
	env.Cover = true
	env.Manifest.Coverage = &manifest.Coverage{Dir: "/covdata"}
	// left by Restart: up gives the stand of the files
	writeFile(t, filepath.Join(env.StateDir(), "env-app.yml"), "services: {}\n")

	h := newHealthServer(t)
	answer := healthy(testConfig(t), h.addr())
	s := &script{answer: func(line string) reply {
		if line == "compose build" {
			return reply{stdout: "built app\n", stderr: "a warning\n"}
		}
		return answer(line)
	}}
	var progress bytes.Buffer
	d := &Driver{Runner: s.run, Version: "v1.4.0", Progress: &progress,
		poll: time.Millisecond}
	if err := d.Provision(context.Background(), env); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"compose version --short",
		ownerCheck,
		"compose config --format json",
		"compose build",
		"compose up -d",
		"compose ps --all --format json app stend",
	}
	if got := s.lines(); !slices.Equal(got, want) {
		t.Errorf("commands:\n got %q\nwant %q", got, want)
	}

	project := filepath.Join(root, "docker-compose.yml")
	override := filepath.Join(env.StateDir(), OverrideFile)
	sidecarFile := filepath.Join(env.StateDir(), SidecarFile)
	config := s.find(t, "compose config")
	if !slices.Equal(config.files, []string{project}) {
		t.Errorf("config files = %q, want only the project's", config.files)
	}
	if !slices.Contains(config.env, "STEND_SOURCE=/src/orders-api") {
		t.Errorf("config environment lacks STEND_SOURCE: %q", config.env)
	}
	for _, prefix := range []string{"compose build", "compose up",
		"compose ps"} {
		got := s.find(t, prefix).files
		if want := []string{project, override, sidecarFile}; !slices.Equal(got,
			want) {
			t.Errorf("%s files:\n got %q\nwant %q", prefix, got, want)
		}
	}
	if !strings.Contains(progress.String(), "built app\na warning\n") {
		t.Errorf("progress = %q, want the output of build", progress.String())
	}
	if got := h.seen(); !slices.Equal(got, []string{"/health", "/api/health"}) {
		t.Errorf("health checks = %q, want /health and /api/health", got)
	}

	if got := stateFiles(t, env); !slices.Equal(got,
		[]string{"covdata", OverrideFile, SidecarFile}) {
		t.Errorf("state directory = %q", got)
	}
	fi, err := os.Stat(override)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("mode of the override file = %v, want 0644", fi.Mode())
	}
	data := mustRead(t, override)
	if !strings.Contains(string(data), "GOCOVERDIR: /covdata") {
		t.Errorf("override file without coverage:\n%s", data)
	}
	for dir, mode := range map[string]os.FileMode{
		env.CoverDir():  0o777,
		env.ReportDir(): 0o755,
		filepath.Join(env.ReportDir(), "coverage"): 0o755,
	} {
		fi, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.IsDir() || fi.Mode().Perm() != mode {
			t.Errorf("%s: mode %v, want a directory with %v", dir, fi.Mode(),
				mode)
		}
	}
}

// TestDriver_Provision_Counters checks that up drops the coverage counters
// of another binary, and keeps those of the binary that runs.
func TestDriver_Provision_Counters(t *testing.T) {
	tests := []struct {
		name  string
		files []string // in the directory of the counters
		fresh bool
	}{
		{name: "none"},
		{name: "of the binary that runs",
			files: []string{"covmeta.a", "covcounters.a.1.1"}},
		{name: "of an earlier binary", fresh: true,
			files: []string{"covmeta.a", "covcounters.a.1.1", "covmeta.b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := driverStand(t.TempDir())
			env.Cover = true
			env.Manifest.Coverage = &manifest.Coverage{Dir: "/covdata"}
			for _, f := range tt.files {
				writeFile(t, filepath.Join(env.CoverDir(), f), "x")
			}
			h := newHealthServer(t)
			s := &script{answer: healthy(testConfig(t), h.addr())}
			d := &Driver{Runner: s.run, Version: "v1.4.0",
				poll: time.Millisecond}
			if err := d.Provision(context.Background(), env); err != nil {
				t.Fatal(err)
			}
			lines := s.lines()
			i := slices.Index(lines, "compose up -d")
			var want []string
			if tt.fresh {
				want = []string{"compose stop app", "compose restart --no-deps app",
					"compose ps --all --format json app"}
			}
			after := slices.DeleteFunc(slices.Clone(lines[i+1:]),
				func(l string) bool {
					return l == "compose ps --all --format json app stend"
				})
			if !slices.Equal(after, want) {
				t.Errorf("commands after up %q, want %q", lines[i+1:], want)
			}
			entries, err := os.ReadDir(env.CoverDir())
			if err != nil {
				t.Fatal(err)
			}
			if left := len(entries); tt.fresh && left != 0 ||
				!tt.fresh && left != len(tt.files) {
				t.Errorf("%d files left of %q", left, tt.files)
			}
		})
	}
}

// TestDriver_Provision_SharedMounts checks the warning of a copy whose
// services, other than the application, write to directories of this
// machine: every copy writes there.
func TestDriver_Provision_SharedMounts(t *testing.T) {
	data := t.TempDir()
	file := filepath.Join(t.TempDir(), "init.sql")
	writeFile(t, file, "")
	cfg := `{"services": {
		"app": {"build": {}, "ports": [{"target": 8080}],
			"networks": {"default": null},
			"volumes": [{"type": "bind", "source": "` + data + `",
				"target": "/data"}]},
		"postgres": {"image": "postgres:17", "volumes": [
			{"type": "bind", "source": "` + data + `", "target": "/pg"},
			{"type": "bind", "source": "` + data + `", "target": "/ro",
				"read_only": true},
			{"type": "bind", "source": "` + file + `", "target": "/i.sql"},
			{"type": "volume", "source": "pgdata", "target": "/v"}]}}}`
	for _, name := range []string{"", "b"} {
		env := driverStand(t.TempDir())
		env.Name = name
		h := newHealthServer(t)
		s := &script{answer: healthy(cfg, h.addr())}
		var progress bytes.Buffer
		d := &Driver{Runner: s.run, Version: "v1.4.0", Progress: &progress,
			poll: time.Millisecond}
		if err := d.Provision(context.Background(), env); err != nil {
			t.Fatal(err)
		}
		want := ""
		if name != "" {
			want = "[WARN] postgres mounts " + data + ": every stand of " +
				"the project writes there, as this copy does\n"
		}
		if got := progress.String(); got != want {
			t.Errorf("stand %q: progress %q, want %q", name, got, want)
		}
	}
}

func TestDriver_Provision_DescribedSidecar(t *testing.T) {
	root := t.TempDir()
	env := driverStand(root)
	// a sidecar generated earlier
	writeFile(t, filepath.Join(env.StateDir(), SidecarFile), "services: {}\n")
	writeFile(t, filepath.Join(env.StateDir(), "postgres.env"), "DB_HOST=x\n")

	h := newHealthServer(t)
	s := &script{answer: healthy(describedConfig, h.addr())}
	// (devel): a described sidecar needs no image of this binary
	d := &Driver{Runner: s.run, Version: "(devel)", poll: time.Millisecond}
	if err := d.Provision(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(root, "docker-compose.yml"),
		filepath.Join(env.StateDir(), OverrideFile)}
	if got := s.find(t, "compose up").files; !slices.Equal(got, want) {
		t.Errorf("up files:\n got %q\nwant %q", got, want)
	}
	if got := stateFiles(t, env); !slices.Equal(got,
		[]string{OverrideFile}) {
		t.Errorf("state directory = %q, want only the override file", got)
	}
	// the report of the stand exists for the mount of the override file
	if fi, err := os.Stat(env.ReportDir()); err != nil || !fi.IsDir() {
		t.Errorf("report directory: %v", err)
	}
	if _, err := os.Stat(env.CoverDir()); !os.IsNotExist(err) {
		t.Errorf("counters directory without coverage: %v", err)
	}
}

func TestDriver_Provision_Errors(t *testing.T) {
	tests := []struct {
		name string
		fail string // the line that fails
		r    reply
		cfg  string
		// the error and the last command run
		want, last string
	}{
		{
			name: "old compose", fail: "compose version",
			r:    reply{stdout: "2.20.0\n"},
			want: "too old", last: "compose version --short",
		},
		{
			name: "config", fail: "compose config",
			r:    reply{code: 15, stderr: "yaml: line 3: bad indentation"},
			want: "docker compose config: yaml: line 3: bad indentation",
			last: "compose config --format json",
		},
		{
			name: "no application", cfg: `{"services": {"web": {}}}`,
			want: `app.service: the compose files have no service "app"`,
			last: "compose config --format json",
		},
		{
			name: "build", fail: "compose build",
			r:    reply{code: 1, stderr: "failed to solve: no Dockerfile"},
			want: "docker compose build: failed to solve", last: "compose build",
		},
		{
			name: "up", fail: "compose up",
			r: reply{code: 1, stderr: "Error response from daemon: port " +
				"is already allocated"},
			want: "docker compose up: Error response", last: "compose up -d",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := driverStand(t.TempDir())
			cfg := tt.cfg
			if cfg == "" {
				cfg = testConfig(t)
			}
			answer := healthy(cfg, "127.0.0.1:1")
			s := &script{answer: func(line string) reply {
				if tt.fail != "" && strings.HasPrefix(line, tt.fail) {
					return tt.r
				}
				return answer(line)
			}}
			d := &Driver{Runner: s.run, Version: "v1.4.0"}
			err := d.Provision(context.Background(), env)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			lines := s.lines()
			if got := lines[len(lines)-1]; got != tt.last {
				t.Errorf("last command = %q, want %q", got, tt.last)
			}
		})
	}
}

func TestDriver_Provision_NoImage(t *testing.T) {
	env := driverStand(t.TempDir())
	s := &script{answer: healthy(testConfig(t), "127.0.0.1:1")}
	d := &Driver{Runner: s.run, Version: "(devel)"}
	err := d.Provision(context.Background(), env)
	if err == nil || !strings.Contains(err.Error(), "stend.image") {
		t.Fatalf("err = %v, want an error naming stend.image", err)
	}
	if slices.Contains(s.lines(), "compose up -d") {
		t.Errorf("up ran without an image of the sidecar")
	}
}

func TestDriver_Foreign(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")

	// the label stend.io/managed and the working directory of each
	// container
	stend := func(dirs ...string) string {
		var b strings.Builder
		for _, d := range dirs {
			b.WriteString("true\t" + d + "\n")
		}
		return b.String()
	}
	tests := []struct {
		name      string
		dirs      string // the output of the check
		want      string // in the error; "" for none
		gone      bool
		unmanaged bool
	}{
		{name: "no containers"},
		{name: "this directory", dirs: stend(root, root)},
		{name: "through a link", dirs: stend(link)},
		{
			name: "another checkout", dirs: stend(root, other),
			want: "the stand stend-orders-api belongs to " + other +
				", with the same project name: run stend there, or start a " +
				"copy here with --name, as stend up --name b or stend test " +
				"--name b",
		},
		{
			name: "gone", dirs: stend(gone), gone: true,
			want: "the stand stend-orders-api was started in " + gone +
				", which is gone: remove it with stend prune, or start a " +
				"copy here with --name, as stend up --name b or stend test " +
				"--name b",
		},
		{
			name: "started by hand", unmanaged: true,
			dirs: stend(other) + "\t" + root + "\n",
			want: "the compose project stend-orders-api has containers " +
				"that stend did not start (no label stend.io/managed): " +
				"stend leaves them alone; remove them, or start a copy " +
				"here with --name, as stend up --name b or stend test --name b",
		},
	}
	methods := []struct {
		name string
		do   func(d *Driver, env *environ.Env) error
		// the command that changes the stand
		change string
	}{
		{"Provision", func(d *Driver, env *environ.Env) error {
			return d.Provision(context.Background(), env)
		}, "compose up -d"},
		{"Destroy", func(d *Driver, env *environ.Env) error {
			return d.Destroy(context.Background(), env, true)
		}, "compose down --remove-orphans --volumes"},
		{"Restart", func(d *Driver, env *environ.Env) error {
			return d.Restart(context.Background(), env, "app", nil)
		}, "compose up -d --no-deps --force-recreate app"},
		// not a change, but it would show the stand of the other one
		{"Services", func(d *Driver, env *environ.Env) error {
			_, err := d.Services(context.Background(), env)
			return err
		}, "compose ps --all --format json"},
	}
	for _, m := range methods {
		for _, tt := range tests {
			t.Run(m.name+"/"+tt.name, func(t *testing.T) {
				h := newHealthServer(t)
				answer := healthy(testConfig(t), h.addr())
				s := &script{answer: func(line string) reply {
					if line == ownerCheck {
						return reply{stdout: tt.dirs}
					}
					return answer(line)
				}}
				d := &Driver{Runner: s.run, Version: "v1.4.0",
					poll: time.Millisecond}
				err := m.do(d, driverStand(root))
				changed := slices.Contains(s.lines(), m.change)
				if tt.want == "" {
					if err != nil || !changed {
						t.Fatalf("err = %v, ran %q", err, s.lines())
					}
					return
				}
				var fe *ForeignError
				if !errors.As(err, &fe) || !errors.Is(err, environ.ErrForeign) {
					t.Fatalf("err = %v, want a *ForeignError", err)
				}
				if err.Error() != tt.want {
					t.Errorf("err:\n got %s\nwant %s", err, tt.want)
				}
				if fe.ID != "stend-orders-api" || fe.Gone != tt.gone ||
					fe.Unmanaged != tt.unmanaged {
					t.Errorf("err = %+v", fe)
				}
				if changed {
					t.Errorf("the stand of another directory changed: %q",
						s.lines())
				}
			})
		}
	}
}

func TestDriver_Foreign_CheckFails(t *testing.T) {
	s := &script{answer: func(line string) reply {
		if line == ownerCheck {
			return reply{code: 1, stderr: "Cannot connect to the Docker " +
				"daemon at unix:///var/run/docker.sock"}
		}
		return reply{}
	}}
	d := &Driver{Runner: s.run}
	err := d.Destroy(context.Background(), driverStand(t.TempDir()), false)
	want := "docker ps: Cannot connect to the Docker daemon"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if got := s.lines(); !slices.Equal(got, []string{ownerCheck}) {
		t.Errorf("commands %q", got)
	}
}

func TestDriver_Wait(t *testing.T) {
	// at answers ps with services in state and health whose ports are
	// published at the address of the health checks
	at := func(state, health string, services ...string) func(string) string {
		return func(addr string) string {
			return psLinesAt(state, health, addr, services...)
		}
	}
	tests := []struct {
		name string
		// the answer of ps, given the address of the health checks; the
		// status of the health checks
		ps     func(addr string) string
		status int
		health string // app.health
		// in the error; "" for none
		want []string
		// the commands after up
		lines []string
	}{
		{
			name:  "ready",
			ps:    at("running", "", "app", "stend"),
			lines: []string{"compose ps --all --format json app stend"},
		},
		{
			name: "application without a health check",
			ps:   at("running", "", "app", "stend"), health: "-",
			lines: []string{"compose ps --all --format json app stend"},
		},
		{
			name:   "health check fails",
			ps:     at("running", "", "app", "stend"),
			status: http.StatusServiceUnavailable,
			want: []string{
				"app is not ready after 30ms: GET http://",
				"/health: 503 Service Unavailable; the last lines of its log:\n" +
					"  app | starting\n  app | no database",
				"stend is not ready after 30ms: GET http://",
				"/api/health: 503 Service Unavailable",
			},
		},
		{
			name: "health check of compose",
			ps: func(addr string) string {
				return psLinesAt("running", "starting", addr, "app") +
					psLinesAt("running", "healthy", addr, "stend")
			},
			want: []string{"app is not ready after 30ms: its health check " +
				"is starting"},
		},
		{
			name: "created",
			ps:   at("created", "", "app", "stend"),
			want: []string{"app is not ready after 30ms: the container is " +
				"created", "stend is not ready"},
		},
		{
			name: "no container",
			ps:   at("running", "", "app"),
			want: []string{"stend is not ready after 30ms: no container"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHealthServer(t)
			if tt.status != 0 {
				h.status = tt.status
			}
			s := &script{answer: func(line string) reply {
				switch {
				case strings.HasPrefix(line, "compose ps"):
					return reply{stdout: tt.ps(h.addr())}
				case strings.HasPrefix(line, "compose logs"):
					return reply{stdout: "app | starting\napp | no database\n"}
				}
				return reply{}
			}}
			env := driverStand(t.TempDir())
			if tt.health == "-" {
				env.Manifest.App.Health = ""
			}
			c, err := New(env, s.run)
			if err != nil {
				t.Fatal(err)
			}
			d := &Driver{HealthTimeout: 30 * time.Millisecond,
				poll: 5 * time.Millisecond}
			err = d.wait(context.Background(), c, env, "app", "stend")
			if len(tt.want) == 0 {
				if err != nil {
					t.Fatal(err)
				}
				if got := s.lines(); !slices.Equal(got, tt.lines) {
					t.Errorf("commands:\n got %q\nwant %q", got, tt.lines)
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err lacks %q:\n%s", w, err)
				}
			}
		})
	}
}

// TestDriver_Wait_Fails checks the services that will not get ready: the
// driver does not wait for them.
func TestDriver_Wait_Fails(t *testing.T) {
	tests := []struct {
		name string
		ps   string
		logs reply
		want string
	}{
		{
			name: "exited",
			ps: `{"Service": "app", "State": "exited", "ExitCode": 3}` +
				"\n" + psLines("running", "", "stend"),
			logs: reply{stdout: "panic: no config\n"},
			want: "app exited with code 3; the last lines of its log:\n" +
				"  panic: no config",
		},
		{
			name: "dead with an empty log",
			ps:   `{"Service": "app", "State": "dead", "ExitCode": 137}` + "\n",
			want: "app exited with code 137; the last lines of its log:\n" +
				"  (the log is empty)",
		},
		{
			name: "exited, no log",
			ps:   `{"Service": "app", "State": "exited", "ExitCode": 1}`,
			logs: reply{code: 1, stderr: "Cannot connect to the Docker daemon"},
			want: "app exited with code 1; the last lines of its log:\n" +
				"  (no log: docker compose logs: Cannot connect to the " +
				"Docker daemon)",
		},
		{
			name: "application port not published",
			ps:   psLines("running", "", "app", "stend"),
			want: "app.health: port 8080 of app is not published on this " +
				"machine; stend checks it from this machine: publish the " +
				"port in the compose files",
		},
		{
			name: "sidecar port not published",
			ps: psLinesAt("running", "", "127.0.0.1:1", "app") +
				psLines("running", "", "stend"),
			want: "stend.port: port 8081 of stend is not published",
		},
		{
			name: "bad ps",
			ps:   "{not json",
			want: "docker compose ps: invalid character",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &script{answer: func(line string) reply {
				switch {
				case strings.HasPrefix(line, "compose ps"):
					return reply{stdout: tt.ps}
				case strings.HasPrefix(line, "compose logs"):
					return tt.logs
				}
				return reply{}
			}}
			env := driverStand(t.TempDir())
			c, err := New(env, s.run)
			if err != nil {
				t.Fatal(err)
			}
			// an hour: the test ends only if the driver does not wait;
			// the health check of the application never answers
			d := &Driver{HealthTimeout: time.Hour, Client: &http.Client{
				Transport: roundTrip(func(*http.Request) (*http.Response,
					error) {
					return nil, errors.New("unreachable")
				}),
			}}
			err = d.wait(context.Background(), c, env, "app", "stend")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestDriver_Wait_Becomes(t *testing.T) {
	h := newHealthServer(t)
	var n int
	s := &script{answer: func(line string) reply {
		switch {
		case strings.HasPrefix(line, "compose ps"):
			n++
			if n < 3 {
				return reply{stdout: psLinesAt("running", "starting",
					h.addr(), "app")}
			}
			return reply{stdout: psLinesAt("running", "healthy", h.addr(),
				"app")}
		}
		return reply{}
	}}
	env := driverStand(t.TempDir())
	c, err := New(env, s.run)
	if err != nil {
		t.Fatal(err)
	}
	d := &Driver{poll: time.Millisecond}
	if err := d.wait(context.Background(), c, env, "app"); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("looked %d times, want 3", n)
	}
}

func TestDriver_Wait_Canceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &script{answer: func(line string) reply {
		cancel()
		return reply{stdout: psLines("created", "", "app")}
	}}
	env := driverStand(t.TempDir())
	c, err := New(env, s.run)
	if err != nil {
		t.Fatal(err)
	}
	d := &Driver{}
	err = d.wait(ctx, c, env, "app")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestDriver_Destroy(t *testing.T) {
	root := t.TempDir()
	env := driverStand(root)
	for _, f := range []string{SidecarFile, OverrideFile, "env-worker.yml",
		"env-app.yml", "postgres.env"} {
		writeFile(t, filepath.Join(env.StateDir(), f), "services: {}\n")
	}
	if err := os.MkdirAll(filepath.Join(env.StateDir(), "env-dir.yml"),
		0o755); err != nil {
		t.Fatal(err)
	}
	for _, volumes := range []bool{false, true} {
		s := &script{}
		d := &Driver{Runner: s.run}
		if err := d.Destroy(context.Background(), env, volumes); err != nil {
			t.Fatal(err)
		}
		down := "compose down --remove-orphans"
		if volumes {
			down += " --volumes"
		}
		if got := s.lines(); !slices.Equal(got, []string{ownerCheck, down}) {
			t.Errorf("volumes %v: commands %q", volumes, got)
		}
		state := env.StateDir()
		want := []string{filepath.Join(root, "docker-compose.yml"),
			filepath.Join(state, OverrideFile), filepath.Join(state, SidecarFile),
			filepath.Join(state, "env-app.yml"),
			filepath.Join(state, "env-worker.yml")}
		c := s.find(t, "compose down")
		if !slices.Equal(c.files, want) {
			t.Errorf("files:\n got %q\nwant %q", c.files, want)
		}
		// the services of a profile that COMPOSE_PROFILES of stend up
		// turned on go too: compose leaves out those of the other profiles
		if !strings.Contains(strings.Join(c.cmd.Args, " "),
			" --profile * down ") {
			t.Errorf("down: %q, want all profiles", c.cmd.Args)
		}
	}
	// the state stays
	if got := len(stateFiles(t, env)); got != 6 {
		t.Errorf("state directory has %d files, want 6", got)
	}
}

// TestDriver_Logs_All reads the log of the whole stand by its project name
// alone: with its files compose leaves out the services of the profiles
// that are not on. The log of one service needs no such care.
func TestDriver_Logs_All(t *testing.T) {
	for _, tt := range []struct {
		service, line string
		files         int
	}{
		{"", "compose logs --tail 5", 0},
		{"grafana", "compose logs --tail 5 grafana", 1},
	} {
		s := &script{}
		d := &Driver{Runner: s.run}
		err := d.Logs(t.Context(), driverStand(t.TempDir()), tt.service,
			io.Discard, environ.LogsOptions{Tail: 5})
		if err != nil {
			t.Fatal(err)
		}
		c := s.find(t, "compose logs")
		if c.line != tt.line || len(c.files) != tt.files ||
			!slices.Contains(c.cmd.Args, "stend-orders-api") {
			t.Errorf("service %q: %q, want %q with %d files", tt.service,
				c.cmd.Args, tt.line, tt.files)
		}
	}
}

func TestDriver_Destroy_Fails(t *testing.T) {
	s := &script{answer: func(line string) reply {
		if strings.HasPrefix(line, "compose down") {
			return reply{code: 1, stderr: "network in use"}
		}
		return reply{}
	}}
	d := &Driver{Runner: s.run}
	err := d.Destroy(context.Background(), driverStand(t.TempDir()), false)
	want := "docker compose down: network in use\n" +
		"docker compose down: network in use"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}

	// docker itself fails: nothing to try without the files
	s = &script{answer: func(line string) reply {
		if strings.HasPrefix(line, "compose down") {
			return reply{code: -1, err: errors.New("no docker")}
		}
		return reply{}
	}}
	d = &Driver{Runner: s.run}
	err = d.Destroy(context.Background(), driverStand(t.TempDir()), false)
	if err == nil || !strings.Contains(err.Error(), "no docker") ||
		len(s.lines()) != 2 {
		t.Fatalf("err = %v, commands %q", err, s.lines())
	}
}

// TestDriver_Destroy_BrokenFiles removes a stand whose compose files compose
// no longer takes: by its project name alone.
func TestDriver_Destroy_BrokenFiles(t *testing.T) {
	root := t.TempDir()
	env := driverStand(root)
	writeFile(t, filepath.Join(env.StateDir(), OverrideFile), "services: {}\n")
	n := 0
	s := &script{answer: func(line string) reply {
		if strings.HasPrefix(line, "compose down") {
			if n++; n == 1 {
				return reply{code: 15, stderr: `service "app" has neither ` +
					`an image nor a build context specified`}
			}
		}
		return reply{}
	}}
	var progress bytes.Buffer
	d := &Driver{Runner: s.run, Progress: &progress}
	if err := d.Destroy(context.Background(), env, true); err != nil {
		t.Fatal(err)
	}
	down := "compose down --remove-orphans --volumes"
	if got := s.lines(); !slices.Equal(got, []string{ownerCheck, down, down}) {
		t.Fatalf("commands %q", got)
	}
	s.mu.Lock()
	bare := s.calls[2]
	s.mu.Unlock()
	if len(bare.files) != 0 || !slices.Contains(bare.cmd.Args,
		"stend-orders-api") {
		t.Errorf("second down: %q, want the project name without files",
			bare.cmd.Args)
	}
	want := "[WARN] compose failed with the files of the stand " +
		"stend-orders-api; removing it by its project name\n"
	if !strings.Contains(progress.String(), want) {
		t.Errorf("progress %q, want %q", progress.String(), want)
	}
}

// TestDriver_Destroy_NoFiles removes a stand whose project directory has
// lost the compose files compose takes by default: by its project name
// alone, after the owner check.
func TestDriver_Destroy_NoFiles(t *testing.T) {
	env := driverStand(t.TempDir())
	env.Manifest.Compose.Files = nil
	writeFile(t, filepath.Join(env.StateDir(), OverrideFile), "services: {}\n")
	s := &script{}
	var progress bytes.Buffer
	d := &Driver{Runner: s.run, Progress: &progress}
	if err := d.Destroy(context.Background(), env, false); err != nil {
		t.Fatal(err)
	}
	down := "compose down --remove-orphans"
	if got := s.lines(); !slices.Equal(got, []string{ownerCheck, down}) {
		t.Fatalf("commands %q", got)
	}
	s.mu.Lock()
	bare := s.calls[1]
	s.mu.Unlock()
	if len(bare.files) != 0 || !slices.Contains(bare.cmd.Args,
		"stend-orders-api") {
		t.Errorf("down: %q, want the project name without files",
			bare.cmd.Args)
	}
	want := "compose.files: not set, and " + env.Manifest.Paths.Root +
		" has none of compose.yaml"
	if !strings.Contains(progress.String(), want) ||
		!strings.HasSuffix(progress.String(), "; removing the stand "+
			"stend-orders-api by its project name\n") {
		t.Errorf("progress %q, want %q and the stand", progress.String(),
			want)
	}

	// a stand of another directory stays
	s = &script{answer: func(line string) reply {
		if line == ownerCheck {
			return reply{stdout: "true\t/elsewhere\n"}
		}
		return reply{}
	}}
	d = &Driver{Runner: s.run}
	var foreign *ForeignError
	if err := d.Destroy(context.Background(), env, true); !errors.As(err,
		&foreign) {
		t.Fatalf("err = %v, want a ForeignError", err)
	}
	if got := s.lines(); !slices.Equal(got, []string{ownerCheck}) {
		t.Errorf("commands %q, want the owner check alone", got)
	}
}

func TestDriver_Restart(t *testing.T) {
	root := t.TempDir()
	env := driverStand(root)
	h := newHealthServer(t)
	s := &script{answer: healthy("", h.addr())}
	d := &Driver{Runner: s.run, poll: time.Millisecond}
	ctx := context.Background()
	vars := map[string]string{"FEATURE_X": "on", "TOKEN": "a$b",
		"EMPTY": ""}
	if err := d.Restart(ctx, env, "app", vars); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(env.StateDir(), "env-app.yml")
	// compose reads on as the string, as every value written so
	want := "# Written by stend for the stand stend-orders-api when it restarted " +
		"app with this environment; up removes it.\n" +
		"services:\n  app:\n    environment:\n      EMPTY: \"\"\n" +
		"      FEATURE_X: on\n      TOKEN: a$$b\n"
	if got := string(mustRead(t, file)); got != want {
		t.Errorf("environment file:\n got %s\nwant %s", got, want)
	}
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode())
	}
	lines := []string{
		ownerCheck,
		"compose up -d --no-deps --force-recreate app",
		"compose ps --all --format json app",
	}
	if got := s.lines(); !slices.Equal(got, lines) {
		t.Errorf("commands:\n got %q\nwant %q", got, lines)
	}
	files := []string{filepath.Join(root, "docker-compose.yml"), file}
	if got := s.find(t, "compose up").files; !slices.Equal(got, files) {
		t.Errorf("up files:\n got %q\nwant %q", got, files)
	}

	// back to the environment of the compose files
	s.calls = nil
	if err := d.Restart(ctx, env, "app", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("environment file is left: %v", err)
	}
	files = files[:1]
	if got := s.find(t, "compose up").files; !slices.Equal(got, files) {
		t.Errorf("up files:\n got %q\nwant %q", got, files)
	}
	// again: nothing to remove
	if err := d.Restart(ctx, env, "app", map[string]string{}); err != nil {
		t.Fatal(err)
	}
}

// TestDriver_Restart_Values reads the environment file of Restart back as
// compose does: every value is the string given, also one that YAML would
// take for null, a bool or a number, or that holds a newline or a #.
func TestDriver_Restart_Values(t *testing.T) {
	values := []string{"null", "~", "", "true", "no", "on", "007", "1e3",
		"0x1F", "a\nb", "# not a comment", "a #b", "a: b", "- x", "'q'",
		`"dq"`, "a$b", "$$", "${HOME}", " lead", "trail ", "привет"}
	vars := map[string]string{}
	for i, v := range values {
		vars[fmt.Sprintf("V%02d", i)] = v
	}
	env := driverStand(t.TempDir())
	if err := writeEnvFile(env, "app", vars); err != nil {
		t.Fatal(err)
	}
	var file struct {
		Services map[string]struct {
			Environment map[string]any `yaml:"environment"`
		} `yaml:"services"`
	}
	data := mustRead(t, filepath.Join(env.StateDir(), "env-app.yml"))
	if err := yaml.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	got := file.Services["app"].Environment
	for k, want := range vars {
		v, ok := got[k].(string)
		// compose reads $$ as $
		if v = strings.ReplaceAll(v, "$$", "$"); !ok || v != want {
			t.Errorf("%s = %#v, want %q", k, got[k], want)
		}
	}
	if len(got) != len(vars) {
		t.Errorf("%d variables, want %d:\n%s", len(got), len(vars), data)
	}
}

func TestDriver_Restart_Fails(t *testing.T) {
	s := &script{answer: func(line string) reply {
		if strings.HasPrefix(line, "compose up") {
			return reply{code: 1, stderr: "no such service: ap"}
		}
		return reply{}
	}}
	d := &Driver{Runner: s.run}
	err := d.Restart(context.Background(), driverStand(t.TempDir()), "ap",
		map[string]string{"A": "1"})
	if err == nil || err.Error() != "docker compose up: no such service: ap" {
		t.Fatalf("err = %v", err)
	}
}

func TestDriver_StopStart(t *testing.T) {
	env := driverStand(t.TempDir())
	h := newHealthServer(t)
	s := &script{answer: healthy("", h.addr())}
	d := &Driver{Runner: s.run, poll: time.Millisecond}
	ctx := context.Background()
	if err := d.Stop(ctx, env, "app"); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, env, "app"); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, env, "postgres"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"compose stop app",
		"compose restart --no-deps app",
		"compose ps --all --format json app",
		"compose restart --no-deps postgres",
		"compose ps --all --format json postgres",
	}
	if got := s.lines(); !slices.Equal(got, want) {
		t.Errorf("commands:\n got %q\nwant %q", got, want)
	}

	s.answer = func(string) reply {
		return reply{code: 1, stderr: "no container to start"}
	}
	err := d.Start(ctx, env, "app")
	if err == nil || !strings.Contains(err.Error(), "no container to start") {
		t.Errorf("Start: err = %v", err)
	}
	err = d.Stop(ctx, env, "app")
	if err == nil || !strings.Contains(err.Error(), "no container to start") {
		t.Errorf("Stop: err = %v", err)
	}
}

// TestDriver_RestartContainer restarts one container and waits until the
// application is ready; the environment of Restart stays in the files.
func TestDriver_RestartContainer(t *testing.T) {
	env := driverStand(t.TempDir())
	envFile := filepath.Join(env.StateDir(), "env-app.yml")
	writeFile(t, envFile, "services: {}\n")
	h := newHealthServer(t)
	s := &script{answer: healthy("", h.addr())}
	d := &Driver{Runner: s.run, poll: time.Millisecond}
	if err := d.RestartContainer(t.Context(), env, "app"); err != nil {
		t.Fatal(err)
	}
	want := []string{"compose restart --no-deps app",
		"compose ps --all --format json app"}
	if got := s.lines(); !slices.Equal(got, want) {
		t.Errorf("commands %q, want %q", got, want)
	}
	if got := s.find(t, "compose restart").files; !slices.Contains(got,
		envFile) {
		t.Errorf("files %q, want %s among them", got, envFile)
	}
	if got := h.seen(); !slices.Equal(got, []string{"/health"}) {
		t.Errorf("health checks %q, want one of the application", got)
	}

	s.answer = func(string) reply {
		return reply{code: 1, stderr: "cannot restart"}
	}
	err := d.RestartContainer(t.Context(), env, "app")
	if err == nil || !strings.Contains(err.Error(), "cannot restart") {
		t.Errorf("err = %v", err)
	}
}

// missingSource answers as compose does for files with
// ${STEND_SOURCE:?no source} while the variable has no value: every command
// with the files fails. Without them the application runs.
func missingSource(addr string) func(c Cmd) reply {
	return func(c Cmd) reply {
		line, files := commandLine(c.Args)
		switch {
		case len(files) > 0 && !slices.ContainsFunc(c.Env,
			func(kv string) bool {
				v, ok := strings.CutPrefix(kv, "STEND_SOURCE=")
				return ok && v != ""
			}):
			return reply{code: 1, stderr: "error while interpolating " +
				"services.app.build.context: required variable " +
				"STEND_SOURCE is missing a value: no source"}
		case strings.HasPrefix(line, "compose ps"):
			return reply{stdout: psLinesAt("running", "", addr, "app")}
		}
		return reply{}
	}
}

// TestDriver_NoSource: the commands that only address the containers of a
// stand work when its compose files need sources that are not known on this
// machine: by the project name, without the files. With a source, of stend
// up or of the environment, they take the files as ever.
func TestDriver_NoSource(t *testing.T) {
	h := newHealthServer(t)
	methods := map[string]func(ctx context.Context, d *Driver,
		env *environ.Env) error{
		"Services": func(ctx context.Context, d *Driver,
			env *environ.Env) error {
			services, err := d.Services(ctx, env)
			if err == nil && len(services) != 1 {
				err = fmt.Errorf("services %+v, want app", services)
			}
			return err
		},
		"Logs": func(ctx context.Context, d *Driver,
			env *environ.Env) error {
			return d.Logs(ctx, env, "app", io.Discard, environ.LogsOptions{})
		},
		"Exec": func(ctx context.Context, d *Driver,
			env *environ.Env) error {
			_, err := d.Exec(ctx, env, "app", []string{"true"},
				environ.Stdio{})
			return err
		},
		"Stop": func(ctx context.Context, d *Driver,
			env *environ.Env) error {
			return d.Stop(ctx, env, "app")
		},
		"Start": func(ctx context.Context, d *Driver,
			env *environ.Env) error {
			return d.Start(ctx, env, "app")
		},
		"RestartContainer": func(ctx context.Context, d *Driver,
			env *environ.Env) error {
			return d.RestartContainer(ctx, env, "app")
		},
		"Destroy": func(ctx context.Context, d *Driver,
			env *environ.Env) error {
			return d.Destroy(ctx, env, true)
		},
	}
	sources := []struct {
		name  string
		set   func(env *environ.Env)
		files bool // the commands get the compose files
	}{
		{"unknown", func(*environ.Env) {}, false},
		{"empty in compose.env", func(env *environ.Env) {
			env.Source = "/src"
			env.Manifest.Compose.Env = map[string]string{
				environ.SourceVar: ""}
		}, false},
		{"of stend up", func(env *environ.Env) { env.Source = "/src" }, true},
		{"in the environment", func(env *environ.Env) {
			env.Environ = append(env.Environ, "STEND_SOURCE=/src")
			vars, err := env.Manifest.Expand(func(name string) (string,
				bool) {
				return "/src", name == environ.SourceVar
			})
			if err != nil {
				t.Fatal(err)
			}
			env.Vars = vars
		}, true},
	}
	for _, src := range sources {
		for method, run := range methods {
			t.Run(src.name+"/"+method, func(t *testing.T) {
				root := t.TempDir()
				writeFile(t, filepath.Join(root, "docker-compose.yml"),
					"services: {app: {build: "+
						"\"${STEND_SOURCE:?no source}\"}}\n")
				env := driverStand(root)
				writeFile(t, filepath.Join(env.StateDir(), OverrideFile),
					"services: {}\n")
				src.set(env)
				s := &script{}
				answer := missingSource(h.addr())
				var progress bytes.Buffer
				d := &Driver{poll: time.Millisecond, Progress: &progress,
					Runner: func(ctx context.Context, c Cmd) (int, error) {
						s.mu.Lock()
						s.answer = func(string) reply { return answer(c) }
						s.mu.Unlock()
						return s.run(ctx, c)
					}}
				if err := run(t.Context(), d, env); err != nil {
					t.Fatal(err)
				}
				if progress.Len() > 0 {
					t.Errorf("progress %q, want none", progress.String())
				}
				got := s.find(t, "compose ")
				if (len(got.files) > 0) != src.files {
					t.Errorf("%q: files %q, want files: %v", got.line,
						got.files, src.files)
				}
				if !slices.Contains(got.cmd.Args, "stend-orders-api") {
					t.Errorf("%q does not name the project", got.cmd.Args)
				}
				if !src.files && slices.Contains(got.cmd.Args,
					"--project-directory") {
					t.Errorf("%q names a project directory", got.cmd.Args)
				}
			})
		}
	}
}

// TestDriver_NoSource_Fails: a down by the project name that fails is not
// tried again, and a restart that recreates the container still needs the
// files.
func TestDriver_NoSource_Fails(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "docker-compose.yml"),
		"services: {app: {build: \"${STEND_SOURCE:?no source}\"}}\n")
	env := driverStand(root)
	s := &script{answer: func(line string) reply {
		if strings.HasPrefix(line, "compose ") {
			return reply{code: 1, stderr: "boom"}
		}
		return reply{}
	}}
	d := &Driver{Runner: s.run}
	err := d.Destroy(t.Context(), env, false)
	if err == nil || err.Error() != "docker compose down: boom" {
		t.Errorf("Destroy: err = %v", err)
	}
	want := []string{ownerCheck, "compose down --remove-orphans"}
	if got := s.lines(); !slices.Equal(got, want) {
		t.Errorf("commands %q, want %q", got, want)
	}
	if err := d.Restart(t.Context(), env, "app", nil); err == nil {
		t.Error("Restart: no error")
	}
	if got := s.find(t, "compose up").files; len(got) == 0 {
		t.Error("Restart: compose up without the files of the stand")
	}
}

// TestDriver_NoService checks that the methods of one service do not take
// all of them: compose stop without a service stops every service. A name
// that starts with a hyphen would be an option of compose.
func TestDriver_NoService(t *testing.T) {
	env := driverStand(t.TempDir())
	s := &script{}
	d := &Driver{Runner: s.run}
	ctx := context.Background()
	for _, service := range []string{"", "a b", "../app", "--follow", "-T"} {
		errs := []error{
			d.Stop(ctx, env, service),
			d.Start(ctx, env, service),
			d.Restart(ctx, env, service, nil),
			d.RestartContainer(ctx, env, service),
		}
		_, err := d.Exec(ctx, env, service, []string{"true"}, environ.Stdio{})
		errs = append(errs, err)
		if service != "" { // the log of all services
			errs = append(errs, d.Logs(ctx, env, service, io.Discard,
				environ.LogsOptions{}))
		}
		for i, err := range errs {
			if err == nil || !strings.Contains(err.Error(), "service") {
				t.Errorf("method %d, service %q: err = %v", i, service, err)
			}
		}
	}
	if len(s.calls) != 0 {
		t.Errorf("ran %q", s.lines())
	}
}

func TestDriver_Exec(t *testing.T) {
	env := driverStand(t.TempDir())
	s := &script{answer: func(line string) reply {
		switch {
		case strings.HasPrefix(line, "compose ps"):
			return reply{stdout: psLines("running", "", "app")}
		case strings.HasPrefix(line, "exec "):
			return reply{stdout: "out\n", stderr: "err\n", code: 3}
		}
		return reply{}
	}}
	d := &Driver{Runner: s.run}
	ctx := context.Background()
	var stdout, stderr bytes.Buffer
	in := strings.NewReader("input")
	code, err := d.Exec(ctx, env, "app", []string{"ls", "-l", "/"},
		environ.Stdio{Stdin: in, Stdout: &stdout, Stderr: &stderr})
	if err != nil || code != 3 {
		t.Fatalf("Exec = %d, %v; want 3, nil", code, err)
	}
	want := []string{"compose ps --all --format json app",
		"exec -i id-app ls -l /"}
	if got := s.lines(); !slices.Equal(got, want) {
		t.Errorf("commands:\n got %q\nwant %q", got, want)
	}
	if stdout.String() != "out\n" || stderr.String() != "err\n" {
		t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
	if s.find(t, "exec ").cmd.Stdin != in {
		t.Errorf("stdin is not passed through")
	}

	// in a terminal, the output dropped
	s.calls = nil
	s.answer = func(line string) reply {
		if strings.HasPrefix(line, "compose ps") {
			return reply{stdout: psLines("running", "", "app")}
		}
		return reply{}
	}
	code, err = d.Exec(ctx, env, "app", []string{"sh"},
		environ.Stdio{TTY: true})
	if err != nil || code != 0 {
		t.Fatalf("Exec = %d, %v; want 0, nil", code, err)
	}
	// the container is known from the exec before
	want = []string{"exec -it id-app sh"}
	if got := s.lines(); !slices.Equal(got, want) {
		t.Errorf("exec in a terminal: %q", got)
	}
}

func TestDriver_Exec_Fails(t *testing.T) {
	tests := []struct {
		name   string
		cmd    []string
		answer func(line string) reply
		want   string
	}{
		{
			name: "no command",
			want: "exec: no command",
		},
		{
			name: "not running", cmd: []string{"true"},
			answer: func(string) reply {
				return reply{stdout: psLines("exited", "", "app")}
			},
			want: "app of the stand stend-orders-api is not running",
		},
		{
			name: "no container", cmd: []string{"true"},
			want: "app of the stand stend-orders-api is not running",
		},
		{
			name: "ps fails", cmd: []string{"true"},
			answer: func(string) reply {
				return reply{code: 1, stderr: "no such service: app"}
			},
			want: "docker compose ps: no such service: app",
		},
		{
			name: "no docker", cmd: []string{"true"},
			answer: func(line string) reply {
				if strings.HasPrefix(line, "compose ps") {
					return reply{stdout: psLines("running", "", "app")}
				}
				return reply{code: -1, err: exec.ErrNotFound}
			},
			want: "docker exec: docker not found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &script{answer: tt.answer}
			d := &Driver{Runner: s.run}
			code, err := d.Exec(context.Background(),
				driverStand(t.TempDir()), "app", tt.cmd, environ.Stdio{})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if code != -1 {
				t.Errorf("code = %d, want -1", code)
			}
			ran := slices.Contains(s.lines(), "exec id-app true")
			if want := tt.name == "no docker"; ran != want {
				t.Errorf("exec ran %v, want %v: %q", ran, want, s.lines())
			}
		})
	}
}

func TestDriver_Logs(t *testing.T) {
	env := driverStand(t.TempDir())
	tests := []struct {
		service string
		opts    environ.LogsOptions
		want    string
	}{
		{"", environ.LogsOptions{}, "compose logs"},
		{"app", environ.LogsOptions{Tail: 10}, "compose logs --tail 10 app"},
		{"stend", environ.LogsOptions{Follow: true},
			"compose logs --follow stend"},
	}
	for _, tt := range tests {
		s := &script{answer: func(string) reply {
			return reply{stdout: "app-1 | ready\n", stderr: "a warning"}
		}}
		d := &Driver{Runner: s.run}
		var out bytes.Buffer
		err := d.Logs(context.Background(), env, tt.service, &out, tt.opts)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.lines(); !slices.Equal(got, []string{tt.want}) {
			t.Errorf("commands %q, want %q", got, tt.want)
		}
		if out.String() != "app-1 | ready\n" {
			t.Errorf("log = %q", out.String())
		}
	}
}

func TestDriver_Logs_End(t *testing.T) {
	env := driverStand(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	s := &script{answer: func(string) reply {
		cancel()
		return reply{code: -1, err: context.Canceled}
	}}
	d := &Driver{Runner: s.run}
	follow := environ.LogsOptions{Follow: true}
	if err := d.Logs(ctx, env, "app", io.Discard, follow); err != nil {
		t.Errorf("follow to the end of ctx: err = %v", err)
	}
	err := d.Logs(ctx, env, "app", io.Discard, environ.LogsOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("without follow: err = %v, want context.Canceled", err)
	}

	s.answer = func(string) reply {
		return reply{code: 1, stderr: "no such service: ap"}
	}
	err = d.Logs(context.Background(), env, "ap", io.Discard, follow)
	if err == nil || err.Error() != "docker compose logs: no such service: ap" {
		t.Errorf("err = %v", err)
	}
}

// TestServiceAddr: the address on this machine of a port that ps shows
// published, as the health checks of ready reach it.
func TestServiceAddr(t *testing.T) {
	pub := func(url string, target, port int, proto string) publisher {
		return publisher{URL: url, TargetPort: target, PublishedPort: port,
			Protocol: proto}
	}
	tests := []struct {
		name string
		pubs []publisher
		want string
	}{
		{"loopback", []publisher{pub("127.0.0.1", 8080, 49153, "tcp")},
			"127.0.0.1:49153"},
		{"any IPv4", []publisher{pub("0.0.0.0", 8080, 28080, "tcp")},
			"127.0.0.1:28080"},
		{"any IPv6", []publisher{pub("::", 8080, 28080, "tcp")},
			"[::1]:28080"},
		{"both, IPv4 first", []publisher{pub("::", 8080, 28080, "tcp"),
			pub("0.0.0.0", 8080, 28080, "tcp")}, "127.0.0.1:28080"},
		{"host", []publisher{pub("192.168.1.5", 8080, 8080, "tcp")},
			"192.168.1.5:8080"},
		{"exposed, not published", []publisher{pub("", 8080, 0, "tcp")}, ""},
		{"udp", []publisher{pub("0.0.0.0", 8080, 28080, "udp")}, ""},
		{"another port", []publisher{pub("0.0.0.0", 9000, 29000, "tcp")}, ""},
		{"none", nil, ""},
	}
	for _, tt := range tests {
		ct := container{Publishers: tt.pubs}
		got, ok := ct.service().Addr(8080)
		if got != tt.want || ok != (tt.want != "") {
			t.Errorf("%s: Addr = %q, %v; want %q", tt.name, got, ok, tt.want)
		}
	}
}

func TestDriver_Services(t *testing.T) {
	root := t.TempDir()
	env := driverStand(root)
	writeFile(t, filepath.Join(env.StateDir(), OverrideFile), "services: {}\n")
	ps := `{"Service": "stend", "State": "running", "Health": "healthy",` +
		` "Publishers": [{"URL": "127.0.0.1", "TargetPort": 8081,` +
		` "PublishedPort": 49153, "Protocol": "tcp"}, {"URL": "",` +
		` "TargetPort": 8080, "PublishedPort": 0, "Protocol": "tcp"}]}` + "\n" +
		`{"Service": "worker", "State": "exited", "ExitCode": 2,` +
		` "Publishers": []}` + "\n" +
		`{"Service": "app", "State": "running", "Publishers": [` +
		`{"URL": "::", "TargetPort": 9000, "PublishedPort": 19000,` +
		` "Protocol": "udp"},` +
		`{"URL": "::", "TargetPort": 8080, "PublishedPort": 18080,` +
		` "Protocol": "tcp"},` +
		`{"URL": "0.0.0.0", "TargetPort": 8080, "PublishedPort": 18080,` +
		` "Protocol": "tcp"},` +
		`{"URL": "0.0.0.0", "TargetPort": 9000, "PublishedPort": 19000,` +
		` "Protocol": "udp"}]}` + "\n" +
		`{"Service": "dns", "State": "running", "Publishers": [` +
		`{"URL": "::", "TargetPort": 53, "PublishedPort": 5353,` +
		` "Protocol": "udp"}]}` + "\n"
	s := &script{answer: func(line string) reply {
		if line == "compose ps --all --format json" {
			return reply{stdout: ps}
		}
		return reply{}
	}}
	d := &Driver{Runner: s.run}
	got, err := d.Services(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	want := []environ.Service{
		{Name: "app", State: "running", Ports: []environ.Port{
			{Target: 8080, Protocol: "tcp", Addr: "127.0.0.1:18080"},
			{Target: 9000, Protocol: "udp", Addr: "127.0.0.1:19000"},
		}},
		{Name: "dns", State: "running", Ports: []environ.Port{
			{Target: 53, Protocol: "udp", Addr: "[::1]:5353"},
		}},
		{Name: "stend", State: "running", Health: "healthy",
			Ports: []environ.Port{
				{Target: 8081, Protocol: "tcp", Addr: "127.0.0.1:49153"},
			}},
		{Name: "worker", State: "exited", ExitCode: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("services:\n got %+v\nwant %+v", got, want)
	}
	if l := s.lines(); !slices.Equal(l, []string{ownerCheck,
		"compose ps --all --format json"}) {
		t.Errorf("commands %q", l)
	}
	files := []string{filepath.Join(root, "docker-compose.yml"),
		filepath.Join(env.StateDir(), OverrideFile)}
	if got := s.find(t, "compose ps").files; !slices.Equal(got, files) {
		t.Errorf("ps files:\n got %q\nwant %q", got, files)
	}
}

func TestDriver_Services_None(t *testing.T) {
	s := &script{}
	d := &Driver{Runner: s.run}
	got, err := d.Services(context.Background(), driverStand(t.TempDir()))
	if err != nil || len(got) != 0 {
		t.Errorf("Services = %+v, %v; want none", got, err)
	}
}

func TestDriver_Services_Fails(t *testing.T) {
	s := &script{answer: func(line string) reply {
		if strings.HasPrefix(line, "compose ps") {
			return reply{code: 1, stderr: "no configuration file provided"}
		}
		return reply{}
	}}
	d := &Driver{Runner: s.run}
	_, err := d.Services(context.Background(), driverStand(t.TempDir()))
	want := "docker compose ps: no configuration file provided"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestDriver_BadStand(t *testing.T) {
	env := driverStand(t.TempDir())
	env.Name = "Bad_Name"
	s := &script{}
	d := &Driver{Runner: s.run}
	ctx := context.Background()
	_, execErr := d.Exec(ctx, env, "app", []string{"true"}, environ.Stdio{})
	_, servicesErr := d.Services(ctx, env)
	for i, err := range []error{
		d.Provision(ctx, env),
		d.Destroy(ctx, env, false),
		d.Restart(ctx, env, "app", nil),
		d.Stop(ctx, env, "app"),
		d.Start(ctx, env, "app"),
		execErr,
		d.Logs(ctx, env, "app", io.Discard, environ.LogsOptions{}),
		servicesErr,
	} {
		if err == nil || !strings.Contains(err.Error(), "--name") {
			t.Errorf("method %d: err = %v, want an error about --name", i, err)
		}
	}
	if len(s.calls) != 0 {
		t.Errorf("ran %q", s.lines())
	}
}

// TestDriver_StateDir checks a state directory that cannot be read or
// made.
func TestDriver_StateDir(t *testing.T) {
	root := t.TempDir()
	env := driverStand(root)
	// .stend/state is a file
	writeFile(t, filepath.Join(root, ".stend", "state"), "")
	s := &script{answer: healthy(testConfig(t), "127.0.0.1:1")}
	d := &Driver{Runner: s.run, Version: "v1.4.0"}
	ctx := context.Background()
	if err := d.Provision(ctx, env); err == nil {
		t.Error("Provision: no error")
	}
	if err := d.Restart(ctx, env, "app", map[string]string{"A": "1"}); err == nil {
		t.Error("Restart: no error")
	}
	if err := d.Stop(ctx, env, "app"); err == nil {
		t.Error("Stop: no error")
	}
	if slices.ContainsFunc(s.lines(), func(l string) bool {
		return strings.HasPrefix(l, "compose up") ||
			strings.HasPrefix(l, "compose stop")
	}) {
		t.Errorf("the stand changed: %q", s.lines())
	}
}

func TestParsePS(t *testing.T) {
	tests := []struct {
		name string
		data string
		want []container
		err  bool
	}{
		{name: "none", data: ""},
		{
			name: "lines",
			data: `{"Name": "a-app-1", "Service": "app", "State": "running",` +
				` "Health": "healthy", "Labels": "x=y"}` + "\n" +
				`{"Name": "a-db-1", "Service": "db", "State": "exited",` +
				` "ExitCode": 2}` + "\n",
			want: []container{
				{Name: "a-app-1", Service: "app", State: "running", Labels: "x=y",
					Health: "healthy"},
				{Name: "a-db-1", Service: "db", State: "exited", ExitCode: 2},
			},
		},
		{
			name: "ports",
			data: `{"Service": "app", "State": "running", "Publishers": [` +
				`{"URL": "0.0.0.0", "TargetPort": 8080,` +
				` "PublishedPort": 18080, "Protocol": "tcp"}]}`,
			want: []container{{Service: "app", State: "running",
				Publishers: []publisher{{URL: "0.0.0.0", TargetPort: 8080,
					PublishedPort: 18080, Protocol: "tcp"}}}},
		},
		{name: "empty", data: ""},
		{name: "bad", data: `{"Service": 1}`, err: true},
		{name: "array of compose before 2.21",
			data: `[{"Service": "app", "State": "running"}]`, err: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePS([]byte(tt.data))
			if tt.err {
				if err == nil {
					t.Fatalf("no error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}
