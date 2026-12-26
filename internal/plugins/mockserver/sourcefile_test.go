package mockserver

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/mock"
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

func TestSyncSourceFallsBackToRewrite(t *testing.T) {
	for name, text := range map[string]string{"missing": "", "mapping": "a: b\n", "broken": "- [\n"} {
		path := filepath.Join(t.TempDir(), "mocks.yml")
		if text != "" {
			path = writeTemp(t, text)
		}
		stubs := session(t, "- request: {method: GET, path: /x}\n  response: {status: 200}\n")
		if err := syncSource(path, stubs); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := "- request:\n    path: /x\n    method: GET\n  response:\n    status: 200\n"
		if got := readText(t, path); got != want {
			t.Fatalf("%s: got %q", name, got)
		}
	}
}

func TestSourceText(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.yml")
	if text, err := readSourceText(missing); text != "" || err != nil {
		t.Fatalf("a missing file reads as empty: %q %v", text, err)
	}
	if err := writeSourceText("", []byte("x")); err == nil {
		t.Fatal("no file configured")
	}
	if err := writeSourceText(missing, []byte("# raw\n")); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, missing); got != "# raw\n" {
		t.Fatalf("got %q", got)
	}
}
