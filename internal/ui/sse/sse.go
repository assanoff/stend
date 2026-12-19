// Package sse writes the server-sent events of the stend pages the way the htmx
// SSE extension (hx-sse.js) swaps them: unnamed messages of HTML.
//
// A run view streams with hx-get on load, its target the log and its swap
// beforeend (templates: hx-target="find [data-sse-log]"): a message is a line
// of the log (Line) or several (Lines), and a part of the run, its summary,
// report link or details, goes to its place out of band (Part). Being a plain
// request, the stream of the sidecar's run view is never reconnected: a run is
// not started again. The run page of stend server follows a run with
// hx-sse:connect the same way (internal/server, events.go).
package sse

import (
	"fmt"
	"html"
	"net/http"
	"strings"
)

// Start sets the headers of an event stream and sends them at once: htmx waits
// for them before it reads the stream, and a step may take long to say a word.
func Start(w http.ResponseWriter) *http.ResponseController {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	return rc
}

// Message writes one unnamed message of markup, split into data: lines, and
// flushes it.
func Message(w http.ResponseWriter, rc *http.ResponseController, markup string) {
	for line := range strings.SplitSeq(strings.TrimRight(markup, "\n"), "\n") {
		fmt.Fprintf(w, "data: %s\n", line)
	}
	fmt.Fprint(w, "\n")
	_ = rc.Flush()
}

// Line appends text, escaped, to the log of the run view.
func Line(w http.ResponseWriter, rc *http.ResponseController, text string) {
	Message(w, rc, "<div>"+html.EscapeString(text)+"</div>")
}

// Lines appends lines, each escaped, to the log of the run view in one
// message: a page takes a burst of output in one swap. A line holds no
// line break.
func Lines(w http.ResponseWriter, rc *http.ResponseController, lines []string) {
	Message(w, rc, LinesHTML(lines))
}

// LinesHTML is the markup of lines in a log, as Lines sends them: a <div>
// of each, escaped, one under the other. A page that shows a log before
// its stream adds to it renders it so.
func LinesHTML(lines []string) string {
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("<div>" + html.EscapeString(l) + "</div>")
	}
	return b.String()
}

// Part puts markup into the part of the run view marked data-sse-<name>
// (summary, report, done), out of band.
func Part(w http.ResponseWriter, rc *http.ResponseController, name, markup string) {
	Message(w, rc, `<div hx-swap-oob="innerHTML:find [data-sse-`+name+`]">`+markup+"</div>")
}
