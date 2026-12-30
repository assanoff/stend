package compose

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/environ"
)

// hostContainer is a container of the machine as the Pruner sees it.
type hostContainer struct {
	project, managed, dir string
}

// pruneHost answers the docker ps of the Pruner from containers, filtered
// by label as Docker does, and compose down with down.
func pruneHost(down reply, containers ...hostContainer) func(string) reply {
	return func(line string) reply {
		fields := strings.Fields(line)
		switch fields[0] {
		case "context":
			return reply{stdout: "unix:///var/run/docker.sock\n"}
		case "compose":
			return down
		}
		key, value, _ := strings.Cut(strings.TrimPrefix(fields[3], "label="),
			"=")
		var out strings.Builder
		for _, c := range containers {
			switch {
			case key == environ.ManagedLabel && c.managed == value:
				fmt.Fprintln(&out, c.project)
			case key == projectLabel && c.project == value:
				fmt.Fprintf(&out, "%s\t%s\n", c.managed, c.dir)
			}
		}
		return reply{stdout: out.String()}
	}
}

func TestPruner_Stands(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	there := t.TempDir()
	s := &script{answer: pruneHost(reply{},
		hostContainer{"orders-api_b", "true", gone},
		hostContainer{"orders-api_b", "true", gone},
		hostContainer{"billing", "true", there},
		// containers of another tool in the project of a stand
		hostContainer{"payments", "true", gone},
		hostContainer{"payments", "", gone},
		// a project without the label: never looked at
		hostContainer{"e2e-orders", "", gone},
		hostContainer{"nodir", "true", ""},
		hostContainer{"split", "true", gone},
		hostContainer{"split", "true", there},
	)}
	p := &Pruner{Runner: s.run}
	got, err := p.Stands(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Stand{
		{ID: "billing", Dirs: []string{there}, Containers: 1},
		{ID: "nodir", Dirs: []string{""}, Containers: 1},
		{ID: "orders-api_b", Dirs: []string{gone}, Containers: 2, Gone: true},
		{ID: "payments", Dirs: []string{gone}, Containers: 2, Unmanaged: 1,
			Gone: true},
		{ID: "split", Dirs: slices.Sorted(slices.Values([]string{gone,
			there})), Containers: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stands:\n%+v\nwant:\n%+v", got, want)
	}
	var prunable []string
	for _, st := range got {
		if st.Prunable() {
			prunable = append(prunable, st.ID)
		}
	}
	if !slices.Equal(prunable, []string{"orders-api_b"}) {
		t.Errorf("prunable %q, want orders-api_b", prunable)
	}
	lines := s.lines()
	wantFirst := `ps --all --filter label=stend.io/managed=true --format ` +
		`{{.Label "com.docker.compose.project"}}`
	if len(lines) != 7 || !strings.HasPrefix(lines[0], "context inspect ") ||
		lines[1] != wantFirst {
		t.Fatalf("commands %q, want the daemon, then the stands by label", lines)
	}
	if want := `ps --all --filter label=com.docker.compose.project=billing ` +
		`--format {{.Label "stend.io/managed"}}` + "\t" +
		`{{.Label "com.docker.compose.project.working_dir"}}`; lines[2] != want {
		t.Errorf("command %q, want %q", lines[2], want)
	}
	for _, line := range lines {
		if strings.Contains(line, "e2e-orders") {
			t.Errorf("looked at a project without the label: %q", line)
		}
	}
}

func TestPruner_Stands_None(t *testing.T) {
	s := &script{answer: pruneHost(reply{},
		hostContainer{"e2e-orders", "", "/gone"},
		hostContainer{"other", "false", "/gone"})}
	got, err := (&Pruner{Runner: s.run}).Stands(context.Background())
	if err != nil || len(got) != 0 {
		t.Errorf("stands %+v, %v; want none", got, err)
	}
	if len(s.calls) != 2 {
		t.Errorf("commands %q, want the daemon and the one by label", s.lines())
	}
}

func TestPruner_Stands_Fails(t *testing.T) {
	ctx := context.Background()
	s := &script{answer: func(string) reply {
		return reply{code: 1, stderr: "Cannot connect to the Docker daemon"}
	}}
	_, err := (&Pruner{Runner: s.run}).Stands(ctx)
	want := "docker context inspect: Cannot connect to the Docker daemon"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}

	// the containers of a stand cannot be listed
	s.answer = func(line string) reply {
		switch {
		case strings.HasPrefix(line, "context "):
			return reply{stdout: "unix:///var/run/docker.sock\n"}
		case strings.Contains(line, "project=a"):
			return reply{code: 1, stderr: "boom"}
		}
		return reply{stdout: "a\n"}
	}
	_, err = (&Pruner{Runner: s.run}).Stands(ctx)
	if err == nil || err.Error() != "docker ps: boom" {
		t.Errorf("err = %v", err)
	}

	s.answer = func(string) reply {
		return reply{code: -1, err: &exec.Error{Name: "docker",
			Err: exec.ErrNotFound}}
	}
	_, err = (&Pruner{Runner: s.run}).Stands(ctx)
	if !errors.Is(err, ErrNoDocker) {
		t.Errorf("err = %v, want ErrNoDocker", err)
	}
}

// TestPruner_Remove removes a stand by its project name alone: no compose
// file, no project directory, and no COMPOSE_FILE of the environment.
func TestPruner_Remove(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	s := &script{answer: pruneHost(reply{stderr: "Container removed"},
		hostContainer{"orders-api_b", "true", gone},
		hostContainer{"orders-api_b", "true", gone})}
	var progress bytes.Buffer
	p := &Pruner{Runner: s.run, Progress: &progress,
		Environ: []string{"PATH=/usr/bin", "COMPOSE_FILE=/x/compose.yml",
			"COMPOSE_PROJECT_NAME=other"}}
	if err := p.Remove(context.Background(), "orders-api_b"); err != nil {
		t.Fatal(err)
	}
	down := s.find(t, "compose down")
	wantArgs := []string{"compose", "--project-name", "orders-api_b", "down",
		"--volumes", "--remove-orphans"}
	if !slices.Equal(down.cmd.Args, wantArgs) {
		t.Errorf("args %q, want %q", down.cmd.Args, wantArgs)
	}
	env := down.env
	switch {
	case slices.ContainsFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, "COMPOSE_FILE=")
	}):
		t.Errorf("COMPOSE_FILE passed to compose: %q", env)
	case !slices.Contains(env, "COMPOSE_PROJECT_NAME=orders-api_b"):
		t.Errorf("environment %q, want the project of the stand", env)
	case !slices.Contains(env, "COMPOSE_DISABLE_ENV_FILE=1"):
		t.Errorf("environment %q: compose would read a .env here", env)
	}
	if progress.String() != "Container removed" {
		t.Errorf("progress %q", progress.String())
	}
	if n := len(s.calls); n != 2 {
		t.Errorf("commands %q, want the check and down", s.lines())
	}
}

// TestPruner_Remove_Refuses looks at the stand again before it removes it.
func TestPruner_Remove_Refuses(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	there := t.TempDir()
	tests := []struct {
		name       string
		containers []hostContainer
		err        string
	}{
		{name: "no containers"},
		{
			name: "a container without the label",
			containers: []hostContainer{{"a", "true", gone},
				{"a", "", gone}},
			err: "the stand a has 1 of 2 containers without the label " +
				"stend.io/managed: left alone",
		},
		{
			name:       "the directory is there",
			containers: []hostContainer{{"a", "true", there}},
			err: `the stand a was started in ["` + there + `"], which ` +
				"is not gone: left alone",
		},
		{
			name:       "no directory",
			containers: []hostContainer{{"a", "true", ""}},
			err: `the stand a was started in [""], which is not gone: ` +
				"left alone",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &script{answer: pruneHost(reply{}, tt.containers...)}
			err := (&Pruner{Runner: s.run}).Remove(context.Background(), "a")
			switch {
			case tt.err == "" && err != nil:
				t.Errorf("err = %v", err)
			case tt.err != "" && (err == nil ||
				!strings.HasPrefix(err.Error(), tt.err)):
				t.Errorf("err = %v, want %q", err, tt.err)
			}
			if lines := s.lines(); len(lines) != 1 ||
				!strings.HasPrefix(lines[0], "ps ") {
				t.Errorf("commands %q, want only the look at the stand", lines)
			}
		})
	}
}

func TestPruner_Remove_Fails(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	s := &script{answer: pruneHost(reply{code: 1, stderr: "network in use"},
		hostContainer{"a", "true", gone})}
	err := (&Pruner{Runner: s.run}).Remove(context.Background(), "a")
	if err == nil || err.Error() != "docker compose down: network in use" {
		t.Errorf("err = %v", err)
	}

	s = &script{answer: func(string) reply {
		return reply{code: 1, stderr: "boom"}
	}}
	err = (&Pruner{Runner: s.run}).Remove(context.Background(), "a")
	if err == nil || err.Error() != "docker ps: boom" {
		t.Errorf("err = %v", err)
	}
	if len(s.calls) != 1 {
		t.Errorf("commands %q, want no down after a failed look", s.lines())
	}
}

func TestGone(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		dir  string
		want bool
	}{
		{"", false},
		{dir, false},
		{file, false},
		{filepath.Join(dir, "missing"), true},
		{filepath.Join(file, "below"), false}, // not a directory: ENOTDIR
	}
	for _, tt := range tests {
		if got := gone(tt.dir); got != tt.want {
			t.Errorf("gone(%q) = %v, want %v", tt.dir, got, tt.want)
		}
	}
}

// TestPruner_Stands_RemoteDaemon: the directories of the stands of another
// machine are not here, and none of them is taken for gone.
func TestPruner_Stands_RemoteDaemon(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	for host, refused := range map[string]bool{
		"unix:///var/run/docker.sock":    false,
		"npipe:////./pipe/docker_engine": false,
		"tcp://build.example.com:2376":   true,
		"ssh://ci@build.example.com":     true,
		"tcp://127.0.0.1:2375":           true, // may be a tunnel
		"":                               true,
	} {
		t.Run(host, func(t *testing.T) {
			ps := pruneHost(reply{}, hostContainer{"orders-api", "true", gone})
			s := &script{answer: func(line string) reply {
				if strings.HasPrefix(line, "context ") {
					return reply{stdout: host + "\n"}
				}
				return ps(line)
			}}
			got, err := (&Pruner{Runner: s.run}).Stands(t.Context())
			if refused != (err != nil) || refused != (len(got) == 0) {
				t.Errorf("stands %+v, %v; want refused %v", got, err, refused)
			}
			if refused && (len(s.calls) != 1 || !strings.Contains(err.Error(), host)) {
				t.Errorf("commands %q, error %v; want only the look at the "+
					"daemon, and its address", s.lines(), err)
			}
		})
	}
}
