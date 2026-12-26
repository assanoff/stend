package cli

// The record of stend suite in the history of this machine
// (internal/history): every run leaves its row there, its results as they
// come and, once it ends, copies of its report and coverage report in its
// directory, runs/<id>/, whether a server runs or not.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/stand"
	"github.com/assanoff/stend/internal/version"
)

// gitTimeout bounds each git command that reads the state of the sources;
// a variable for the tests.
var gitTimeout = 5 * time.Second

// heartbeatEvery is how often a run of the CLI beats its heartbeat; a
// variable for the tests.
var heartbeatEvery = history.HeartbeatEvery

// recorder records a run of stend suite in the history. It is best effort:
// it prints nothing while it works, and the first error of the history
// turns it off with one warning; the run goes on with the same output and
// exit code. A nil recorder records nothing.
//
// start and done may be called by several goroutines, the copies of stend
// test --parallel: the history takes concurrent writes, and mu guards the
// state here. finish comes after all of them.
type recorder struct {
	store *history.Store
	id    string
	// project is the ID of the run's project; 0 for a run attached to.
	project int64
	// ctx is the context of the writes: it outlives a Ctrl-C, so that the
	// run still ends aborted.
	ctx  context.Context
	warn io.Writer
	// stopBeat stops the heartbeat; nil when another process keeps it.
	stopBeat func()

	mu sync.Mutex
	// ran tells whether a file of the run ended: the report is this run's.
	ran    bool
	err    error // the first error of the history: the recorder is off
	warned bool  // the warning of err is printed
}

// startRecord starts the record of a run of the target t in the history: a
// new run of the CLI, which this process executes and keeps alive. The only
// error is a stand of a manifest that already has a running run; any other
// problem is a warning on t.stderr, and the run goes on unrecorded (a nil
// recorder).
func startRecord(ctx context.Context, t *target) (*recorder, error) {
	off, err := historyOff()
	if err != nil {
		warnHistory(t.stderr, err)
		return nil, nil
	}
	if off {
		return nil, nil
	}
	r := &recorder{ctx: context.WithoutCancel(ctx), warn: t.stderr}
	err = r.create(ctx, t)
	if errors.Is(err, history.ErrConflict) {
		r.close()
		return nil, fmt.Errorf("%w; wait for it to end, or test a copy of "+
			"the stand with --name NAME", err)
	}
	if err != nil {
		if ctx.Err() == nil { // after a Ctrl-C the run stops: no warning
			r.fail(err)
		}
		r.close()
		return nil, nil
	}
	r.beat(os.Getpid())
	return r, nil
}

// create opens the history and records the project of t, its stand and a
// new running run of this process in it. A Ctrl-C (the end of ctx) stops
// what it reads before it writes: opening the history and the state of
// the sources.
func (r *recorder) create(ctx context.Context, t *target) error {
	home, err := t.home()
	if err != nil {
		return err
	}
	if r.store, err = history.Open(ctx, home); err != nil {
		return err
	}
	ref := t.project()
	p, err := r.store.EnsureProject(r.ctx, ref.Name, ref.Dir, ref.Manifest)
	if err != nil {
		return err
	}
	r.project = p.ID
	standID, copyName := "", ""
	if t.env != nil {
		standID, copyName = t.env.ID(), t.env.Name
		err := r.store.EnsureEnv(r.ctx, standID, p.ID, ref.Dir, copyName)
		if err != nil {
			return err
		}
	}
	rev, dirty := gitState(ctx, t.sources())
	run, err := r.store.CreateRun(r.ctx, history.NewRun{
		ProjectID:    p.ID,
		Dir:          ref.Dir,
		Stand:        standID,
		Name:         copyName,
		Trigger:      history.TriggerCLI,
		Revision:     rev,
		Dirty:        dirty,
		StendVersion: version.String(),
		PID:          os.Getpid(),
	})
	r.id = run.ID
	return err
}

// attachRecord attaches to the run id of the history, which the agent
// claimed and keeps alive: this process records into it, its warnings go
// to warn. A run that is not running, or a history that cannot be read,
// is an error, and the run stays as it is.
func attachRecord(ctx context.Context, id string,
	warn io.Writer) (*recorder, history.Run, error) {
	off, err := historyOff()
	if err == nil && off {
		err = fmt.Errorf("%s=%s turns the history off",
			manifest.HistoryVar, os.Getenv(manifest.HistoryVar))
	}
	if err != nil {
		return nil, history.Run{}, fmt.Errorf("--run %s: %w", id, err)
	}
	r := &recorder{ctx: context.WithoutCancel(ctx), warn: warn, id: id}
	run, err := r.open(id)
	if err != nil {
		r.close()
		return nil, history.Run{}, fmt.Errorf("--run %s: %w", id, err)
	}
	return r, run, nil
}

// open opens the history of stend's home and returns the running run id.
func (r *recorder) open(id string) (history.Run, error) {
	home, err := manifest.Home()
	if err != nil {
		return history.Run{}, err
	}
	if r.store, err = history.Open(r.ctx, home); err != nil {
		return history.Run{}, fmt.Errorf("history: %w", err)
	}
	run, err := r.store.Run(r.ctx, id)
	if err != nil {
		return history.Run{}, err
	}
	if run.Status != history.Running {
		return history.Run{}, fmt.Errorf("the run is %s, not running",
			run.Status)
	}
	return run, nil
}

// revision records the revision of the sources of the target t, and
// whether they have uncommitted changes, in the run r attached to: the
// agent queued it without them.
func (r *recorder) revision(t *target) {
	rev, dirty := gitState(r.ctx, t.sources())
	r.write(func() error {
		_, err := r.store.SetRevision(r.ctx, r.id, rev, dirty)
		return err
	})
}

// checkAttached returns an error when run, which --run names, is not a run
// of the target t: of another directory, or of another stand.
func checkAttached(run history.Run, t *target) error {
	dir := t.project().Dir
	if !environ.SameDir(run.Dir, dir) {
		return fmt.Errorf("--run %s: the run is of %s, not of %s", run.ID,
			run.Dir, dir)
	}
	standID := ""
	if t.env != nil {
		standID = t.env.ID()
	}
	if run.Stand != standID {
		return fmt.Errorf("--run %s: the run is on %s, not on %s", run.ID,
			standOf(run.Stand), standOf(standID))
	}
	return nil
}

// standOf names the stand id in a message.
func standOf(id string) string {
	if id == "" {
		return "no stand: the project is tested without .stend/stend.yaml"
	}
	return "the stand " + id
}

// historyOff tells whether STEND_HISTORY turns the history off; a value
// that is not a boolean is an error, and turns it off.
func historyOff() (bool, error) {
	v := os.Getenv(manifest.HistoryVar)
	if v == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		return true, fmt.Errorf("%s=%s: set 0 to turn the history off, "+
			"or 1", manifest.HistoryVar, v)
	}
	return !on, nil
}

// home returns stend's home directory, where the history is: that of the
// stands of the manifest, else $STEND_HOME or ~/.stend.
func (t *target) home() (string, error) {
	if t.s != nil {
		return t.s.Home, nil
	}
	return manifest.Home()
}

// project returns the project of the history that the target t is: the
// project of its manifest with the directory that holds .stend/, or
// without one the working directory, named after it.
func (t *target) project() stand.ProjectRef {
	if t.env == nil {
		return stand.NoManifest(t.root)
	}
	m := t.env.Manifest
	return stand.ProjectRef{Name: m.Project, Dir: m.Paths.Root,
		Manifest: true}
}

// sources returns the directory of the sources the target t tests, whose
// revision its runs record: those of its stand when they are elsewhere,
// else the project directory.
func (t *target) sources() string {
	if t.env != nil && t.env.Source != "" {
		return t.env.Source
	}
	return t.project().Dir
}

// gitState returns the revision of HEAD of the git repository of dir and
// whether its tracked files under dir have uncommitted changes: "" and
// false outside git, or when git does not answer within gitTimeout.
func gitState(ctx context.Context, dir string) (rev string, dirty bool) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	out, err := gitOutput(ctx, dir, "rev-parse", "--verify", "--quiet",
		"HEAD")
	if err != nil {
		return "", false
	}
	rev = strings.TrimSpace(out)
	out, err = gitOutput(ctx, dir, "--no-optional-locks", "status",
		"--porcelain", "--untracked-files=no", "--", ".")
	return rev, err == nil && strings.TrimSpace(out) != ""
}

// gitOutput returns the output of git with args in dir; what git writes on
// stderr is dropped.
func gitOutput(ctx context.Context, dir string,
	args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir},
		args...)...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return string(out), err
}

// runID returns the id of the run r records; a new one when r is nil.
func (r *recorder) runID() string {
	if r == nil {
		return hurl.NewRunID()
	}
	return r.id
}

// beat keeps the run alive while this process executes it: a heartbeat of
// the process pid every heartbeatEvery, until finish. A run that is no
// longer running stops it. An error of the history, of a heartbeat or of
// another write, does not: the run goes on, and without its heartbeat it
// would be marked interrupted, its stand free, while it still runs.
func (r *recorder) beat(pid int) {
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(heartbeatEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			ok, err := r.store.Beat(ctx, r.id, pid)
			if err != nil {
				if ctx.Err() == nil {
					r.fail(err)
				}
				continue
			}
			if !ok {
				return
			}
		}
	}()
	r.stopBeat = func() {
		cancel()
		<-done
	}
}

// start records the number of file runs the run has to go.
func (r *recorder) start(total int) {
	r.write(func() error {
		_, err := r.store.SetTotal(r.ctx, r.id, total)
		return err
	})
}

// done records how the run of file, relative to the project with slashes,
// went in the matrix variant.
func (r *recorder) done(file, variant string, o hurl.Outcome) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.ran = true
	r.mu.Unlock()
	r.write(func() error {
		_, err := r.store.AddResult(r.ctx, r.id, history.Result{
			File:      file,
			Variant:   variant,
			OK:        o.OK,
			TimeMS:    o.TimeMS,
			AssertsOK: o.AssertsOK,
			Asserts:   o.AssertsTotal,
		})
		return err
	})
}

// lastComplete returns the newest run of the project that ran its suites to
// the end, with its results, and false when there is none. A nil recorder
// has no history to read. An error leaves the recorder on.
func (r *recorder) lastComplete(ctx context.Context) (history.Run, bool,
	error) {
	if r == nil {
		return history.Run{}, false, nil
	}
	run, err := r.store.LastComplete(ctx, r.project)
	if errors.Is(err, history.ErrNotFound) {
		return history.Run{}, false, nil
	}
	return run, err == nil, err
}

// finish ends the run after the suites ended with err: passed for nil,
// failed for filesFailed, either of them with the error of the report for
// reportError, aborted with the error for any other. Before, it copies the
// report directory report ("": none) when a file of the run wrote to it, and
// the coverage report coverReport ("": none), into the run's directory. It
// closes the history.
//
// The end is written even when an error turned the recorder off: a copy
// that failed, or a write of a result or of the heartbeat. A run left
// running would look busy, then interrupted, its end lost.
func (r *recorder) finish(err error, report, coverReport string) {
	if r == nil {
		return
	}
	defer r.close()
	if report != "" && r.ran {
		r.write(func() error {
			return copyTree(report, r.runFile(history.ReportDir), skipInReport)
		})
	}
	if coverReport != "" {
		r.write(func() error {
			return copyTree(coverReport, r.runFile(history.CoverageDir), nil)
		})
	}
	status, msg := runStatus(err)
	if _, err := r.store.FinishRun(r.ctx, r.id, status, msg); err != nil {
		r.fail(err)
	}
	r.warnOnce()
}

// runStatus returns the final state of a run whose suites ended with err,
// and the error to record. A report that could not be saved does not change
// how the files went: the run passed or failed, with that error.
func runStatus(err error) (history.Status, string) {
	var failed filesFailed
	report, noReport := errors.AsType[*reportError](err)
	switch {
	case err == nil:
		return history.Passed, ""
	case noReport && report.failed > 0:
		return history.Failed, report.err.Error()
	case noReport:
		return history.Passed, report.err.Error()
	case errors.As(err, &failed):
		return history.Failed, ""
	}
	return history.Aborted, err.Error()
}

// runFile returns the path of the file name in the run's directory.
func (r *recorder) runFile(name string) string {
	return filepath.Join(r.store.RunDir(r.id), name)
}

// close stops the heartbeat and closes the history; then it prints the
// warning of an error not yet shown.
func (r *recorder) close() {
	if r.stopBeat != nil {
		r.stopBeat()
	}
	if r.store != nil {
		if err := r.store.Close(); err != nil {
			r.fail(err)
		}
	}
	r.warnOnce()
}

// write runs fn, a write of the history, unless the recorder is off; its
// error turns the recorder off with a warning.
func (r *recorder) write(fn func() error) {
	if r == nil {
		return
	}
	if r.failed() {
		r.warnOnce()
		return
	}
	if err := fn(); err != nil {
		r.fail(err)
		r.warnOnce()
	}
}

// fail turns the recorder off after the error err of the history; the
// heartbeat may call it.
func (r *recorder) fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		r.err = err
	}
}

// failed tells whether an error turned the recorder off.
func (r *recorder) failed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err != nil
}

// warnTo sends the warnings of the recorder to w from now on: those of a
// run attached before its target was found go where the target's output
// goes.
func (r *recorder) warnTo(w io.Writer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.warn = w
}

// warnOnce prints the warning of the error that turned the recorder off,
// once; nothing while the recorder records. Only the goroutines of the run
// call it, not the heartbeat, so that the warning comes between the lines
// of the run.
func (r *recorder) warnOnce() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil && !r.warned {
		r.warned = true
		warnHistory(r.warn, r.err)
	}
}

// warnHistory prints the warning of err, an error of the history, to w.
func warnHistory(w io.Writer, err error) {
	fmt.Fprintf(w, "[WARN] history: %s; the run goes on unrecorded\n", err)
}

// skipInReport tells whether the entry name at the top of a report
// directory is left out of the copy of the report: the coverage report,
// copied apart, and what copies of the report that were stopped left.
func skipInReport(name string) bool {
	return name == environ.CoverReport ||
		strings.HasPrefix(name, compose.CopyPrefix)
}

// copyTree copies the directories and regular files under src into dst,
// without the entries at the top of src that skip names (nil: none);
// symbolic links and other files are left out. A missing src copies
// nothing.
func copyTree(src, dst string, skip func(name string) bool) error {
	if real, err := filepath.EvalSymlinks(src); err == nil {
		src = real
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry,
		err error) error {
		if p == src && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		top := rel != "." && filepath.Dir(rel) == "."
		if top && skip != nil && skip(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case d.Type().IsRegular():
			return copyFile(p, target)
		}
		return nil
	})
}

// copyFile copies the regular file src to dst.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
