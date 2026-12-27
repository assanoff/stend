// Package sse writes the server-sent events of the stend pages the way the htmx
// SSE extension (hx-sse.js) swaps them: unnamed messages of HTML.
//
// A run view streams with hx-get on load, its target the log and its swap
// beforeend (templates: hx-target="find [data-sse-log]"): a message is a line
// of the log (Line), and a part of the run, its summary, report link or
// details, goes to its place out of band (Part). Being a plain request, the
// stream of the sidecar's run view is never reconnected: a run is not started
// again. The run page of stend server connects with hx-sse:connect and takes
// parts only (internal/server, events.go).
//
// The errors of the writes are dropped: they say that the page has gone, which
// ends the context of its request, and that is what stops the caller.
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
		_, _ = fmt.Fprintf(w, "data: %s\n", line)
	}
	_, _ = fmt.Fprint(w, "\n")
	_ = rc.Flush()
}

// Line appends text, escaped, to the log of the run view.
func Line(w http.ResponseWriter, rc *http.ResponseController, text string) {
	Message(w, rc, "<div>"+html.EscapeString(text)+"</div>")
}

// Part puts markup into the part of the run view marked data-sse-<name>
// (summary, report, done), out of band.
func Part(w http.ResponseWriter, rc *http.ResponseController, name, markup string) {
	Message(w, rc, `<div hx-swap-oob="innerHTML:find [data-sse-`+name+`]">`+markup+"</div>")
}
