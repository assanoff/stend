package hurl

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/plugins/hurl/templates"
)

// TestSuitePanel: the panel of a suite lists its files with their description,
// requests, deep link and result slot, and has the suite's actions; the file of
// the link is selected.
func TestSuitePanel(t *testing.T) {
	root := t.TempDir()
	a, b := newProject(t, root)
	src := "# Create an order\n# and pay it.\nGET http://localhost/\nHTTP 200\n"
	if err := os.WriteFile(a, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	m := newModule(root, "")
	rec := httptest.NewRecorder()
	m.suiteView(rec, httptest.NewRequest("GET", "/api/hurl/suite?suite=01.s&file=02.b.hurl", nil))
	panel := rec.Body.String()

	service := filepath.Base(root)
	assertHas(t, "panel", panel,
		`class="suite-panel"`, `data-key="`+service+`/01.s"`, ">tests/01.s<",
		`id="`+templates.SuiteDetailID(filepath.Dir(a))+`"`, "not run yet",
		`id="`+templates.ResultID(a)+`"`, `id="`+templates.ResultID(b)+`"`,
		">1 request · Create an order<",
		`hx-push-url="/api/hurl?service=`+service+`&amp;suite=01.s&amp;file=01.a.hurl"`,
		`hx-get="/api/hurl/suite?service=`+service+`&amp;suite=01.s"`,
		`hx-trigger="hurl-refresh-nav from:body"`, "Run suite")
	if strings.Count(panel, `class="file-item is-selected"`) != 1 ||
		!strings.Contains(panel, `class="file-item is-selected" data-name="02.b.hurl"`) {
		t.Errorf("panel = %s\nwant 02.b.hurl, only it, selected", panel)
	}
	if strings.Contains(panel, "and pay it") {
		t.Errorf("panel = %s\nwant only the first line of the description", panel)
	}

	rec = httptest.NewRecorder()
	m.suiteView(rec, httptest.NewRequest("GET", "/api/hurl/suite?suite=09.none", nil))
	assertHas(t, "panel of a suite that is gone", rec.Body.String(), "alert-error", "suite not found: 09.none")
}

// TestSuitePanelEmpty: a suite without files (just created) has a panel that
// offers to add one and no run.
func TestSuitePanelEmpty(t *testing.T) {
	root := t.TempDir()
	newProject(t, root)
	if err := os.MkdirAll(filepath.Join(root, "tests", "02.new"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := newModule(root, "")
	rec := httptest.NewRecorder()
	m.suiteView(rec, httptest.NewRequest("GET", "/api/hurl/suite?suite=02.new", nil))
	panel := rec.Body.String()

	assertHas(t, "panel", panel, "No test files yet", "before the suite: none")
	if strings.Contains(panel, "Run suite") {
		t.Errorf("panel = %s\nan empty suite offers a run", panel)
	}
}

// TestTreePageDeepLink: the page opens the suite and the file of its address:
// the suite row is selected, its panel and the file's view are in, and a link to
// what is gone opens the page with nothing selected. Both left columns have
// their collapse button, and the page puts back what the viewer collapsed.
func TestTreePageDeepLink(t *testing.T) {
	root := t.TempDir()
	a, _ := newProject(t, root)
	m := newModule(root, "")

	rec := httptest.NewRecorder()
	m.treePage(rec, httptest.NewRequest("GET", "/api/hurl?suite=01.s&file=01.a.hurl", nil))
	page := rec.Body.String()
	assertHas(t, "page", page,
		`class="suite-row is-selected"`, `class="suite-panel"`,
		`class="file-item is-selected" data-name="01.a.hurl"`,
		`id="entry-cfg" data-path="`+a+`"`, "1 suite · 2 tests",
		`class="btn btn-xs btn-ghost btn-icon col-toggle" data-col="nav"`,
		`class="btn btn-xs btn-ghost btn-icon col-toggle" data-col="suite"`,
		`localStorage.getItem("hurl-collapsed")`)
	if strings.Contains(page, "hx-swap-oob") {
		t.Error("the page renders an out-of-band swap")
	}

	for _, target := range []string{"/api/hurl", "/api/hurl?suite=09.none", "/api/hurl?suite=01.s&file=../x.hurl"} {
		rec = httptest.NewRecorder()
		m.treePage(rec, httptest.NewRequest("GET", target, nil))
		page = rec.Body.String()
		if target == "/api/hurl?suite=01.s&file=../x.hurl" {
			assertHas(t, target, page, `class="suite-panel"`, `id="suite-case"`)
			continue
		}
		assertHas(t, target, page, "Pick a suite on the left", "Pick a test of the suite")
		if strings.Contains(page, "is-selected") {
			t.Errorf("%s: something is selected", target)
		}
	}
}
