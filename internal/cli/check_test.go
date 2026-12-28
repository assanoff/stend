package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/manifest"
)

// dockerReply is the answer of fakeDocker to one command.
type dockerReply struct {
	stdout, stderr string
	code           int
	err            error // of the runner
}

// fakeDocker answers the docker commands of stend check by their name (see
// dockerName) and records them. Commands without a reply answer as Docker
// 29.10.1 with compose 5.8.1, and config with a healthy stand.
type fakeDocker struct {
	replies map[string]dockerReply
	calls   []string
	cmds    []compose.Cmd
}

// healthyConfig is the config of compose files with the application, which
// publishes its port, and a database: the sidecar is generated.
const healthyConfig = `{"name": "stend-orders-api", "services": {
	"app": {"build": {"context": "/src"},
		"ports": [{"target": 8080, "protocol": "tcp"}],
		"networks": {"default": null}},
	"postgres": {"image": "postgres:17", "networks": {"default": null}}},
	"networks": {"default": {"name": "stend-orders-api_default"}}}`

func (f *fakeDocker) run(_ context.Context, c compose.Cmd) (int, error) {
	name := dockerName(c.Args)
	f.calls = append(f.calls, name)
	f.cmds = append(f.cmds, c)
	r, ok := f.replies[name]
	if !ok {
		switch name {
		case "version":
			r.stdout = "29.10.1\n"
		case "compose version":
			r.stdout = "5.8.1\n"
		case "compose config":
			r.stdout = healthyConfig
		}
	}
	_, _ = io.WriteString(c.Stdout, r.stdout)
	if c.Stderr != nil {
		_, _ = io.WriteString(c.Stderr, r.stderr)
	}
	return r.code, r.err
}

// dockerName names a docker command by its arguments without the options
// of the stand: "version", "compose version", "compose config".
func dockerName(args []string) string {
	if len(args) == 0 || args[0] != "compose" {
		return strings.Join(args[:min(1, len(args))], "")
	}
	for i := 1; i < len(args); i++ {
		if strings.HasPrefix(args[i], "--") {
			i++ // the options of the stand all take a value
			continue
		}
		return "compose " + args[i]
	}
	return "compose"
}

// checkYAML is the manifest of a healthy project with sources, a generated
// sidecar with a database and a remigrate step.
const checkYAML = `project: orders-api
source: src
app: { service: app, port: 8080, health: /health }
stend:
  postgres: { DB_HOST: postgres, DB_USER: app, DB_PASS: x, DB_NAME: orders }
reset:
  remigrate: [{ service: app, run: orders-api migrate reset }]
`

// checkFiles returns the files of a healthy project, with changes: an
// empty value removes a file.
func checkFiles(changes map[string]string) map[string]string {
	files := map[string]string{
		".stend/stend.yaml":  checkYAML,
		"docker-compose.yml": "services: {}\n",
		"src/main.go":        "package main\n",
	}
	for name, body := range changes {
		if body == "" {
			delete(files, name)
			continue
		}
		files[name] = body
	}
	return files
}

// checkStands returns stands in a new project with files and docker
// answered by f; this stend is the release v1.4.0.
func checkStands(t *testing.T, files map[string]string,
	f *fakeDocker) (s *stands, root string, out *bytes.Buffer) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "orders-api")
	writeProject(t, root, files)
	s, out, _ = testStands(t, root, &fakeDriver{})
	s.runner, s.version = f.run, "v1.4.0"
	return s, root, out
}

func TestCheck_Healthy(t *testing.T) {
	ws := t.TempDir()
	writeProject(t, ws, map[string]string{
		".stend/workspace.yaml": "dir: e2e\n",
		"src/main.go":           "package main\n",
	})
	root := filepath.Join(ws, "orders-api")
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": strings.Replace(checkYAML, "source: src",
			"source: ../src\nenv_files: [.env]", 1),
		".stend/local.yaml":  "stend: { aliases: [payments.internal] }\n",
		".env":               "DB_PASS=s3cret\n",
		"docker-compose.yml": "services: {}\n",
	})
	f := &fakeDocker{}
	s, out, _ := testStands(t, filepath.Join(root, ".stend"), &fakeDriver{})
	s.runner, s.version = f.run, "v1.4.0"
	s.Environ = []string{"PATH=/usr/bin", "DOCKER_HOST=unix:///run/x.sock"}

	if err := (&checkCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(ws, "src")
	want := "manifest  ok    orders-api in " + root + ", from " +
		"../.stend/workspace.yaml, .stend/stend.yaml, .stend/local.yaml, .env\n" +
		"docker    ok    Docker 29.10.1, compose 5.8.1\n" +
		"sources   ok    " + src + "\n" +
		"services  ok    application app, sidecar stend (generated, " +
		"ghcr.io/assanoff/stend:1.4.0)\n"
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
	}
	wantCalls := []string{"version", "compose version", "compose config"}
	if !slices.Equal(f.calls, wantCalls) {
		t.Fatalf("calls %q, want %q", f.calls, wantCalls)
	}
	if args := f.cmds[0].Args; !slices.Equal(args,
		[]string{"version", "--format", "{{.Server.Version}}"}) {
		t.Errorf("docker %q", args)
	}
	// docker gets the environment stend was started with; config reads the
	// compose files of the stand with its env files and sources
	for i, c := range f.cmds {
		if !slices.Contains(c.Env, "DOCKER_HOST=unix:///run/x.sock") {
			t.Errorf("%s: environment %q", f.calls[i], c.Env)
		}
	}
	config := f.cmds[2]
	for _, arg := range []string{"stend-orders-api", root,
		filepath.Join(root, "docker-compose.yml"), filepath.Join(root, ".env")} {
		if !slices.Contains(config.Args, arg) {
			t.Errorf("config args %q, want %s", config.Args, arg)
		}
	}
	if !slices.Contains(config.Env, "STEND_SOURCE="+src) {
		t.Errorf("config environment %q, want STEND_SOURCE", config.Env)
	}
}

// TestCheck_NoSource: a project that names no sources and has no
// build.run needs none.
func TestCheck_NoSource(t *testing.T) {
	f := &fakeDocker{}
	s, _, out := checkStands(t, checkFiles(map[string]string{
		".stend/stend.yaml": strings.Replace(checkYAML, "source: src\n", "",
			1),
		"src/main.go": "",
	}), f)
	if err := (&checkCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	want := "sources   ok    none needed: the manifest names none and has " +
		"no build.run\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("output:\n%s\nwant a line %s", out, want)
	}
}

func TestCheck_DescribedSidecar(t *testing.T) {
	f := &fakeDocker{replies: map[string]dockerReply{"compose config": {
		stdout: `{"services": {"app": {"ports": [{"target": 8080}]},
			"stend": {"ports": [{"target": 8081, "published": "8081"}]}}}`}}}
	s, _, out := checkStands(t, checkFiles(nil), f)
	// a sidecar of the compose files needs no image of this stend
	s.version = "(devel)"
	if err := (&checkCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	want := "services  ok    application app, sidecar stend (of the compose " +
		"files)\n"
	if !strings.HasSuffix(out.String(), want) {
		t.Errorf("output:\n%s\nwant it to end with:\n%s", out, want)
	}
}

func TestCheck_Problems(t *testing.T) {
	const (
		manifestOK = "manifest  ok    orders-api in ROOT, from " +
			".stend/stend.yaml\n"
		dockerOK   = "docker    ok    Docker 29.10.1, compose 5.8.1\n"
		sourcesOK  = "sources   ok    ROOT/src\n"
		servicesOK = "services  ok    application app, sidecar stend " +
			"(generated, ghcr.io/assanoff/stend:1.4.0)\n"
		skipped = "sources   skip  needs a manifest without problems\n" +
			"services  skip  needs a manifest without problems\n"
		noCompose = "services  skip  needs docker compose\n"
	)
	healthy := []string{"version", "compose version", "compose config"}
	tests := []struct {
		name    string
		files   map[string]string // changes to checkFiles
		replies map[string]dockerReply
		version string // of this stend; "": v1.4.0
		want    string // ROOT is the project, HOME stend's home
		wantErr string
		calls   []string
	}{
		{
			name: "manifest",
			files: map[string]string{
				".stend/stend.yaml": checkYAML + "colour: red\n",
				".stend/local.yaml": "stend: { imgae: x }\n",
			},
			want: "manifest  FAIL  2 problems\n" +
				"  - .stend/stend.yaml:8: unknown key \"colour\"\n" +
				"  - .stend/local.yaml:1: unknown key \"stend.imgae\"\n" +
				dockerOK + skipped,
			wantErr: "stend check found 2 problems",
			calls:   []string{"version", "compose version"},
		},
		{
			name: "unset variable",
			files: map[string]string{".stend/stend.yaml": checkYAML +
				"vars: { host: \"${STEND_TEST_UNSET}\" }\n"},
			want: "manifest  FAIL  1 problem\n" +
				"  - .stend/stend.yaml:8: vars.host: ${STEND_TEST_UNSET} is " +
				"not set and has no default\n" + dockerOK + skipped,
			calls: []string{"version", "compose version"},
		},
		{
			name: "missing env file",
			files: map[string]string{".stend/stend.yaml": checkYAML +
				"env_files: [.env.local]\n"},
			want: "manifest  FAIL  1 problem\n" +
				"  - .stend/stend.yaml:8: env_files[0]: .env.local: no such " +
				"file\n" + dockerOK + skipped,
			calls: []string{"version", "compose version"},
		},
		{
			name: "no docker",
			replies: map[string]dockerReply{
				"version": {code: -1, err: exec.ErrNotFound}},
			want: manifestOK +
				"docker    FAIL  1 problem\n" +
				"  - docker not found: stend needs Docker with compose 2.24 " +
				"or later\n" + sourcesOK + noCompose,
			calls: []string{"version"},
		},
		{
			name: "no daemon",
			replies: map[string]dockerReply{"version": {code: 1,
				stderr: "failed to connect to the docker API at " +
					"unix:///x.sock; check if the daemon is running\n"}},
			want: manifestOK +
				"docker    FAIL  1 problem\n" +
				"  - docker version: failed to connect to the docker API at " +
				"unix:///x.sock; check if the daemon is running\n" +
				sourcesOK + servicesOK,
			calls: healthy,
		},
		{
			name: "old compose",
			replies: map[string]dockerReply{
				"compose version": {stdout: "2.20.3\n"}},
			want: manifestOK +
				"docker    FAIL  1 problem\n" +
				"  - docker compose 2.20.3 is too old: stend needs compose " +
				"2.24 or later\n" + sourcesOK + noCompose,
			calls: []string{"version", "compose version"},
		},
		{
			name: "no compose plugin",
			replies: map[string]dockerReply{"compose version": {code: 1,
				stderr: "docker: unknown command: docker compose\n"}},
			want: manifestOK +
				"docker    FAIL  1 problem\n" +
				"  - docker compose is not available (docker: unknown " +
				"command: docker compose): stend needs compose 2.24 or " +
				"later\n" + sourcesOK + noCompose,
			calls: []string{"version", "compose version"},
		},
		{
			name: "missing sources",
			files: map[string]string{".stend/stend.yaml": strings.Replace(
				checkYAML, "source: src", "source: gone", 1)},
			want: manifestOK + dockerOK +
				"sources   FAIL  1 problem\n" +
				"  - .stend/stend.yaml:2: source: ROOT/gone: no such " +
				"directory\n" + servicesOK,
			calls: healthy,
		},
		{
			name: "git sources not cloned",
			files: map[string]string{".stend/stend.yaml": strings.Replace(
				checkYAML, "source: src", "source: { git: "+
					"https://git.example.org/shop/orders-api.git }", 1)},
			want: manifestOK + dockerOK +
				"sources   FAIL  1 problem\n" +
				"  - .stend/stend.yaml:2: source.git: " +
				"https://git.example.org/shop/orders-api.git has no " +
				"directory on this machine: set sources_dir or " +
				"sources.orders-api in HOME/config.yaml, or source in " +
				".stend/local.yaml, or give --source DIR to stend up or " +
				"stend test\n" + servicesOK,
			calls: healthy,
		},
		{
			name:  "no compose files",
			files: map[string]string{"docker-compose.yml": ""},
			want: manifestOK + dockerOK + sourcesOK +
				"services  FAIL  1 problem\n" +
				"  - .stend/stend.yaml: compose.files: not set, and ROOT " +
				"has none of compose.yaml, compose.yml, docker-compose.yml, " +
				"docker-compose.yaml\n",
			calls: []string{"version", "compose version"},
		},
		{
			name: "compose files that compose refuses",
			replies: map[string]dockerReply{"compose config": {code: 15,
				stderr: "yaml: line 3: bad indentation\nof a mapping\n"}},
			want: manifestOK + dockerOK + sourcesOK +
				"services  FAIL  1 problem\n" +
				"  - docker compose config: yaml: line 3: bad indentation\n" +
				"    of a mapping\n",
			calls: healthy,
		},
		{
			name: "health on a port that is not published",
			replies: map[string]dockerReply{"compose config": {
				stdout: `{"services": {"app": {"expose": ["8080"],
					"networks": {"default": null}}}}`}},
			want: manifestOK + dockerOK + sourcesOK +
				"services  FAIL  1 problem\n" +
				"  - .stend/stend.yaml:3: app.port: 8080 is not published by " +
				"app in the compose files, and stend up checks app.health " +
				"there: publish it, as ports: [\"8080\"]\n",
			calls: healthy,
		},
		{
			name: "sidecar of the compose files without its port",
			replies: map[string]dockerReply{"compose config": {
				stdout: `{"services": {"app": {"ports": [{"target": 8080}]},
					"stend": {"expose": ["8081"]}}}`}},
			want: manifestOK + dockerOK + sourcesOK +
				"services  FAIL  1 problem\n" +
				"  - .stend/stend.yaml: stend.port: 8081 is not published by " +
				"stend in the compose files, and stend up and stend suite " +
				"reach the sidecar there: publish it, as ports: [\"8081\"]\n",
			calls: healthy,
		},
		{
			name: "services the compose files lack",
			replies: map[string]dockerReply{"compose config": {
				stdout: `{"services": {"web": {}}}`}},
			version: "(devel)",
			want: manifestOK + dockerOK + sourcesOK +
				"services  FAIL  3 problems\n" +
				"  - .stend/stend.yaml:3: app.service: the compose files " +
				"have no service \"app\", only web\n" +
				"  - .stend/stend.yaml: stend.image: required: this stend " +
				"is (devel), not a release, and has no image of its own; set " +
				"it to an image of stend\n" +
				"  - .stend/stend.yaml:7: reset.remigrate[0].service: the " +
				"compose files have no service \"app\", only web\n",
			wantErr: "stend check found 3 problems",
			calls:   healthy,
		},
		{
			name: "module keys",
			files: map[string]string{".stend/stend.yaml": strings.Replace(
				checkYAML, "DB_USER: app, ", "DB_USR: app, ", 1)},
			want: manifestOK + dockerOK + sourcesOK +
				"services  FAIL  2 problems\n" +
				"  - .stend/stend.yaml:5: stend.postgres.DB_USR: unknown " +
				"key; the keys are DB_HOST, DB_PORT, DB_USER, DB_PASS, " +
				"DB_NAME\n" +
				"  - .stend/stend.yaml: stend.postgres.DB_USER: required\n",
			wantErr: "stend check found 2 problems",
			calls:   healthy,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeDocker{replies: tt.replies}
			s, root, out := checkStands(t, checkFiles(tt.files), f)
			if tt.version != "" {
				s.version = tt.version
			}
			err := (&checkCommand{}).run(context.Background(), s)
			wantErr := tt.wantErr
			if wantErr == "" {
				wantErr = "stend check found 1 problem"
			}
			if err == nil || err.Error() != wantErr {
				t.Errorf("err = %v, want %s", err, wantErr)
			}
			want := strings.NewReplacer("ROOT", root, "HOME", s.Home).
				Replace(tt.want)
			if out.String() != want {
				t.Errorf("output:\n%s\nwant:\n%s", out, want)
			}
			if !slices.Equal(f.calls, tt.calls) {
				t.Errorf("calls %q, want %q", f.calls, tt.calls)
			}
		})
	}
}

// TestCheck_Source: --source names the sources of a project whose manifest
// has only a git URL and no directory on this machine, relative to the
// working directory, and the compose files get them.
func TestCheck_Source(t *testing.T) {
	files := checkFiles(map[string]string{
		".stend/stend.yaml": strings.Replace(checkYAML, "source: src",
			"source: { git: https://git.example.org/shop/orders-api.git }", 1),
	})
	s, _, out := checkStands(t, files, &fakeDocker{})
	if err := (&checkCommand{}).run(t.Context(), s); err == nil {
		t.Fatalf("without --source: no error in\n%s", out)
	}

	f := &fakeDocker{}
	s, root, out := checkStands(t, files, f)
	t.Chdir(root)
	if err := (&checkCommand{Source: "src"}).run(t.Context(), s); err != nil {
		t.Fatalf("err = %v in\n%s", err, out)
	}
	src := filepath.Join(root, "src")
	if want := "sources   ok    " + src + "\n"; !strings.Contains(
		out.String(), want) {
		t.Errorf("output:\n%s\nwant a line %s", out, want)
	}
	config := f.cmds[slices.Index(f.calls, "compose config")]
	if want := "STEND_SOURCE=" + src; !slices.Contains(config.Env, want) {
		t.Errorf("compose config runs without %s", want)
	}

	s, _, _ = checkStands(t, files, &fakeDocker{})
	if err := (&checkCommand{Source: "gone"}).run(t.Context(), s); err == nil {
		t.Error("--source of a directory that is not there: no error")
	}
}

func TestCheck_NoManifest(t *testing.T) {
	for _, files := range []map[string]string{
		{"docker-compose.yml": "services: {}\n"},
		// the root of a workspace is no project
		{".stend/workspace.yaml": "dir: e2e\n"},
	} {
		f := &fakeDocker{}
		s, _, out := checkStands(t, files, f)
		err := (&checkCommand{}).run(context.Background(), s)
		if err == nil || !errors.Is(err, manifest.ErrNotFound) ||
			!strings.HasSuffix(err.Error(), "no .stend/stend.yaml here or "+
				"above: stend init writes one, -C names the directory of a "+
				"project") {
			t.Errorf("err = %v, want the error of up", err)
		}
		if out.Len() != 0 || len(f.calls) != 0 {
			t.Errorf("output %q, docker %q", out, f.calls)
		}
	}
}

func TestProblems(t *testing.T) {
	a, b, c := errors.New("a"), errors.New("b"), errors.New("c")
	wrapped := fmt.Errorf("x: %w", errors.Join(a, b))
	tests := []struct {
		err  error
		want []error
	}{
		{a, []error{a}},
		{errors.Join(a, errors.Join(b, nil, c)), []error{a, b, c}},
		// only joined errors are split
		{wrapped, []error{wrapped}},
	}
	for _, tt := range tests {
		if got := problems(tt.err); !slices.Equal(got, tt.want) {
			t.Errorf("problems(%q) = %q, want %q", tt.err, got, tt.want)
		}
	}
}

func TestPrintChecks(t *testing.T) {
	var out strings.Builder
	n := printChecks(&out, []check{
		{name: "manifest", found: "orders-api"},
		{name: "docker", problems: []error{errors.New("one\ntwo\n")}},
		{name: "sources", found: ""},
		{name: "services", skipped: "needs docker compose"},
	})
	want := "manifest  ok    orders-api\n" +
		"docker    FAIL  1 problem\n" +
		"  - one\n" +
		"    two\n" +
		"sources   ok\n" +
		"services  skip  needs docker compose\n"
	if n != 1 || out.String() != want {
		t.Errorf("printChecks = %d:\n%s\nwant 1:\n%s", n, out.String(), want)
	}
}

func TestConfig(t *testing.T) {
	ws := t.TempDir()
	writeProject(t, ws, map[string]string{
		".stend/workspace.yaml": `dir: e2e
source: { git: https://git.example.org/shop/orders-api.git }
stend:
  image: ghcr.io/assanoff/stend:1.4.0
  aliases: [payments.internal]
vars: { host: "app:8080" }
`,
	})
	root := filepath.Join(ws, "orders-api")
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": `project: orders-api
env_files: [.env]
build:
  run:
    - go build ${STEND_COVER_FLAGS} -o bin/orders-api ./cmd/orders-api
  env: { GOOS: linux }
compose:
  files: [docker-compose.yml]
  env: { DOCKERFILE: Dockerfile.local, REGISTRY_TOKEN: "${TOKEN}" }
app: { service: app, port: 8080 }
stend:
  docker: false
  postgres: { DB_HOST: postgres, DB_USER: app, DB_PASS: "${DB_PASS}", DB_NAME: orders }
  rabbitmq: { EVENTSOURCE_HOST: rabbitmq, EVENTSOURCE_PASSWORD: s3cret }
  centrifugo: { CENTRIFUGO_TOKEN_SECRET: s3cret, CENTRIFUGO_SUBSCRIPTION_SECRET: "" }
  consumers: [{ name: orders, exchange: orders, queue: stend.orders }]
vars: { greeting: "  hi  ", empty: "", password: s3cret, api_key: s3cret,
  db: "postgres://app:s3cret@db/orders" }
reset:
  remigrate: [{ service: app, run: "orders-api migrate reset" }]
coverage: {}
`,
		".stend/local.yaml": `source: ../src
app: { health: /health }
stend:
  postgres: { DB_HOST: localhost }
vars: { host: "${HOST}:8080" }
`,
		".env": "DB_PASS=s3cret\nTOKEN=s3cret\nHOST=gateway\n",
	})
	s, out, _ := testStands(t, filepath.Join(root, ".stend"), &fakeDriver{})

	if err := (&configCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	want := `.stend/stend.yaml:1         project                                    orders-api
../.stend/workspace.yaml:1  dir                                        e2e
.stend/local.yaml:1         source                                     ../src
.stend/stend.yaml:2         env_files[0]                               .env
.stend/stend.yaml:5         build.run[0]                               go build ${STEND_COVER_FLAGS} -o bin/orders-api ./cmd/orders-api
.stend/stend.yaml:6         build.env.GOOS                             linux
.stend/stend.yaml:8         compose.files[0]                           docker-compose.yml
.stend/stend.yaml:9         compose.env.DOCKERFILE                     Dockerfile.local
.stend/stend.yaml:9         compose.env.REGISTRY_TOKEN                 (hidden)
.stend/stend.yaml:10        app.service                                app
.stend/stend.yaml:10        app.port                                   8080
.stend/local.yaml:2         app.health                                 /health
default                     stend.service                              stend
default                     stend.port                                 8081
../.stend/workspace.yaml:4  stend.image                                ghcr.io/assanoff/stend:1.4.0
../.stend/workspace.yaml:5  stend.aliases[0]                           payments.internal
.stend/stend.yaml:12        stend.docker                               false
.stend/local.yaml:4         stend.postgres.DB_HOST                     localhost
.stend/stend.yaml:13        stend.postgres.DB_NAME                     orders
.stend/stend.yaml:13        stend.postgres.DB_PASS                     (hidden)
.stend/stend.yaml:13        stend.postgres.DB_USER                     app
.stend/stend.yaml:14        stend.rabbitmq.EVENTSOURCE_HOST            rabbitmq
.stend/stend.yaml:14        stend.rabbitmq.EVENTSOURCE_PASSWORD        (hidden)
.stend/stend.yaml:15        stend.centrifugo.CENTRIFUGO_SUBSCRIPTION_SECRET  ""
.stend/stend.yaml:15        stend.centrifugo.CENTRIFUGO_TOKEN_SECRET   (hidden)
.stend/stend.yaml:16        stend.consumers[0].name                    orders
.stend/stend.yaml:16        stend.consumers[0].exchange                orders
.stend/stend.yaml:16        stend.consumers[0].queue                   stend.orders
.stend/stend.yaml:17        vars.api_key                               (hidden)
.stend/stend.yaml:18        vars.db                                    postgres://app:(hidden)@db/orders
.stend/stend.yaml:17        vars.empty                                 ""
.stend/stend.yaml:17        vars.greeting                              "  hi  "
.stend/local.yaml:5         vars.host                                  gateway:8080
.stend/stend.yaml:17        vars.password                              (hidden)
.stend/stend.yaml:20        reset.remigrate[0].service                 app
.stend/stend.yaml:20        reset.remigrate[0].run                     orders-api migrate reset
default                     coverage.dir                               /covdata
default                     report                                     .stend/state/report
`
	// tabwriter pads every cell of a column to its widest one
	if got := squeeze(out.String()); got != squeeze(want) {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}
	if strings.Contains(out.String(), "s3cret") {
		t.Errorf("a secret is shown:\n%s", out)
	}
	if !aligned(out.String()) {
		t.Errorf("columns are not aligned:\n%s", out)
	}
}

// squeeze replaces every run of spaces in s by one space.
func squeeze(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.Join(lines, "\n")
}

// aligned tells whether the second column of the rows of s starts at the
// same place in every line.
func aligned(s string) bool {
	col := -1
	for line := range strings.Lines(s) {
		end := strings.IndexByte(line, ' ')
		if end < 0 {
			return false
		}
		start := len(line) - len(strings.TrimLeft(line[end:], " "))
		if col >= 0 && start != col {
			return false
		}
		col = start
	}
	return true
}

func TestConfig_NullSection(t *testing.T) {
	// a section whose keys are all commented out is null: its defaults
	// are still defaults
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": minimal + "stend:\n  # image: x\n",
	})
	s, out, _ := testStands(t, root, &fakeDriver{})
	if err := (&configCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	want := `.stend/stend.yaml:1 project orders-api
default dir .
.stend/stend.yaml:2 app.service app
.stend/stend.yaml:2 app.port 8080
default stend.service stend
default stend.port 8081
default report .stend/state/report
`
	if got := squeeze(out.String()); got != want {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}
}

func TestConfig_GitSource(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": minimal + "source:\n  git: " +
			"https://x-token:s3cret@git.example.org/shop/orders-api.git\n",
	})
	s, out, _ := testStands(t, root, &fakeDriver{})
	if err := (&configCommand{}).run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	want := ".stend/stend.yaml:4 source.git " +
		"https://x-token:(hidden)@git.example.org/shop/orders-api.git\n"
	if got := squeeze(out.String()); !strings.Contains(got, want) {
		t.Errorf("output:\n%s\nwant a line %s", out, want)
	}
}

func TestConfig_Errors(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name:  "no manifest",
			files: map[string]string{"docker-compose.yml": ""},
			want: "no .stend/stend.yaml here or above: stend init writes " +
				"one, -C names the directory of a project",
		},
		{
			name:  "bad manifest",
			files: map[string]string{".stend/stend.yaml": "project: x\n"},
			want:  ".stend/stend.yaml: app.service: required",
		},
		{
			name: "unset variable",
			files: map[string]string{".stend/stend.yaml": minimal +
				"vars: { host: \"${STEND_TEST_UNSET}\" }\n"},
			want: "vars.host: ${STEND_TEST_UNSET} is not set and has no " +
				"default",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeProject(t, root, tt.files)
			s, out, _ := testStands(t, root, &fakeDriver{})
			err := (&configCommand{}).run(context.Background(), s)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
			if out.Len() != 0 {
				t.Errorf("output %q", out)
			}
		})
	}
}

func TestConfigValue(t *testing.T) {
	tests := []struct {
		v      any
		secret bool
		want   string
	}{
		{"orders-api", false, "orders-api"},
		{"go build ${STEND_COVER_FLAGS} ./...", false,
			"go build ${STEND_COVER_FLAGS} ./..."},
		{"", false, `""`},
		{" x", false, `" x"`},
		{"a\nb", false, `"a\nb"`},
		{`say "hi"`, false, `"say \"hi\""`},
		{"привет", false, "привет"},
		{"s3cret", true, "(hidden)"},
		{"", true, `""`},
		{"postgres://app:s3cret@db:5432/orders", false,
			"postgres://app:(hidden)@db:5432/orders"},
		{"https://x-token:s3cret@git.example.org/a.git and " +
			"amqp://guest:pw@rabbitmq/", false,
			`https://x-token:(hidden)@git.example.org/a.git and ` +
				"amqp://guest:(hidden)@rabbitmq/"},
		{"https://ghp_t0ken@git.example.org/a.git", false,
			"https://(hidden)@git.example.org/a.git"},
		{"HTTP://ghp_t0ken@git.example.org/a.git", false,
			"HTTP://(hidden)@git.example.org/a.git"},
		{"ssh://git@git.example.org/a.git", false,
			"ssh://git@git.example.org/a.git"},
		{"git@git.example.org:shop/a.git", false,
			"git@git.example.org:shop/a.git"},
		{"postgres://app@db/orders", false, "postgres://app@db/orders"},
		{"user:pass@host", false, "user:(hidden)@host"},
		{"host=db user=shop password=s3cret dbname=shop", false,
			"host=db user=shop password=(hidden) dbname=shop"},
		{`host=db password='s3 c\'ret' dbname=shop`, false,
			"host=db password=(hidden) dbname=shop"},
		{"host=db password = s3cret sslpassword=other", false,
			"host=db password = (hidden) sslpassword=(hidden)"},
		{"Server=db;Uid=shop;Pwd=s3cret;Database=shop", false,
			"Server=db;Uid=shop;Pwd=(hidden);Database=shop"},
		{"jdbc:postgresql://db/shop?user=shop&password=s3cret&ssl=false",
			false, "jdbc:postgresql://db/shop?user=shop&password=(hidden)" +
				"&ssl=false"},
		{"DB_PASSWORD=s3cret ./app --api-token=abc -v", false,
			"DB_PASSWORD=(hidden) ./app --api-token=(hidden) -v"},
		{"shop:s3cret@tcp(db:3306)/shop", false,
			"shop:(hidden)@tcp(db:3306)/shop"},
		{"shop:s3/cr@t@tcp(db:3306)/shop?parseTime=true", false,
			"shop:(hidden)@tcp(db:3306)/shop?parseTime=true"},
		{"shop:/s3cret@tcp(db:3306)/shop", false,
			"shop:(hidden)@tcp(db:3306)/shop"},
		{"DSN=shop:s3cret@tcp(db)/shop ./app", false,
			"DSN=shop:(hidden)@tcp(db)/shop ./app"},
		{"postgres://app:s3@cret@db:5432/orders", false,
			"postgres://app:(hidden)@db:5432/orders"},
		{"postgres:16@sha256:0123abcd", false, "postgres:16@sha256:0123abcd"},
		{"registry.example.org/shop/app:v1", false,
			"registry.example.org/shop/app:v1"},
		{"go build -o /bin/app ./cmd/app && echo a:b", false,
			"go build -o /bin/app ./cmd/app && echo a:b"},
		{8080, false, "8080"},
		{true, false, "true"},
	}
	for _, tt := range tests {
		got := configValue(reflect.ValueOf(tt.v), tt.secret)
		if got != tt.want {
			t.Errorf("configValue(%q, %v) = %s, want %s", tt.v, tt.secret,
				got, tt.want)
		}
	}
}

// TestConfigRows_DSN: the value of a key named as a connection string is
// hidden whole, whatever its form.
func TestConfigRows_DSN(t *testing.T) {
	for _, key := range []string{"DATABASE_DSN", "mysqlDsn", "DB_PASS"} {
		if !secretKey.MatchString(key) {
			t.Errorf("the value of %s is not hidden", key)
		}
	}
	for _, key := range []string{"DATABASE_URL", "DB_HOST", "a"} {
		if secretKey.MatchString(key) {
			t.Errorf("the value of %s is hidden", key)
		}
	}
}
