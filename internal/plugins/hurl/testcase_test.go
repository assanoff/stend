package hurl

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	hurlcore "github.com/assanoff/stend/internal/hurl"
)

// writeCase writes the case file of the test hurl.
func writeCase(t *testing.T, hurl, src string) {
	t.Helper()
	if err := os.WriteFile(hurlcore.CasePath(hurl), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

// viewFile is the entry view of the test file path of the one service of m.
func viewFile(m *Module, path string) string {
	rec := httptest.NewRecorder()
	m.fileView(rec, httptest.NewRequest("GET", "/api/hurl/file?path="+url.QueryEscape(path), nil))
	return rec.Body.String()
}

// postCase posts the case form body to /api/hurl/case and returns the answer
// and its HX-Trigger.
func postCase(t *testing.T, m *Module, body map[string]string) (string, string) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	m.caseSave(rec, httptest.NewRequest("POST", "/api/hurl/case", strings.NewReader(string(b))))
	return rec.Body.String(), rec.Header().Get("HX-Trigger")
}

// TestCaseCard: the view of a test with a case shows it over the requests: its
// name, the context from Markdown (its line breaks kept, raw HTML shown as
// text, not left out), the steps in order and the proof with its line of
// success and of failure marked.
func TestCaseCard(t *testing.T) {
	root := t.TempDir()
	a, _ := newProject(t, root)
	writeCase(t, a, `{
  "name": "launcher-search",
  "context": "Super+Alt+Space is <M-A-SPACE>.\nFrom the desktop:\n\n- Keyboard only.\n- <script>x</script>",
  "steps": ["Press Super+Alt+Space. The Apps menu opens.", "Type btop. No btop row is shown."],
  "proof": "* On success\n** No row for zzqqxx, no error shown\n* If unsuccessful\n** A row for zzqqxx"
}`)
	view := viewFile(newModule(root, ""), a)

	assertHas(t, "view", view,
		`<section id="case" class="case">`, `<details class="case-card" open>`,
		`title="01.a.json">launcher-search<`,
		"<p>Super+Alt+Space is &lt;M-A-SPACE&gt;.<br>\nFrom the desktop:</p>",
		"<li>Keyboard only.</li>", "&lt;script&gt;x&lt;/script&gt;",
		"<li>Press Super+Alt+Space. The Apps menu opens.</li><li>Type btop. No btop row is shown.</li>",
		`<li class="is-ok"><span>On success</span>`, `<li class="is-fail"><span>If unsuccessful</span>`,
		"<span>No row for zzqqxx, no error shown</span>", ">Requests<")
	if strings.Contains(view, "<script>x") {
		t.Errorf("view = %s\nthe raw HTML of the context is in it", view)
	}
	if strings.Index(view, `id="case"`) > strings.Index(view, `class="step-list"`) {
		t.Errorf("view = %s\nwant the case over the requests", view)
	}
}

// TestCaseMissing: the view of a test without a case offers to write it, the
// form of a new case is empty and named after the file without its number.
func TestCaseMissing(t *testing.T) {
	root := t.TempDir()
	a, _ := newProject(t, root)
	m := newModule(root, "")
	edit := "/api/hurl/case?service=" + filepath.Base(root) + "&amp;path=" + url.QueryEscape(a) + "&amp;edit=1"

	view := viewFile(m, a)
	assertHas(t, "view", view, "No test case", ">01.a.json<", `hx-get="`+edit+`"`)
	if strings.Contains(view, ">Requests<") {
		t.Errorf("view = %s\nwant no Requests label without a case", view)
	}

	rec := httptest.NewRecorder()
	m.caseView(rec, httptest.NewRequest("GET", "/api/hurl/case?edit=1&path="+url.QueryEscape(a), nil))
	assertHas(t, "form", rec.Body.String(),
		`hx-post="/api/hurl/case"`, `hx-encoding="application/json"`,
		`name="name" value="a"`, `name="path"`, `name="steps"`, `name="proof"`, ">Cancel<")
}

// TestCaseSave: the form writes the case file in its format (the steps one per
// line, blank lines and the \r of a form left out, the name the file's without
// its number when empty) and answers with the card, re-rendering the suite panel; a case
// without steps is refused and changes nothing, and a path out of the tests is
// refused.
func TestCaseSave(t *testing.T) {
	root := t.TempDir()
	a, _ := newProject(t, root)
	m := newModule(root, "")
	service := filepath.Base(root)

	answer, trigger := postCase(t, m, map[string]string{
		"service": service, "path": a, "name": " ",
		"context": "Two cities.\r\nOne brand.\r\n",
		"steps":   "A shopper opens the surveys. The survey is there.\r\n\r\n  The shopper moves. It is gone. \r\n",
		"proof":   "* On success\r\n** Seen in its city only\r\n",
	})
	assertHas(t, "answer", answer, `<section id="case" class="case">`, "✓ saved: 01.a.json",
		"<li>A shopper opens the surveys. The survey is there.</li><li>The shopper moves. It is gone.</li>")
	if trigger != "hurl-refresh-nav" {
		t.Errorf("HX-Trigger = %q, want hurl-refresh-nav: the suite panel marks the test", trigger)
	}
	got, err := os.ReadFile(hurlcore.CasePath(a))
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "name": "a",
  "context": "Two cities.\nOne brand.",
  "steps": [
    "A shopper opens the surveys. The survey is there.",
    "The shopper moves. It is gone."
  ],
  "proof": "* On success\n** Seen in its city only"
}
`
	if string(got) != want {
		t.Errorf("01.a.json =\n%s\nwant\n%s", got, want)
	}

	answer, trigger = postCase(t, m, map[string]string{
		"service": service, "path": a, "name": "x", "context": "kept", "steps": " \r\n ", "proof": "",
	})
	if trigger != "" {
		t.Errorf("a refused case sends HX-Trigger %q", trigger)
	}
	assertHas(t, "no steps", answer, "A test case needs at least one step", `name="name" value="x"`, ">kept</textarea>")
	if after, _ := os.ReadFile(hurlcore.CasePath(a)); string(after) != want {
		t.Errorf("a refused case changed 01.a.json:\n%s", after)
	}

	out := filepath.Join(root, "x.hurl")
	answer, _ = postCase(t, m, map[string]string{"service": service, "path": out, "steps": "one"})
	assertHas(t, "out of the tests", answer, "alert-error", "invalid path")
	if hurlcore.FileExists(hurlcore.CasePath(out)) {
		t.Error("a case was written out of the tests")
	}
}

// TestCaseBroken: a case file that is no case says why and shows what is in
// it, in the card and in the form, which warns that saving replaces it.
func TestCaseBroken(t *testing.T) {
	root := t.TempDir()
	a, _ := newProject(t, root)
	writeCase(t, a, `{"steps": "not a list"}`)
	m := newModule(root, "")

	assertHas(t, "view", viewFile(m, a),
		"alert-error", "01.a.json: json: cannot unmarshal", `{&#34;steps&#34;: &#34;not a list&#34;}`)

	rec := httptest.NewRecorder()
	m.caseView(rec, httptest.NewRequest("GET", "/api/hurl/case?edit=1&path="+url.QueryEscape(a), nil))
	assertHas(t, "form", rec.Body.String(), "saving replaces the file", `name="name" value="a"`)
}

// TestSuitePanelCases: the suite panel marks the tests with a case and counts
// them.
func TestSuitePanelCases(t *testing.T) {
	root := t.TempDir()
	a, _ := newProject(t, root)
	writeCase(t, a, `{"name": "a", "steps": ["One."]}`)
	rec := httptest.NewRecorder()
	newModule(root, "").suiteView(rec, httptest.NewRequest("GET", "/api/hurl/suite?suite=01.s", nil))
	panel := rec.Body.String()

	assertHas(t, "panel", panel, "<dt>cases</dt>", ">1 of 2 tests, no suite case</dd>")
	if n := strings.Count(panel, `class="file-case"`); n != 1 {
		t.Fatalf("panel = %s\nwant 1 test marked, got %d", panel, n)
	}
	row := panel[strings.Index(panel, `data-name="01.a.hurl"`):strings.Index(panel, `data-name="02.b.hurl"`)]
	if !strings.Contains(row, `class="file-case"`) {
		t.Errorf("row of 01.a.hurl = %s\nwant it marked", row)
	}
}

// TestSuiteCase: a suite without a case offers to write one; the form writes
// suite.json (named after the directory without its number) and answers with
// the suite's card, its steps as scenarios; a suite without scenarios or one
// that is not there is refused.
func TestSuiteCase(t *testing.T) {
	root := t.TempDir()
	a, _ := newProject(t, root)
	m := newModule(root, "")
	service := filepath.Base(root)

	rec := httptest.NewRecorder()
	m.caseView(rec, httptest.NewRequest("GET", "/api/hurl/case?suite=01.s", nil))
	assertHas(t, "card", rec.Body.String(), `<section id="suite-case" class="case">`,
		"No suite case", ">suite.json<",
		`hx-get="/api/hurl/case?service=`+service+`&amp;suite=01.s&amp;edit=1" hx-target="#suite-case"`)

	rec = httptest.NewRecorder()
	m.caseView(rec, httptest.NewRequest("GET", "/api/hurl/case?suite=01.s&edit=1", nil))
	assertHas(t, "form", rec.Body.String(), `hx-target="#suite-case"`,
		`name="suite" value="01.s"`, `name="name" value="s"`, ">Scenarios <")
	if strings.Contains(rec.Body.String(), `name="path"`) {
		t.Errorf("form = %s\nthe form of a suite posts a path", rec.Body.String())
	}

	answer, trigger := postCase(t, m, map[string]string{
		"service": service, "suite": "01.s", "context": "Orders.",
		"steps": "A shopper orders.\r\nThe shopper cancels.", "proof": "* On success\n** Both work",
	})
	assertHas(t, "answer", answer, `<section id="suite-case" class="case">`, ">Suite case<",
		"✓ saved: suite.json", ">Scenarios<", "<li>A shopper orders.</li><li>The shopper cancels.</li>")
	if trigger != "hurl-refresh-nav" {
		t.Errorf("HX-Trigger = %q, want hurl-refresh-nav", trigger)
	}
	c, ok, err := hurlcore.ReadCaseFile(filepath.Join(filepath.Dir(a), "suite.json"))
	if err != nil || !ok || c.Name != "s" || len(c.Steps) != 2 {
		t.Errorf("suite.json = %+v, %v, %v, want s with 2 steps", c, ok, err)
	}

	answer, _ = postCase(t, m, map[string]string{"service": service, "suite": "01.s", "steps": " "})
	assertHas(t, "no scenarios", answer, "A suite case needs at least one scenario")
	for _, suite := range []string{"09.none", "../01.s"} {
		answer, _ = postCase(t, m, map[string]string{"service": service, "suite": suite, "steps": "one"})
		assertHas(t, suite, answer, "alert-error", "suite not found")
	}
}

// TestSuiteOverview: the overview of a suite has its case on top, then its
// tests in order, the one with a case folded with its steps, the one without
// marked so, each opening the test; picking the suite in the navigation brings
// it out of band, the panel's own re-render does not, and the page of a suite
// with no file open shows it.
func TestSuiteOverview(t *testing.T) {
	root := t.TempDir()
	a, _ := newProject(t, root)
	writeCase(t, a, `{"name": "order", "steps": ["A shopper orders. The order is there."]}`)
	if err := os.WriteFile(filepath.Join(filepath.Dir(a), "suite.json"),
		[]byte(`{"name": "orders", "context": "Orders.", "steps": ["Ordering works."]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := newModule(root, "")
	service := filepath.Base(root)

	rec := httptest.NewRecorder()
	m.overview(rec, httptest.NewRequest("GET", "/api/hurl/overview?suite=01.s", nil))
	ov := rec.Body.String()
	assertHas(t, "overview", ov,
		`<section id="suite-case" class="case">`, `title="suite.json">orders<`, "<li>Ordering works.</li>",
		">1 / 2 described<", `data-open-file="01.a.hurl"`, `title="01.a.json">order<`,
		"<li>A shopper orders. The order is there.</li>",
		`data-open-file="02.b.hurl"`, "no test case",
		`hx-push-url="/api/hurl?service=`+service+`&amp;suite=01.s&amp;file=02.b.hurl"`, ">doc.md<")
	if strings.Index(ov, "01.a.hurl") > strings.Index(ov, "02.b.hurl") {
		t.Errorf("overview = %s\nwant the tests in their order", ov)
	}
	if strings.Count(ov, `id="case"`) != 0 {
		t.Errorf("overview = %s\nthe cards of its tests take the id of a test's card", ov)
	}

	rec = httptest.NewRecorder()
	m.suiteView(rec, httptest.NewRequest("GET", "/api/hurl/suite?suite=01.s&overview=1", nil))
	assertHas(t, "picked suite", rec.Body.String(), `class="suite-panel"`,
		`<div id="hurl-main" class="hurl-panel" hx-swap-oob="true">`, `id="suite-case"`,
		">suite and 1 of 2 tests</dd>")
	rec = httptest.NewRecorder()
	m.suiteView(rec, httptest.NewRequest("GET", "/api/hurl/suite?suite=01.s", nil))
	if strings.Contains(rec.Body.String(), "hx-swap-oob") {
		t.Errorf("panel re-render = %s\nit swaps the right panel", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	m.treePage(rec, httptest.NewRequest("GET", "/api/hurl?suite=01.s", nil))
	page := rec.Body.String()
	assertHas(t, "page", page, `id="suite-case"`, `class="file-case" title="Has a suite case"`,
		`href="/api/hurl?service=`+service+`&amp;suite=01.s" class="suite-row is-selected"`)
	if strings.Contains(page, "hx-swap-oob") || strings.Contains(page, "Pick a test of the suite") {
		t.Errorf("page = %s\nwant the overview in place, not swapped", page)
	}
}

// TestProofKind: the top lines of a proof are told by their words, English or
// Russian, failure first ("неуспех" holds "успех").
func TestProofKind(t *testing.T) {
	for text, want := range map[string]string{
		"On success":      "ok",
		"If unsuccessful": "fail",
		"On failure":      "fail",
		"При успехе":      "ok",
		"При неудаче":     "fail",
		"При неуспехе":    "fail",
		"Supporting":      "",
	} {
		if got := proofKind(text); got != want {
			t.Errorf("proofKind(%q) = %q, want %q", text, got, want)
		}
	}
}
