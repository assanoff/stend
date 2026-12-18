package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// writeFile creates path with its directories.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// mkdir creates dir with its parents.
func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestFind_Subdirectory(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "orders-api")
	writeFile(t, filepath.Join(project, ".stend", "stend.yaml"), "")
	start := filepath.Join(project, "e2e", "tests", "01.orders")
	mkdir(t, start)

	for _, dir := range []string{project, start} {
		p, err := Find(dir)
		if err != nil {
			t.Fatalf("Find(%s): %v", dir, err)
		}
		if p.Root != project {
			t.Errorf("Find(%s).Root = %s, want %s", dir, p.Root, project)
		}
		if p.Workspace != "" {
			t.Errorf("Find(%s).Workspace = %s, want none", dir, p.Workspace)
		}
	}
}

func TestFind_NearestProject(t *testing.T) {
	outer := t.TempDir()
	inner := filepath.Join(outer, "tools", "billing")
	writeFile(t, filepath.Join(outer, ".stend", "stend.yaml"), "")
	writeFile(t, filepath.Join(inner, ".stend", "stend.yaml"), "")

	p, err := Find(filepath.Join(inner, ".stend"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Root != inner {
		t.Errorf("Root = %s, want the nearest project %s", p.Root, inner)
	}
}

func TestFind_WorkspaceRoot(t *testing.T) {
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, ".stend", "workspace.yaml"), "")
	project := filepath.Join(ws, "orders-api")
	writeFile(t, filepath.Join(project, ".stend", "stend.yaml"), "")
	mkdir(t, filepath.Join(project, "tests"))

	p, err := Find(filepath.Join(project, "tests"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Root != project {
		t.Errorf("Root = %s, want %s", p.Root, project)
	}
	want := filepath.Join(ws, ".stend", "workspace.yaml")
	if p.Workspace != want {
		t.Errorf("Workspace = %s, want %s", p.Workspace, want)
	}

	// the workspace root itself is not a project
	if _, err := Find(ws); !errors.Is(err, ErrNotFound) {
		t.Errorf("Find(workspace root): err = %v, want ErrNotFound", err)
	}
}

func TestFind_NearestWorkspace(t *testing.T) {
	top := t.TempDir()
	writeFile(t, filepath.Join(top, ".stend", "workspace.yaml"), "")
	shop := filepath.Join(top, "shop")
	writeFile(t, filepath.Join(shop, ".stend", "workspace.yaml"), "")
	project := filepath.Join(shop, "orders-api")
	writeFile(t, filepath.Join(project, ".stend", "stend.yaml"), "")

	p, err := Find(project)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(shop, ".stend", "workspace.yaml")
	if p.Workspace != want {
		t.Errorf("Workspace = %s, want the nearest %s", p.Workspace, want)
	}

	// a workspace file next to the manifest belongs to the project too
	writeFile(t, filepath.Join(project, ".stend", "workspace.yaml"), "")
	p, err = Find(project)
	if err != nil {
		t.Fatal(err)
	}
	want = filepath.Join(project, ".stend", "workspace.yaml")
	if p.Workspace != want {
		t.Errorf("Workspace = %s, want %s", p.Workspace, want)
	}
}

func TestFind_BareStendDir(t *testing.T) {
	// a home directory: .stend/ holds the machine's config, not a manifest
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".stend", "config.yaml"), "")
	start := filepath.Join(home, "src")
	mkdir(t, start)

	if _, err := Find(start); !errors.Is(err, ErrNotFound) {
		t.Errorf("Find under a bare .stend/: err = %v, want ErrNotFound", err)
	}

	// a bare .stend/ inside a project is passed by on the way up
	project := filepath.Join(home, "src", "orders-api")
	writeFile(t, filepath.Join(project, ".stend", "stend.yaml"), "")
	sub := filepath.Join(project, "e2e")
	mkdir(t, filepath.Join(sub, ".stend", "state"))
	p, err := Find(sub)
	if err != nil {
		t.Fatal(err)
	}
	if p.Root != project {
		t.Errorf("Root = %s, want %s", p.Root, project)
	}
}

func TestFind_MissingDir(t *testing.T) {
	_, err := Find(filepath.Join(t.TempDir(), "gone"))
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want the error of the missing directory", err)
	}
}

func TestPaths(t *testing.T) {
	p := Paths{Root: "/src/orders-api"}
	if got := p.Manifest(); got != "/src/orders-api/.stend/stend.yaml" {
		t.Errorf("Manifest() = %s", got)
	}
	if got := p.Local(); got != "/src/orders-api/.stend/local.yaml" {
		t.Errorf("Local() = %s", got)
	}
	if got := p.Rel("/src/.stend/workspace.yaml"); got != "../.stend/workspace.yaml" {
		t.Errorf("rel() = %s", got)
	}
}
