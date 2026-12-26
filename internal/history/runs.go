package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/assanoff/skit/dbx"

	"github.com/assanoff/stend/internal/hurl"
)

// The heartbeat of a run: the process that executes it calls Beat every
// HeartbeatEvery; a running run whose heartbeat is older than StaleAfter
// has lost its process and is marked Interrupted by whoever notices first
// (InterruptStale, and Claim, CreateRun and RequestCancel before they look
// at the running runs).
const (
	HeartbeatEvery = 10 * time.Second
	StaleAfter     = 60 * time.Second
)

// Status is the state of a run.
type Status string

// The states of a run: queued until the agent claims it, running while a
// process executes it, then one of the final states.
const (
	Queued      Status = "queued"      // waits for the agent
	Running     Status = "running"     // a process executes it
	Passed      Status = "passed"      // every file run passed
	Failed      Status = "failed"      // a file run failed
	Aborted     Status = "aborted"     // an error stopped it before its end
	Canceled    Status = "canceled"    // a person canceled it
	Interrupted Status = "interrupted" // its process went away
)

// Final tells whether s is the state of a run that has ended.
func (s Status) Final() bool {
	switch s {
	case Passed, Failed, Aborted, Canceled, Interrupted:
		return true
	}
	return false
}

// Trigger is what made a run.
type Trigger string

// The triggers of a run. A run of the CLI is executed by the stend suite
// that made it; the others are queued for the agent.
const (
	TriggerCLI   Trigger = "cli"   // stend suite in a terminal
	TriggerRerun Trigger = "rerun" // stend rerun
	TriggerUI    Trigger = "ui"    // a button of the server's pages
)

// valid tells whether t is one of the triggers.
func (t Trigger) valid() bool {
	return t == TriggerCLI || t == TriggerRerun || t == TriggerUI
}

// Run is a run of the suites of a project.
type Run struct {
	ID        string // [A-Z2-7]{16}, as hurl.NewRunID makes it
	ProjectID int64
	Project   string // name of the project
	Dir       string // absolute project directory the run came from
	// Stand is the environ ID of the stand it runs on: stend-<project>
	// [_<name>]; "" for a project without a manifest.
	Stand        string
	Name         string // copy name; "" for the default stand
	Status       Status
	Trigger      Trigger
	RerunOf      string // id of the run it repeats; "" for none
	Revision     string // git HEAD of the sources; "" outside git
	Dirty        bool   // the sources had uncommitted changes
	StendVersion string
	Total        int // file runs to go: files x matrix variants
	Passed       int // file runs that passed
	Failed       int // file runs that failed
	// PID is the process that executes the run: stend suite for a run of
	// the CLI, the agent for the others; 0 while queued.
	PID int
	// PGID is the process group of the agent's children; 0 when none.
	PGID    int
	AliveAt time.Time // the last heartbeat; zero while queued
	// CancelRequested is set by RequestCancel: the agent stops the run,
	// and it ends Canceled.
	CancelRequested bool
	Error           string // the error it ended with; "" for none
	CreatedAt       time.Time
	StartedAt       time.Time // zero while queued
	FinishedAt      time.Time // zero until it ends
	UpdatedAt       time.Time // the time of its latest write
	Results         []Result  // in order; only Store.Run fills them
}

// Agent tells whether the agent executes r: a run that was queued, not
// made by stend suite in a terminal.
func (r Run) Agent() bool {
	return r.Trigger != TriggerCLI
}

// Result is the result of one file run of a run: a file of a suite, in one
// matrix variant.
type Result struct {
	Seq int // order in the run, from 1; set by AddResult
	// File is the path of the file in the project, with slashes:
	// tests/<suite>/<file>.hurl.
	File string
	// TestID is the id of the test across runs; set by AddResult (see
	// TestID).
	TestID    string
	Variant   string // the matrix variant: locale=de, region=eu
	OK        bool
	TimeMS    int
	AssertsOK int // asserts that passed
	Asserts   int // asserts in all
}

// NewRun is what CreateRun records of a new run.
type NewRun struct {
	ProjectID int64
	Dir       string // absolute project directory
	// Stand is the environ ID of its stand; "" without a manifest. A queued
	// run needs one.
	Stand        string
	Name         string // copy name; "" for the default stand
	Trigger      Trigger
	RerunOf      string // id of the run it repeats; "" for none
	Revision     string
	Dirty        bool
	StendVersion string
	// PID is the process that executes the run, which starts running: a
	// run of TriggerCLI needs one. 0 queues the run for the agent, as a
	// run of the other triggers must be.
	PID int
}

// validate returns ErrInvalid when the run n cannot be recorded.
func (n NewRun) validate() error {
	switch {
	case n.Dir == "":
		return errorf(ErrInvalid, "a run needs a directory")
	case !n.Trigger.valid():
		return errorf(ErrInvalid, "a run has no trigger %q", n.Trigger)
	case n.PID < 0:
		return errorf(ErrInvalid, "a run has no pid %d", n.PID)
	case n.Trigger == TriggerCLI && n.PID == 0:
		return errorf(ErrInvalid, "a run of the CLI needs its pid")
	case n.Trigger != TriggerCLI && n.PID != 0:
		return errorf(ErrInvalid, "a run of %s is queued: it has no pid",
			n.Trigger)
	case n.PID == 0 && n.Stand == "":
		return errorf(ErrInvalid, "a queued run needs a stand")
	}
	return nil
}

// RunFilter selects the runs of Runs; its zero value selects all.
type RunFilter struct {
	Project string // name of the project; "" for all
	Stand   string // environ ID of the stand; "" for all
	Status  Status // "" for all
	Limit   int    // the newest Limit runs; 0 for all
}

// Cursor is where Changed goes on from: the time of the latest write it
// returned, of runs and of environments. The zero Cursor starts from the
// beginning.
type Cursor struct {
	Runs time.Time
	Envs time.Time
}

// Changes are the runs and environments written since a Cursor.
type Changes struct {
	Runs []Run // without results, by the time of their latest write
	Envs []Env // by the time of their latest write
	Next Cursor
}

// runRow is a row of runs, with the name of its project.
type runRow struct {
	ID           string  `db:"id"`
	ProjectID    int64   `db:"project_id"`
	Project      string  `db:"project"`
	Dir          string  `db:"dir"`
	Stand        string  `db:"stand"`
	Name         string  `db:"name"`
	Status       string  `db:"status"`
	Trigger      string  `db:"trigger"`
	RerunOf      *string `db:"rerun_of"`
	Revision     string  `db:"revision"`
	Dirty        bool    `db:"dirty"`
	StendVersion string  `db:"stend_version"`
	Total        int     `db:"total"`
	Passed       int     `db:"passed"`
	Failed       int     `db:"failed"`
	PID          *int64  `db:"pid"`
	PGID         *int64  `db:"pgid"`
	AliveAt      *int64  `db:"alive_at"`
	Cancel       bool    `db:"cancel"`
	Error        string  `db:"error"`
	CreatedAt    int64   `db:"created_at"`
	StartedAt    *int64  `db:"started_at"`
	FinishedAt   *int64  `db:"finished_at"`
	UpdatedAt    int64   `db:"updated_at"`
}

// runColumns are the columns of a runRow, selected from runs.
const runColumns = `id, project_id,
(SELECT p.name FROM projects p WHERE p.id = runs.project_id) AS project,
dir, stand, name, status, trigger, rerun_of, revision, dirty,
stend_version, total, passed, failed, pid, pgid, alive_at, cancel, error,
created_at, started_at, finished_at, updated_at`

// run returns the Run of r.
func (r runRow) run() Run {
	return Run{
		ID:              r.ID,
		ProjectID:       r.ProjectID,
		Project:         r.Project,
		Dir:             r.Dir,
		Stand:           r.Stand,
		Name:            r.Name,
		Status:          Status(r.Status),
		Trigger:         Trigger(r.Trigger),
		RerunOf:         deref(r.RerunOf),
		Revision:        r.Revision,
		Dirty:           r.Dirty,
		StendVersion:    r.StendVersion,
		Total:           r.Total,
		Passed:          r.Passed,
		Failed:          r.Failed,
		PID:             int(deref(r.PID)),
		PGID:            int(deref(r.PGID)),
		AliveAt:         fromNullMillis(r.AliveAt),
		CancelRequested: r.Cancel,
		Error:           r.Error,
		CreatedAt:       fromMillis(r.CreatedAt),
		StartedAt:       fromNullMillis(r.StartedAt),
		FinishedAt:      fromNullMillis(r.FinishedAt),
		UpdatedAt:       fromMillis(r.UpdatedAt),
	}
}

// resultRow is a row of results.
type resultRow struct {
	Seq       int    `db:"seq"`
	File      string `db:"file"`
	TestID    string `db:"test_id"`
	Variant   string `db:"variant"`
	OK        bool   `db:"ok"`
	TimeMS    int    `db:"time_ms"`
	AssertsOK int    `db:"asserts_ok"`
	Asserts   int    `db:"asserts"`
}

// CreateRun records a new run with a new id: running, executed by n.PID,
// or queued for the agent when n.PID is 0. A running run on a stand that
// already has a live run is refused (ErrConflict, naming that run); a
// project the history does not know is ErrNotFound.
func (s *Store) CreateRun(ctx context.Context, n NewRun) (Run, error) {
	if err := n.validate(); err != nil {
		return Run{}, err
	}
	id := hurl.NewRunID()
	var r Run
	err := s.write(ctx, func(tx *dbx.Tx, now int64) error {
		_, err := dbx.NamedQueryOne[int64](ctx, tx,
			`SELECT id FROM projects WHERE id = :id`,
			map[string]any{"id": n.ProjectID})
		if errors.Is(err, dbx.ErrDBNotFound) {
			return errorf(ErrNotFound, "no project with id %d", n.ProjectID)
		}
		if err != nil {
			return err
		}
		if n.PID > 0 {
			if err := standFree(ctx, tx, n.Stand, now); err != nil {
				return err
			}
		}
		if err := insertRun(ctx, tx, id, n, now); err != nil {
			return err
		}
		r, err = runByID(ctx, tx, id)
		return err
	})
	return r, err
}

// insertRun inserts the run n with id at now: running by n.PID, or queued
// when n.PID is 0.
func insertRun(ctx context.Context, tx *dbx.Tx, id string, n NewRun,
	now int64) error {
	arg := map[string]any{
		"id": id, "project_id": n.ProjectID, "dir": n.Dir,
		"stand": n.Stand, "name": n.Name, "status": Queued,
		"trigger": n.Trigger, "rerun_of": nullString(n.RerunOf),
		"revision": n.Revision, "dirty": n.Dirty,
		"stend_version": n.StendVersion, "pid": nil, "started": nil,
		"now": now,
	}
	if n.PID > 0 {
		arg["status"], arg["pid"], arg["started"] = Running, n.PID, now
	}
	return dbx.NamedExec(ctx, tx, `INSERT INTO runs (id, project_id, dir,
stand, name, status, trigger, rerun_of, revision, dirty, stend_version, pid,
alive_at, created_at, started_at, updated_at) VALUES (:id, :project_id,
:dir, :stand, :name, :status, :trigger, :rerun_of, :revision, :dirty,
:stend_version, :pid, :started, :now, :started, :now)`, arg)
}

// Rerun queues a new run for the agent that repeats the run id: the same
// project, directory, stand and copy, made by t, TriggerRerun or
// TriggerUI, with stendVersion, the version of stend that queues it. In
// the same transaction it brings the project back when `stend project rm`
// hid it, and ends the hold a failed run left on the stand; a person's
// hold stays. A run without a stand, of a project tested without
// .stend/stend.yaml, is refused (ErrInvalid): the agent has no stand to
// run it on.
func (s *Store) Rerun(ctx context.Context, id string, t Trigger,
	stendVersion string) (Run, error) {
	if t == TriggerCLI || !t.valid() {
		return Run{}, errorf(ErrInvalid, "a rerun is queued for the "+
			"agent: it cannot be made by %q", t)
	}
	newID := hurl.NewRunID()
	var r Run
	err := s.write(ctx, func(tx *dbx.Tx, now int64) error {
		cur, err := runByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.Stand == "" {
			return errorf(ErrInvalid, "run %s tested %s without "+
				".stend/stend.yaml: only a run of a stand can be rerun; run "+
				"stend suite in that directory", id, cur.Dir)
		}
		err = dbx.NamedExec(ctx, tx, `UPDATE projects SET removed_at = NULL
WHERE id = :project_id AND removed_at IS NOT NULL`,
			map[string]any{"project_id": cur.ProjectID})
		if err != nil {
			return err
		}
		_, err = releaseHold(ctx, tx, `held_by <> :user`, map[string]any{
			"id": cur.Stand, "user": ByUser, "now": now})
		if err != nil {
			return err
		}
		err = insertRun(ctx, tx, newID, NewRun{
			ProjectID:    cur.ProjectID,
			Dir:          cur.Dir,
			Stand:        cur.Stand,
			Name:         cur.Name,
			Trigger:      t,
			RerunOf:      id,
			StendVersion: stendVersion,
		}, now)
		if err != nil {
			return err
		}
		r, err = runByID(ctx, tx, newID)
		return err
	})
	return r, err
}

// standFree returns ErrConflict when stand, a stand of a project with a
// manifest, has a running run; runs that lost their process are marked
// interrupted first. Runs without a stand never conflict.
func standFree(ctx context.Context, tx *dbx.Tx, stand string,
	now int64) error {
	if stand == "" {
		return nil
	}
	if _, err := interruptStale(ctx, tx, now, nil); err != nil {
		return err
	}
	r, err := dbx.NamedQueryOne[runRow](ctx, tx, `SELECT `+runColumns+`
FROM runs WHERE stand = :stand AND status = 'running'
ORDER BY created_at, rowid LIMIT 1`, map[string]any{"stand": stand})
	if errors.Is(err, dbx.ErrDBNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return errorf(ErrConflict, "stand %s is busy: run %s is running on it "+
		"(pid %d)", stand, r.ID, deref(r.PID))
}

// SetTotal records the number of file runs the running run id has to go,
// once it knows them. It tells whether it did: false when the run is not
// running.
func (s *Store) SetTotal(ctx context.Context, id string,
	total int) (bool, error) {
	if total < 0 {
		return false, errorf(ErrInvalid, "a run has no total %d", total)
	}
	return s.updateRunning(ctx, `UPDATE runs
SET total = :total, updated_at = :now
WHERE id = :id AND status = 'running'`, map[string]any{
		"id": id, "total": total})
}

// AddResult records the result of the next file run of the running run id
// and counts it as passed or failed; the store sets its Seq and TestID. It
// tells whether it did: false when the run is not running, and then
// nothing changes.
func (s *Store) AddResult(ctx context.Context, id string,
	res Result) (bool, error) {
	if res.File == "" {
		return false, errorf(ErrInvalid, "a result needs its file")
	}
	pass, fail := 0, 1
	if res.OK {
		pass, fail = 1, 0
	}
	arg := map[string]any{
		"id": id, "file": res.File, "test_id": TestID(res.File, res.Variant),
		"variant": res.Variant, "ok": pass, "time_ms": res.TimeMS,
		"asserts_ok": res.AssertsOK, "asserts": res.Asserts,
		"pass": pass, "fail": fail,
	}
	var added bool
	err := s.write(ctx, func(tx *dbx.Tx, now int64) error {
		arg["now"] = now
		n, err := dbx.NamedExecRowsAffected(ctx, tx, `UPDATE runs
SET passed = passed + :pass, failed = failed + :fail, updated_at = :now
WHERE id = :id AND status = 'running'`, arg)
		if added = n > 0; err != nil || !added {
			return err
		}
		return dbx.NamedExec(ctx, tx, `INSERT INTO results (run_id, seq, file,
test_id, variant, ok, time_ms, asserts_ok, asserts) VALUES (:id,
(SELECT COALESCE(MAX(seq), 0) + 1 FROM results WHERE run_id = :id), :file,
:test_id, :variant, :ok, :time_ms, :asserts_ok, :asserts)`, arg)
	})
	return added, err
}

// Beat refreshes the heartbeat of the running run id that the process pid
// executes. It tells whether it did: false when the run is no longer
// running, or not by pid. A heartbeat is no change of what the run shows:
// it leaves the time of its latest write.
func (s *Store) Beat(ctx context.Context, id string, pid int) (bool, error) {
	return s.updateRunning(ctx, `UPDATE runs SET alive_at = :now
WHERE id = :id AND status = 'running' AND pid = :pid`, map[string]any{
		"id": id, "pid": pid})
}

// SetRevision records the revision of the sources of the running run id
// and whether they had uncommitted changes: a run of the agent learns them
// when its suites start, not when it is queued. It tells whether it did:
// false when the run is not running.
func (s *Store) SetRevision(ctx context.Context, id, rev string,
	dirty bool) (bool, error) {
	return s.updateRunning(ctx, `UPDATE runs
SET revision = :revision, dirty = :dirty, updated_at = :now
WHERE id = :id AND status = 'running'`, map[string]any{
		"id": id, "revision": rev, "dirty": dirty})
}

// SetGroup records pgid, the process group of the child that the agent,
// the process pid, runs for the running run id: an agent that starts after
// this one went away stops what is left of the group (see Orphans). It
// tells whether it did: false when the run is no longer running by pid. A
// process group is no change of what the run shows: it leaves the time of
// its latest write.
func (s *Store) SetGroup(ctx context.Context, id string, pid,
	pgid int) (bool, error) {
	if pgid <= 0 {
		return false, errorf(ErrInvalid, "a run has no process group %d",
			pgid)
	}
	return s.updateRunning(ctx, `UPDATE runs SET pgid = :pgid
WHERE id = :id AND status = 'running' AND pid = :pid`, map[string]any{
		"id": id, "pid": pid, "pgid": pgid})
}

// ClearGroup forgets the process group of the run id, in whatever state the
// run is: its child has exited, or what was left of it is stopped.
func (s *Store) ClearGroup(ctx context.Context, id string) error {
	return s.write(ctx, func(tx *dbx.Tx, _ int64) error {
		return dbx.NamedExec(ctx, tx, `UPDATE runs SET pgid = NULL
WHERE id = :id AND pgid IS NOT NULL`, map[string]any{"id": id})
	})
}

// Orphans returns the runs whose agent went away while a child of it ran:
// those that still have the process group of the child recorded and are
// interrupted, or running without a heartbeat for StaleAfter. What is left
// of the group may still run; the agent stops it when the group is still
// that of the run, and forgets it with ClearGroup.
func (s *Store) Orphans(ctx context.Context) ([]Run, error) {
	arg, err := staleArgs(millis(s.now()), nil)
	if err != nil {
		return nil, err
	}
	return queryRuns(ctx, s.db, `SELECT `+runColumns+` FROM runs
WHERE pgid IS NOT NULL AND (status = 'interrupted' OR (`+staleRuns+`))
ORDER BY created_at, rowid`, arg)
}

// FinishRun ends the running run id with status, a final one, and the
// error that ended it ("" for none); a run whose cancel was requested ends
// Canceled instead. It tells whether it ended the run: false when the run
// was no longer running, and then nothing changes.
func (s *Store) FinishRun(ctx context.Context, id string, status Status,
	msg string) (bool, error) {
	if !status.Final() {
		return false, errorf(ErrInvalid, "a run cannot end %s", status)
	}
	return s.updateRunning(ctx, `UPDATE runs
SET status = CASE cancel WHEN 1 THEN 'canceled' ELSE :status END,
  error = :error, finished_at = :now, updated_at = :now
WHERE id = :id AND status = 'running'`, map[string]any{
		"id": id, "status": status, "error": msg})
}

// updateRunning runs the update q of a running run with arg and the time
// of the store, and tells whether it changed a row.
func (s *Store) updateRunning(ctx context.Context, q string,
	arg map[string]any) (bool, error) {
	var changed bool
	err := s.write(ctx, func(tx *dbx.Tx, now int64) error {
		arg["now"] = now
		n, err := dbx.NamedExecRowsAffected(ctx, tx, q, arg)
		changed = n > 0
		return err
	})
	return changed, err
}

// RequestCancel cancels the run id: a queued run is canceled at once; a
// running run of the agent gets its cancel requested, and the agent stops
// it. A running run of the CLI is refused with its pid (ErrConflict), as is
// a run that has ended. It returns the run as the request left it.
func (s *Store) RequestCancel(ctx context.Context, id string) (Run, error) {
	var r Run
	err := s.write(ctx, func(tx *dbx.Tx, now int64) error {
		if _, err := interruptStale(ctx, tx, now, nil); err != nil {
			return err
		}
		cur, err := runByID(ctx, tx, id)
		if err != nil {
			return err
		}
		arg := map[string]any{"id": id, "now": now}
		switch {
		case cur.Status == Queued:
			err = dbx.NamedExec(ctx, tx, `UPDATE runs
SET status = 'canceled', cancel = 1, finished_at = :now, updated_at = :now
WHERE id = :id AND status = 'queued'`, arg)
		case cur.Status == Running && !cur.Agent():
			return errorf(ErrConflict, "run %s runs in a terminal: stop it "+
				"with Ctrl-C in its terminal (pid %d)", id, cur.PID)
		case cur.Status == Running:
			err = dbx.NamedExec(ctx, tx, `UPDATE runs
SET cancel = 1, updated_at = :now
WHERE id = :id AND status = 'running' AND cancel = 0`, arg)
		default:
			return errorf(ErrConflict, "run %s has ended: %s", id,
				cur.Status)
		}
		if err != nil {
			return err
		}
		r, err = runByID(ctx, tx, id)
		return err
	})
	return r, err
}

// Claim takes the next run of the queue for the agent, the process pid: in
// one transaction it marks the runs that lost their process interrupted,
// but those of running, the runs the agent executes, then claims the
// oldest queued run whose stand has no running run, is not held and is
// not the stand of a run of running, which starts running by pid. It tells
// whether there was one.
func (s *Store) Claim(ctx context.Context, pid int,
	running ...string) (Run, bool, error) {
	if pid <= 0 {
		return Run{}, false, errorf(ErrInvalid, "the agent has no pid %d",
			pid)
	}
	ids, err := jsonList(running)
	if err != nil {
		return Run{}, false, err
	}
	var (
		r  Run
		ok bool
	)
	err = s.write(ctx, func(tx *dbx.Tx, now int64) error {
		ok = false
		if _, err := interruptStale(ctx, tx, now, running); err != nil {
			return err
		}
		arg := map[string]any{"pid": pid, "now": now, "running": ids}
		id, err := dbx.NamedQueryOne[string](ctx, tx, `SELECT q.id
FROM runs q
WHERE q.status = 'queued'
  AND NOT EXISTS (SELECT 1 FROM runs r
    WHERE r.stand = q.stand AND r.status = 'running')
  AND NOT EXISTS (SELECT 1 FROM envs e
    WHERE e.id = q.stand AND e.held_until > :now)
  AND q.stand NOT IN (SELECT stand FROM runs
    WHERE id IN (SELECT value FROM json_each(:running)))
ORDER BY q.created_at, q.rowid LIMIT 1`, arg)
		if errors.Is(err, dbx.ErrDBNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		arg["id"] = id
		err = dbx.NamedExec(ctx, tx, `UPDATE runs
SET status = 'running', pid = :pid, alive_at = :now, started_at = :now,
  updated_at = :now
WHERE id = :id AND status = 'queued'`, arg)
		if err != nil {
			return err
		}
		r, err = runByID(ctx, tx, id)
		ok = err == nil
		return err
	})
	return r, ok, err
}

// Unclaim puts the run id, which the agent pid claimed and has not
// started, back in the queue, as it was before Claim: the agent stopped
// before it could run it. A run that is not running by pid, or that has a
// child, stays as it is.
func (s *Store) Unclaim(ctx context.Context, id string, pid int) error {
	return s.write(ctx, func(tx *dbx.Tx, now int64) error {
		return dbx.NamedExec(ctx, tx, `UPDATE runs
SET status = 'queued', pid = NULL, alive_at = NULL, started_at = NULL,
  updated_at = :now
WHERE id = :id AND status = 'running' AND pid = :pid AND pgid IS NULL`,
			map[string]any{"id": id, "pid": pid, "now": now})
	})
}

// InterruptStale marks the running runs whose heartbeat is older than
// StaleAfter interrupted, but those of keep, which the caller executes:
// their process went away without ending them. It returns how many it
// marked. It writes only when there is one to mark, so that the readers
// that call it before they read wait on no writer.
func (s *Store) InterruptStale(ctx context.Context,
	keep ...string) (int, error) {
	arg, err := staleArgs(millis(s.now()), keep)
	if err != nil {
		return 0, err
	}
	stale, err := dbx.NamedQueryOne[bool](ctx, s.db, `SELECT EXISTS (
SELECT 1 FROM runs WHERE `+staleRuns+`)`, arg)
	if err != nil || !stale {
		return 0, err
	}
	var n int64
	err = s.write(ctx, func(tx *dbx.Tx, now int64) error {
		var err error
		n, err = interruptStale(ctx, tx, now, keep)
		return err
	})
	return int(n), err
}

// staleRuns selects the running runs whose heartbeat is older than
// :stale, but those of the JSON list :keep.
const staleRuns = `status = 'running'
  AND (alive_at IS NULL OR alive_at < :stale)
  AND id NOT IN (SELECT value FROM json_each(:keep))`

// staleArgs returns the arguments of staleRuns at now with keep.
func staleArgs(now int64, keep []string) (map[string]any, error) {
	list, err := jsonList(keep)
	if err != nil {
		return nil, err
	}
	return map[string]any{"now": now, "keep": list,
		"stale": now - StaleAfter.Milliseconds(),
		"after": int64(StaleAfter / time.Second)}, nil
}

// interruptStale marks the running runs whose heartbeat is older than
// StaleAfter at now interrupted, ended at their last heartbeat, but those
// of keep, and returns how many it marked.
func interruptStale(ctx context.Context, tx *dbx.Tx, now int64,
	keep []string) (int64, error) {
	arg, err := staleArgs(now, keep)
	if err != nil {
		return 0, err
	}
	return dbx.NamedExecRowsAffected(ctx, tx, `UPDATE runs
SET status = 'interrupted',
  error = printf('its process (pid %d) gave no heartbeat for %d s', pid,
    :after),
  finished_at = COALESCE(alive_at, :now), updated_at = :now
WHERE `+staleRuns, arg)
}

// jsonList returns ids as one parameter of a query, a JSON array that
// json_each reads, however many there are: [] for none.
func jsonList(ids []string) (string, error) {
	if ids == nil {
		ids = []string{}
	}
	b, err := json.Marshal(ids)
	return string(b), err
}

// Run returns the run id with its results.
func (s *Store) Run(ctx context.Context, id string) (Run, error) {
	r, err := runByID(ctx, s.db, id)
	if err != nil {
		return Run{}, err
	}
	rows, err := dbx.NamedQueryList[resultRow](ctx, s.db, `SELECT seq, file,
test_id, variant, ok, time_ms, asserts_ok, asserts FROM results
WHERE run_id = :id ORDER BY seq`, map[string]any{"id": id})
	if err != nil {
		return Run{}, err
	}
	for _, row := range rows {
		r.Results = append(r.Results, Result(row))
	}
	return r, nil
}

// runByID returns the run id, without its results; an unknown run is
// ErrNotFound.
func runByID(ctx context.Context, q dbx.Querier, id string) (Run, error) {
	r, err := dbx.NamedQueryOne[runRow](ctx, q, `SELECT `+runColumns+`
FROM runs WHERE id = :id`, map[string]any{"id": id})
	if errors.Is(err, dbx.ErrDBNotFound) {
		return Run{}, errorf(ErrNotFound, "no run %s", id)
	}
	if err != nil {
		return Run{}, err
	}
	return r.run(), nil
}

// idChars are the characters of the id of a run: hurl.NewRunID gives
// base32 text.
const idChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"

// shownIDs is how many runs RunID names when a prefix is the start of
// several.
const shownIDs = 5

// RunID returns the id of the run that prefix names, as a person types it:
// the whole id or the start of it, in either case. A prefix that starts no
// id is ErrNotFound; one that starts several is ErrInvalid, naming some of
// them.
func (s *Store) RunID(ctx context.Context, prefix string) (string, error) {
	p := strings.ToUpper(prefix)
	if p == "" {
		return "", errorf(ErrInvalid, "a run id is needed")
	}
	if strings.Trim(p, idChars) != "" {
		return "", errorf(ErrNotFound, "no run %s", prefix)
	}
	// GLOB matches case-sensitively, so it can use the index of the id.
	type match struct {
		ID string `db:"id"`
		N  int    `db:"n"`
	}
	ms, err := dbx.NamedQueryList[match](ctx, s.db, `SELECT id,
count(*) OVER () AS n FROM runs WHERE id GLOB :glob ORDER BY id
LIMIT :limit`, map[string]any{"glob": p + "*", "limit": shownIDs})
	if err != nil {
		return "", err
	}
	switch len(ms) {
	case 0:
		return "", errorf(ErrNotFound, "no run %s", prefix)
	case 1:
		return ms[0].ID, nil
	}
	ids := make([]string, len(ms))
	for i, m := range ms {
		ids[i] = m.ID
	}
	more := ""
	if n := ms[0].N; n > len(ms) {
		more = fmt.Sprintf(" and %d more", n-len(ms))
	}
	return "", errorf(ErrInvalid, "%s is the start of the ids of %d runs: "+
		"%s%s; give more of the id", prefix, ms[0].N, strings.Join(ids, ", "),
		more)
}

// Runs returns the runs f selects, without their results, newest first.
func (s *Store) Runs(ctx context.Context, f RunFilter) ([]Run, error) {
	var where []string
	if f.Project != "" {
		where = append(where,
			`project_id = (SELECT id FROM projects WHERE name = :project)`)
	}
	if f.Stand != "" {
		where = append(where, `stand = :stand`)
	}
	if f.Status != "" {
		where = append(where, `status = :status`)
	}
	q := `SELECT ` + runColumns + ` FROM runs`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	q += ` ORDER BY created_at DESC, rowid DESC`
	if f.Limit > 0 {
		q += ` LIMIT :limit`
	}
	return queryRuns(ctx, s.db, q, map[string]any{
		"project": f.Project, "stand": f.Stand, "status": f.Status,
		"limit": f.Limit})
}

// LatestRuns returns the newest run of each project that has one, without
// its results, by the ID of the project: the run that Runs of the project
// returns first, all in one query.
func (s *Store) LatestRuns(ctx context.Context) (map[int64]Run, error) {
	runs, err := queryRuns(ctx, s.db, `SELECT `+runColumns+` FROM runs
WHERE rowid IN (SELECT rowid FROM (SELECT rowid, row_number() OVER (
  PARTITION BY project_id ORDER BY created_at DESC, rowid DESC) AS n
  FROM runs) WHERE n = 1)`, map[string]any{})
	if err != nil {
		return nil, err
	}
	latest := make(map[int64]Run, len(runs))
	for _, r := range runs {
		latest[r.ProjectID] = r
	}
	return latest, nil
}

// timedRuns is how many of the newest complete runs of a project FileTimes
// reads: its cost does not grow with the history.
const timedRuns = 100

// FileTimes returns the time in milliseconds that each file of the project
// took, all its matrix variants, in the newest run that has it, of the
// newest timedRuns that ran their suites to the end, passed or failed. A run
// may be of a part of the suites, so the times may be of several runs.
func (s *Store) FileTimes(ctx context.Context,
	projectID int64) (map[string]int, error) {
	type fileTime struct {
		File string `db:"file"`
		MS   int    `db:"ms"`
	}
	times, err := dbx.NamedQueryList[fileTime](ctx, s.db, `
WITH complete AS (
  SELECT id, row_number() OVER (ORDER BY created_at DESC, rowid DESC) AS age
  FROM runs WHERE project_id = :project AND status IN ('passed', 'failed')
  ORDER BY age LIMIT :limit),
timed AS (
  SELECT file, time_ms, rank() OVER (PARTITION BY file ORDER BY age) AS n
  FROM results JOIN complete ON run_id = id)
SELECT file, SUM(time_ms) AS ms FROM timed WHERE n = 1 GROUP BY file`,
		map[string]any{"project": projectID, "limit": timedRuns})
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(times))
	for _, t := range times {
		out[t.File] = t.MS
	}
	return out, nil
}

// Latest returns the Cursor of the latest writes of runs and of
// environments, read at once: Changed from it returns what is written from
// then on, and the rows of its milliseconds again.
func (s *Store) Latest(ctx context.Context) (Cursor, error) {
	type latest struct {
		Runs int64 `db:"runs"`
		Envs int64 `db:"envs"`
	}
	l, err := dbx.QueryOne[latest](ctx, s.db, `SELECT
(SELECT COALESCE(MAX(updated_at), 0) FROM runs) AS runs,
(SELECT COALESCE(MAX(updated_at), 0) FROM envs) AS envs`)
	if err != nil {
		return Cursor{}, err
	}
	return Cursor{Runs: fromMillis(l.Runs), Envs: fromMillis(l.Envs)}, nil
}

// Changed returns the runs and environments written at or after the times
// of since, and the Cursor of the next call. Writes take their time once
// they hold the write lock, so the times grow in the order the writes
// commit: a caller that goes on from Next misses no write, and gets the
// rows of the millisecond of Next again.
func (s *Store) Changed(ctx context.Context, since Cursor) (Changes, error) {
	ch := Changes{Next: since}
	runs, err := queryRuns(ctx, s.db, `SELECT `+runColumns+` FROM runs
WHERE updated_at >= :since ORDER BY updated_at, rowid`,
		map[string]any{"since": millis(since.Runs)})
	if err != nil {
		return Changes{}, err
	}
	envs, err := dbx.NamedQueryList[envRow](ctx, s.db, `SELECT `+envColumns+`
FROM envs WHERE updated_at >= :since ORDER BY updated_at, id`,
		map[string]any{"since": millis(since.Envs)})
	if err != nil {
		return Changes{}, err
	}
	ch.Runs = runs
	if len(runs) > 0 {
		ch.Next.Runs = runs[len(runs)-1].UpdatedAt
	}
	for _, e := range envs {
		ch.Envs = append(ch.Envs, e.env())
	}
	if len(envs) > 0 {
		ch.Next.Envs = ch.Envs[len(envs)-1].UpdatedAt
	}
	return ch, nil
}

// queryRuns returns the runs of the query q of runRows with arg.
func queryRuns(ctx context.Context, db dbx.Querier, q string,
	arg map[string]any) ([]Run, error) {
	rows, err := dbx.NamedQueryList[runRow](ctx, db, q, arg)
	if err != nil {
		return nil, err
	}
	runs := make([]Run, len(rows))
	for i, r := range rows {
		runs[i] = r.run()
	}
	return runs, nil
}

// nullString returns s as a value of a column that may be NULL: NULL for
// "".
func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// deref returns the value p points to, or the zero value for nil.
func deref[T any](p *T) T {
	var v T
	if p != nil {
		v = *p
	}
	return v
}
