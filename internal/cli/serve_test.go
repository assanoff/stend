package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/assanoff/stend/internal/core"
	hurlmod "github.com/assanoff/stend/internal/plugins/hurl"
	"github.com/assanoff/stend/internal/plugins/mockserver"
	"github.com/assanoff/stend/internal/plugins/querier"
	scenariomod "github.com/assanoff/stend/internal/plugins/scenario"
)

// TestSelfURL: stend serve calls its own API where it listens; every address
// includes localhost, another address of the machine does not.
func TestSelfURL(t *testing.T) {
	for host, want := range map[string]string{
		"127.0.0.1": "http://127.0.0.1:8081",
		"0.0.0.0":   "http://localhost:8081",
		"::":        "http://localhost:8081",
		"192.0.2.1": "http://192.0.2.1:8081",
		"::1":       "http://[::1]:8081",
	} {
		if got := selfURL(&core.Config{Host: host, Port: 8081}); got != want {
			t.Errorf("selfURL of %s = %s, want %s", host, got, want)
		}
	}
}

// The page that /api/plugins gives for a module is a route of the module.
func TestUIPathIsRoute(t *testing.T) {
	for _, p := range []core.Plugin{hurlmod.New(t.TempDir(), ""),
		scenariomod.New(t.TempDir()), mockserver.New(), querier.New(nil)} {
		t.Run(p.Name(), func(t *testing.T) {
			mux := http.NewServeMux()
			p.Install(mux.Handle)
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, p.UIPath(), http.NoBody)
			if _, pattern := mux.Handler(r); !p.HasUI() || pattern == "" {
				t.Errorf("HasUI %v, no route GET %s", p.HasUI(), p.UIPath())
			}
		})
	}
}
