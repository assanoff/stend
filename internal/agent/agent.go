// Package agent executes the queue of the history (internal/history): it
// claims the queued runs and runs each as children of the stend binary in
// the project's directory, on the project's stand: stend up when the stand
// is not up, then stend suite --run <id> --report, which records into the
// run as any stend suite does. Runs of one stand go one after another,
// runs of different stands at the same time, up to a number of workers.
//
// The agent keeps the heartbeat of its runs for their whole life, stops a
// run whose cancel is requested, holds the stand of a failed run for a
// while, and stops what the children of an agent that went away left
// running (see child.go).
package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/assanoff/skit/worker"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/stand"
	"github.com/assanoff/stend/internal/version"
)

// Defaults of a Config.
const (
	defaultInterval  = time.Second
	defaultKillAfter = 10 * time.Second
)

// stopGrace bounds how long a child has to stop after SIGTERM when the
// agent stops: the server stops within its own bound.
const stopGrace = 5 * time.Second

// stoppedMsg is the error of a run that the agent stopped as it stopped.
const stoppedMsg = "stend server stopped during the run"

// Config is what an Agent is made of.
type Config struct {
	// Store is the history whose queue the agent executes; its home is
	// STEND_HOME of the children.
	Store *history.Store
	// Exe is the stend binary the children run; "" is this program.
	Exe string
	// Environ is the environment of the children, as the server got it,
	// and the one the manifests are expanded from; nil is the environment
	// of this process. STEND_HISTORY and STEND_MANIFEST are left out,
	// STEND_HOME is set to the home of Store.
	Environ []string
	// Driver tells whether a stand is up; nil is docker compose on this
	// machine.
	Driver environ.Driver
	// Workers is how many runs go at once, each on a stand of its own: 1
	// or more.
	Workers int
	// HoldOnFailure is how long a failed run holds its stand, so that the
	// agent runs nothing there; 0 holds none.
	HoldOnFailure time.Duration
	// KillAfter is how long a child has to stop after SIGTERM when its run
	// is canceled, before SIGKILL; 0 is 10 s.
	KillAfter time.Duration
	// Interval is how often the agent looks at the queue and at the cancel
	// requests of its runs; 0 is 1 s.
	Interval time.Duration
	// BeatEvery is how often it beats the heartbeat of its runs; 0 is
	// history.HeartbeatEvery.
	BeatEvery time.Duration
	// Now is the clock of the holds after a failure; nil is time.Now.
	Now func() time.Time
	// Logger receives the log of the agent; nil is slog.Default().
	Logger *slog.Logger
}

// Agent executes the queue of a history. It is a worker.Runnable: Start
// runs it until its context ends, Stop stops its runs.
type Agent struct {
	cfg    Config // with its defaults
	home   string // absolute: STEND_HOME of the children
	stands stand.Loader
	pid    int
	pool   *worker.Pool

	mu       sync.Mutex
	jobs     map[string]*job // the runs it executes, by id
	lastBeat time.Time       // the last heartbeat of its runs, wall clock
}

// New returns an Agent of cfg.
func New(cfg Config) (*Agent, error) {
	if cfg.Store == nil {
		return nil, errors.New("agent: no history")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	var err error
	if cfg.Exe == "" {
		if cfg.Exe, err = os.Executable(); err != nil {
			return nil, fmt.Errorf("agent: the stend binary: %w", err)
		}
	}
	if cfg.Environ == nil {
		cfg.Environ = os.Environ()
	}
	if cfg.Driver == nil {
		cfg.Driver = &compose.Driver{Version: version.String()}
	}
	cfg.KillAfter = positiveOr(cfg.KillAfter, defaultKillAfter)
	cfg.Interval = positiveOr(cfg.Interval, defaultInterval)
	cfg.BeatEvery = positiveOr(cfg.BeatEvery, history.HeartbeatEvery)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	home, err := filepath.Abs(cfg.Store.Home())
	if err != nil {
		return nil, err
	}
	return &Agent{
		cfg:  cfg,
		home: home,
		// The children expand the manifest from the environment they get.
		stands: stand.Loader{Environ: childEnv(cfg.Environ, home, ""),
			Home: home},
		pid:  os.Getpid(),
		pool: worker.NewPool(worker.PoolConfig{MaxConcurrent: cfg.Workers}),
		jobs: make(map[string]*job),
	}, nil
}

// Validate returns the error of a Config whose Workers or HoldOnFailure
// cannot be, as New returns it; the server checks its flags with it before
// it opens the history.
func (c Config) Validate() error {
	switch {
	case c.Workers < 1:
		return fmt.Errorf("workers %d: want 1 or more", c.Workers)
	case c.HoldOnFailure < 0:
		return fmt.Errorf("hold on failure %s: want 0 or more",
			c.HoldOnFailure)
	}
	return nil
}

// positiveOr returns d, or def when d is not above 0.
func positiveOr(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// Name names the agent among the parts of the server.
func (a *Agent) Name() string {
	return "agent"
}

// Start executes the queue until ctx ends: every Interval it beats the
// heartbeat of its runs, stops those whose cancel is requested, stops
// what the children of an agent that went away left, and claims runs
// while fewer than Workers go.
func (a *Agent) Start(ctx context.Context) error {
	a.cfg.Logger.InfoContext(ctx, "Agent executing the queue", "workers",
		a.cfg.Workers, "hold_on_failure", a.cfg.HoldOnFailure.String())
	return worker.NewLoop(a.cfg.Logger, worker.LoopConfig{
		Name:               "agent",
		Interval:           a.cfg.Interval,
		ImmediateFirstTick: true,
	}, a.tick).Start(ctx)
}

// Stop stops the runs of the agent and waits for them to end, as long as
// ctx lets it: each run ends interrupted, its child gets SIGTERM, and
// SIGKILL when it has not exited after a grace.
func (a *Agent) Stop(ctx context.Context) error {
	return a.pool.Shutdown(ctx)
}

// tick is one look of the agent at its runs and the queue.
func (a *Agent) tick(ctx context.Context) error {
	err := errors.Join(a.beat(ctx), a.cancels(ctx), a.reap(ctx),
		a.claim(ctx))
	if ctx.Err() != nil { // the agent stops
		return nil
	}
	return err
}

// beat beats the heartbeat of the runs of the agent once BeatEvery has
// passed since the last beat. A run that has ended without the agent,
// interrupted while the agent did not beat, has its child stopped.
func (a *Agent) beat(ctx context.Context) error {
	var errs []error
	for _, j := range a.due(time.Now()) {
		ok, err := a.cfg.Store.Beat(ctx, j.run.ID, a.pid)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok {
			errs = append(errs, a.checkInterrupted(ctx, j))
		}
	}
	return errors.Join(errs...)
}

// due returns the runs to beat at now, all of them once BeatEvery has
// passed since the last beat, and marks them beaten. The time is that of
// the wall clock, as the heartbeats are: the monotonic clock stands still
// while the machine sleeps, and after it wakes the runs would look stale
// to whoever sweeps first while the agent saw no beat due.
func (a *Agent) due(now time.Time) []*job {
	now = now.Round(0) // the wall clock only
	a.mu.Lock()
	defer a.mu.Unlock()
	if now.Sub(a.lastBeat) < a.cfg.BeatEvery && !now.Before(a.lastBeat) {
		return nil
	}
	a.lastBeat = now
	due := make([]*job, 0, len(a.jobs))
	for _, j := range a.jobs {
		due = append(due, j)
	}
	return due
}

// cancels stops the runs of the agent whose cancel is requested.
func (a *Agent) cancels(ctx context.Context) error {
	runs, err := a.cfg.Store.Runs(ctx, history.RunFilter{
		Status: history.Running})
	if err != nil {
		return err
	}
	for _, r := range runs {
		if j := a.job(r.ID); j != nil && r.CancelRequested {
			j.stop(a.cfg.KillAfter)
		}
	}
	return nil
}

// reap stops what the children of an agent that went away left running,
// the process groups recorded on its runs that are still theirs, then
// marks those runs interrupted.
func (a *Agent) reap(ctx context.Context) error {
	runs, err := a.cfg.Store.Orphans(ctx)
	if err != nil || len(runs) == 0 {
		return err
	}
	var errs []error
	for _, r := range runs {
		if a.job(r.ID) != nil {
			continue
		}
		owned, err := ownsGroup(r.PGID, r)
		if err != nil {
			errs = append(errs, fmt.Errorf("the process group %d of the "+
				"run %s: %w", r.PGID, r.ID, err))
			continue
		}
		if owned {
			a.cfg.Logger.InfoContext(ctx, "Stopping the children of a run "+
				"whose agent went away", "run", r.ID, "pgid", r.PGID)
			if err := signalGroup(r.PGID, syscall.SIGKILL); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		errs = append(errs, a.cfg.Store.ClearGroup(ctx, r.ID))
	}
	_, err = a.cfg.Store.InterruptStale(ctx, a.Running()...)
	return errors.Join(append(errs, err)...)
}

// claim claims queued runs while fewer than Workers go, each to a slot of
// the pool. The stands of the runs it still executes are not claimed,
// though their runs may have ended: a failed run holds its stand only once
// its child has exited.
func (a *Agent) claim(ctx context.Context) error {
	for a.count() < a.cfg.Workers && ctx.Err() == nil {
		r, ok, err := a.cfg.Store.Claim(ctx, a.pid, a.Running()...)
		if err != nil || !ok {
			return err
		}
		j := a.add(r)
		a.cfg.Logger.InfoContext(ctx, "Run claimed", "run", r.ID, "project",
			r.Project, "stand", r.Stand)
		// A slot is free: the job that left it is returning.
		_, err = a.pool.Submit(context.WithoutCancel(ctx),
			func(ctx context.Context) { a.execute(ctx, j) })
		if err != nil { // the agent stops: the run goes back to the queue
			a.forget(j)
			if err := a.cfg.Store.Unclaim(context.WithoutCancel(ctx), r.ID,
				a.pid); err != nil {
				a.cfg.Logger.ErrorContext(ctx, "Failed to put a run back "+
					"in the queue", "run", r.ID, "error", err)
			}
			return nil
		}
	}
	return nil
}

// count returns how many runs the agent executes.
func (a *Agent) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.jobs)
}

// Running returns the ids of the runs the agent executes: they are alive
// whatever their heartbeat, which a sweep of this process leaves them, and
// their stands are busy.
func (a *Agent) Running() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := make([]string, 0, len(a.jobs))
	for id := range a.jobs {
		ids = append(ids, id)
	}
	return ids
}

// job returns the run id the agent executes; nil for another run.
func (a *Agent) job(id string) *job {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.jobs[id]
}

// add records that the agent executes the claimed run r.
func (a *Agent) add(r history.Run) *job {
	a.mu.Lock()
	defer a.mu.Unlock()
	j := &job{run: r}
	a.jobs[r.ID] = j
	return j
}

// forget records that the agent no longer executes the run of j.
func (a *Agent) forget(j *job) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.jobs, j.run.ID)
}

// job is a run the agent executes.
type job struct {
	run history.Run

	mu    sync.Mutex
	child *child // the child that runs now; nil between children
	// stopped tells that the run stops: its cancel is requested, or it
	// was interrupted. No child starts any more.
	stopped bool
}

// stop stops the run of j: its child gets SIGTERM, and SIGKILL when it
// has not exited after grace; no other child starts.
func (j *job) stop(grace time.Duration) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.stopped = true
	if j.child != nil {
		j.child.stop(grace)
	}
}

// isStopped tells whether the run of j stops.
func (j *job) isStopped() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.stopped
}

// setChild makes c the child of j that runs now (nil: none); a child of a
// run that stops is stopped at once.
func (j *job) setChild(c *child, grace time.Duration) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.child = c
	if c != nil && j.stopped {
		c.stop(grace)
	}
}

// execute executes the claimed run of j until it ends, or until ctx ends
// as the agent stops: then it ends interrupted.
func (a *Agent) execute(ctx context.Context, j *job) {
	defer a.forget(j)
	r := j.run
	out, err := a.cfg.Store.OpenLog(r.ID)
	if err != nil {
		a.finish(ctx, r.ID, history.Aborted, "history: "+err.Error())
	} else {
		a.steps(ctx, j, out)
		_ = out.Close()
	}
	a.ended(ctx, r)
}

// steps runs the children of the run of j, their output on out: stend up
// when its stand is not up, then stend suite. A run that cannot go on is
// ended where it stops.
func (a *Agent) steps(ctx context.Context, j *job, out *os.File) {
	r := j.run
	up, err := a.needsUp(ctx, r)
	if err != nil {
		a.abort(ctx, r, out, err)
		return
	}
	if up && !a.step(ctx, j, out, "up", upArgs(r)) {
		return
	}
	a.step(ctx, j, out, "suite", suiteArgs(r))
}

// needsUp tells whether the stand of the run r is to be brought up before
// its suites: when it is not up, or its sidecar or application does not
// run. An error is a run that cannot go on: a project without a manifest
// now, a manifest that does not load or names another stand, a stand of
// another checkout, Docker that does not answer.
func (a *Agent) needsUp(ctx context.Context, r history.Run) (bool, error) {
	_, err := os.Stat(manifestOf(r.Dir))
	if errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("%s has no .stend/stend.yaml now: the "+
			"agent runs the suites of a project on the stand its manifest "+
			"describes", r.Dir)
	}
	if err != nil {
		return false, err
	}
	env, err := a.stands.Open(r.Dir, r.Name)
	if err != nil {
		return false, err
	}
	if env.ID() != r.Stand {
		return false, fmt.Errorf("the manifest of %s names the stand %s "+
			"now, not %s", r.Dir, env.ID(), r.Stand)
	}
	services, err := stand.LiveServices(ctx, a.cfg.Driver, env)
	if errors.Is(err, stand.ErrNotUp) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	m := env.Manifest
	for _, name := range []string{m.Stend.Service, m.App.Service} {
		// Its only error: the service has no container or does not run.
		if _, err := stand.RunningService(env, services, name); err != nil {
			return true, nil
		}
	}
	return false, nil
}

// step runs the child name of the run of j with args, its output on out,
// and tells whether the run goes on after it: only after an up that went
// well. A child that exits while the run is still running ends it
// aborted, or canceled when its cancel was requested.
func (a *Agent) step(ctx context.Context, j *job, out *os.File, name string,
	args []string) bool {
	r := j.run
	switch {
	case ctx.Err() != nil:
		a.finish(ctx, r.ID, history.Interrupted, stoppedMsg)
		return false
	case j.isStopped():
		a.finish(ctx, r.ID, history.Canceled, "canceled before stend "+name)
		return false
	}
	ps, err := a.runChild(ctx, j, out, name, args)
	if err != nil {
		a.abort(ctx, r, out, fmt.Errorf("stend %s: %w", name, err))
		return false
	}
	if ctx.Err() != nil { // the run ended interrupted as the agent stops
		return false
	}
	cur, err := a.cfg.Store.Run(context.WithoutCancel(ctx), r.ID)
	if err != nil {
		a.cfg.Logger.ErrorContext(ctx, "Failed to read a run", "run", r.ID,
			"error", err)
		return false
	}
	switch {
	case cur.Status != history.Running: // the child ended it
		return false
	case j.isStopped():
		a.finish(ctx, r.ID, history.Canceled, fmt.Sprintf("canceled: stend "+
			"%s %s", name, exitText(ps)))
		return false
	case name == "up" && ps.Success():
		return true
	}
	msg := fmt.Sprintf("%s %s before the end of the run; see %s", name,
		exitText(ps), history.LogFile)
	note(out, "%s", msg)
	a.finish(ctx, r.ID, history.Aborted, msg)
	return false
}

// runChild runs the child name of the run of j with args until it exits,
// its output on out, and returns how it ended. Its process group is
// recorded on the run while it runs. When ctx ends, as the agent stops,
// the run ends interrupted and the child is stopped.
func (a *Agent) runChild(ctx context.Context, j *job, out *os.File,
	name string, args []string) (*os.ProcessState, error) {
	defer lockThread()()
	r := j.run
	note(out, "%s", joinArgs(args))
	c, err := startChild(a.cfg.Exe, args, childEnv(a.cfg.Environ, a.home, r.ID),
		out)
	if err != nil {
		return nil, err
	}
	j.setChild(c, a.cfg.KillAfter)
	defer j.setChild(nil, 0)
	wctx := context.WithoutCancel(ctx)
	ok, err := a.cfg.Store.SetGroup(wctx, r.ID, a.pid, c.pgid())
	if err == nil && !ok {
		err = a.checkInterrupted(wctx, j)
	}
	if err != nil {
		a.cfg.Logger.ErrorContext(ctx, "Failed to record the process group "+
			"of a child", "run", r.ID, "error", err)
	}
	select {
	case <-c.exited:
	case <-ctx.Done():
		a.finish(ctx, r.ID, history.Interrupted, stoppedMsg)
		c.stop(min(a.cfg.KillAfter, stopGrace))
		<-c.exited
	}
	if err := a.cfg.Store.ClearGroup(wctx, r.ID); err != nil {
		a.cfg.Logger.ErrorContext(ctx, "Failed to forget the process group "+
			"of a child", "run", r.ID, "error", err)
	}
	note(out, "stend %s %s", name, exitText(c.state()))
	return c.state(), nil
}

// abort ends the run r aborted with err, which it writes to out too; when
// ctx has ended, as the agent stops, the run ends interrupted instead.
func (a *Agent) abort(ctx context.Context, r history.Run, out io.Writer,
	err error) {
	if ctx.Err() != nil {
		a.finish(ctx, r.ID, history.Interrupted, stoppedMsg)
		return
	}
	note(out, "%s", err)
	a.finish(ctx, r.ID, history.Aborted, err.Error())
}

// checkInterrupted stops the child of j when its run was interrupted: the
// agent did not beat its heartbeat for StaleAfter, and the stand may go to
// another run.
func (a *Agent) checkInterrupted(ctx context.Context, j *job) error {
	r, err := a.cfg.Store.Run(ctx, j.run.ID)
	if err != nil {
		return err
	}
	if r.Status == history.Interrupted {
		a.cfg.Logger.WarnContext(ctx, "Run of the agent interrupted, its "+
			"child is stopped", "run", r.ID, "error", r.Error)
		j.stop(a.cfg.KillAfter)
	}
	return nil
}

// ended logs how the run r ended, and holds its stand when it failed.
func (a *Agent) ended(ctx context.Context, r history.Run) {
	ctx = context.WithoutCancel(ctx)
	end, err := a.cfg.Store.Run(ctx, r.ID)
	if err != nil {
		a.cfg.Logger.ErrorContext(ctx, "Failed to read the end of a run",
			"run", r.ID, "error", err)
		return
	}
	a.cfg.Logger.InfoContext(ctx, "Run ended", "run", r.ID, "status",
		end.Status, "error", end.Error)
	if end.Status != history.Failed || a.cfg.HoldOnFailure == 0 {
		return
	}
	until := a.cfg.Now().Add(a.cfg.HoldOnFailure)
	if err := a.cfg.Store.Hold(ctx, r.Stand, until, r.ID); err != nil {
		a.cfg.Logger.ErrorContext(ctx, "Failed to hold the stand of a failed "+
			"run", "run", r.ID, "stand", r.Stand, "error", err)
	}
}

// finish ends the run id with status and msg, unless it has ended; it
// writes also after ctx ended, as the agent stops.
func (a *Agent) finish(ctx context.Context, id string,
	status history.Status, msg string) {
	_, err := a.cfg.Store.FinishRun(context.WithoutCancel(ctx), id, status, msg)
	if err != nil {
		a.cfg.Logger.ErrorContext(ctx, "Failed to end a run", "run", id,
			"error", err)
	}
}

// note writes a line of the agent to the log of a run.
func note(out io.Writer, format string, args ...any) {
	fmt.Fprintf(out, "[AGENT] "+format+"\n", args...)
}

// lockThread keeps the goroutine that starts a child on its thread until
// the child has exited: Linux sends Pdeathsig when the thread that started
// a child ends, not the process. It returns the unlock.
func lockThread() func() {
	runtime.LockOSThread()
	return runtime.UnlockOSThread
}

// manifestOf returns the path of .stend/stend.yaml in the project
// directory dir.
func manifestOf(dir string) string {
	return manifest.Paths{Root: dir}.Manifest()
}

// joinArgs returns args as a command line of stend, for the log.
func joinArgs(args []string) string {
	return "stend " + strings.Join(args, " ")
}
