package cli

// DB reset orchestration for `run`/`suite`. Hurl discovery and runs live in the
// shared internal/hurl engine (a single runner for CLI and UI). remigrate is
// delegated to make: migrations are part of the stack's orchestration.

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/assanoff/stend/internal/hurl"
)

// makeStand is the stand of a project without a manifest, tested as before:
// the querier of the stend at base truncates, make in root remigrates and
// recreates the application, and hurl runs on this machine.
type makeStand struct {
	root string
	base string
}

func (s makeStand) reset(ctx context.Context, spec string) error {
	return reset(ctx, s.base, spec, os.Stderr, func() error {
		return runMake(s.root, "remigrate")
	})
}

func (s makeStand) appEnv(_ context.Context, vars []string) error {
	if len(vars) == 0 {
		return runMake(s.root, "app-env-reset")
	}
	return runMake(s.root, "app-env-set", "ENV="+strings.Join(vars, " "))
}

func (makeStand) options(opts hurl.Options) hurl.Options {
	return opts
}

// reset resets the DB before or between suites by spec: "", none and the
// truncates go to the querier of the stend at base; remigrate, and an
// unknown spec after a warning on w, run remigrate.
func reset(ctx context.Context, base, spec string, w io.Writer,
	remigrate func() error) error {
	handled, err := hurl.ResetViaQuerier(ctx, base, spec)
	if err != nil || handled {
		return err
	}
	if spec != "remigrate" {
		fmt.Fprintf(w, "[WARN] suite.conf: unknown strategy %q → "+
			"remigrate\n", spec)
	}
	return remigrate()
}

// runMake runs `make -C <root> <args…>`, streaming its output.
func runMake(root string, args ...string) error {
	cmd := exec.Command("make", append([]string{"-C", root}, args...)...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
