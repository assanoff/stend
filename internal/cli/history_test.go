package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/server"
	"github.com/assanoff/stend/internal/version"
)

// closedAddr returns an address of this machine where nothing listens: a
// port that was free a moment ago.
func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// serverAddr returns the address of a stend server, on a free port and a
// home of its own, whose agent runs or not; it is not run, so its agent
// executes nothing: only its routes answer.
func serverAddr(t *testing.T, agent bool) string {
	t.Helper()
	srv, err := server.New(t.Context(), server.Config{
		Addr: "127.0.0.1:0", Home: t.TempDir(), Agent: agent, Workers: 1,
		Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts.Listener.Addr().String()
}

// answering returns the address of a server whose /health answers code
// and body.
func answering(t *testing.T, code int, body string) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}))
	t.Cleanup(ts.Close)
	return ts.Listener.Addr().String()
}

// noAgent is the note of a rerun when no agent answers at addr.
func noAgent(addr string) string {
	return "[INFO] no stend server --agent answers at http://" + addr +
		": the run waits in the queue until one runs\n"
}

// TestRerun: a rerun queues a run of the same project, directory, stand
// and copy, made by stend rerun; it ends the hold a failed run left on the
// stand, and a person's hold stays, with a note; the note of the agent
// comes unless stend server answers that its agent runs.
func TestRerun(t *testing.T) {
	b := newRunsBed(t)
	ctx := t.Context()
	failed := b.cli(b.orders, ordersStand, "", 100).ID
	b.move(time.Second)
	b.finish(failed, history.Failed, "")
	if err := b.s.Hold(ctx, ordersStand, b.now.Add(30*time.Minute),
		failed); err != nil {
		t.Fatal(err)
	}
	b.move(time.Second)
	copyRun := b.cli(b.orders, ordersB, "b", 101).ID
	b.finish(copyRun, history.Passed, "")
	personUntil := b.now.Add(time.Hour)
	err := b.s.Hold(ctx, ordersB, personUntil, history.ByUser)
	if err != nil {
		t.Fatal(err)
	}
	b.move(time.Minute)

	// rerunCase is a rerun of the run id, given as typed, which repeats
	// rerunOf, with the server at addr: the new run is on stand, the copy
	// copyName, and note is printed.
	type rerunCase struct {
		name, id, rerunOf, addr string
		stand, copyName         string
		note                    string
	}
	closed := closedAddr(t)
	tests := []rerunCase{
		{name: "failed run, no server", id: failed, rerunOf: failed,
			addr: closed, stand: ordersStand, note: noAgent(closed)},
		{name: "start of the id in lower case", id: strings.ToLower(
			copyRun[:10]), rerunOf: copyRun, addr: closed, stand: ordersB,
			copyName: "b",
			note: "[INFO] the stand stend-orders-api_b is held until " +
				longTime(personUntil, b.now) + " by a person: the run " +
				"waits until then; stend env hold stend-orders-api_b " +
				"--release ends the hold\n" + noAgent(closed)},
	}
	for _, agent := range []bool{true, false} {
		name, addr := "server without agent", serverAddr(t, agent)
		note := noAgent(addr)
		if agent {
			name, note = "server with agent", ""
		}
		tests = append(tests, rerunCase{name: name, id: failed,
			rerunOf: failed, addr: addr, stand: ordersStand, note: note})
	}
	for name, addr := range map[string]string{
		"health 500":   answering(t, 500, `{"agent": true}`),
		"not JSON":     answering(t, 200, `<html>agent</html>`),
		"agent absent": answering(t, 200, `{"ok": true}`),
	} {
		tests = append(tests, rerunCase{name: name, id: failed,
			rerunOf: failed, addr: addr, stand: ordersStand,
			note: noAgent(addr)})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, note strings.Builder
			cmd := &rerunCommand{Addr: tt.addr}
			cmd.Args.ID = tt.id
			if err := cmd.run(ctx, b.s, &out, &note, b.now); err != nil {
				t.Fatal(err)
			}
			id := strings.TrimSuffix(out.String(), "\n")
			r, err := b.s.Run(ctx, id)
			if err != nil {
				t.Fatalf("output %q: %v", out.String(), err)
			}
			if r.Status != history.Queued ||
				r.Trigger != history.TriggerRerun || r.RerunOf != tt.rerunOf ||
				r.ProjectID != b.orders.ID || r.Dir != b.orders.Dir ||
				r.Stand != tt.stand || r.Name != tt.copyName ||
				r.StendVersion != version.String() {
				t.Errorf("rerun %+v", r)
			}
			if note.String() != tt.note {
				t.Errorf("notes:\n%s\nwant:\n%s", note.String(), tt.note)
			}
		})
	}

	if _, held, err := b.s.Held(ctx, ordersStand, b.now); err != nil ||
		held {
		t.Errorf("the hold of the failed run stays after its rerun: %v", err)
	}
	hold, held, err := b.s.Held(ctx, ordersB, b.now)
	if err != nil || !held || hold.By != history.ByUser ||
		!hold.Until.Equal(personUntil) {
		t.Errorf("the person's hold after a rerun: %+v, %t, %v", hold, held,
			err)
	}
}

// TestRerun_Refused: a run without a manifest, an unknown run and a start
// of several ids queue nothing.
func TestRerun_Refused(t *testing.T) {
	b := newRunsBed(t)
	ctx := t.Context()
	users := b.cli(b.users, "", "", 100).ID
	b.finish(users, history.Passed, "")
	tests := []struct{ id, want string }{
		{users, "run " + users + " tested /src/users without " +
			".stend/stend.yaml: only a run of a stand can be rerun; run " +
			"stend suite in that directory"},
		{"NOSUCHRUN", "no run NOSUCHRUN"},
		{"", "a run id is needed"},
	}
	for _, tt := range tests {
		var out, note strings.Builder
		cmd := &rerunCommand{Addr: closedAddr(t)}
		cmd.Args.ID = tt.id
		err := cmd.run(ctx, b.s, &out, &note, b.now)
		if err == nil || err.Error() != tt.want {
			t.Errorf("rerun %q: %v, want %q", tt.id, err, tt.want)
		}
		if out.Len() > 0 || note.Len() > 0 {
			t.Errorf("rerun %q printed %q and %q", tt.id, out.String(),
				note.String())
		}
	}
	runs, err := b.s.Runs(ctx, history.RunFilter{Status: history.Queued})
	if err != nil || len(runs) > 0 {
		t.Errorf("queued runs: %+v, %v", runs, err)
	}
}

// TestCancel: a queued run is canceled at once, an agent run gets its
// cancel requested; a run in a terminal and a run that has ended are
// refused.
func TestCancel(t *testing.T) {
	b := newRunsBed(t)
	ctx := t.Context()
	agentRun := b.queue(ordersStand, "", "").ID
	if r, ok, err := b.s.Claim(ctx, 200); err != nil || !ok ||
		r.ID != agentRun {
		t.Fatalf("Claim: %s, %t, %v", r.ID, ok, err)
	}
	queued := b.queue(ordersStand, "", "").ID
	terminal := b.cli(b.orders, ordersB, "b", 101).ID
	ended := b.cli(b.users, "", "", 102).ID
	b.finish(ended, history.Failed, "")

	tests := []struct {
		name, id string
		out, err string
		status   history.Status
		cancel   bool
	}{
		{name: "queued", id: strings.ToLower(queued),
			out: "run " + queued + " is canceled\n", status: history.Canceled,
			cancel: true},
		{name: "agent run", id: agentRun,
			out: "cancel of run " + agentRun + " requested: the agent stops " +
				"it, and it ends canceled\n",
			status: history.Running, cancel: true},
		{name: "agent run again", id: agentRun,
			out: "cancel of run " + agentRun + " requested: the agent stops " +
				"it, and it ends canceled\n",
			status: history.Running, cancel: true},
		{name: "terminal", id: terminal,
			err: "run " + terminal + " runs in a terminal: stop it with " +
				"Ctrl-C in its terminal (pid 101)",
			status: history.Running},
		{name: "ended", id: ended, err: "run " + ended + " has ended: failed",
			status: history.Failed},
		{name: "canceled", id: queued,
			err:    "run " + queued + " has ended: canceled",
			status: history.Canceled, cancel: true},
		{name: "unknown", id: "NOSUCHRUN", err: "no run NOSUCHRUN"},
	}
	// Steps, not subtests: each goes on from the state the one before left
	// ("again" and "canceled" follow the first two).
	for _, tt := range tests {
		var out strings.Builder
		cmd := &cancelCommand{}
		cmd.Args.ID = tt.id
		err := cmd.run(ctx, b.s, &out)
		if tt.err == "" && err != nil ||
			tt.err != "" && (err == nil || err.Error() != tt.err) {
			t.Errorf("%s: err = %v, want %q", tt.name, err, tt.err)
			continue
		}
		if out.String() != tt.out {
			t.Errorf("%s: output %q, want %q", tt.name, out.String(), tt.out)
		}
		if tt.status == "" {
			continue
		}
		r, err := b.s.Run(ctx, strings.ToUpper(tt.id))
		if err != nil || r.Status != tt.status ||
			r.CancelRequested != tt.cancel {
			t.Errorf("%s: run %s: %s, cancel %t, %v; want %s, %t", tt.name,
				r.ID, r.Status, r.CancelRequested, err, tt.status, tt.cancel)
		}
	}
}

// TestEnvHold: a stand is held by its id, by its project and by its
// project and copy; a person's hold replaces the hold of a failed run;
// --release ends whichever holds it, and says when none did.
func TestEnvHold(t *testing.T) {
	b := newRunsBed(t)
	ctx := t.Context()
	hold := func(env string, d time.Duration) string {
		t.Helper()
		var out strings.Builder
		cmd := &envHoldCmd{For: d}
		cmd.Args.Env = env
		if err := cmd.run(ctx, b.s, &out, b.now); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	release := func(env string) string {
		t.Helper()
		var out strings.Builder
		cmd := &envHoldCmd{Release: true}
		cmd.Args.Env = env
		if err := cmd.run(ctx, b.s, &out, b.now); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	held := func(id string) history.Hold {
		t.Helper()
		h, _, err := b.s.Held(ctx, id, b.now)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	for _, tt := range []struct {
		env, id string
		d       time.Duration
	}{
		{"stend-orders-api", ordersStand, 30 * time.Minute},
		{"orders-api", ordersStand, 2 * time.Hour},
		{"orders-api/b", ordersB, time.Minute},
		{"stend-orders-api_c", ordersC, time.Hour},
	} {
		until := b.now.Add(tt.d)
		want := tt.id + " is held until " + longTime(until, b.now) +
			": the agent runs nothing on it until then\n"
		if out := hold(tt.env, tt.d); out != want {
			t.Errorf("hold %s: %q, want %q", tt.env, out, want)
		}
		if h := held(tt.id); h.By != history.ByUser || !h.Until.Equal(until) {
			t.Errorf("hold of %s: %+v, want a person's until %s", tt.id, h,
				until)
		}
	}

	until := b.now.Add(2 * time.Hour)
	want := ordersStand + " is released: it was held until " +
		longTime(until, b.now) + " by a person\n"
	if out := release("orders-api"); out != want {
		t.Errorf("release: %q, want %q", out, want)
	}
	if h := held(ordersStand); h != (history.Hold{}) {
		t.Errorf("held after its release: %+v", h)
	}
	if out := release(ordersStand); out != ordersStand+" is not held\n" {
		t.Errorf("release again: %q", out)
	}

	// a failed run's hold: a person's replaces it, --release ends it
	runUntil := b.now.Add(30 * time.Minute)
	if err := b.s.Hold(ctx, ordersStand, runUntil, "RUNID"); err != nil {
		t.Fatal(err)
	}
	want = ordersStand + " is released: it was held until " +
		longTime(runUntil, b.now) + " by the failed run RUNID\n"
	if out := release(ordersStand); out != want {
		t.Errorf("release of a run's hold: %q, want %q", out, want)
	}
	if h := held(ordersStand); h != (history.Hold{}) {
		t.Errorf("held after the release of a run's hold: %+v", h)
	}
	if err := b.s.Hold(ctx, ordersStand, runUntil, "RUNID"); err != nil {
		t.Fatal(err)
	}
	hold(ordersStand, 10*time.Minute)
	if h := held(ordersStand); h.By != history.ByUser ||
		!h.Until.Equal(b.now.Add(10*time.Minute)) {
		t.Errorf("a person's hold over a run's: %+v", h)
	}

	// an expired hold is no hold
	b.move(2 * time.Hour)
	if out := release("orders-api/b"); out != ordersB+" is not held\n" {
		t.Errorf("release of an expired hold: %q", out)
	}
}

// TestEnvHold_Unknown: a stand the history does not know is refused, in
// either form.
func TestEnvHold_Unknown(t *testing.T) {
	b := newRunsBed(t)
	for _, env := range []string{"stend-billing", "billing", "orders-api/x",
		"stend-orders-api/b", "users", "orders-api_x"} {
		for _, rel := range []bool{false, true} {
			var out strings.Builder
			cmd := &envHoldCmd{For: time.Hour, Release: rel}
			cmd.Args.Env = env
			err := cmd.run(t.Context(), b.s, &out, b.now)
			want := "no stand " + env + " in the history: name a stand " +
				"stend suite ran on, as stend-<project>[_<name>] or " +
				"<project>[/<name>]"
			if err == nil || err.Error() != want || out.Len() > 0 {
				t.Errorf("hold %s (release %t): %v, %q; want %q", env, rel,
					err, out.String(), want)
			}
		}
	}
	envs, err := b.s.Envs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range envs {
		if !e.Hold.Until.IsZero() {
			t.Errorf("%s held: %+v", e.ID, e.Hold)
		}
	}
}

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
		cmd := &projectAddCmd{}
		cmd.Args.Dir = dir
		err := cmd.run(ctx, b.s, &out)
		return out.String(), err
	}
	list := func() string {
		var out strings.Builder
		if err := (&projectListCmd{}).run(ctx, b.s, &out); err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(out.String(), root, "ROOT")
	}
	rm := func(name string) (string, error) {
		var out strings.Builder
		cmd := &projectRmCmd{}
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
		".stend/stend.yaml, so the agent cannot run it\n"; err != nil ||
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
	b.queue(ordersStand, "", "")
	if out, err := rm("orders-api"); err == nil || err.Error() !=
		"project orders-api has 1 run queued or running: cancel them "+
			"first" || out != "" {
		t.Errorf("rm with a queued run: %q, %v", out, err)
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
	defer s.Close()
	var out strings.Builder
	if err := (&projectListCmd{}).run(t.Context(), s, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "no projects\n" {
		t.Errorf("output %q", out.String())
	}
}

// heldHome records the stands ids of the project orders-api in a history
// at home and holds each of holds until its end, by its holder; it
// returns the history, open.
func heldHome(t *testing.T, home string, ids []string,
	holds map[string]history.Hold) *history.Store {
	t.Helper()
	ctx := t.Context()
	s, err := history.Open(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, err := s.EnsureProject(ctx, "orders-api", "/src/orders-api", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err := s.EnsureEnv(ctx, id, p.ID, "/src/orders-api",
			""); err != nil {
			t.Fatal(err)
		}
		if h, ok := holds[id]; ok {
			if err := s.Hold(ctx, id, h.Until, h.By); err != nil {
				t.Fatal(err)
			}
		}
	}
	return s
}

// TestDown_Held: stend down ends the hold of the stand it removes,
// whoever holds it, and says so; another stand keeps its hold, and a
// stand that is not held or not here gets nothing more.
func TestDown_Held(t *testing.T) {
	until := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	person := history.Hold{Until: until, By: history.ByUser}
	byRun := history.Hold{Until: until, By: "RUNID"}
	tests := []struct {
		name  string
		cmd   downCommand
		holds map[string]history.Hold
		up    bool
		out   string
		freed string // the stand no longer held
	}{
		{
			name:  "held by a person",
			holds: map[string]history.Hold{ordersStand: person},
			up:    true,
			out: "stend-orders-api is down\nits hold is released: it was " +
				"held until " + longTime(until, until) + " by a person\n",
			freed: ordersStand,
		},
		{
			name: "copy -v held by a failed run",
			cmd:  downCommand{Name: "b", Volumes: true},
			holds: map[string]history.Hold{ordersB: byRun,
				ordersStand: person},
			up: true,
			out: "stend-orders-api_b is down, its volumes and state " +
				"removed\nits hold is released: it was held until " +
				longTime(until, until) + " by the failed run RUNID\n",
			freed: ordersB,
		},
		{
			name:  "not held",
			holds: map[string]history.Hold{ordersB: person},
			up:    true,
			out:   "stend-orders-api is down\n",
		},
		{
			name:  "not here",
			holds: map[string]history.Hold{ordersStand: person},
			out:   "no stand stend-orders-api here: nothing to remove\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{".stend/stend.yaml": minimal}
			if tt.up {
				files[".stend/state/envs/default/override.yml"] = ""
				files[".stend/state/envs/b/override.yml"] = ""
			}
			writeProject(t, root, files)
			s, out, errOut := testStands(t, root, &fakeDriver{})
			h := heldHome(t, s.Home, []string{ordersStand, ordersB}, tt.holds)
			if err := tt.cmd.run(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			if out.String() != tt.out || errOut.Len() > 0 {
				t.Errorf("output %q, stderr %q; want %q", out, errOut, tt.out)
			}
			for _, id := range []string{ordersStand, ordersB} {
				_, held, err := h.Held(t.Context(), id, time.Now())
				_, want := tt.holds[id]
				want = want && id != tt.freed
				if err != nil || held != want {
					t.Errorf("%s held %t, %v; want %t", id, held, err, want)
				}
			}
		})
	}
}

// TestDown_History: without a history stend down makes none; a stand the
// history does not know is no matter; a history that cannot be opened is
// a warning, and the stand is down.
func TestDown_History(t *testing.T) {
	newBed := func(t *testing.T) (*stands, *strings.Builder,
		*strings.Builder) {
		root := t.TempDir()
		writeProject(t, root, map[string]string{
			".stend/stend.yaml":                      minimal,
			".stend/state/envs/default/override.yml": ""})
		s, _, _ := testStands(t, root, &fakeDriver{})
		out, errOut := &strings.Builder{}, &strings.Builder{}
		s.stdout, s.stderr = out, errOut
		return s, out, errOut
	}

	s, out, errOut := newBed(t)
	if err := (&downCommand{}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if out.String() != "stend-orders-api is down\n" || errOut.Len() > 0 ||
		history.Exists(s.Home) {
		t.Errorf("no history: %q, %q, history made %t", out, errOut,
			history.Exists(s.Home))
	}

	s, out, errOut = newBed(t)
	heldHome(t, s.Home, []string{ordersB}, nil)
	if err := (&downCommand{}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if out.String() != "stend-orders-api is down\n" || errOut.Len() > 0 {
		t.Errorf("unknown stand: %q, %q", out, errOut)
	}

	s, out, errOut = newBed(t)
	// a directory where the database should be: it does not open
	if err := os.Mkdir(filepath.Join(s.Home, "stend.db"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (&downCommand{}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	warn := errOut.String()
	if out.String() != "stend-orders-api is down\n" ||
		!strings.HasPrefix(warn, "[WARN] history: ") ||
		!strings.HasSuffix(warn, "; a hold of stend-orders-api stays\n") ||
		strings.HasPrefix(warn, "[WARN] history: history:") {
		t.Errorf("broken history: %q, %q", out, errOut)
	}
}

// TestPrune_Held: prune lists the held stands whose directory is gone
// apart and leaves them; an expired hold holds nothing.
func TestPrune_Held(t *testing.T) {
	until := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	person := history.Hold{Until: until, By: history.ByUser}
	byRun := history.Hold{Until: until, By: "RUNID"}
	tests := []struct {
		name    string
		holds   map[string]history.Hold
		yes     bool
		out     string
		removed []string
	}{
		{
			name:  "one held",
			holds: map[string]history.Hold{"orders-api_b": person},
			out: "Held stands whose project directory is gone, left alone " +
				"while held:\n" +
				"  orders-api_b  GONE  held until " + longTime(until, until) +
				" by a person\n" +
				"Stands whose project directory is gone:\n" +
				"  billing  GONE-billing\n" +
				"Remove them with their containers, networks and volumes? " +
				"[y/N] \nbilling removed\n",
			removed: []string{"billing"},
		},
		{
			name: "all held",
			holds: map[string]history.Hold{
				"orders-api_b": byRun,
				"billing":      person},
			out: "Held stands whose project directory is gone, left alone " +
				"while held:\n" +
				"  billing       GONE-billing  held until " +
				longTime(until, until) + " by a person\n" +
				"  orders-api_b  GONE          held until " +
				longTime(until, until) + " by the failed run RUNID\n",
		},
		{
			name:  "-y",
			yes:   true,
			holds: map[string]history.Hold{"billing": person},
			out: "Held stands whose project directory is gone, left alone " +
				"while held:\n" +
				"  billing  GONE-billing  held until " +
				longTime(until, until) + " by a person\n" +
				"Stands whose project directory is gone:\n" +
				"  orders-api_b  GONE\n" +
				"orders-api_b removed\n",
			removed: []string{"orders-api_b"},
		},
		{
			name: "held stands that are not gone",
			holds: map[string]history.Hold{
				"payments": person},
			out: "Stands whose project directory is gone:\n" +
				"  billing       GONE-billing\n" +
				"  orders-api_b  GONE\n" +
				"Remove them with their containers, networks and volumes? " +
				"[y/N] \nbilling removed\norders-api_b removed\n",
			removed: []string{"billing", "orders-api_b"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gone := filepath.Join(t.TempDir(), "orders-api")
			m := pruneMachine(gone, t.TempDir())
			s, out, _ := pruneStands(t, m, strings.NewReader("y\n"))
			heldHome(t, s.Home, []string{"orders-api_b", "billing",
				"payments"}, tt.holds)
			cmd := &pruneCommand{Yes: tt.yes}
			if err := cmd.run(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			if got := strings.ReplaceAll(out.String(), gone,
				"GONE"); got != tt.out {
				t.Errorf("output:\n%s\nwant:\n%s", got, tt.out)
			}
			if downs := m.downs(); !slices.Equal(downs, tt.removed) {
				t.Errorf("compose down of %q, want %q", downs, tt.removed)
			}
		})
	}
}

// TestPrune_History: without a history prune makes none and removes as
// before; an expired hold holds nothing; a history that cannot be opened
// stops prune before it removes anything.
func TestPrune_History(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "orders-api")
	m := pruneMachine(gone, t.TempDir())
	s, out, _ := pruneStands(t, m, nil)
	if err := (&pruneCommand{Yes: true}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if history.Exists(s.Home) || !strings.HasSuffix(out.String(),
		"billing removed\norders-api_b removed\n") {
		t.Errorf("no history: made %t, output\n%s", history.Exists(s.Home),
			out)
	}

	m = pruneMachine(gone, t.TempDir())
	s, out, _ = pruneStands(t, m, nil)
	heldHome(t, s.Home, []string{"orders-api_b"}, nil)
	// a hold placed two hours ago for an hour
	past, err := history.Open(t.Context(), s.Home, history.WithClock(
		func() time.Time { return time.Now().Add(-2 * time.Hour) }))
	if err != nil {
		t.Fatal(err)
	}
	err = past.Hold(t.Context(), "orders-api_b",
		time.Now().Add(-time.Hour), history.ByUser)
	if err := errors.Join(err, past.Close()); err != nil {
		t.Fatal(err)
	}
	if err := (&pruneCommand{Yes: true}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Held") ||
		!slices.Equal(m.downs(), []string{"billing", "orders-api_b"}) {
		t.Errorf("expired hold: downs %q, output\n%s", m.downs(), out)
	}

	m = pruneMachine(gone, t.TempDir())
	s, out, _ = pruneStands(t, m, nil)
	if err := os.Mkdir(filepath.Join(s.Home, "stend.db"), 0o755); err != nil {
		t.Fatal(err)
	}
	err = (&pruneCommand{Yes: true}).run(t.Context(), s)
	if err == nil || !strings.HasPrefix(err.Error(), "history: ") ||
		!strings.HasSuffix(err.Error(), ": prune cannot tell which stands "+
			"are held") {
		t.Errorf("broken history: %v", err)
	}
	if len(m.downs()) > 0 || out.Len() > 0 {
		t.Errorf("broken history: downs %q, output %q", m.downs(), out)
	}
}

// TestHistory_Execute: the commands of the history through stend itself,
// on the history of STEND_HOME: the flags and the variable of the address
// of the server, the arguments, and the errors.
func TestHistory_Execute(t *testing.T) {
	b := newRunsBed(t)
	failed := b.cli(b.orders, ordersStand, "", 100).ID
	b.finish(failed, history.Failed, "")
	queued := b.queue(ordersB, "b", "").ID
	if err := b.s.Close(); err != nil {
		t.Fatal(err)
	}
	closed := closedAddr(t)
	env := []string{"STEND_HOME=" + b.home, "STEND_SERVER_ADDR=" + closed}
	project := t.TempDir()
	writeProject(t, project, map[string]string{"tests/.keep": ""})

	tests := []struct {
		args   []string
		code   int
		stdout string // a prefix of it
		stderr string
	}{
		{args: []string{"rerun", failed}, stdout: "",
			stderr: noAgent(closed)},
		{args: []string{"rerun", "--addr", serverAddr(t, true), failed}},
		{args: []string{"cancel", strings.ToLower(queued)},
			stdout: "run " + queued + " is canceled\n"},
		{args: []string{"env", "hold", "orders-api/b", "--for", "2h"},
			stdout: "stend-orders-api_b is held until "},
		{args: []string{"env", "hold", "--release", "stend-orders-api_b"},
			stdout: "stend-orders-api_b is released: it was held until "},
		{args: []string{"-C", project, "project", "add"},
			stdout: "project " + filepath.Base(project) + " added: " +
				project + "; it has no .stend/stend.yaml"},
		{args: []string{"project", "list"},
			stdout: "NAME        MANIFEST  DIRECTORY\n"},
		{args: []string{"project", "rm", "users"},
			stdout: "project users removed"},

		{args: []string{"rerun"}, code: 1,
			stderr: "the required argument `id` was not provided\n"},
		{args: []string{"rerun", failed, "x"}, code: 1,
			stderr: "rerun: too many arguments: x\n"},
		{args: []string{"cancel", failed}, code: 1,
			stderr: "run " + failed + " has ended: failed\n"},
		{args: []string{"env", "hold", "orders-api", "--for", "0"}, code: 1,
			stderr: "--for 0s: want a duration above 0\n"},
		{args: []string{"env", "hold", "orders-api", "--for", "-1m"},
			code: 1, stderr: "--for -1m0s: want a duration above 0\n"},
		{args: []string{"env", "hold", "nope"}, code: 1,
			stderr: "no stand nope in the history: name a stand stend " +
				"suite ran on, as stend-<project>[_<name>] or " +
				"<project>[/<name>]\n"},
		{args: []string{"env", "hold"}, code: 1,
			stderr: "the required argument `env` was not provided\n"},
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

	s, err := history.Open(t.Context(), b.home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runs, err := s.Runs(t.Context(), history.RunFilter{
		Status: history.Queued})
	if err != nil || len(runs) != 2 {
		t.Fatalf("queued runs: %+v, %v; want the 2 reruns", runs, err)
	}
	for _, r := range runs {
		if r.RerunOf != failed || r.Trigger != history.TriggerRerun {
			t.Errorf("rerun %+v", r)
		}
	}
}
