package engine

import (
	"encoding/json"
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
	s := newStore(t, &mock.Stub{
		Expect: mock.Expect{Path: mock.Equal("/bad")},
		Reply:  &mock.Reply{Status: 42},
	})
	w := serve(New(s, nil), "GET", "/bad", "")
	if w.Code != 500 || w.Body.Len() != 0 {
		t.Fatalf("got %d %q", w.Code, w.Body)
	}
	if hist, _ := s.History(s.CurrentID()); len(hist) != 0 {
		t.Fatal("a crashed answer is not recorded")
	}
}
