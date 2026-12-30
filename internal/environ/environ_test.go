package environ

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/manifest"
)

func TestID(t *testing.T) {
	env := &Env{Manifest: &manifest.Manifest{Project: "orders-api"}}
	// not orders-api, the name compose gives the same files by hand
	if got := env.ID(); got != "stend-orders-api" {
		t.Errorf("ID of the default stand = %q, want stend-orders-api", got)
	}
	env.Name = "b"
	if got := env.ID(); got != "stend-orders-api_b" {
		t.Errorf("ID of copy b = %q, want stend-orders-api_b", got)
	}
}

func TestCheckName(t *testing.T) {
	// "" is the default stand
	for _, name := range []string{"", "b", "copy-2", "2", "pr-1234"} {
		if err := CheckName(name); err != nil {
			t.Errorf("CheckName(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"Copy", "copy_2", "-copy", "a b", "a/b"} {
		if err := CheckName(name); err == nil {
			t.Errorf("CheckName(%q) = nil, want an error", name)
		}
	}
	err := CheckName("default")
	if err == nil || !strings.Contains(err.Error(), "leave --name out") {
		t.Errorf("CheckName(default) = %v, want the default stand", err)
	}
}

func TestDirs(t *testing.T) {
	env := &Env{Manifest: &manifest.Manifest{
		Paths:  manifest.Paths{Root: "/src/orders-api"},
		Report: "out/report",
	}}
	const state = "/src/orders-api/.stend/state/envs/"
	tests := []struct {
		name, state, report string
	}{
		{"", state + "default", "/src/orders-api/out/report"},
		{"b", state + "b", state + "b/report"},
	}
	for _, tt := range tests {
		env.Name = tt.name
		if got := env.StateDir(); got != tt.state {
			t.Errorf("StateDir of %q = %q, want %q", tt.name, got, tt.state)
		}
		if got := env.ReportDir(); got != tt.report {
			t.Errorf("ReportDir of %q = %q, want %q", tt.name, got, tt.report)
		}
		if got := env.CoverDir(); got != tt.state+"/covdata" {
			t.Errorf("CoverDir of %q = %q", tt.name, got)
		}
		if got := env.CoverReportDir(); got != tt.report+"/coverage" {
			t.Errorf("CoverReportDir of %q = %q", tt.name, got)
		}
	}
	env.Name, env.Manifest.Report = "", "/var/report"
	if got := env.ReportDir(); got != "/var/report" {
		t.Errorf("ReportDir with an absolute report = %q", got)
	}
}

func TestStarted(t *testing.T) {
	root := t.TempDir()
	env := &Env{Manifest: &manifest.Manifest{Paths: manifest.Paths{Root: root}},
		Name: "b", Source: "/manifest/src", Cover: true}
	ok, err := env.LoadStarted()
	if ok || err != nil || env.Source != "/manifest/src" || !env.Cover {
		t.Fatalf("LoadStarted before up = %v, %v; env %+v", ok, err, env)
	}

	up := &Env{Manifest: env.Manifest, Name: "b", Source: "/flag/src",
		FixedPorts: true}
	if err := up.SaveStarted(); err != nil {
		t.Fatal(err)
	}
	ok, err = env.LoadStarted()
	if !ok || err != nil {
		t.Fatalf("LoadStarted = %v, %v", ok, err)
	}
	if env.Source != "/flag/src" || !env.FixedPorts || env.Cover {
		t.Errorf("Source %q, FixedPorts %v, Cover %v; want those of up",
			env.Source, env.FixedPorts, env.Cover)
	}

	// another stand has its own
	other := &Env{Manifest: env.Manifest}
	if ok, err := other.LoadStarted(); ok || err != nil {
		t.Errorf("LoadStarted of the default stand = %v, %v", ok, err)
	}

	file := filepath.Join(env.StateDir(), "started.json")
	if err := os.WriteFile(file, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, err = env.LoadStarted()
	if ok || err == nil || !strings.Contains(err.Error(), file) {
		t.Errorf("LoadStarted of a broken file = %v, %v", ok, err)
	}
}

func TestNames(t *testing.T) {
	root := t.TempDir()
	m := &manifest.Manifest{Paths: manifest.Paths{Root: root}}
	names, err := Names(m)
	if err != nil || names != nil {
		t.Fatalf("Names without a state directory = %q, %v", names, err)
	}
	envs := filepath.Join(root, ".stend", "state", "envs")
	for _, dir := range []string{"pr-2", "default", "b", "Not_A_Name"} {
		if err := os.MkdirAll(filepath.Join(envs, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(envs, "c"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	names, err = Names(m)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"", "b", "pr-2"}; !slices.Equal(names, want) {
		t.Errorf("Names = %q, want %q", names, want)
	}

	// .stend/state/envs is a file
	file := t.TempDir()
	err = os.MkdirAll(filepath.Join(file, ".stend", "state"), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(file, ".stend", "state", "envs"), nil,
		0o644)
	if err != nil {
		t.Fatal(err)
	}
	m.Paths.Root = file
	if _, err := Names(m); err == nil {
		t.Error("Names over a file: no error")
	}
}

// TestManifestChanged: a change of what describes the stand is told, one of
// what a run reads by itself is not.
func TestManifestChanged(t *testing.T) {
	three := 3
	tests := []struct {
		name   string
		change func(m *manifest.Manifest)
		want   bool
	}{
		{"nothing", func(*manifest.Manifest) {}, false},
		{"alias", func(m *manifest.Manifest) {
			m.Stend.Aliases = []string{"prices"}
		}, true},
		{"build", func(m *manifest.Manifest) {
			m.Build.Run = []string{"go build ."}
		}, true},
		{"what a run reads", func(m *manifest.Manifest) {
			m.Vars = map[string]string{"host": "app:8080"}
			m.Reset.Seed = manifest.Step{Service: "app", Run: "seed"}
			m.Report, m.Parallel = "out", &three
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := &Env{Manifest: &manifest.Manifest{Project: "orders",
				Paths: manifest.Paths{Root: t.TempDir()}}}
			if got, err := env.ManifestChanged(); got || err != nil {
				t.Fatalf("before up: %v, %v", got, err)
			}
			if err := env.SaveStarted(); err != nil {
				t.Fatal(err)
			}
			tt.change(env.Manifest)
			if got, err := env.ManifestChanged(); got != tt.want || err != nil {
				t.Errorf("got %v, %v, want %v", got, err, tt.want)
			}
		})
	}

	// the record of a stend that did not write the manifest into it
	env := &Env{Manifest: &manifest.Manifest{
		Paths: manifest.Paths{Root: t.TempDir()}}}
	if err := os.MkdirAll(env.StateDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(env.StateDir(), "started.json")
	if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := env.ManifestChanged(); got || err != nil {
		t.Errorf("an older record: %v, %v, want no change", got, err)
	}
}
