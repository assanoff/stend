// Package origin tells the requests that a page of another site makes through
// the browser of its visitor. stend has no authentication: its servers refuse
// such requests, or any page could use the stands of this machine. A site can
// also point its own name at this machine (DNS rebinding): to the browser its
// page is then one of stend, and only the name in the Host header tells.
package origin

import (
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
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

// privateDomains end the names that nobody can register for a public site:
// those of this machine, of a private network and of a Kubernetes cluster.
var privateDomains = []string{".localhost", ".local", ".internal", ".test", ".svc"}

// PrivateHost tells whether host, a Host header, cannot be the name of a public
// site: an address, a name without a dot, as localhost and the services of a
// compose file, or one under a private domain. The page of another site has the
// name of its site there, wherever that name points.
func PrivateHost(host string) bool {
	h := Hostname(host)
	if net.ParseIP(h) != nil || !strings.Contains(h, ".") {
		return true
	}
	return slices.ContainsFunc(privateDomains, func(domain string) bool {
		return strings.HasSuffix(h, domain)
	})
}

// Hostname returns the name of the host of a request, as host names
// compare: in lower case, without the port, the brackets of an IPv6
// address and a final dot.
func Hostname(host string) string {
	h := strings.ToLower(host)
	if name, _, err := net.SplitHostPort(h); err == nil { // h has a port
		h = name
	} else {
		h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	}
	return strings.TrimSuffix(h, ".")
}
