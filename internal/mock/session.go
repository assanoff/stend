package mock

import (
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

// Summary identifies a session without its content.
type Summary struct {
	ID   string    `json:"id" yaml:"id"`
	Name string    `json:"name" yaml:"name"`
	Date time.Time `json:"date" yaml:"date"`
}

// clone copies the session with its own stub and history lists. Stubs are
// copied with their state, records are shared (they never change).
func (s *Session) clone() *Session {
	c := *s
	c.History = slices.Clone(s.History)
	if c.History == nil {
		c.History = []*Record{}
	}
	c.Mocks = copyStubs(s.Mocks)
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
	var path *regexp.Regexp
	if f.Path != "" {
		path, _ = regexp.Compile(f.Path)
	}
	out := []*Record{}
	for _, r := range records {
		pathOK := path == nil || path.MatchString(r.Request.Path)
		methodOK := f.Method == "" || strings.EqualFold(r.Request.Method, f.Method)
		statusOK := f.Status <= 0 || r.Response.Status == f.Status
		failedOK := !f.OnlyFailed || r.Response.Status >= 400
		if !pathOK || !methodOK || !statusOK || !failedOK {
			continue
		}
		out = append(out, r)
		if len(out) == f.Limit {
			break
		}
	}
	return out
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

	mocks := StubsReport{
		Verified: len(failed) == 0,
		AllUsed:  len(unused) == 0,
		Message:  "All mocks match expectations",
		Failures: failed,
		Unused:   unused,
	}
	if !mocks.Verified || !mocks.AllUsed {
		mocks.Message = "Some mocks don't match expectations"
	}
	history := RecordsReport{Verified: len(broken) == 0, Message: "History is clean", Failures: broken}
	if !history.Verified {
		history.Message = "There are errors in the history"
	}
	return Report{SessionID: s.ID, Mocks: mocks, History: history}
}
