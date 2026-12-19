package shell

import (
	"context"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

// TestDefaultNavReports: the navbar always links the hurl report and the coverage
// report of the latest run, without hx-boost (they are pages with a head of their
// own), whichever way the run was made.
func TestDefaultNavReports(t *testing.T) {
	want := map[string]string{"Report": "/api/hurl/report/", "Coverage": "/api/hurl/report/coverage/"}
	for _, it := range DefaultNav() {
		href, ok := want[it.Label]
		if !ok {
			continue
		}
		if it.Href != href || !it.NoBoost {
			t.Errorf("%s = %s, boost %t; want %s without boost", it.Label, it.Href, !it.NoBoost, href)
		}
		delete(want, it.Label)
	}
	if len(want) != 0 {
		t.Errorf("navbar lacks %v", want)
	}
}

// TestLayoutWith: a layout given its navigation items renders them, and
// only them, marking the active one and boosting all but the NoBoost ones;
// Layout and Navbar render DefaultNav.
func TestLayoutWith(t *testing.T) {
	nav := []NavItem{
		{Label: "Projects", Href: "/projects", Slug: "projects"},
		{Label: "Runs", Href: "/runs", Slug: "runs"},
		{Label: "Files", Href: "/files/", Slug: "files", NoBoost: true},
	}
	var b strings.Builder
	child := templ.Raw("<p>the page</p>")
	ctx := templ.WithChildren(context.Background(), child)
	if err := LayoutWith(nav, "Runs", "runs").Render(ctx, &b); err != nil {
		t.Fatal(err)
	}
	page := b.String()
	for _, want := range []string{
		"<title>Runs - stend</title>",
		`<div class="navbar-menu">` +
			`<a href="/projects" class="nav-link" hx-boost="true">` +
			`Projects</a>` +
			`<a href="/runs" class="nav-link active" hx-boost="true">Runs</a>` +
			`<a href="/files/" class="nav-link">Files</a></div>`,
		`<main class="content"><p>the page</p></main>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %s:\n%s", want, page)
		}
	}
	if strings.Contains(page, DefaultNav()[0].Href) {
		t.Errorf("the page has the sidecar's navigation:\n%s", page)
	}

	for _, c := range []templ.Component{Layout("Querier", "querier"),
		Navbar("querier")} {
		b.Reset()
		if err := c.Render(ctx, &b); err != nil {
			t.Fatal(err)
		}
		for _, it := range DefaultNav() {
			if !strings.Contains(b.String(), `<a href="`+it.Href+`"`) {
				t.Errorf("no item %s of DefaultNav:\n%s", it.Label, b.String())
			}
		}
	}
}
