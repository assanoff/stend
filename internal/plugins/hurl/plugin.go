// Package hurl is the Hurl Runner UI module: a tree of suites plus runs with live
// SSE progress. Execution goes through the shared engine in internal/hurl. Needs a
// mounted tests/ directory and the hurl binary in the image (see the stend Dockerfile).
package hurl

import (
	"net/http"

	"github.com/assanoff/stend/internal/core"
)

// Plugin is the hurl UI module (implements core.Plugin plus the Install seam).
type Plugin struct {
	module *module
}

// New creates the Hurl Runner module. workspaceRoot is the workspace root (the
// directory with the services' test bundles; empty means cwd). selfBase is the
// base URL of this same stend (http://localhost:<port>): the UI resets the DB
// through its own /api/querier.
func New(workspaceRoot, selfBase string) *Plugin {
	return &Plugin{module: newModule(workspaceRoot, selfBase)}
}

// Name returns the plugin name, the one of its routes.
func (p *Plugin) Name() string { return "hurl" }

// DisplayName returns the name shown to people.
func (p *Plugin) DisplayName() string { return "Hurl Runner" }

// Description returns the plugin description.
func (p *Plugin) Description() string {
	return "Browse and run hurl suites with live progress (SSE)"
}

// Icon returns the plugin icon.
func (p *Plugin) Icon() string { return "🧪" }

// Initialize has nothing to set up: New does it.
func (p *Plugin) Initialize(core.PluginConfig) error { return nil }

// Install registers the routes through the transport seam.
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("GET /api/hurl", http.HandlerFunc(p.module.treePage))
	handle("GET /api/hurl/nav", http.HandlerFunc(p.module.navFragment))
	handle("GET /api/hurl/tree", http.HandlerFunc(p.module.treeJSON))
	handle("GET /api/hurl/file", http.HandlerFunc(p.module.fileView))
	handle("POST /api/hurl/file", http.HandlerFunc(p.module.createFile))
	handle("GET /api/hurl/run", http.HandlerFunc(p.module.runFragment))
	handle("GET /api/hurl/events", http.HandlerFunc(p.module.events))
	// live progress of every run, from the UI or `stend suite` on the host: the
	// runner posts its steps, the navigation follows them (hx-sse:connect).
	handle("POST /api/hurl/progress", http.HandlerFunc(p.module.progress))
	handle("GET /api/hurl/live", http.HandlerFunc(p.module.liveStream))
	// editor: writes into the mounted tests/ directory (rw).
	handle("POST /api/hurl/save", http.HandlerFunc(p.module.save))
	handle("POST /api/hurl/step", http.HandlerFunc(p.module.stepSave))
	handle("POST /api/hurl/check", http.HandlerFunc(p.module.check))
	handle("POST /api/hurl/format", http.HandlerFunc(p.module.format))
	handle("GET /api/hurl/suite", http.HandlerFunc(p.module.suiteView))
	handle("POST /api/hurl/suite", http.HandlerFunc(p.module.createSuite))
	handle("GET /api/hurl/vars", http.HandlerFunc(p.module.varsView))
	handle("POST /api/hurl/vars", http.HandlerFunc(p.module.varsSave))
	// env management: service configs (.env* + tests/<suite>/vars.env) from the UI.
	handle("GET /api/hurl/config", http.HandlerFunc(p.module.configList))
	handle("POST /api/hurl/config/file", http.HandlerFunc(p.module.configFileSave))
	// suite description (doc.md): markdown rendering (goldmark) + edit/create.
	handle("GET /api/hurl/doc", http.HandlerFunc(p.module.docView))
	handle("POST /api/hurl/doc", http.HandlerFunc(p.module.docSave))
	// case of a test (<name>.json beside <name>.hurl) or a suite (suite.json):
	// what it checks, in plain words; its card and the form that writes it.
	handle("GET /api/hurl/case", http.HandlerFunc(p.module.caseView))
	handle("POST /api/hurl/case", http.HandlerFunc(p.module.caseSave))
	// overview of a suite: its case (suite.json) over the cases of its tests.
	handle("GET /api/hurl/overview", http.HandlerFunc(p.module.overview))
	// plain-text editor (a simpler UI): just the page; save/check/format treat
	// .hurl as text, without a structured form.
	handle("GET /api/hurl/edit", http.HandlerFunc(p.module.editPage))
	// static files of the HTML report (index.html + store/…); relative links in
	// index.html resolve under the same prefix.
	handle("GET /api/hurl/report/", p.module.reportFiles())
}

// HasUI reports whether the plugin has a UI.
func (p *Plugin) HasUI() bool { return true }

// UIPath returns the UI path.
func (p *Plugin) UIPath() string { return "/api/hurl" }

// HealthCheck is always fine: a missing hurl is not fatal.
func (p *Plugin) HealthCheck() error { return nil }

// Close is a no-op: the plugin holds nothing open (see CloseStreams).
func (p *Plugin) Close() error { return nil }

var _ core.StreamCloser = (*Plugin)(nil)

// CloseStreams ends the live streams of the pages (core.StreamCloser), so a
// stopping server does not wait on them.
func (p *Plugin) CloseStreams() { p.module.live.close() }
