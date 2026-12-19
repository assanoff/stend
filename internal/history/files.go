package history

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/assanoff/skit/dbx"
)

// RemoveFiles removes the files of the runs that ended before t: their
// directories runs/<id>/. The rows and results of the runs stay. A
// directory of a run that has not ended, or that the history does not
// know, stays too. It returns how many directories it removed.
func (s *Store) RemoveFiles(ctx context.Context, t time.Time) (int, error) {
	entries, err := os.ReadDir(filepath.Join(s.home, runsDir))
	if err != nil {
		return 0, err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() && isRunID(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	list, err := jsonList(ids)
	if err != nil {
		return 0, err
	}
	ended, err := dbx.NamedQueryList[string](ctx, s.db, `SELECT id FROM runs
WHERE id IN (SELECT value FROM json_each(:ids)) AND finished_at < :before`,
		map[string]any{"ids": list, "before": millis(t)})
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, id := range ended {
		if err := os.RemoveAll(s.RunDir(id)); err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// OpenRunDir opens the directory of the files of the run id, runs/<id>/,
// as an os.Root: what is read through it stays inside the directory, and
// a symbolic link that leads out of it is refused. An id that does not
// have the form of one, and a run without files, are ErrNotFound. The
// caller closes the root.
func (s *Store) OpenRunDir(id string) (*os.Root, error) {
	if !isRunID(id) {
		return nil, errorf(ErrNotFound, "no run %s", id)
	}
	root, err := os.OpenRoot(s.RunDir(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errorf(ErrNotFound, "no files of the run %s", id)
	}
	if err != nil {
		return nil, err
	}
	return root, nil
}

// The files of a run in its directory, runs/<id>/.
const (
	// ReportDir is the copy of the report of hurl.
	ReportDir = "report"
	// CoverageDir is the copy of the coverage report.
	CoverageDir = "coverage"
	// IndexFile is the page of ReportDir and of CoverageDir.
	IndexFile = "index.html"
	// LogFile is the log of the run: the output of the children the agent
	// runs for it.
	LogFile = "log.txt"
)

// OpenLog opens the log of the run id, runs/<id>/log.txt, to append to it,
// creating it and the directory of the run when they are missing. An id
// that does not have the form of one is ErrInvalid. The caller closes the
// file.
func (s *Store) OpenLog(id string) (*os.File, error) {
	if !isRunID(id) {
		return nil, errorf(ErrInvalid, "no run %s", id)
	}
	dir := s.RunDir(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, LogFile),
		os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// isRunID tells whether name has the form of the id of a run.
func isRunID(name string) bool {
	return len(name) == 16 && strings.Trim(name, idChars) == ""
}
