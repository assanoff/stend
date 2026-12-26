package mockserver

import (
	"os"
	"path/filepath"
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
