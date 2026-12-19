package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		return 0, fmt.Errorf("history: %w", err)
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
	// One parameter for all the ids, however many there are.
	list, err := json.Marshal(ids)
	if err != nil {
		return 0, err
	}
	ended, err := dbx.NamedQueryList[string](ctx, s.db, `SELECT id FROM runs
WHERE id IN (SELECT value FROM json_each(:ids)) AND finished_at < :before`,
		map[string]any{"ids": string(list), "before": millis(t)})
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, id := range ended {
		if err := os.RemoveAll(s.RunDir(id)); err != nil {
			errs = append(errs, fmt.Errorf("history: %w", err))
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// isRunID tells whether name has the form of the id of a run.
func isRunID(name string) bool {
	return len(name) == 16 && strings.Trim(name, idChars) == ""
}
