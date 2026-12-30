package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
)

// machineContainer is a container of a compose project on a fake machine:
// the value of its label stend.io/managed and its project directory.
type machineContainer struct {
	project, managed, dir string
}

// machine is a fake Docker host. It answers the docker ps of prune as
// Docker filters containers by label, and removes the containers of a
// project on compose down, unless down fails it by project. ps fails every
// docker ps when set.
type machine struct {
	containers []machineContainer
	down       map[string]dockerReply
	ps         *dockerReply
	calls      []string
}

func (m *machine) run(_ context.Context, c compose.Cmd) (int, error) {
	m.calls = append(m.calls, strings.Join(c.Args, " "))
	if c.Args[0] == "context" {
		_, _ = fmt.Fprintln(c.Stdout, "unix:///var/run/docker.sock")
		return 0, nil
	}
	if c.Args[0] == "compose" {
		project := c.Args[2] // compose --project-name <ID> down ...
		if r, ok := m.down[project]; ok {
			_, _ = io.WriteString(c.Stderr, r.stderr)
			return r.code, r.err
		}
		m.containers = slices.DeleteFunc(m.containers,
			func(ct machineContainer) bool { return ct.project == project })
		_, _ = fmt.Fprintf(c.Stderr, "Network %s_default Removed\n", project)
		return 0, nil
	}
	if m.ps != nil {
		_, _ = io.WriteString(c.Stderr, m.ps.stderr)
		return m.ps.code, m.ps.err
	}
	filter := strings.TrimPrefix(c.Args[3], "label=")
	key, value, _ := strings.Cut(filter, "=")
	for _, ct := range m.containers {
		switch {
		case key == environ.ManagedLabel && ct.managed == value:
			_, _ = fmt.Fprintln(c.Stdout, ct.project)
		case key == "com.docker.compose.project" && ct.project == value:
			_, _ = fmt.Fprintf(c.Stdout, "%s\t%s\n", ct.managed, ct.dir)
		}
	}
	return 0, nil
}

// downs returns the projects compose down ran for.
func (m *machine) downs() []string {
	var projects []string
	for _, call := range m.calls {
		if f := strings.Fields(call); f[0] == "compose" {
			projects = append(projects, f[2])
		}
	}
	return projects
}

// pruneMachine returns a machine with stands whose directories gone and
// there name, and projects prune has to leave alone: a project of another
// tool, and a stand that shares its project with containers of another
// tool.
func pruneMachine(gone, there string) *machine {
	return &machine{containers: []machineContainer{
		{"orders-api_b", "true", gone},
		{"orders-api_b", "true", gone},
		{"billing", "true", gone + "-billing"},
		{"payments", "true", there},
		// started by make, without stend: never touched
		{"e2e-orders", "", gone},
		{"e2e-orders", "", gone},
		// another tool in the project of a stand
		{"mixed", "true", gone},
		{"mixed", "", gone},
	}}
}

// pruneStands returns stands that talk to the machine m and read answer.
func pruneStands(t *testing.T, m *machine,
	answer io.Reader) (s *stands, out, errOut *strings.Builder) {
	t.Helper()
	s, _, _ = testStands(t, t.TempDir(), &fakeDriver{})
	out, errOut = &strings.Builder{}, &strings.Builder{}
	s.runner, s.stdin, s.stdout, s.stderr = m.run, answer, out, errOut
	return s, out, errOut
}

func TestPrune(t *testing.T) {
	tests := []struct {
		name    string
		yes     bool
		answer  io.Reader
		removed bool
	}{
		{name: "y", answer: strings.NewReader("y\n"), removed: true},
		{name: "yes", answer: strings.NewReader(" Yes \n"), removed: true},
		{name: "y without a line end", answer: strings.NewReader("y"),
			removed: true},
		{name: "-y", yes: true, removed: true},
		{name: "n", answer: strings.NewReader("n\n")},
		{name: "enter", answer: strings.NewReader("\n")},
		{name: "something else", answer: strings.NewReader("sure\n")},
		{name: "no input", answer: strings.NewReader("")},
		{name: "no stdin"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gone := filepath.Join(t.TempDir(), "orders-api")
			m := pruneMachine(gone, t.TempDir())
			s, out, errOut := pruneStands(t, m, tt.answer)
			cmd := &pruneCommand{Yes: tt.yes}
			if err := cmd.run(context.Background(), s); err != nil {
				t.Fatal(err)
			}

			want := "Stands whose project directory is gone:\n" +
				"  billing       " + gone + "-billing\n" +
				"  orders-api_b  " + gone + "\n"
			if !tt.yes {
				want += "Remove them with their containers, networks and " +
					"volumes? [y/N] \n"
			}
			if tt.removed {
				want += "billing removed\norders-api_b removed\n"
			} else {
				want += "nothing removed\n"
			}
			if out.String() != want {
				t.Errorf("output:\n%s\nwant:\n%s", out, want)
			}
			warn := "[WARN] mixed was started in " + gone + ", which is " +
				"gone, but 1 of its 2 containers have no label " +
				"stend.io/managed: left alone\n"
			if !strings.HasPrefix(errOut.String(), warn) {
				t.Errorf("stderr %q, want the warning %q", errOut, warn)
			}

			var wantDowns []string
			if tt.removed {
				wantDowns = []string{"billing", "orders-api_b"}
			}
			if downs := m.downs(); !slices.Equal(downs, wantDowns) {
				t.Errorf("compose down of %q, want %q", downs, wantDowns)
			}
			left := map[string]bool{}
			for _, ct := range m.containers {
				left[ct.project] = true
			}
			for _, p := range []string{"payments", "e2e-orders", "mixed"} {
				if !left[p] {
					t.Errorf("%s removed", p)
				}
			}
		})
	}
}

// TestPrune_Nothing finds no stand to remove and asks nothing: the
// directories are there, or the projects are not stend's.
func TestPrune_Nothing(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	tests := []struct {
		name       string
		containers []machineContainer
	}{
		{name: "no containers"},
		{
			name: "directories there",
			containers: []machineContainer{
				{"orders-api", "true", t.TempDir()},
				{"orders-api_b", "true", t.TempDir()}},
		},
		{
			name: "projects without the label",
			containers: []machineContainer{
				{"e2e-orders", "", gone},
				{"e2e-billing", "false", gone}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &machine{containers: tt.containers}
			s, out, errOut := pruneStands(t, m, strings.NewReader("y\n"))
			cmd := &pruneCommand{Yes: true}
			if err := cmd.run(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			if want := "no stand whose project directory is gone\n"; out.String() != want {
				t.Errorf("output %q, want %q", out, want)
			}
			if errOut.Len() != 0 || len(m.downs()) != 0 {
				t.Errorf("stderr %q, calls %q", errOut, m.calls)
			}
			for _, call := range m.calls {
				if strings.Contains(call, "e2e-") {
					t.Errorf("looked at a project without the label: %q",
						call)
				}
			}
		})
	}
}

func TestPrune_Fails(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "orders-api")
	m := pruneMachine(gone, t.TempDir())
	m.down = map[string]dockerReply{"billing": {code: 1}}
	s, out, errOut := pruneStands(t, m, nil)
	err := (&pruneCommand{Yes: true}).run(context.Background(), s)
	if err == nil || err.Error() != "docker compose down: exit status 1" {
		t.Errorf("err = %v", err)
	}
	if !strings.HasSuffix(out.String(), "\norders-api_b removed\n") ||
		strings.Contains(out.String(), "billing removed") {
		t.Errorf("output:\n%s\nwant orders-api_b removed and billing not",
			out)
	}
	if !strings.Contains(errOut.String(), "Network orders-api_b_default "+
		"Removed") {
		t.Errorf("stderr %q: want the output of compose", errOut)
	}

	m = &machine{ps: &dockerReply{code: 1,
		stderr: "Cannot connect to the Docker daemon"}}
	s, out, _ = pruneStands(t, m, nil)
	err = (&pruneCommand{Yes: true}).run(context.Background(), s)
	if err == nil || err.Error() != "docker ps: Cannot connect to the "+
		"Docker daemon" {
		t.Errorf("err = %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("output %q", out)
	}
}

func TestAsk(t *testing.T) {
	var out strings.Builder
	_, err := ask(iotest.ErrReader(errors.New("read failed")), &out, "? ")
	if err == nil || err.Error() != "read failed" {
		t.Errorf("err = %v", err)
	}
	if out.String() != "? \n" {
		t.Errorf("output %q", out.String())
	}
}
