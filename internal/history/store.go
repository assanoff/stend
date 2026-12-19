package history

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/assanoff/skit/dbx"
)

// ByUser holds an environment a person held; a hold of the agent is held by
// the id of the failed run.
const ByUser = "user"

// Project is a project of the history: a directory whose runs it records.
type Project struct {
	ID   int64
	Name string // the manifest's project, or the directory name without one
	// Dir is the last directory a run or `stend project add` came from.
	Dir string
	// Manifest is true when Dir has .stend/stend.yaml: the agent can run it.
	Manifest bool
	AddedAt  time.Time
	// RemovedAt is when `stend project rm` hid the project; zero when it
	// did not.
	RemovedAt time.Time
}

// projectRow is a row of projects.
type projectRow struct {
	ID        int64  `db:"id"`
	Name      string `db:"name"`
	Dir       string `db:"dir"`
	Manifest  bool   `db:"manifest"`
	AddedAt   int64  `db:"added_at"`
	RemovedAt *int64 `db:"removed_at"`
}

// project returns the Project of r.
func (r projectRow) project() Project {
	return Project{
		ID:        r.ID,
		Name:      r.Name,
		Dir:       r.Dir,
		Manifest:  r.Manifest,
		AddedAt:   fromMillis(r.AddedAt),
		RemovedAt: fromNullMillis(r.RemovedAt),
	}
}

// projectColumns are the columns of a projectRow.
const projectColumns = `id, name, dir, manifest, added_at, removed_at`

// EnsureProject records the project name with its directory and whether it
// has a manifest: it adds a new project, or updates the directory of a
// known one and brings it back when `stend project rm` hid it. A project
// with a manifest keeps its directory and manifest when it is recorded
// without one: a project without a manifest is named after its directory,
// which may be the name of a project with one (a copy of it elsewhere, or
// the checkout itself with STEND_MANIFEST=0).
func (s *Store) EnsureProject(ctx context.Context, name, dir string,
	manifest bool) (Project, error) {
	if name == "" || dir == "" {
		return Project{}, errorf(ErrInvalid,
			"a project needs a name and a directory")
	}
	const q = `INSERT INTO projects (name, dir, manifest, added_at)
VALUES (:name, :dir, :manifest, :now)
ON CONFLICT (name) DO UPDATE SET
  dir = CASE WHEN excluded.manifest OR NOT projects.manifest
    THEN excluded.dir ELSE projects.dir END,
  manifest = excluded.manifest OR projects.manifest,
  removed_at = NULL
RETURNING ` + projectColumns
	var p Project
	err := s.write(ctx, func(tx *dbx.Tx, now int64) error {
		r, err := dbx.NamedQueryOne[projectRow](ctx, tx, q, map[string]any{
			"name": name, "dir": dir, "manifest": manifest, "now": now,
		})
		p = r.project()
		return err
	})
	if err != nil {
		return Project{}, err
	}
	return p, nil
}

// Projects returns the projects that are not removed, by name.
func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	const q = `SELECT ` + projectColumns + ` FROM projects
WHERE removed_at IS NULL ORDER BY name`
	rows, err := dbx.QueryList[projectRow](ctx, s.db, q)
	if err != nil {
		return nil, err
	}
	ps := make([]Project, len(rows))
	for i, r := range rows {
		ps[i] = r.project()
	}
	return ps, nil
}

// RemoveProject hides the project name from the projects; its runs stay,
// and its next run brings it back. A project with a queued or running run
// is not removed (ErrConflict).
func (s *Store) RemoveProject(ctx context.Context, name string) error {
	return s.write(ctx, func(tx *dbx.Tx, now int64) error {
		arg := map[string]any{"name": name, "now": now}
		id, err := dbx.NamedQueryOne[int64](ctx, tx, `SELECT id FROM projects
WHERE name = :name AND removed_at IS NULL`, arg)
		if errors.Is(err, dbx.ErrDBNotFound) {
			return errorf(ErrNotFound, "no project %s", name)
		}
		if err != nil {
			return err
		}
		arg["id"] = id
		n, err := dbx.NamedQueryOne[int](ctx, tx, `SELECT count(*) FROM runs
WHERE project_id = :id AND status IN ('queued', 'running')`, arg)
		if err != nil {
			return err
		}
		if n > 0 {
			return errorf(ErrConflict, "project %s has %s queued or "+
				"running: cancel them first", name, plural(n, "run"))
		}
		return dbx.NamedExec(ctx, tx,
			`UPDATE projects SET removed_at = :now WHERE id = :id`, arg)
	})
}

// Hold is a hold of an environment: the agent claims no run of it until
// Until.
type Hold struct {
	Until time.Time // zero: not held
	By    string    // ByUser, or the id of the failed run that holds it
}

// Active tells whether the hold holds the environment at now.
func (h Hold) Active(now time.Time) bool {
	return h.Until.After(now)
}

// Env is an environment of the history: a stand of a project, the default
// one or a named copy.
type Env struct {
	ID        string // environ ID: stend-<project>[_<name>]
	ProjectID int64
	Dir       string // the project directory of its last run
	Name      string // copy name, "" for the default stand
	Hold      Hold   // as stored: it may have ended
	UpdatedAt time.Time
}

// envRow is a row of envs.
type envRow struct {
	ID        string `db:"id"`
	ProjectID int64  `db:"project_id"`
	Dir       string `db:"dir"`
	Name      string `db:"name"`
	HeldUntil *int64 `db:"held_until"`
	HeldBy    string `db:"held_by"`
	UpdatedAt int64  `db:"updated_at"`
}

// envColumns are the columns of an envRow.
const envColumns = `id, project_id, dir, name, held_until, held_by,
updated_at`

// env returns the Env of r.
func (r envRow) env() Env {
	return Env{
		ID:        r.ID,
		ProjectID: r.ProjectID,
		Dir:       r.Dir,
		Name:      r.Name,
		Hold:      Hold{Until: fromNullMillis(r.HeldUntil), By: r.HeldBy},
		UpdatedAt: fromMillis(r.UpdatedAt),
	}
}

// EnsureEnv records the environment id, the stand name of the project
// projectID in dir; the hold of a known one stays.
func (s *Store) EnsureEnv(ctx context.Context, id string, projectID int64,
	dir, name string) error {
	if id == "" || dir == "" {
		return errorf(ErrInvalid,
			"an environment needs an id and a directory")
	}
	const q = `INSERT INTO envs (id, project_id, dir, name, updated_at)
VALUES (:id, :project_id, :dir, :name, :now)
ON CONFLICT (id) DO UPDATE SET
  project_id = excluded.project_id, dir = excluded.dir,
  name = excluded.name, updated_at = excluded.updated_at
WHERE project_id <> excluded.project_id OR dir <> excluded.dir
  OR name <> excluded.name`
	return s.write(ctx, func(tx *dbx.Tx, now int64) error {
		return dbx.NamedExec(ctx, tx, q, map[string]any{
			"id": id, "project_id": projectID, "dir": dir, "name": name,
			"now": now,
		})
	})
}

// Envs returns the environments, by id.
func (s *Store) Envs(ctx context.Context) ([]Env, error) {
	const q = `SELECT ` + envColumns + ` FROM envs ORDER BY id`
	rows, err := dbx.QueryList[envRow](ctx, s.db, q)
	if err != nil {
		return nil, err
	}
	es := make([]Env, len(rows))
	for i, r := range rows {
		es[i] = r.env()
	}
	return es, nil
}

// Hold holds the environment id until a time to come, by ByUser or by the
// id of a failed run. A person's hold replaces any; the hold of a run does
// not replace a person's hold that has not ended, and is not placed while
// a rerun of that run waits in the queue: the rerun, asked for while the
// run still ran, would end that hold (Rerun), not wait for it.
func (s *Store) Hold(ctx context.Context, id string, until time.Time,
	by string) error {
	if by == "" {
		return errorf(ErrInvalid, "a hold needs a holder")
	}
	return s.write(ctx, func(tx *dbx.Tx, now int64) error {
		if millis(until) <= now {
			return errorf(ErrInvalid, "a hold must end in the future")
		}
		arg := map[string]any{"id": id, "until": millis(until), "by": by,
			"user": ByUser, "now": now}
		if err := envExists(ctx, tx, arg); err != nil {
			return err
		}
		return dbx.NamedExec(ctx, tx, `UPDATE envs
SET held_until = :until, held_by = :by, updated_at = :now
WHERE id = :id AND (:by = :user OR held_by <> :user
  OR held_until IS NULL OR held_until <= :now)
  AND (:by = :user OR NOT EXISTS (SELECT 1 FROM runs
    WHERE rerun_of = :by AND status = 'queued'))`, arg)
	})
}

// Release ends the hold of the environment id when by holds it, or
// whoever holds it when by is empty; it tells whether it ended one.
func (s *Store) Release(ctx context.Context, id, by string) (bool, error) {
	var released bool
	err := s.write(ctx, func(tx *dbx.Tx, now int64) error {
		arg := map[string]any{"id": id, "by": by, "now": now}
		if err := envExists(ctx, tx, arg); err != nil {
			return err
		}
		n, err := releaseHold(ctx, tx, `:by = '' OR held_by = :by`, arg)
		released = n > 0
		return err
	})
	return released, err
}

// releaseHold ends the hold of the environment :id at :now when the
// condition holder, on held_by and the parameters of arg, selects its
// holder; it returns how many holds it ended, 0 or 1.
func releaseHold(ctx context.Context, tx *dbx.Tx, holder string,
	arg map[string]any) (int64, error) {
	return dbx.NamedExecRowsAffected(ctx, tx, `UPDATE envs
SET held_until = NULL, held_by = '', updated_at = :now
WHERE id = :id AND held_until IS NOT NULL AND (`+holder+`)`, arg)
}

// Env returns the environment id; one the history does not know is
// ErrNotFound.
func (s *Store) Env(ctx context.Context, id string) (Env, error) {
	r, err := dbx.NamedQueryOne[envRow](ctx, s.db, `SELECT `+envColumns+`
FROM envs WHERE id = :id`, map[string]any{"id": id})
	if errors.Is(err, dbx.ErrDBNotFound) {
		return Env{}, errorf(ErrNotFound, "no environment %s", id)
	}
	if err != nil {
		return Env{}, err
	}
	return r.env(), nil
}

// Holds returns the holds of the environments, by id, as stored: they may
// have ended.
func (s *Store) Holds(ctx context.Context) (map[string]Hold, error) {
	envs, err := s.Envs(ctx)
	if err != nil {
		return nil, err
	}
	holds := make(map[string]Hold, len(envs))
	for _, e := range envs {
		holds[e.ID] = e.Hold
	}
	return holds, nil
}

// Held returns the hold of the environment id at now, and whether it holds
// it; an environment the history does not know is not held.
func (s *Store) Held(ctx context.Context, id string,
	now time.Time) (Hold, bool, error) {
	e, err := s.Env(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return Hold{}, false, nil
	}
	if err != nil || !e.Hold.Active(now) {
		return Hold{}, false, err
	}
	return e.Hold, true, nil
}

// envExists returns ErrNotFound when the history has no environment
// arg["id"].
func envExists(ctx context.Context, tx *dbx.Tx, arg map[string]any) error {
	_, err := dbx.NamedQueryOne[string](ctx, tx,
		`SELECT id FROM envs WHERE id = :id`, arg)
	if errors.Is(err, dbx.ErrDBNotFound) {
		return errorf(ErrNotFound, "no environment %s", arg["id"])
	}
	return err
}

// plural returns n and noun, with an s when n is not 1: "1 run", "2 runs".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
