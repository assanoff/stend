package core

import (
	"log/slog"
	"net/http"
	"testing"

	"github.com/assanoff/stend/internal/golden"
)

// The error answers of the router and of the server's own routes stay as they
// are: the test suites of the projects assert on them (testdata/golden).
func TestErrorAnswers(t *testing.T) {
	config := &Config{Port: 8081, AllowHosts: []string{"example.com"}} // of httptest
	s := NewServer(config, slog.New(slog.DiscardHandler))
	golden.Answers(t, s.buildHandler(), []golden.Case{
		{Name: "router-not-found", Method: http.MethodGet, Target: "/no/such/page"},
		{Name: "router-api-not-found", Method: http.MethodGet, Target: "/api/nothing"},
		{Name: "router-method-not-allowed", Method: http.MethodPost, Target: "/api/info"},
		{Name: "router-method-not-allowed-root", Method: http.MethodDelete, Target: "/"},
		{Name: "assets-not-found", Method: http.MethodGet, Target: "/assets/no-such.js"},
		{Name: "sleep-bad-pause", Method: http.MethodGet, Target: "/api/sleep?pause=x"},
		{Name: "sleep-negative-pause", Method: http.MethodGet, Target: "/api/sleep?pause=-1"},
	})
}
