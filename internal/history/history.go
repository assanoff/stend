// Package history is the record of stend's runs on this machine: the
// projects, runs, results and environments in stend.db, and the files of
// each run under runs/<id>/, in stend's home directory (~/.stend, or
// $STEND_HOME). The CLI, the server and the agent read and write it only
// through a Store.
//
// Several processes write it at once (parallel stend suite runs, the
// agent's children, the server): the database is in WAL mode, every
// transaction begins immediate, and a busy writer is waited for. Times are
// stored as Unix milliseconds.
//
// The runs table is also the queue of the agent: a run is queued, the
// agent claims it (Claim), a process executes it and keeps it alive with a
// heartbeat (Beat), and it ends in one of the final states. Every change
// of a running run is conditional on its being running, so a late write of
// a process whose run has ended changes nothing.
package history

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/assanoff/skit/dbx"
	"github.com/assanoff/skit/dbx/sqlite"
	_ "modernc.org/sqlite" // the pure Go driver of dbx/sqlite
)

// Files of the home directory.
const (
	dbFile   = "stend.db"   // projects, runs, results, environments
	lockName = "stend.lock" // taken while the schema is migrated
	runsDir  = "runs"       // runs/<id>/: report, coverage and log of a run
)

// busyTimeout is how long a write waits while another process writes.
const busyTimeout = 10 * time.Second

// Errors of the Store, matched with errors.Is.
var (
	// ErrNotFound: no such project, environment or run.
	ErrNotFound = errors.New("not found")
	// ErrConflict: the change conflicts with the state of the history, as
	// removing a project that has a queued or running run.
	ErrConflict = errors.New("conflict")
	// ErrInvalid: the input of the change is not valid.
	ErrInvalid = errors.New("invalid input")
)

// kindError is an error of one of the kinds above: it says what happened,
// and errors.Is finds its kind.
type kindError struct {
	kind error
	msg  string
}

func (e *kindError) Error() string { return e.msg }
func (e *kindError) Unwrap() error { return e.kind }

// errorf returns an error of kind with a formatted message.
func errorf(kind error, format string, args ...any) error {
	return &kindError{kind: kind, msg: fmt.Sprintf(format, args...)}
}

// Store is the history in a home directory. It is safe for concurrent use,
// and other processes may use the same home at the same time.
type Store struct {
	db   *dbx.DB
	home string
	now  func() time.Time
}

// Option sets up a Store.
type Option func(*Store)

// WithClock makes the Store take the time of its writes from now instead
// of the system clock.
func WithClock(now func() time.Time) Option {
	return func(s *Store) { s.now = now }
}

// Open opens the history in home, creating the directory, runs/ and
// stend.db when they are missing. A database of an older schema is
// migrated; one written by a newer stend is refused. Close releases it.
func Open(ctx context.Context, home string, opts ...Option) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(home, runsDir), 0o755); err != nil {
		return nil, fmt.Errorf("history: %w", err)
	}
	path := filepath.Join(home, dbFile)
	// No JournalMode: migrateSchema switches a new file to WAL, once.
	db, err := sqlite.Open(sqlite.Config{
		Path:        path,
		BusyTimeout: busyTimeout,
		ForeignKeys: true,
	})
	if err != nil {
		return nil, fmt.Errorf("history: %w", err)
	}
	err = migrateSchema(ctx, db, path, filepath.Join(home, lockName))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("history: %w", err), db.Close())
	}
	s := &Store{db: db, home: home, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s, nil
}

// Exists tells whether home holds a history: a run was recorded there, or
// a command opened it. A command that only reads the history, or ends a
// hold, need not make one where none is.
func Exists(home string) bool {
	_, err := os.Stat(filepath.Join(home, dbFile))
	return !errors.Is(err, fs.ErrNotExist)
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// Home returns the home directory of the history.
func (s *Store) Home() string {
	return s.home
}

// RunDir returns the directory of the files of the run id: runs/<id>/ in
// the home directory. It is created by whoever writes the first file.
func (s *Store) RunDir(id string) string {
	return filepath.Join(s.home, runsDir, id)
}

// write runs fn in a transaction with the time of the store's clock, as
// stored. Every transaction begins immediate, so the time is taken once it
// holds the write lock: the times writes store grow in the order the
// writes commit, which Changed relies on.
func (s *Store) write(ctx context.Context,
	fn func(tx *dbx.Tx, now int64) error) error {
	return dbx.WithinTran(ctx, nil, s.db, func(tx *dbx.Tx) error {
		return fn(tx, millis(s.now()))
	})
}

// millis returns t as stored: Unix milliseconds.
func millis(t time.Time) int64 {
	return t.UnixMilli()
}

// fromMillis returns the time stored as ms, in UTC.
func fromMillis(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}

// fromNullMillis returns the time stored as ms in a column that may be
// NULL: the zero time for NULL.
func fromNullMillis(ms *int64) time.Time {
	if ms == nil {
		return time.Time{}
	}
	return fromMillis(*ms)
}
