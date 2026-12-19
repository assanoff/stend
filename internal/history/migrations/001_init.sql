-- The history of stend on this machine. Times are INTEGER Unix milliseconds
-- (UTC): they sort and compare as numbers.

-- +goose Up
CREATE TABLE projects (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL UNIQUE,    -- manifest project, or the directory name without a manifest
  dir        TEXT NOT NULL,           -- the last directory a run or `project add` came from
  manifest   INTEGER NOT NULL,        -- 1: dir has .stend/stend.yaml (the agent can run it)
  added_at   INTEGER NOT NULL,
  removed_at INTEGER                  -- `project rm`, the next run of the project clears it
);

CREATE TABLE runs (
  id            TEXT PRIMARY KEY,     -- hurl.NewRunID(): [A-Z2-7]{16}
  project_id    INTEGER NOT NULL REFERENCES projects(id),
  dir           TEXT NOT NULL,        -- absolute project directory the run came from
  stand         TEXT NOT NULL,        -- environ ID (stend-<project>[_<name>]), '' without a manifest
  name          TEXT NOT NULL,        -- copy name, '' for the default stand
  status        TEXT NOT NULL,        -- queued|running|passed|failed|aborted|canceled|interrupted
  trigger       TEXT NOT NULL,        -- cli|rerun|ui
  rerun_of      TEXT,
  revision      TEXT NOT NULL,        -- git HEAD of the sources ('' outside git)
  dirty         INTEGER NOT NULL,     -- uncommitted changes in tracked files
  stend_version TEXT NOT NULL,
  total         INTEGER NOT NULL DEFAULT 0,   -- file runs to go (files x matrix variants)
  passed        INTEGER NOT NULL DEFAULT 0,
  failed        INTEGER NOT NULL DEFAULT 0,
  pid           INTEGER,              -- the executing process: stend suite, or the agent
  pgid          INTEGER,              -- process group of the agent's children
  alive_at      INTEGER,              -- heartbeat of the executing process
  cancel        INTEGER NOT NULL DEFAULT 0,
  error         TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL,
  started_at    INTEGER,
  finished_at   INTEGER,
  updated_at    INTEGER NOT NULL      -- every write, the live pages poll it
);
CREATE INDEX runs_created ON runs(created_at);             -- the newest runs
CREATE INDEX runs_project ON runs(project_id, created_at);
CREATE INDEX runs_stand   ON runs(stand, created_at);      -- the latest run of a stand
CREATE INDEX runs_status  ON runs(status, created_at);
CREATE INDEX runs_updated ON runs(updated_at);

CREATE TABLE results (
  run_id     TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  seq        INTEGER NOT NULL,        -- order in the run
  file       TEXT NOT NULL,           -- tests/<suite>/<file>.hurl, slashes
  test_id    TEXT NOT NULL,           -- orders/create[locale=de,region=eu]: without NN. prefixes
  variant    TEXT NOT NULL DEFAULT '',
  ok         INTEGER NOT NULL,
  time_ms    INTEGER NOT NULL,
  asserts_ok INTEGER NOT NULL,
  asserts    INTEGER NOT NULL,
  PRIMARY KEY (run_id, seq)
);
CREATE INDEX results_test ON results(test_id);

CREATE TABLE envs (
  id         TEXT PRIMARY KEY,        -- environ ID
  project_id INTEGER NOT NULL REFERENCES projects(id),
  dir        TEXT NOT NULL,
  name       TEXT NOT NULL,
  held_until INTEGER,                 -- NULL: not held
  held_by    TEXT NOT NULL DEFAULT '',-- 'user', or the id of the failed run that holds it
  updated_at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE envs;
DROP TABLE results;
DROP TABLE runs;
DROP TABLE projects;
