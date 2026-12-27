package hurl

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveConfigPath(t *testing.T) {
	m := &module{}
	dir := string(filepath.Separator) + "svc"

	ok := map[string]string{
		".env":                  "/svc/.env",
		".env.project":          "/svc/.env.project",
		"postgres.env":          "/svc/postgres.env",
		"tests/01.foo/vars.env": "/svc/tests/01.foo/vars.env",
	}
	for in, want := range ok {
		got, err := m.resolveConfigPath(dir, in)
		if err != nil || got != filepath.Clean(want) {
			t.Errorf("%q → %q, err=%v (want %q)", in, got, err, want)
		}
	}

	bad := []string{
		"../secret", "tests/../../etc/passwd", "/etc/passwd", "config.yml",
		"sub/.env", "tests/01.foo/other.txt", "tests/bad name/vars.env",
		"tests/a/b/vars.env", "",
	}
	for _, in := range bad {
		if _, err := m.resolveConfigPath(dir, in); err == nil {
			t.Errorf("%q must be rejected", in)
		}
	}
}

func TestWriteConfigFile_PreservesMode(t *testing.T) {
	dir := t.TempDir()

	// existing .env 0600 → permissions kept, content updated
	env := filepath.Join(dir, ".env")
	if err := os.WriteFile(env, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeConfigFile(env, "A=2\n"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(env)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf(".env permissions not kept: %v", fi.Mode().Perm())
	}
	if b, _ := os.ReadFile(env); string(b) != "A=2\n" {
		t.Errorf("content: %q", b)
	}

	// new file (directory created too) → 0644
	nv := filepath.Join(dir, "tests", "01.x", "vars.env")
	if err := writeConfigFile(nv, "X=1"); err != nil {
		t.Fatal(err)
	}
	fi2, err := os.Stat(nv)
	if err != nil {
		t.Fatal(err)
	}
	if fi2.Mode().Perm() != 0o644 {
		t.Errorf("new file permissions: %v (want 0644)", fi2.Mode().Perm())
	}
}
