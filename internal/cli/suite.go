package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/assanoff/stend/internal/hurl"
)

// suiteCommand is `stend suite`: the single suite orchestrator. Discovery and
// runs use the internal/hurl engine. Understands the [matrix] section.
// Aggregates the runs and returns a non-zero exit code on failures (without
// masking). Run it from the project directory. Without .stend/stend.yaml (or
// with STEND_MANIFEST=0) DB resets (before/between) and app restarts for
// app-env go through make and hurl runs on this machine; with it the suites
// run inside the stand of the manifest (see stand.go).
type suiteCommand struct {
	clientOpts
	Verbose bool   `long:"verbose" short:"v" description:"verbose hurl output"`
	Report  bool   `long:"report"  short:"r" description:"HTML report in report/, with a link to it at the end; with .stend/stend.yaml in the report of the stand, .stend/state/report or .stend/state/envs/NAME/report"`
	Name    string `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: test the copy of the stand named NAME"`
}

func (c *suiteCommand) Execute(_ []string) error {
	t, err := findTarget(c.Name, newStands)
	if err != nil {
		return err
	}
	// Ctrl-C or SIGTERM stops the run between files and kills the hurl in
	// flight; the run then ends aborted on the stend page.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt,
		syscall.SIGTERM)
	defer stop()
	return c.run(ctx, t)
}

// run runs the suites of the target t until ctx ends.
func (c *suiteCommand) run(ctx context.Context, t *target) error {
	root := t.root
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
	fmt.Fprintf(t.stderr, "[INFO] Suites: %v\n", names)
	if err := t.checkResets(col.Suites); err != nil {
		return err
	}

	// Without a manifest the stend is at --url; with one it is the sidecar.
	var st stand = makeStand{root: root, base: c.base()}
	base := c.base()
	ms, err := t.openStand(ctx)
	if err != nil {
		return err
	}
	if ms != nil {
		defer ms.close()
		fmt.Fprintf(t.stderr, "[INFO] Stand: %s, stend at %s\n", t.env.ID(), ms.base)
		st, base = ms, ms.base
	}
	err = c.loop(ctx, t, st, base, col)
	if ms != nil && ctx.Err() == nil {
		ms.cover(ctx)
	}
	return err
}

// loop runs the suites of col on the stand st, whose stend is at base.
func (c *suiteCommand) loop(ctx context.Context, t *target, st stand, base string,
	col *hurl.Collection) error {
	// The stend page shows the run live (best effort: a stend that is down or old
	// only gets a warning). A run that returns early, on an error, ends aborted.
	rep := newReporter(base, t.root, t.stderr)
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
		if err := st.reset(ctx, s.Before); err != nil {
			return fmt.Errorf("reset before=%q (%s): %w", s.Before, s.Name, err)
		}
		o := opts
		o.ExtraVars = extra
		o = st.options(o)
		for i, f := range s.Files {
			if i > 0 && s.Between != "none" && s.Between != "" {
				if err := st.reset(ctx, s.Between); err != nil {
					return fmt.Errorf("reset between=%q (%s): %w", s.Between, s.Name, err)
				}
			}
			fmt.Fprintf(t.stderr, "[INFO] Running %s\n", f)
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
			fmt.Fprintf(t.stderr, "[WARN] %s: matrix truncated to %d, %d dropped\n", s.Name, hurl.MaxMatrixVariants, dropped)
		}
		fmt.Fprintf(t.stderr, "[INFO] %s: matrix, %d variant(s)\n", s.Name, len(variants))
		appEnvSet := make(map[string]bool, len(s.AppEnv))
		for _, k := range s.AppEnv {
			appEnvSet[k] = true
		}
		usedAppEnv := false
		for _, v := range variants {
			fmt.Fprintf(t.stderr, "[INFO] ── %s variant: %s ──\n", s.Name, v.Label)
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
				if err := st.appEnv(ctx, appEnv); err != nil {
					return fmt.Errorf("app-env-set %v (%s): %w", appEnv, s.Name, err)
				}
				usedAppEnv = true
			}
			if err := runFiles(s, hurlExtra); err != nil {
				return err
			}
		}
		if usedAppEnv {
			if err := st.appEnv(ctx, nil); err != nil {
				return fmt.Errorf("app-env-reset (%s): %w", s.Name, err)
			}
		}
	}

	finished = true
	if c.Report {
		printReportLink(t.stdout, t.report)
	}
	fmt.Fprintf(t.stdout, "SUITE: passed=%d failed=%d (files=%d)\n", passed, failed, passed+failed)
	if failed > 0 {
		return fmt.Errorf("%d file(s) failed", failed)
	}
	return nil
}

// printReportLink prints a file:// link to the HTML report in dir to w.
func printReportLink(w io.Writer, dir string) {
	if abs, err := filepath.Abs(filepath.Join(dir, "index.html")); err == nil && hurl.FileExists(abs) {
		fmt.Fprintf(w, "[REPORT] HTML report: file://%s\n", abs)
	}
}
