package compose

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/assanoff/stend/internal/environ"
)

const psApp = "compose ps --all --format json app"

// refusal is the reply of docker exec when the daemon does not run the
// command.
func refusal(what string) reply {
	return reply{code: 1, stderr: daemonError + what + "\n"}
}

// recreated is a stand whose application has the container of *id: docker
// exec refuses every other one, with the message of gone.
type recreated struct {
	mu   sync.Mutex
	id   string // "" for a service that does not run
	gone func(asked string) string
}

func (r *recreated) set(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.id = id
}

func (r *recreated) answer(line string) reply {
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.HasPrefix(line, "compose ps ") {
		if r.id == "" {
			return reply{}
		}
		return reply{stdout: `{"ID":"` + r.id + `","Service":"app",` +
			`"State":"running"}` + "\n"}
	}
	asked := strings.Fields(line)[1]
	if asked == "-i" {
		asked = strings.Fields(line)[2]
	}
	if asked != r.id {
		return refusal(r.gone(asked))
	}
	return reply{stdout: "out\n"}
}

func noSuch(id string) string {
	return "No such container: " + id
}

func TestDriver_Exec_Remembers(t *testing.T) {
	env := driverStand(t.TempDir())
	r := &recreated{id: "aaa", gone: noSuch}
	s := &script{answer: r.answer}
	d := &Driver{Runner: s.run}
	for range 3 {
		code, err := d.Exec(context.Background(), env, "app",
			[]string{"true"}, environ.Stdio{})
		if code != 0 || err != nil {
			t.Fatalf("Exec = %d, %v", code, err)
		}
	}
	want := []string{psApp, "exec aaa true", "exec aaa true",
		"exec aaa true"}
	if got := s.lines(); !slices.Equal(got, want) {
		t.Errorf("commands:\n got %q\nwant %q", got, want)
	}
}

// TestDriver_Exec_Stale: a remembered container that docker refuses is
// looked up again, and the caller sees nothing of the refusal.
func TestDriver_Exec_Stale(t *testing.T) {
	const full = "aaa0123456789"
	for name, gone := range map[string]func(string) string{
		"removed": noSuch,
		"stopped": func(string) string {
			return "container " + full + " is not running"
		},
		"paused": func(id string) string {
			return "Container " + id + " is paused, unpause the container " +
				"before exec"
		},
		"restarting": func(string) string {
			return "Container " + full + " is restarting, wait until the " +
				"container is running"
		},
	} {
		t.Run(name, func(t *testing.T) {
			env := driverStand(t.TempDir())
			r := &recreated{id: "aaa", gone: gone}
			s := &script{answer: r.answer}
			d := &Driver{Runner: s.run}
			ctx := context.Background()
			var out bytes.Buffer
			stdio := environ.Stdio{Stdout: &out, Stderr: &out}
			exec := func() (int, error) {
				return d.Exec(ctx, env, "app", []string{"true"}, stdio)
			}
			if code, err := exec(); code != 0 || err != nil {
				t.Fatalf("Exec = %d, %v", code, err)
			}
			r.set("bbb")
			out.Reset()
			s.calls = nil
			if code, err := exec(); code != 0 || err != nil {
				t.Fatalf("Exec = %d, %v", code, err)
			}
			want := []string{"exec aaa true", psApp, "exec bbb true"}
			if got := s.lines(); !slices.Equal(got, want) {
				t.Errorf("commands:\n got %q\nwant %q", got, want)
			}
			if out.String() != "out\n" {
				t.Errorf("output %q", out.String())
			}
		})
	}
}

func TestDriver_Exec_Gone(t *testing.T) {
	env := driverStand(t.TempDir())
	r := &recreated{id: "aaa", gone: noSuch}
	s := &script{answer: r.answer}
	d := &Driver{Runner: s.run}
	ctx := context.Background()
	if _, err := d.Exec(ctx, env, "app", []string{"true"},
		environ.Stdio{}); err != nil {
		t.Fatal(err)
	}
	r.set("")
	s.calls = nil
	var stderr bytes.Buffer
	code, err := d.Exec(ctx, env, "app", []string{"true"},
		environ.Stdio{Stderr: &stderr})
	want := "app of the stand stend-orders-api is not running"
	if code != -1 || !errors.Is(err, environ.ErrNotRunning) ||
		err.Error() != want {
		t.Fatalf("Exec = %d, %v; want -1, %q", code, err, want)
	}
	if got := s.lines(); !slices.Equal(got, []string{"exec aaa true", psApp}) {
		t.Errorf("commands %q", got)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr %q", stderr.String())
	}
}

// TestDriver_Exec_RetriesOnce: a container that docker refuses though ps
// shows it running ends the call, not a loop.
func TestDriver_Exec_RetriesOnce(t *testing.T) {
	s := &script{answer: func(line string) reply {
		if strings.HasPrefix(line, "compose ps") {
			return reply{stdout: psLines("running", "", "app")}
		}
		return refusal("No such container: id-app")
	}}
	d := &Driver{Runner: s.run}
	_, err := d.Exec(context.Background(), driverStand(t.TempDir()), "app",
		[]string{"true"}, environ.Stdio{})
	if !errors.Is(err, environ.ErrNotRunning) {
		t.Fatalf("err = %v", err)
	}
	want := []string{psApp, "exec id-app true", psApp, "exec id-app true"}
	if got := s.lines(); !slices.Equal(got, want) {
		t.Errorf("commands:\n got %q\nwant %q", got, want)
	}
}

// TestDriver_Exec_Code: an exit code of the command itself is returned as it
// is, with all of its output; a command run again would run a test twice.
func TestDriver_Exec_Code(t *testing.T) {
	long := daemonError + strings.Repeat("x", maxRefusal)
	tests := []struct {
		name  string
		reply reply
	}{
		{"hurl parse", reply{code: 1, stderr: "error: parse\n"}},
		{"silent 1", reply{code: 1}},
		{"hurl assert", reply{code: 4, stderr: "error: assert\n"}},
		{"not executable", reply{code: 126, stdout: "OCI runtime exec failed\n"}},
		{"not found", reply{code: 127}},
		{"interrupted", reply{code: 130}},
		{"killed", reply{code: 137}},
		{"other code", reply{code: 2,
			stderr: daemonError + "No such container: id-app\n"}},
		{"other container", refusal("No such container: db")},
		{"other daemon error", refusal("No such image: x")},
		{"after output", reply{code: 1, stdout: "ran\n",
			stderr: daemonError + "No such container: id-app\n"}},
		{"more lines", reply{code: 1,
			stderr: daemonError + "No such container: id-app\nfailed\n"}},
		{"a long one", reply{code: 1, stderr: long}},
		{"a part of its start", reply{code: 1, stderr: "Error"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &script{answer: func(line string) reply {
				if strings.HasPrefix(line, "compose ps") {
					return reply{stdout: psLines("running", "", "app")}
				}
				return tt.reply
			}}
			d := &Driver{Runner: s.run}
			var stdout, stderr bytes.Buffer
			code, err := d.Exec(context.Background(),
				driverStand(t.TempDir()), "app", []string{"true"},
				environ.Stdio{Stdout: &stdout, Stderr: &stderr})
			if code != tt.reply.code || err != nil {
				t.Fatalf("Exec = %d, %v; want %d", code, err, tt.reply.code)
			}
			want := []string{psApp, "exec id-app true"}
			if got := s.lines(); !slices.Equal(got, want) {
				t.Errorf("commands:\n got %q\nwant %q", got, want)
			}
			if stdout.String() != tt.reply.stdout ||
				stderr.String() != tt.reply.stderr {
				t.Errorf("stdout %q, stderr %q", stdout.String(),
					stderr.String())
			}
		})
	}
}

// TestDriver_Exec_Stdin: a command with input cannot be run again, so its
// container is looked up every time.
func TestDriver_Exec_Stdin(t *testing.T) {
	env := driverStand(t.TempDir())
	r := &recreated{id: "aaa", gone: noSuch}
	s := &script{answer: r.answer}
	d := &Driver{Runner: s.run}
	for _, id := range []string{"aaa", "bbb"} {
		r.set(id)
		code, err := d.Exec(context.Background(), env, "app",
			[]string{"cat"}, environ.Stdio{Stdin: strings.NewReader("in")})
		if code != 0 || err != nil {
			t.Fatalf("Exec = %d, %v", code, err)
		}
	}
	want := []string{psApp, "exec -i aaa cat", psApp, "exec -i bbb cat"}
	if got := s.lines(); !slices.Equal(got, want) {
		t.Errorf("commands:\n got %q\nwant %q", got, want)
	}
}

// TestDriver_Exec_Concurrent runs under the race detector.
func TestDriver_Exec_Concurrent(t *testing.T) {
	env := driverStand(t.TempDir())
	r := &recreated{id: "aaa", gone: noSuch}
	s := &script{answer: r.answer}
	d := &Driver{Runner: s.run}
	all := func() {
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				code, err := d.Exec(context.Background(), env, "app",
					[]string{"true"},
					environ.Stdio{Stdout: io.Discard, Stderr: io.Discard})
				if code != 0 || err != nil {
					t.Errorf("Exec = %d, %v", code, err)
				}
			})
		}
		wg.Wait()
	}
	// one ps for all of them, first and after the stand was recreated
	for _, id := range []string{"aaa", "bbb"} {
		r.set(id)
		s.calls = nil
		all()
		n := 0
		for _, line := range s.lines() {
			if line == psApp {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s: %d ps, want 1", id, n)
		}
	}
}

func TestExecContainer(t *testing.T) {
	ct := func(id, name, state, labels string) container {
		return container{ID: id, Name: name, State: state, Labels: labels}
	}
	tests := []struct {
		name string
		all  []container
		want string
	}{
		{name: "none"},
		{name: "stopped", all: []container{ct("a", "p-s-1", "exited", "")}},
		{name: "one-off only", all: []container{
			ct("a", "p-s-run-1", "running", "x=y,"+oneOff)}},
		{name: "first replica", all: []container{
			ct("j", "p-s-10", "running", ""),
			ct("b", "p-s-2", "running", ""),
			ct("a", "p-s-1", "exited", ""),
			ct("r", "p-s", "running", oneOff),
		}, want: "b"},
		{name: "container_name", all: []container{
			ct("a", "sms-app", "running", "")}, want: "a"},
	}
	for _, tt := range tests {
		got, ok := execContainer(tt.all)
		if got != tt.want || ok != (tt.want != "") {
			t.Errorf("%s: %q %t, want %q", tt.name, got, ok, tt.want)
		}
	}
}
