package core

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
)

// registry holds the initialized plugins by name.
type registry struct {
	plugins map[string]Plugin
	mu      sync.RWMutex
}

func newRegistry() *registry {
	return &registry{plugins: map[string]Plugin{}}
}

// register adds a plugin; its name must be new.
func (r *registry) register(plugin Plugin) error {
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

// all returns the plugins, in no order.
func (r *registry) all() []Plugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Collect(maps.Values(r.plugins))
}

// list returns the metadata of the plugins, in no order.
func (r *registry) list() []metadata {
	list := []metadata{} // an empty list is [] in the JSON answers
	for _, plugin := range r.all() {
		list = append(list, metadataOf(plugin))
	}
	return list
}

// closeAll shuts all plugins down gracefully.
func (r *registry) closeAll() error {
	var errs []error
	for _, plugin := range r.all() {
		if err := plugin.Close(); err != nil {
			errs = append(errs, fmt.Errorf("plugin %s: %w", plugin.Name(), err))
			continue
		}
		slog.Info("Plugin closed", "plugin", plugin.DisplayName())
	}
	return errors.Join(errs...)
}
