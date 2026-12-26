package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/stand"
	"github.com/assanoff/stend/internal/version"
)

// fakeDriver is an environ.Driver that records its calls, as
// "<method> <stand ID> [args]", and answers Services from services by the
// ID of the stand. errs fail a call: by "<method> <ID>", else by method.
// exec, when set, answers Exec with the exit code of cmd; hook, when set,
// sees every call as it is recorded, with mu held. The copies of a parallel
// run call it at the same time.
type fakeDriver struct {
	mu       sync.Mutex // of calls, envs and services
	calls    []string
	envs     []*environ.Env // of the calls
	services map[string][]environ.Service
	errs     map[string]error
	exec     func(service string, cmd []string, s environ.Stdio) int
	hook     func(method string, args []string)
}

func (d *fakeDriver) record(method string, env *environ.Env,
	args ...string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls,
		strings.Join(append([]string{method, env.ID()}, args...), " "))
	d.envs = append(d.envs, env)
	if d.hook != nil {
		d.hook(method, args)
	}
	if err, ok := d.errs[method+" "+env.ID()]; ok {
		return err
	}
	return d.errs[method]
}

func (d *fakeDriver) Provision(_ context.Context, env *environ.Env) error {
	return d.record("Provision", env)
}

func (d *fakeDriver) Destroy(_ context.Context, env *environ.Env,
	volumes bool) error {
	if volumes {
		return d.record("Destroy", env, "volumes")
	}
	return d.record("Destroy", env)
}

// Restart records the vars as name=value, sorted by name.
func (d *fakeDriver) Restart(_ context.Context, env *environ.Env,
	service string, vars map[string]string) error {
	return d.record("Restart", env, append([]string{service},
		varArgs(vars)...)...)
}

func (d *fakeDriver) Stop(_ context.Context, env *environ.Env,
	service string) error {
	return d.record("Stop", env, service)
}

func (d *fakeDriver) Start(_ context.Context, env *environ.Env,
	service string) error {
	return d.record("Start", env, service)
}

func (d *fakeDriver) RestartContainer(_ context.Context, env *environ.Env,
	service string) error {
	return d.record("RestartContainer", env, service)
}

func (d *fakeDriver) Exec(_ context.Context, env *environ.Env, service string,
	cmd []string, s environ.Stdio) (int, error) {
	err := d.record("Exec", env, append([]string{service}, cmd...)...)
	switch {
	case err != nil:
		return -1, err
	case d.exec != nil:
		return d.exec(service, cmd, s), nil
	}
	return 0, nil
}

// Logs records the service, "follow" and "tail=N", and writes a line of the
// log of the service, of app for all services.
func (d *fakeDriver) Logs(_ context.Context, env *environ.Env, service string,
	w io.Writer, opts environ.LogsOptions) error {
	var args []string
	if service != "" {
		args = append(args, service)
	}
	if opts.Follow {
		args = append(args, "follow")
	}
	if opts.Tail > 0 {
		args = append(args, fmt.Sprintf("tail=%d", opts.Tail))
	}
	if err := d.record("Logs", env, args...); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "%s-1  | ready\n", cmp.Or(service, "app"))
	return err
}

func (d *fakeDriver) Services(_ context.Context,
	env *environ.Env) ([]environ.Service, error) {
	if err := d.record("Services", env); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.services[env.ID()], nil
}

// testStands returns stands that work in dir with the driver d, a home
// directory of their own and the build recorded by d as "build <ID>".
// Their output goes to out and errOut.
func testStands(t *testing.T, dir string, d *fakeDriver) (s *stands,
	out, errOut *bytes.Buffer) {
	t.Helper()
	out, errOut = &bytes.Buffer{}, &bytes.Buffer{}
	s = &stands{
		Loader: stand.Loader{Environ: []string{"PATH=/usr/bin"},
			Home: t.TempDir()},
		dir:    dir,
		driver: d,
		driverTo: func(io.Writer) environ.Driver {
			return d
		},
		build: func(_ context.Context, env *environ.Env) error {
			return d.record("build", env)
		},
		buildCoverage: coverage.Build,
		browse: func(url string) error {
			t.Errorf("a browser opened %s", url)
			return errors.New("no browser in the tests")
		},
		stdout: out,
		stderr: errOut,
	}
	return s, out, errOut
}

// minimal is the manifest of a project without sources, build and
// coverage.
const minimal = "project: orders-api\napp: { service: app, port: 8080 }\n"

// upServices are the services of a stand after up: the sidecar and the
// application publish their ports, postgres its own.
var upServices = []environ.Service{
	{Name: "app", State: "running", Ports: []environ.Port{
		{Target: 8080, Protocol: "tcp", Addr: "127.0.0.1:49154"}}},
	{Name: "postgres", State: "running", Health: "healthy",
		Ports: []environ.Port{
			{Target: 5432, Protocol: "tcp", Addr: "127.0.0.1:49155"}}},
	{Name: "stend", State: "running", Health: "healthy",
		Ports: []environ.Port{
			{Target: 8081, Protocol: "tcp", Addr: "127.0.0.1:49153"}}},
}

func TestUp(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": `project: orders-api
source: .
build: { run: [go build ./cmd/orders-api] }
app: { service: app, port: 8080, health: /health }
coverage: { packages: ./... }
vars:
  host: ${HOST:-app}:8080
  only: ${STEND_TEST_ONLY:-unset}
`,
		"e2e/tests/.keep": "",
	})
	// the process has it, the environment stend was started with does not
	t.Setenv("STEND_TEST_ONLY", "from the process")
	d := &fakeDriver{services: map[string][]environ.Service{
		"stend-orders-api_b": upServices}}
	// started in a subdirectory of the project
	s, out, errOut := testStands(t, filepath.Join(root, "e2e", "tests"), d)
	s.Environ = []string{"PATH=/usr/bin", "HOST=gateway"}

	cmd := &upCommand{Name: "b", FixedPorts: true}
	if err := cmd.run(context.Background(), s); err != nil {
		t.Fatal(err)
	}

	want := []string{"build stend-orders-api_b", "Provision stend-orders-api_b",
		"Services stend-orders-api_b"}
	if !slices.Equal(d.calls, want) {
		t.Fatalf("calls %q, want %q", d.calls, want)
	}
	env := d.envs[1]
	if d.envs[0] != env {
		t.Error("the build and Provision got different stands")
	}
	switch {
	case env.Name != "b" || env.Manifest.Paths.Root != root:
		t.Errorf("stand %q of %s", env.Name, env.Manifest.Paths.Root)
	case env.Source != root:
		t.Errorf("Source = %q, want %q", env.Source, root)
	case !env.FixedPorts || !env.Cover:
		t.Errorf("FixedPorts %v, Cover %v; want both", env.FixedPorts,
			env.Cover)
	case !slices.Equal(env.Environ, s.Environ):
		t.Errorf("Environ = %q, want the environment stend started with",
			env.Environ)
	case env.Vars == nil:
		t.Error("no variables of the env files")
	}
	vars := env.Manifest.Vars
	if vars["host"] != "gateway:8080" || vars["only"] != "unset" {
		t.Errorf("vars = %q: want them from the environment stend was "+
			"started with", vars)
	}

	wantOut := `stend-orders-api_b is up
  UI        http://127.0.0.1:49153
  app       http://127.0.0.1:49154
  postgres  127.0.0.1:49155 (5432)
`
	if out.String() != wantOut {
		t.Errorf("output:\n%s\nwant:\n%s", out, wantOut)
	}
	if want := "[INFO] sources: " + root + "\n"; errOut.String() != want {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
	ignore, err := os.ReadFile(filepath.Join(root, ".stend", "state",
		".gitignore"))
	if err != nil || string(ignore) != "*\n" {
		t.Errorf(".stend/state/.gitignore = %q, %v; want *", ignore, err)
	}
}

func TestUp_Flags(t *testing.T) {
	src := t.TempDir()
	tests := []struct {
		name     string
		coverage bool
		cmd      upCommand
		cover    bool
		source   string
	}{
		{name: "defaults"},
		{name: "coverage", coverage: true, cover: true},
		{name: "no cover", coverage: true, cmd: upCommand{NoCover: true}},
		{name: "no cover without coverage", cmd: upCommand{NoCover: true}},
		{name: "source", cmd: upCommand{Source: src}, source: src},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			yaml := minimal
			if tt.coverage {
				yaml += "coverage: {}\n"
			}
			writeProject(t, root, map[string]string{".stend/stend.yaml": yaml})
			d := &fakeDriver{}
			s, out, errOut := testStands(t, root, d)
			if err := tt.cmd.run(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			env := d.envs[0]
			if env.Name != "" || env.ID() != "stend-orders-api" || env.FixedPorts {
				t.Errorf("stand %q, fixed ports %v", env.ID(), env.FixedPorts)
			}
			if env.Cover != tt.cover || env.Source != tt.source {
				t.Errorf("Cover %v, Source %q; want %v, %q", env.Cover,
					env.Source, tt.cover, tt.source)
			}
			if tt.source == "" && errOut.Len() != 0 {
				t.Errorf("stderr without sources: %q", errOut)
			}
			// a stand without services shows its head only
			if out.String() != "stend-orders-api is up\n" {
				t.Errorf("output %q", out)
			}
		})
	}
}

// TestUp_Started checks that the commands after stend up work on the stand
// as up started it, with its flags, not with what the manifest says.
func TestUp_Started(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": minimal + "source: .\ncoverage: {}\n",
		"e2e/tests/.keep":   "",
	})
	src := t.TempDir()
	d := &fakeDriver{services: map[string][]environ.Service{
		"stend-orders-api": upServices}}
	s, _, _ := testStands(t, root, d)

	// before up: the manifest
	env, err := s.find("")
	if err != nil {
		t.Fatal(err)
	}
	if env.Source != root || !env.Cover || env.FixedPorts {
		t.Fatalf("before up: Source %q, Cover %v, FixedPorts %v",
			env.Source, env.Cover, env.FixedPorts)
	}

	cmd := &upCommand{Source: src, NoCover: true, FixedPorts: true}
	if err := cmd.run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	check := func(what string, env *environ.Env) {
		t.Helper()
		if env.Source != src || env.Cover || !env.FixedPorts {
			t.Errorf("%s: Source %q, Cover %v, FixedPorts %v; want those "+
				"of up", what, env.Source, env.Cover, env.FixedPorts)
		}
	}
	env, err = s.find("")
	if err != nil {
		t.Fatal(err)
	}
	check("down, logs, exec and open", env)

	t.Chdir(root)
	tg, err := findTarget("", func() (*stands, error) { return s, nil })
	if err != nil {
		t.Fatal(err)
	}
	check("suite and run", tg.env)

	d.envs = nil
	if err := (&psCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	check("ps", d.envs[0])

	// a copy has its own
	env, err = s.find("b")
	if err != nil {
		t.Fatal(err)
	}
	if env.Source != root || !env.Cover {
		t.Errorf("copy b: Source %q, Cover %v; want the manifest's",
			env.Source, env.Cover)
	}
}

func TestUp_Source(t *testing.T) {
	t.Run("relative --source", func(t *testing.T) {
		root := t.TempDir()
		writeProject(t, root, map[string]string{
			".stend/stend.yaml": minimal, "src/main.go": ""})
		t.Chdir(root)
		d := &fakeDriver{}
		s, _, _ := testStands(t, root, d)
		cmd := &upCommand{Source: "src"}
		if err := cmd.run(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(root, "src")
		if got := d.envs[0].Source; got != want {
			t.Errorf("Source = %q, want %q", got, want)
		}
	})
	t.Run("config.yaml", func(t *testing.T) {
		root, src := t.TempDir(), t.TempDir()
		writeProject(t, root, map[string]string{".stend/stend.yaml": minimal})
		d := &fakeDriver{}
		s, _, _ := testStands(t, root, d)
		writeProject(t, s.Home, map[string]string{
			"config.yaml": "sources: { orders-api: " + src + " }\n"})
		if err := (&upCommand{}).run(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		if d.envs[0].Source != src {
			t.Errorf("Source = %q, want %q", d.envs[0].Source, src)
		}
	})

	tests := []struct {
		name, yaml, want string
	}{
		{"build without sources", minimal + "build: { run: [make] }\n",
			".stend/stend.yaml: source: not set: set sources.orders-api in "},
		{"missing directory", minimal + "source: ../gone\n",
			"source: " + "%s: no such directory"},
		{"git not cloned", minimal + "source: { git: " +
			"https://git.example.org/shop/orders-api.git }\n",
			"has no directory on this machine"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeProject(t, root,
				map[string]string{".stend/stend.yaml": tt.yaml})
			d := &fakeDriver{}
			s, _, _ := testStands(t, root, d)
			err := (&upCommand{}).run(context.Background(), s)
			want := tt.want
			if strings.Contains(want, "%s") {
				want = strings.ReplaceAll(want, "%s",
					filepath.Join(filepath.Dir(root), "gone"))
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if len(d.calls) != 0 {
				t.Errorf("calls %q", d.calls)
			}
		})
	}
}

func TestUp_Errors(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name  string
		files map[string]string // none: no project
		cmd   upCommand
		errs  map[string]error
		want  string
		calls []string
	}{
		{
			name: "missing manifest", files: map[string]string{"x": ""},
			want: "no .stend/stend.yaml here or above: stend init writes " +
				"one, -C names the directory of a project",
		},
		{
			name: "bad name", cmd: upCommand{Name: "Copy_1"},
			want: `--name "Copy_1": use lowercase letters`,
		},
		{
			name: "default name", cmd: upCommand{Name: "default"},
			want: `--name "default" is the default stand`,
		},
		{
			name: "bad manifest",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n"},
			want: ".stend/stend.yaml: app.service: required",
		},
		{
			name: "unset variable",
			files: map[string]string{".stend/stend.yaml": minimal +
				"vars:\n  host: ${STEND_TEST_UNSET}\n"},
			want: "STEND_TEST_UNSET",
		},
		{
			name: "state directory",
			files: map[string]string{".stend/stend.yaml": minimal,
				".stend/state": ""},
			want: "not a directory",
		},
		{
			name: "build", errs: map[string]error{"build": boom},
			want: "boom", calls: []string{"build stend-orders-api"},
		},
		{
			name: "provision", errs: map[string]error{"Provision": boom},
			want: "boom", calls: []string{"build stend-orders-api",
				"Provision stend-orders-api"},
		},
		{
			name: "services", errs: map[string]error{"Services": boom},
			want: "boom", calls: []string{"build stend-orders-api",
				"Provision stend-orders-api", "Services stend-orders-api"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			files := tt.files
			if files == nil {
				files = map[string]string{".stend/stend.yaml": minimal}
			}
			writeProject(t, root, files)
			d := &fakeDriver{errs: tt.errs}
			s, out, _ := testStands(t, root, d)
			err := tt.cmd.run(context.Background(), s)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if !slices.Equal(d.calls, tt.calls) {
				t.Errorf("calls %q, want %q", d.calls, tt.calls)
			}
			if out.Len() != 0 {
				t.Errorf("output %q", out)
			}
		})
	}
}

func TestUp_MissingManifest(t *testing.T) {
	s, _, _ := testStands(t, t.TempDir(), &fakeDriver{})
	err := (&upCommand{}).run(context.Background(), s)
	if !errors.Is(err, manifest.ErrNotFound) {
		t.Errorf("err = %v, want manifest.ErrNotFound", err)
	}
}

func TestUp_Gitignore(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml":       minimal,
		".stend/state/.gitignore": "report/\n",
	})
	s, _, _ := testStands(t, root, &fakeDriver{})
	if err := (&upCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, ".stend", "state",
		".gitignore"))
	if err != nil || string(data) != "report/\n" {
		t.Errorf(".gitignore = %q, %v; want it left as it was", data, err)
	}
}

// stateDir returns the state directory of the stand name of the project in
// root.
func stateDir(root, name string) string {
	env := &environ.Env{Manifest: &manifest.Manifest{
		Paths: manifest.Paths{Root: root}}, Name: name}
	return env.StateDir()
}

func TestDown(t *testing.T) {
	tests := []struct {
		name  string
		cmd   downCommand
		calls []string
		out   string
		gone  bool // the state directory of the stand
	}{
		{
			name:  "default",
			calls: []string{"Destroy stend-orders-api"},
			out:   "stend-orders-api is down\n",
		},
		{
			name:  "copy",
			cmd:   downCommand{Name: "b"},
			calls: []string{"Destroy stend-orders-api_b"},
			out:   "stend-orders-api_b is down\n",
		},
		{
			name:  "default -v",
			cmd:   downCommand{Volumes: true},
			calls: []string{"Destroy stend-orders-api volumes"},
			out:   "stend-orders-api is down, its volumes and state removed\n",
			gone:  true,
		},
		{
			name:  "copy -v",
			cmd:   downCommand{Name: "b", Volumes: true},
			calls: []string{"Destroy stend-orders-api_b volumes"},
			out:   "stend-orders-api_b is down, its volumes and state removed\n",
			gone:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeProject(t, root, map[string]string{
				".stend/stend.yaml":                        minimal,
				".stend/state/report/index.html":           "",
				".stend/state/envs/default/override.yml":   "",
				".stend/state/envs/default/covdata/x":      "",
				".stend/state/envs/b/override.yml":         "",
				".stend/state/envs/b/report/index.html":    "",
				".stend/state/envs/b/report/coverage/x.js": "",
			})
			d := &fakeDriver{}
			s, out, _ := testStands(t, root, d)
			if err := tt.cmd.run(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(d.calls, tt.calls) {
				t.Errorf("calls %q, want %q", d.calls, tt.calls)
			}
			if out.String() != tt.out {
				t.Errorf("output %q, want %q", out, tt.out)
			}
			for _, name := range []string{"", "b"} {
				_, err := os.Stat(stateDir(root, name))
				removed := errors.Is(err, os.ErrNotExist)
				if want := tt.gone && name == tt.cmd.Name; removed != want {
					t.Errorf("state of %q removed: %v, want %v", name,
						removed, want)
				}
			}
			// the latest report of the default stand stays
			report := filepath.Join(root, ".stend", "state", "report",
				"index.html")
			if _, err := os.Stat(report); err != nil {
				t.Errorf("report: %v", err)
			}
		})
	}
}

func TestDown_NoStand(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{".stend/stend.yaml": minimal,
		".stend/state/envs/b/override.yml": ""})
	d := &fakeDriver{}
	s, out, _ := testStands(t, root, d)
	if err := (&downCommand{Volumes: true}).run(context.Background(),
		s); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Services stend-orders-api"}; !slices.Equal(d.calls, want) {
		t.Errorf("calls %q, want %q", d.calls, want)
	}
	want := "no stand stend-orders-api here: nothing to remove\n"
	if out.String() != want {
		t.Errorf("output %q, want %q", out, want)
	}
}

// TestDown_NoState: a stand whose state directory was removed by hand is
// still removed.
func TestDown_NoState(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{".stend/stend.yaml": minimal})
	d := &fakeDriver{services: map[string][]environ.Service{
		"stend-orders-api_b": {{Name: "app", State: "running"}}}}
	s, out, _ := testStands(t, root, d)
	if err := (&downCommand{Name: "b"}).run(context.Background(),
		s); err != nil {
		t.Fatal(err)
	}
	want := []string{"Services stend-orders-api_b", "Destroy stend-orders-api_b"}
	if !slices.Equal(d.calls, want) {
		t.Errorf("calls %q, want %q", d.calls, want)
	}
	if out.String() != "stend-orders-api_b is down\n" {
		t.Errorf("output %q", out)
	}
}

func TestDown_Errors(t *testing.T) {
	foreign := &compose.ForeignError{ID: "stend-orders-api", Dir: "/elsewhere"}
	boom := errors.New("boom")
	tests := []struct {
		name  string
		state bool // the stand has a state directory
		cmd   downCommand
		errs  map[string]error
		want  string
		calls []string
	}{
		{name: "bad name", cmd: downCommand{Name: "B"}, want: `--name "B"`},
		{
			name: "foreign", state: true, cmd: downCommand{Volumes: true},
			errs:  map[string]error{"Destroy": foreign},
			want:  "the stand stend-orders-api belongs to /elsewhere",
			calls: []string{"Destroy stend-orders-api volumes"},
		},
		{
			name:  "foreign without state",
			errs:  map[string]error{"Services": foreign},
			want:  "the stand stend-orders-api belongs to /elsewhere",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "services", errs: map[string]error{"Services": boom},
			want: "boom", calls: []string{"Services stend-orders-api"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{".stend/stend.yaml": minimal}
			if tt.state {
				files[".stend/state/envs/default/override.yml"] = ""
			}
			writeProject(t, root, files)
			d := &fakeDriver{errs: tt.errs}
			s, out, _ := testStands(t, root, d)
			err := tt.cmd.run(context.Background(), s)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if !slices.Equal(d.calls, tt.calls) {
				t.Errorf("calls %q, want %q", d.calls, tt.calls)
			}
			if out.Len() != 0 {
				t.Errorf("output %q", out)
			}
			if _, err := os.Stat(stateDir(root, "")); tt.state && err != nil {
				t.Errorf("the state of a stand that was not removed: %v", err)
			}
		})
	}
}

func TestDown_MissingManifest(t *testing.T) {
	d := &fakeDriver{}
	s, _, _ := testStands(t, t.TempDir(), d)
	err := (&downCommand{}).run(context.Background(), s)
	if !errors.Is(err, manifest.ErrNotFound) {
		t.Errorf("err = %v, want manifest.ErrNotFound", err)
	}
	if len(d.calls) != 0 {
		t.Errorf("calls %q", d.calls)
	}
}

// TestDown_Copies: stend down removes the parallel copies of the stand too,
// those with a state directory in the project and no other stand.
func TestDown_Copies(t *testing.T) {
	const id = "stend-orders-api"
	foreign := &compose.ForeignError{ID: id + "_default--2",
		Dir: "/elsewhere"}
	running := []environ.Service{{Name: "app", State: "running"}}
	tests := []struct {
		name  string
		cmd   downCommand
		state []string // the stands with a state directory
		down  []string // the IDs of those without containers
		errs  map[string]error
		calls []string // Destroy
		out   string
		warn  string
		err   string
	}{
		{
			name:  "default",
			state: []string{"default", "default--2", "default--3", "b", "b--2"},
			calls: []string{id, id + "_default--2", id + "_default--3"},
			out: id + " is down\n" + id + "_default--2 is down\n" +
				id + "_default--3 is down\n",
		},
		{
			name: "named", cmd: downCommand{Name: "b"},
			state: []string{"default", "default--2", "b", "b--2", "b--x"},
			calls: []string{id + "_b", id + "_b--2"},
			out:   id + "_b is down\n" + id + "_b--2 is down\n",
		},
		{
			name: "one copy", cmd: downCommand{Name: "default--2"},
			state: []string{"default", "default--2", "default--3"},
			calls: []string{id + "_default--2"},
			out:   id + "_default--2 is down\n",
		},
		{
			name:  "a copy that is down",
			state: []string{"default", "default--2", "default--3"},
			down:  []string{id + "_default--2"},
			calls: []string{id, id + "_default--3"},
			out:   id + " is down\n" + id + "_default--3 is down\n",
		},
		{
			name: "a copy that is down, -v", cmd: downCommand{Volumes: true},
			state: []string{"default", "default--2"},
			down:  []string{id + "_default--2"},
			calls: []string{id + " volumes", id + "_default--2 volumes"},
			out: id + " is down, its volumes and state removed\n" +
				id + "_default--2 is down, its volumes and state removed\n",
		},
		{
			name:  "only copies",
			state: []string{"default--2"},
			down:  []string{id},
			calls: []string{id + "_default--2"},
			out: "no stand " + id + " here: nothing to remove\n" +
				id + "_default--2 is down\n",
		},
		{
			name:  "a copy of another checkout",
			state: []string{"default", "default--2", "default--3"},
			errs: map[string]error{"Services " + foreign.ID: foreign,
				"Destroy " + foreign.ID: foreign},
			calls: []string{id, foreign.ID, id + "_default--3"},
			out:   id + " is down\n" + id + "_default--3 is down\n",
			warn:  "[WARN] the stand " + foreign.ID + " belongs to /elsewhere",
		},
		{
			name:  "a failure keeps no other copy",
			state: []string{"default", "default--2", "default--3"},
			errs: map[string]error{
				"Destroy " + id + "_default--2": errors.New("boom")},
			calls: []string{id, id + "_default--2", id + "_default--3"},
			out:   id + " is down\n" + id + "_default--3 is down\n",
			err:   id + "_default--2: boom",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{".stend/stend.yaml": minimal}
			d := &fakeDriver{errs: tt.errs,
				services: map[string][]environ.Service{
					// a stand without a state directory here is not ours
					id + "_default--8": running}}
			for _, name := range tt.state {
				files[".stend/state/envs/"+name+"/override.yml"] = ""
				sid := id
				if name != "default" {
					sid += "_" + name
				}
				if !slices.Contains(tt.down, sid) {
					d.services[sid] = running
				}
			}
			writeProject(t, root, files)
			s, out, errOut := testStands(t, root, d)
			err := tt.cmd.run(t.Context(), s)
			if got := fmt.Sprint(err); err == nil && tt.err != "" ||
				err != nil && got != tt.err {
				t.Errorf("err = %v, want %q", err, tt.err)
			}
			var calls []string
			for _, c := range d.calls {
				if c, ok := strings.CutPrefix(c, "Destroy "); ok {
					calls = append(calls, c)
				}
			}
			if !slices.Equal(calls, tt.calls) {
				t.Errorf("removed %q, want %q", calls, tt.calls)
			}
			if out.String() != tt.out {
				t.Errorf("output %q, want %q", out, tt.out)
			}
			if !strings.Contains(errOut.String(), tt.warn) {
				t.Errorf("stderr %q, want %q", errOut, tt.warn)
			}
			if tt.cmd.Volumes {
				names, err := os.ReadDir(filepath.Join(root, ".stend",
					"state", "envs"))
				if err != nil || len(names) != 0 {
					t.Errorf("state of %v stays, %v", names, err)
				}
			}
		})
	}
}

// TestDown_StateNotRemoved: files the containers wrote as another user
// cannot be removed; the error says what to do.
func TestDown_StateNotRemoved(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root removes any file")
	}
	root := t.TempDir()
	writeProject(t, root, map[string]string{".stend/stend.yaml": minimal,
		".stend/state/envs/default/covdata/covmeta.1": ""})
	covdata := filepath.Join(stateDir(root, ""), "covdata")
	if err := os.Chmod(covdata, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(covdata, 0o755) })
	d := &fakeDriver{}
	s, _, _ := testStands(t, root, d)
	err := (&downCommand{Volumes: true}).run(context.Background(), s)
	want := "remove " + stateDir(root, "") + " by hand"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestPS(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml":                minimal,
		"e2e/tests/.keep":                  "",
		".stend/state/envs/default/x.yml":  "",
		".stend/state/envs/b/x.yml":        "",
		".stend/state/envs/c/x.yml":        "", // down: no containers
		".stend/state/envs/d/x.yml":        "", // of another checkout
		".stend/state/envs/Not_A_Copy/x":   "",
		".stend/state/envs/a-file-not-dir": "",
	})
	d := &fakeDriver{
		services: map[string][]environ.Service{
			"stend-orders-api": upServices,
			"stend-orders-api_b": {
				{Name: "app", State: "running", Health: "unhealthy",
					Ports: []environ.Port{{Target: 8080, Protocol: "tcp",
						Addr: "127.0.0.1:49200"}}},
				{Name: "worker", State: "exited", ExitCode: 1},
			},
			"stend-orders-api_d": upServices,
		},
		errs: map[string]error{"Services stend-orders-api_d": &compose.ForeignError{
			ID: "stend-orders-api_d", Dir: "/elsewhere"}},
	}
	// in a subdirectory of the project
	s, out, _ := testStands(t, filepath.Join(root, "e2e", "tests"), d)
	if err := (&psCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	want := `stend-orders-api
  UI        http://127.0.0.1:49153
  app       http://127.0.0.1:49154
  postgres  127.0.0.1:49155 (5432)
stend-orders-api_b
  app     unhealthy  http://127.0.0.1:49200
  worker  exited (1)
`
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}
	calls := []string{"Services stend-orders-api", "Services stend-orders-api_b",
		"Services stend-orders-api_c", "Services stend-orders-api_d"}
	if !slices.Equal(d.calls, calls) {
		t.Errorf("calls %q, want %q", d.calls, calls)
	}
}

// TestPS_JSON: the array of --json has the stands of the human output with
// the names of its fields, which scripts read.
func TestPS_JSON(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": minimal, ".stend/state/envs/b/x.yml": "",
		".stend/state/envs/default/x.yml": "",
	})
	d := &fakeDriver{}
	s, out, _ := testStands(t, root, d)
	run := func() error {
		out.Reset()
		return (&psCommand{JSON: true}).run(t.Context(), s)
	}
	if err := run(); err != nil || out.String() != "[]\n" {
		t.Errorf("without a stand: %q, %v; want []", out, err)
	}

	d.errs = map[string]error{"Services stend-orders-api": errors.New("boom")}
	if err := run(); err == nil || out.Len() != 0 {
		t.Errorf("no stand can be looked at: %q, %v; want an error", out, err)
	}
	d.services = map[string][]environ.Service{"stend-orders-api_b": {
		{Name: "app", State: "exited", ExitCode: 2},
		{Name: "stend", State: "running", Health: "healthy",
			Ports: []environ.Port{{Target: 8081, Protocol: "tcp",
				Addr: "127.0.0.1:49153"}}},
	}}
	if err := run(); err == nil || err.Error() != "stend-orders-api: boom" {
		t.Errorf("err = %v, want stend-orders-api: boom", err)
	}
	want := `[
  {
    "id": "stend-orders-api_b",
    "name": "b",
    "project": "orders-api",
    "dir": "` + root + `",
    "ui": "http://127.0.0.1:49153",
    "app": "",
    "services": [
      {
        "name": "app",
        "state": "exited",
        "health": "",
        "exit_code": 2,
        "ports": []
      },
      {
        "name": "stend",
        "state": "running",
        "health": "healthy",
        "exit_code": 0,
        "ports": [
          {
            "port": 8081,
            "protocol": "tcp",
            "addr": "127.0.0.1:49153"
          }
        ]
      }
    ]
  }
]
`
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}
}

func TestPS_None(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{".stend/stend.yaml": minimal})
	d := &fakeDriver{}
	s, out, _ := testStands(t, root, d)
	if err := (&psCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if out.String() != "no stand of orders-api is up\n" {
		t.Errorf("output %q", out)
	}
	if len(d.calls) != 0 {
		t.Errorf("calls %q: a project without state has no stand", d.calls)
	}
}

func TestPS_Fails(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{".stend/stend.yaml": minimal,
		".stend/state/envs/default/x.yml": "",
		".stend/state/envs/b/x.yml":       ""})
	d := &fakeDriver{
		services: map[string][]environ.Service{"stend-orders-api_b": upServices},
		errs:     map[string]error{"Services stend-orders-api": errors.New("boom")},
	}
	s, out, _ := testStands(t, root, d)
	err := (&psCommand{}).run(context.Background(), s)
	if err == nil || err.Error() != "stend-orders-api: boom" {
		t.Fatalf("err = %v, want stend-orders-api: boom", err)
	}
	// the others are shown
	if !strings.HasPrefix(out.String(), "stend-orders-api_b\n  UI") {
		t.Errorf("output %q", out)
	}

	writeProject(t, root, map[string]string{
		".stend/stend.yaml": "project: orders-api\n"})
	err = (&psCommand{}).run(context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "app.service: required") {
		t.Errorf("err = %v, want the problem of the manifest", err)
	}
}

func TestPS_Workspace(t *testing.T) {
	root := t.TempDir()
	broken := "project: broken\napp: { service: app }\n"
	app := "app: { port: 8080 }\n"
	writeProject(t, root, map[string]string{
		".stend/workspace.yaml": "app: { service: app }\n" +
			"stend: { port: 9000 }\n",
		// app.service and stend.port come from the workspace
		"orders/.stend/stend.yaml":                 "project: orders\n" + app,
		"orders/.stend/state/envs/default/x.yml":   "",
		"orders/.stend/state/envs/default/.x":      "",
		"group/payments/.stend/stend.yaml":         "project: payments\n" + app,
		"group/payments/.stend/state/envs/b/x.yml": "",
		"group/payments/.stend/state/envs/c/x.yml": "",
		"idle/.stend/stend.yaml":                   "project: idle\n" + app,
		"broken/.stend/stend.yaml":                 broken,
		"broken/.stend/state/envs/default/x.yml":   "",
		"no-project/tests/.keep":                   "",
		".hidden/.stend/stend.yaml":                broken,
		"orders/inner/.stend/stend.yaml":           broken,
		"group/payments/node/.stend/stend.yaml":    broken,
		"group/.cache/payments/.stend/stend.yaml":  broken,
	})
	ui := environ.Service{Name: "stend", State: "running",
		Ports: []environ.Port{{Target: 9000, Protocol: "tcp",
			Addr: "127.0.0.1:49300"}}}
	d := &fakeDriver{services: map[string][]environ.Service{
		"stend-orders":     {ui},
		"stend-payments_c": {ui},
	}}
	s, out, _ := testStands(t, root, d)
	err := (&psCommand{}).run(context.Background(), s)
	if err == nil || !strings.HasPrefix(err.Error(), "broken: .stend/") ||
		!strings.HasSuffix(err.Error(), ": app.port: required") {
		t.Errorf("err = %v, want app.port of broken/", err)
	}
	wantOut := `stend-payments_c (group/payments)
  UI  http://127.0.0.1:49300
stend-orders (orders)
  UI  http://127.0.0.1:49300
`
	if out.String() != wantOut {
		t.Errorf("output:\n%s\nwant:\n%s", out, wantOut)
	}
	calls := []string{"Services stend-payments_b", "Services stend-payments_c",
		"Services stend-orders"}
	if !slices.Equal(d.calls, calls) {
		t.Errorf("calls %q, want %q", d.calls, calls)
	}
}

func TestPS_Workspace_None(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/workspace.yaml":  "app: { service: app, port: 8080 }\n",
		"idle/.stend/stend.yaml": "project: idle\n",
	})
	s, out, _ := testStands(t, root, &fakeDriver{})
	if err := (&psCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if out.String() != "no stand of the projects here is up\n" {
		t.Errorf("output %q", out)
	}
}

func TestPS_NotFound(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/workspace.yaml":  "app: { service: app, port: 8080 }\n",
		"idle/.stend/stend.yaml": "project: idle\n",
		"docs/.keep":             "",
	})
	// below the root of the workspace, but in no project
	for _, dir := range []string{filepath.Join(root, "docs"), t.TempDir()} {
		s, out, _ := testStands(t, dir, &fakeDriver{})
		err := (&psCommand{}).run(context.Background(), s)
		if !errors.Is(err, manifest.ErrNotFound) ||
			!strings.Contains(err.Error(), "stend init writes one") {
			t.Errorf("%s: err = %v, want manifest.ErrNotFound", dir, err)
		}
		if out.Len() != 0 {
			t.Errorf("output %q", out)
		}
	}
}

func TestDescribe(t *testing.T) {
	m := &manifest.Manifest{
		App:   manifest.App{Service: "api", Port: 8080},
		Stend: manifest.Stend{Service: "stend", Port: 8081},
	}
	port := func(target int, protocol, addr string) environ.Port {
		return environ.Port{Target: target, Protocol: protocol, Addr: addr}
	}
	tests := []struct {
		name     string
		services []environ.Service
		want     []row
	}{
		{name: "none"},
		{
			name: "up",
			services: []environ.Service{
				{Name: "api", State: "running", Ports: []environ.Port{
					port(8080, "tcp", "127.0.0.1:2"),
					port(9090, "tcp", "127.0.0.1:3")}},
				{Name: "cache", State: "running"},
				{Name: "dns", State: "running", Ports: []environ.Port{
					port(53, "udp", "127.0.0.1:4"),
					port(53, "tcp", "127.0.0.1:5")}},
				{Name: "stend", State: "running", Health: "healthy",
					Ports: []environ.Port{port(8080, "tcp", "127.0.0.1:6"),
						port(8081, "tcp", "127.0.0.1:1")}},
			},
			want: []row{
				{"UI", "http://127.0.0.1:1"},
				{"api", "http://127.0.0.1:2"},
				{"api", "127.0.0.1:3 (9090)"},
				{"dns", "127.0.0.1:4 (53/udp), 127.0.0.1:5 (53)"},
				{"stend", "127.0.0.1:6 (8080)"},
			},
		},
		{
			name: "not ready",
			services: []environ.Service{
				{Name: "api", State: "exited", ExitCode: 2},
				{Name: "db", State: "running", Health: "starting",
					Ports: []environ.Port{port(5432, "tcp", "127.0.0.1:7")}},
				{Name: "queue", State: "created"},
				{Name: "stend", State: "running", Health: "unhealthy",
					Ports: []environ.Port{port(8081, "tcp", "[::1]:1"),
						port(8080, "tcp", "127.0.0.1:6")}},
				{Name: "worker", State: "running", Health: "unhealthy"},
			},
			want: []row{
				{"UI", "unhealthy  http://[::1]:1"},
				{"api", "exited (2)"},
				{"db", "starting  127.0.0.1:7 (5432)"},
				{"queue", "created"},
				{"stend", "127.0.0.1:6 (8080)"},
				{"worker", "unhealthy"},
			},
		},
		{
			// the port of the application over UDP is not its address
			name: "udp app port",
			services: []environ.Service{{Name: "api", State: "running",
				Ports: []environ.Port{port(8080, "udp", "127.0.0.1:8")}}},
			want: []row{{"api", "127.0.0.1:8 (8080/udp)"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := describe(m, tt.services)
			if !slices.Equal(got, tt.want) {
				t.Errorf("rows:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestNewStands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("STEND_HOME", home)
	dir := t.TempDir()
	t.Chdir(dir)
	s, err := newStands()
	if err != nil {
		t.Fatal(err)
	}
	if s.dir != dir || s.Home != home {
		t.Errorf("dir %s, home %s; want %s, %s", s.dir, s.Home, dir, home)
	}
	d, ok := s.driver.(*compose.Driver)
	if !ok || d.Version != version.String() || d.Progress != os.Stderr {
		t.Errorf("driver %#v, want compose with the version of stend", s.driver)
	}
	if s.stdout != os.Stdout || s.stderr != os.Stderr || s.build == nil {
		t.Error("stands do not write to stdout and stderr, or cannot build")
	}
	if s.stdin != os.Stdin || s.browse == nil || s.buildCoverage == nil {
		t.Error("stands do not read stdin, open a browser or build the " +
			"coverage report")
	}
}

// TestHostBuild runs build.run by sh in the sources; with GOARCH set it
// does not ask Docker for its architecture.
func TestHostBuild(t *testing.T) {
	src := t.TempDir()
	env := &environ.Env{
		Manifest: &manifest.Manifest{
			Paths:   manifest.Paths{Root: t.TempDir()},
			Project: "orders-api",
			Build: manifest.Build{
				Run: []string{"echo $GOARCH in $(pwd)"},
				Env: map[string]string{"GOARCH": "riscv64"},
			},
		},
		Source:  src,
		Environ: []string{"PATH=" + os.Getenv("PATH")},
	}
	var progress bytes.Buffer
	if err := hostBuild(&progress, nil)(context.Background(),
		env); err != nil {
		t.Fatal(err)
	}
	if want := "riscv64 in " + src + "\n"; progress.String() != want {
		t.Errorf("output %q, want %q", progress.String(), want)
	}
	// without build.run nothing runs, and no compose file is needed
	env.Manifest.Build = manifest.Build{}
	progress.Reset()
	if err := hostBuild(&progress, nil)(context.Background(),
		env); err != nil || progress.Len() != 0 {
		t.Errorf("err %v, output %q", err, progress.String())
	}
	// without GOARCH it is the architecture of the Docker server, which
	// docker version names: no compose file is needed
	env.Manifest.Build = manifest.Build{Run: []string{"echo $GOARCH"}}
	var asked []string
	run := func(_ context.Context, c compose.Cmd) (int, error) {
		asked = append(asked, strings.Join(c.Args, " "))
		_, err := io.WriteString(c.Stdout, "arm64\n")
		return 0, err
	}
	if err := hostBuild(&progress, run)(context.Background(),
		env); err != nil || progress.String() != "arm64\n" {
		t.Errorf("err %v, output %q; want arm64", err, progress.String())
	}
	want := []string{"version --format {{.Server.Arch}}"}
	if !slices.Equal(asked, want) {
		t.Errorf("docker %q, want %q", asked, want)
	}
	// a Docker that does not answer stops the build
	progress.Reset()
	fail := func(context.Context, compose.Cmd) (int, error) {
		return -1, errors.New("no docker")
	}
	err := hostBuild(&progress, fail)(context.Background(), env)
	if err == nil || !strings.Contains(err.Error(), "GOARCH") {
		t.Errorf("err = %v, want one about GOARCH", err)
	}
}

func TestChdir(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "orders-api")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
		want string // the working directory after; "" for base
		err  string
	}{
		{name: "before the command", args: []string{"-C", dir, "version"},
			want: dir},
		{name: "after the command", args: []string{"ps", "-C", dir},
			want: dir},
		{name: "joined", args: []string{"-C" + dir, "down", "-v"}, want: dir},
		{name: "relative", args: []string{"-C", "orders-api", "up",
			"--name", "b"}, want: dir},
		{name: "none", args: []string{"version"}},
		{name: "DIR of test", args: []string{"test", "orders-api"}, want: dir},
		{name: "DIR of test from -C", args: []string{"-C", base, "test",
			"--name", "b", "orders-api"}, want: dir},
		{name: "test here", args: []string{"test", "--report"}},
		{name: "missing DIR of test", args: []string{"test", "gone"},
			err: "stend test gone: no such file or directory"},
		{name: "after --", args: []string{"ps", "--", "-C", dir}},
		// left to the parse that runs the command
		{name: "unknown option", args: []string{"-C", dir, "ps", "--nope"}},
		{name: "no command", args: []string{"-C", dir}},
		{name: "missing directory", args: []string{"-C", "gone", "ps"},
			err: "-C gone: no such file or directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(base)
			err := chdir(tt.args)
			if tt.err != "" {
				if err == nil || err.Error() != tt.err {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			got, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			want := tt.want
			if want == "" {
				want = base
			}
			if got != want {
				t.Errorf("working directory %s, want %s", got, want)
			}
		})
	}
}
