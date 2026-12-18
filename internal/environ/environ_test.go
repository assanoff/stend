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
	if got := env.ID(); got != "orders-api" {
		t.Errorf("ID of the default stand = %q, want orders-api", got)
	}
	env.Name = "b"
	if got := env.ID(); got != "orders-api_b" {
		t.Errorf("ID of copy b = %q, want orders-api_b", got)
	}
}

func TestCheckName(t *testing.T) {
	for _, name := range []string{"b", "copy-2", "2", "pr-1234"} {
		if err := CheckName(name); err != nil {
			t.Errorf("CheckName(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"", "Copy", "copy_2", "-copy", "a b", "a/b"} {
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
	}
	env.Name, env.Manifest.Report = "", "/var/report"
	if got := env.ReportDir(); got != "/var/report" {
		t.Errorf("ReportDir with an absolute report = %q", got)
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
