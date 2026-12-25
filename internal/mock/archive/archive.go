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
		return nil, err
	}
	// A null entry of the index names no session and no directory.
	sessions = slices.DeleteFunc(sessions, func(s *mock.Session) bool {
		return s == nil
	})
	for _, sess := range sessions {
		folder := filepath.Join(dir, sess.ID)
		if err := readYAML(filepath.Join(folder, historyFile), &sess.History); err != nil {
			return nil, fmt.Errorf("history of session %q: %w", sess.ID, err)
		}
		if err := readYAML(filepath.Join(folder, stubsFile), &sess.Mocks); err != nil {
			return nil, fmt.Errorf("mocks of session %q: %w", sess.ID, err)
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
// merged, so only the latest state of each file is written.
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
	replace  bool            // rewrite the directory from all
	all      []*mock.Session //
	index    []mock.Summary  // nil: unchanged
	stubs    map[string][]*mock.Stub
	history  map[string][]*mock.Record
	sessions []string // session directories touched, in order
}

func (b *batch) touch(id string) {
	if !slices.Contains(b.sessions, id) {
		b.sessions = append(b.sessions, id)
	}
}

// New starts an archive writing to dir.
func New(dir string) *Archive {
	a := &Archive{
		dir:  dir,
		wake: make(chan struct{}, 1),
		done: make(chan struct{}),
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
	a.update(func(b *batch) {
		if b.stubs == nil {
			b.stubs = map[string][]*mock.Stub{}
		}
		b.stubs[sessionID] = stubs
		b.touch(sessionID)
	})
}

// History implements mock.Sink.
func (a *Archive) History(sessionID string, records []*mock.Record) {
	a.update(func(b *batch) {
		if b.history == nil {
			b.history = map[string][]*mock.Record{}
		}
		b.history[sessionID] = records
		b.touch(sessionID)
	})
}

// Session implements mock.Sink.
func (a *Archive) Session(index []mock.Summary, s *mock.Session) {
	a.update(func(b *batch) {
		if b.stubs == nil {
			b.stubs = map[string][]*mock.Stub{}
		}
		if b.history == nil {
			b.history = map[string][]*mock.Record{}
		}
		b.stubs[s.ID] = s.Mocks
		b.history[s.ID] = s.History
		b.index = index
		b.touch(s.ID)
	})
}

// All implements mock.Sink. It supersedes everything still pending.
func (a *Archive) All(sessions []*mock.Session) {
	a.update(func(b *batch) {
		*b = batch{replace: true, all: sessions}
	})
}

func (a *Archive) flush() {
	a.mu.Lock()
	b := a.pending
	a.pending = batch{}
	a.mu.Unlock()

	if err := a.write(b); err != nil {
		slog.Error("Unable to store mock sessions", "dir", a.dir, "error", err)
	}
}

func (a *Archive) write(b batch) error {
	var errs []error
	if b.replace {
		if err := a.clear(); err != nil {
			return err
		}
		index := make([]mock.Summary, 0, len(b.all))
		for _, s := range b.all {
			index = append(index, s.Summary)
			errs = append(errs, a.writeStubs(s.ID, s.Mocks), a.writeHistory(s.ID, s.History))
		}
		errs = append(errs, a.writeFile("", indexFile, index))
	}
	for _, id := range b.sessions {
		if stubs, ok := b.stubs[id]; ok {
			errs = append(errs, a.writeStubs(id, stubs))
		}
		if records, ok := b.history[id]; ok {
			errs = append(errs, a.writeHistory(id, records))
		}
	}
	if b.index != nil {
		errs = append(errs, a.writeFile("", indexFile, b.index))
	}
	return errors.Join(errs...)
}

// clear empties the archive directory, creating it if needed.
func (a *Archive) clear() error {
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

// writeStubs saves stubs oldest first, so the file can be loaded back as a
// mock file.
func (a *Archive) writeStubs(id string, stubs []*mock.Stub) error {
	ordered := slices.Clone(stubs)
	slices.Reverse(ordered)
	return a.writeFile(id, stubsFile, ordered)
}

func (a *Archive) writeHistory(id string, records []*mock.Record) error {
	return a.writeFile(id, historyFile, records)
}

// writeFile writes v as YAML to dir/sub/name, creating dir/sub.
func (a *Archive) writeFile(sub, name string, v any) error {
	folder := filepath.Join(a.dir, sub)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	data, err := codec.YAML(v)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(folder, name), data, 0o644)
}
