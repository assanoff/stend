// Package archive keeps the mock sessions on disk so they survive a
// restart. The directory holds sessions.yml (the session index) and, per
// session, <id>/mocks.yml and <id>/history.yml. The ids come from outside, with
// an import or the index, so the files are opened through an os.Root: neither an
// id nor a symbolic link leads out of the directory.
package archive

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v4"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"
)

const (
	indexFile   = "sessions.yml"
	stubsFile   = "mocks.yml"
	historyFile = "history.yml"
)

// CheckID reports why id cannot be the id of an archived session: it names the
// directory of the session, so it is a single file name, and not the one of the
// index.
func CheckID(id string) error {
	if filepath.IsLocal(id) && id != "." && !strings.ContainsAny(id, `/\`) &&
		!strings.EqualFold(id, indexFile) {
		return nil
	}
	return fmt.Errorf("session id %q: an id names a directory: it has no / or \\"+
		" and is not empty, \".\", \"..\" or %q", id, indexFile)
}

// Load reads the sessions saved in dir. An empty dir means no archive.
// Without its index nothing is loaded. A session whose id CheckID refuses, or
// whose mocks cannot be read, is left out, and one whose history cannot be read
// has none: Load returns the sessions together with the error.
func Load(dir string) ([]*mock.Session, error) {
	if dir == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var sessions []*mock.Session
	if err := readYAML(root, indexFile, &sessions); err != nil {
		return nil, fmt.Errorf("read the session index: %w", err)
	}
	var errs []error
	sessions = slices.DeleteFunc(sessions, func(s *mock.Session) bool {
		if s == nil { // names no session and no directory
			return true
		}
		err := CheckID(s.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("leave out a session: %w", err))
		}
		return err != nil
	})
	sessions = slices.DeleteFunc(sessions, func(s *mock.Session) bool {
		err := readYAML(root, filepath.Join(s.ID, stubsFile), &s.Mocks)
		if err != nil {
			errs = append(errs, fmt.Errorf("leave out session %q: read its mocks: %w", s.ID, err))
			return true
		}
		// The file lists stubs oldest first; the session matches newest first.
		slices.Reverse(s.Mocks)
		err = readYAML(root, filepath.Join(s.ID, historyFile), &s.History)
		if err != nil {
			s.History = nil // not the part that was read
			errs = append(errs, fmt.Errorf("leave out the history of session %q: %w", s.ID, err))
		}
		return false
	})
	return sessions, errors.Join(errs...)
}

func readYAML(root *os.Root, name string, v any) error {
	data, err := root.ReadFile(name)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(data, v)
}

// Archive writes the snapshots it receives as a mock.Sink. Writing happens
// on a background goroutine; snapshots arriving while it is busy are
// merged, so only the latest state of each file is written. Its methods are
// safe for concurrent use.
type Archive struct {
	dir  string
	wake chan struct{}
	done chan struct{}

	mu      sync.Mutex
	pending batch
	closed  bool
}

// batch is the work collected since the last write.
type batch struct {
	replace bool           // remove the sessions of the index first
	files   map[string]any // the new content of session files, by path in the directory
	reindex bool           // write index
	index   []mock.Summary
}

func (b *batch) setStubs(id string, stubs []*mock.Stub) {
	// Oldest first, so the file can be loaded back as a mock file.
	ordered := slices.Clone(stubs)
	slices.Reverse(ordered)
	b.files[filepath.Join(id, stubsFile)] = ordered
}

func (b *batch) setHistory(id string, records []*mock.Record) {
	b.files[filepath.Join(id, historyFile)] = records
}

// New starts an archive writing to dir. Call Close to write the pending
// snapshots and stop its goroutine.
func New(dir string) *Archive {
	a := &Archive{
		dir:     dir,
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}),
		pending: batch{files: map[string]any{}},
	}
	go a.run()
	return a
}

// Close writes the pending snapshots and stops the archive. Snapshots
// received afterwards are dropped.
func (a *Archive) Close() error {
	a.mu.Lock()
	if !a.closed {
		a.closed = true
		close(a.wake)
	}
	a.mu.Unlock()
	<-a.done
	return nil
}

func (a *Archive) run() {
	defer close(a.done)
	for range a.wake {
		a.flush()
	}
	a.flush()
}

// update records a change and wakes the writer.
func (a *Archive) update(change func(*batch)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	change(&a.pending)
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// Stubs implements mock.Sink.
func (a *Archive) Stubs(sessionID string, stubs []*mock.Stub) {
	a.update(func(b *batch) { b.setStubs(sessionID, stubs) })
}

// History implements mock.Sink.
func (a *Archive) History(sessionID string, records []*mock.Record) {
	a.update(func(b *batch) { b.setHistory(sessionID, records) })
}

// Session implements mock.Sink.
func (a *Archive) Session(index []mock.Summary, s *mock.Session) {
	a.update(func(b *batch) {
		b.setStubs(s.ID, s.Mocks)
		b.setHistory(s.ID, s.History)
		b.index, b.reindex = index, true
	})
}

// All implements mock.Sink. It supersedes everything still pending.
func (a *Archive) All(sessions []*mock.Session) {
	a.update(func(b *batch) {
		*b = batch{replace: true, files: map[string]any{}, reindex: true}
		for _, s := range sessions {
			b.setStubs(s.ID, s.Mocks)
			b.setHistory(s.ID, s.History)
			b.index = append(b.index, s.Summary)
		}
	})
}

func (a *Archive) flush() {
	a.mu.Lock()
	b := a.pending
	a.pending = batch{files: map[string]any{}}
	a.mu.Unlock()

	if err := a.write(b); err != nil {
		slog.Error("Unable to store mock sessions", "dir", a.dir, "error", err)
	}
}

// write applies b to the archive directory, creating it if needed.
func (a *Archive) write(b batch) error {
	if !b.replace && !b.reindex && len(b.files) == 0 {
		return nil // no directory for an archive that has nothing to keep
	}
	if err := os.MkdirAll(a.dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(a.dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if b.replace {
		if err := removeSessions(root); err != nil {
			return err
		}
	}
	var errs []error
	for name, content := range b.files {
		errs = append(errs, writeFile(root, name, content))
	}
	if b.reindex { // last: it names sessions whose files are there
		errs = append(errs, writeFile(root, indexFile, b.index))
	}
	return errors.Join(errs...)
}

// removeSessions removes the index and the files of the sessions it lists.
// Everything else in the directory belongs to somebody else and stays: the
// directory may be one of the project. So do the files of the sessions when the
// index cannot be read: nothing tells then which they are.
func removeSessions(root *os.Root) error {
	var sessions []*mock.Session
	err := readYAML(root, indexFile, &sessions)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		slog.Warn("The files of the former mock sessions stay: their index cannot be read",
			"dir", root.Name(), "error", err)
	}
	for _, s := range sessions {
		if s == nil || CheckID(s.ID) != nil {
			continue
		}
		for _, name := range []string{stubsFile, historyFile} {
			err := root.Remove(filepath.Join(s.ID, name))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		_ = root.Remove(s.ID) // fails when it holds something else
	}
	return root.Remove(indexFile)
}

// writeFile writes v as YAML to the file name in root, creating its directory.
func writeFile(root *os.Root, name string, v any) error {
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	data, err := codec.YAML(v)
	if err != nil {
		return err
	}
	return root.WriteFile(name, data, 0o644)
}
