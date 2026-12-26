package stand

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/manifest"
)

// fakeDriver answers Services from services by the ID of the stand, or with
// err, and records the IDs it was asked for. The other methods of
// environ.Driver are not for this package: they panic.
type fakeDriver struct {
	environ.Driver
	services map[string][]environ.Service
	err      error
	calls    []string
}

func (d *fakeDriver) Services(_ context.Context,
	env *environ.Env) ([]environ.Service, error) {
	d.calls = append(d.calls, env.ID())
	if d.err != nil {
		return nil, d.err
	}
	return d.services[env.ID()], nil
}

// writeFiles writes files, by their path relative to root.
func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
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

// openEnv opens the stand name of a project with the manifest minimal.
func openEnv(t *testing.T, name string) *environ.Env {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{".stend/stend.yaml": minimal})
	env, err := Loader{Environ: []string{}, Home: t.TempDir()}.Open(root,
		name)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func TestOpen(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".stend/stend.yaml": minimal + `source: .
coverage: { packages: ./... }
vars:
  host: ${HOST:-app}:8080
`,
		"e2e/tests/.keep": "",
	})
	t.Setenv("HOST", "from the process")
	l := Loader{Environ: []string{"PATH=/usr/bin", "HOST=gateway"},
		Home: t.TempDir()}

	// from a directory below the project
	env, err := l.Open(filepath.Join(root, "e2e", "tests"), "")
	if err != nil {
		t.Fatal(err)
	}
	m := env.Manifest
	switch {
	case env.ID() != "stend-orders-api" || env.Name != "":
		t.Errorf("stand %s, name %q; want stend-orders-api", env.ID(),
			env.Name)
	case m.Paths.Root != root:
		t.Errorf("project %s, want %s", m.Paths.Root, root)
	case m.Vars["host"] != "gateway:8080":
		t.Errorf("host %q: want it from Environ, not the process",
			m.Vars["host"])
	case env.Vars == nil:
		t.Error("no variables of the env files")
	case !slices.Equal(env.Environ, l.Environ):
		t.Errorf("Environ %q, want %q", env.Environ, l.Environ)
	case env.Source != root || !env.Cover || env.FixedPorts:
		t.Errorf("Source %q, Cover %v, FixedPorts %v; want the manifest's",
			env.Source, env.Cover, env.FixedPorts)
	}

	// a copy
	env, err = l.Open(root, "b")
	if err != nil {
		t.Fatal(err)
	}
	if env.ID() != "stend-orders-api_b" || env.Name != "b" {
		t.Errorf("copy: stand %s, name %q", env.ID(), env.Name)
	}

	// as stend up started it
	src := t.TempDir()
	up := &environ.Env{Manifest: m, Name: "b", Source: src, FixedPorts: true}
	if err := up.SaveStarted(); err != nil {
		t.Fatal(err)
	}
	env, err = l.Open(root, "b")
	if err != nil {
		t.Fatal(err)
	}
	if env.Source != src || env.Cover || !env.FixedPorts {
		t.Errorf("started: Source %q, Cover %v, FixedPorts %v; want those "+
			"of up", env.Source, env.Cover, env.FixedPorts)
	}
	env, err = l.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if env.Source != root || !env.Cover {
		t.Errorf("default stand: Source %q, Cover %v; want the manifest's",
			env.Source, env.Cover)
	}
}

// TestOpen_Process: Open looks a stand up with the environment of this
// process and config.yaml of STEND_HOME.
func TestOpen_Process(t *testing.T) {
	root, src, home := t.TempDir(), t.TempDir(), t.TempDir()
	writeFiles(t, root, map[string]string{".stend/stend.yaml": minimal +
		"vars:\n  host: ${HOST:-app}:8080\n"})
	writeFiles(t, home, map[string]string{
		"config.yaml": "sources: { orders-api: " + src + " }\n"})
	t.Setenv("STEND_HOME", home)
	t.Setenv("HOST", "gateway")

	env, err := Loader{}.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	switch {
	case env.Manifest.Vars["host"] != "gateway:8080":
		t.Errorf("host %q: want it from the process",
			env.Manifest.Vars["host"])
	case env.Environ != nil:
		t.Errorf("Environ %q, want the process's", env.Environ)
	case env.Source != src:
		t.Errorf("Source %q: want %s of config.yaml", env.Source, src)
	}
}

// TestOpen_Errors: a stand that cannot be looked up is an error the server
// can show, naming the file and what is wrong.
func TestOpen_Errors(t *testing.T) {
	tests := []struct {
		name     string
		files    map[string]string
		standArg string
		want     string
		is       error
	}{
		{name: "no project", want: "no .stend/stend.yaml here or above",
			is: manifest.ErrNotFound},
		{name: "bad name", files: map[string]string{
			".stend/stend.yaml": minimal}, standArg: "B", want: `--name "B"`},
		{name: "default name", files: map[string]string{
			".stend/stend.yaml": minimal}, standArg: "default",
			want: `--name "default" is the default stand`},
		{name: "manifest that does not load", files: map[string]string{
			".stend/stend.yaml": "project: orders-api\n"},
			want: ".stend/stend.yaml: app.service: required"},
		{name: "manifest that is not YAML", files: map[string]string{
			".stend/stend.yaml": "project: [\n"},
			want: ".stend/stend.yaml"},
		{name: "env file missing", files: map[string]string{
			".stend/stend.yaml": minimal + "env_files: [missing.env]\n"},
			want: "env_files[0]: missing.env: no such file"},
		{name: "record of up broken", files: map[string]string{
			".stend/stend.yaml":                      minimal,
			".stend/state/envs/default/started.json": "{"},
			want: "started.json: unexpected end of JSON input"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, tt.files)
			l := Loader{Environ: []string{}, Home: t.TempDir()}
			env, err := l.Open(root, tt.standArg)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if env != nil {
				t.Errorf("stand %s with an error", env.ID())
			}
			if tt.is != nil && !errors.Is(err, tt.is) {
				t.Errorf("err = %v, want it to match %v", err, tt.is)
			}
		})
	}
}

// TestProjectOf: a directory of a project with a manifest, or below it, is
// the project of its manifest at the directory that holds .stend/; one
// without is a project named after it. Variables of the manifest are not
// needed.
func TestProjectOf(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"orders/.stend/stend.yaml": minimal +
			"env_files: [missing.env]\nvars: { a: '${UNSET_VAR}' }\n",
		"orders/e2e/tests/.keep":   "",
		"plain/users/tests/.keep":  "",
		"broken/.stend/stend.yaml": "project: orders-api\n",
		"file":                     "",
	})
	tests := []struct {
		dir, name, root string
		manifest        bool
	}{
		{dir: "orders", name: "orders-api", root: "orders", manifest: true},
		{dir: "orders/e2e/tests", name: "orders-api", root: "orders",
			manifest: true},
		{dir: "plain/users", name: "users", root: "plain/users"},
	}
	for _, tt := range tests {
		p, err := ProjectOf(filepath.Join(root, tt.dir))
		want := ProjectRef{Name: tt.name, Dir: filepath.Join(root, tt.root),
			Manifest: tt.manifest}
		if err != nil || p != want {
			t.Errorf("ProjectOf(%s) = %+v, %v; want %+v", tt.dir, p, err,
				want)
		}
	}

	for dir, want := range map[string]string{
		"missing": "no such file or directory",
		"file":    "file is not a directory",
		"broken":  ".stend/stend.yaml: app.service: required",
	} {
		p, err := ProjectOf(filepath.Join(root, dir))
		if err == nil || !strings.Contains(err.Error(), want) ||
			p != (ProjectRef{}) {
			t.Errorf("ProjectOf(%s) = %+v, %v; want the error %q", dir, p,
				err, want)
		}
	}
}

// TestStarted: the sources of a stand that no stend up started are those
// the manifest names; when they are not found, the stand opens and srcErr
// tells why.
func TestStarted(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".stend/stend.yaml": minimal + "source: ../gone\n"})
	l := Loader{Environ: []string{}, Home: t.TempDir()}
	env, err := l.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if env.Source != "" {
		t.Errorf("Source %q of sources that are gone", env.Source)
	}
	srcErr, err := l.Started(env)
	gone := filepath.Join(filepath.Dir(root), "gone")
	if err != nil || srcErr == nil ||
		!strings.Contains(srcErr.Error(), gone+": no such directory") {
		t.Errorf("srcErr %v, err %v; want that %s is gone", srcErr, err, gone)
	}
}

func TestLoader_Lookup(t *testing.T) {
	t.Setenv("STEND_TEST_LOOKUP", "process")
	var l Loader
	if v, ok := l.Lookup("STEND_TEST_LOOKUP"); !ok || v != "process" {
		t.Errorf("lookup without an environment = %q, %v; want the "+
			"process's", v, ok)
	}
	l.Environ = []string{"A=1", "B=x=y", "A=2", "BAD"}
	for name, want := range map[string]string{"A": "1", "B": "x=y"} {
		if v, ok := l.Lookup(name); !ok || v != want {
			t.Errorf("lookup(%s) = %q, %v; want %q", name, v, ok, want)
		}
	}
	for _, name := range []string{"STEND_TEST_LOOKUP", "BAD", "C"} {
		if v, ok := l.Lookup(name); ok {
			t.Errorf("lookup(%s) = %q, want unset", name, v)
		}
	}
}

func TestLoader_Source(t *testing.T) {
	root, src, home := t.TempDir(), t.TempDir(), t.TempDir()
	writeFiles(t, root, map[string]string{".stend/stend.yaml": minimal,
		"src/main.go": ""})
	writeFiles(t, home, map[string]string{
		"config.yaml": "sources: { orders-api: " + src + " }\n"})
	m, err := manifest.Load(manifest.Paths{Root: root})
	if err != nil {
		t.Fatal(err)
	}

	// nothing names them and nothing builds: none needed
	l := Loader{Home: t.TempDir()}
	if dir, err := l.Source(m, nil, ""); dir != "" || err != nil {
		t.Errorf("Source = %q, %v; want none", dir, err)
	}
	// config.yaml of Home names them
	l.Home = home
	if dir, err := l.Source(m, nil, ""); dir != src || err != nil {
		t.Errorf("Source = %q, %v; want %s of config.yaml", dir, err, src)
	}
	// --source, relative to the working directory, wins
	t.Chdir(root)
	want := filepath.Join(root, "src")
	if dir, err := l.Source(m, nil, "src"); dir != want || err != nil {
		t.Errorf("Source = %q, %v; want %s of the flag", dir, err, want)
	}
	// the zero Home is that of STEND_HOME
	t.Setenv("STEND_HOME", home)
	l.Home = ""
	if dir, err := l.Source(m, nil, ""); dir != src || err != nil {
		t.Errorf("Source = %q, %v; want %s of STEND_HOME", dir, err, src)
	}
	// compose files that require STEND_SOURCE need them, unless a variable
	// of the environment gives it
	writeFiles(t, root, map[string]string{
		"docker-compose.yml": "x: ${STEND_SOURCE:?missing}\n"})
	l = Loader{Home: t.TempDir()}
	if dir, err := l.Source(m, nil, ""); err == nil {
		t.Errorf("Source = %q; want that the compose files need them", dir)
	}
	l.Environ = []string{environ.SourceVar + "=" + src}
	vars, err := m.Expand(l.Lookup)
	if err != nil {
		t.Fatal(err)
	}
	if dir, err := l.Source(m, vars, ""); dir != "" || err != nil {
		t.Errorf("Source = %q, %v; want none, the environment has it", dir,
			err)
	}
	// a build needs them
	m.Build.Run = []string{"make"}
	l.Home = t.TempDir()
	dir, err := l.Source(m, nil, "")
	if err == nil || !strings.Contains(err.Error(),
		"source: not set: set sources.orders-api in ") {
		t.Errorf("Source = %q, %v; want that the build needs them", dir, err)
	}
}

// TestSidecarURL: the sidecar of a stand that is up, and the errors the
// server can show of one that is not, of another checkout, or whose
// sidecar cannot be reached.
func TestSidecarURL(t *testing.T) {
	boom := errors.New("boom")
	foreign := &compose.ForeignError{ID: "stend-orders-api",
		Dir: "/home/u/other"}
	noPort := slices.Clone(upServices)
	noPort[2].Ports = []environ.Port{
		{Target: 8081, Protocol: "udp", Addr: "127.0.0.1:49153"}}
	tests := []struct {
		name     string
		standArg string
		services []environ.Service
		err      error  // of the driver
		url      string // the URL, or
		want     string // the error
		is       error  // that it matches
	}{
		{name: "up", services: upServices, url: "http://127.0.0.1:49153"},
		{name: "copy up", standArg: "b", services: upServices,
			url: "http://127.0.0.1:49153"},
		{name: "not up", is: ErrNotUp,
			want: "the stand stend-orders-api is not up: stend up starts it"},
		{name: "copy not up", standArg: "b", is: ErrNotUp,
			want: "the stand stend-orders-api_b is not up: stend up --name b " +
				"starts it"},
		{name: "sidecar exited", services: exited(upServices, "stend"),
			is: ErrNotUp,
			want: "stend of the stand stend-orders-api is exited (1): " +
				"stend up starts it again"},
		{name: "no sidecar", services: upServices[:2], is: ErrNotUp,
			want: "stend of the stand stend-orders-api has no container: " +
				"stend up starts it"},
		{name: "port not published", services: noPort,
			want: "the port 8081 of stend of the stand stend-orders-api is " +
				"not published on this machine: publish it in the compose " +
				"files"},
		{name: "another checkout", err: foreign, is: environ.ErrForeign,
			want: "the stand stend-orders-api belongs to /home/u/other, " +
				"with the same project name: run stend there, or start a copy " +
				"here with --name, as stend up --name b or stend test " +
				"--name b"},
		{name: "driver fails", err: boom, is: boom, want: "boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := openEnv(t, tt.standArg)
			d := &fakeDriver{err: tt.err,
				services: map[string][]environ.Service{env.ID(): tt.services}}
			url, err := SidecarURL(context.Background(), d, env)
			if want := []string{env.ID()}; !slices.Equal(d.calls, want) {
				t.Errorf("calls %q, want %q", d.calls, want)
			}
			if tt.url != "" {
				if err != nil || url != tt.url {
					t.Errorf("SidecarURL = %q, %v; want %s", url, err, tt.url)
				}
				return
			}
			if err == nil || err.Error() != tt.want || url != "" {
				t.Fatalf("SidecarURL = %q, %v; want the error %q", url, err,
					tt.want)
			}
			if tt.is != nil && !errors.Is(err, tt.is) {
				t.Errorf("err = %v, want it to match %v", err, tt.is)
			}
			if tt.is != ErrNotUp && errors.Is(err, ErrNotUp) {
				t.Errorf("err = %v matches ErrNotUp", err)
			}
			var fe *compose.ForeignError
			if tt.err == foreign && (!errors.As(err, &fe) || fe != foreign) {
				t.Errorf("err = %v, want the ForeignError", err)
			}
		})
	}
}

// exited returns services with the state of name changed to exited (1).
func exited(services []environ.Service, name string) []environ.Service {
	services = slices.Clone(services)
	for i := range services {
		if services[i].Name == name {
			services[i].State, services[i].ExitCode = "exited", 1
		}
	}
	return services
}

// TestServiceURL: any service of a stand that is up, which must run.
func TestServiceURL(t *testing.T) {
	env := openEnv(t, "")
	url, err := ServiceURL(env, upServices, "app", 8080)
	if err != nil || url != "http://127.0.0.1:49154" {
		t.Errorf("app: %q, %v", url, err)
	}
	created := slices.Clone(upServices)
	created[0].State = "created"
	_, err = ServiceURL(env, created, "app", 8080)
	want := "app of the stand stend-orders-api is created: stend up " +
		"starts it again"
	if err == nil || err.Error() != want || !errors.Is(err, ErrNotUp) {
		t.Errorf("created app: err = %v, want the ErrNotUp %q", err, want)
	}
	_, err = ServiceURL(env, upServices, "postgres", 8080)
	want = "the port 8080 of postgres of the stand stend-orders-api is " +
		"not published"
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("port of another service: err = %v, want %q", err, want)
	}
	sv, err := RunningService(env, upServices, "postgres")
	if err != nil || sv.Name != "postgres" {
		t.Errorf("RunningService = %+v, %v", sv, err)
	}
}

func TestServiceState(t *testing.T) {
	tests := []struct {
		sv   environ.Service
		want string
	}{
		{environ.Service{State: "running"}, ""},
		{environ.Service{State: "running", Health: "healthy"}, ""},
		{environ.Service{State: "running", Health: "unhealthy"}, "unhealthy"},
		{environ.Service{State: "running", Health: "starting"}, "starting"},
		{environ.Service{State: "exited", ExitCode: 2}, "exited (2)"},
		{environ.Service{State: "exited"}, "exited (0)"},
		{environ.Service{State: "created"}, "created"},
		{environ.Service{State: "restarting", Health: "healthy"},
			"restarting"},
	}
	for _, tt := range tests {
		if got := ServiceState(tt.sv); got != tt.want {
			t.Errorf("ServiceState(%+v) = %q, want %q", tt.sv, got, tt.want)
		}
	}
}
