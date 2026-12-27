// Package templates holds the pages and the htmx fragments of the mock server,
// and what they show of its sessions.
package templates

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/assanoff/stend/internal/mock"
)

// MockEditorView is what the mock editor form shows: the stub being edited
// (or blank defaults for a new one) flattened into form fields.
type MockEditorView struct {
	Mode               string
	Request            mock.Expect
	Response           *mock.Reply
	Dynamic            *mock.Script
	Proxy              *mock.Forward
	Context            *mock.Quota
	Locked             bool
	HasMock            bool
	MockID             string
	MatcherOptions     []string
	TemplateEngines    []mock.Engine
	RequestHeaderRows  []MatcherRow
	QueryRows          []MatcherRow
	ResponseHeaderRows []HeaderRow
	ProxyHeaderRows    []HeaderRow
	BodyMatcher        string
	BodyValue          string
	BodyFields         string
	ResponseDelayMin   string
	ResponseDelayMax   string
	ProxyDelayMin      string
	ProxyDelayMax      string
}

// orDefault returns p, or a pointer to a fresh value when p is nil.
func orDefault[T any](p *T, def T) *T {
	if p != nil {
		return p
	}
	return &def
}

// BuildMockEditorView prepares the editor for st; nil means a new stub.
func BuildMockEditorView(st *mock.Stub) MockEditorView {
	view := MockEditorView{TemplateEngines: mock.Engines()}
	for _, op := range mock.Ops() {
		view.MatcherOptions = append(view.MatcherOptions, string(op))
	}
	var src mock.Stub
	if st != nil {
		src = *st
		view.HasMock = true
		if st.Meta != nil {
			view.Locked = st.Meta.Locked
			view.MockID = st.Meta.ID
		}
	}
	view.Mode = src.Kind()
	view.Request = src.Expect
	view.Response = orDefault(src.Reply, mock.Reply{Status: http.StatusOK})
	view.Dynamic = orDefault(src.Script, mock.Script{})
	view.Proxy = orDefault(src.Forward, mock.Forward{})
	view.Context = orDefault(src.Quota, mock.Quota{})

	view.RequestHeaderRows = matcherRows(view.Request.Headers)
	view.QueryRows = matcherRows(view.Request.Query)
	view.ResponseHeaderRows = headerRows(view.Response.Headers)
	view.ProxyHeaderRows = headerRows(view.Proxy.Headers)
	view.BodyMatcher, view.BodyValue = bodyMatcher(view.Request.Body)
	if body := view.Request.Body; body != nil {
		view.BodyFields = strings.Join(slices.Sorted(maps.Keys(body.Fields)), ", ")
	}
	view.ResponseDelayMin = durationText(view.Response.Delay.Min)
	view.ResponseDelayMax = durationText(view.Response.Delay.Max)
	view.ProxyDelayMin = durationText(view.Proxy.Delay.Min)
	view.ProxyDelayMax = durationText(view.Proxy.Delay.Max)
	return view
}

// Card accessors that tolerate stubs without a state, a quota or a fixed
// reply (an imported session may carry such stubs).

func stubID(st mock.Stub) string {
	if st.Meta == nil {
		return ""
	}
	return st.Meta.ID
}

func stubLocked(st mock.Stub) bool {
	return st.Meta != nil && st.Meta.Locked
}

func stubHits(st mock.Stub) int {
	if st.Meta == nil {
		return 0
	}
	return st.Meta.Hits
}

func stubTimes(st mock.Stub) int {
	if st.Quota == nil {
		return 0
	}
	return st.Quota.Times
}

// replyStatus returns the status of a fixed reply; 0 for a stub that
// renders or forwards its answer.
func replyStatus(st mock.Stub) int {
	if st.Reply == nil {
		return 0
	}
	return st.Reply.Status
}

// matchesAnything reports whether c is the "match anything" condition that
// Stub.Prepare puts in place of a blank method or path.
func matchesAnything(c mock.Cond) bool {
	return c.Arg == "" || (c.Op == "ShouldMatch" && c.Arg == ".*")
}

// condLabel is what a card shows for a method or path condition: its
// value, or anyLabel when it matches anything.
func condLabel(c mock.Cond, anyLabel string) string {
	if matchesAnything(c) {
		return anyLabel
	}
	return c.Arg
}

// condOp names the comparison of a condition when it is not the default
// equality (and not a match-anything), for the card's matcher hint.
func condOp(c mock.Cond) string {
	if c.Op == "" || c.Op == mock.DefaultOp || matchesAnything(c) {
		return ""
	}
	return string(c.Op)
}

// scriptEngine is the engine of a dynamic stub.
func scriptEngine(st mock.Stub) mock.Engine {
	if st.Script == nil {
		return ""
	}
	return st.Script.Engine
}

// forwardHost is the upstream of a proxy stub.
func forwardHost(st mock.Stub) string {
	if st.Forward == nil {
		return ""
	}
	return st.Forward.Host
}
