package cli

import (
	"testing"

	"github.com/assanoff/stend/internal/core"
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
