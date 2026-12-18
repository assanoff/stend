package compose

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
)

var update = flag.Bool("update", false, "write the golden files of the tests")

// The configs default.json and copy.json in testdata/override are the
// config of the compose files in testdata/override/compose, by compose
// 5.8.1, for the default stand and for copy b. To write them again, in that
// directory:
//
//	export COMPOSE_DISABLE_ENV_FILE=1
//	docker compose -p stend-orders-api config --format json |
//		sed "s|$PWD|/src/orders-api|g" >../default.json
//	docker compose -p stend-orders-api_b config --format json |
//		sed "s|$PWD|/src/orders-api|g" >../copy.json

// overrideStand returns a stand of the project of the golden tests.
func overrideStand(name string) *environ.Env {
	return &environ.Env{
		Manifest: &manifest.Manifest{
			Paths:    manifest.Paths{Root: "/src/orders-api"},
			Project:  "orders-api",
			App:      manifest.App{Service: "app", Port: 8080},
			Stend:    manifest.Stend{Service: "stend", Port: 8081},
			Coverage: &manifest.Coverage{Packages: "./...", Dir: "/covdata"},
			Report:   ".stend/state/report",
		},
		Name: name,
	}
}

// readConfig reads a config of testdata/override.
func readConfig(t *testing.T, name string) *Config {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "override", name))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := parseConfig(data)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// golden compares got with the file testdata/<name>, or writes it with
// -update.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	file := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(file, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs (go test -update writes it):\n--- got\n%s--- want\n%s",
			file, got, want)
	}
}

func TestOverride_Golden(t *testing.T) {
	tests := []struct {
		name   string // of the golden file
		config string
		env    func() *environ.Env
	}{
		{
			// included services, fixed names, external networks and volumes,
			// a described sidecar, coverage
			name:   "default.yml",
			config: "default.json",
			env: func() *environ.Env {
				env := overrideStand("")
				env.Cover = true
				return env
			},
		},
		{
			// names of the default stand are fixed for a copy
			name:   "copy.yml",
			config: "copy.json",
			env:    func() *environ.Env { return overrideStand("b") },
		},
		{
			name:   "fixed-ports.yml",
			config: "copy.json",
			env: func() *environ.Env {
				env := overrideStand("b")
				env.FixedPorts = true
				return env
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Override(tt.env(), readConfig(t, tt.config))
			if err != nil {
				t.Fatal(err)
			}
			golden(t, filepath.Join("override", tt.name), got)
		})
	}
}

// TestOverride_Tags checks that the tags compose reads survive as tags: a
// quoted !reset or !override would be a value.
func TestOverride_Tags(t *testing.T) {
	got, err := Override(overrideStand("b"), readConfig(t, "copy.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	tags := map[string]string{}
	var walk func(n *yaml.Node, key string)
	walk = func(n *yaml.Node, key string) {
		if n.Kind == yaml.MappingNode {
			for i := 0; i < len(n.Content); i += 2 {
				walk(n.Content[i+1], key+"."+n.Content[i].Value)
			}
		}
		if strings.HasPrefix(n.Tag, "!") && !strings.HasPrefix(n.Tag, "!!") {
			tags[key] = n.Tag
		}
	}
	walk(doc.Content[0], "")
	want := map[string]string{
		".services.app.container_name":      "!reset",
		".services.app.ports":               "!override",
		".services.cache.container_name":    "!reset",
		".services.cache.ports":             "",
		".services.postgres.container_name": "!reset",
		".services.postgres.ports":          "!override",
		".services.stend.container_name":    "",
		".networks.backend.name":            "!reset",
		".networks.default.name":            "",
		".volumes.data.name":                "!reset",
		".volumes.cache.name":               "",
	}
	for key, tag := range want {
		if tags[key] != tag {
			t.Errorf("tag of %s = %q, want %q", key, tags[key], tag)
		}
	}
}

func TestOverride_GeneratedSidecar(t *testing.T) {
	// testdata/config.json has no stend service: it is generated, and the
	// override leaves it alone
	cfg, err := parseConfig(mustRead(t, "testdata/config.json"))
	if err != nil {
		t.Fatal(err)
	}
	env := overrideStand("")
	env.Cover = true
	got, err := Override(env, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	var names []string
	for name, s := range doc.Services {
		names = append(names, name)
		labels, _ := s["labels"].(map[string]any)
		if labels[environ.ManagedLabel] != "true" {
			t.Errorf("labels of %s = %v, want %s", name, labels,
				environ.ManagedLabel)
		}
	}
	slices.Sort(names)
	if want := []string{"app", "postgres", "rabbitmq", "worker"}; !slices.Equal(names, want) {
		t.Errorf("services = %v, want %v", names, want)
	}
	if _, ok := doc.Services["app"]["environment"]; !ok {
		t.Errorf("app = %v, want GOCOVERDIR", doc.Services["app"])
	}
}

func TestOverride_NoApplication(t *testing.T) {
	env := overrideStand("")
	env.Manifest.App.Service = "api"
	_, err := Override(env, readConfig(t, "default.json"))
	want := `.stend/stend.yaml: app.service: the compose files have no ` +
		`service "api", only app, cache, postgres, rabbitmq, stend, worker`
	if err == nil || err.Error() != want {
		t.Errorf("error = %v, want %s", err, want)
	}
}

func TestOverride_CoverDir(t *testing.T) {
	// a manifest that did not go through Load has no default
	env := overrideStand("")
	env.Cover = true
	env.Manifest.Coverage = nil
	cfg := &Config{Services: map[string]Service{"app": {}}}
	got, err := Override(env, cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := "GOCOVERDIR: " + manifest.DefaultCoverDir
	if !strings.Contains(string(got), want) {
		t.Errorf("override:\n%s\nwant %s", got, want)
	}
}

func TestEphemeral(t *testing.T) {
	tests := []struct {
		name  string
		ports []Port
		want  []string
	}{
		{
			name:  "fixed port",
			ports: []Port{{Target: 8080, Published: "8080", Protocol: "tcp"}},
			want:  []string{"127.0.0.1::8080"},
		},
		{
			name:  "no protocol is tcp",
			ports: []Port{{Target: 8080, Published: "8080"}},
			want:  []string{"127.0.0.1::8080"},
		},
		{
			name:  "range of host ports",
			ports: []Port{{Target: 80, Published: "8000-8002", Protocol: "tcp"}},
			want:  []string{"127.0.0.1::80"},
		},
		{
			name: "UDP on an address",
			ports: []Port{
				{Target: 9000, Published: "9000", HostIP: "0.0.0.0", Protocol: "udp"},
				{Target: 9001, Published: "9001", HostIP: "0.0.0.0", Protocol: "udp"},
			},
			want: []string{"127.0.0.1::9000/udp", "127.0.0.1::9001/udp"},
		},
		{
			name: "one target on TCP and UDP",
			ports: []Port{
				{Target: 53, Published: "53", Protocol: "tcp"},
				{Target: 53, Published: "53", Protocol: "udp"},
			},
			want: []string{"127.0.0.1::53", "127.0.0.1::53/udp"},
		},
		{
			name: "one target twice",
			ports: []Port{
				{Target: 8080, Published: "8080", Protocol: "tcp"},
				{Target: 8080, Published: "18080", Protocol: "tcp"},
			},
			want: []string{"127.0.0.1::8080"},
		},
		{
			name:  "not published on a fixed port",
			ports: []Port{{Target: 3000, Protocol: "tcp"}},
			want:  []string{"127.0.0.1::3000"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := ephemeral(tt.ports)
			if n.Tag != "!override" {
				t.Errorf("tag = %q, want !override", n.Tag)
			}
			var got []string
			for _, item := range n.Content {
				got = append(got, item.Value)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ports = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFixed(t *testing.T) {
	tests := []struct {
		name, project string
		want          bool
	}{
		{"orders-api", "orders-api", false},
		{"orders-api-db", "orders-api", false},
		{"orders-api_default", "orders-api", false},
		{"orders-api_b-stend", "orders-api_b", false},
		{"orders-api.db", "orders-api", false},
		{"", "orders-api", false},
		{"orders-pg", "orders-api", true},
		{"orders-api2-db", "orders-api", true},
		{"orders-apiX", "orders-api", true},
		{"orders-api-db", "orders-api_b", true},
		{"Orders-api-db", "orders-api", true},
	}
	for _, tt := range tests {
		if got := fixed(tt.name, tt.project); got != tt.want {
			t.Errorf("fixed(%q, %q) = %v, want %v", tt.name, tt.project,
				got, tt.want)
		}
	}
}

func mustRead(t *testing.T, file string) []byte {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
