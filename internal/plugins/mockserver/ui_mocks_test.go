package mockserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/mock"
)

// editorJSON is the flat JSON object the mock editor posts through htmx
// (hx-encoding="application/json").
func editorJSON(t *testing.T, fields map[string]string) string {
	t.Helper()
	fields["form_version"] = "v2"
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// onlyStub returns the single stub of the current session.
func onlyStub(t *testing.T, p *Plugin) *mock.Stub {
	t.Helper()
	stubs := p.store.Current().Mocks
	if len(stubs) != 1 {
		t.Fatalf("want one stub, got %d", len(stubs))
	}
	return stubs[0]
}

func TestEditorCreatesAndUpdatesMock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mocks.yml")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p, h := newTestPlugin(t, path)

	w := do(h, "POST", "/api/mockserver/fragments/mock", "application/json", editorJSON(t,
		map[string]string{"request.method.value": "GET", "request.path.value": "/x",
			"response.status": "201", "response.body": "made"}))
	if w.Code != 200 || w.Header().Get("HX-Trigger") != "session-data-updated" {
		t.Fatalf("create: %d %q %s", w.Code, w.Header().Get("HX-Trigger"), w.Body)
	}
	st := onlyStub(t, p)
	if st.Expect.Path.Arg != "/x" || st.Reply == nil || st.Reply.Status != 201 {
		t.Fatalf("created stub: %+v", st)
	}
	id := st.Meta.ID

	// The editor's update used to post this form to PUT /mocks/{id}, which
	// reads a stub in the file format and failed with 500.
	w = do(h, "PUT", "/api/mockserver/fragments/mock/"+id, "application/json", editorJSON(t,
		map[string]string{"request.method.value": "POST", "request.path.value": "/y",
			"response.status": "202", "state.locked": "on"}))
	if w.Code != 200 {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}
	st = onlyStub(t, p)
	if st.Meta.ID != id || st.Expect.Path.Arg != "/y" || st.Expect.Method.Arg != "POST" ||
		st.Reply.Status != 202 || !st.Meta.Locked {
		t.Fatalf("updated stub: %+v %+v", st.Expect, st.Meta)
	}
	if got, _ := os.ReadFile(path); !strings.Contains(string(got), "path: /y") {
		t.Fatalf("the update is synced to the source file:\n%s", got)
	}
}

// The form has no inputs for conditions on body fields. Saving it used to drop
// them, from the source file too, and the mock then matched every body.
func TestEditorKeepsBodyFieldConditions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mocks.yml")
	file := "- request:\n    path: /a\n    method: POST\n    body:\n      sku: tea\n" +
		"  response:\n    status: 200\n"
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	p, h := newTestPlugin(t, path)
	if w := do(h, "POST", "/api/mockserver/mocks/reload", "", ""); w.Code != 200 {
		t.Fatalf("reload: %d %s", w.Code, w.Body)
	}
	id := onlyStub(t, p).Meta.ID
	w := do(h, "GET", "/api/mockserver/fragments/mock-editor?id="+id, "", "")
	if !strings.Contains(w.Body.String(), `<span class="code">sku</span>`) {
		t.Errorf("the editor does not name the fields:\n%s", w.Body)
	}
	save := func(fields map[string]string) string {
		t.Helper()
		fields["request.method.value"], fields["request.path.value"] = "POST", "/a"
		w := do(h, "PUT", "/api/mockserver/fragments/mock/"+id, "application/json",
			editorJSON(t, fields))
		if w.Code != 200 {
			t.Fatalf("save: %d %s", w.Code, w.Body)
		}
		return readText(t, path)
	}

	got := save(map[string]string{"request.body.matcher": "ShouldEqual",
		"request.body.value": "", "response.status": "202"})
	if body := onlyStub(t, p).Expect.Body; body == nil ||
		body.Fields["sku"] != mock.Equal("tea") {
		t.Errorf("body condition of the stub = %+v, want sku: tea", body)
	}
	if want := strings.Replace(file, "200", "202", 1); got != want {
		t.Errorf("the file is\n%s\nwant\n%s", got, want)
	}

	// A condition on the whole body replaces them, and is cleared in the form.
	save(map[string]string{"request.body.value": "raw"})
	if body := onlyStub(t, p).Expect.Body; body == nil || body.Whole == nil ||
		*body.Whole != mock.Equal("raw") {
		t.Errorf("body condition of the stub = %+v, want the one of the form", body)
	}
	save(map[string]string{"request.body.value": ""})
	if body := onlyStub(t, p).Expect.Body; body != nil {
		t.Errorf("body condition of the stub = %+v, want none", body)
	}
}

func TestEditorRejectsBadForms(t *testing.T) {
	p, h := newTestPlugin(t, "")
	w := do(h, "POST", "/api/mockserver/fragments/mock", "application/json", editorJSON(t,
		map[string]string{"request.method.value": "GET", "response.status": "200"}))
	if w.Code != 422 || !strings.Contains(w.Body.String(), `class="alert alert-error"`) ||
		!strings.Contains(w.Body.String(), "request.path.value is required") {
		t.Fatalf("a form without a path: %d %s", w.Code, w.Body)
	}
	if len(p.store.Current().Mocks) != 0 {
		t.Fatal("a rejected form adds nothing")
	}
	w = do(h, "PUT", "/api/mockserver/fragments/mock/nope", "application/json", editorJSON(t,
		map[string]string{"request.path.value": "/z"}))
	if w.Code != 404 || !strings.Contains(w.Body.String(), "alert-error") {
		t.Fatalf("an unknown mock: %d %s", w.Code, w.Body)
	}
	w = do(h, "POST", "/api/mockserver/fragments/mock", "application/json", `{"a":"b"}`)
	if w.Code != 400 {
		t.Fatalf("not an editor form: %d %s", w.Code, w.Body)
	}
}

func TestCardLockButtons(t *testing.T) {
	p, h := newTestPlugin(t, "")
	w := do(h, "POST", "/api/mockserver/mocks", "application/json",
		`[{"request":{"method":"GET","path":"/a"},"response":{"status":200}}]`)
	if w.Code != 200 {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	id := onlyStub(t, p).Meta.ID

	// The card buttons used to post {"ids": [...]} to the API lock routes,
	// which read a bare JSON array and answered 400.
	w = do(h, "POST", "/api/mockserver/fragments/mock/"+id+"/lock", "", "")
	if w.Code != 200 || !onlyStub(t, p).Meta.Locked {
		t.Fatalf("lock: %d %s", w.Code, w.Body)
	}
	if body := w.Body.String(); !strings.Contains(body, `class="card mock-card"`) ||
		!strings.Contains(body, "/unlock") {
		t.Fatalf("lock answers with the card, now offering unlock:\n%s", body)
	}
	w = do(h, "POST", "/api/mockserver/fragments/mock/"+id+"/unlock", "", "")
	if w.Code != 200 || onlyStub(t, p).Meta.Locked {
		t.Fatalf("unlock: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/api/mockserver/fragments/mock/nope/lock", "", ""); w.Code != 404 {
		t.Fatalf("an unknown mock: %d", w.Code)
	}
}
