package scaffold

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/manifest"
)

var update = flag.Bool("update", false, "write the golden files of the tests")

// The configs in testdata/config are the results of docker compose config
// (compose 5.8.1) for the projects in testdata/projects, as init runs it.
// To write them again, in testdata/projects/<name>:
//
//	docker compose --project-name orders-api --project-directory "$PWD" \
//		--file <file> [--env-file .env] config [--no-interpolate] \
//		--format json | sed "s|$PWD|/src/orders-api|g"
//
// with COMPOSE_DISABLE_ENV_FILE=1 for a project without .env, and
// PG_PASS=x for multi; the .env of app is its file dotenv.

// fakeCompose answers docker compose config with the configs of a project
// of testdata/config and records the commands.
type fakeCompose struct {
	config, raw []byte
	// fail answers every command with exit code 1 and this stderr; rawFail
	// only the config without interpolation.
	fail, rawFail string
	err           error // of the runner
	calls         []compose.Cmd
}

// composeOf returns the fake compose of the project name of testdata.
func composeOf(t *testing.T, name string) *fakeCompose {
	t.Helper()
	read := func(file string) []byte {
		data, err := os.ReadFile(filepath.Join("testdata", "config", file))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	return &fakeCompose{config: read(name + ".json"),
		raw: read(name + ".raw.json")}
}

func (f *fakeCompose) run(_ context.Context, c compose.Cmd) (int, error) {
	f.calls = append(f.calls, c)
	rawCall := slices.Contains(c.Args, "--no-interpolate")
	switch {
	case f.err != nil:
		return -1, f.err
	case f.fail != "" || rawCall && f.rawFail != "":
		_, _ = fmt.Fprint(c.Stderr, f.fail+f.rawFail)
		return 1, nil
	case rawCall:
		_, _ = c.Stdout.Write(f.raw)
	default:
		_, _ = c.Stdout.Write(f.config)
	}
	return 0, nil
}

// fixture copies the project name of testdata/projects into a directory
// orders-api, the name of the project, and returns it. Its file dotenv
// becomes .env, which git is often told to ignore.
func fixture(t *testing.T, name string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "orders-api")
	src := filepath.Join("testdata", "projects", name)
	if err := os.CopyFS(root, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	err := os.Rename(filepath.Join(root, "dotenv"), filepath.Join(root, ".env"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return root
}

// emptyProject returns a directory orders-api with files.
func emptyProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "orders-api")
	writeFiles(t, root, files)
	return root
}

// writeFiles writes files, by path relative to root; a path ending in /
// is a directory.
func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// tree returns the files below root, relative to it, with slashes.
func tree(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry,
		err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// load loads and expands the manifest of the project in root, as up does,
// in an empty environment.
func load(t *testing.T, root string) *manifest.Manifest {
	t.Helper()
	paths, err := manifest.Find(root)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(paths)
	if err != nil {
		t.Fatalf("the manifest does not load: %v", err)
	}
	_, err = m.Expand(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("the manifest does not expand: %v", err)
	}
	return m
}

// golden compares the files written below root with those of
// testdata/golden/<name>, or writes them with -update.
func golden(t *testing.T, name, root string, written []string) {
	t.Helper()
	dir := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range written {
		got, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, f)
		if *update {
			writeFiles(t, dir, map[string]string{f: string(got)})
			continue
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs (go test -update writes it):\n--- got\n%s"+
				"--- want\n%s", file, got, want)
		}
	}
	if !*update {
		if want := tree(t, dir); !slices.Equal(sorted(written), want) {
			t.Errorf("written %q, golden files %q", sorted(written), want)
		}
	}
}

func sorted(s []string) []string {
	return slices.Sorted(slices.Values(s))
}

const (
	release = "v1.4.0"
	devel   = "(devel)"
)

func TestInit_Golden(t *testing.T) {
	tests := []struct {
		name    string // of the golden files
		root    func(t *testing.T) string
		compose string // project of testdata/config; empty runs none
		opts    Options
		written []string
		todo    []string
	}{
		{
			name:    "app",
			root:    func(t *testing.T) string { return fixture(t, "app") },
			compose: "app",
			opts:    Options{Version: release},
			written: []string{
				"e2e/tests/01.smoke/01.app.hurl",
				"e2e/tests/01.smoke/suite.conf",
				".stend/.gitignore",
				".stend/stend.yaml",
			},
		},
		{
			name:    "deps",
			root:    func(t *testing.T) string { return fixture(t, "deps") },
			compose: "deps",
			opts:    Options{App: "orders-api", Version: devel},
			written: []string{
				".stend/compose.yml",
				".stend/Dockerfile",
				".stend/Dockerfile.dockerignore",
				"e2e/tests/01.smoke/01.app.hurl",
				"e2e/tests/01.smoke/suite.conf",
				".stend/.gitignore",
				".stend/stend.yaml",
			},
			todo: []string{
				".stend/compose.yml: set the environment of orders-api, such " +
					"as the address of its database",
				".stend/stend.yaml: app.port: the port orders-api listens " +
					"on, also in .stend/compose.yml",
				".stend/stend.yaml: stend.image: this stend is (devel), not " +
					"a release, and has no image: set an image of stend",
			},
		},
		{
			name:    "multi",
			root:    func(t *testing.T) string { return fixture(t, "multi") },
			compose: "multi",
			opts:    Options{App: "api", Version: release},
			written: []string{
				"e2e/tests/01.smoke/01.app.hurl",
				"e2e/tests/01.smoke/suite.conf",
				".stend/.gitignore",
				".stend/stend.yaml",
			},
			todo: []string{
				".stend/stend.yaml: stend.postgres.DB_PASS: POSTGRES_PASSWORD " +
					"of postgres is ${PG_PASS:?set PG_PASS}, and the manifest " +
					"reads only ${NAME} and ${NAME:-default}",
			},
		},
		{
			name:    "sidecar",
			root:    func(t *testing.T) string { return fixture(t, "sidecar") },
			compose: "sidecar",
			opts: Options{Source: "git@git.example.org:shop/orders-api.git",
				Version: devel},
			written: []string{".stend/.gitignore", ".stend/stend.yaml"},
			todo: []string{
				".stend/stend.yaml: stend.port: e2e-stend does not publish " +
					"port 9000: add it to its ports in the compose files, " +
					"stend reaches the sidecar there",
			},
		},
		{
			name: "go",
			root: func(t *testing.T) string {
				return emptyProject(t, map[string]string{
					"go.mod":                 "module example.org/orders-api\n",
					"cmd/orders-api/main.go": "package main\n",
					"cmd/.hidden/x.go":       "package main\n",
				})
			},
			opts: Options{Version: release},
			written: []string{
				".stend/compose.yml",
				".stend/Dockerfile",
				".stend/Dockerfile.dockerignore",
				"e2e/tests/01.smoke/01.app.hurl",
				"e2e/tests/01.smoke/suite.conf",
				".stend/.gitignore",
				".stend/stend.yaml",
			},
			todo: []string{
				".stend/compose.yml: add the services app needs, such as " +
					"its database",
				".stend/compose.yml: set the environment of app, such as " +
					"the address of its database",
				".stend/stend.yaml: app.port: the port app listens on, " +
					"also in .stend/compose.yml",
			},
		},
		{
			name: "shared",
			root: func(t *testing.T) string {
				root := emptyProject(t, map[string]string{".env": "A=b\n"})
				_, err := Init(context.Background(), Options{
					Root: filepath.Dir(root), Workspace: true,
					Version: release})
				if err != nil {
					t.Fatal(err)
				}
				return root
			},
			opts: Options{Source: "https://git.example.org/shop/orders-api.git",
				App: "orders", Version: release},
			written: []string{
				".stend/compose.yml",
				"tests/01.smoke/01.app.hurl",
				"tests/01.smoke/suite.conf",
				".stend/.gitignore",
				".stend/stend.yaml",
			},
			todo: []string{
				".stend/compose.yml: add the services orders needs, such as " +
					"its database",
				".stend/compose.yml: set the environment of orders, such as " +
					"the address of its database",
				".stend/stend.yaml: app.port: the port orders listens on, " +
					"also in .stend/compose.yml",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := tt.root(t)
			fc := &fakeCompose{}
			if tt.compose != "" {
				fc = composeOf(t, tt.compose)
			}
			o := tt.opts
			o.Root, o.Runner = root, fc.run
			r, err := Init(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Written, tt.written) {
				t.Errorf("written:\n got %q\nwant %q", r.Written, tt.written)
			}
			if len(r.Skipped) > 0 {
				t.Errorf("skipped %q", r.Skipped)
			}
			if !slices.Equal(r.Todo, tt.todo) {
				t.Errorf("todo:\n got %q\nwant %q", r.Todo, tt.todo)
			}
			if r.Next != "stend up, then stend suite" {
				t.Errorf("next = %q", r.Next)
			}
			if tt.compose == "" && len(fc.calls) > 0 {
				t.Errorf("compose ran without compose files: %q",
					fc.calls[0].Args)
			}
			golden(t, tt.name, root, r.Written)
			load(t, root)
		})
	}
}

// TestInit_Manifest checks values of the written manifests as stend up
// reads them.
func TestInit_Manifest(t *testing.T) {
	root := fixture(t, "app")
	fc := composeOf(t, "app")
	if _, err := Init(context.Background(), Options{Root: root,
		Runner: fc.run, Version: release}); err != nil {
		t.Fatal(err)
	}
	m := load(t, root)
	// DB_PASS is ${DB_PASS} of .env: the secret stays there
	want := map[string]string{"DB_HOST": "postgres", "DB_USER": "orders",
		"DB_PASS": "secret", "DB_NAME": "orders"}
	if !reflect.DeepEqual(m.Stend.Postgres, want) {
		t.Errorf("stend.postgres = %v, want %v", m.Stend.Postgres, want)
	}
	want = map[string]string{"EVENTSOURCE_HOST": "rabbitmq",
		"EVENTSOURCE_USER": "orders", "EVENTSOURCE_PASSWORD": "p$ss"}
	if !reflect.DeepEqual(m.Stend.Rabbitmq, want) {
		t.Errorf("stend.rabbitmq = %v, want %v", m.Stend.Rabbitmq, want)
	}
	if m.Vars["host"] != "app:8080" || m.Dir != "e2e" || m.App.Port != 8080 {
		t.Errorf("vars %v, dir %q, port %d", m.Vars, m.Dir, m.App.Port)
	}

	root = fixture(t, "sidecar")
	fc = composeOf(t, "sidecar")
	if _, err := Init(context.Background(), Options{Root: root,
		Runner: fc.run, Source: "git@git.example.org:shop/orders-api.git",
		Version: release}); err != nil {
		t.Fatal(err)
	}
	m = load(t, root)
	src := manifest.Source{Git: "git@git.example.org:shop/orders-api.git"}
	if m.Source != src || m.Stend.Service != "e2e-stend" ||
		m.Stend.Port != 9000 || m.Stend.Postgres != nil || m.Dir != "." {
		t.Errorf("source %v, stend %+v, dir %q", m.Source, m.Stend, m.Dir)
	}
}

// TestInit_Values writes values that YAML or the manifest would read
// otherwise and checks that they load back as compose gives them.
func TestInit_Values(t *testing.T) {
	values := map[string]string{
		"POSTGRES_USER":     "007",
		"POSTGRES_PASSWORD": "a: #b $x ${y} 'q\"",
		"POSTGRES_DB":       "yes",
	}
	cfg, err := jsonConfig(values)
	if err != nil {
		t.Fatal(err)
	}
	root := emptyProject(t, map[string]string{"compose.yml": "services: {}\n"})
	fc := &fakeCompose{config: cfg, raw: cfg}
	if _, err := Init(context.Background(), Options{Root: root,
		Runner: fc.run, Version: release}); err != nil {
		t.Fatal(err)
	}
	m := load(t, root)
	want := map[string]string{"DB_HOST": "db", "DB_USER": "007",
		"DB_PASS": "a: #b $x ${y} 'q\"", "DB_NAME": "yes"}
	if !reflect.DeepEqual(m.Stend.Postgres, want) {
		t.Errorf("stend.postgres = %q, want %q", m.Stend.Postgres, want)
	}
}

// jsonConfig returns a config of compose with the application app and a
// PostgreSQL service db with the environment env, $ written as $$.
func jsonConfig(env map[string]string) ([]byte, error) {
	var b strings.Builder
	b.WriteString(`{"services": {"app": {"build": {"context": "."}, ` +
		`"ports": [{"target": 8080}], "depends_on": {"db": {}}}, ` +
		`"db": {"image": "postgres", "environment": {`)
	i := 0
	for k, v := range env {
		if i++; i > 1 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q: %q", k, strings.ReplaceAll(v, "$", "$$"))
	}
	b.WriteString("}}}}")
	return []byte(b.String()), nil
}

func TestInit_Compose(t *testing.T) {
	root := fixture(t, "app")
	fc := composeOf(t, "app")
	environ := []string{"PATH=/bin", "COMPOSE_FILE=x.yml"}
	if _, err := Init(context.Background(), Options{Root: root,
		Runner: fc.run, Version: release, Environ: environ}); err != nil {
		t.Fatal(err)
	}
	base := []string{"compose", "--project-name", "orders-api",
		"--project-directory", root,
		"--file", filepath.Join(root, "docker-compose.yml"),
		"--env-file", filepath.Join(root, ".env"), "config"}
	want := [][]string{
		append(slices.Clone(base), "--format", "json"),
		append(slices.Clone(base), "--no-interpolate", "--format", "json"),
	}
	if len(fc.calls) != len(want) {
		t.Fatalf("%d calls, want %d", len(fc.calls), len(want))
	}
	for i, c := range fc.calls {
		if c.Name != "docker" || !slices.Equal(c.Args, want[i]) {
			t.Errorf("call %d: %s %q, want docker %q", i, c.Name, c.Args, want[i])
		}
		wantEnv := []string{"PATH=/bin", "COMPOSE_PROJECT_NAME=orders-api",
			"STEND_SOURCE=" + root}
		if !slices.Equal(c.Env, wantEnv) {
			t.Errorf("call %d: env %q, want %q", i, c.Env, wantEnv)
		}
	}
}

func TestInit_ComposeSource(t *testing.T) {
	tests := []struct {
		name   string
		source func(root string) string
		want   string // STEND_SOURCE; empty for none
	}{
		{name: "application", source: func(string) string { return "" },
			want: "."},
		{name: "directory", source: func(string) string { return "../src" },
			want: "../src"},
		{name: "git", source: func(string) string {
			return "https://git.example.org/shop/orders-api.git"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := fixture(t, "app")
			writeFiles(t, filepath.Dir(root), map[string]string{"src/": ""})
			fc := composeOf(t, "app")
			_, err := Init(context.Background(), Options{Root: root,
				Runner: fc.run, Version: release, Source: tt.source(root),
				Environ: []string{}})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, kv := range fc.calls[0].Env {
				if v, ok := strings.CutPrefix(kv, "STEND_SOURCE="); ok {
					got = append(got, v)
				}
			}
			var want []string
			if tt.want != "" {
				want = []string{filepath.Join(root, tt.want)}
			}
			if !slices.Equal(got, want) {
				t.Errorf("STEND_SOURCE %q, want %q", got, want)
			}
		})
	}
}

func TestInit_Dir(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		opts  Options
		dir   string // of the manifest
		smoke string // the directory of the smoke test; empty for none
	}{
		{
			name:  "tests here",
			files: map[string]string{"tests/01.a/01.x.hurl": "GET http://x\n"},
			dir:   ".",
		},
		{
			name:  "tests in e2e",
			files: map[string]string{"e2e/tests/01.a/01.x.hurl": "GET http://x\n"},
			dir:   "e2e",
		},
		{
			name:  "empty tests in e2e",
			files: map[string]string{"e2e/tests/": ""},
			dir:   "e2e",
			smoke: "e2e/tests/01.smoke",
		},
		{
			name:  "tests without hurl files",
			files: map[string]string{"tests/integration_test.go": "package x\n"},
			dir:   "e2e",
			smoke: "e2e/tests/01.smoke",
		},
		{
			name:  "--dir",
			opts:  Options{Dir: "qa/stend"},
			dir:   "qa/stend",
			smoke: "qa/stend/tests/01.smoke",
		},
		{
			name:  "--dir absolute inside",
			opts:  Options{Dir: "ROOT/qa"},
			dir:   "qa",
			smoke: "qa/tests/01.smoke",
		},
		{
			name:  "--dir of another tool",
			files: map[string]string{"e2e/README.md": "x\n"},
			opts:  Options{Dir: "e2e"},
			dir:   "e2e",
			smoke: "e2e/tests/01.smoke",
		},
		{
			name:  "--source",
			files: map[string]string{"src/": ""},
			opts:  Options{Source: "src"},
			dir:   ".",
			smoke: "tests/01.smoke",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := fixture(t, "app")
			writeFiles(t, root, tt.files)
			o := tt.opts
			o.Dir = strings.Replace(o.Dir, "ROOT", root, 1)
			o.Root, o.Runner, o.Version = root, composeOf(t, "app").run, release
			r, err := Init(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			if m := load(t, root); m.Dir != tt.dir {
				t.Errorf("dir = %q, want %q", m.Dir, tt.dir)
			}
			var smoke []string
			if tt.smoke != "" {
				smoke = []string{tt.smoke + "/01.app.hurl",
					tt.smoke + "/suite.conf"}
			}
			got := slices.DeleteFunc(slices.Clone(r.Written),
				func(f string) bool { return strings.HasPrefix(f, ".stend/") })
			if !slices.Equal(got, smoke) {
				t.Errorf("tests written %q, want %q", got, smoke)
			}
		})
	}
}

func TestInit_Errors(t *testing.T) {
	tests := []struct {
		name    string
		project string // of testdata; empty for an empty one
		files   map[string]string
		opts    Options
		fc      func(t *testing.T) *fakeCompose
		want    string
		is      error
	}{
		{
			name:    "foreign e2e",
			project: "app",
			files:   map[string]string{"e2e/README.md": "x\n"},
			want: "e2e/ is here and has no tests/, so it belongs to " +
				"another tool: name the directory of the tests with --dir",
		},
		{
			name:    "e2e is a file",
			project: "app",
			files:   map[string]string{"e2e": "x\n"},
			want:    "e2e/ is here and has no tests/",
		},
		{
			name:    "--dir outside",
			project: "app",
			opts:    Options{Dir: "../tests"},
			want:    "--dir ../tests: want a directory inside the project",
		},
		{
			name:    "--source neither",
			project: "app",
			opts:    Options{Source: "../nowhere"},
			want: "--source ../nowhere: not a directory, nor a git URL " +
				"such as https://host/path/name.git or git@host:path/name.git",
		},
		{
			name:    "several with build",
			project: "multi",
			want: "api, worker all have build, so which one is the " +
				"application? Name it with --app",
		},
		{
			name:    "none with build",
			project: "deps",
			want: "no service of compose.yaml has build, so which one is " +
				"the application? Name it with --app; a name that is not " +
				"among postgres, rabbitmq adds the application in " +
				".stend/compose.yml",
		},
		{
			name:    "--app is the sidecar",
			project: "sidecar",
			opts:    Options{App: "e2e-stend"},
			want:    "--app e2e-stend: that is the stend sidecar",
		},
		{
			name:    "--app that is no service name",
			project: "app",
			opts:    Options{App: "my app"},
			want: `--app "my app": want a service name of compose: ` +
				`letters, digits, '.', '_' and '-', not starting with '-'`,
		},
		{
			name:    "--app with a colon",
			project: "deps",
			opts:    Options{App: "api:v2"},
			want:    `--app "api:v2": want a service name of compose`,
		},
		{
			name:    "compose fails",
			project: "app",
			fc: func(*testing.T) *fakeCompose {
				return &fakeCompose{fail: "services.app: bad\n"}
			},
			want: "read the compose files: docker compose config: " +
				"services.app: bad",
		},
		{
			name:    "no docker",
			project: "app",
			fc: func(*testing.T) *fakeCompose {
				return &fakeCompose{err: exec.ErrNotFound}
			},
			is: compose.ErrNoDocker,
		},
		{
			name:  "manifest here",
			files: map[string]string{".stend/stend.yaml": "project: x\n"},
			want: ".stend/stend.yaml is there already: stend init writes no " +
				"file over it",
		},
		{
			name:  "--workspace with --app",
			opts:  Options{Workspace: true, App: "x"},
			want:  "--workspace writes only .stend/workspace.yaml: --dir, --source and --app are for a project",
			files: map[string]string{},
		},
		{
			name: "workspace here",
			opts: Options{Workspace: true},
			files: map[string]string{
				".stend/workspace.yaml": "# mine\n",
			},
			want: ".stend/workspace.yaml is there already: stend init " +
				"writes no file over it",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := emptyProject(t, nil)
			if tt.project != "" {
				root = fixture(t, tt.project)
			}
			writeFiles(t, root, tt.files)
			before := tree(t, root)
			fc := &fakeCompose{}
			switch {
			case tt.fc != nil:
				fc = tt.fc(t)
			case tt.project != "":
				fc = composeOf(t, tt.project)
			}
			o := tt.opts
			o.Root, o.Runner, o.Version = root, fc.run, release
			r, err := Init(context.Background(), o)
			switch {
			case err == nil:
				t.Fatal("no error")
			case tt.is != nil && !errors.Is(err, tt.is):
				t.Errorf("error %v is not %v", err, tt.is)
			case tt.want != "" && err.Error() != tt.want &&
				!strings.HasPrefix(err.Error(), tt.want):
				t.Errorf("error:\n got %s\nwant %s", err, tt.want)
			}
			if r != nil {
				t.Errorf("result %+v", r)
			}
			if after := tree(t, root); !slices.Equal(after, before) {
				t.Errorf("files changed:\n%q\n%q", before, after)
			}
		})
	}
}

func TestInit_InsideProject(t *testing.T) {
	parent := emptyProject(t, map[string]string{
		".stend/stend.yaml": "project: x\n",
	})
	root := filepath.Join(parent, "sub")
	writeFiles(t, root, nil)
	_, err := Init(context.Background(), Options{Root: root})
	want := root + " is inside the project " + parent + ": stend init " +
		"writes no project into another"
	if err == nil || err.Error() != want {
		t.Errorf("error %v, want %s", err, want)
	}
}

// TestInit_NeverOverwrites checks that files there already are left as
// they are, and their TODOs are not listed.
func TestInit_NeverOverwrites(t *testing.T) {
	root := fixture(t, "deps")
	mine := map[string]string{
		".stend/compose.yml":                "# mine\n",
		".stend/.gitignore":                 "# mine\n",
		"e2e/tests/01.smoke/suite.conf":     "# mine\n",
		"e2e/tests/01.smoke/01.app.hurl/":   "",
		"e2e/mocks/mocks.yml":               "# mine\n",
		".stend/local.yaml":                 "# mine\n",
		".stend/state/envs/default/x.yml":   "# mine\n",
		"e2e/tests/01.smoke/README.md":      "# mine\n",
		"e2e/tests/02.other/notes.txt":      "# mine\n",
		"e2e/scenarios/01.flow/flow.json":   "{}\n",
		"e2e/tests/01.smoke/data/body.json": "{}\n",
	}
	writeFiles(t, root, mine)
	r, err := Init(context.Background(), Options{Root: root, App: "orders-api",
		Runner: composeOf(t, "deps").run, Version: release})
	if err != nil {
		t.Fatal(err)
	}
	wantSkipped := []string{".stend/compose.yml", "e2e/tests/01.smoke/01.app.hurl",
		"e2e/tests/01.smoke/suite.conf", ".stend/.gitignore"}
	if !slices.Equal(r.Skipped, wantSkipped) {
		t.Errorf("skipped:\n got %q\nwant %q", r.Skipped, wantSkipped)
	}
	wantWritten := []string{".stend/Dockerfile",
		".stend/Dockerfile.dockerignore", ".stend/stend.yaml"}
	if !slices.Equal(r.Written, wantWritten) {
		t.Errorf("written %q, want %q", r.Written, wantWritten)
	}
	for _, td := range r.Todo {
		if strings.HasPrefix(td, composeFile) {
			t.Errorf("TODO of a file not written: %s", td)
		}
	}
	for name, data := range mine {
		if strings.HasSuffix(name, "/") {
			continue
		}
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(got) != data {
			t.Errorf("%s changed: %q, %v", name, got, err)
		}
	}
	load(t, root)
}

// TestInit_HalfWay checks that the files written before an error are
// listed, and that init runs again after it.
func TestInit_HalfWay(t *testing.T) {
	root := fixture(t, "app")
	writeFiles(t, root, map[string]string{".stend": "a file\n"})
	o := Options{Root: root, Runner: composeOf(t, "app").run, Version: release}
	r, err := Init(context.Background(), o)
	if err == nil {
		t.Fatal("no error")
	}
	want := []string{"e2e/tests/01.smoke/01.app.hurl",
		"e2e/tests/01.smoke/suite.conf"}
	if r == nil || !slices.Equal(r.Written, want) {
		t.Fatalf("result %+v, want written %q", r, want)
	}
	if err := os.Remove(filepath.Join(root, ".stend")); err != nil {
		t.Fatal(err)
	}
	r, err = Init(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	// the smoke test is a test of e2e/ now
	want = []string{".stend/.gitignore", ".stend/stend.yaml"}
	if !slices.Equal(r.Written, want) || len(r.Skipped) > 0 {
		t.Errorf("written %q, skipped %q; want written %q", r.Written,
			r.Skipped, want)
	}
	if m := load(t, root); m.Dir != "e2e" {
		t.Errorf("dir = %q", m.Dir)
	}
}

func TestInit_RawFails(t *testing.T) {
	for _, tt := range []struct {
		name, rawFail string
		raw           []byte
		want          string
	}{
		{name: "fails", rawFail: "no\n", want: "read the compose files as " +
			"written: docker compose config: no"},
		{name: "not JSON", raw: []byte("{"), want: "read the compose files " +
			"as written: docker compose config --no-interpolate: unexpected " +
			"end of JSON input"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := fixture(t, "app")
			fc := composeOf(t, "app")
			fc.rawFail = tt.rawFail
			if tt.raw != nil {
				fc.raw = tt.raw
			}
			// the value compose resolves, a password of .env, is not
			// written instead of the value as written
			_, err := Init(context.Background(), Options{Root: root,
				Runner: fc.run, Version: release})
			if err == nil || err.Error() != tt.want {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if _, err := os.Stat(filepath.Join(root, manifestFile)); err == nil {
				t.Error("the manifest was written")
			}
		})
	}
}

func TestInit_SourceDirectory(t *testing.T) {
	root := emptyProject(t, nil)
	src := filepath.Join(filepath.Dir(root), "src", "orders-api")
	writeFiles(t, src, map[string]string{"go.mod": "module x\n",
		"cmd/orders-api/main.go": "package main\n"})
	r, err := Init(context.Background(), Options{Root: root,
		Source: "../src/orders-api", Version: release})
	if err != nil {
		t.Fatal(err)
	}
	// no build.run for sources elsewhere: their Dockerfile builds the image
	want := ".stend/compose.yml: the sources have no Dockerfile: write one, " +
		"or give app an image"
	if !slices.Contains(r.Todo, want) {
		t.Errorf("todo %q lacks %q", r.Todo, want)
	}
	m := load(t, root)
	if m.Source.Path != "../src/orders-api" || len(m.Build.Run) > 0 {
		t.Errorf("source %+v, build %+v", m.Source, m.Build)
	}
	got, err := m.SourceDir("", nil)
	if err != nil || got != src {
		t.Errorf("SourceDir = %q, %v; want %q", got, err, src)
	}
	if slices.Contains(r.Written, dockerFile) {
		t.Errorf("wrote %s", dockerFile)
	}
}

func TestInit_NoGoCommand(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		todo  bool // the Dockerfile is missing
	}{
		{name: "Dockerfile", files: map[string]string{"Dockerfile": "FROM x\n"}},
		{name: "nothing", todo: true},
		{name: "two commands", files: map[string]string{"go.mod": "module x\n",
			"cmd/a/main.go": "package main\n", "cmd/b/main.go": "package main\n",
			"Dockerfile": "FROM x\n"}},
		{name: "libraries", todo: true, files: map[string]string{
			"go.mod": "module x\n", "x.go": "package x\n",
			"gen.go":          "//go:build ignore\n\npackage main\n",
			"cmd/cmd.go":      "package cmd\n",
			"cmd/flags/x.go":  "package flags\n",
			"cmd/empty/x.txt": ""}},
		{name: "a command without go.mod", todo: true, files: map[string]string{
			"main.go": "package main\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := emptyProject(t, tt.files)
			r, err := Init(context.Background(), Options{Root: root,
				Version: release})
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(r.Written, dockerFile) {
				t.Errorf("wrote %s", dockerFile)
			}
			want := ".stend/compose.yml: the sources have no Dockerfile: " +
				"write one, or give app an image"
			if slices.Contains(r.Todo, want) != tt.todo {
				t.Errorf("todo %q", r.Todo)
			}
			if m := load(t, root); len(m.Build.Run) > 0 {
				t.Errorf("build %+v", m.Build)
			}
			data, err := os.ReadFile(filepath.Join(root, composeFile))
			if err != nil || strings.Contains(string(data), "dockerfile:") {
				t.Errorf("%s:\n%s %v", composeFile, data, err)
			}
		})
	}
}

// TestInit_GoCommand: build.run builds the main package of the module, in its
// root or in cmd/; of several without a Dockerfile the first, with a TODO.
func TestInit_GoCommand(t *testing.T) {
	const main = "package main\n"
	tests := []struct {
		name  string
		files map[string]string
		run   string // the end of build.run
		image string // the binary its image copies
		todo  string // of build.run; "" is none
	}{
		{"root", map[string]string{"main.go": main, "Dockerfile": "FROM x\n"},
			"-o bin/app .", "bin/app", ""},
		{"root and a library in cmd", map[string]string{"main.go": main,
			"cmd/root.go": "package cmd\n", "cmd/x/x.go": "package x\n"},
			"-o bin/app .", "bin/app", ""},
		{"a library beside the command", map[string]string{
			"cmd/api/main.go": main, "cmd/flags/flags.go": "package flags\n"},
			"-o bin/api ./cmd/api", "bin/api", ""},
		{"root and a tool", map[string]string{"main.go": main,
			"cmd/tool/main.go": main}, "-o bin/app .", "bin/app",
			"check that . is the application: the module has also ./cmd/tool"},
		{"several", map[string]string{"cmd/worker/main.go": main,
			"cmd/api/main.go": main, "cmd/cron/main.go": main},
			"-o bin/api ./cmd/api", "bin/api", "check that ./cmd/api is the " +
				"application: the module has also ./cmd/cron, ./cmd/worker"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.files["go.mod"] = "module x\n"
			root := emptyProject(t, tt.files)
			r, err := Init(context.Background(), Options{Root: root,
				Version: release})
			if err != nil {
				t.Fatal(err)
			}
			run := load(t, root).Build.Run
			if len(run) != 1 || !strings.HasSuffix(run[0], tt.run) {
				t.Errorf("build.run = %q, want the end %q", run, tt.run)
			}
			data, err := os.ReadFile(filepath.Join(root, dockerFile))
			if err != nil || !strings.Contains(string(data), "COPY "+tt.image+" ") {
				t.Errorf("%s:\n%s %v: want it to copy %s", dockerFile, data, err,
					tt.image)
			}
			var got string
			for _, line := range r.Todo {
				if text, ok := strings.CutPrefix(line, manifestFile+": build.run: "); ok {
					got = text
				}
			}
			if got != tt.todo {
				t.Errorf("todo of build.run = %q, want %q", got, tt.todo)
			}
			manifest, err := os.ReadFile(filepath.Join(root, manifestFile))
			if err != nil || strings.Contains(string(manifest), "TODO: build.run") !=
				(tt.todo != "") {
				t.Errorf("%s:\n%s %v", manifestFile, manifest, err)
			}
		})
	}
}

func TestInit_Workspace(t *testing.T) {
	root := emptyProject(t, nil)
	r, err := Init(context.Background(), Options{Root: root, Workspace: true,
		Version: devel})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Written, []string{workspaceFile}) {
		t.Errorf("written %q", r.Written)
	}
	if r.Next != "stend init --source <git URL of the application> in a "+
		"directory of each application" {
		t.Errorf("next = %q", r.Next)
	}
	golden(t, "workspace", root, r.Written)
	data := workspace(release)
	if !strings.Contains(data, "#   image: ghcr.io/assanoff/stend:1.4.0\n") {
		t.Errorf("workspace of a release:\n%s", data)
	}
}

func TestResult_Print(t *testing.T) {
	r := &Result{
		Written: []string{".stend/stend.yaml", ".stend/.gitignore"},
		Skipped: []string{".stend/compose.yml"},
		Todo:    []string{".stend/stend.yaml: app.port: the port"},
		Next:    "stend up, then stend suite",
	}
	var b strings.Builder
	r.Print(&b)
	want := `wrote .stend/stend.yaml
wrote .stend/.gitignore
left .stend/compose.yml as it is: it is there already

left to fill in, marked TODO in the files:
  .stend/stend.yaml: app.port: the port

next: stend up, then stend suite
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
	b.Reset()
	(&Result{Written: []string{"a"}}).Print(&b)
	if b.String() != "wrote a\n" {
		t.Errorf("got %q", b.String())
	}
}

func TestProjectName(t *testing.T) {
	tests := map[string]string{
		"orders-api":     "orders-api",
		"Orders_API.v2":  "orders-api-v2",
		"--x--":          "x",
		"my service (1)": "my-service-1",
		"___":            "",
	}
	for in, want := range tests {
		if got := projectName(in); got != want {
			t.Errorf("projectName(%q) = %q, want %q", in, got, want)
		}
	}
	root := emptyProject(t, nil)
	root2 := filepath.Join(filepath.Dir(root), "___")
	writeFiles(t, root2, map[string]string{"Dockerfile": "FROM x\n"})
	r, err := Init(context.Background(), Options{Root: root2,
		Version: release})
	if err != nil {
		t.Fatal(err)
	}
	want := ".stend/stend.yaml: project: the name of the directory makes " +
		"no project name: use lowercase letters, digits and hyphens"
	if !slices.Contains(r.Todo, want) {
		t.Errorf("todo %q", r.Todo)
	}
	if m := load(t, root2); m.Project != "app" {
		t.Errorf("project = %q", m.Project)
	}
}

func TestFindSource(t *testing.T) {
	root := emptyProject(t, map[string]string{"src/": ""})
	tests := []struct {
		flag, source, git string
	}{
		{flag: "", source: "."},
		{flag: "src", source: "src"},
		{flag: filepath.Join(root, "src"), source: "src"},
		{flag: ".", source: "."},
		{flag: "https://git.example.org/shop/orders-api.git",
			git: "https://git.example.org/shop/orders-api.git"},
		{flag: "ssh://git@git.example.org:2222/shop/orders-api.git",
			git: "ssh://git@git.example.org:2222/shop/orders-api.git"},
		{flag: "git@git.example.org:shop/orders-api.git",
			git: "git@git.example.org:shop/orders-api.git"},
	}
	for _, tt := range tests {
		p := &project{root: root}
		if err := p.findSource(tt.flag); err != nil {
			t.Errorf("%q: %v", tt.flag, err)
			continue
		}
		if p.source != tt.source || p.git != tt.git {
			t.Errorf("%q: source %q, git %q; want %q, %q", tt.flag, p.source,
				p.git, tt.source, tt.git)
		}
	}
	for _, bad := range []string{"missing", "host:path", "https://host",
		"git@host"} {
		p := &project{root: root}
		if err := p.findSource(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestImageName(t *testing.T) {
	tests := map[string]string{
		"postgres":                            "postgres",
		"postgres:17-alpine":                  "postgres",
		"docker.io/library/postgres:16":       "postgres",
		"localhost:5000/postgres:16":          "postgres",
		"postgres@sha256:abc":                 "postgres",
		"ghcr.io/assanoff/stend:1.2.0":        "stend",
		"bitnami/postgresql:16":               "postgresql",
		"rabbitmq:3.13-management-alpine":     "rabbitmq",
		"registry.example.org/x/rabbitmq:3@x": "rabbitmq",
		"":                                    "",
	}
	for in, want := range tests {
		if got := imageName(in); got != want {
			t.Errorf("imageName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFindPort(t *testing.T) {
	tests := []struct {
		name string
		sv   compose.Service
		want int
		todo string
	}{
		{name: "published", want: 9000,
			sv: compose.Service{Ports: []compose.Port{{Target: 9000, Protocol: "tcp"}}}},
		{name: "exposed", sv: compose.Service{Expose: []string{"8000-8010"}},
			want: 8000},
		{name: "udp only", sv: compose.Service{
			Ports:  []compose.Port{{Target: 53, Protocol: "udp"}},
			Expose: []string{"54/udp", "x"}},
			want: 8080, todo: "app.port: the compose files give app no " +
				"port: write the port it listens on"},
		{name: "several", sv: compose.Service{
			Ports: []compose.Port{{Target: 8080, Protocol: "tcp"},
				{Target: 8080, Protocol: "tcp"}, {Target: 9090}},
			Expose: []string{"9100/tcp"}},
			want: 8080, todo: "app.port: app has the ports 8080, 9090, 9100: " +
				"check that 8080 is the port of its HTTP API"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &project{app: "app"}
			p.findPort(tt.sv)
			var todos []string
			for _, td := range p.todos {
				todos = append(todos, td.text)
			}
			var want []string
			if tt.todo != "" {
				want = []string{tt.todo}
			}
			if p.port != tt.want || !slices.Equal(todos, want) {
				t.Errorf("port %d, todo %q; want %d, %q", p.port, todos,
					tt.want, want)
			}
		})
	}
}

func TestPick(t *testing.T) {
	cfg := &compose.Config{Services: map[string]compose.Service{
		"app":   {Build: &compose.Build{}},
		"a-db":  {Image: "postgres:16"},
		"b-db":  {Image: "postgres:17"},
		"cache": {Image: "redis"},
		"mq":    {Image: "rabbitmq"},
	}}
	names := []string{"a-db", "app", "b-db", "cache", "mq"}
	p := &project{app: "app"}
	tests := []struct {
		deps   map[string]compose.Dependency
		image  string
		want   string
		others []string
	}{
		{image: "postgres", want: "a-db", others: []string{"b-db"}},
		{image: "postgres", want: "b-db",
			deps: map[string]compose.Dependency{"b-db": {}, "cache": {}}},
		{image: "rabbitmq", want: "mq"},
		{image: "mysql"},
	}
	for _, tt := range tests {
		got, others := p.pick(cfg, names, tt.deps, tt.image)
		if got != tt.want || !slices.Equal(others, tt.others) {
			t.Errorf("pick %s %v = %q %q, want %q %q", tt.image, tt.deps,
				got, others, tt.want, tt.others)
		}
	}
}

// TestFromConfig_Todos checks the TODOs of the database and broker.
func TestFromConfig_Todos(t *testing.T) {
	cfg := &compose.Config{Services: map[string]compose.Service{
		"app": {Build: &compose.Build{}, Ports: []compose.Port{{Target: 80}}},
		"db":  {Image: "postgres"},
		"db2": {Image: "postgres"},
		"mq":  {Image: "rabbitmq"},
		"mq2": {Image: "rabbitmq"},
		"amq": {Image: "rabbitmq"},
	}}
	raw := rawEnv{"db": {"POSTGRES_USER": "${U:?no}"}}
	p := &project{}
	if err := p.fromConfig(cfg, raw, ""); err != nil {
		t.Fatal(err)
	}
	var todos []string
	for _, td := range p.todos {
		todos = append(todos, td.text)
	}
	want := []string{
		"stend.postgres: db2 are PostgreSQL too: check that db is the " +
			"database of the application",
		"stend.rabbitmq: mq, mq2 are RabbitMQ too: check that amq is the " +
			"broker of the application",
		"stend.postgres.DB_USER: POSTGRES_USER of db is ${U:?no}, and the " +
			"manifest reads only ${NAME} and ${NAME:-default}",
		"stend.postgres.DB_PASS: db sets no POSTGRES_PASSWORD: write the " +
			"password of its database",
	}
	if !slices.Equal(todos, want) {
		t.Errorf("todos:\n got %q\nwant %q", todos, want)
	}
	wantPG := []keyValue{{"DB_HOST", "db"}, {"DB_USER", "postgres"},
		{"DB_NAME", "postgres"}}
	if !slices.Equal(p.postgres, wantPG) {
		t.Errorf("postgres %v, want %v", p.postgres, wantPG)
	}
	if want := []keyValue{{"EVENTSOURCE_HOST", "amq"}}; !slices.Equal(
		p.rabbitmq, want) {
		t.Errorf("rabbitmq %v, want %v", p.rabbitmq, want)
	}
}

func TestParseRawEnv(t *testing.T) {
	data := `{"services": {
		"a": {"environment": {"S": "${X}", "N": 5432, "B": true, "E": null}},
		"b": {"environment": ["K=v=w", "FROM_SHELL", "P=${Y:-1}"]},
		"c": {},
		"d": {"environment": "odd"}
	}}`
	got, err := parseRawEnv([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	want := rawEnv{
		"a": {"S": "${X}", "N": "5432", "B": "true"},
		"b": {"K": "v=w", "P": "${Y:-1}"},
		"c": {},
		"d": {},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if _, err := parseRawEnv([]byte("{")); err == nil {
		t.Error("no error for bad JSON")
	}
}

func TestValue(t *testing.T) {
	e := serviceEnv{
		name: "db",
		resolved: map[string]string{"VAR": "secret", "BARE": "x", "LIT": "p$$w",
			"DEF": "1", "ONLY": "v", "SHELL": "from shell"},
		raw: map[string]string{"VAR": "${PASS}", "BARE": "$PASS",
			"LIT": "p$$w", "DEF": "${A:-${B:-1}}", "ONLY": "v",
			"BAD": "${X?no}"},
	}
	tests := []struct {
		name, want string
		ok         bool
	}{
		{name: "VAR", want: "${PASS}", ok: true}, // kept as written
		{name: "BARE", want: "x", ok: true},      // $PASS: compose's value
		{name: "LIT", want: "p$$w", ok: true},    // $$ means $ in both
		{name: "DEF", want: "${A:-${B:-1}}", ok: true},
		{name: "ONLY", want: "v", ok: true},
		{name: "SHELL", want: "from shell", ok: true}, // not in the files
		{name: "MISSING"},
		{name: "BAD"},
	}
	for _, tt := range tests {
		p := &project{}
		got, ok := p.value(e, "stend.x."+tt.name, tt.name)
		if got != tt.want || ok != tt.ok {
			t.Errorf("%s: %q %v, want %q %v", tt.name, got, ok, tt.want, tt.ok)
		}
		if bad := tt.name == "BAD"; bad != (len(p.todos) == 1) {
			t.Errorf("%s: todos %v", tt.name, p.todos)
		}
	}
	for s, want := range map[string]bool{"$A": true, "a$": true, "$$": false,
		"${A}": false, "x$$y${B}": false, "$${A}$B": true, "": false} {
		if got := bareVar(s); got != want {
			t.Errorf("bareVar(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestQuote(t *testing.T) {
	tests := []struct{ in, block, flow string }{
		{in: "orders-api", block: "orders-api", flow: "orders-api"},
		{in: "app:8080", block: "app:8080", flow: "app:8080"},
		{in: "007", block: `"007"`, flow: `"007"`},
		{in: "a,b", block: "a,b", flow: `"a,b"`},
		{in: "x\ny", block: `"x\ny"`, flow: `"x\ny"`},
		{in: "", block: `""`, flow: `""`},
	}
	for _, tt := range tests {
		if got := quote(tt.in); got != tt.block {
			t.Errorf("quote(%q) = %s, want %s", tt.in, got, tt.block)
		}
		if got := flowItem(tt.in); got != tt.flow {
			t.Errorf("flowItem(%q) = %s, want %s", tt.in, got, tt.flow)
		}
	}
	if got := flow([]string{"a.yml", "b,c"}); got != `[a.yml, "b,c"]` {
		t.Errorf("flow = %s", got)
	}
}

func TestFindSidecar(t *testing.T) {
	tests := []struct {
		name     string
		services map[string]compose.Service
		stend    string
		port     int
		todo     bool
	}{
		{name: "named stend", services: map[string]compose.Service{
			"stend": {Image: "x", Ports: []compose.Port{{Target: 8081}}},
			"other": {Image: "ghcr.io/assanoff/stend:1.0.0"},
		}, stend: "stend", port: 8081},
		{name: "by image", services: map[string]compose.Service{
			"b": {Image: "ghcr.io/assanoff/stend:1.0.0",
				Environment: map[string]string{"STEND_PORT": "x$$"}},
			"c": {Image: "stend"},
		}, stend: "b", port: 8081, todo: true},
		{name: "none", services: map[string]compose.Service{
			"app": {Image: "stendhal"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &compose.Config{Services: tt.services}
			p := &project{}
			p.findSidecar(cfg, slices.Sorted(maps.Keys(tt.services)))
			if p.stend != tt.stend || p.stendPort != tt.port ||
				p.hasTodo("stend.port") != tt.todo {
				t.Errorf("stend %q, port %d, todos %v", p.stend, p.stendPort,
					p.todos)
			}
		})
	}
}
