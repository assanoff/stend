package core

import (
	"context"
	"log/slog"
	"net/http"
	"testing"

	"github.com/assanoff/skit/worker"
)

// fakePlugin is a plugin with no streams.
type fakePlugin struct{ name string }

func (p *fakePlugin) Name() string                       { return p.name }
func (p *fakePlugin) DisplayName() string                { return p.name }
func (p *fakePlugin) Description() string                { return "" }
func (p *fakePlugin) Icon() string                       { return "" }
func (p *fakePlugin) Initialize(PluginConfig) error      { return nil }
func (p *fakePlugin) HasUI() bool                        { return false }
func (p *fakePlugin) Install(func(string, http.Handler)) {}
func (p *fakePlugin) UIPath() string                     { return "" }
func (p *fakePlugin) HealthCheck() error                 { return nil }
func (p *fakePlugin) Close() error                       { return nil }

// streamPlugin is a plugin holding long-lived streams (SSE).
type streamPlugin struct {
	fakePlugin
	closed int
}

func (p *streamPlugin) CloseStreams() { p.closed++ }

// TestStreamsStop: the streams runnable waits for the shutdown, then ends the
// streams of every plugin holding some.
func TestStreamsStop(t *testing.T) {
	r := newRegistry(slog.New(slog.DiscardHandler))
	hurl := &streamPlugin{name: "hurl"}
	for _, p := range []Plugin{hurl, &fakePlugin{name: "querier"}} {
		if err := r.register(p); err != nil {
			t.Fatal(err)
		}
	}
	s := streams{registry: r}
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan error, 1)
	go func() { started <- s.Start(ctx) }()

	cancel()

	if err := <-started; err != nil {
		t.Errorf("Start = %v, want nil on shutdown", err)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Errorf("Stop = %v", err)
	}
	if hurl.closed != 1 {
		t.Errorf("streams of hurl closed %d times, want 1", hurl.closed)
	}
}

// TestStreamsStopFirst: the streams stop before the HTTP server (stopped LIFO),
// so the server drains no open stream and stops at once.
func TestStreamsStopFirst(t *testing.T) {
	s := NewServer(&Config{}, nil)
	var srv worker.Runnable = streams{}

	got := s.runnables(srv)

	if len(got) != 2 || got[0] != srv {
		t.Fatalf("runnables = %v, want the HTTP server first", got)
	}
	if _, ok := got[1].(streams); !ok {
		t.Errorf("last runnable = %T, want streams (stopped first)", got[1])
	}
}
