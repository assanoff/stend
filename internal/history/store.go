package history

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/assanoff/skit/dbx"
)

// Project is a project of the history: a directory whose runs it records.
type Project struct {
	ID   int64
	Name string // the manifest's project, or the directory name without one
	// Dir is the last directory a run or `stend project add` came from.
	Dir string
	// Manifest is true when Dir has .stend/stend.yaml.
	Manifest bool
	AddedAt  time.Time
}

// projectRow is a row of projects.
type projectRow struct {
	ID       int64  `db:"id"`
	Name     string `db:"name"`
	Dir      string `db:"dir"`
	Manifest bool   `db:"manifest"`
	AddedAt  int64  `db:"added_at"`
}

// project returns the Project of r.
func (r projectRow) project() Project {
	return Project{
		ID:       r.ID,
		Name:     r.Name,
		Dir:      r.Dir,
		Manifest: r.Manifest,
		AddedAt:  fromMillis(r.AddedAt),
	}
}

// projectColumns are the columns of a projectRow.
const projectColumns = `id, name, dir, manifest, added_at`

// EnsureProject records the project name with its directory and whether it
// has a manifest: it adds a new project, or updates the directory of a
// known one and brings it back when `stend project rm` hid it. A project
// with a manifest keeps its directory and manifest when it is recorded
// without one: a project without a manifest is named after its directory,
// which may be the name of a project with one (a copy of it elsewhere, or
// the checkout itself with STEND_MANIFEST=0). A project without a name or a
// directory is ErrInvalid.
func (s *Store) EnsureProject(ctx context.Context, name, dir string, manifest bool) (Project, error) {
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
	err := s.write(ctx, func(tx *dbx.Tx, now time.Time) error {
		r, err := dbx.NamedQueryOne[projectRow](ctx, tx, q, map[string]any{
			"name": name, "dir": dir, "manifest": manifest, "now": millis(now),
		})
		if err != nil {
			return err
		}
		p = r.project()
		return nil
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
// and its next run brings it back. A project with a running run is not
// removed (ErrConflict); one the history does not have, or has removed
// already, is ErrNotFound.
func (s *Store) RemoveProject(ctx context.Context, name string) error {
	return s.write(ctx, func(tx *dbx.Tx, now time.Time) error {
		arg := map[string]any{"name": name, "now": millis(now)}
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
WHERE project_id = :id AND status = 'running'`, arg)
		if err != nil {
			return err
		}
		if n > 0 {
			return errorf(ErrConflict, "project %s has %s running: wait "+
				"for them to end, or stop them", name, plural(n, "run"))
		}
		return dbx.NamedExec(ctx, tx,
			`UPDATE projects SET removed_at = :now WHERE id = :id`, arg)
	})
}

// Env is an environment of the history: a stand of a project, the default
// one or a named copy.
type Env struct {
	ID        string // environ ID: stend-<project>[_<name>]
	ProjectID int64
	Dir       string // the project directory of its last run
	Name      string // copy name, "" for the default stand
	UpdatedAt time.Time
}

// envRow is a row of envs.
type envRow struct {
	ID        string `db:"id"`
	ProjectID int64  `db:"project_id"`
	Dir       string `db:"dir"`
	Name      string `db:"name"`
	UpdatedAt int64  `db:"updated_at"`
}

// envColumns are the columns of an envRow. The columns held_until and
// held_by were of the agent of v0.7: nothing uses them.
const envColumns = `id, project_id, dir, name, updated_at`

// env returns the Env of r.
func (r envRow) env() Env {
	return Env{
		ID:        r.ID,
		ProjectID: r.ProjectID,
		Dir:       r.Dir,
		Name:      r.Name,
		UpdatedAt: fromMillis(r.UpdatedAt),
	}
}

// EnsureEnv records the environment id, the stand name of the project
// projectID in dir. An environment without an id or a directory is ErrInvalid.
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
	return s.write(ctx, func(tx *dbx.Tx, now time.Time) error {
		return dbx.NamedExec(ctx, tx, q, map[string]any{
			"id": id, "project_id": projectID, "dir": dir, "name": name,
			"now": millis(now),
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

// plural returns n and noun, with an s when n is not 1: "1 run", "2 runs".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
