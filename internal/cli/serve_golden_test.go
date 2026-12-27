package cli

import (
	"fmt"
	"strings"
	"testing"

	skitconfig "github.com/assanoff/skit/config"
	"github.com/jessevdk/go-flags"

	"github.com/assanoff/stend/internal/golden"
)

// The flags and environment variables of stend serve, the sidecar of every
// stand, stay as they are: the stands and the projects that run it set them
// (testdata/golden/serve-options.txt).
func TestServeOptions(t *testing.T) {
	golden.Check(t, "serve-options", commandOptions(t, "serve"))
}

// The flags, environment variables and defaults of stend server are those
// docs/history.md and docs/API.md give
// (testdata/golden/server-options.txt).
func TestServerOptions(t *testing.T) {
	golden.Check(t, "server-options", commandOptions(t, "server"))
}

// commandOptions returns a line for each option of the command name and of
// the options of stend before it.
func commandOptions(t *testing.T, name string) []byte {
	t.Helper()
	p := skitconfig.NewParser(&Opts{})
	cmd := p.Find(name)
	if cmd == nil {
		t.Fatalf("no command %s", name)
	}
	var b strings.Builder
	for _, g := range append([]*flags.Group{p.Group}, cmd.Group) {
		writeOptions(&b, g)
	}
	return []byte(b.String())
}

// writeOptions writes a line for each option of g and of its groups: its
// names, environment variable and default.
func writeOptions(b *strings.Builder, g *flags.Group) {
	for _, o := range g.Options() {
		var names []string
		if o.ShortName != 0 {
			names = append(names, "-"+string(o.ShortName))
		}
		if o.LongName != "" {
			names = append(names, "--"+o.LongNameWithNamespace())
		}
		fmt.Fprintf(b, "%s env=%s default=%s\n", strings.Join(names, " "),
			o.EnvKeyWithNamespace(), strings.Join(o.Default, ","))
	}
	for _, sub := range g.Groups() {
		writeOptions(b, sub)
	}
}
