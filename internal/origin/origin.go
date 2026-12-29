// Package origin tells the requests that a page of another site makes through
// the browser of its visitor. stend has no authentication: its servers refuse
// such requests, or any page could use the stands of this machine.
package origin

import (
	"net/http"
	"net/url"
	"path"
	"strings"
)

// Foreign tells whether a page of another origin makes r, as its headers
// show: a Sec-Fetch-Site of cross-site or same-site, unless r is a
// top-level navigation, or an Origin whose host is not the Host of r. A
// request without a browser's headers, as curl, hurl and stend send, is not
// foreign.
func Foreign(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		if !topLevel(r) {
			return true
		}
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err != nil || !strings.EqualFold(u.Host, r.Host)
}

// topLevel tells whether r opens a page in a tab: a navigation by GET, as
// a link or a redirect makes, whose answer is the document of the tab
// rather than of a frame in another page. An event stream is no page: a
// sidecar runs tests for it, so another site must not open one in a tab
// either.
func topLevel(r *http.Request) bool {
	return r.Method == http.MethodGet &&
		r.Header.Get("Sec-Fetch-Mode") == "navigate" &&
		r.Header.Get("Sec-Fetch-Dest") == "document" &&
		path.Base(path.Clean(r.URL.Path)) != eventsPath
}

// eventsPath ends the path of every event stream of a sidecar that acts:
// GET /api/hurl/events and GET /api/scenario/events run tests.
const eventsPath = "events"
