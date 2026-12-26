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
