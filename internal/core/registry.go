package core

import (
	"fmt"
	"sync"

	"log/slog"
)

// Registry manages the plugin lifecycle
type Registry struct {
	plugins map[string]Plugin
	mu      sync.RWMutex
}

// NewRegistry creates a new plugin registry
func NewRegistry() *Registry {
	return &Registry{
		plugins: make(map[string]Plugin),
	}
}

// Register adds a plugin to the registry
func (r *Registry) Register(plugin Plugin) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	name := plugin.Name()
	if _, exists := r.plugins[name]; exists {
		return fmt.Errorf("plugin %s already registered", name)
	}

	r.plugins[name] = plugin
	slog.Info("Plugin registered", "plugin", plugin.DisplayName())
	return nil
}

// Get returns a plugin by name
func (r *Registry) Get(name string) (Plugin, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	plugin, ok := r.plugins[name]
	return plugin, ok
}

// List returns the metadata of all registered plugins
func (r *Registry) List() []PluginMetadata {
	r.mu.RLock()
	defer r.mu.RUnlock()

	metadata := make([]PluginMetadata, 0, len(r.plugins))
	for _, plugin := range r.plugins {
		metadata = append(metadata, ToMetadata(plugin))
	}
	return metadata
}

// GetAll returns all plugins
func (r *Registry) GetAll() []Plugin {
	r.mu.RLock()
	defer r.mu.RUnlock()

	plugins := make([]Plugin, 0, len(r.plugins))
	for _, plugin := range r.plugins {
		plugins = append(plugins, plugin)
	}
	return plugins
}

// CloseAll shuts all plugins down gracefully
func (r *Registry) CloseAll() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	var errs []error
	for _, plugin := range r.plugins {
		if err := plugin.Close(); err != nil {
			slog.Error("Failed to close plugin", "plugin", plugin.Name(), "error", err)
			errs = append(errs, fmt.Errorf("plugin %s: %w", plugin.Name(), err))
		} else {
			slog.Info("Plugin closed", "plugin", plugin.DisplayName())
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("errors closing plugins: %v", errs)
	}
	return nil
}

// Count returns the number of registered plugins
func (r *Registry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.plugins)
}
