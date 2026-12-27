package core

import (
	"errors"
	"log/slog"
	"maps"
	"testing"
)

// configPlugin keeps the settings it was initialized with, or refuses them
// with err.
type configPlugin struct {
	fakePlugin
	err    error
	config map[string]any
}

func (p *configPlugin) Initialize(c PluginConfig) error {
	p.config = c.Config
	return p.err
}

// TestRegisterPlugin: a plugin gets its settings and joins the server; one
// that does not start, or whose name is taken, does not.
func TestRegisterPlugin(t *testing.T) {
	s := NewServer(LoadConfig(Options{Port: 8081}), slog.New(slog.DiscardHandler))
	settings := map[string]any{"mock_port": 8080}
	mocks := &configPlugin{name: "mocks"}
	if err := s.RegisterPlugin(mocks, settings); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(mocks.config, settings) {
		t.Errorf("settings = %v, want %v", mocks.config, settings)
	}

	errStart := errors.New("no database connection")
	broken := &configPlugin{name: "querier", err: errStart}
	err := s.RegisterPlugin(broken, nil)
	const want = "initialize plugin querier: no database connection"
	if err == nil || !errors.Is(err, errStart) || err.Error() != want {
		t.Errorf("a plugin that does not start: %v, want %s", err, want)
	}
	if err := s.RegisterPlugin(&fakePlugin{name: "mocks"}, nil); err == nil {
		t.Error("a second plugin of a name is registered")
	}

	if all := s.registry.all(); len(all) != 1 || all[0] != Plugin(mocks) {
		t.Errorf("plugins = %v, want mocks alone", all)
	}
}
