package scenario

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/plugins/scenario/templates"
)

// TestRunViewStreams: the run of a bundle loads its stream with htmx (hx-get on
// load), the lines going to the log.
func TestRunViewStreams(t *testing.T) {
	var b strings.Builder
	if err := templates.RunView("/api/scenario/events?path=x").Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`hx-get="/api/scenario/events?path=x"`, `hx-trigger="load"`, `hx-target="find [data-sse-log]"`,
		"data-sse-log", "data-sse-done",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("run view = %s\nwant %q in it", b.String(), want)
		}
	}
}

// TestStreamError: a bundle that cannot run says why in the result of the run
// view, as a message htmx swaps out of band (no named event).
func TestStreamError(t *testing.T) {
	m := newModule(t.TempDir())
	rec := httptest.NewRecorder()

	m.events(rec, httptest.NewRequest("GET", "/api/scenario/events?service=none&path=x", nil))

	got := rec.Body.String()
	if strings.Contains(got, "event:") {
		t.Errorf("stream %q has a named event: htmx swaps only unnamed messages", got)
	}
	if !strings.HasPrefix(got, `data: <div hx-swap-oob="innerHTML:find [data-sse-done]"><div class="alert alert-error">`) {
		t.Errorf("stream = %q, want the error in the result of the run view", got)
	}
}
