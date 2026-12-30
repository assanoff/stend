package mockserver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"
	"github.com/assanoff/stend/internal/plugins/mockserver/templates"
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

// editorFields are the fields a browser posts when the editor of st is saved
// as it was opened.
func editorFields(st *mock.Stub) map[string]string {
	v := templates.BuildMockEditorView(st)
	f := map[string]string{
		"mode":                   v.Mode,
		"request.method.matcher": string(v.Request.Method.Op),
		"request.method.value":   v.Request.Method.Arg,
		"request.path.matcher":   string(v.Request.Path.Op),
		"request.path.value":     v.Request.Path.Arg,
		"request.body.matcher":   v.BodyMatcher,
		"request.body.value":     v.BodyValue,
		"response.status":        strconv.Itoa(v.Response.Status),
		"response.body":          v.Response.Body,
		"proxy.host":             v.Proxy.Host,
		"context.times":          strconv.Itoa(v.Context.Times),
	}
	matchers := func(prefix string, rows []templates.MatcherRow) {
		for i, row := range rows {
			at := fmt.Sprintf("%s[%d].", prefix, i)
			f[at+"name"], f[at+"matcher"], f[at+"value"] = row.Name, row.Matcher, row.Value
		}
	}
	matchers("request.headers", v.RequestHeaderRows)
	matchers("request.query_params", v.QueryRows)
	headers := func(prefix string, rows []templates.HeaderRow) {
		for i, row := range rows {
			at := fmt.Sprintf("%s[%d].", prefix, i)
			f[at+"name"], f[at+"value"] = row.Name, row.Value
		}
	}
	headers("response.headers", v.ResponseHeaderRows)
	headers("proxy.headers", v.ProxyHeaderRows)
	return f
}

// Saving a mock as the editor shows it changes neither the mock nor the file.
func TestEditorSavesUnchangedMock(t *testing.T) {
	const reply = "  response: { status: 200, body: ok }\n"
	for name, entry := range map[string]string{
		"header that is empty": "    headers: { X-A: { matcher: ShouldBeEmpty, value: \"\" } }\n" +
			reply,
		"header that is not empty": "    headers:\n" +
			"      X-A: [ { matcher: ShouldNotBeEmpty, value: \"\" }, b ]\n" + reply,
		"parameter equal to nothing": "    query_params: { flag: \"\" }\n" + reply,
		"body that is empty": "    body: { matcher: ShouldBeEmpty, value: \"\" }\n" +
			reply,
		"body equal to nothing": "    body: \"\"\n" + reply,
		"commas in reply headers": "  response:\n    status: 200\n    headers:\n" +
			"      Expires: Wed, 21 Oct 2026 07:28:00 GMT\n" +
			"      Set-Cookie: [ \"a=1; Expires=Wed, 21 Oct 2026 07:28:00 GMT\", b=2 ]\n" +
			"      X-Empty: \"\"\n",
		"commas in proxy headers": "  proxy:\n    host: http://up\n" +
			"    headers: { Accept: \"text/html, */*\" }\n",
		"times": reply + "  context: { times: 2 }\n",
	} {
		t.Run(name, func(t *testing.T) {
			file := "# as written\n- request:\n    path: /a\n" + entry
			path := writeTemp(t, file)
			p, h := newTestPlugin(t, path)
			if w := do(h, "POST", "/api/mockserver/mocks/reload", "", ""); w.Code != 200 {
				t.Fatalf("reload: %d %s", w.Code, w.Body)
			}
			before := onlyStub(t, p)
			w := do(h, "PUT", "/api/mockserver/fragments/mock/"+before.Meta.ID,
				"application/json", editorJSON(t, editorFields(before)))
			if w.Code != 200 {
				t.Fatalf("save: %d %s", w.Code, w.Body)
			}
			want, err := codec.Marshal(fileForm(before))
			if err != nil {
				t.Fatal(err)
			}
			after, err := codec.Marshal(fileForm(onlyStub(t, p)))
			if err != nil || string(after) != string(want) {
				t.Errorf("the mock is\n%s %v\nwant\n%s", after, err, want)
			}
			if got := readText(t, path); got != file {
				t.Errorf("the file is\n%s\nwant\n%s", got, file)
			}
		})
	}
}

// The field used to be ignored when the mock existed.
func TestEditorSetsTimes(t *testing.T) {
	path := writeTemp(t, "- request: { path: /a }\n  response: { status: 200 }\n"+
		"  context: { times: 2 }\n")
	p, h := newTestPlugin(t, path)
	if w := do(h, "POST", "/api/mockserver/mocks/reload", "", ""); w.Code != 200 {
		t.Fatalf("reload: %d %s", w.Code, w.Body)
	}
	p.store.Claim(&mock.Incoming{Method: "GET", Path: "/a"})
	id := onlyStub(t, p).Meta.ID
	save := func(target, body string, times int) {
		t.Helper()
		if w := do(h, "PUT", target+id, "application/json", body); w.Code != 200 {
			t.Fatalf("save: %d %s", w.Code, w.Body)
		}
		if st := onlyStub(t, p); st.Quota.Times != times || st.Meta.Hits != 1 {
			t.Errorf("got %d of %d hits, want 1 of %d", st.Meta.Hits, st.Quota.Times, times)
		}
	}
	form := func(times string) string {
		fields := editorFields(onlyStub(t, p))
		fields["context.times"] = times
		return editorJSON(t, fields)
	}
	const editor = "/api/mockserver/fragments/mock/"
	save(editor, form("5"), 5)
	if got := readText(t, path); !strings.Contains(got, "times: 5") {
		t.Errorf("the file has the old times:\n%s", got)
	}
	// A form without the field leaves the times alone.
	save(editor, editorJSON(t, map[string]string{"request.path.value": "/a"}), 5)
	save(editor, form("0"), 0)
	if got := readText(t, path); strings.Contains(got, "times") {
		t.Errorf("the file has times, want none:\n%s", got)
	}
}

// TestUpdateSetsTimes: PUT takes the context of the body, and without one the
// mock keeps its own; the hits stay. Under /api/mockserver the file gets it too.
func TestUpdateSetsTimes(t *testing.T) {
	path := writeTemp(t, "- request: { path: /a }\n  response: { status: 200 }\n"+
		"  context: { times: 2 }\n")
	p, h := newTestPlugin(t, path)
	if w := do(h, "POST", "/api/mockserver/mocks/reload", "", ""); w.Code != 200 {
		t.Fatalf("reload: %d %s", w.Code, w.Body)
	}
	p.store.Claim(&mock.Incoming{Method: "GET", Path: "/a"})
	const mocks, api = "/api/mockserver/mocks/", "/api/mockserver/api/mocks/"
	for _, tc := range []struct {
		base, context string
		times         int
		file          string // what it has of the times
	}{
		{api, `,"context":{"times":9}`, 9, "times: 2"},
		{api, ``, 9, "times: 2"},
		{mocks, `,"context":{"times":7}`, 7, "times: 7"},
		{mocks, ``, 7, "times: 7"},
		{mocks, `,"context":{}`, 0, ""},
	} {
		body := `{"request":{"path":"/a"},"response":{"status":200}` + tc.context + `}`
		w := do(h, "PUT", tc.base+onlyStub(t, p).Meta.ID, "application/json", body)
		if w.Code != 200 {
			t.Fatalf("%s%s: %d %s", tc.base, body, w.Code, w.Body)
		}
		if st := onlyStub(t, p); st.Quota.Times != tc.times || st.Meta.Hits != 1 {
			t.Errorf("%s%s: %d of %d hits, want 1 of %d", tc.base, body,
				st.Meta.Hits, st.Quota.Times, tc.times)
		}
		got := readText(t, path)
		if !strings.Contains(got, tc.file) || strings.Contains(got, "times") != (tc.file != "") {
			t.Errorf("%s%s: the file has, want %q:\n%s", tc.base, body, tc.file, got)
		}
	}
}

// TestEditorDelays: a delay the editor accepts loads again from the file. One
// with only a min used to make the file unreadable.
func TestEditorDelays(t *testing.T) {
	for name, tc := range map[string]struct {
		min, max string
		status   int
		want     string
	}{
		"only min": {"10ms", "", 200, "    delay:\n      min: 10ms\n      max: 10ms\n"},
		"only max": {"", "10ms", 200, "    delay:\n      max: 10ms\n"},
		"range":    {"10ms", "1s", 200, "    delay:\n      min: 10ms\n      max: 1s\n"},
		"negative": {"-10ms", "", 422, ""},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTemp(t, "")
			_, h := newTestPlugin(t, path)
			w := do(h, "POST", "/api/mockserver/fragments/mock", "application/json",
				editorJSON(t, map[string]string{"request.path.value": "/x",
					"response.delay.min": tc.min, "response.delay.max": tc.max}))
			if w.Code != tc.status {
				t.Errorf("save: %d %s, want %d", w.Code, w.Body, tc.status)
			}
			got := readText(t, path)
			if !strings.Contains(got, tc.want) || tc.want == "" && got != "" {
				t.Errorf("the file is\n%s\nwant it with\n%s", got, tc.want)
			}
			if _, err := decodeSource([]byte(got)); err != nil {
				t.Errorf("the file does not load: %v", err)
			}
		})
	}
}

// TestEditorRefusesWrongExpression: the file would not load with it.
func TestEditorRefusesWrongExpression(t *testing.T) {
	path := writeTemp(t, "# none yet\n")
	_, h := newTestPlugin(t, path)
	w := do(h, "POST", "/api/mockserver/fragments/mock", "application/json",
		editorJSON(t, map[string]string{"request.path.matcher": "ShouldMatch",
			"request.path.value": "["}))
	if w.Code != 422 || !strings.Contains(w.Body.String(), "invalid regular expression") {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
	if got := readText(t, path); got != "# none yet\n" {
		t.Errorf("the file is\n%s", got)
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
