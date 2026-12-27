// Package archive keeps the mock sessions on disk so they survive a
// restart. The directory holds sessions.yml (the session index) and, per
// session, <id>/mocks.yml and <id>/history.yml.
package archive

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"
)

const (
	indexFile   = "sessions.yml"
	stubsFile   = "mocks.yml"
	historyFile = "history.yml"
)

// Load reads the sessions saved in dir. An empty dir means no archive.
// Any missing or broken file fails the whole load.
func Load(dir string) ([]*mock.Session, error) {
	if dir == "" {
		return nil, nil
	}
	if _, err := os.Stat(dir); err != nil {
		return nil, err
	}
	var sessions []*mock.Session
	if err := readYAML(filepath.Join(dir, indexFile), &sessions); err != nil {
		return nil, fmt.Errorf("read the session index: %w", err)
	}
	// A null entry of the index names no session and no directory.
	sessions = slices.DeleteFunc(sessions, func(s *mock.Session) bool {
		return s == nil
	})
	for _, sess := range sessions {
		folder := filepath.Join(dir, sess.ID)
		if err := readYAML(filepath.Join(folder, historyFile), &sess.History); err != nil {
			return nil, fmt.Errorf("read the history of session %q: %w", sess.ID, err)
		}
		if err := readYAML(filepath.Join(folder, stubsFile), &sess.Mocks); err != nil {
			return nil, fmt.Errorf("read the mocks of session %q: %w", sess.ID, err)
		}
		// The file lists stubs oldest first; the session matches newest first.
		slices.Reverse(sess.Mocks)
	}
	return sessions, nil
}

func readYAML(path string, v any) error {
	data, err := os.ReadFile(path)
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
	replace bool           // empty the directory first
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

func (a *Archive) write(b batch) error {
	if b.replace {
		if err := a.emptyDir(); err != nil {
			return err
		}
	}
	var errs []error
	for name, content := range b.files {
		errs = append(errs, a.writeFile(name, content))
	}
	if b.reindex { // last: it names sessions whose files are there
		errs = append(errs, a.writeFile(indexFile, b.index))
	}
	return errors.Join(errs...)
}

// emptyDir empties the archive directory, creating it if needed.
func (a *Archive) emptyDir() error {
	if err := os.MkdirAll(a.dir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(a.dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// writeFile writes v as YAML to the file name of the archive, creating its
// directory.
func (a *Archive) writeFile(name string, v any) error {
	path := filepath.Join(a.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := codec.YAML(v)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
