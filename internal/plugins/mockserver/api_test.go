package mockserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/mock"
)

// newTestPlugin wires the plugin routes without starting the mock port.
func newTestPlugin(t *testing.T, sourceFile string) (*Plugin, http.Handler) {
	t.Helper()
	p := &Plugin{sourceFile: sourceFile}
	p.store = mock.NewStore(nil, 0, nil)
	p.admin = &admin{store: p.store}
	p.ui = &ui{store: p.store, status: p.loadStatus, sourceFile: sourceFile,
		sync: p.syncSourceFile}
	mux := http.NewServeMux()
	p.Install(func(pattern string, h http.Handler) { mux.Handle(pattern, h) })
	return p, mux
}

func do(h http.Handler, method, target, contentType, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestHistoryWireFormat(t *testing.T) {
	p, h := newTestPlugin(t, "")
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	rec := &mock.Record{
		Hit: mock.Hit{MockID: "abc123xyz", MockType: "static"},
		Request: mock.Incoming{Path: "/x", Method: "POST", Origin: "10.0.0.1",
			BodyString: `{"a":"<b>"}`, Body: map[string]any{"a": "<b>"},
			QueryParams: url.Values{}, Headers: http.Header{"Host": {"h"}}, Date: at},
		Response: mock.Outgoing{Status: 200, Body: "", Headers: http.Header{}, Date: at},
	}
	if err := p.store.Append(p.store.CurrentID(), rec); err != nil {
		t.Fatal(err)
	}
	w := do(h, "GET", "/api/mockserver/api/history", "", "")
	want := `[
    {
        "context": {
            "mock_id": "abc123xyz",
            "mock_type": "static"
        },
        "request": {
            "path": "/x",
            "method": "POST",
            "origin": "10.0.0.1",
            "body_string": "{\"a\":\"<b>\"}",
            "body": {
                "a": "<b>"
            },
            "headers": {
                "Host": [
                    "h"
                ]
            },
            "date": "2026-01-02T03:04:05Z"
        },
        "response": {
            "status": 200,
            "body": "",
            "date": "2026-01-02T03:04:05Z"
        }
    }
]
`
	want = strings.NewReplacer(`<`, `\`+`u003c`, `>`, `\`+`u003e`).Replace(want)
	if w.Code != 200 || w.Body.String() != want {
		t.Fatalf("got %d\n%s\nwant\n%s", w.Code, w.Body, want)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=UTF-8" {
		t.Fatalf("content type %q", ct)
	}

	w = do(h, "GET", "/api/mockserver/api/history?status=404", "", "")
	if w.Body.String() != "[]\n" {
		t.Fatalf("no match is an empty list: %q", w.Body)
	}
	if w := do(h, "GET", "/api/mockserver/api/history?session=nope", "", ""); w.Code != 404 ||
		w.Body.String() != `{"message":"session not found"}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestAdminMutations(t *testing.T) {
	_, h := newTestPlugin(t, "")
	w := do(h, "POST", "/api/mockserver/api/mocks", "application/json",
		`[{"request":{"method":"GET","path":"/a"},"response":{"status":200}}]`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"times_count": 0`) {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/api/mockserver/api/mocks", "application/json",
		`[{"request":{"path":"/n"}}]`); w.Code != 400 ||
		!strings.Contains(w.Body.String(), "must define at least a response") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if w := do(h, "DELETE", "/api/mockserver/api/mocks/nope", "", ""); w.Code != 404 ||
		w.Body.String() != `{"message":"mock not found"}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/api/mockserver/api/mocks/lock", "application/json",
		`{"ids":["x"]}`); w.Code != 400 {
		t.Fatalf("the lock body is a list of IDs: %d", w.Code)
	}
	if w := do(h, "POST", "/api/mockserver/api/mocks/lock", "text/html", `x`); w.Code != 415 {
		t.Fatalf("got %d", w.Code)
	}
	if w := do(h, "POST", "/api/mockserver/api/mocks/lock", "application/json", `["x"]`); w.Code != 200 ||
		w.Body.String() != `[]` {
		t.Fatalf("got %d %q", w.Code, w.Body)
	}
	if w := do(h, "POST", "/api/mockserver/api/reset", "", ""); w.Body.String() !=
		`{"message":"Reset successful"}` {
		t.Fatalf("got %q", w.Body)
	}
	if w := do(h, "GET", "/api/mockserver/api/sessions", "", ""); w.Body.String() != "[]\n" {
		t.Fatalf("no session after a reset: %q", w.Body)
	}
	if w := do(h, "PUT", "/api/mockserver/api/sessions", "", `{"id":"nope","name":"x"}`); w.Code != 404 {
		t.Fatalf("got %d", w.Code)
	}
	w = do(h, "GET", "/api/mockserver/api/sessions/export", "", "")
	if w.Header().Get("Content-Disposition") != `attachment; filename="sessions.json"` {
		t.Fatalf("got %q", w.Header().Get("Content-Disposition"))
	}
	w = do(h, "GET", "/api/mockserver/api/mocks", "", "")
	if w.Body.String() != "[]\n" {
		t.Fatalf("got %q", w.Body)
	}
	r := httptest.NewRequest("POST", "/api/mockserver/api/sessions/verify", nil)
	r.Header.Set("Accept", "application/x-yaml")
	yw := httptest.NewRecorder()
	h.ServeHTTP(yw, r)
	body, _ := io.ReadAll(yw.Body)
	if yw.Header().Get("Content-Type") != "application/x-yaml" ||
		!strings.Contains(string(body), "sessionid: ") || !strings.Contains(string(body), "failures: []") {
		t.Fatalf("YAML keeps the historic keys:\n%s", body)
	}
}

func TestFileFirstSkipsEphemeralStubs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mocks.yml")
	file := "- request:\n    method: GET\n    path: /file\n  response:\n    status: 200\n"
	if err := os.WriteFile(path, []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	p, h := newTestPlugin(t, path)
	if w := do(h, "POST", "/api/mockserver/mocks/reload", "", ""); w.Code != 200 {
		t.Fatalf("reload: %d", w.Code)
	}
	do(h, "POST", "/api/mockserver/api/mocks", "application/json",
		`[{"request":{"method":"GET","path":"/fixture"},"response":{"status":200}}]`)
	if got, _ := os.ReadFile(path); string(got) != file {
		t.Fatalf("the JSON namespace does not write the file:\n%s", got)
	}
	w := do(h, "POST", "/api/mockserver/mocks", "application/json",
		`[{"request":{"method":"GET","path":"/ui"},"response":{"status":201}}]`)
	if w.Code != 200 {
		t.Fatalf("ui add: %d %s", w.Code, w.Body)
	}
	got, _ := os.ReadFile(path)
	want := file + "- request:\n    path: /ui\n    method: GET\n  response:\n    status: 201\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if len(p.ephemeral) != 1 {
		t.Fatalf("the fixture stays ephemeral: %v", p.ephemeral)
	}
}

// An import with an id that cannot name a directory is refused, by the API and
// by the UI, and the sessions stay as they were.
func TestImportRefusesSessionID(t *testing.T) {
	const form = "application/x-www-form-urlencoded"
	for _, id := range []string{"../..", "/abs", "a/b", `a\\b`, "", ".", "sessions.yml"} {
		t.Run(id, func(t *testing.T) {
			p, h := newTestPlugin(t, "")
			current := p.store.CurrentID()
			body := `[{"id":"ok"},{"id":"` + id + `"}]`
			for _, w := range []*httptest.ResponseRecorder{
				do(h, "POST", "/api/mockserver/api/sessions/import", "application/json", body),
				do(h, "POST", "/api/mockserver/fragments/import", form,
					url.Values{"payload": {body}}.Encode()),
			} {
				if w.Code != http.StatusBadRequest ||
					!strings.Contains(w.Body.String(), "names a directory") {
					t.Errorf("answer %d %s, want 400 and what an id is", w.Code, w.Body)
				}
			}
			got := p.store.Summaries()
			if len(got) != 1 || got[0].ID != current {
				t.Errorf("sessions = %+v, want only %s", got, current)
			}
		})
	}
}

// The import page says why it could not read an export or an upload.
func TestImportTellsReason(t *testing.T) {
	const form = "application/x-www-form-urlencoded"
	paste := func(text string) string {
		return url.Values{"payload": {text}}.Encode()
	}
	for name, tt := range map[string]struct{ contentType, body, want string }{
		"yaml": {form, paste("- id: a\n  mocks: {\n"), "line 2"},
		"json": {form, paste(`[{"id": {}}]`), "/0/id"},
		"cut upload": {"multipart/form-data; boundary=b",
			"--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.yaml\"\r\n\r\n- id",
			"read the upload"},
		"nothing": {form, paste(" "), "Upload a file or paste the data"},
	} {
		t.Run(name, func(t *testing.T) {
			_, h := newTestPlugin(t, "")
			w := do(h, "POST", "/api/mockserver/fragments/import", tt.contentType, tt.body)
			if !strings.Contains(w.Body.String(), tt.want) {
				t.Errorf("no %q in the answer: %d %s", tt.want, w.Code, w.Body)
			}
		})
	}
}

// TestAddMocksRefusedChangesNothing: a list with a mock that is not valid
// neither resets the session nor starts the one it names.
func TestAddMocksRefusedChangesNothing(t *testing.T) {
	const good = `[{"request":{"path":"/a"},"response":{"status":200}}]`
	const bad = `[{"request":{"path":"/b"}}]`
	for _, query := range []string{"reset=true", "session=orders"} {
		t.Run(query, func(t *testing.T) {
			p, h := newTestPlugin(t, "")
			const route = "/api/mockserver/api/mocks"
			if w := do(h, "POST", route, "application/json", good); w.Code != 200 {
				t.Fatalf("add a mock: %d %s", w.Code, w.Body)
			}
			before := p.store.CurrentID()
			w := do(h, "POST", route+"?"+query, "application/json", bad)
			if w.Code != http.StatusBadRequest {
				t.Errorf("a bad mock: got %d %s, want 400", w.Code, w.Body)
			}
			if got := p.store.CurrentID(); got != before {
				t.Errorf("current session %q, want still %q", got, before)
			}
			if got := len(p.store.Current().Mocks); got != 1 {
				t.Errorf("got %d mocks, want the one that was there", got)
			}
		})
	}
}
