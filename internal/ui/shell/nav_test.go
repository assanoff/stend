package shell

import "testing"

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
