package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/assanoff/stend/internal/hurl"
)

// suiteCommand is `stend suite`: the single suite orchestrator. Discovery and
// runs use the internal/hurl engine; DB resets (before/between) and app restarts
// for app-env go through make. Understands the [matrix] section. Aggregates the
// runs and returns a non-zero exit code on failures (without masking). Run it
// from the project directory.
type suiteCommand struct {
	clientOpts
	Verbose bool `long:"verbose" short:"v" description:"verbose hurl output"`
	Report  bool `long:"report"  short:"r" description:"HTML report in report/ + link at the end"`
}

func (c *suiteCommand) Execute(_ []string) error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	col, err := hurl.Discover(root)
	if err != nil {
		return err
	}
	if len(col.Suites) == 0 {
		return fmt.Errorf("no suites found under %s/tests/", root)
	}
	names := make([]string, len(col.Suites))
	for i, s := range col.Suites {
		names[i] = s.Name
	}
	fmt.Fprintf(os.Stderr, "[INFO] Suites: %v\n", names)

	// Ctrl-C or SIGTERM stops the run between files and kills the hurl in flight;
	// the run then ends aborted on the stend page.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The stend page shows the run live (best effort: a stend that is down or old
	// only gets a warning). A run that returns early, on an error, ends aborted.
	rep := newReporter(c.base(), root, os.Stderr)
	var files []string
	total := 0
	for _, s := range col.Suites {
		variants, _ := hurl.ExpandMatrix(s.Matrix)
		files = append(files, s.Files...)
		total += len(s.Files) * max(1, len(variants))
	}
	rep.start(files, total)
	finished := false
	defer func() { rep.end(!finished) }()

	opts := hurl.Options{Mode: hurl.ModeTest}
	if c.Verbose {
		opts.Mode = hurl.ModeVerbose
	}
	if c.Report {
		opts.Mode = hurl.ModeReport
	}

	var passed, failed int
	// runFiles runs the suite files with the before and between resets,
	// injecting the variant's extra variables (extra) as --variable.
	runFiles := func(s hurl.Suite, extra []string) error {
		if err := applyReset(root, c.base(), s.Before); err != nil {
			return fmt.Errorf("reset before=%q (%s): %w", s.Before, s.Name, err)
		}
		o := opts
		o.ExtraVars = extra
		for i, f := range s.Files {
			if i > 0 && s.Between != "none" && s.Between != "" {
				if err := applyReset(root, c.base(), s.Between); err != nil {
					return fmt.Errorf("reset between=%q (%s): %w", s.Between, s.Name, err)
				}
			}
			fmt.Fprintf(os.Stderr, "[INFO] Running %s\n", f)
			rep.running(f)
			began := time.Now()
			ok, err := hurl.Run(ctx, f, o, nil)
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return fmt.Errorf("interrupted at %s", f)
			}
			rep.done(f, hurl.RunOutcome(f, o, ok, time.Since(began)))
			if ok {
				passed++
			} else {
				failed++
			}
		}
		return nil
	}

	for _, s := range col.Suites {
		variants, dropped := hurl.ExpandMatrix(s.Matrix)
		if len(variants) == 0 {
			if err := runFiles(s, nil); err != nil {
				return err
			}
			continue
		}
		// Run once per matrix variant.
		if dropped > 0 {
			fmt.Fprintf(os.Stderr, "[WARN] %s: matrix truncated to %d, %d dropped\n", s.Name, hurl.MaxMatrixVariants, dropped)
		}
		fmt.Fprintf(os.Stderr, "[INFO] %s: matrix, %d variant(s)\n", s.Name, len(variants))
		appEnvSet := make(map[string]bool, len(s.AppEnv))
		for _, k := range s.AppEnv {
			appEnvSet[k] = true
		}
		usedAppEnv := false
		for _, v := range variants {
			fmt.Fprintf(os.Stderr, "[INFO] ── %s variant: %s ──\n", s.Name, v.Label)
			// split the pairs into hurl variables and application env (app-env).
			var hurlExtra, appEnv []string
			for _, kv := range v.Vars {
				name, _, _ := strings.Cut(kv, "=")
				if appEnvSet[name] {
					appEnv = append(appEnv, kv)
				} else {
					hurlExtra = append(hurlExtra, kv)
				}
			}
			if len(appEnv) > 0 {
				if err := runMake(root, "app-env-set", "ENV="+strings.Join(appEnv, " ")); err != nil {
					return fmt.Errorf("app-env-set %v (%s): %w", appEnv, s.Name, err)
				}
				usedAppEnv = true
			}
			if err := runFiles(s, hurlExtra); err != nil {
				return err
			}
		}
		if usedAppEnv {
			if err := runMake(root, "app-env-reset"); err != nil {
				return fmt.Errorf("app-env-reset (%s): %w", s.Name, err)
			}
		}
	}

	finished = true
	if c.Report {
		printReportLink()
	}
	fmt.Printf("SUITE: passed=%d failed=%d (files=%d)\n", passed, failed, passed+failed)
	if failed > 0 {
		return fmt.Errorf("%d file(s) failed", failed)
	}
	return nil
}

// printReportLink prints a file:// link to the HTML report.
func printReportLink() {
	if abs, err := filepath.Abs(filepath.Join("report", "index.html")); err == nil && hurl.FileExists(abs) {
		fmt.Printf("[REPORT] HTML report: file://%s\n", abs)
	}
}
