package mock

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/assanoff/stend/internal/mock/codec"
)

// recordingSink keeps the snapshots a store reports.
type recordingSink struct {
	mu     sync.Mutex
	events []string
}

func (s *recordingSink) add(e string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *recordingSink) Stubs(id string, st []*Stub) {
	s.add("stubs " + strings.Repeat("*", len(st)))
}

func (s *recordingSink) History(id string, r []*Record) {
	s.add("history " + strings.Repeat("*", len(r)))
}

func (s *recordingSink) Session(_ []Summary, sess *Session) {
	s.add("session " + sess.Name)
}

func (s *recordingSink) All([]*Session) { s.add("all") }

func stub(method, path string, times int) *Stub {
	return &Stub{
		Expect: Expect{Method: Equal(method), Path: Equal(path)},
		Reply:  &Reply{Status: 200, Body: path},
		Quota:  &Quota{Times: times},
	}
}

func get(path string) *Incoming {
	return &Incoming{Method: "GET", Path: path, Headers: http.Header{}, QueryParams: url.Values{}}
}

func TestClaimOrderAndQuota(t *testing.T) {
	s := NewStore(nil, 0, nil)
	sid := s.CurrentID()
	older, newer := stub("GET", "/a", 1), stub("GET", "/a", 1)
	newer.Reply = &Reply{Status: 201}
	if _, err := s.Add(sid, older, newer); err != nil {
		t.Fatal(err)
	}

	first := s.Claim(get("/a"))
	if first.Stub == nil || first.Stub.Reply.Status != 201 {
		t.Fatalf("the newest stub answers first, got %+v", first.Stub)
	}
	second := s.Claim(get("/a"))
	if second.Stub == nil || second.Stub.Reply.Body != "/a" {
		t.Fatalf("an exhausted stub is skipped, got %+v", second.Stub)
	}
	third := s.Claim(get("/a"))
	if third.Stub != nil || len(third.Exceeded) != 2 {
		t.Fatalf("all exhausted: want two nearest, got %+v", third)
	}
	if third.Exceeded[0].Meta.Hits != 2 {
		t.Fatalf("exceeded stubs count the hit, got %d", third.Exceeded[0].Meta.Hits)
	}
	if s.Claim(get("/b")).Exceeded != nil {
		t.Fatal("no match, no nearest")
	}
}

// add puts stubs into the session sid and returns their IDs.
func add(t *testing.T, s *Store, sid string, stubs ...*Stub) []string {
	t.Helper()
	ids, err := s.Add(sid, stubs...)
	if err != nil || len(ids) != len(stubs) {
		t.Fatalf("add %d stubs: got %v, %v", len(stubs), ids, err)
	}
	return ids
}

func TestClaimRelease(t *testing.T) {
	s := NewStore(nil, 0, nil)
	sid := s.CurrentID()
	ids := add(t, s, sid, stub("GET", "/once", 1))
	c := s.Claim(get("/once"))
	s.Release(c.SessionID, ids[0])
	if again := s.Claim(get("/once")); again.Stub == nil {
		t.Fatal("a released hit can be claimed again")
	}
}

func TestClaimDefaultStatusSticks(t *testing.T) {
	s := NewStore(nil, 0, nil)
	sid := s.CurrentID()
	st := stub("GET", "/s", 0)
	st.Reply.Status = 0
	ids := add(t, s, sid, st)
	if c := s.Claim(get("/s")); c.Stub.Reply.Status != 200 {
		t.Fatalf("served as 200, got %d", c.Stub.Reply.Status)
	}
	got, err := s.Stub(sid, ids[0])
	if err != nil || got.Reply.Status != 200 {
		t.Fatalf("the stored stub keeps 200, got %+v, %v", got, err)
	}
}

func TestResetKeepsLockedStubs(t *testing.T) {
	sink := &recordingSink{}
	s := NewStore(nil, 0, sink)
	sid := s.CurrentID()
	ids := add(t, s, sid, stub("GET", "/locked", 0), stub("GET", "/free", 0))
	s.SetLocked([]string{ids[0]}, true)
	s.Claim(get("/locked"))

	s.Reset(false)
	cur := s.Current()
	if cur.ID == sid || len(cur.Mocks) != 1 || cur.Mocks[0].Meta.ID != ids[0] {
		t.Fatalf("a new session keeps the locked stub, got %+v", cur)
	}
	if cur.Mocks[0].Meta.Hits != 0 || !cur.Mocks[0].Meta.Locked {
		t.Fatalf("the kept stub starts fresh and locked, got %+v", cur.Mocks[0].Meta)
	}
	if len(s.Sessions()) != 1 {
		t.Fatalf("history of sessions is dropped, got %d", len(s.Sessions()))
	}

	s.Reset(true)
	if len(s.Sessions()) != 0 {
		t.Fatal("forced reset leaves no session")
	}
	if !slices.Contains(sink.events, "all") {
		t.Fatalf("reset is reported as a full replace: %v", sink.events)
	}
}

func TestOpenCarriesLockedStubs(t *testing.T) {
	s := NewStore(nil, 0, nil)
	ids, _ := s.Add(s.CurrentID(), stub("GET", "/l", 0))
	s.SetLocked(ids, true)
	next := s.Open("  ")
	if next.Name != "Session #2" || len(next.Mocks) != 1 {
		t.Fatalf("got %+v", next)
	}
	if named := s.Open("named"); named.Name != "named" {
		t.Fatalf("got %q", named.Name)
	}
}

func TestUpdateKeepsStateAndQuota(t *testing.T) {
	s := NewStore(nil, 0, nil)
	sid := s.CurrentID()
	ids := add(t, s, sid, stub("GET", "/u", 3))
	s.Claim(get("/u"))

	next := stub("POST", "/u2", 0)
	next.Quota = nil
	next.Meta = &Meta{Locked: true}
	got, err := s.Update(sid, ids[0], next)
	if err != nil {
		t.Fatal(err)
	}
	if got.Meta.ID != ids[0] || got.Meta.Hits != 1 || !got.Meta.Locked || got.Quota.Times != 3 {
		t.Fatalf("state and quota are kept, lock applied: %+v %+v", got.Meta, got.Quota)
	}
	got, err = s.Update(sid, ids[0], stub("POST", "/u2", 9))
	if err != nil {
		t.Fatal(err)
	}
	if got.Meta.Hits != 1 || got.Quota.Times != 9 {
		t.Fatalf("a quota that is given is taken: %+v %+v", got.Meta, got.Quota)
	}

	bad := &Stub{Meta: &Meta{Locked: false}}
	if _, err := s.Update(sid, ids[0], bad); err == nil {
		t.Fatal("an invalid update is rejected")
	}
	kept, err := s.Stub(sid, ids[0])
	if err != nil || kept.Meta.Locked {
		t.Fatalf("a rejected update still applies its lock flag: %+v, %v", kept, err)
	}
	if _, err := s.Update(sid, "nope", stub("GET", "/", 0)); err != ErrNoStub {
		t.Fatalf("got %v", err)
	}
}

func TestReplaceSkipsInvalidStubs(t *testing.T) {
	s := NewStore(nil, 0, nil)
	sid := s.CurrentID()
	err := s.Replace(sid, []*Stub{stub("GET", "/1", 0), nil, {}, stub("GET", "/2", 0)})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.Stubs(sid)
	if len(got) != 2 || got[0].Expect.Path.Arg != "/2" {
		t.Fatalf("valid stubs, newest first: %+v", got)
	}
	if err := s.Replace("nope", nil); err != ErrNoSession {
		t.Fatalf("got %v", err)
	}
}

func TestHistoryRetention(t *testing.T) {
	s := NewStore(nil, 2, nil)
	sid := s.CurrentID()
	for _, p := range []string{"/1", "/2", "/3"} {
		if err := s.Append(sid, &Record{Request: *get(p)}); err != nil {
			t.Fatal(err)
		}
	}
	h, _ := s.History(sid)
	if len(h) != 2 || h[0].Request.Path != "/2" {
		t.Fatalf("oldest record is dropped: %+v", h)
	}
}

func TestVerify(t *testing.T) {
	s := NewStore(nil, 0, nil)
	if _, err := s.Verify(""); err != ErrNoSession {
		t.Fatal("verify does not create a session")
	}
	sid := s.CurrentID()
	_, _ = s.Add(sid, stub("GET", "/twice", 2), stub("GET", "/any", 0))
	s.Claim(get("/twice"))
	_ = s.Append(sid, &Record{Response: Outgoing{Status: 666}})

	rep, err := s.Verify("")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Mocks.Verified || rep.Mocks.AllUsed || len(rep.Mocks.Failures) != 1 ||
		len(rep.Mocks.Unused) != 1 || rep.History.Verified || len(rep.History.Failures) != 1 {
		t.Fatalf("got %+v", rep)
	}
	if rep.Mocks.Message != "Some mocks don't match expectations" ||
		rep.History.Message != "There are errors in the history" {
		t.Fatalf("got %+v", rep)
	}
}

func TestFilter(t *testing.T) {
	rec := func(method, path string, status int) *Record {
		return &Record{Request: Incoming{Method: method, Path: path},
			Response: Outgoing{Status: status}}
	}
	all := []*Record{rec("GET", "/api/a", 200), rec("POST", "/api/b", 500),
		rec("Get", "/c", 404), rec("GET", "/api/d", 201)}
	for _, tc := range []struct {
		f    Filter
		want int
	}{
		{Filter{}, 4},
		{Filter{Path: "^/api"}, 3},
		{Filter{Path: "["}, 4},
		{Filter{Method: "get"}, 3},
		{Filter{Status: 404}, 1},
		{Filter{OnlyFailed: true}, 2},
		{Filter{Limit: 2}, 2},
	} {
		if got := tc.f.Apply(all); len(got) != tc.want {
			t.Errorf("%+v: got %d records, want %d", tc.f, len(got), tc.want)
		}
	}
	if got := (Filter{}).Apply(nil); got == nil {
		t.Fatal("an empty result is an empty list, not nil")
	}
}

func TestFlow(t *testing.T) {
	s := NewStore(nil, 0, nil)
	sid := s.CurrentID()
	fwd := &Stub{Expect: Expect{Path: Equal("/f")}, Forward: &Forward{Host: "http://up:1"}}
	ids := add(t, s, sid, fwd, stub("GET", "/s", 0))
	r := get("/f")
	r.QueryParams = url.Values{"a": {"b c"}}
	r.Headers.Set("X-Src", "app")
	_ = s.Append(sid, &Record{Hit: Hit{MockID: ids[0]}, Request: *r,
		Response: Outgoing{Status: 200, Date: r.Date.Add(2)}})
	sess, err := s.Session(sid)
	if err != nil {
		t.Fatal(err)
	}
	steps := Flow(sess, FlowOptions{SrcHeader: "X-Src"})
	if len(steps) != 4 {
		t.Fatalf("got %+v", steps)
	}
	if steps[0].From != "app" || steps[0].Message != "GET /f?a=b c" || steps[1].To != "Endpoint1" {
		t.Fatalf("got %+v", steps)
	}
}

func TestSessionWireShape(t *testing.T) {
	s := &Session{ID: "id1", Name: "s1"}
	out, err := codec.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"id1","name":"s1","date":"0001-01-01T00:00:00Z","history":null,"mocks":null}`
	if string(out) != want {
		t.Fatalf("got %s", out)
	}
	y, _ := codec.YAML(s)
	if string(y) != "id: id1\nname: s1\ndate: 0001-01-01T00:00:00Z\nhistory: []\nmocks: []\n" {
		t.Fatalf("got %q", y)
	}
	var back []*Session
	if err := codec.Unmarshal([]byte(`[{"ID":"x","name":"y","history":[]}]`), &back); err != nil ||
		len(back) != 1 || back[0].ID != "x" || back[0].Name != "y" {
		t.Fatalf("got %+v %v", back, err)
	}
}
