package websocket

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/assanoff/stend/internal/core"
)

// Plugin is a Centrifugo WebSocket client plugin
type Plugin struct {
	module *Module
}

// New creates a WebSocket plugin
func New() *Plugin {
	return &Plugin{}
}

func (p *Plugin) Name() string {
	return "websocket"
}

func (p *Plugin) DisplayName() string {
	return "WebSocket Client"
}

func (p *Plugin) Description() string {
	return "Centrifugo WebSocket client for testing real-time messages"
}

func (p *Plugin) Icon() string {
	return "🔌"
}

func (p *Plugin) Initialize(config core.PluginConfig) error {
	wsURL, ok := config.Config["ws_url"].(string)
	if !ok || wsURL == "" {
		return fmt.Errorf("ws_url is required in config")
	}

	tokenSecret, ok := config.Config["token_secret"].(string)
	if !ok || tokenSecret == "" {
		return fmt.Errorf("token_secret is required in config")
	}

	subscriptionSecret, ok := config.Config["subscription_secret"].(string)
	if !ok || subscriptionSecret == "" {
		return fmt.Errorf("subscription_secret is required in config")
	}

	module, err := newModule(wsURL, tokenSecret, subscriptionSecret)
	if err != nil {
		return fmt.Errorf("failed to initialize websocket: %w", err)
	}

	p.module = module
	slog.Info("WebSocket plugin initialized successfully")
	return nil
}

// Install registers the routes with full paths through the transport seam (no router import).
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("POST /api/websocket/connect", http.HandlerFunc(p.module.connectHandler))
	handle("GET /api/websocket/messages", http.HandlerFunc(p.module.getMessagesHandler))
	handle("DELETE /api/websocket/disconnect", http.HandlerFunc(p.module.disconnectHandler))
	handle("GET /api/websocket/status", http.HandlerFunc(p.module.getStatusHandler))
}

func (p *Plugin) HasUI() bool {
	return false
}

func (p *Plugin) UIPath() string {
	return ""
}

func (p *Plugin) HealthCheck() error {
	if p.module == nil {
		return fmt.Errorf("websocket module not initialized")
	}
	return nil
}

func (p *Plugin) Close() error {
	if p.module != nil {
		return p.module.Close()
	}
	return nil
}
