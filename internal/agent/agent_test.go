//go:build linux

package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/history"
)

// asVar makes the test binary something else than the tests: "child" is
// a fake stend the agent runs as its children (fakeStend), "agent" an
// agent in a process of its own (agentProcess), "sleeper" a process that
// sleeps until it is killed.
const asVar = "STEND_TEST_AS"

func TestMain(m *testing.M) {
	switch os.Getenv(asVar) {
	case "child":
		os.Exit(fakeStend(os.Args[1:]))
	case "agent":
		os.Exit(agentProcess())
	case "sleeper":
		time.Sleep(time.Hour)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// behaviour is what the fake stend does as a child, read from
// fake-<command>[-<name>].json in the project directory. The zero value
// goes well: up brings the stand up, suite records a passing result and
// ends its run passed; both exit 0.
type behaviour struct {
	Exit int `json:"exit"`
	// Finish is how suite ends its run: "" passed, "failed", or "none",
	// which leaves it running.
	Finish string `json:"finish"`
	// Wait is a file it waits for before it ends; a SIGTERM stops the wait.
	Wait string `json:"wait"`
	// Hang makes it wait for SIGTERM, or for ever when it ignores it.
	Hang       bool `json:"hang"`
	IgnoreTerm bool `json:"ignore_term"`
	// Grandchild makes it start a sleeper in its process group, whose pid
	// it writes to grandchild in the project directory.
	Grandchild bool `json:"grandchild"`
	// Linger is a file suite waits for once it has ended its run, before
	// it exits; a SIGTERM stops the wait.
	Linger string `json:"linger"`
}

// call is a run of the fake stend, as it records it in calls.jsonl of the
// project directory.
type call struct {
	Args     []string
	PID      int
	PGID     int
	Home     string // STEND_HOME
	Run      string // the mark of the run
	History  bool   // STEND_HISTORY is set
	Manifest bool   // STEND_MANIFEST is set
}

// fakeStend is stend as the agent runs it: -C <dir> up [--name N], or
// -C <dir> suite --run <id> --report [--name N]. It does what the
// behaviour of the project says, and records into the run as stend suite
// does: on SIGTERM it ends its run aborted.
func fakeStend(args []string) int {
	if len(args) < 3 || args[0] != "-C" {
		fmt.Fprintf(os.Stderr, "fake stend: bad arguments %q\n", args)
		return 2
	}
	dir, cmd := args[1], args[2]
	_, history := os.LookupEnv("STEND_HISTORY")
	_, man := os.LookupEnv("STEND_MANIFEST")
	err := appendJSON(filepath.Join(dir, "calls.jsonl"), call{Args: args,
		PID: os.Getpid(), PGID: syscall.Getpgrp(),
		Home: os.Getenv("STEND_HOME"), Run: os.Getenv(runVar),
		History: history, Manifest: man})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Printf("fake stend %s\n", cmd)
	name, id := flagOf(args, "--name"), flagOf(args, "--run")
	b, err := readBehaviour(dir, cmd, name)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	term := make(chan os.Signal, 1)
	if b.IgnoreTerm {
		signal.Ignore(syscall.SIGTERM)
	} else {
		signal.Notify(term, syscall.SIGTERM)
	}
	if b.Grandchild {
		if err := startGrandchild(dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	termed := false
	switch {
	case b.Hang:
		<-term
		termed = true
	case b.Wait != "":
		termed = waitFile(filepath.Join(dir, b.Wait), term)
	}
	if termed {
		fmt.Println("fake stend: SIGTERM")
	}
	if cmd == "up" {
		if termed {
			return 1
		}
		if b.Exit == 0 {
			if err := os.WriteFile(upFile(dir, name), nil, 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
		}
		return b.Exit
	}
	if err := recordSuite(id, b, termed); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if !termed && b.Linger != "" {
		termed = waitFile(filepath.Join(dir, b.Linger), term)
	}
	if termed {
		return 1
	}
	return b.Exit
}

// recordSuite records the suites of the run id in the history of
// STEND_HOME as b says; termed ends it aborted, as Ctrl-C does.
func recordSuite(id string, b behaviour, termed bool) error {
	ctx := context.Background()
	s, err := history.Open(ctx, os.Getenv("STEND_HOME"))
	if err != nil {
		return err
	}
	defer s.Close()
	if termed {
		_, err := s.FinishRun(ctx, id, history.Aborted, "interrupted")
		return err
	}
	_, err = s.AddResult(ctx, id, history.Result{File: "tests/s/a.hurl",
		OK: b.Finish != "failed", TimeMS: 5, AssertsOK: 1, Asserts: 1})
	if err != nil {
		return err
	}
	switch b.Finish {
	case "none":
		return nil
	case "failed":
		_, err = s.FinishRun(ctx, id, history.Failed, "")
	default:
		_, err = s.FinishRun(ctx, id, history.Passed, "")
	}
	return err
}

// startGrandchild starts a sleeper in the process group of this process,
// with its environment, and writes its pid to grandchild in dir.
func startGrandchild(dir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), asVar+"=sleeper")
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	return os.WriteFile(filepath.Join(dir, "grandchild"), []byte(pid), 0o644)
}

// waitFile waits until the file path exists, and tells whether a SIGTERM
// on term stopped the wait instead.
func waitFile(path string, term <-chan os.Signal) bool {
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return false
		}
		select {
		case <-term:
			return true
		case <-tick.C:
		}
	}
}

// flagOf returns the value of the flag name in args; "" without it.
func flagOf(args []string, name string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// readBehaviour returns the behaviour of the command cmd of the stand name
// of the project in dir.
func readBehaviour(dir, cmd, name string) (behaviour, error) {
	var b behaviour
	data, err := os.ReadFile(behaviourFile(dir, cmd, name))
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	return b, json.Unmarshal(data, &b)
}

// behaviourFile returns the file of the behaviour of the command cmd of
// the stand name of the project in dir.
func behaviourFile(dir, cmd, name string) string {
	if name != "" {
		cmd += "-" + name
	}
	return filepath.Join(dir, "fake-"+cmd+".json")
}

// upFile returns the file that tells that the stand name of the project in
// dir is up.
func upFile(dir, name string) string {
	if name == "" {
		return filepath.Join(dir, "up")
	}
	return filepath.Join(dir, "up-"+name)
}

// appendJSON appends v to the JSON lines of path.
func appendJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// agentProcess runs an agent on the history of STEND_HOME until it is
// killed, its children the fake stend.
func agentProcess() int {
	ctx := context.Background()
	s, err := history.Open(ctx, os.Getenv("STEND_HOME"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	a, err := New(testConfig(s, &fileDriver{}))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	_ = a.Start(ctx)
	return 0
}

// fileDriver says a stand is up when its file of upFile exists in the
// project directory: the fake stend up writes it. errs are the errors of
// stands by their ID. Its other methods are not for the agent: they panic.
type fileDriver struct {
	environ.Driver
	errs map[string]error
}

// upServices are the services of a stand that is up.
var upServices = []environ.Service{
	{Name: "app", State: "running"},
	{Name: "stend", State: "running", Ports: []environ.Port{
		{Target: 8081, Protocol: "tcp", Addr: "127.0.0.1:49153"}}},
}

func (d *fileDriver) Services(_ context.Context,
	env *environ.Env) ([]environ.Service, error) {
	if err := d.errs[env.ID()]; err != nil {
		return nil, err
	}
	_, err := os.Stat(upFile(env.Manifest.Paths.Root, env.Name))
	if err != nil {
		return nil, nil
	}
	return upServices, nil
}

// testConfig returns the Config of an agent of the tests on the store s,
// its children the fake stend; the environment it gives them holds what
// it must leave out.
func testConfig(s *history.Store, d environ.Driver) Config {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return Config{
		Store: s,
		Exe:   exe,
		Environ: append(baseEnv(), asVar+"=child", "STEND_HISTORY=0",
			"STEND_MANIFEST=0", "STEND_HOME=/elsewhere"),
		Driver:        d,
		Workers:       2,
		HoldOnFailure: 30 * time.Minute,
		KillAfter:     300 * time.Millisecond,
		Interval:      10 * time.Millisecond,
		BeatEvery:     20 * time.Millisecond,
		Logger:        slog.New(slog.DiscardHandler),
	}
}

// fixture is a history in a home of the test and the Config of an agent on
// it.
type fixture struct {
	t     *testing.T
	store *history.Store
	home  string
	drv   *fileDriver
	cfg   Config
}

// newFixture returns a new fixture.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	s, err := history.Open(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	drv := &fileDriver{errs: map[string]error{}}
	return &fixture{t: t, store: s, home: home, drv: drv,
		cfg: testConfig(s, drv)}
}

// project writes .stend/stend.yaml of the project name into a new
// directory and returns it.
func (f *fixture) project(name string) string {
	f.t.Helper()
	dir := f.t.TempDir()
	writeFile(f.t, filepath.Join(dir, ".stend", "stend.yaml"),
		"project: "+name+"\napp: { service: app, port: 8080 }\n")
	return dir
}

// queue queues a run of the stand copy ("": the default one) of the
// project name in dir.
func (f *fixture) queue(name, dir, copy string) history.Run {
	f.t.Helper()
	ctx := f.t.Context()
	p, err := f.store.EnsureProject(ctx, name, dir, true)
	if err != nil {
		f.t.Fatal(err)
	}
	stand := "stend-" + name
	if copy != "" {
		stand += "_" + copy
	}
	if err := f.store.EnsureEnv(ctx, stand, p.ID, dir, copy); err != nil {
		f.t.Fatal(err)
	}
	r, err := f.store.CreateRun(ctx, history.NewRun{ProjectID: p.ID,
		Dir: dir, Stand: stand, Name: copy, Trigger: history.TriggerRerun})
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// run returns the run id with its results.
func (f *fixture) run(id string) history.Run {
	f.t.Helper()
	r, err := f.store.Run(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// waitStatus waits until the run id is in status, and returns it.
func (f *fixture) waitStatus(id string, status history.Status) history.Run {
	f.t.Helper()
	var r history.Run
	waitFor(f.t, "the run "+id+" "+string(status), func() bool {
		r = f.run(id)
		return r.Status == status
	})
	return r
}

// waitEnd waits until the run id has ended, and returns it.
func (f *fixture) waitEnd(id string) history.Run {
	f.t.Helper()
	var r history.Run
	waitFor(f.t, "the end of the run "+id, func() bool {
		r = f.run(id)
		return r.Status.Final()
	})
	return r
}

// startAgent starts an agent of cfg until the end of the test, or until
// the returned stop, which stops it as the server does.
func startAgent(t *testing.T, cfg Config) (*Agent, func()) {
	t.Helper()
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Start(ctx) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Errorf("Start: %v", err)
			}
			sctx, scancel := context.WithTimeout(context.Background(),
				10*time.Second)
			defer scancel()
			if err := a.Stop(sctx); err != nil {
				t.Errorf("Stop: %v", err)
			}
		})
	}
	t.Cleanup(stop)
	return a, stop
}

// waitFor waits until ok, for 15 s at most.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("no %s in 15 s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitIdle waits until the agent a executes no run.
func waitIdle(t *testing.T, a *Agent) {
	t.Helper()
	waitFor(t, "the agent idle", func() bool { return a.count() == 0 })
}

// writeFile writes body to path, making its directory.
func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// behave sets what the fake stend does as the command cmd of the stand
// name of the project in dir.
func behave(t *testing.T, dir, cmd, name string, b behaviour) {
	t.Helper()
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, behaviourFile(dir, cmd, name), string(data))
}

// calls returns the runs of the fake stend in dir, in order.
func calls(t *testing.T, dir string) []call {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "calls.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var cs []call
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		var c call
		if err := json.Unmarshal(lines.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		cs = append(cs, c)
	}
	return cs
}

// waitCalls waits until the fake stend ran n times in dir, and returns
// the calls.
func waitCalls(t *testing.T, dir string, n int) []call {
	t.Helper()
	var cs []call
	waitFor(t, fmt.Sprintf("%d calls in %s", n, dir), func() bool {
		cs = calls(t, dir)
		return len(cs) >= n
	})
	return cs
}

// commands returns the commands of the calls cs: up, suite.
func commands(cs []call) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Args[2])
	}
	return out
}

// alive tells whether the process pid runs: it exists and is no zombie.
func alive(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	i := strings.LastIndexByte(string(stat), ')')
	return i < 0 || i+2 >= len(stat) || stat[i+2] != 'Z'
}

// waitGone waits until none of the processes pids runs.
func waitGone(t *testing.T, what string, pids ...int) {
	t.Helper()
	waitFor(t, "end of "+what, func() bool {
		return !slices.ContainsFunc(pids, alive)
	})
}

// baseEnv is the environment of this process without asVar, for the test
// binary in another role. Built with -race, it would wait a second as it
// exits well.
func baseEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, asVar+"=")
	})
	return append(env, "GORACE=atexit_sleep_ms=0")
}

// sleeper starts the test binary as a sleeper with args, the environment
// env added, in a process group of its own when group, killed at the end
// of the test, and returns its pid.
func sleeper(t *testing.T, group bool, env []string, args ...string) int {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(append(baseEnv(), asVar+"=sleeper"), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: group}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid
}

// readLog returns the log of the run id.
func (f *fixture) readLog(id string) string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.store.RunDir(id), history.LogFile))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

// TestAgent_Run: the agent brings a stand that is not up up, then runs
// the suites into the run; on a stand that is up only the suites, with
// --name of a copy. Its children run in process groups of their own, with
// the agent's environment but for the variables it sets and drops, and
// their output and the agent's lines go to the log of the run.
func TestAgent_Run(t *testing.T) {
	f := newFixture(t)
	dir := f.project("orders")
	writeFile(t, upFile(dir, "b"), "")
	r1 := f.queue("orders", dir, "")
	r2 := f.queue("orders", dir, "b")

	a, _ := startAgent(t, f.cfg)

	f.waitEnd(r1.ID)
	f.waitEnd(r2.ID)
	waitIdle(t, a)
	for _, id := range []string{r1.ID, r2.ID} {
		r := f.run(id)
		if r.Status != history.Passed || r.Error != "" ||
			len(r.Results) != 1 || r.PID != os.Getpid() || r.PGID != 0 {
			t.Errorf("run %s: %s %q, %d results, pid %d, pgid %d", id,
				r.Status, r.Error, len(r.Results), r.PID, r.PGID)
		}
	}
	got := map[string][][]string{}
	for _, c := range calls(t, dir) {
		got[c.Run] = append(got[c.Run], c.Args)
		if c.Home != f.home || c.History || c.Manifest {
			t.Errorf("%q: STEND_HOME %q, STEND_HISTORY %t, STEND_MANIFEST "+
				"%t; want %s and neither", c.Args, c.Home, c.History,
				c.Manifest, f.home)
		}
		if c.PGID != c.PID || c.PGID == syscall.Getpgrp() {
			t.Errorf("%q: process group %d of pid %d, want its own", c.Args,
				c.PGID, c.PID)
		}
	}
	want := map[string][][]string{
		r1.ID: {{"-C", dir, "up"},
			{"-C", dir, "suite", "--run", r1.ID, "--report"}},
		r2.ID: {{"-C", dir, "suite", "--run", r2.ID, "--report", "--name",
			"b"}},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("calls by run\n%q\nwant\n%q", got, want)
	}
	wantLog := "[AGENT] stend -C " + dir + " up\n" +
		"fake stend up\n" +
		"[AGENT] stend up exited with status 0\n" +
		"[AGENT] stend -C " + dir + " suite --run " + r1.ID + " --report\n" +
		"fake stend suite\n" +
		"[AGENT] stend suite exited with status 0\n"
	if log := f.readLog(r1.ID); log != wantLog {
		t.Errorf("log\n%s\nwant\n%s", log, wantLog)
	}
}

// TestAgent_Ends: a run ends as its children end it, or aborted when a
// child exits while the run is still running, or when it cannot start:
// no manifest now, a manifest of another project, a stand Docker cannot
// tell about or of another checkout. A failed up runs no suite.
func TestAgent_Ends(t *testing.T) {
	foreign := &compose.ForeignError{ID: "stend-orders",
		Dir: "/elsewhere/orders"}
	tests := []struct {
		name      string
		up, suite behaviour
		down      bool                   // the stand is not up
		change    func(*fixture, string) // the project, once queued
		status    history.Status
		err       string // %d is the project directory
		cmds      []string
	}{
		{name: "passes", status: history.Passed, cmds: []string{"suite"}},
		{name: "fails", suite: behaviour{Finish: "failed", Exit: 1},
			status: history.Failed, cmds: []string{"suite"}},
		{name: "suite exits early", suite: behaviour{Finish: "none",
			Exit: 3}, status: history.Aborted,
			err:  "suite exited with status 3 before the end of the run; see log.txt",
			cmds: []string{"suite"}},
		{name: "suite exits well early", suite: behaviour{Finish: "none"},
			status: history.Aborted,
			err:    "suite exited with status 0 before the end of the run; see log.txt",
			cmds:   []string{"suite"}},
		{name: "up fails", down: true, up: behaviour{Exit: 2},
			status: history.Aborted,
			err:    "up exited with status 2 before the end of the run; see log.txt",
			cmds:   []string{"up"}},
		{name: "no manifest", change: func(f *fixture, dir string) {
			if err := os.RemoveAll(filepath.Join(dir, ".stend")); err != nil {
				f.t.Fatal(err)
			}
		}, status: history.Aborted,
			err: "%d has no .stend/stend.yaml now: the agent runs the " +
				"suites of a project on the stand its manifest describes"},
		{name: "renamed", change: func(f *fixture, dir string) {
			writeFile(f.t, filepath.Join(dir, ".stend", "stend.yaml"),
				"project: billing\napp: { service: app, port: 8080 }\n")
		}, status: history.Aborted,
			err: "the manifest of %d names the stand stend-billing now, " +
				"not stend-orders"},
		{name: "Docker", change: func(f *fixture, _ string) {
			f.drv.errs["stend-orders"] = errors.New("no Docker daemon")
		}, status: history.Aborted, err: "no Docker daemon"},
		{name: "foreign", change: func(f *fixture, _ string) {
			f.drv.errs["stend-orders"] = foreign
		}, status: history.Aborted, err: foreign.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			dir := f.project("orders")
			if !tt.down {
				writeFile(t, upFile(dir, ""), "")
			}
			behave(t, dir, "up", "", tt.up)
			behave(t, dir, "suite", "", tt.suite)
			r := f.queue("orders", dir, "")
			if tt.change != nil {
				tt.change(f, dir)
			}

			startAgent(t, f.cfg)

			end := f.waitEnd(r.ID)
			want := strings.ReplaceAll(tt.err, "%d", dir)
			if end.Status != tt.status || end.Error != want {
				t.Errorf("run %s %q, want %s %q", end.Status, end.Error,
					tt.status, want)
			}
			if got := commands(calls(t, dir)); !slices.Equal(got, tt.cmds) {
				t.Errorf("commands %q, want %q", got, tt.cmds)
			}
			if want != "" && !strings.Contains(f.readLog(r.ID),
				"[AGENT] "+want+"\n") {
				t.Errorf("log\n%s\nwant the line %q", f.readLog(r.ID), want)
			}
		})
	}
}

// TestAgent_Hold: a failed run holds its stand for HoldOnFailure, held by
// its id: the agent runs nothing there meanwhile, and runs the other
// stands. 0 holds nothing.
func TestAgent_Hold(t *testing.T) {
	now := time.Now().Add(time.Minute).Truncate(time.Millisecond)
	f := newFixture(t)
	f.cfg.Now = func() time.Time { return now }
	orders, billing := f.project("orders"), f.project("billing")
	writeFile(t, upFile(orders, ""), "")
	writeFile(t, upFile(billing, ""), "")
	behave(t, orders, "suite", "", behaviour{Finish: "failed", Exit: 1})
	failed := f.queue("orders", orders, "")
	startAgent(t, f.cfg)

	f.waitStatus(failed.ID, history.Failed)
	var hold history.Hold
	waitFor(t, "the hold of stend-orders", func() bool {
		h, ok, err := f.store.Held(t.Context(), "stend-orders", time.Now())
		hold = h
		return err == nil && ok
	})
	want := history.Hold{Until: now.Add(30 * time.Minute), By: failed.ID}
	if !hold.Until.Equal(want.Until) || hold.By != want.By {
		t.Errorf("hold %+v, want %+v", hold, want)
	}
	held := f.queue("orders", orders, "")
	other := f.queue("billing", billing, "")
	f.waitStatus(other.ID, history.Passed)
	time.Sleep(10 * f.cfg.Interval)
	if r := f.run(held.ID); r.Status != history.Queued {
		t.Errorf("run on the held stand: %s, want queued", r.Status)
	}
	if _, err := f.store.Release(t.Context(), "stend-orders", ""); err != nil {
		t.Fatal(err)
	}
	f.waitStatus(held.ID, history.Failed)

	t.Run("off", func(t *testing.T) {
		f := newFixture(t)
		f.cfg.HoldOnFailure = 0
		dir := f.project("orders")
		writeFile(t, upFile(dir, ""), "")
		behave(t, dir, "suite", "", behaviour{Finish: "failed", Exit: 1})
		r := f.queue("orders", dir, "")
		startAgent(t, f.cfg)
		f.waitStatus(r.ID, history.Failed)
		time.Sleep(5 * f.cfg.Interval)
		envs, err := f.store.Envs(t.Context())
		if err != nil || len(envs) != 1 || !envs[0].Hold.Until.IsZero() {
			t.Errorf("envs %+v, %v: want stend-orders not held", envs, err)
		}
	})
}

// TestAgent_HoldBeforeNextClaim: a failed run holds its stand before the
// agent claims the next run of the stand, though the child ends the run
// before it exits and the agent holds the stand only after: with workers
// to spare, the next run waits meanwhile, then stays queued on the held
// stand.
func TestAgent_HoldBeforeNextClaim(t *testing.T) {
	f := newFixture(t)
	dir := f.project("orders")
	writeFile(t, upFile(dir, ""), "")
	behave(t, dir, "suite", "", behaviour{Finish: "failed", Exit: 1,
		Linger: "exit"})
	failed := f.queue("orders", dir, "")
	next := f.queue("orders", dir, "")
	a, _ := startAgent(t, f.cfg)

	f.waitStatus(failed.ID, history.Failed)
	time.Sleep(20 * f.cfg.Interval) // the child lingers: no hold yet
	if r := f.run(next.ID); r.Status != history.Queued {
		t.Fatalf("the next run is %s while the failed one's child runs, "+
			"want queued", r.Status)
	}
	writeFile(t, filepath.Join(dir, "exit"), "")
	waitFor(t, "the hold of stend-orders", func() bool {
		_, ok, err := f.store.Held(t.Context(), "stend-orders", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return ok
	})
	waitIdle(t, a)
	time.Sleep(10 * f.cfg.Interval)
	if r := f.run(next.ID); r.Status != history.Queued {
		t.Errorf("the next run is %s on the held stand, want queued",
			r.Status)
	}
	if got := commands(calls(t, dir)); !slices.Equal(got,
		[]string{"suite"}) {
		t.Errorf("commands %q, want the suite of the failed run only", got)
	}
}

// TestAgent_KeepsItsRuns: the sweeps of the agent leave the runs it
// executes running whatever their heartbeat, as after the machine slept
// longer than StaleAfter, before the agent beats them again.
func TestAgent_KeepsItsRuns(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	clock := time.Now()
	s, err := history.Open(t.Context(), f.home, history.WithClock(
		func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return clock
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	cfg := testConfig(s, f.drv)
	cfg.BeatEvery = time.Hour // no beat once the run is claimed
	dir := f.project("orders")
	writeFile(t, upFile(dir, ""), "")
	behave(t, dir, "suite", "", behaviour{Hang: true})
	r := f.queue("orders", dir, "")
	startAgent(t, cfg)
	waitCalls(t, dir, 1)

	mu.Lock()
	clock = clock.Add(history.StaleAfter + time.Minute)
	mu.Unlock()
	time.Sleep(20 * cfg.Interval) // ticks that sweep: reap and claim
	if got := f.run(r.ID); got.Status != history.Running {
		t.Errorf("the agent's own run is %s %q, want running", got.Status,
			got.Error)
	}
}

// TestAgent_Due: the agent beats all its runs once BeatEvery has passed
// on the wall clock since its last beat, and at once when the wall clock
// went back.
func TestAgent_Due(t *testing.T) {
	f := newFixture(t)
	a, err := New(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.add(history.Run{ID: "A"})
	a.add(history.Run{ID: "B"})
	t0 := time.Now()
	for _, tt := range []struct {
		at   time.Time
		want int
	}{
		{t0, 2},
		{t0.Add(f.cfg.BeatEvery / 2), 0},
		{t0.Add(f.cfg.BeatEvery), 2},
		{t0, 2}, // the wall clock went back
		{t0.Add(time.Millisecond), 0},
	} {
		if got := len(a.due(tt.at)); got != tt.want {
			t.Errorf("due at %s: %d runs, want %d", tt.at.Sub(t0), got,
				tt.want)
		}
	}
}

// TestAgent_ChildNotStarted: a child that cannot start ends its run
// aborted, saying why, in the run and in its log.
func TestAgent_ChildNotStarted(t *testing.T) {
	f := newFixture(t)
	f.cfg.Exe = filepath.Join(t.TempDir(), "no-stend")
	dir := f.project("orders")
	writeFile(t, upFile(dir, ""), "")
	r := f.queue("orders", dir, "")
	startAgent(t, f.cfg)

	end := f.waitEnd(r.ID)
	want := "stend suite: fork/exec " + f.cfg.Exe +
		": no such file or directory"
	if end.Status != history.Aborted || end.Error != want {
		t.Errorf("run %s %q, want aborted %q", end.Status, end.Error, want)
	}
	if log := f.readLog(r.ID); !strings.Contains(log, "[AGENT] "+want+"\n") {
		t.Errorf("log\n%s\nwant the line %q", log, want)
	}
}

// TestAgent_NoLog: a run whose log cannot be made ends aborted with why,
// and runs no child.
func TestAgent_NoLog(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	f := newFixture(t)
	dir := f.project("orders")
	writeFile(t, upFile(dir, ""), "")
	runs := filepath.Join(f.home, "runs")
	if err := os.Chmod(runs, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(runs, 0o755) })
	r := f.queue("orders", dir, "")
	startAgent(t, f.cfg)

	end := f.waitEnd(r.ID)
	want := "history: mkdir " + filepath.Join(runs, r.ID) +
		": permission denied"
	if end.Status != history.Aborted || end.Error != want {
		t.Errorf("run %s %q, want aborted %q", end.Status, end.Error, want)
	}
	if cs := calls(t, dir); len(cs) != 0 {
		t.Errorf("children %q of a run without a log", commands(cs))
	}
}

// TestAgent_EndsWhereItStops: how a run ends where the agent stops it
// before a child: interrupted when the agent stops, canceled when its
// cancel came; an error ends it aborted, or interrupted when the agent
// stops.
func TestAgent_EndsWhereItStops(t *testing.T) {
	f := newFixture(t)
	dir := f.project("orders")
	a, err := New(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	tests := []struct {
		name string
		end  func(j *job)
		want history.Status
		err  string
	}{
		{"the agent stops before up", func(j *job) {
			a.step(stopped, j, nil, "up", upArgs(j.run))
		}, history.Interrupted, stoppedMsg},
		{"canceled before the suite", func(j *job) {
			j.stop(time.Second)
			a.step(t.Context(), j, nil, "suite", suiteArgs(j.run))
		}, history.Canceled, "canceled before stend suite"},
		{"an error", func(j *job) {
			a.abort(t.Context(), j.run, io.Discard, errors.New("boom"))
		}, history.Aborted, "boom"},
		{"an error as the agent stops", func(j *job) {
			a.abort(stopped, j.run, io.Discard, errors.New("boom"))
		}, history.Interrupted, stoppedMsg},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f.queue("orders", dir, "")
			r, ok, err := f.store.Claim(t.Context(), a.pid)
			if err != nil || !ok {
				t.Fatalf("Claim: %t, %v", ok, err)
			}
			tt.end(&job{run: r})
			if end := f.run(r.ID); end.Status != tt.want ||
				end.Error != tt.err {
				t.Errorf("run %s %q, want %s %q", end.Status, end.Error,
					tt.want, tt.err)
			}
			if cs := calls(t, dir); len(cs) != 0 {
				t.Errorf("children %q", commands(cs))
			}
		})
	}
}

// TestAgent_ClaimWhileStopping: a run claimed as the agent stops, whose
// job the pool no longer takes, goes back to the queue: the next agent
// runs it.
func TestAgent_ClaimWhileStopping(t *testing.T) {
	f := newFixture(t)
	dir := f.project("orders")
	r := f.queue("orders", dir, "")
	a, err := New(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.claim(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := f.run(r.ID)
	if got.Status != history.Queued || got.PID != 0 ||
		!got.StartedAt.IsZero() || a.count() != 0 {
		t.Errorf("run %s by %d, started %v, %d jobs; want it queued again",
			got.Status, got.PID, got.StartedAt, a.count())
	}
}

// TestAgent_ChildOfInterruptedRun: a child that starts for a run that was
// interrupted meanwhile, as its process group cannot be recorded on it,
// is stopped at once, and the run stays interrupted.
func TestAgent_ChildOfInterruptedRun(t *testing.T) {
	f := newFixture(t)
	dir := f.project("orders")
	behave(t, dir, "suite", "", behaviour{Hang: true})
	f.queue("orders", dir, "")
	a, err := New(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, ok, err := f.store.Claim(t.Context(), a.pid)
	if err != nil || !ok {
		t.Fatalf("Claim: %t, %v", ok, err)
	}
	later := time.Now().Add(history.StaleAfter + time.Minute)
	s, err := history.Open(t.Context(), f.home,
		history.WithClock(func() time.Time { return later }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n, err := s.InterruptStale(t.Context()); err != nil || n != 1 {
		t.Fatalf("InterruptStale: %d, %v", n, err)
	}
	out, err := f.store.OpenLog(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	ps, err := a.runChild(t.Context(), &job{run: r}, out, "suite",
		suiteArgs(r))

	if err != nil || ps.Success() {
		t.Errorf("the child: %v, %v; want it stopped", ps, err)
	}
	if end := f.run(r.ID); end.Status != history.Interrupted ||
		end.PGID != 0 {
		t.Errorf("run %s, pgid %d; want interrupted, no group", end.Status,
			end.PGID)
	}
}

// TestChild_StopSooner: a later stop with a shorter grace brings the
// SIGKILL of a child that ignores SIGTERM forward; a longer one does not
// put it off.
func TestChild_StopSooner(t *testing.T) {
	dir := t.TempDir()
	behave(t, dir, "suite", "", behaviour{Hang: true, IgnoreTerm: true})
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	defer lockThread()()
	c, err := startChild(exe, []string{"-C", dir, "suite"},
		append(baseEnv(), asVar+"=child"), os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = signalGroup(c.pgid(), syscall.SIGKILL)
		<-c.exited
	}()
	waitCalls(t, dir, 1)
	began := time.Now()
	c.stop(time.Hour)
	c.stop(50 * time.Millisecond)
	c.stop(time.Hour)
	select {
	case <-c.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the child runs 10 s after a stop with a grace of 50 ms")
	}
	if took := time.Since(began); took < 50*time.Millisecond {
		t.Errorf("SIGKILL after %s, want 50 ms", took)
	}
	if ps := c.state(); ps.ExitCode() != -1 ||
		!strings.Contains(ps.String(), "killed") {
		t.Errorf("the child ended %s, want killed", ps)
	}
}

// TestAgent_Order: the agent claims the queue in order, one run of a
// stand at a time and up to Workers runs at once: the next run of a busy
// stand waits for it, a run of a free stand waits for a worker.
func TestAgent_Order(t *testing.T) {
	f := newFixture(t)
	var dirs []string
	for _, name := range []string{"orders", "billing", "search"} {
		dir := f.project(name)
		writeFile(t, upFile(dir, ""), "")
		behave(t, dir, "suite", "", behaviour{Wait: "release"})
		dirs = append(dirs, dir)
	}
	orders, billing, search := dirs[0], dirs[1], dirs[2]
	a1 := f.queue("orders", orders, "")
	a2 := f.queue("orders", orders, "")
	b1 := f.queue("billing", billing, "")
	c1 := f.queue("search", search, "")
	release := func(dir string) {
		t.Helper()
		writeFile(t, filepath.Join(dir, "release"), "")
	}
	queued := func(runs ...history.Run) {
		t.Helper()
		time.Sleep(10 * f.cfg.Interval)
		for _, r := range runs {
			if got := f.run(r.ID); got.Status != history.Queued {
				t.Errorf("run %s is %s, want queued", r.ID, got.Status)
			}
		}
	}

	startAgent(t, f.cfg)

	waitCalls(t, orders, 1)
	waitCalls(t, billing, 1)
	queued(a2, c1)
	release(billing)
	f.waitStatus(b1.ID, history.Passed)
	waitCalls(t, search, 1)
	queued(a2)
	release(orders)
	f.waitStatus(a1.ID, history.Passed)
	f.waitStatus(a2.ID, history.Passed)
	release(search)
	f.waitStatus(c1.ID, history.Passed)

	ra1, ra2, rb1, rc1 := f.run(a1.ID), f.run(a2.ID), f.run(b1.ID),
		f.run(c1.ID)
	if ra1.StartedAt.After(rb1.StartedAt) ||
		rc1.StartedAt.Before(rb1.FinishedAt) ||
		ra2.StartedAt.Before(ra1.FinishedAt) {
		t.Errorf("started a1 %s, b1 %s (ended %s), c1 %s, a2 %s (a1 ended "+
			"%s)", ra1.StartedAt, rb1.StartedAt, rb1.FinishedAt,
			rc1.StartedAt, ra2.StartedAt, ra1.FinishedAt)
	}
}

// TestAgent_Cancel: a canceled run's child gets SIGTERM and ends it
// canceled; one that ignores SIGTERM gets SIGKILL after KillAfter, and the
// agent ends the run canceled; a run canceled during up runs no suite.
func TestAgent_Cancel(t *testing.T) {
	tests := []struct {
		name      string
		up, suite behaviour
		down      bool
		err       string
		cmds      []string
		slow      bool // SIGKILL after KillAfter
	}{
		{name: "SIGTERM", suite: behaviour{Hang: true}, err: "interrupted",
			cmds: []string{"suite"}},
		{name: "ignores SIGTERM",
			suite: behaviour{Hang: true, IgnoreTerm: true},
			err:   "canceled: stend suite ended (signal: killed)",
			cmds:  []string{"suite"}, slow: true},
		{name: "during up", down: true, up: behaviour{Hang: true},
			err:  "canceled: stend up exited with status 1",
			cmds: []string{"up"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			dir := f.project("orders")
			if !tt.down {
				writeFile(t, upFile(dir, ""), "")
			}
			behave(t, dir, "up", "", tt.up)
			behave(t, dir, "suite", "", tt.suite)
			r := f.queue("orders", dir, "")
			startAgent(t, f.cfg)
			cs := waitCalls(t, dir, 1)

			began := time.Now()
			if _, err := f.store.RequestCancel(t.Context(), r.ID); err != nil {
				t.Fatal(err)
			}
			end := f.waitEnd(r.ID)
			took := time.Since(began)

			if end.Status != history.Canceled || end.Error != tt.err {
				t.Errorf("run %s %q, want canceled %q", end.Status, end.Error,
					tt.err)
			}
			if tt.slow && took < f.cfg.KillAfter {
				t.Errorf("SIGKILL after %s, want %s", took, f.cfg.KillAfter)
			}
			if got := commands(calls(t, dir)); !slices.Equal(got, tt.cmds) {
				t.Errorf("commands %q, want %q", got, tt.cmds)
			}
			waitGone(t, "the child", cs[0].PID)
		})
	}
}

// TestAgent_Shutdown: when the agent stops, its runs end interrupted, and
// their children and what they started get SIGTERM, then SIGKILL when they
// ignore it.
func TestAgent_Shutdown(t *testing.T) {
	f := newFixture(t)
	orders, billing := f.project("orders"), f.project("billing")
	for _, dir := range []string{orders, billing} {
		writeFile(t, upFile(dir, ""), "")
	}
	behave(t, orders, "suite", "", behaviour{Hang: true, Grandchild: true})
	behave(t, billing, "suite", "", behaviour{Hang: true, IgnoreTerm: true})
	r1 := f.queue("orders", orders, "")
	r2 := f.queue("billing", billing, "")
	_, stop := startAgent(t, f.cfg)
	c1, c2 := waitCalls(t, orders, 1)[0], waitCalls(t, billing, 1)[0]
	var grand int
	waitFor(t, "the grandchild", func() bool {
		b, err := os.ReadFile(filepath.Join(orders, "grandchild"))
		grand, _ = strconv.Atoi(string(b))
		return err == nil && grand > 0
	})

	began := time.Now()
	stop()
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the agent stopped in %s", took)
	}

	for _, id := range []string{r1.ID, r2.ID} {
		r := f.run(id)
		if r.Status != history.Interrupted || r.Error != stoppedMsg ||
			r.PGID != 0 {
			t.Errorf("run %s: %s %q, pgid %d; want interrupted %q", id,
				r.Status, r.Error, r.PGID, stoppedMsg)
		}
	}
	for _, pid := range []int{c1.PID, c2.PID} {
		if alive(pid) {
			t.Errorf("the child %d runs after the agent stopped", pid)
		}
	}
	waitGone(t, "the grandchild", grand)
}

// TestAgent_Heartbeat: the agent beats the heartbeat of its runs; a run
// interrupted while the agent did not beat it has its child stopped.
func TestAgent_Heartbeat(t *testing.T) {
	f := newFixture(t)
	dir := f.project("orders")
	writeFile(t, upFile(dir, ""), "")
	behave(t, dir, "suite", "", behaviour{Hang: true})
	r := f.queue("orders", dir, "")
	a, _ := startAgent(t, f.cfg)
	c := waitCalls(t, dir, 1)[0]
	claimed := f.run(r.ID)
	waitFor(t, "a heartbeat", func() bool {
		return f.run(r.ID).AliveAt.After(claimed.AliveAt)
	})

	later := time.Now().Add(history.StaleAfter + time.Minute)
	s, err := history.Open(t.Context(), f.home,
		history.WithClock(func() time.Time { return later }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n, err := s.InterruptStale(t.Context()); err != nil || n != 1 {
		t.Fatalf("InterruptStale: %d, %v", n, err)
	}
	waitGone(t, "the child", c.PID)
	waitIdle(t, a)
	if end := f.run(r.ID); end.Status != history.Interrupted ||
		!strings.Contains(end.Error, "gave no heartbeat") {
		t.Errorf("run %s %q, want it interrupted as it was", end.Status,
			end.Error)
	}
}

// TestAgent_KilledAndRestarted: an agent killed with SIGKILL takes its
// child with it (Pdeathsig); what the child started is stopped by the next
// agent once the run has no heartbeat, and the run ends interrupted.
func TestAgent_KilledAndRestarted(t *testing.T) {
	f := newFixture(t)
	dir := f.project("orders")
	writeFile(t, upFile(dir, ""), "")
	behave(t, dir, "suite", "", behaviour{Hang: true, Grandchild: true})
	r := f.queue("orders", dir, "")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(baseEnv(), asVar+"=agent", "STEND_HOME="+f.home)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	child := waitCalls(t, dir, 1)[0]
	// The child and the grandchild are left when the test fails before the
	// agent stops them.
	t.Cleanup(func() {
		if ok, _ := ownsGroup(child.PGID, r); ok {
			_ = signalGroup(child.PGID, syscall.SIGKILL)
		}
	})
	var grand int
	waitFor(t, "the grandchild", func() bool {
		b, err := os.ReadFile(filepath.Join(dir, "grandchild"))
		grand, _ = strconv.Atoi(string(b))
		return err == nil && grand > 0
	})
	waitFor(t, "the group of the child on the run", func() bool {
		return f.run(r.ID).PGID == child.PGID
	})
	if got := f.run(r.ID); got.Status != history.Running ||
		got.PID != cmd.Process.Pid {
		t.Fatalf("run %s by %d, want running by the agent %d", got.Status,
			got.PID, cmd.Process.Pid)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	waitGone(t, "the child with its agent", child.PID)
	if !alive(grand) {
		t.Fatal("the grandchild ended with the agent: nothing left to stop")
	}

	later := time.Now().Add(history.StaleAfter + time.Second)
	s, err := history.Open(t.Context(), f.home,
		history.WithClock(func() time.Time { return later }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	startAgent(t, testConfig(s, f.drv))

	waitGone(t, "what the child started", grand)
	end := f.waitEnd(r.ID)
	want := fmt.Sprintf("its process (pid %d) gave no heartbeat for 60 s",
		cmd.Process.Pid)
	if end.Status != history.Interrupted || end.Error != want ||
		end.PGID != 0 {
		t.Errorf("run %s %q, pgid %d; want interrupted %q", end.Status,
			end.Error, end.PGID, want)
	}
	if t.Failed() {
		t.Logf("stderr of the agent:\n%s", stderr.String())
	}
}

// TestAgent_OtherGroups: the agent stops a process group left on a run
// only when it is still that run's: a group whose id is now another
// process's, or one of another run, is left alone, and forgotten.
func TestAgent_OtherGroups(t *testing.T) {
	f := newFixture(t)
	dir := f.project("orders")
	// orphan records a run of the copy name that an agent went away from
	// while its child ran in the group group(id).
	orphan := func(name string, group func(id string) int) string {
		t.Helper()
		ctx := t.Context()
		r := f.queue("orders", dir, name)
		if _, ok, err := f.store.Claim(ctx, 4242); err != nil || !ok {
			t.Fatalf("Claim: %t, %v", ok, err)
		}
		ok, err := f.store.SetGroup(ctx, r.ID, 4242, group(r.ID))
		if err != nil || !ok {
			t.Fatalf("SetGroup: %t, %v", ok, err)
		}
		_, err = f.store.FinishRun(ctx, r.ID, history.Interrupted, "gone")
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	var reused, other, own int
	r1 := orphan("a", func(string) int {
		reused = sleeper(t, true, nil)
		return reused
	})
	r2 := orphan("b", func(string) int {
		other = sleeper(t, true, []string{runVar + "=AAAAAAAAAAAAAAAA"})
		return other
	})
	r3 := orphan("c", func(id string) int {
		own = sleeper(t, true, []string{runVar + "=" + id})
		return own
	})

	startAgent(t, f.cfg)

	waitFor(t, "the groups forgotten", func() bool {
		return f.run(r1).PGID == 0 && f.run(r2).PGID == 0 &&
			f.run(r3).PGID == 0
	})
	waitGone(t, "the group of the run", own)
	if !alive(reused) || !alive(other) {
		t.Errorf("a group that is not the run's is stopped: %d %t, %d %t",
			reused, alive(reused), other, alive(other))
	}
}

// TestOwnsGroup: a process group is a run's when a process of it carries
// the mark of the run.
func TestOwnsGroup(t *testing.T) {
	r := history.Run{ID: "ABCDEFGHIJKLMNOP"}
	marked := sleeper(t, true, []string{runVar + "=" + r.ID})
	other := sleeper(t, true, []string{runVar + "=QRSTUVWXYZ234567"})
	plain := sleeper(t, true, nil)
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Skip(err)
	}
	for _, tt := range []struct {
		name string
		pgid int
		want bool
	}{
		{"marked", marked, true},
		{"another run", other, false},
		{"no mark", plain, false},
		{"gone", gone.Process.Pid, false},
	} {
		if got, err := ownsGroup(tt.pgid, r); err != nil || got != tt.want {
			t.Errorf("%s: %t, %v; want %t", tt.name, got, err, tt.want)
		}
	}
}

// TestLeaderRuns: elsewhere than on Linux a process group is a run's when
// its leader runs the command of a child of the run.
func TestLeaderRuns(t *testing.T) {
	r := history.Run{ID: "ABCDEFGHIJKLMNOP", Dir: "/src/my orders",
		Name: "b"}
	other := history.Run{ID: "QRSTUVWXYZ234567", Dir: "/src/my orders"}
	suite := sleeper(t, true, nil, suiteArgs(r)...)
	up := sleeper(t, true, nil, upArgs(r)...)
	otherRun := sleeper(t, true, nil, suiteArgs(other)...)
	member := sleeper(t, false, nil, suiteArgs(r)...)
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Skip(err)
	}
	for _, tt := range []struct {
		name string
		pgid int
		want bool
	}{
		{"suite", suite, true},
		{"up", up, true},
		{"another run", otherRun, false},
		{"not a leader", member, false},
		{"gone", gone.Process.Pid, false},
	} {
		if got, err := leaderRuns(tt.pgid, r); err != nil || got != tt.want {
			t.Errorf("%s: %t, %v; want %t", tt.name, got, err, tt.want)
		}
	}
}

// TestStatGroup: the process group of /proc/<pid>/stat, whatever the name
// of the command holds.
func TestStatGroup(t *testing.T) {
	for stat, want := range map[string]int{
		"1234 (stend) S 1 1234 1234 0 -1":     1234,
		"1234 (a) (b c) R 77 88 99 0 -1 4194": 88,
		"1234 (x) S 1":                        -1,
		"garbage":                             -1,
	} {
		g, ok := statGroup([]byte(stat))
		if !ok {
			g = -1
		}
		if g != want {
			t.Errorf("statGroup(%q) = %d, want %d", stat, g, want)
		}
	}
}

// TestChildEnv: the children get the environment of the agent without
// STEND_HISTORY and STEND_MANIFEST, with the home of the history and the
// mark of their run.
func TestChildEnv(t *testing.T) {
	base := []string{"PATH=/bin", "STEND_HISTORY=0", "STEND_MANIFEST=0",
		"STEND_HOME=rel", runVar + "=OLD", "STEND_SAFE_DIRS=*",
		"STEND_HISTORYX=1"}
	kept := slices.Clone(base)
	got := childEnv(base, "/home/u/.stend", "ABCDEFGHIJKLMNOP")
	want := []string{"PATH=/bin", "STEND_SAFE_DIRS=*", "STEND_HISTORYX=1",
		"STEND_HOME=/home/u/.stend", runVar + "=ABCDEFGHIJKLMNOP"}
	if !slices.Equal(got, want) {
		t.Errorf("childEnv\n%q\nwant\n%q", got, want)
	}
	if !slices.Equal(base, kept) {
		t.Errorf("childEnv changed its base: %q", base)
	}
}

// TestNew: a Config without a history, without workers or with a negative
// hold is refused; the defaults fill the rest.
func TestNew(t *testing.T) {
	f := newFixture(t)
	for _, tt := range []struct {
		change func(*Config)
		err    string
	}{
		{func(c *Config) { c.Store = nil }, "agent: no history"},
		{func(c *Config) { c.Workers = 0 }, "workers 0: want 1 or more"},
		{func(c *Config) { c.HoldOnFailure = -time.Minute },
			"hold on failure -1m0s: want 0 or more"},
	} {
		cfg := f.cfg
		tt.change(&cfg)
		if _, err := New(cfg); err == nil || err.Error() != tt.err {
			t.Errorf("New: %v, want %q", err, tt.err)
		}
	}
	a, err := New(Config{Store: f.store, Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	if a.cfg.Exe != exe || a.home != f.home ||
		a.cfg.KillAfter != 10*time.Second || a.cfg.Interval != time.Second ||
		a.cfg.BeatEvery != history.HeartbeatEvery || a.cfg.Driver == nil ||
		a.cfg.Now == nil || a.cfg.Logger == nil || a.cfg.Environ == nil {
		t.Errorf("defaults: home %q, %+v", a.home, a.cfg)
	}
	if a.Name() != "agent" {
		t.Errorf("Name() = %q", a.Name())
	}
}
