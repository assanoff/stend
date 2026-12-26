// Package grpcbridge is the module of the sidecar that calls the gRPC API of
// the service under test for tests that speak HTTP: a test sends the request
// message as JSON and gets the outcome of the call as JSON.
//
// The module calls one server, its target, and keeps no connection to it: a
// run recreates the application, which then has another address.
package grpcbridge

import (
	"errors"
	"net/http"

	"github.com/assanoff/stend/internal/core"
)

// Plugin calls the gRPC server of the service under test.
type Plugin struct {
	target      string
	descriptors string
}

// New returns the module for the gRPC server at target, a host:port.
// descriptors is the path of a descriptor set that describes its services;
// empty, the server is asked by reflection.
func New(target, descriptors string) *Plugin {
	return &Plugin{target: target, descriptors: descriptors}
}

// Name returns the plugin name, the one of its routes.
func (p *Plugin) Name() string { return "grpc" }

// DisplayName returns the display name.
func (p *Plugin) DisplayName() string { return "gRPC Bridge" }

// Description returns the plugin description.
func (p *Plugin) Description() string {
	return "Calls the gRPC API of the service under test with JSON"
}

// Icon returns the plugin icon.
func (p *Plugin) Icon() string { return "🔌" }

// Initialize checks that there is a target. It does not connect to it: the
// application starts after the sidecar.
func (p *Plugin) Initialize(core.PluginConfig) error {
	if p.target == "" {
		return errors.New("GRPC_TARGET is not set")
	}
	return nil
}

// Install registers the routes through the transport seam of the core.
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("POST /api/grpc/{service}/{method}", http.HandlerFunc(p.callHandler))
}

// HasUI reports whether the plugin has a UI.
func (p *Plugin) HasUI() bool { return false }

// UIPath returns the UI path.
func (p *Plugin) UIPath() string { return "" }

// HealthCheck is always fine and never asks the target: the application waits
// until the sidecar is healthy.
func (p *Plugin) HealthCheck() error { return nil }

// Close has nothing to close: every call closes its connection.
func (p *Plugin) Close() error { return nil }
