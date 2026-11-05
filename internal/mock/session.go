package mock

import (
	"iter"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Session is a set of stubs plus the history of requests the engine
// received while it was the current session.
type Session struct {
	Summary `yaml:",inline"`
	History []*Record `json:"history" yaml:"history"`
	Mocks   []*Stub   `json:"mocks" yaml:"mocks"`
}

// Summary identifies a session without its content. The YAML keys are
// the lowercased field names.
type Summary struct {
	ID   string    `json:"id"`
	Name string    `json:"name"`
	Date time.Time `json:"date"`
}

// clone copies the session with its own stub and history lists. Stubs are
// copied with their state, records are shared (they never change).
func (s *Session) clone() *Session {
	c := *s
	c.History = slices.Clone(s.History)
	if c.History == nil {
		c.History = []*Record{}
	}
	c.Mocks = make([]*Stub, len(s.Mocks))
	for i, st := range s.Mocks {
		c.Mocks[i] = st.copyState()
	}
	return &c
}

// Filter narrows a history listing.
type Filter struct {
	Path       string // regular expression on the request path; invalid is ignored
	Method     string // case-insensitive method
	Status     int    // exact response status; 0 is any
	OnlyFailed bool   // keep responses with status 400 and above
	Limit      int    // keep the first N matches; 0 is all
}

// Apply returns the records that pass the filter, oldest first.
func (f Filter) Apply(records []*Record) []*Record {
	out := []*Record{}
	for r := range f.matching(records) {
		out = append(out, r)
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	return out
}

func (f Filter) matching(records []*Record) iter.Seq[*Record] {
	var path *regexp.Regexp
	if f.Path != "" {
		path, _ = regexp.Compile(f.Path)
	}
	return func(yield func(*Record) bool) {
		for _, r := range records {
			switch {
			case path != nil && !path.MatchString(r.Request.Path):
			case f.Method != "" && !strings.EqualFold(r.Request.Method, f.Method):
			case f.Status > 0 && r.Response.Status != f.Status:
			case f.OnlyFailed && r.Response.Status < 400:
			default:
				if !yield(r) {
					return
				}
			}
		}
	}
}

// Report is the verification result of a session.
type Report struct {
	SessionID string        `json:"session_id" yaml:"sessionid"`
	Mocks     StubsReport   `json:"mocks" yaml:"mocks"`
	History   RecordsReport `json:"history" yaml:"history"`
}

// StubsReport tells whether the stubs were called as expected.
type StubsReport struct {
	Verified bool    `json:"verified" yaml:"verified"`
	AllUsed  bool    `json:"all_used" yaml:"allused"`
	Message  string  `json:"message" yaml:"message"`
	Failures []*Stub `json:"failures,omitempty" yaml:"failures"`
	Unused   []*Stub `json:"unused,omitempty" yaml:"unused"`
}

// RecordsReport tells whether the engine failed to answer any request.
type RecordsReport struct {
	Verified bool      `json:"verified" yaml:"verified"`
	Message  string    `json:"message" yaml:"message"`
	Failures []*Record `json:"failures,omitempty" yaml:"failures"`
}

// verify checks every stub against its quota and the history for engine
// errors (statuses above 600).
func verify(s *Session) Report {
	var failed, unused []*Stub
	for _, st := range s.Mocks {
		if !st.fulfilled() {
			failed = append(failed, st.copyState())
		}
		if st.hits() == 0 {
			unused = append(unused, st.copyState())
		}
	}
	var broken []*Record
	for _, r := range s.History {
		if r.Response.Status > 600 {
			broken = append(broken, r)
		}
	}

	rep := Report{SessionID: s.ID}
	rep.Mocks.Verified = len(failed) == 0
	rep.Mocks.AllUsed = len(unused) == 0
	rep.Mocks.Message = "All mocks match expectations"
	if !rep.Mocks.Verified || !rep.Mocks.AllUsed {
		rep.Mocks.Message = "Some mocks don't match expectations"
		if !rep.Mocks.Verified {
			rep.Mocks.Failures = failed
		}
		if !rep.Mocks.AllUsed {
			rep.Mocks.Unused = unused
		}
	}
	rep.History.Verified = len(broken) == 0
	rep.History.Message = "History is clean"
	if !rep.History.Verified {
		rep.History.Message = "There are errors in the history"
		rep.History.Failures = broken
	}
	return rep
}
