package core

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// actingPlugin counts the requests it gets.
type actingPlugin struct {
	fakePlugin
	requests int
}

func (p *actingPlugin) Install(handle func(string, http.Handler)) {
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { p.requests++ })
	handle("POST /api/acting/run", h)
	handle("GET /api/acting/events", h)
	handle("GET /api/acting", h)
}

// A page of another site, open in a browser on the machine of the stand, does
// not reach the plugins; the pages of stend, curl and hurl do.
func TestForeignPage(t *testing.T) {
	const run, events, page = "/api/acting/run", "/api/acting/events", "/api/acting"
	for _, tt := range []struct {
		name, method, path string
		header             map[string]string
		status             int
	}{
		{"a post of another site", "POST", run, map[string]string{
			"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"},
			http.StatusForbidden},
		{"a post of an old browser", "POST", run, map[string]string{
			"Origin": "https://evil.example"}, http.StatusForbidden},
		{"a read of another site that acts", "GET", events, map[string]string{
			"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"a post of a page on another port", "POST", run, map[string]string{
			"Sec-Fetch-Site": "same-site", "Origin": "http://127.0.0.1:3000"},
			http.StatusForbidden},
		{"a post of the page of stend", "POST", run, map[string]string{
			"Sec-Fetch-Site": "same-origin", "Origin": "http://127.0.0.1:8081"},
			http.StatusOK},
		{"a link to stend", "GET", page, map[string]string{
			"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate",
			"Sec-Fetch-Dest": "document"}, http.StatusOK},
		{"curl or hurl", "POST", run, nil, http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := NewServer(&Config{Port: 8081}, slog.New(slog.DiscardHandler))
			p := &actingPlugin{name: "acting"}
			if err := s.RegisterPlugin(p, nil); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequestWithContext(t.Context(), tt.method,
				"http://127.0.0.1:8081"+tt.path, http.NoBody)
			for k, v := range tt.header {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			s.buildHandler().ServeHTTP(w, r)
			if w.Code != tt.status || (p.requests > 0) != (tt.status == http.StatusOK) {
				t.Errorf("got %d %s, the plugin got %d requests; want %d",
					w.Code, w.Body, p.requests, tt.status)
			}
		})
	}
}

// TestForeignHost: a site that points its own name at this machine does not
// reach the plugins or the pages, though its page is of the same origin as the
// request; a name that is allowed does.
func TestForeignHost(t *testing.T) {
	const run, page = "/api/acting/run", "/api/acting"
	allow := []string{"Stend.Example.com", " tests.example.com:8443"}
	for _, tt := range []struct {
		host   string
		allow  []string
		status int
	}{
		{"evil.example:8081", nil, http.StatusMisdirectedRequest},
		{"evil.example:8081", allow, http.StatusMisdirectedRequest},
		{"a.stend.example.com", allow, http.StatusMisdirectedRequest},
		{"stend.example.com", nil, http.StatusMisdirectedRequest},
		{"stend.example.com", allow, http.StatusOK},
		{"tests.example.com", allow, http.StatusOK},
		{"127.0.0.1:8081", nil, http.StatusOK},
		{"orders.localhost:7070", nil, http.StatusOK},
		{"stend:8081", nil, http.StatusOK},
	} {
		s := NewServer(LoadConfig(Options{Port: 8081, AllowHosts: tt.allow}),
			slog.New(slog.DiscardHandler))
		p := &actingPlugin{name: "acting"}
		if err := s.RegisterPlugin(p, nil); err != nil {
			t.Fatal(err)
		}
		h := s.buildHandler()
		for _, req := range [][2]string{{"POST", run}, {"GET", page}} {
			r := httptest.NewRequestWithContext(t.Context(), req[0],
				"http://"+tt.host+req[1], http.NoBody)
			r.Header.Set("Origin", "http://"+tt.host)
			w := httptest.NewRecorder()
			p.requests = 0
			h.ServeHTTP(w, r)
			if w.Code != tt.status || (p.requests > 0) != (tt.status == http.StatusOK) {
				t.Errorf("%s %s of %q, allowed %q: got %d %s, want %d", req[0],
					req[1], tt.host, tt.allow, w.Code, w.Body, tt.status)
			}
			if w.Code != http.StatusOK && !strings.Contains(w.Body.String(), "--allow-host") {
				t.Errorf("the answer does not say how to allow the name: %s", w.Body)
			}
		}
	}
}
