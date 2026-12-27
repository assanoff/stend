package history

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/assanoff/skit/dbx"
	"github.com/assanoff/skit/migrate"
)

// migrationFiles are the migrations of the schema of stend.db: goose SQL
// files whose names start with their version.
//
//go:embed migrations/*.sql
var migrationFiles embed.FS

// versionTable is the table goose keeps the applied versions in.
const versionTable = "goose_db_version"

// migrations returns the embedded migrations, rooted at their directory.
func migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err) // a valid constant path of the embedded tree
	}
	return sub
}

// latestVersion returns the version of the newest embedded migration: the
// number its file name starts with.
func latestVersion() (int64, error) {
	entries, err := fs.ReadDir(migrations(), ".")
	if err != nil {
		return 0, err
	}
	var latest int64
	for _, e := range entries {
		prefix, _, _ := strings.Cut(e.Name(), "_")
		v, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("migration %s: no version", e.Name())
		}
		latest = max(latest, v)
	}
	return latest, nil
}

// schemaVersion returns the version of the schema of db: 0 for a database
// that has none yet. It only reads, so it takes no lock.
func schemaVersion(ctx context.Context, db *dbx.DB) (int64, error) {
	const tables = `SELECT count(*) FROM sqlite_master
WHERE type = 'table' AND name = '` + versionTable + `'`
	n, err := dbx.QueryOne[int](ctx, db, tables)
	if err != nil || n == 0 {
		return 0, err
	}
	const latest = `SELECT COALESCE(MAX(version_id), 0) FROM ` + versionTable
	return dbx.QueryOne[int64](ctx, db, latest)
}

// migrateSchema brings the schema of db, the database at path, to the
// newest embedded migration. A newer schema, written by a newer stend, is
// refused. An older one is migrated under the exclusive lock of lockPath,
// which serializes the processes that open an old database at once; the
// version is read again once the lock is held, since another process may
// have migrated it meanwhile. A new database is switched to WAL there.
func migrateSchema(ctx context.Context, db *dbx.DB,
	path, lockPath string) error {
	want, err := latestVersion()
	if err != nil {
		return err
	}
	ok, err := checkVersion(ctx, db, path, want)
	if err != nil || ok {
		return err
	}
	unlock, err := lock(ctx, lockPath)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()
	if ok, err := checkVersion(ctx, db, path, want); err != nil || ok {
		return err
	}
	// WAL is a mode of the file, kept once set. Only the process that
	// holds the lock sets it: processes that switch a new file to WAL at
	// once fail with SQLITE_BUSY, which no busy timeout waits out.
	if err := dbx.Exec(ctx, db, "PRAGMA journal_mode = WAL"); err != nil {
		return fmt.Errorf("switch %s to WAL: %w", path, err)
	}
	m, err := migrate.New(db.DB.DB, migrations(),
		migrate.WithDialect(migrate.SQLite3))
	if err != nil {
		return err
	}
	defer func() { _ = m.Close() }()
	return m.Up(ctx)
}

// checkVersion tells whether the schema of db, the database at path, is
// the version want; a newer one is an error that names both versions.
func checkVersion(ctx context.Context, db *dbx.DB, path string,
	want int64) (bool, error) {
	have, err := schemaVersion(ctx, db)
	if err != nil {
		return false, fmt.Errorf("read the schema version of %s: %w", path,
			err)
	}
	if have > want {
		return false, fmt.Errorf("%s has schema version %d, newer than "+
			"version %d of this stend: run a newer stend, or set "+
			"STEND_HOME to another directory", path, have, want)
	}
	return have == want, nil
}

// lockWait bounds how long lock waits for another process to release the
// lock, as long as a write waits for another (busyTimeout): a process
// stopped while it migrates (Ctrl-Z) holds it until it goes on, and the
// history must not hold up a run for long. A variable for the tests.
var lockWait = busyTimeout

// lockRetry is how often lock tries again while another process holds it.
const lockRetry = 20 * time.Millisecond

// lock takes the exclusive lock of the file at path, creating it, and
// waits for it while another process holds it, for lockWait at most or
// until ctx ends. unlock releases it.
func lock(ctx context.Context, path string) (unlock func() error,
	err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(lockWait)
	for {
		ok, err := tryLockFile(f)
		switch {
		case err != nil:
			return nil, errors.Join(fmt.Errorf("lock %s: %w", path, err),
				f.Close())
		case ok:
			return f.Close, nil
		case time.Now().After(deadline):
			return nil, errors.Join(fmt.Errorf("lock %s: another stend "+
				"has held it for %s while it migrates the history", path,
				lockWait), f.Close())
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err(), f.Close())
		case <-time.After(lockRetry):
		}
	}
}
