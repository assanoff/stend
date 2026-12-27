// Package mock holds the mocks of a stand: sessions with their stubs and the
// history of the requests, the conditions a stub puts on a request, and the
// file format of both.
package mock

import (
	"cmp"
	"crypto/rand"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Errors reported by the Store. Their text is part of the admin API.
var (
	ErrNoSession = errors.New("session not found")
	ErrNoStub    = errors.New("mock not found")
)

// Sink receives a snapshot of the state after each change, for
// persistence. The Store calls it with its lock held, so a Sink must not
// block. Snapshots are private copies the Sink may keep.
type Sink interface {
	// Stubs reports the stub list of one session.
	Stubs(sessionID string, stubs []*Stub)
	// History reports the history of one session.
	History(sessionID string, records []*Record)
	// Session reports a created or renamed session with the session index.
	Session(index []Summary, s *Session)
	// All reports that the whole set of sessions was replaced.
	All(sessions []*Session)
}

type discard struct{}

func (discard) Stubs(string, []*Stub)       {}
func (discard) History(string, []*Record)   {}
func (discard) Session([]Summary, *Session) {}
func (discard) All([]*Session)              {}

// Store holds the sessions. The last session is the current one: the
// engine answers from its stubs and records into its history. A session is
// created on demand when there is none.
//
// Stubs of a session are kept newest first, which is the matching order.
//
// A Store is safe for concurrent use.
type Store struct {
	mu        sync.Mutex
	sessions  []*Session
	retention int
	sink      Sink
}

// NewStore returns a store holding sessions (which may be empty). A
// positive retention caps the history of a session: each new record then
// pushes out the oldest one. A nil sink discards changes. The store takes
// ownership of sessions, and drops the null entries of the lists in place.
func NewStore(sessions []*Session, retention int, sink Sink) *Store {
	if sink == nil {
		sink = discard{}
	}
	return &Store{sessions: dropNullEntries(sessions), retention: retention, sink: sink}
}

// dropNullEntries removes the null sessions, records and stubs that a
// restored or imported list may hold; the store holds no nil pointer.
func dropNullEntries(sessions []*Session) []*Session {
	sessions = dropNil(sessions)
	for _, sess := range sessions {
		sess.History = dropNil(sess.History)
		sess.Mocks = dropNil(sess.Mocks)
	}
	return sessions
}

// dropNil removes the nil pointers of list, in place.
func dropNil[T any](list []*T) []*T {
	return slices.DeleteFunc(list, func(v *T) bool { return v == nil })
}

// newID returns a short random identifier.
func newID() string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz" +
		"ABCDEFGHIJKLMNOPQRSTUVWXYZ_-"
	b := make([]byte, 9)
	_, _ = rand.Read(b)
	for i, c := range b {
		b[i] = alphabet[c&63]
	}
	return string(b)
}

// current returns the current session, creating one if needed. The caller
// holds the lock.
func (s *Store) current() *Session {
	if len(s.sessions) == 0 {
		s.open("")
	}
	return s.sessions[len(s.sessions)-1]
}

// open appends a new session that inherits the locked stubs of the current
// one. The caller holds the lock.
func (s *Store) open(name string) *Session {
	if strings.TrimSpace(name) == "" {
		name = "Session #" + strconv.Itoa(len(s.sessions)+1)
	}
	now := time.Now()
	sess := &Session{ID: newID(), Name: name, Date: now}
	if n := len(s.sessions); n > 0 {
		sess.Mocks = lockedCopies(s.sessions[n-1].Mocks, now)
	}
	s.sessions = append(s.sessions, sess)
	s.sink.Session(s.summaries(), sess.clone())
	return sess
}

// lockedCopies returns fresh copies of the locked stubs: same definition
// and ID, no hits.
func lockedCopies(stubs []*Stub, now time.Time) []*Stub {
	var kept []*Stub
	for _, st := range stubs {
		if st.Meta == nil || !st.Meta.Locked {
			continue
		}
		c := *st
		c.Meta = &Meta{ID: st.Meta.ID, Created: now, Locked: true}
		kept = append(kept, &c)
	}
	return kept
}

// find returns the session with the given ID. The caller holds the lock.
func (s *Store) find(id string) (*Session, error) {
	for _, sess := range s.sessions {
		if id != "" && sess.ID == id {
			return sess, nil
		}
	}
	return nil, ErrNoSession
}

// findStub returns the session with the given ID and the position in it of
// the stub with the given ID. The caller holds the lock.
func (s *Store) findStub(sessionID, id string) (*Session, int, error) {
	sess, err := s.find(sessionID)
	if err != nil {
		return nil, 0, err
	}
	i := slices.IndexFunc(sess.Mocks, func(st *Stub) bool {
		return st.id() == id
	})
	if i < 0 {
		return nil, 0, ErrNoStub
	}
	return sess, i, nil
}

// summaries returns the identity of every session. The caller holds the lock.
func (s *Store) summaries() []Summary {
	out := make([]Summary, 0, len(s.sessions))
	for _, sess := range s.sessions {
		out = append(out, sess.Summary)
	}
	return out
}

// clones returns copies of all sessions. The caller holds the lock.
func (s *Store) clones() []*Session {
	out := make([]*Session, len(s.sessions))
	for i, sess := range s.sessions {
		out[i] = sess.clone()
	}
	return out
}

// saveStubs reports the stubs of sess to the sink. The caller holds the lock.
func (s *Store) saveStubs(sess *Session) {
	s.sink.Stubs(sess.ID, copyStubs(sess.Mocks))
}

// Current returns a copy of the current session.
func (s *Store) Current() *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current().clone()
}

// CurrentID returns the ID of the current session.
func (s *Store) CurrentID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current().ID
}

// Session returns a copy of the session with the given ID.
func (s *Store) Session(id string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.find(id)
	if err != nil {
		return nil, err
	}
	return sess.clone(), nil
}

// Sessions returns copies of all sessions, oldest first.
func (s *Store) Sessions() []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clones()
}

// Summaries returns the identity of every session, oldest first.
func (s *Store) Summaries() []Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.summaries()
}

// Add stores prepared stubs in a session. Each gets a new ID and is put
// in front of the existing ones, so the last stub given is matched first.
// It returns the new IDs.
func (s *Store) Add(sessionID string, stubs ...*Stub) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.find(sessionID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(stubs))
	now := time.Now()
	for _, st := range stubs {
		activate(st, now)
		sess.Mocks = slices.Insert(sess.Mocks, 0, st)
		ids = append(ids, st.Meta.ID)
	}
	s.saveStubs(sess)
	return ids, nil
}

// activate gives a stub a fresh state, keeping only its lock flag.
func activate(st *Stub, now time.Time) {
	locked := st.Meta != nil && st.Meta.Locked
	st.Meta = &Meta{ID: newID(), Created: now, Locked: locked}
	if st.Quota == nil {
		st.Quota = &Quota{}
	}
}

// Replace swaps the stubs of a session for the given ones, keeping its
// history. Stubs failing Prepare are skipped; the rest are added as Add
// does.
func (s *Store) Replace(sessionID string, stubs []*Stub) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.find(sessionID)
	if err != nil {
		return err
	}
	var next []*Stub
	now := time.Now()
	for _, st := range stubs {
		if st == nil || st.Prepare() != nil {
			continue
		}
		activate(st, now)
		next = slices.Insert(next, 0, st)
	}
	sess.Mocks = next
	s.saveStubs(sess)
	return nil
}

// Stubs returns copies of the stubs of a session in matching order.
func (s *Store) Stubs(sessionID string) ([]*Stub, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.find(sessionID)
	if err != nil {
		return nil, err
	}
	return copyStubs(sess.Mocks), nil
}

// Stub returns a copy of one stub of a session. The error is ErrNoSession or
// ErrNoStub when there is no such session or stub.
func (s *Store) Stub(sessionID, id string) (*Stub, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, i, err := s.findStub(sessionID, id)
	if err != nil {
		return nil, err
	}
	return sess.Mocks[i].copyState(), nil
}

// SetLocked locks or unlocks the stubs of the current session with the
// given IDs and returns them, in the order of ids.
func (s *Store) SetLocked(ids []string, locked bool) []*Stub {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.current()
	changed := []*Stub{}
	for _, id := range ids {
		for _, st := range sess.Mocks {
			if st.Meta != nil && st.Meta.ID == id {
				st.Meta.Locked = locked
				changed = append(changed, st.copyState())
			}
		}
	}
	s.saveStubs(sess)
	return changed
}

// Update replaces the definition of a stub. The stub keeps its state, and its
// quota when next has none; the lock flag is taken from next when it carries a
// state. The error is ErrNoSession or ErrNoStub when there is no such session
// or stub, otherwise that of Prepare.
func (s *Store) Update(sessionID, id string, next *Stub) (*Stub, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, i, err := s.findStub(sessionID, id)
	if err != nil {
		return nil, err
	}
	cur := sess.Mocks[i]
	ensureMeta(cur)
	if next.Meta != nil {
		// The flag is applied before validation, as it always was: a
		// rejected update still changes the lock of the stored stub.
		cur.Meta.Locked = next.Meta.Locked
	}
	next.Meta = cur.Meta
	next.Quota = cmp.Or(next.Quota, cur.Quota, &Quota{})
	if err := next.Prepare(); err != nil {
		return nil, err
	}
	sess.Mocks[i] = next
	s.saveStubs(sess)
	return next.copyState(), nil
}

// Delete removes a stub from a session. The error is ErrNoSession or ErrNoStub
// when there is no such session or stub.
func (s *Store) Delete(sessionID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, i, err := s.findStub(sessionID, id)
	if err != nil {
		return err
	}
	sess.Mocks = slices.Delete(sess.Mocks, i, i+1)
	s.saveStubs(sess)
	return nil
}

// Verify checks a session; an empty ID means the current one. Unlike
// other calls it never creates a session.
func (s *Store) Verify(sessionID string) (Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sessions) == 0 {
		return Report{}, ErrNoSession
	}
	if strings.TrimSpace(sessionID) == "" {
		return verify(s.current()), nil
	}
	sess, err := s.find(sessionID)
	if err != nil {
		return Report{}, err
	}
	return verify(sess), nil
}

// Append adds a record to the history of a session.
func (s *Store) Append(sessionID string, r *Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.find(sessionID)
	if err != nil {
		return err
	}
	if s.retention > 0 && len(sess.History) >= s.retention {
		sess.History = sess.History[1:]
	}
	sess.History = append(sess.History, r)
	s.sink.History(sess.ID, slices.Clone(sess.History))
	return nil
}

// History returns the history of a session, oldest first.
func (s *Store) History(sessionID string) ([]*Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.find(sessionID)
	if err != nil {
		return nil, err
	}
	return sess.clone().History, nil
}

// Open starts a new current session. A blank name gets a numbered one.
func (s *Store) Open(name string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open(name).clone()
}

// Rename sets the name of a session.
func (s *Store) Rename(id, name string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.find(id)
	if err != nil {
		return nil, err
	}
	sess.Name = name
	s.sink.Session(s.summaries(), sess.clone())
	return sess.clone(), nil
}

// Import replaces all sessions. The store takes ownership of sessions, and drops
// the null entries of the lists in place.
func (s *Store) Import(sessions []*Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = dropNullEntries(sessions)
	s.sink.All(s.clones())
}

// Reset drops every session and its history. Unless force is set, a new
// session keeps the locked stubs of the current one.
func (s *Store) Reset(force bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := lockedCopies(s.current().Mocks, time.Now())
	s.sessions = nil
	if len(kept) > 0 && !force {
		s.current().Mocks = kept
	}
	s.sink.All(s.clones())
}

// Claim is the outcome of matching a request against the current session.
type Claim struct {
	// SessionID is the session the request belongs to.
	SessionID string
	// Stub is a copy of the stub that answers, or nil.
	Stub *Stub
	// Exceeded lists copies of the stubs that matched but had used their
	// quota, when no stub answers. Their hit counts include this request.
	Exceeded []*Stub
}

// Claim finds the stub answering req in the current session (newest
// first, skipping stubs that used their quota) and counts the hit. When
// no stub answers, the exhausted matches are counted instead.
func (s *Store) Claim(req *Incoming) Claim {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.current()
	out := Claim{SessionID: sess.ID}
	var exceeded []*Stub
	for _, st := range sess.Mocks {
		if !st.Expect.matches(req) {
			continue
		}
		if st.exhausted() {
			exceeded = append(exceeded, st)
			continue
		}
		countHit(st)
		if st.Reply == nil && st.Script == nil && st.Forward == nil {
			break
		}
		if st.Kind() == "static" && st.Reply.Status == 0 {
			// A fixed reply without a status is served as 200 and keeps
			// that status from then on.
			r := *st.Reply
			r.Status = 200
			st.Reply = &r
		}
		out.Stub = st.copyState()
		return out
	}
	for _, st := range exceeded {
		countHit(st)
		out.Exceeded = append(out.Exceeded, st.copyState())
	}
	return out
}

func countHit(st *Stub) {
	ensureMeta(st)
	st.Meta.Hits++
}

// ensureMeta gives a stub that arrived without a state (an imported
// session may carry such stubs) a fresh one.
func ensureMeta(st *Stub) {
	if st.Meta == nil {
		st.Meta = &Meta{ID: newID(), Created: time.Now()}
	}
}

// Release takes back the hit counted by Claim when the stub failed to
// produce its answer.
func (s *Store) Release(sessionID, stubID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.find(sessionID)
	if err != nil {
		return // the session was dropped meanwhile, and its hits with it
	}
	for _, st := range sess.Mocks {
		if st.Meta != nil && st.Meta.ID == stubID && st.Meta.Hits > 0 {
			st.Meta.Hits--
			return
		}
	}
}
