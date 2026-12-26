package cli

// The stand of a project without a manifest, and the DB resets of `run` and
// `suite`. Hurl discovery and runs live in the shared internal/hurl engine
// (a single runner for CLI and UI). Without a manifest remigrate is
// delegated to make: migrations are part of the stack's orchestration; the
// stand of a manifest runs reset.remigrate (manifestStand, in stand.go).

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/assanoff/stend/internal/hurl"
)

// makeStand is the stand of a project without a manifest, tested as before:
// the querier of the stend at base truncates, make in root remigrates and
// recreates the application, and hurl runs on this machine. The output of
// make goes to stdout and stderr, the warnings to stderr.
type makeStand struct {
	root   string
	base   string
	stdout io.Writer
	stderr io.Writer
}

func (s makeStand) reset(ctx context.Context, spec string) error {
	return reset(ctx, s.base, spec, s.stderr, func() error {
		return s.make("remigrate")
	})
}

func (s makeStand) appEnv(_ context.Context, vars []string) error {
	if len(vars) == 0 {
		return s.make("app-env-reset")
	}
	return s.make("app-env-set", "ENV="+strings.Join(vars, " "))
}

func (makeStand) options(opts hurl.Options) hurl.Options {
	return opts
}

// saveReport does nothing: hurl on this machine writes the report where it
// belongs.
func (makeStand) saveReport(context.Context) error {
	return nil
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

// make runs `make -C <root> <args…>`, streaming its output.
func (s makeStand) make(args ...string) error {
	cmd := exec.Command("make", append([]string{"-C", s.root}, args...)...)
	cmd.Stdout = s.stdout
	cmd.Stderr = s.stderr
	return cmd.Run()
}
