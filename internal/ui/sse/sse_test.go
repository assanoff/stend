package sse

import (
	"net/http/httptest"
	"testing"
)

// TestMessages: a message is unnamed and keeps a line of its own per line of
// markup; a log line is escaped; a part swaps into its place out of band.
func TestMessages(t *testing.T) {
	rec := httptest.NewRecorder()
	rc := Start(rec)

	Message(rec, rc, "<p>a</p>\n<p>b</p>\n")
	Line(rec, rc, "GET /x?a=1&b=<2>")
	Part(rec, rc, "summary", "<span>ok</span>")

	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q", ct)
	}
	want := "data: <p>a</p>\ndata: <p>b</p>\n\n" +
		"data: <div>GET /x?a=1&amp;b=&lt;2&gt;</div>\n\n" +
		`data: <div hx-swap-oob="innerHTML:find [data-sse-summary]"><span>ok</span></div>` + "\n\n"
	if got := rec.Body.String(); got != want {
		t.Errorf("stream =\n%q\nwant\n%q", got, want)
	}
}

// TestLines: lines go in one message, each escaped in a line of its own,
// as Line writes one.
func TestLines(t *testing.T) {
	rec := httptest.NewRecorder()
	rc := Start(rec)

	Lines(rec, rc, []string{"up <app>", "", "a & b"})

	want := "data: <div>up &lt;app&gt;</div>\ndata: <div></div>\n" +
		"data: <div>a &amp; b</div>\n\n"
	if got := rec.Body.String(); got != want {
		t.Errorf("stream =\n%q\nwant\n%q", got, want)
	}
}

// TestLinesHTML: the markup of lines is what a page gets of a message of
// Lines: its data lines joined.
func TestLinesHTML(t *testing.T) {
	got := LinesHTML([]string{"up <app>", "", "a & b"})
	want := "<div>up &lt;app&gt;</div>\n<div></div>\n<div>a &amp; b</div>"
	if got != want {
		t.Errorf("LinesHTML = %q, want %q", got, want)
	}
	if got := LinesHTML(nil); got != "" {
		t.Errorf("LinesHTML(nil) = %q, want none", got)
	}
}
