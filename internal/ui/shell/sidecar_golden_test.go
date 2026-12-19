package shell_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/a-h/templ"

	"github.com/assanoff/stend/internal/golden"
	hurl "github.com/assanoff/stend/internal/plugins/hurl/templates"
	mockserver "github.com/assanoff/stend/internal/plugins/mockserver/templates"
	querier "github.com/assanoff/stend/internal/plugins/querier/templates"
	scenario "github.com/assanoff/stend/internal/plugins/scenario/templates"
	"github.com/assanoff/stend/internal/ui/apidocs"
	"github.com/assanoff/stend/internal/ui/shell"
)

// TestSidecarPages: the pages of the sidecar (stend serve) that go through
// the shell render byte for byte as they did before the shell took its
// navigation items (testdata/golden): every page of every module, and the
// shell's own parts as the sidecar calls them.
func TestSidecarPages(t *testing.T) {
	pages := map[string]templ.Component{
		"sidecar-querier": querier.QuerierPage(),
		"sidecar-api":     apidocs.Page(nil, "v1.2.3", "127.0.0.1:8081"),
		"sidecar-hurl": hurl.Page(hurl.PageView{Root: "/src/orders",
			Services: []hurl.ServiceView{{Name: "orders", FileCount: 1,
				Suites: []hurl.SuiteView{{Name: "01.create",
					Key: "orders/01.create"}}}},
			Suites: 1, Files: 1}),
		"sidecar-hurl-edit": hurl.EditPage(hurl.EditView{Service: "orders",
			Path: "tests/01.create/01.order.hurl", Name: "01.order.hurl",
			Content: "GET http://app/health\nHTTP 200\n"}),
		"sidecar-scenario": scenario.ListPage(scenario.ListView{
			Services: []scenario.ServiceScenarios{{Service: "orders",
				Scenarios: []scenario.ScenarioLink{{Name: "checkout"}}}}}),
		"sidecar-scenario-edit": scenario.EditPage(scenario.EditView{
			Service: "orders", Path: "scenarios/checkout.yaml",
			Name: "checkout"}),
		"sidecar-mockserver-history": mockserver.HistoryPage(nil, "",
			nil, mockserver.HistoryFilterState{Limit: 50}),
		"sidecar-mockserver-mocks":     mockserver.MocksPage(nil, "", nil),
		"sidecar-mockserver-visualize": mockserver.VisualizePage(nil, ""),
		"sidecar-head":                 shell.HeadAssets(),
	}
	for _, it := range shell.DefaultNav() {
		pages["sidecar-navbar-"+it.Slug] = shell.Navbar(it.Slug)
	}
	pages["sidecar-navbar-none"] = shell.Navbar("")
	for name, page := range pages {
		t.Run(name, func(t *testing.T) {
			var b bytes.Buffer
			if err := page.Render(context.Background(), &b); err != nil {
				t.Fatal(err)
			}
			golden.Check(t, name, b.Bytes())
		})
	}
}
