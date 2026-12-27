package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/history"
)

// TestProject: add registers the project of a directory, by its manifest
// or by its name; list shows them; rm hides one with its runs kept, and a
// project with a run that goes is refused.
func TestProject(t *testing.T) {
	b := newRunsBed(t)
	ctx := t.Context()
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		"billing/.stend/stend.yaml": "project: billing\n" +
			"app: { service: app, port: 8080 }\n",
		"billing/e2e/tests/.keep":  "",
		"notes/tests/.keep":        "",
		"broken/.stend/stend.yaml": "project: [\n",
	})
	add := func(dir string) (string, error) {
		var out strings.Builder
		cmd := &projectAddCommand{}
		cmd.Args.Dir = dir
		err := cmd.run(ctx, b.s, &out)
		return out.String(), err
	}
	list := func() string {
		var out strings.Builder
		if err := (&projectListCommand{}).run(ctx, b.s, &out); err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(out.String(), root, "ROOT")
	}
	rm := func(name string) (string, error) {
		var out strings.Builder
		cmd := &projectRmCommand{}
		cmd.Args.Name = name
		err := cmd.run(ctx, b.s, &out)
		return out.String(), err
	}

	billing := filepath.Join(root, "billing")
	out, err := add(filepath.Join(billing, "e2e", "tests"))
	if err != nil || out != "project billing added: "+billing+"\n" {
		t.Errorf("add billing: %q, %v", out, err)
	}
	notes := filepath.Join(root, "notes")
	out, err = add(notes)
	if want := "project notes added: " + notes + "; it has no " +
		".stend/stend.yaml\n"; err != nil ||
		out != want {
		t.Errorf("add notes: %q, %v; want %q", out, err, want)
	}
	// the working directory by default, relative paths from it
	t.Chdir(billing)
	if out, err := add(""); err != nil ||
		out != "project billing added: "+billing+"\n" {
		t.Errorf("add the working directory: %q, %v", out, err)
	}
	if out, err := add("../notes/tests"); err != nil ||
		!strings.HasPrefix(out, "project tests added: "+notes+"/tests;") {
		t.Errorf("add a relative directory: %q, %v", out, err)
	}

	want := `NAME        MANIFEST  DIRECTORY
billing     yes       ROOT/billing
notes       no        ROOT/notes
orders-api  yes       /src/orders-api
tests       no        ROOT/notes/tests
users       no        /src/users
`
	if got := list(); got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}

	for dir, msg := range map[string]string{
		filepath.Join(root, "missing"): "no such file or directory",
		filepath.Join(root, "broken"):  ".stend/stend.yaml",
	} {
		if out, err := add(dir); err == nil ||
			!strings.Contains(err.Error(), msg) || out != "" {
			t.Errorf("add %s: %q, %v; want the error %q", dir, out, err, msg)
		}
	}

	out, err = rm("tests")
	if want := "project tests removed: its runs stay in the history, and " +
		"its next run brings it back\n"; err != nil || out != want {
		t.Errorf("rm: %q, %v", out, err)
	}
	if out, err := rm("tests"); err == nil ||
		err.Error() != "no project tests" || out != "" {
		t.Errorf("rm again: %q, %v", out, err)
	}
	b.cli(b.orders, ordersStand, "", 100)
	if out, err := rm("orders-api"); err == nil || err.Error() !=
		"project orders-api has 1 run running: wait for them to end, "+
			"or stop them" || out != "" {
		t.Errorf("rm with a running run: %q, %v", out, err)
	}
	if got := list(); strings.Contains(got, "tests") ||
		!strings.Contains(got, "orders-api") {
		t.Errorf("list after rm:\n%s", got)
	}
	// add brings a removed project back
	if _, err := add(filepath.Join(notes, "tests")); err != nil {
		t.Fatal(err)
	}
	if got := list(); !strings.Contains(got, "\ntests ") {
		t.Errorf("list after add:\n%s", got)
	}
}

// TestProject_Empty: a history without projects says so.
func TestProject_Empty(t *testing.T) {
	s, err := history.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var out strings.Builder
	if err := (&projectListCommand{}).run(t.Context(), s, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "no projects\n" {
		t.Errorf("output %q", out.String())
	}
}

// TestHistory_Execute: the commands of the history through stend itself,
// on the history of STEND_HOME: the arguments, and the errors.
func TestHistory_Execute(t *testing.T) {
	b := newRunsBed(t)
	if err := b.s.Close(); err != nil {
		t.Fatal(err)
	}
	env := []string{"STEND_HOME=" + b.home}
	project := t.TempDir()
	writeProject(t, project, map[string]string{"tests/.keep": ""})

	tests := []struct {
		args   []string
		code   int
		stdout string // a prefix of it
		stderr string
	}{
		{args: []string{"-C", project, "project", "add"},
			stdout: "project " + filepath.Base(project) + " added: " +
				project + "; it has no .stend/stend.yaml"},
		{args: []string{"project", "list"},
			stdout: "NAME        MANIFEST  DIRECTORY\n"},
		{args: []string{"project", "rm", "users"},
			stdout: "project users removed"},

		{args: []string{"project", "rm", "nope"}, code: 1,
			stderr: "no project nope\n"},
		{args: []string{"project", "add", project, "x"}, code: 1,
			stderr: "project add: too many arguments: x\n"},
		{args: []string{"project", "list", "x"}, code: 1,
			stderr: "project list: too many arguments: x\n"},
	}
	for _, tt := range tests {
		r := runStend(t, t.TempDir(), env, tt.args...)
		if r.code != tt.code || !strings.HasPrefix(r.stdout, tt.stdout) ||
			stderrOf(r) != tt.stderr {
			t.Errorf("%v: exit %d, want %d\nstdout:\n%s\nwant it to start "+
				"with:\n%s\nstderr:\n%s\nwant:\n%s", tt.args, r.code, tt.code,
				r.stdout, tt.stdout, stderrOf(r), tt.stderr)
		}
	}
}
