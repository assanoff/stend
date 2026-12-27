// Package scenario is the UI for scenario bundles. A scenario is an ordered list of
// steps (a reference to a .hurl test or inline hurl) run back to back as ONE .hurl
// (variables flow between steps). Service-scoped, like hurl: scenarios live under
// <service>/scenarios. Compilation/execution use the shared engine (internal/scenario +
// internal/hurl). Form mutations are server round-trips (htmx) + DnD (scenario-dnd.js).
package scenario

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/assanoff/stend/internal/core"
	hurlcore "github.com/assanoff/stend/internal/hurl"
)

// Plugin is the scenario bundles UI module.
type Plugin struct {
	module *module
}

// New creates the module. workspaceRoot is the workspace root (as in hurl).
func New(workspaceRoot string) *Plugin {
	return &Plugin{module: newModule(workspaceRoot)}
}

// Name returns the plugin name, the one of its routes.
func (p *Plugin) Name() string { return "scenario" }

// DisplayName returns the name shown to people.
func (p *Plugin) DisplayName() string { return "Scenario" }

// Description returns the plugin description.
func (p *Plugin) Description() string {
	return "Scenario bundles: a set of tests run back to back as one e2e run"
}

// Icon returns the plugin icon.
func (p *Plugin) Icon() string { return "🧩" }

// Initialize has nothing to set up: New does it.
func (p *Plugin) Initialize(core.PluginConfig) error { return nil }

// Install registers the routes through the transport seam.
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("GET /api/scenario", http.HandlerFunc(p.module.listPage))
	handle("GET /api/scenario/edit", http.HandlerFunc(p.module.editPage))
	handle("GET /api/scenario/import", http.HandlerFunc(p.module.importPage))
	handle("POST /api/scenario/mutate", http.HandlerFunc(p.module.mutate))
	handle("POST /api/scenario/preview", http.HandlerFunc(p.module.preview))
	handle("POST /api/scenario/save", http.HandlerFunc(p.module.save))
	handle("POST /api/scenario/run", http.HandlerFunc(p.module.run))
	handle("GET /api/scenario/events", http.HandlerFunc(p.module.events))
}

// HasUI reports whether the plugin has a UI.
func (p *Plugin) HasUI() bool { return true }

// UIPath returns the UI path.
func (p *Plugin) UIPath() string { return "/api/scenario" }

// HealthCheck is always fine: the plugin needs only its files.
func (p *Plugin) HealthCheck() error { return nil }

// Close is a no-op: the plugin holds nothing open.
func (p *Plugin) Close() error { return nil }

// module is the workspace-scoped state (like hurl.module). extraVars are HURL_VAR_*
// from the environment (container hosts) for runs.
type module struct {
	workspaceRoot string
	extraVars     []string
}

func newModule(workspaceRoot string) *module {
	if workspaceRoot == "" {
		if wd, err := os.Getwd(); err == nil {
			workspaceRoot = wd
		} else {
			workspaceRoot = "."
		}
	}
	return &module{workspaceRoot: workspaceRoot, extraVars: collectHurlVars()}
}

func collectHurlVars() []string {
	var out []string
	for _, e := range os.Environ() {
		if after, ok := strings.CutPrefix(e, "HURL_VAR_"); ok {
			out = append(out, after)
		}
	}
	return out
}

// resolveService returns a service by name (?service=); empty with a single service → that one.
func (m *module) resolveService(name string) (*hurlcore.Service, error) {
	ws, err := hurlcore.DiscoverWorkspace(m.workspaceRoot)
	if err != nil {
		return nil, err
	}
	if name == "" {
		if len(ws.Services) == 1 {
			return &ws.Services[0], nil
		}
		return nil, fmt.Errorf("no service given (?service=)")
	}
	svc := ws.Service(name)
	if svc == nil {
		return nil, fmt.Errorf("service not found: %s", name)
	}
	return svc, nil
}
