package core

import "net/http"

// Plugin is a stend module.
type Plugin interface {
	// Name returns the plugin's unique name (used in URLs).
	Name() string

	// DisplayName returns a human-readable name for the UI.
	DisplayName() string

	// Description returns the plugin description.
	Description() string

	// Icon returns the UI icon (a CSS class or an emoji).
	Icon() string

	// Initialize initializes the plugin with its configuration.
	Initialize(config PluginConfig) error

	// Install registers the routes of an initialized plugin with their full
	// paths (`/api/{name}/…`) through handle, which takes a "METHOD /pattern"
	// and a plain http.Handler: a module depends on net/http, not on the
	// router (skit rest/router).
	Install(handle func(pattern string, h http.Handler))

	// HasUI returns true if the plugin has a UI component.
	HasUI() bool

	// UIPath returns the path to the plugin's UI component for the frontend,
	// such as "/plugins/mockserver".
	UIPath() string

	// HealthCheck returns nil if the plugin works normally.
	HealthCheck() error

	// Close shuts the plugin down gracefully.
	Close() error
}

// PluginConfig holds a plugin's configuration.
type PluginConfig struct {
	// Config holds plugin-specific settings.
	Config map[string]any
}

// metadata is what the API tells of a plugin (GET /api/plugins, /api/health).
type metadata struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	Icon        string `json:"icon"`
	Enabled     bool   `json:"enabled"`
	HasUI       bool   `json:"has_ui"`
	UIPath      string `json:"ui_path,omitempty"`
	Healthy     bool   `json:"healthy"`
}

// metadataOf returns the metadata of plugin, asking for its health.
func metadataOf(plugin Plugin) metadata {
	return metadata{
		Name:        plugin.Name(),
		DisplayName: plugin.DisplayName(),
		Description: plugin.Description(),
		Icon:        plugin.Icon(),
		Enabled:     true,
		HasUI:       plugin.HasUI(),
		UIPath:      plugin.UIPath(),
		Healthy:     plugin.HealthCheck() == nil,
	}
}
