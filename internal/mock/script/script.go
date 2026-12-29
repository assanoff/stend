// Package script renders dynamic mock responses: a Go template producing a
// YAML or JSON reply, or a Lua script returning a table.
package script

import (
	"context"
	"fmt"

	"github.com/assanoff/stend/internal/mock"
)

// Render runs a stub script against a captured request and returns the
// reply it describes. The end of ctx stops a Lua script.
func Render(ctx context.Context, s *mock.Script, req *mock.Incoming) (*mock.Reply, error) {
	switch s.Engine {
	case mock.EngineGoTemplate, mock.EngineGoTemplateYAML:
		return renderYAML(s.Source, req)
	case mock.EngineGoTemplateJSON:
		return renderJSON(s.Source, req)
	case mock.EngineLua:
		return renderLua(ctx, s.Source, req)
	}
	return nil, fmt.Errorf("invalid engine: %q", s.Engine)
}

// failed prefixes an engine error with what the engine was doing. The
// text ends up in the 601 answer, so the wording is kept stable.
func failed(doing string, err error) error {
	return fmt.Errorf("%s: %w", doing, err)
}
