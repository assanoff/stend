package cli

import (
	"fmt"
	"strings"
	"testing"

	skconfig "github.com/assanoff/skit/config"
	"github.com/jessevdk/go-flags"

	"github.com/assanoff/stend/internal/golden"
)

// The flags and environment variables of stend serve, the sidecar of every
// stand, stay as they are: the stands and the projects that run it set them
// (testdata/golden/serve-options.txt).
func TestServeOptions(t *testing.T) {
	p := skconfig.NewParser(&Opts{})
	serve := p.Find("serve")
	if serve == nil {
		t.Fatal("no command serve")
	}
	var b strings.Builder
	for _, g := range append([]*flags.Group{p.Group}, serve.Group) {
		writeOptions(&b, g)
	}
	golden.Check(t, "serve-options", []byte(b.String()))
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
