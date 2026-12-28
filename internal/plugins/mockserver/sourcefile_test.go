package mockserver

import (
	"encoding/json"
	"html"
	"maps"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/projectfile"
)

const authored = `# =====================================================
# Header comment: must survive every edit.
# =====================================================

# health probe
- request:
    method: GET
    path: /health
  response:
    status: 200
    body: >
      {"status":"ok"}

# order lookup
- request:
    method: GET
    path: /order/1
  response:
    status: 200
    body: '{"id":1}'   # trailing comment

# to be deleted
- request:
    method: DELETE
    path: /gone
  response:
    status: 204
`

// session parses a mock file into session stubs (newest first) with state.
func session(t *testing.T, text string) []*mock.Stub {
	t.Helper()
	var stubs []*mock.Stub
	if err := yaml.Unmarshal([]byte(text), &stubs); err != nil {
		t.Fatal(err)
	}
	s := mock.NewStore(nil, 0, nil)
	if err := s.Replace(s.CurrentID(), stubs); err != nil {
		t.Fatal(err)
	}
	return s.Current().Mocks
}

func writeTemp(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mocks.yml")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestSyncSourceUnchanged: a file whose stubs are those of the session stays
// as its author wrote it, byte for byte; encoding it would change the spacing.
func TestSyncSourceUnchanged(t *testing.T) {
	path := writeTemp(t, authored)
	if err := syncSource(path, session(t, authored)); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != authored {
		t.Fatalf("got:\n%s\nwant:\n%s", got, authored)
	}
}

// TestLoadOwnSource: stend mocks load --reset of the source file itself leaves
// it as it is; a load of another stub adds it.
func TestLoadOwnSource(t *testing.T) {
	const own = "- request: { method: GET, path: /a }\n" +
		"  response:\n    status: 200\n" +
		"    headers: { Content-Type: application/json }\n"
	path := writeTemp(t, own)
	_, h := newTestPlugin(t, path)
	load := func(target, text string) string {
		t.Helper()
		w := do(h, "POST", target, "application/x-yaml", text)
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		return readText(t, path)
	}
	if got := load("/api/mockserver/mocks?reset=true", own); got != own {
		t.Errorf("got:\n%s\nwant:\n%s", got, own)
	}
	const other = "- request: {method: GET, path: /b}\n" +
		"  response: {status: 204}\n"
	if got := load("/api/mockserver/mocks", other); !strings.Contains(got,
		"path: /b") {
		t.Errorf("got:\n%s\nwant the new stub too", got)
	}
}

func TestSyncSourceEdits(t *testing.T) {
	path := writeTemp(t, authored)
	stubs := session(t, authored) // newest first: /gone, /order/1, /health
	stubs[1].Reply.Status = 404   // edit the answer of /order/1
	stubs = stubs[1:]             // delete /gone
	added := &mock.Stub{
		Expect: mock.Expect{Method: mock.Equal("POST"),
			Path:    mock.Cond{Op: "ShouldStartWith", Arg: "/new"},
			Headers: mock.CondMap{"X-A": {{Op: "ShouldMatch", Arg: "^a"}}, "X-B": {mock.Equal("b")}}},
		Reply: &mock.Reply{Status: 201, Body: "line one\nline two\n"},
		Quota: &mock.Quota{},
		Meta:  &mock.Meta{ID: "runtime", Hits: 3},
	}
	stubs = append([]*mock.Stub{added}, stubs...)

	if err := syncSource(path, stubs); err != nil {
		t.Fatal(err)
	}
	want := `# =====================================================
# Header comment: must survive every edit.
# =====================================================

# health probe
- request:
    method: GET
    path: /health
  response:
    status: 200
    body: >
      {"status":"ok"}

# order lookup
- request:
    path: /order/1
    method: GET
  response:
    body: '{"id":1}'
    status: 404
- request:
    path:
      matcher: ShouldStartWith
      value: /new
    method: POST
    headers:
      X-A:
        - matcher: ShouldMatch
          value: ^a
      X-B: [b]
  response:
    body: |
      line one
      line two
    status: 201
`
	if got := readText(t, path); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// withDefaults has rules that leave out what Prepare and the first hit fill in:
// the method, the path, the status. The general rule for /p comes first, since
// the last one that matches answers.
const withDefaults = `# Newer mocks win.

# Every call of /p, whatever the method.
- request:
    path: /p   # no method
  response: { status: 200, body: general }

- request:
    method: POST
    path: /p
    headers: { X-Kind: special }
  response:
    # not a general one
    status: 201


# gRPC: the general rule, then the one for unicorns.
- request:
    path: /pkg.Svc/Method
  response:
    body: '{"a": 1}'

- request:
    path: /pkg.Svc/Method
    body: { sku: unicorn }
  response:
    headers: { grpc-status: NOT_FOUND }

- request:
    path: /edited
    method: GET
  response:
    body: one
    status: 200

# Any path.
- request: { method: DELETE }
  response: { status: 204 }
# The end.
`

// TestWriteBackLeavesOtherRules: rules without a method or a path used to move
// to the end of the file without their comments when another rule was saved, and
// after a reload the general one won over the specific one.
func TestWriteBackLeavesOtherRules(t *testing.T) {
	path := writeTemp(t, withDefaults)
	p, h := newTestPlugin(t, path)
	request := func(method, target, contentType, body string) {
		t.Helper()
		if w := do(h, method, target, contentType, body); w.Code/100 != 2 {
			t.Fatalf("%s %s: %d %s", method, target, w.Code, w.Body)
		}
	}
	answers := func() string {
		t.Helper()
		request("POST", "/api/mockserver/mocks/reload", "", "")
		var out []string
		for _, req := range []mock.Incoming{
			{Method: "POST", Path: "/p", Headers: map[string][]string{"X-Kind": {"special"}}},
			{Method: "POST", Path: "/p"},
			{Method: "POST", Path: "/pkg.Svc/Method", BodyString: `{"sku":"unicorn"}`},
			{Method: "POST", Path: "/pkg.Svc/Method", BodyString: `{"sku":"tea"}`},
			{Method: "DELETE", Path: "/p"},
		} {
			// The first hit sets a status that the file leaves out.
			out = append(out, requestOf(p.store.Claim(&req).Stub))
		}
		return strings.Join(out, "\n")
	}
	want := answers()

	for _, st := range p.store.Current().Mocks {
		if st.Expect.Path.Arg == "/edited" {
			fields := editorFields(st)
			fields["response.body"] = "two"
			request("PUT", "/api/mockserver/fragments/mock/"+st.Meta.ID,
				"application/json", editorJSON(t, fields))
		}
	}
	file := strings.Replace(withDefaults, "body: one", "body: two", 1)
	if got := readText(t, path); got != file {
		t.Fatalf("after a save the file is\n%s\nwant\n%s", got, file)
	}
	if got := answers(); got != want {
		t.Errorf("after a save the rules that answer are\n%s\nwant\n%s", got, want)
	}

	const loaded = "- request:\n    path: /edited\n    method: GET\n" +
		"  response:\n    body: three\n    status: 200\n" +
		"- request:\n    path: /new\n    method: PUT\n  response:\n    status: 200\n"
	request("POST", "/api/mockserver/mocks", "application/x-yaml", loaded)
	file = strings.Replace(file, "body: two", "body: three", 1)
	file = strings.Replace(file, "# The end.\n",
		loaded[strings.LastIndex(loaded, "- request"):]+"# The end.\n", 1)
	if got := readText(t, path); got != file {
		t.Fatalf("after a load the file is\n%s\nwant\n%s", got, file)
	}
	if got := answers(); got != want {
		t.Errorf("after a load the rules that answer are\n%s\nwant\n%s", got, want)
	}
}

// TestSyncSourceLayouts: whatever way the list is written, an edit keeps the
// entries around it as they are, or at least their comments.
func TestSyncSourceLayouts(t *testing.T) {
	remove := func(paths ...string) func([]*mock.Stub) []*mock.Stub {
		return func(stubs []*mock.Stub) []*mock.Stub {
			return slices.DeleteFunc(stubs, func(st *mock.Stub) bool {
				return slices.Contains(paths, st.Expect.Path.Arg)
			})
		}
	}
	edit := func(stubs []*mock.Stub) []*mock.Stub {
		for _, st := range stubs {
			if st.Expect.Path.Arg == "/b" {
				st.Reply.Status = 500
			}
		}
		return stubs
	}
	add := func(stubs []*mock.Stub) []*mock.Stub {
		return append(session(t, "- request: { method: GET, path: /new }\n"+
			"  response: { status: 200 }\n"), stubs...)
	}
	const a = "- { request: { path: /a }, response: { status: 200 } } # a\n"
	const b = "- { request: { path: /b }, response: { status: 200 } } # b\n"
	const c = "- { request: { path: /c }, response: { status: 200 } } # c\n"
	const edited = "request:\n    path: /b\n    method:\n      matcher: ShouldMatch\n" +
		"      value: .*\n  response:\n    status: 500\n"
	const added = "- request:\n    path: /new\n    method: GET\n  response:\n    status: 200\n"
	for name, tc := range map[string]struct {
		file   string
		change func([]*mock.Stub) []*mock.Stub
		want   string
	}{
		"remove the first": {"# head\n\n# of a\n" + a + "\n# of b\n" + b, remove("/a"),
			"# head\n\n# of b\n" + b},
		"remove two in a row": {a + "\n# of b\n# too\n" + b + "\n" + c + "\n" + a[:9] +
			strings.Replace(a[9:], "/a", "/d", 1), remove("/b", "/c"),
			a + "\n" + strings.Replace(a, "/a", "/d", 1)},
		"remove the last":         {a + "\n# of b\n" + b + "\n# end\n", remove("/b"), a + "\n# end\n"},
		"no line feed at the end": {a + strings.TrimSuffix(b, "\n"), add, a + b + added},
		"indented list": {"  " + a + "\n  # of b\n  " + b + "\n  # of c\n  " + c, edit,
			"  " + a + "\n  # of b\n  - " + strings.ReplaceAll(edited, "\n ", "\n   ") +
				"\n  # of c\n  " + c},
		"dash on a line of its own": {a + "\n-\n  request: { path: /b }\n  response: {}\n" +
			"- # why\n  request: { path: /c }\n  response: {}\n", edit,
			a + "\n- " + edited + "- # why\n  request: { path: /c }\n  response: {}\n"},
		"list in brackets": {"# head\n[\n  { request: { path: /a }, response: { status: 200 } },\n" +
			"  { request: { path: /b }, response: { status: 200 } }\n]\n", remove("/b"),
			"# head\n[{request: {path: /a}, response: {status: 200}}]\n"},
		"text that ends with the file": {a + "- request: { path: /b }\n  response:\n" +
			"    status: 200\n    body: |\n      text", add,
			strings.NewReplacer("{ ", "{", " }", "}").Replace(a) +
				"- request: {path: /b}\n  response:\n    status: 200\n    body: |-\n      text\n" +
				added},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTemp(t, tc.file)
			if err := syncSource(path, tc.change(session(t, tc.file))); err != nil {
				t.Fatal(err)
			}
			if got := readText(t, path); got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestSyncSourceRequestEditMovesEntry(t *testing.T) {
	path := writeTemp(t, authored)
	stubs := session(t, authored)
	stubs[2].Expect.Path = mock.Equal("/healthz") // /health becomes a new entry
	if err := syncSource(path, stubs); err != nil {
		t.Fatal(err)
	}
	got := readText(t, path)
	var back []*mock.Stub
	if err := yaml.Unmarshal([]byte(got), &back); err != nil {
		t.Fatal(err)
	}
	if len(back) != 3 || back[2].Expect.Path.Arg != "/healthz" {
		t.Fatalf("the edited stub moves to the end:\n%s", got)
	}
}

// newMock is a mock to add, laid out as stend writes it.
const newMock = "- request:\n    path: /x\n    method: GET\n" +
	"  response:\n    status: 200\n"

// TestWriteBackWithoutMocks: a file that has no mocks yet gets the first one
// below its text. The comments used to be erased.
func TestWriteBackWithoutMocks(t *testing.T) {
	const comment = "# Why there are no mocks.\n#\n\n#   - request: ...\n"
	for name, tc := range map[string]struct{ file, want string }{
		"missing":                  {"", newMock},
		"blank":                    {"\n", "\n" + newMock},
		"comments":                 {comment, comment + "\n" + newMock},
		"no line feed at the end":  {"# a\n# b", "# a\n# b\n\n" + newMock},
		"blank line at the end":    {comment + "\n", comment + "\n" + newMock},
		"start of a document":      {"---\n# a\n", "---\n# a\n\n" + newMock},
		"comment of an empty list": {"# a\n[]\n", "# a\n[{request: {path: /x, method: GET}, response: {status: 200}}]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mocks.yml")
			if tc.file != "" {
				path = writeTemp(t, tc.file)
			}
			p, h := newTestPlugin(t, path)
			p.loadInitialMocks()
			if w := do(h, "POST", "/api/mockserver/mocks", "", newMock); w.Code != 200 {
				t.Fatalf("load: %d %s", w.Code, w.Body)
			}
			if got := readText(t, path); got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
			if stubs, err := decodeSource([]byte(tc.want)); err != nil || len(stubs) != 1 {
				t.Errorf("the file has %d mocks, %v, want 1", len(stubs), err)
			}
			if name != "comments" {
				return
			}
			w := do(h, "DELETE", "/api/mockserver/mocks/"+onlyStub(t, p).Meta.ID, "", "")
			if got := readText(t, path); w.Code != 204 || got != tc.file {
				t.Errorf("after the mock is deleted, %d, got:\n%s\nwant:\n%s",
					w.Code, got, tc.file)
			}
		})
	}
}

// changes are the requests that write the source file.
func changes(t *testing.T, id string) map[string][3]string {
	t.Helper()
	form := editorJSON(t, map[string]string{"request.path.value": "/x"})
	const base = "/api/mockserver"
	return map[string][3]string{
		"load":              {"POST", base + "/mocks", newMock},
		"load with a reset": {"POST", base + "/mocks?reset=true", newMock},
		"update":            {"PUT", base + "/mocks/" + id, newMock[2:]},
		"delete":            {"DELETE", base + "/mocks/" + id, ""},
		"create in the UI":  {"POST", base + "/fragments/mock", form},
		"edit in the UI":    {"PUT", base + "/fragments/mock/" + id, form},
	}
}

// TestWriteBackLeavesFileNotLoaded: a file that stend has not loaded whole is
// never written, and the request that would write it changes nothing and says
// why. It used to leave only the mocks of the session in the file.
func TestWriteBackLeavesFileNotLoaded(t *testing.T) {
	const good = "# kept\n- request: { path: /a }\n  response: { status: 200 }\n"
	for name, tc := range map[string]struct{ file, why string }{
		"typo in a matcher": {good + "- request:\n    path: { matcher: ShouldMach, value: /b }\n" +
			"  response: { status: 200 }\n", `line 4: invalid matcher "ShouldMach"`},
		"broken YAML": {good + "- [\n", "yaml: line"},
		"unknown engine": {good + "- request: { path: /b }\n" +
			"  dynamic_response: { engine: luaa, script: \"\" }\n", "line 4: The dynamic response engine"},
		"mock without an answer": {good + "- request: { path: /b }\n", "line 4: The route must define"},
		"entry without a mock":   {good + "-\n", "line 4: The route must define"},
		"second document":        {good + "---\n" + good, "only the first of its YAML documents"},
		"not a list":             {"mocks:\n  - a\n", "not a list of mocks"},
	} {
		t.Run(name, func(t *testing.T) {
			// The stand starts with the file, or it is up when the file changes.
			for _, start := range []string{tc.file, good} {
				path := writeTemp(t, start)
				p, h := newTestPlugin(t, path)
				p.loadInitialMocks()
				ids, err := p.store.Add(p.store.CurrentID(), session(t, good)...)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tc.file), 0o644); err != nil {
					t.Fatal(err)
				}
				before := formsOf(p.store.Current().Mocks)
				for change, req := range changes(t, ids[0]) {
					w := do(h, req[0], req[1], "", req[2])
					if w.Code != 409 {
						t.Errorf("%s: %d %s, want 409", change, w.Code, w.Body)
					}
					var answer map[string]string
					if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil ||
						!strings.Contains(answer["message"], tc.why) {
						t.Errorf("%s: got %s, %v, want %q", change, w.Body, err, tc.why)
					}
				}
				// A lock is not in the file: it is not refused, nor written.
				if w := do(h, "POST", "/api/mockserver/fragments/mock/"+ids[0]+"/lock",
					"", ""); w.Code != 200 {
					t.Errorf("lock: %d %s", w.Code, w.Body)
				}
				if got := readText(t, path); got != tc.file {
					t.Errorf("the file is\n%s\nwant\n%s", got, tc.file)
				}
				if got := formsOf(p.store.Current().Mocks); !maps.Equal(got, before) {
					t.Errorf("the session is\n%v\nwant\n%v", got, before)
				}
			}
		})
	}
}

// TestLoadTellsSkippedMocks: "Reload from file" and the save of the mocks.yml
// tab load what the start of a stand loads from the same file, and when that is
// not the whole of it, say so in place of the tick, with a status that a script
// notices. A file that is right again gives the plain answer.
func TestLoadTellsSkippedMocks(t *testing.T) {
	const good = "- request: { path: /a }\n  response: { status: 200 }\n"
	const last = "- request: { path: /c }\n  response: { status: 200 }\n"
	for name, tc := range map[string]struct {
		file, why string
		partly    bool // loaded in part, not left alone
	}{
		"mock without an answer": {good + "- request: { path: /b }\n" + last,
			"line 3: The route must define at least a response", true},
		"unknown engine": {good + "- request: { path: /b }\n" +
			"  dynamic_response: { engine: luaa, script: x }\n" + last,
			"line 3: The dynamic response engine must be", true},
		"no valid mock": {"- request: { path: /b }\n",
			"line 1: The route must define at least a response", true},
		"second document": {good + "---\n" + last,
			"only the first of its YAML documents is loaded", true},
		"typo in a matcher": {good + "- request: { path: { matcher: No } }\n",
			"line 3: invalid matcher", false},
		"broken YAML": {good + "- [\n", "yaml: line", false},
	} {
		for route, done := range map[string]string{
			"/mocks/reload": "Reloaded from mocks.yml",
			"/mocks/source": "mocks.yml saved and reloaded",
		} {
			t.Run(name+", "+route, func(t *testing.T) {
				path := writeTemp(t, good)
				p, h := newTestPlugin(t, path)
				p.loadInitialMocks()
				wantFile, want := good, sessionForms(p)
				if tc.partly {
					start, _ := newTestPlugin(t, writeTemp(t, tc.file))
					start.loadInitialMocks()
					wantFile, want = tc.file, sessionForms(start)
				}
				load := func(text string) *httptest.ResponseRecorder {
					t.Helper()
					if route == "/mocks/source" {
						return do(h, "POST", "/api/mockserver"+route,
							"application/x-www-form-urlencoded",
							url.Values{"raw": {text}}.Encode())
					}
					if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
					wantFile = text
					return do(h, "POST", "/api/mockserver"+route, "", "")
				}

				w := load(tc.file)
				text := html.UnescapeString(w.Body.String())
				if w.Code != 409 || !strings.Contains(text, tc.why) ||
					!strings.HasPrefix(text, `<div class="alert alert-error">`) ||
					strings.Contains(text, done+", but not whole: ") != tc.partly {
					t.Errorf("got %d %s, want 409 with %q", w.Code, text, tc.why)
				}
				refreshes := w.Header().Get("HX-Trigger") == "session-data-updated"
				if refreshes != tc.partly {
					t.Errorf("the page refreshes its mocks: %v", refreshes)
				}
				if got := sessionForms(p); !slices.Equal(got, want) {
					t.Errorf("the session is\n%q\nwant\n%q", got, want)
				}
				if got := readText(t, path); got != wantFile {
					t.Errorf("the file is\n%s\nwant\n%s", got, wantFile)
				}

				w = load(good + last)
				const tick = `<div class="alert alert-success alert-transient">✓ `
				if got := w.Body.String(); w.Code != 200 || got != tick+done+"</div>" {
					t.Errorf("a corrected file: %d %s", w.Code, got)
				}
				if got := len(sessionForms(p)); got != 2 {
					t.Errorf("the session has %d mocks, want 2", got)
				}
			})
		}
	}
}

// sessionForms returns the forms of the mocks of the session, in their order.
func sessionForms(p *Plugin) []string {
	var forms []string
	for _, st := range p.store.Current().Mocks {
		forms = append(forms, formOf(st))
	}
	return forms
}

// TestWriteBackLeavesEditsOfFile: what somebody wrote into the file since it
// was loaded is not erased either: a correction of the typo that kept the file
// from loading, or a mock added by hand. After a load the file is written.
func TestWriteBackLeavesEditsOfFile(t *testing.T) {
	const good = "- request: { path: /a }\n  response: { status: 200 }\n"
	const more = good + "- request: { path: /b }\n  response: { status: 200 }\n"
	for name, start := range map[string]string{
		"typo corrected": strings.Replace(more, "path: /b", "path: { matcher: No }", 1),
		"mock added":     good,
		"answer edited":  strings.Replace(more, "200", "500", 1),
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTemp(t, start)
			p, h := newTestPlugin(t, path)
			p.loadInitialMocks()
			if err := os.WriteFile(path, []byte(more), 0o644); err != nil {
				t.Fatal(err)
			}
			w := do(h, "POST", "/api/mockserver/mocks", "", newMock)
			if w.Code != 409 || !strings.Contains(w.Body.String(), "not in the session") {
				t.Errorf("load of another file: %d %s, want 409", w.Code, w.Body)
			}
			if got := readText(t, path); got != more {
				t.Fatalf("the file is\n%s\nwant\n%s", got, more)
			}
			for _, load := range [][3]string{
				{"POST", "/api/mockserver/mocks?reset=true", more},
				{"POST", "/api/mockserver/mocks/reload", ""},
			} {
				if err := os.WriteFile(path, []byte(more), 0o644); err != nil {
					t.Fatal(err)
				}
				if w := do(h, load[0], load[1], "", load[2]); w.Code != 200 {
					t.Fatalf("%s: %d %s", load[1], w.Code, w.Body)
				}
				w := do(h, "POST", "/api/mockserver/mocks", "", newMock)
				if got := readText(t, path); w.Code != 200 || got != more+newMock {
					t.Fatalf("after %s: %d, the file is\n%s\nwant\n%s", load[1],
						w.Code, got, more+newMock)
				}
			}
		})
	}
}

// TestWriteBackAfterReset: a session without the mocks of the file, whatever
// left it without them, does not erase them with its next write. The API of the
// tests is never refused, but what it resets is the session that the UI and
// stend mocks load write. Only a load with a reset replaces the mocks.
func TestWriteBackAfterReset(t *testing.T) {
	const base, load = "/api/mockserver", "/api/mockserver/mocks"
	const file = "- request: { path: /a }\n  response: { status: 200 }\n" +
		"- request: { path: /b }\n  response: { status: 200 }\n"
	fixture := strings.Replace(newMock, "/x", "/fixture", 1)
	form := editorJSON(t, map[string]string{"request.path.value": "/x"})
	for name, tc := range map[string]struct{ before, query string }{
		"reset":                       {before: base + "/reset"},
		"forced reset":                {before: base + "/reset?force=true"},
		"new session":                 {before: base + "/sessions?name=n"},
		"load into a session":         {query: "?session=n"},
		"load into a newSession":      {query: "?newSession=n"},
		"test API: reset":             {before: base + "/api/reset"},
		"test API: new session":       {before: base + "/api/sessions"},
		"test API: mocks, reset":      {before: base + "/api/mocks?reset=true"},
		"test API: mocks, in session": {before: base + "/api/mocks?session=n"},
	} {
		for then, want := range map[string]string{
			"/mocks/reload": file + newMock, "/mocks?reset=true": newMock,
		} {
			t.Run(name+", then "+then, func(t *testing.T) {
				path := writeTemp(t, file)
				p, h := newTestPlugin(t, path)
				p.loadInitialMocks()
				post := func(status int, target, body string) {
					t.Helper()
					if w := do(h, "POST", target, "", body); w.Code != status {
						t.Errorf("%s: %d %s, want %d", target, w.Code, w.Body, status)
					}
				}
				if tc.before != "" {
					post(200, tc.before, fixture)
					post(409, base+"/fragments/mock", form)
				}
				before := p.store.Current()
				post(409, load+tc.query, newMock)
				after := p.store.Current()
				if after.ID != before.ID || len(after.Mocks) != len(before.Mocks) {
					t.Errorf("the refused load changed the session")
				}
				for _, st := range after.Mocks { // a lock writes the file too
					post(200, base+"/fragments/mock/"+st.Meta.ID+"/lock", "")
					post(200, base+"/fragments/mock/"+st.Meta.ID+"/unlock", "")
				}
				if got := readText(t, path); got != file {
					t.Fatalf("the file is\n%s\nwant\n%s", got, file)
				}
				post(200, base+then, newMock)
				post(200, load, newMock)
				if got := readText(t, path); got != want {
					t.Errorf("after %s the file is\n%s\nwant\n%s", then, got, want)
				}
			})
		}
	}
}

// TestWriteBackOfLockedMocks: a reset leaves the locked mocks in the session.
// When these are all that the file has, it is written as before the reset.
func TestWriteBackOfLockedMocks(t *testing.T) {
	const locked = "- request: { path: /a }\n  response: { status: 200 }\n" +
		"  state: { locked: true }\n"
	for file, want := range map[string]struct {
		status int
		file   string
	}{
		locked:           {204, ""},
		locked + newMock: {409, locked + newMock},
	} {
		path := writeTemp(t, file)
		p, h := newTestPlugin(t, path)
		p.loadInitialMocks()
		if w := do(h, "POST", "/api/mockserver/reset", "", ""); w.Code != 200 {
			t.Fatalf("reset: %d %s", w.Code, w.Body)
		}
		w := do(h, "DELETE", "/api/mockserver/mocks/"+onlyStub(t, p).Meta.ID, "", "")
		if got := readText(t, path); w.Code != want.status || got != want.file {
			t.Errorf("delete: %d %s, the file is\n%s\nwant %d and\n%s", w.Code,
				w.Body, got, want.status, want.file)
		}
	}
}

// TestWriteBackReadOnlyFile: with a file that cannot be written, such as one of
// a ConfigMap, the mocks change in memory, any number of times.
func TestWriteBackReadOnlyFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into any directory")
	}
	path := writeTemp(t, newMock)
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	p, h := newTestPlugin(t, path)
	p.loadInitialMocks()
	for _, body := range []string{"one", "two"} {
		fields := editorFields(onlyStub(t, p))
		fields["response.body"] = body
		w := do(h, "PUT", "/api/mockserver/fragments/mock/"+onlyStub(t, p).Meta.ID,
			"application/json", editorJSON(t, fields))
		if got := onlyStub(t, p).Reply.Body; w.Code != 200 || got != body {
			t.Errorf("save: %d %s, the body is %q, want %q", w.Code, w.Body, got, body)
		}
	}
	if got := readText(t, path); got != newMock {
		t.Errorf("the file is\n%s", got)
	}
}

// TestSyncSourceRefusesUnreadableResult: a mock that would not load again does
// not get into the file.
func TestSyncSourceRefusesUnreadableResult(t *testing.T) {
	path := writeTemp(t, authored)
	stubs := session(t, authored)
	stubs[0].Reply.Delay.Min = time.Second // the format needs a max too
	if err := syncSource(path, stubs); err == nil {
		t.Error("got no error, want one")
	}
	if got := readText(t, path); got != authored {
		t.Errorf("the file is\n%s\nwant\n%s", got, authored)
	}
}

// TestUIRefusalPlaces: the page has a place for the message of a refused
// change: the error box of the editor, the line of the file for a card.
func TestUIRefusalPlaces(t *testing.T) {
	path := writeTemp(t, "- [\n")
	p, h := newTestPlugin(t, path)
	ids, err := p.store.Add(p.store.CurrentID(), session(t, newMock)...)
	if err != nil {
		t.Fatal(err)
	}
	for change, target := range map[string]string{
		"edit in the UI": "", "delete": "#mocks-file-status",
	} {
		req := changes(t, ids[0])[change]
		r := httptest.NewRequest(req[0], req[1], strings.NewReader(req[2]))
		r.Header.Set("HX-Request", "true")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 409 || w.Header().Get("HX-Retarget") != target ||
			!strings.HasPrefix(w.Body.String(), `<div class="alert alert-error">`) {
			t.Errorf("%s: got %d %v %s", change, w.Code, w.Header(), w.Body)
		}
	}
}

func TestSourceText(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.yml")
	if text, err := readSourceText(missing); text != "" || err != nil {
		t.Fatalf("a missing file reads as empty: %q %v", text, err)
	}
	_, h := newTestPlugin(t, "")
	w := do(h, "POST", "/api/mockserver/mocks/source",
		"application/x-www-form-urlencoded", "raw=x")
	if !strings.Contains(w.Body.String(), "File-first is not configured") {
		t.Fatalf("no file configured: %d %s", w.Code, w.Body)
	}
	if err := projectfile.Write(missing, []byte("# raw\n")); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, missing); got != "# raw\n" {
		t.Fatalf("got %q", got)
	}
}

// TestSaveSourceBody: the text is saved whichever way a client sends it, and a
// request that brings none leaves the file as it is.
func TestSaveSourceBody(t *testing.T) {
	const form = "application/x-www-form-urlencoded"
	const text = "- request: { path: /new }\n  response: { body: 100% }\n"
	for name, tc := range map[string]struct {
		contentType, body string
		status            int
	}{
		"curl --data-binary":     {form, text, 200},
		"yaml":                   {"application/x-yaml", text, 200},
		"form":                   {form, url.Values{"raw": {text}}.Encode(), 200},
		"form with a bare %":     {form, "raw=" + text, 400},
		"form without a text":    {form, "raw=", 400},
		"nothing":                {form, "", 400},
		"nothing but blank ones": {"application/x-yaml", " \n", 400},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTemp(t, authored)
			p, h := newTestPlugin(t, path)
			p.loadInitialMocks()
			want, mocks := authored, len(p.store.Current().Mocks)
			if tc.status == 200 {
				want, mocks = text, 1
			}
			w := do(h, "POST", "/api/mockserver/mocks/source", tc.contentType, tc.body)
			if w.Code != tc.status {
				t.Errorf("got %d %s, want %d", w.Code, w.Body, tc.status)
			}
			if got := readText(t, path); got != want {
				t.Errorf("the file is\n%s\nwant\n%s", got, want)
			}
			if got := len(p.store.Current().Mocks); got != mocks {
				t.Errorf("the session has %d mocks, want %d", got, mocks)
			}
		})
	}
}
