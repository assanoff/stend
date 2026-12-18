package compose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
)

// checkStand returns the default stand of the manifest yaml, loaded from
// .stend/stend.yaml of a new project directory.
func checkStand(t *testing.T, yaml string) *environ.Env {
	t.Helper()
	root := t.TempDir()
	mkdirs(t, root, ".stend")
	err := os.WriteFile(filepath.Join(root, ".stend", "stend.yaml"),
		[]byte(yaml), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(manifest.Paths{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	return &environ.Env{Manifest: m}
}

func TestCheck(t *testing.T) {
	const base = "project: orders-api\n" + // line 1
		"app: { service: app, port: 8080, health: /health }\n" // line 2
	app := Service{Ports: []Port{{Target: 8080, Protocol: "tcp"}}}
	db := Service{Image: "postgres:17"}
	sidecar := Service{Ports: []Port{{Target: 8081, Published: "8081",
		Protocol: "tcp"}}}
	tests := []struct {
		name     string
		yaml     string
		services map[string]Service
		version  string // "": a release
		want     []string
	}{
		{
			name:     "generated sidecar",
			yaml:     base + "stend: { postgres: { DB_HOST: postgres, DB_USER: app, DB_PASS: x, DB_NAME: orders } }\n",
			services: map[string]Service{"app": app, "postgres": db},
		},
		{
			name: "described sidecar on a devel build",
			yaml: base + "reset: { remigrate: [{ service: app, run: x }] }\n",
			services: map[string]Service{"app": app, "postgres": db,
				"stend": sidecar},
			version: "(devel)",
		},
		{
			name:     "application without health publishes nothing",
			yaml:     "project: orders-api\napp: { service: app, port: 8080 }\n",
			services: map[string]Service{"app": {}},
		},
		{
			name: "port without a protocol",
			yaml: base,
			services: map[string]Service{
				"app": {Ports: []Port{{Target: 8080}}}},
		},
		{
			name:     "remigrate in the generated sidecar",
			yaml:     base + "reset: { remigrate: [{ service: stend, run: x }] }\n",
			services: map[string]Service{"app": app},
		},
		{
			name:     "no application",
			yaml:     base,
			services: map[string]Service{"web": app, "postgres": db},
			want: []string{`.stend/stend.yaml:2: app.service: the compose ` +
				`files have no service "app", only postgres, web`},
		},
		{
			name: "no services",
			yaml: base,
			want: []string{`.stend/stend.yaml:2: app.service: the compose ` +
				`files have no service "app", nor any other`},
		},
		{
			name: "health on a port that is not published",
			yaml: base,
			services: map[string]Service{"app": {
				Expose: []string{"8080"},
				Ports: []Port{{Target: 8080, Protocol: "udp"},
					{Target: 9090, Protocol: "tcp"}}}},
			want: []string{`.stend/stend.yaml:2: app.port: 8080 is not ` +
				`published by app in the compose files, and stend up checks ` +
				`app.health there: publish it, as ports: ["8080"]`},
		},
		{
			name:     "described sidecar without its port",
			yaml:     base + "stend: { port: 9000 }\n",
			services: map[string]Service{"app": app, "stend": sidecar},
			want: []string{`.stend/stend.yaml:3: stend.port: 9000 is not ` +
				`published by stend in the compose files, and stend up and ` +
				`stend suite reach the sidecar there: publish it, as ports: ` +
				`["9000"]`},
		},
		{
			name: "generated sidecar on a devel build",
			yaml: base + "stend:\n" +
				"  postgres: { DB_HOST: postgres, DB_PASSWORD: x }\n",
			services: map[string]Service{"app": app},
			version:  "(devel)",
			want: []string{
				".stend/stend.yaml: stend.image: required: this stend is " +
					"(devel), not a release, and has no image of its own; " +
					"set it to an image of stend",
				".stend/stend.yaml:4: stend.postgres.DB_PASSWORD: unknown " +
					"key; the keys are DB_HOST, DB_PORT, DB_USER, DB_PASS, " +
					"DB_NAME",
				".stend/stend.yaml: stend.postgres.DB_USER: required",
				".stend/stend.yaml: stend.postgres.DB_PASS: required",
				".stend/stend.yaml: stend.postgres.DB_NAME: required",
			},
		},
		{
			name: "remigrate in a service the compose files lack",
			yaml: base + "reset:\n  remigrate:\n" +
				"    - { service: app, run: x }\n" +
				"    - { service: migrator, run: y }\n",
			services: map[string]Service{"app": app, "postgres": db},
			want: []string{`.stend/stend.yaml:5: reset.remigrate[1].service: ` +
				`the compose files have no service "migrator", only app, ` +
				`postgres`},
		},
		{
			name: "all at once",
			yaml: base + "stend: { consumers: [{ name: orders }] }\n" +
				"reset: { remigrate: [{ service: migrator, run: y }] }\n",
			services: map[string]Service{"web": {}},
			want: []string{
				`.stend/stend.yaml:2: app.service: the compose files have ` +
					`no service "app", only web`,
				".stend/stend.yaml:3: stend.consumers: the consumers need " +
					"stend.rabbitmq",
				`.stend/stend.yaml:4: reset.remigrate[0].service: the ` +
					`compose files have no service "migrator", only web`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := checkStand(t, tt.yaml)
			version := tt.version
			if version == "" {
				version = "v1.4.0"
			}
			err := Check(env, &Config{Services: tt.services}, version)
			var got []string
			if err != nil {
				got = strings.Split(err.Error(), "\n")
			}
			if strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"),
					strings.Join(tt.want, "\n"))
			}
		})
	}
}
