package compose

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joho/godotenv"
	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
)

// sidecarStand returns a stand of the project of the golden tests in the
// directory root, with tests in e2e/. Its compose files are those of
// testdata/config.json: they do not describe the sidecar.
func sidecarStand(root, name string) *environ.Env {
	return &environ.Env{
		Manifest: &manifest.Manifest{
			Paths:   manifest.Paths{Root: root},
			Project: "orders-api",
			Dir:     "e2e",
			App:     manifest.App{Service: "app", Port: 8080},
			Stend:   manifest.Stend{Service: "stend", Port: 8081},
			Report:  ".stend/state/report",
		},
		Name: name,
	}
}

// sidecarConfig returns testdata/config.json, compose files without the
// sidecar.
func sidecarConfig(t *testing.T) *Config {
	t.Helper()
	cfg, err := parseConfig(mustRead(t, filepath.Join("testdata", "config.json")))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// stateFiles returns the names of the files in the state directory of env.
func stateFiles(t *testing.T, env *environ.Env) []string {
	t.Helper()
	entries, err := os.ReadDir(env.StateDir())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func mkdirs(t *testing.T, root string, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWriteSidecar_Golden(t *testing.T) {
	tests := []struct {
		name  string // of the directory of the golden files
		setup func(t *testing.T, root string) *environ.Env
	}{
		{
			// aliases, networks, dependencies, every module, the test
			// directories, coverage
			name: "default",
			setup: func(t *testing.T, root string) *environ.Env {
				mkdirs(t, root, "e2e/tests", "e2e/mocks", "e2e/scenarios")
				err := os.WriteFile(filepath.Join(root, "e2e/mocks/mocks.yml"),
					nil, 0o644)
				if err != nil {
					t.Fatal(err)
				}
				env := sidecarStand(root, "")
				env.Cover = true
				m := env.Manifest
				m.Coverage = &manifest.Coverage{Dir: "/covdata"}
				m.Vars = map[string]string{"host": "app:8080",
					"stend_host": "localhost:8081", "token": "a$b"}
				m.Stend.Aliases = []string{"payments.internal", "geo.internal"}
				m.Stend.Postgres = map[string]string{"DB_HOST": "postgres",
					"DB_USER": "orders", "DB_PASS": `s3cr$t #1 'x' "y" \z`,
					"DB_NAME": "orders"}
				m.Stend.Rabbitmq = map[string]string{
					"EVENTSOURCE_HOST": "rabbitmq"}
				m.Stend.Centrifugo = map[string]string{
					"CENTRIFUGO_WS_URL": "ws://centrifugo:8000/connection/" +
						"websocket",
					"CENTRIFUGO_TOKEN_SECRET":        "token-secret",
					"CENTRIFUGO_SUBSCRIPTION_SECRET": `ends-in\`,
				}
				m.Stend.GRPC = map[string]string{"GRPC_TARGET": "app:9090",
					"GRPC_DESCRIPTORS": "mocks/orders.binpb"}
				m.Stend.Consumers = []manifest.Consumer{
					{Name: "orders", Exchange: "orders", ExchangeType: "topic",
						RoutingKey: "order.#", Queue: "stend.orders"},
					{Exchange: "payments"},
				}
				return env
			},
		},
		{
			// a copy with --fixed-ports, its own image, the Docker socket,
			// no modules and no test directories
			name: "docker",
			setup: func(t *testing.T, root string) *environ.Env {
				env := sidecarStand(root, "b")
				env.FixedPorts = true
				env.Manifest.Stend.Port = 9081
				env.Manifest.Stend.Image = "registry.example.com/stend:dev"
				env.Manifest.Stend.Docker = true
				return env
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			env := tt.setup(t, root)
			if err := writeSidecar(env, sidecarConfig(t),
				"v1.4.0"); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join("testdata", "sidecar", tt.name)
			want, err := os.ReadDir(dir)
			if err != nil && !*update {
				t.Fatal(err)
			}
			if *update {
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				want = nil
			}
			var wantNames []string
			for _, e := range want {
				wantNames = append(wantNames, e.Name())
			}
			got := stateFiles(t, env)
			if !*update && !slices.Equal(got, wantNames) {
				t.Errorf("files = %v, want %v", got, wantNames)
			}
			for _, name := range got {
				file := filepath.Join(env.StateDir(), name)
				fi, err := os.Stat(file)
				if err != nil {
					t.Fatal(err)
				}
				if fi.Mode().Perm() != 0o600 {
					t.Errorf("mode of %s = %v, want 0600", name, fi.Mode())
				}
				data := bytes.ReplaceAll(mustRead(t, file), []byte(root),
					[]byte("/src/orders-api"))
				if dirs := mountedDirs(env.Manifest); dirs != "" {
					data = bytes.ReplaceAll(data, []byte(dirs),
						[]byte(regexp.MustCompile(`\d+`).ReplaceAllString(dirs, "N")))
				}
				golden(t, filepath.Join("sidecar", tt.name, name), data)
			}
		})
	}
}

// TestWriteSidecar_EnvFiles reads the env files back as stend serve does.
func TestWriteSidecar_EnvFiles(t *testing.T) {
	env := sidecarStand(t.TempDir(), "")
	m := env.Manifest
	m.Stend.Postgres = map[string]string{"DB_HOST": "postgres",
		"DB_USER": "orders", "DB_PASS": `s3cr$t #1 'x' "y" \z`,
		"DB_NAME": "orders"}
	m.Stend.Rabbitmq = map[string]string{"EVENTSOURCE_HOST": "rabbitmq",
		"EVENTSOURCE_PASSWORD": `p"`}
	m.Stend.GRPC = map[string]string{"GRPC_TARGET": "app:9090"}
	if err := writeSidecar(env, sidecarConfig(t), "v1.4.0"); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		file string
		want map[string]string
	}{
		{"postgres.env", map[string]string{"DB_HOST": "postgres",
			"DB_PORT": "5432", "DB_USER": "orders",
			"DB_PASS": `s3cr$t #1 'x' "y" \z`, "DB_NAME": "orders"}},
		{"rabbitmq.env", map[string]string{"EVENTSOURCE_HOST": "rabbitmq",
			"EVENTSOURCE_PORT": "5672", "EVENTSOURCE_USER": "guest",
			"EVENTSOURCE_PASSWORD": `p"`}},
		// an optional key that is not set is not written
		{"grpc.env", map[string]string{"GRPC_TARGET": "app:9090"}},
	}
	for _, tt := range tests {
		got, err := godotenv.Read(filepath.Join(env.StateDir(), tt.file))
		if err != nil {
			t.Fatal(err)
		}
		if !equalMaps(got, tt.want) {
			t.Errorf("%s = %q, want %q", tt.file, got, tt.want)
		}
	}
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestEnvValue(t *testing.T) {
	values := []string{
		"", "plain", "with space", "  padded  ", "a$b", "${HOME}", "$(id)",
		`\$HOME`, "$", "#hash", "a #comment", `back\slash`, `a\nb`, `\\`,
		`"quoted"x`, `'single'`, `it's`, "multi\nline", "cr\r\nlf",
		"tab\there", `!bang`, "`tick`", "ünïcode",
		// bare: double quotes cannot end in these
		`ends-in"`, `ends-in\`, `a$b\`, `\$x"`, `#x"`, `$(id)\`,
	}
	for _, v := range values {
		ev, ok := envValue(v)
		if !ok {
			t.Errorf("envValue(%q) cannot be written", v)
			continue
		}
		got, err := godotenv.Unmarshal("K=" + ev + "\nNEXT=1\n")
		if err != nil {
			t.Errorf("envValue(%q) = %s: %v", v, ev, err)
			continue
		}
		if got["K"] != v || got["NEXT"] != "1" {
			t.Errorf("envValue(%q) = %s, read back as %q", v, ev, got)
		}
	}
	for _, v := range []string{`a b"`, `"x\`, `'x"`, "a\nb\\", `"`} {
		if ev, ok := envValue(v); ok {
			t.Errorf("envValue(%q) = %s, want no value", v, ev)
		}
	}
}

func TestWriteSidecar_Described(t *testing.T) {
	env := sidecarStand(t.TempDir(), "")
	env.Manifest.Stend.Postgres = map[string]string{"DB_HOST": "postgres"}
	dir := env.StateDir()
	mkdirs(t, dir, ".")
	for _, f := range []string{sidecarFile, "postgres.env", "override.yml"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// default.json describes the sidecar: nothing is generated, and the
	// manifest's modules are not read
	if err := writeSidecar(env, readConfig(t, "default.json"),
		"(devel)"); err != nil {
		t.Fatal(err)
	}
	got, want := stateFiles(t, env), []string{"override.yml"}
	if !slices.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}

	// no state directory yet
	env = sidecarStand(t.TempDir(), "")
	if err := writeSidecar(env, readConfig(t, "default.json"),
		"(devel)"); err != nil {
		t.Errorf("writeSidecar = %v", err)
	}
	if _, err := os.Stat(env.StateDir()); !os.IsNotExist(err) {
		t.Errorf("state directory: %v, want none", err)
	}
}

func TestWriteSidecar_Rewrite(t *testing.T) {
	env := sidecarStand(t.TempDir(), "")
	m := env.Manifest
	m.Stend.Rabbitmq = map[string]string{"EVENTSOURCE_HOST": "rabbitmq"}
	m.Stend.Consumers = []manifest.Consumer{{Queue: "stend.orders"}}
	cfg := sidecarConfig(t)
	if err := writeSidecar(env, cfg, "v1.4.0"); err != nil {
		t.Fatal(err)
	}
	// a file widened by hand is private again
	rabbit := filepath.Join(env.StateDir(), "rabbitmq.env")
	if err := os.Chmod(rabbit, 0o644); err != nil {
		t.Fatal(err)
	}
	m.Stend.Consumers = nil
	m.Stend.Postgres = map[string]string{"DB_HOST": "postgres",
		"DB_USER": "u", "DB_PASS": "p", "DB_NAME": "n"}
	if err := writeSidecar(env, cfg, "v1.4.0"); err != nil {
		t.Fatal(err)
	}
	want := []string{"postgres.env", "rabbitmq.env", sidecarFile}
	if got := stateFiles(t, env); !slices.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
	fi, err := os.Stat(rabbit)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode())
	}
	data := string(mustRead(t, filepath.Join(env.StateDir(), sidecarFile)))
	if strings.Contains(data, consumerFile) ||
		!strings.Contains(data, "/opt/stend/postgres.env") {
		t.Errorf("sidecar file:\n%s\nwant postgres.env, no consumers", data)
	}
}

// TestWriteSidecar_ModulesLabel: the sidecar file changes with a value of a
// module, which compose does not see in the module file, so that compose
// recreates the sidecar; it is the same on every other up.
func TestWriteSidecar_ModulesLabel(t *testing.T) {
	env := sidecarStand(t.TempDir(), "")
	cfg := sidecarConfig(t)
	write := func() string {
		t.Helper()
		if err := writeSidecar(env, cfg, "v1.4.0"); err != nil {
			t.Fatal(err)
		}
		return string(mustRead(t, filepath.Join(env.StateDir(), sidecarFile)))
	}
	if data := write(); strings.Contains(data, modulesLabel) {
		t.Errorf("sidecar file without modules:\n%s\nwant no %s", data,
			modulesLabel)
	}
	stend := &env.Manifest.Stend
	stend.Postgres = map[string]string{"DB_HOST": "postgres", "DB_USER": "u",
		"DB_PASS": "p", "DB_NAME": "n"}
	stend.Rabbitmq = map[string]string{"EVENTSOURCE_HOST": "rabbitmq"}
	stend.Consumers = []manifest.Consumer{{Queue: "stend.orders"}}
	first := write()
	if !strings.Contains(first, modulesLabel) {
		t.Errorf("sidecar file:\n%s\nwant %s", first, modulesLabel)
	}
	if again := write(); again != first {
		t.Errorf("sidecar file without a change:\n%s\nwant:\n%s", again, first)
	}
	stend.Postgres["DB_HOST"] = "replica"
	second := write()
	if second == first {
		t.Error("the sidecar file is the same after a change of DB_HOST")
	}
	stend.Consumers[0].Queue = "stend.payments"
	if write() == second {
		t.Error("the sidecar file is the same after a change of a consumer")
	}
}

// TestWriteSidecar_Errors checks that all problems come at once, each with
// the file, the line and the key, and that nothing is written.
func TestWriteSidecar_Errors(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, ".stend")
	manifestFile := `project: orders-api
app: { service: app, port: 8080 }
stend:
  port: 8080
  postgres:
    DB_HOST: postgres
    DB_HOTS: typo
    DB_USER: ""
  centrifugo:
    CENTRIFUGO_WS_URL: ws://centrifugo
    CENTRIFUGO_TOKEN_SECRET: 'a b"'
  consumers:
    - queue: stend.orders
  grpc:
    GRPC_DESCRIPTORS: ""
    GRPC_TARGETS: app:9090
`
	err := os.WriteFile(filepath.Join(root, ".stend", "stend.yaml"),
		[]byte(manifestFile), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(manifest.Paths{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	env := &environ.Env{Manifest: m}
	err = writeSidecar(env, sidecarConfig(t), "(devel)")
	if err == nil {
		t.Fatal("no error")
	}
	want := []string{
		".stend/stend.yaml: stend.image: required: this stend is (devel), " +
			"not a release, and has no image of its own; set it to an " +
			"image of stend",
		".stend/stend.yaml:7: stend.postgres.DB_HOTS: unknown key; the " +
			"keys are DB_HOST, DB_PORT, DB_USER, DB_PASS, DB_NAME",
		".stend/stend.yaml:8: stend.postgres.DB_USER: required",
		// a missing value belongs in stend.yaml, as in manifest.Load
		".stend/stend.yaml: stend.postgres.DB_PASS: required",
		".stend/stend.yaml: stend.postgres.DB_NAME: required",
		".stend/stend.yaml:11: stend.centrifugo.CENTRIFUGO_TOKEN_SECRET: " +
			`a value that ends in " or \ cannot hold a space in ` +
			"centrifugo.env",
		".stend/stend.yaml: " +
			"stend.centrifugo.CENTRIFUGO_SUBSCRIPTION_SECRET: required",
		".stend/stend.yaml:16: stend.grpc.GRPC_TARGETS: unknown key; the " +
			"keys are GRPC_TARGET, GRPC_DESCRIPTORS",
		".stend/stend.yaml: stend.grpc.GRPC_TARGET: required",
		".stend/stend.yaml:13: stend.consumers: the consumers need " +
			"stend.rabbitmq",
		".stend/stend.yaml:4: stend.port: 8080 is the port of the mock " +
			"engine of a generated sidecar: choose another, such as 8081",
	}
	if got := strings.Split(err.Error(), "\n"); !slices.Equal(got, want) {
		t.Errorf("errors:\n%s\nwant:\n%s", err, strings.Join(want, "\n"))
	}
	if _, err := os.Stat(env.StateDir()); !os.IsNotExist(err) {
		t.Errorf("state directory: %v, want none", err)
	}
}

func TestWriteSidecar_StateDir(t *testing.T) {
	// a state directory that cannot be made
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".stend"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := sidecarStand(root, "")
	err := writeSidecar(env, sidecarConfig(t), "v1.4.0")
	if err == nil || !strings.Contains(err.Error(), ".stend") {
		t.Errorf("error = %v, want one about the state directory", err)
	}
}

func TestSidecarImage(t *testing.T) {
	tests := []struct {
		image, version string
		want           string // empty: an error
	}{
		{"", "v1.4.0", "ghcr.io/assanoff/stend:1.4.0"},
		{"", "v0.12.3", "ghcr.io/assanoff/stend:0.12.3"},
		{"registry.example.com/stend:dev", "(devel)",
			"registry.example.com/stend:dev"},
		{"registry.example.com/stend:dev", "v1.4.0",
			"registry.example.com/stend:dev"},
		{"", "(devel)", ""},
		{"", "v1.4.1-0.20261218120000-0123456789ab", ""},
		{"", "v1.4.0+dirty", ""},
		{"", "1.4.0", ""},
	}
	for _, tt := range tests {
		m := &manifest.Manifest{Paths: manifest.Paths{Root: "/p"},
			Stend: manifest.Stend{Image: tt.image}}
		got, err := SidecarImage(m, tt.version)
		switch {
		case tt.want == "" && err == nil:
			t.Errorf("SidecarImage(%q, %q) = %s, want an error", tt.image,
				tt.version, got)
		case tt.want == "" && !strings.Contains(err.Error(), "stend.image"):
			t.Errorf("error = %v, want it to name stend.image", err)
		case tt.want != "" && (err != nil || got != tt.want):
			t.Errorf("SidecarImage(%q, %q) = %s, %v; want %s", tt.image,
				tt.version, got, err, tt.want)
		}
	}
}

func TestDependencies(t *testing.T) {
	app := Service{DependsOn: map[string]Dependency{
		"postgres": {Condition: "service_healthy", Required: true},
		"migrate": {Condition: "service_completed_successfully",
			Required: true},
		"cache": {Required: false},
	}}
	got, err := yaml.Marshal(dependencies(app))
	if err != nil {
		t.Fatal(err)
	}
	want := `cache:
    condition: service_started
    required: false
migrate:
    condition: service_completed_successfully
postgres:
    condition: service_healthy
`
	if string(got) != want {
		t.Errorf("depends_on:\n%s\nwant:\n%s", got, want)
	}
}

// TestSidecar_Networks checks the networks of an application without
// networks of its own: the sidecar gets none, and compose puts it on the
// default network.
func TestSidecar_Networks(t *testing.T) {
	env := sidecarStand(t.TempDir(), "")
	env.Manifest.Stend.Aliases = []string{"payments.internal"}
	cfg := &Config{
		Services: map[string]Service{
			"app": {NetworkMode: "host"},
		},
	}
	data, err := sidecar(env, cfg, "stend:dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if n, ok := doc.Services["stend"]["networks"]; ok {
		t.Errorf("networks = %v, want none", n)
	}
	if _, ok := doc.Services["stend"]["depends_on"]; ok {
		t.Errorf("depends_on = %v, want none", doc.Services["stend"])
	}
}

// TestSidecar_Order checks that the services are written in name order
// also when the sidecar's name sorts before the application's.
func TestSidecar_Order(t *testing.T) {
	env := sidecarStand(t.TempDir(), "")
	env.Manifest.App.Service = "web"
	cfg := &Config{Services: map[string]Service{"web": {}}}
	data, err := sidecar(env, cfg, "stend:dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	i, j := strings.Index(s, "\n  stend:"), strings.Index(s, "\n  web:")
	if i < 0 || j < i {
		t.Errorf("sidecar file:\n%s\nwant stend before web", s)
	}
}
