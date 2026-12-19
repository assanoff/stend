// Package shell is the shared stend UI wrapper: a common Layout + Navbar with
// the navigation items they are given — the sidecar's DefaultNav, which all
// its UI modules share, or the pages of stend server their own — plus the
// shared <head> assets (HeadAssets) and the icon set (Icon). A leaf package
// (no dependencies on core/modules), imported by module templ packages.
package shell

import "github.com/a-h/templ"

// NavItem is a top navigation item.
type NavItem struct {
	Label string
	Href  string
	Slug  string // marks the active item
	// NoBoost disables hx-boost for the item. Needed for pages whose <head>
	// differs from HeadAssets (their own stylesheets or scripts): a boosted
	// navigation swaps only the <body> and ignores the response <head>, so
	// those assets would be missing until a full reload.
	NoBoost bool
}

// DefaultNav is the single list of navigation items for the UI modules of the
// sidecar (stend serve). One source of truth: both the shared shell (querier
// etc.) and the mockserver navbar render it.
func DefaultNav() []NavItem {
	return []NavItem{
		{Label: "MockServer", Href: "/api/mockserver/history", Slug: "mockserver"},
		{Label: "Querier", Href: "/api/querier", Slug: "querier"},
		{Label: "Hurl", Href: "/api/hurl", Slug: "hurl"},
		{Label: "Scenario", Href: "/api/scenario", Slug: "scenario"},
		{Label: "API", Href: "/api/docs", Slug: "api"},
		// The report and the coverage of the latest run, from the UI or on the host:
		// pages with a head of their own, so no boost.
		{Label: "Report", Href: "/api/hurl/report/", Slug: "report", NoBoost: true},
		{Label: "Coverage", Href: "/api/hurl/report/coverage/", Slug: "coverage", NoBoost: true},
	}
}

// BoostAttrs returns the hx-boost attributes for a navigation item: enabled by
// default, except for NoBoost items (see NavItem.NoBoost). The attribute sits
// on the <a> itself, so htmx 4 needs no :inherited modifier for it.
// Exported because mockserver renders DefaultNav() with its own navbar.
func BoostAttrs(it NavItem) templ.Attributes {
	if it.NoBoost {
		return nil
	}
	return templ.Attributes{"hx-boost": "true"}
}

// NavLinkClass returns the navigation link class, marking the active item.
func NavLinkClass(active bool) string {
	if active {
		return "nav-link active"
	}
	return "nav-link"
}
