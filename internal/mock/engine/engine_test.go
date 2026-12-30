package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/assanoff/stend/internal/mock"
)

func newStore(t *testing.T, stubs ...*mock.Stub) *mock.Store {
	t.Helper()
	s := mock.NewStore(nil, 0, nil)
	for _, st := range stubs {
		if err := st.Prepare(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Add(s.CurrentID(), stubs...); err != nil {
		t.Fatal(err)
	}
	return s
}

func serve(h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
	return w
}

func TestStaticReplyWithDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newStore(t, &mock.Stub{
			Expect: mock.Expect{Method: mock.Equal("GET"), Path: mock.Equal("/hello")},
			Reply: &mock.Reply{Body: `{"hi":1}`, Delay: mock.Delay{Min: time.Second, Max: time.Second},
				Headers: mock.Headers{"X-A": {"1", "2"}}},
		})
		start := time.Now()
		w := serve(New(s, nil), "GET", "/hello?x=1", "")
		if time.Since(start) != time.Second {
			t.Fatalf("delay not applied: %v", time.Since(start))
		}
		if w.Code != 200 || w.Body.String() != `{"hi":1}` || len(w.Header()["X-A"]) != 2 {
			t.Fatalf("got %d %q %v", w.Code, w.Body, w.Header())
		}
		h, _ := s.History(s.CurrentID())
		if len(h) != 1 || h[0].Hit.MockType != "static" || h[0].Hit.Delay != "1s" {
			t.Fatalf("history %+v", h)
		}
		if h[0].Response.Body.(map[string]any)["hi"] != 1.0 {
			t.Fatalf("a JSON answer is recorded parsed: %#v", h[0].Response.Body)
		}
		if h[0].Request.Headers.Get("Host") == "" || h[0].Request.QueryParams.Get("x") != "1" {
			t.Fatalf("request not captured: %+v", h[0].Request)
		}
	})
}

func TestNoMatchAndExceeded(t *testing.T) {
	s := newStore(t, &mock.Stub{
		Expect: mock.Expect{Path: mock.Equal("/once")},
		Reply:  &mock.Reply{Status: 201},
		Quota:  &mock.Quota{Times: 1},
	})
	h := New(s, nil)
	if w := serve(h, "GET", "/once", ""); w.Code != 201 {
		t.Fatalf("first call: %d", w.Code)
	}
	w := serve(h, "GET", "/once", "")
	var body struct {
		Message string           `json:"message"`
		Nearest []map[string]any `json:"nearest"`
		Request map[string]any   `json:"request"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != StatusNoMatch || body.Message != msgExceeded || len(body.Nearest) != 1 ||
		body.Request["path"] != "/once" {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("content type %q", w.Header().Get("Content-Type"))
	}
	w = serve(h, "POST", "/other", "x")
	if w.Code != StatusNoMatch || !strings.HasPrefix(w.Body.String(),
		`{"message":"No mock found matching the request","request":{"path":"/other"`) {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	hist, _ := s.History(s.CurrentID())
	if len(hist) != 3 || hist[2].Hit != (mock.Hit{}) {
		t.Fatalf("an unmatched request is recorded without a stub: %+v", hist)
	}
}

func TestScriptFailureIsReleased(t *testing.T) {
	s := newStore(t, &mock.Stub{
		Expect: mock.Expect{Path: mock.Equal("/dyn")},
		Script: &mock.Script{Engine: mock.EngineGoTemplateJSON, Source: `{"body": "{{ .Request.Body.n }}"}`},
		Quota:  &mock.Quota{Times: 1},
	})
	h := New(s, nil)
	w := serve(h, "POST", "/dyn", `"not an object"`)
	if w.Code != StatusScriptFailed ||
		!strings.Contains(w.Body.String(), "Error during template engine execution: ") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	stubs, err := s.Stubs(s.CurrentID())
	if err != nil || len(stubs) != 1 || stubs[0].Meta.Hits != 0 {
		t.Fatalf("a failed render does not use the quota: %+v, %v", stubs, err)
	}
	hist, err := s.History(s.CurrentID())
	if err != nil || len(hist) != 1 || hist[0].Hit.MockType != "dynamic" ||
		hist[0].Hit.MockID == "" {
		t.Fatalf("the failure names the stub: %+v, %v", hist, err)
	}
	if w := serve(h, "POST", "/dyn", `{"n": 5}`); w.Code != 200 || w.Body.String() != "5" {
		t.Fatalf("got %d %q", w.Code, w.Body)
	}
}

// TestLargeInteger: an id over 2^53 is the same id to a condition, to a template
// and in the history.
func TestLargeInteger(t *testing.T) {
	const id = "9007199254740993"
	s := newStore(t, &mock.Stub{
		Expect: mock.Expect{Body: &mock.BodyCond{
			Fields: map[string]mock.Cond{"id": mock.Equal(id)}}},
		Script: &mock.Script{Engine: mock.EngineGoTemplateJSON,
			Source: `{"body": {"id": {{ .Request.Body.id }}, "n": {{ printf "%.0f" .Request.Body.n }}}}`},
	})
	w := serve(New(s, nil), "POST", "/", `{"id": `+id+`, "n": 5}`)
	if want := `{"id":` + id + `,"n":5}`; w.Code != 200 || w.Body.String() != want {
		t.Fatalf("got %d %s, want %s", w.Code, w.Body, want)
	}
	hist, err := s.History(s.CurrentID())
	if err != nil || len(hist) != 1 {
		t.Fatalf("history has %d records, %v; want 1", len(hist), err)
	}
	for name, body := range map[string]any{
		"request": hist[0].Request.Body, "response": hist[0].Response.Body} {
		data, err := json.Marshal(body)
		if err != nil || !strings.Contains(string(data), id) {
			t.Errorf("%s in the history = %s, %v; want the id %s", name, data, err, id)
		}
	}
}

func TestForward(t *testing.T) {
	upstream := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Seen", r.Header.Get("Authorization")+" "+r.URL.RawQuery)
		w.WriteHeader(418)
		_, _ = w.Write([]byte("teapot"))
	}))
	// Loopback, not the in-memory network: a forward dials through a client of
	// its own, and /down needs a refused TCP connection.
	upstream.Start()
	s := newStore(t, &mock.Stub{
		Expect:  mock.Expect{Path: mock.Equal("/up")},
		Forward: &mock.Forward{Host: upstream.URL, Headers: mock.Headers{"Authorization": {"t"}}},
	}, &mock.Stub{
		Expect:  mock.Expect{Path: mock.Equal("/down")},
		Forward: &mock.Forward{Host: "http://127.0.0.1:1"},
	})
	h := New(s, nil)
	w := serve(h, "GET", "/up?a=1", "")
	if w.Code != 418 || w.Body.String() != "teapot" || w.Header().Get("X-Seen") != "t a=1" {
		t.Fatalf("got %d %q %v", w.Code, w.Body, w.Header())
	}
	if w := serve(h, "GET", "/down", ""); w.Code != StatusForwardFailed {
		t.Fatalf("got %d", w.Code)
	}
}

func TestPanicIsAnEmpty500(t *testing.T) {
	h := guard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	if w := serve(h, "GET", "/bad", ""); w.Code != 500 || w.Body.Len() != 0 {
		t.Fatalf("got %d %q", w.Code, w.Body)
	}
}

// TestImpossibleStatus: a status net/http panics on, of a stub or of a script,
// is a 601 with the reason in the answer and in the history, where verify finds
// it. It used to be an empty 500 that the history did not have. The stub keeps
// its quota.
func TestImpossibleStatus(t *testing.T) {
	for _, status := range []int{-1, 42, 99, 1000} {
		for kind, st := range map[string]*mock.Stub{
			"static": {Reply: &mock.Reply{Status: status,
				Headers: mock.Headers{"X-Stub": {"1"}}}},
			"dynamic": {Script: &mock.Script{Engine: mock.EngineGoTemplateJSON,
				Source: fmt.Sprintf(`{"status": %d}`, status)}},
		} {
			st.Expect.Path, st.Quota = mock.Equal("/bad"), &mock.Quota{Times: 1}
			s := newStore(t, st)
			w := serve(New(s, nil), "GET", "/bad", "")
			want := fmt.Sprintf(`{"message":"The mock has a status HTTP does not have: %d",`, status)
			if w.Code != StatusScriptFailed || !strings.HasPrefix(w.Body.String(), want) ||
				w.Header().Get("X-Stub") != "" {
				t.Errorf("%s %d: got %d %s %v", kind, status, w.Code, w.Body, w.Header())
			}
			hist, err := s.History(s.CurrentID())
			if err != nil || len(hist) != 1 || hist[0].Hit.MockType != kind ||
				hist[0].Response.Status != StatusScriptFailed {
				t.Errorf("%s %d: history %+v, %v", kind, status, hist, err)
			}
			if rep, err := s.Verify(""); err != nil || rep.History.Verified {
				t.Errorf("%s %d: verified %+v, %v", kind, status, rep, err)
			}
			if stubs, err := s.Stubs(s.CurrentID()); err != nil || stubs[0].Meta.Hits != 0 {
				t.Errorf("%s %d: the quota is used: %+v, %v", kind, status, stubs, err)
			}
		}
	}
	for _, status := range []int{200, 599, 999} {
		s := newStore(t, &mock.Stub{Reply: &mock.Reply{Status: status}})
		if w := serve(New(s, nil), "GET", "/any", ""); w.Code != status {
			t.Errorf("status %d: got %d", status, w.Code)
		}
	}
}

// luaStub answers GET /lua with a script.
func luaStub(src string) *mock.Stub {
	return &mock.Stub{
		Expect: mock.Expect{Path: mock.Equal("/lua")},
		Script: &mock.Script{Engine: mock.EngineLua, Source: src},
	}
}

// TestLuaTableInItself: a table that has itself inside is an answer or a 601,
// not a stack overflow, which no recover stops.
func TestLuaTableInItself(t *testing.T) {
	const cycle = "a table that has itself inside"
	for _, tt := range []struct {
		name, src string
		status    int
		body      string // the answer has it
	}{
		{"its own metatable", `local r = {status = 201, body = "ok"}
r.__index = r
return r`, 201, "ok"},
		{"the globals", `return _G`, 200, ""},
		{"headers", `local h = {}
h.A = h
return {headers = h}`, StatusScriptFailed, cycle},
		{"a list of headers", `local h = {}
h[1] = h
return {headers = h}`, StatusScriptFailed, cycle},
		{"delay", `local d = {}
d.value = d
return {delay = d}`, StatusScriptFailed, cycle},
		{"one table twice", `local v = {"a"}
return {headers = {A = v, B = v}, body = "ok"}`, 200, "ok"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := serve(New(newStore(t, luaStub(tt.src)), nil), "GET", "/lua", "")
			if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.body) {
				t.Errorf("got %d %s, want %d with %q", w.Code, w.Body, tt.status,
					tt.body)
			}
		})
	}
}

// TestLuaEndless: a script that does not end is stopped, at its limit or when
// the client leaves, and the history has the call.
func TestLuaEndless(t *testing.T) {
	for _, tt := range []struct {
		name  string
		leave time.Duration // the client leaves after it; 0 is a client that waits
		want  string
	}{
		{"limit", 0, "ran longer than"},
		{"client left", 50 * time.Millisecond, "context deadline exceeded"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t, luaStub(`while true do pcall(function() while true do end end) end`))
			ctx := t.Context()
			if tt.leave > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.leave)
				defer cancel()
			}
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				New(s, nil).ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/lua", nil))
			}()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("the script still runs after 20s")
			}
			if w.Code != StatusScriptFailed || !strings.Contains(w.Body.String(), tt.want) {
				t.Errorf("got %d %s, want %d with %q", w.Code, w.Body,
					StatusScriptFailed, tt.want)
			}
			if hist, err := s.History(s.CurrentID()); err != nil || len(hist) != 1 {
				t.Errorf("history has %d records, %v; want 1", len(hist), err)
			}
		})
	}
}
