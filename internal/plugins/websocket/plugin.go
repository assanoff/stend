// Package websocket is the module of the sidecar that connects to Centrifugo as
// the users of a test and keeps the messages they get.
package websocket

import (
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"github.com/assanoff/stend/internal/core"
)

// Plugin is a client of Centrifugo: a connection for each user, which records
// what the user's channel gets.
type Plugin struct {
	wsURL              string
	tokenSecret        string
	subscriptionSecret string

	mu          sync.RWMutex
	connections map[int]*connectionInstance // by user id
}

// New creates a WebSocket plugin.
func New() *Plugin {
	return &Plugin{connections: map[int]*connectionInstance{}}
}

// Name returns the plugin name, the one of its routes.
func (p *Plugin) Name() string { return "websocket" }

// DisplayName returns the name shown to people.
func (p *Plugin) DisplayName() string { return "WebSocket Client" }

// Description returns the plugin description.
func (p *Plugin) Description() string {
	return "Centrifugo WebSocket client for testing real-time messages"
}

// Icon returns the plugin icon.
func (p *Plugin) Icon() string { return "🔌" }

// Initialize takes the address of Centrifugo and the secrets of its tokens from
// config: ws_url, token_secret and subscription_secret, all required.
func (p *Plugin) Initialize(config core.PluginConfig) error {
	for _, setting := range []struct {
		key string
		dst *string
	}{
		{"ws_url", &p.wsURL},
		{"token_secret", &p.tokenSecret},
		{"subscription_secret", &p.subscriptionSecret},
	} {
		*setting.dst, _ = config.Config[setting.key].(string)
		if *setting.dst == "" {
			return fmt.Errorf("%s is required in config", setting.key)
		}
	}
	slog.Info("WebSocket plugin initialized successfully")
	return nil
}

// Install registers the routes with full paths through the transport seam (no router import).
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("POST /api/websocket/connect", http.HandlerFunc(p.connectHandler))
	handle("GET /api/websocket/messages", http.HandlerFunc(p.messagesHandler))
	handle("DELETE /api/websocket/disconnect", http.HandlerFunc(p.disconnectHandler))
	handle("GET /api/websocket/status", http.HandlerFunc(p.statusHandler))
}

// HasUI reports whether the plugin has a UI.
func (p *Plugin) HasUI() bool { return false }

// UIPath returns the UI path.
func (p *Plugin) UIPath() string { return "" }

// HealthCheck is always fine: the plugin connects when a test asks it to.
func (p *Plugin) HealthCheck() error { return nil }

// Close closes the connections of the users.
func (p *Plugin) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for userID, conn := range p.connections {
		conn.close()
		slog.Info("WebSocket connection closed", "user_id", userID)
	}
	return nil
}
