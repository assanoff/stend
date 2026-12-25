package manifest

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// newProject writes files of the project orders-api, named relative to it,
// and finds it. "../.stend/workspace.yaml" lands in the directory above.
func newProject(t *testing.T, files map[string]string) Paths {
	t.Helper()
	project := filepath.Join(t.TempDir(), "orders-api")
	mkdir(t, filepath.Join(project, ".stend"))
	for name, content := range files {
		writeFile(t, filepath.Join(project, name), content)
	}
	p, err := Find(project)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// load loads a project made of files and fails the test on an error.
func load(t *testing.T, files map[string]string) *Manifest {
	t.Helper()
	m, err := Load(newProject(t, files))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return m
}

const fullManifest = `
project: orders-api
dir: e2e
source: .
env_files: [.env]
build:
  run:
    - go build -trimpath ${STEND_COVER_FLAGS} -o bin/orders-api ./cmd/orders-api
  env: { GOOS: linux, CGO_ENABLED: "0" }
compose:
  files: [docker-compose.yml]
  env: { DOCKERFILE: Dockerfile.local }
app:   { service: app, port: 8080, health: /health }
stend:
  service: stend
  port: 8081
  image: ghcr.io/assanoff/stend:1.4.0
  aliases: [payments.internal]
  docker: true
  postgres: { DB_HOST: postgres, DB_PORT: 5432, DB_USER: app, DB_PASS: app, DB_NAME: orders }
  rabbitmq: { EVENTSOURCE_HOST: rabbitmq }
  centrifugo: { CENTRIFUGO_WS_URL: "ws://centrifugo:9000/connection/websocket" }
  consumers:
    - { name: orders, exchange: orders, routing_key: order.created, queue: stend.orders, exchange_type: topic }
vars:  { host: "app:8080", stend_host: "localhost:8081" }
reset:
  remigrate:
    - { service: app, run: "orders-api migrate reset" }
coverage: { packages: ./..., dir: /app/covdata }
report: .stend/state/report
`

func TestLoad_Full(t *testing.T) {
	m := load(t, map[string]string{".stend/stend.yaml": fullManifest})

	want := Manifest{
		Paths:    m.Paths,
		Project:  "orders-api",
		Dir:      "e2e",
		Source:   Source{Path: "."},
		EnvFiles: []string{".env"},
		Build: Build{
			Run: []string{"go build -trimpath ${STEND_COVER_FLAGS} " +
				"-o bin/orders-api ./cmd/orders-api"},
			Env: map[string]string{"GOOS": "linux", "CGO_ENABLED": "0"},
		},
		Compose: Compose{
			Files: []string{"docker-compose.yml"},
			Env:   map[string]string{"DOCKERFILE": "Dockerfile.local"},
		},
		App: App{Service: "app", Port: 8080, Health: "/health"},
		Stend: Stend{
			Service: "stend",
			Port:    8081,
			Image:   "ghcr.io/assanoff/stend:1.4.0",
			Aliases: []string{"payments.internal"},
			Docker:  true,
			Postgres: map[string]string{
				"DB_HOST": "postgres", "DB_PORT": "5432", "DB_USER": "app",
				"DB_PASS": "app", "DB_NAME": "orders",
			},
			Rabbitmq: map[string]string{"EVENTSOURCE_HOST": "rabbitmq"},
			Centrifugo: map[string]string{
				"CENTRIFUGO_WS_URL": "ws://centrifugo:9000/connection/websocket",
			},
			Consumers: []Consumer{{
				Name: "orders", Exchange: "orders", RoutingKey: "order.created",
				Queue: "stend.orders", ExchangeType: "topic",
			}},
		},
		Vars: map[string]string{"host": "app:8080", "stend_host": "localhost:8081"},
		Reset: Reset{Remigrate: []Step{
			{Service: "app", Run: "orders-api migrate reset"},
		}},
		Coverage: &Coverage{Packages: "./...", Dir: "/app/covdata"},
		Report:   ".stend/state/report",
		origins:  m.origins,
	}
	if !reflect.DeepEqual(*m, want) {
		t.Errorf("manifest:\n got %+v\nwant %+v", *m, want)
	}

	file := m.Paths.Manifest()
	if o := m.Origin("app.port"); o != (Origin{File: file, Line: 13}) {
		t.Errorf("Origin(app.port) = %+v", o)
	}
	if o := m.Origin("stend.postgres.DB_PORT"); o != (Origin{File: file, Line: 20}) {
		t.Errorf("Origin(stend.postgres.DB_PORT) = %+v", o)
	}
	// a key inside a list has the origin of the list
	if o := m.Origin("reset.remigrate[0].run"); o != (Origin{File: file, Line: 28}) {
		t.Errorf("Origin(reset.remigrate[0].run) = %+v", o)
	}
}

func TestLoad_Minimal(t *testing.T) {
	m := load(t, map[string]string{
		".stend/stend.yaml": "project: orders-api\n" +
			"app: { service: app, port: 8080 }\n",
		".stend/local.yaml": "# nothing changed here\n",
	})

	if m.Dir != DefaultDir || m.Report != DefaultReport {
		t.Errorf("dir = %q, report = %q, want the defaults", m.Dir, m.Report)
	}
	if m.Stend.Service != DefaultStendService || m.Stend.Port != DefaultStendPort {
		t.Errorf("stend = %+v, want the default service and port", m.Stend)
	}
	if m.Coverage != nil {
		t.Errorf("coverage = %+v, want none", m.Coverage)
	}
	if m.Source != (Source{}) {
		t.Errorf("source = %+v, want none", m.Source)
	}
	for _, key := range []string{"dir", "report", "stend.service", "stend.port"} {
		if o := m.Origin(key); o != (Origin{}) {
			t.Errorf("Origin(%s) = %+v, want none for a default", key, o)
		}
	}
	if got, want := m.Path(m.Report), filepath.Join(m.Paths.Root, DefaultReport); got != want {
		t.Errorf("Path(report) = %s, want %s", got, want)
	}
	if got := m.Path("/abs/report"); got != "/abs/report" {
		t.Errorf("Path(/abs/report) = %s", got)
	}

	m = load(t, map[string]string{
		".stend/stend.yaml": "project: orders-api\n" +
			"app: { service: app, port: 8080 }\ncoverage: { packages: ./... }\n",
	})
	if m.Coverage == nil || m.Coverage.Dir != DefaultCoverDir {
		t.Errorf("coverage = %+v, want the default dir", m.Coverage)
	}
}

func TestOwnOrigin(t *testing.T) {
	// stend: with every key commented out is null
	m := load(t, map[string]string{
		".stend/stend.yaml": "project: orders-api\n" +
			"app: { service: app, port: 8080 }\n" +
			"stend:\n  # image: x\n" +
			"reset: { remigrate: [{ service: app, run: x }] }\n",
	})
	file := m.Paths.Manifest()
	tests := []struct {
		key  string
		want Origin
		ok   bool
	}{
		{"app.port", Origin{File: file, Line: 2}, true},
		{"stend", Origin{File: file, Line: 3}, true},
		// Origin gives these the origin of stend and of the list
		{"stend.port", Origin{}, false},
		{"reset.remigrate[0].run", Origin{}, false},
		{"reset.remigrate", Origin{File: file, Line: 5}, true},
		{"dir", Origin{}, false},
	}
	for _, tt := range tests {
		if o, ok := m.OwnOrigin(tt.key); o != tt.want || ok != tt.ok {
			t.Errorf("OwnOrigin(%s) = %+v, %v; want %+v, %v", tt.key, o, ok,
				tt.want, tt.ok)
		}
	}
	if o := m.Origin("stend.port"); o != (Origin{File: file, Line: 3}) {
		t.Errorf("Origin(stend.port) = %+v, want that of stend", o)
	}
}

func TestLoad_MergeOrder(t *testing.T) {
	m := load(t, map[string]string{
		"../.stend/workspace.yaml": `dir: e2e
source: { git: https://git.example.org/shop/orders-api.git }
env_files: [../.env, .env]
build:
  env: { GOOS: linux, CGO_ENABLED: "0" }
compose:
  files: [docker-compose.yml, docker-compose.e2e.yml]
app: { port: 8080, health: /health }
stend:
  image: ghcr.io/assanoff/stend:1.4.0
  postgres: { DB_HOST: postgres, DB_PORT: 5432, DB_USER: app }
coverage: { packages: ./... }
report: out/report
vars: { host: "app:8080" }
`,
		".stend/stend.yaml": `project: orders-api
app: { service: app }
env_files: [.env]
build:
  run: [go build ./cmd/orders-api]
  env: { CGO_ENABLED: "1" }
stend:
  postgres: { DB_NAME: orders }
vars: { stend_host: "localhost:8081" }
`,
		".stend/local.yaml": `source: ../orders-api-src
app:
  port: 9090
stend:
  postgres: { DB_USER: me }
coverage:
compose:
  files: [docker-compose.yml]
`,
	})

	// maps merge by key, everything else is replaced; later wins
	if m.Dir != "e2e" || m.Report != "out/report" {
		t.Errorf("dir = %q, report = %q", m.Dir, m.Report)
	}
	if m.Source != (Source{Path: "../orders-api-src"}) {
		t.Errorf("source = %+v, want the path of local.yaml", m.Source)
	}
	if !reflect.DeepEqual(m.EnvFiles, []string{".env"}) {
		t.Errorf("env_files = %v, want the list of stend.yaml", m.EnvFiles)
	}
	if !reflect.DeepEqual(m.Compose.Files, []string{"docker-compose.yml"}) {
		t.Errorf("compose.files = %v, want the list of local.yaml", m.Compose.Files)
	}
	wantEnv := map[string]string{"GOOS": "linux", "CGO_ENABLED": "1"}
	if !reflect.DeepEqual(m.Build.Env, wantEnv) {
		t.Errorf("build.env = %v, want %v", m.Build.Env, wantEnv)
	}
	if m.App != (App{Service: "app", Port: 9090, Health: "/health"}) {
		t.Errorf("app = %+v", m.App)
	}
	wantPG := map[string]string{
		"DB_HOST": "postgres", "DB_PORT": "5432", "DB_USER": "me", "DB_NAME": "orders",
	}
	if !reflect.DeepEqual(m.Stend.Postgres, wantPG) {
		t.Errorf("stend.postgres = %v, want %v", m.Stend.Postgres, wantPG)
	}
	wantVars := map[string]string{"host": "app:8080", "stend_host": "localhost:8081"}
	if !reflect.DeepEqual(m.Vars, wantVars) {
		t.Errorf("vars = %v, want %v", m.Vars, wantVars)
	}
	if m.Coverage != nil {
		t.Errorf("coverage = %+v, want none: local.yaml empties it", m.Coverage)
	}
	if m.Stend.Image != "ghcr.io/assanoff/stend:1.4.0" {
		t.Errorf("stend.image = %q", m.Stend.Image)
	}

	ws, manifest, local := m.Paths.Workspace, m.Paths.Manifest(), m.Paths.Local()
	origins := map[string]string{
		"dir":                    ws,
		"source":                 local,
		"source.git":             local,
		"env_files":              manifest,
		"build.run":              manifest,
		"build.env.GOOS":         ws,
		"build.env.CGO_ENABLED":  manifest,
		"compose.files":          local,
		"app.service":            manifest,
		"app.port":               local,
		"app.health":             ws,
		"stend.image":            ws,
		"stend.postgres.DB_HOST": ws,
		"stend.postgres.DB_USER": local,
		"stend.postgres.DB_NAME": manifest,
		"coverage":               local,
		"coverage.packages":      local,
		"report":                 ws,
		"vars.host":              ws,
		"vars.stend_host":        manifest,
		"stend.service":          "",
	}
	for key, file := range origins {
		if got := m.Origin(key).File; got != file {
			t.Errorf("Origin(%s).File = %q, want %q", key, got, file)
		}
	}
	if line := m.Origin("app.port").Line; line != 3 {
		t.Errorf("Origin(app.port).Line = %d, want 3", line)
	}

	// paths of workspace.yaml are relative to the project, not to the workspace
	if got, want := m.Path(m.Report), filepath.Join(m.Paths.Root, "out", "report"); got != want {
		t.Errorf("Path(report) = %s, want %s", got, want)
	}
}

func TestLoad_Aliases(t *testing.T) {
	m := load(t, map[string]string{
		".stend/stend.yaml": `project: orders-api
app: &app { service: app, port: 8080 }
reset:
  remigrate:
    - &step { service: app, run: "orders-api migrate reset" }
    - *step
`,
		".stend/local.yaml": "app: { health: /health }\n",
	})
	if m.App != (App{Service: "app", Port: 8080, Health: "/health"}) {
		t.Errorf("app = %+v", m.App)
	}
	step := Step{Service: "app", Run: "orders-api migrate reset"}
	if !reflect.DeepEqual(m.Reset.Remigrate, []Step{step, step}) {
		t.Errorf("reset.remigrate = %+v", m.Reset.Remigrate)
	}
}

func TestLoad_Errors(t *testing.T) {
	const app = "app:\n  service: app\n  port: 8080\n"
	tests := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{
			name:  "missing project",
			files: map[string]string{".stend/stend.yaml": app},
			want:  []string{".stend/stend.yaml: project: required"},
		},
		{
			name: "bad project name",
			files: map[string]string{
				".stend/stend.yaml": "project: Orders_API\n" + app,
			},
			want: []string{`.stend/stend.yaml:1: project: "Orders_API": use lowercase`},
		},
		{
			name: "bad project name from local.yaml",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app,
				".stend/local.yaml": "\nproject: orders_api\n",
			},
			want: []string{`.stend/local.yaml:2: project: "orders_api"`},
		},
		{
			name:  "missing application service and port",
			files: map[string]string{".stend/stend.yaml": "project: orders-api\n"},
			want: []string{
				".stend/stend.yaml: app.service: required",
				".stend/stend.yaml: app.port: required",
			},
		},
		{
			name: "application port out of range",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" +
					"app:\n  service: app\n  port: 70000\n",
			},
			want: []string{
				".stend/stend.yaml:4: app.port: 70000: want a port from 1 to 65535",
			},
		},
		{
			name: "stend port out of range in workspace.yaml",
			files: map[string]string{
				"../.stend/workspace.yaml": "stend:\n  port: -1\n",
				".stend/stend.yaml":        "project: orders-api\n" + app,
			},
			want: []string{"../.stend/workspace.yaml:2: stend.port: -1: want a port"},
		},
		{
			name: "stend service is the application",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app +
					"stend:\n  service: app\n",
			},
			want: []string{
				`.stend/stend.yaml:6: stend.service: "app" is also app.service`,
			},
		},
		{
			name: "remigrate steps without service and run",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app +
					"reset:\n  remigrate:\n    - run: migrate\n    - service: app\n",
			},
			want: []string{
				".stend/stend.yaml:7: reset.remigrate[0].service: required",
				".stend/stend.yaml:7: reset.remigrate[1].run: required",
			},
		},
		{
			name: "unknown key in stend.yaml",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app + "imgae: x\n",
			},
			want: []string{`.stend/stend.yaml:5: unknown key "imgae"`},
		},
		{
			name: "unknown key in workspace.yaml",
			files: map[string]string{
				"../.stend/workspace.yaml": "stend:\n  imgae: x\n",
				".stend/stend.yaml":        "project: orders-api\n" + app,
			},
			want: []string{`../.stend/workspace.yaml:2: unknown key "stend.imgae"`},
		},
		{
			name: "unknown key in local.yaml",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app,
				".stend/local.yaml": "app:\n  helth: /health\n",
			},
			want: []string{`.stend/local.yaml:2: unknown key "app.helth"`},
		},
		{
			name: "unknown key in a list item",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app +
					"reset:\n  remigrate:\n    - { service: app, cmd: x }\n",
			},
			want: []string{`.stend/stend.yaml:7: unknown key "reset.remigrate[0].cmd"`},
		},
		{
			name: "unknown key of source",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app +
					"source: { url: x }\n",
			},
			want: []string{`.stend/stend.yaml:5: unknown key "source.url"`},
		},
		{
			name: "duplicate key",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app + "project: other\n",
			},
			want: []string{`.stend/stend.yaml:5: duplicate key "project"`},
		},
		{
			name: "port is not a number",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" +
					"app:\n  service: app\n  port: \"8080\"\n",
			},
			want: []string{`.stend/stend.yaml:4: app.port: want a number, got "8080"`},
		},
		{
			name: "a value where a list belongs",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app + "env_files: .env\n",
			},
			want: []string{".stend/stend.yaml:5: env_files: want a list"},
		},
		{
			name: "a list where keys belong",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app + "vars: [a]\n",
			},
			want: []string{".stend/stend.yaml:5: vars: want keys and values"},
		},
		{
			name: "a list where one value belongs",
			files: map[string]string{
				".stend/stend.yaml": "project: [orders-api]\n" + app,
			},
			want: []string{".stend/stend.yaml:1: project: want a single value"},
		},
		{
			name: "not a boolean",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app +
					"stend:\n  docker: maybe\n",
			},
			want: []string{`.stend/stend.yaml:6: stend.docker: want true or false, got "maybe"`},
		},
		{
			name: "source is a list",
			files: map[string]string{
				".stend/stend.yaml": "project: orders-api\n" + app + "source: [a]\n",
			},
			want: []string{".stend/stend.yaml:5: source: want a path or { git: <url> }"},
		},
		{
			name:  "top level is not a map",
			files: map[string]string{".stend/stend.yaml": "- orders-api\n"},
			want:  []string{".stend/stend.yaml: line 1: want keys and values at the top"},
		},
		{
			name:  "syntax error",
			files: map[string]string{".stend/stend.yaml": "project: [orders-api\n"},
			want:  []string{".stend/stend.yaml: yaml: "},
		},
		{
			name: "every problem at once",
			files: map[string]string{
				"../.stend/workspace.yaml": "imgae: x\n",
				".stend/stend.yaml":        "project: orders-api\n" + app,
				".stend/local.yaml":        "app:\n  port: x\n",
			},
			want: []string{
				`../.stend/workspace.yaml:1: unknown key "imgae"`,
				`.stend/local.yaml:2: app.port: want a number, got "x"`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(newProject(t, tt.files))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error:\n%v\nwant it to contain %q", err, want)
				}
			}
		})
	}
}

// TestLoad_Version: the version of the format is optional and 1; a file of a
// newer format gives that problem alone, not those of its unknown keys.
func TestLoad_Version(t *testing.T) {
	const rest = "project: orders-api\napp: { service: app, port: 8080 }\n"
	const newer = "version: the manifest has the format version 2, and " +
		"this stend knows versions up to 1: update stend"
	const small = ": want the version of the manifest's format, from 1 to 1"
	tests := []struct {
		name  string
		files map[string]string
		want  string // the whole error; "" for none
	}{
		{"none", map[string]string{".stend/stend.yaml": rest}, ""},
		{"1", map[string]string{".stend/stend.yaml": "version: 1\n" + rest},
			""},
		{"newer", map[string]string{
			".stend/stend.yaml": "version: 2\nshards: 3\n" + rest},
			".stend/stend.yaml:1: " + newer},
		{"newer, 1 in local.yaml", map[string]string{
			".stend/stend.yaml": "version: 2\n" + rest,
			".stend/local.yaml": "version: 1\n"},
			".stend/stend.yaml:1: " + newer},
		{"0", map[string]string{".stend/stend.yaml": "version: 0\n" + rest},
			".stend/stend.yaml:1: version: 0" + small},
		{"negative", map[string]string{
			".stend/stend.yaml": "version: -1\n" + rest},
			".stend/stend.yaml:1: version: -1" + small},
		{"text", map[string]string{
			".stend/stend.yaml": "version: \"1\"\n" + rest},
			`.stend/stend.yaml:1: version: want a number, got "1"`},
		{"fraction", map[string]string{
			".stend/stend.yaml": "version: 1.5\n" + rest},
			`.stend/stend.yaml:1: version: want a number, got "1.5"`},
		{"list", map[string]string{
			".stend/stend.yaml": "version: [1]\n" + rest},
			".stend/stend.yaml:1: version: want a number, got a list"},
		{"too large", map[string]string{
			".stend/stend.yaml": "version: 18446744073709551615\n" + rest},
			".stend/stend.yaml:1: version: want a number, got " +
				`"18446744073709551615"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(newProject(t, tt.files))
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tt.want {
				t.Errorf("error %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoad_MissingManifest(t *testing.T) {
	_, err := Load(Paths{Root: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), ".stend/stend.yaml") {
		t.Errorf("err = %v, want one that names .stend/stend.yaml", err)
	}
}

// TestLoad_Needs: the names are parts of host names, and null in local.yaml
// takes one away.
func TestLoad_Needs(t *testing.T) {
	const app = "project: shop\napp: { service: app, port: 8080 }\n"
	root := t.TempDir()
	p := Paths{Root: root}
	write := func(file, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(p.Manifest(), app+"needs: { sms: ../sms, mail: ../mail }\n")
	write(p.Local(), "needs: { mail: null }\n")
	m, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Needs) != 1 || m.Needs["sms"] != "../sms" {
		t.Errorf("needs = %v, want sms alone", m.Needs)
	}
	write(p.Local(), "needs: { SMS_1: ../sms }\n")
	if _, err := Load(p); err == nil ||
		!strings.Contains(err.Error(), "needs.SMS_1") {
		t.Errorf("err = %v, want one of needs.SMS_1", err)
	}
}
