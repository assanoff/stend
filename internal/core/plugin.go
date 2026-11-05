package core

// Plugin is a stend module.
//
// Routes are registered through the SkitModule interface (see server.go): a
// module implements Install and attaches its routes to skit rest/router (the
// transport layer). The base Plugin does not depend on an HTTP framework.
type Plugin interface {
	// Name returns the plugin's unique name (used in URLs)
	Name() string

	// DisplayName returns a human-readable name for the UI
	DisplayName() string

	// Description returns the plugin description
	Description() string

	// Icon returns the UI icon (a CSS class or an emoji)
	Icon() string

	// Initialize initializes the plugin with its configuration
	Initialize(config PluginConfig) error

	// HasUI returns true if the plugin has a UI component
	HasUI() bool

	// UIPath returns the path to the plugin's UI component for the frontend
	// For example: "/plugins/mockserver"
	UIPath() string

	// HealthCheck checks the plugin's state
	// Returns nil if the plugin works normally
	HealthCheck() error

	// Close shuts the plugin down gracefully
	Close() error
}

// PluginConfig holds a plugin's configuration
type PluginConfig struct {
	// Enabled reports whether the plugin is active
	Enabled bool

	// Config holds plugin-specific settings
	Config map[string]any
}

// PluginMetadata holds plugin metadata for the API
type PluginMetadata struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	Icon        string `json:"icon"`
	Enabled     bool   `json:"enabled"`
	HasUI       bool   `json:"has_ui"`
	UIPath      string `json:"ui_path,omitempty"`
	Healthy     bool   `json:"healthy"`
}

// ToMetadata converts a plugin into API metadata
func ToMetadata(plugin Plugin) PluginMetadata {
	healthy := plugin.HealthCheck() == nil
	return PluginMetadata{
		Name:        plugin.Name(),
		DisplayName: plugin.DisplayName(),
		Description: plugin.Description(),
		Icon:        plugin.Icon(),
		Enabled:     true,
		HasUI:       plugin.HasUI(),
		UIPath:      plugin.UIPath(),
		Healthy:     healthy,
	}
}
