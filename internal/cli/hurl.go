package cli

// DB reset orchestration for `run`/`suite`. Hurl discovery and runs live in the
// shared internal/hurl engine (a single runner for CLI and UI). remigrate is
// delegated to make: migrations are part of the stack's orchestration.

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	"github.com/assanoff/stend/internal/hurl"
)

// applyReset resets the DB before or between suites. truncate/truncate-restart
// go straight to the querier (hurl.ResetViaQuerier, no make→curl hop);
// remigrate needs the stack's migration orchestration → goes through make.
// base is the base URL of the running stend (for the querier request).
func applyReset(root, base, spec string) error {
	handled, err := hurl.ResetViaQuerier(context.Background(), base, spec)
	if err != nil {
		return err
	}
	if handled {
		return nil // "" / "none" / truncate* — done (or nothing to do).
	}
	// Non-querier strategies: remigrate (and anything unknown, with a warning).
	if spec != "remigrate" {
		fmt.Fprintf(os.Stderr, "[WARN] suite.conf: unknown strategy %q → remigrate\n", spec)
	}
	return runMake(root, "remigrate")
}

// runMake runs `make -C <root> <args…>`, streaming its output.
func runMake(root string, args ...string) error {
	cmd := exec.Command("make", append([]string{"-C", root}, args...)...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
