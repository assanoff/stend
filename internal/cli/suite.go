package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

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
	suiteOpts
	// Run is the run of the history that the agent claimed for this
	// process: it records into that run instead of a new one.
	Run string `long:"run" value-name:"ID" hidden:"true" description:"record into the run ID of the history, which the agent claimed"`

	// skipCover leaves out the coverage report after the run, and with it
	// the restart of the application: stend test without --report.
	skipCover bool
}

// suiteOpts are the flags of stend suite that stend test takes too.
type suiteOpts struct {
	Verbose bool   `long:"verbose" short:"v" description:"verbose hurl output"`
	Report  bool   `long:"report"  short:"r" description:"HTML, JSON and JUnit (junit.xml) reports in report/, with a link to it at the end; with .stend/stend.yaml in the report of the stand, .stend/state/report or .stend/state/envs/NAME/report"`
	Name    string `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: test the copy of the stand named NAME"`

	Only []string `long:"only" value-name:"SUITE" description:"run only this suite (02.orders) or .hurl file of a suite (02.orders/01.create.hurl), with the resets and the matrix of the suite (repeatable; they run in the order of the project); default: every suite"`
	Vars []string `long:"vars" description:"path to --variables-file (repeatable — overlay stack, later wins; otherwise vars.env of each suite)"`
}

// noSuites returns an error for the arguments args of the command cmd, which
// takes suites only with --only, and says how to run a part.
func noSuites(cmd string, args []string) error {
	err := noMore(cmd, args)
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: stend %s runs every suite of the project, or "+
		"those of --only <suite|file.hurl>; stend run <suite|dir|file.hurl> "+
		"runs one on a stand that is up, without the resets", err, cmd)
}

func (c *suiteCommand) Execute(args []string) error {
	if err := noSuites("suite", args); err != nil {
		return err
	}
	if c.Run != "" {
		ctx, stop := signalContext()
		defer stop()
		return c.attached(ctx, func() (*target, error) {
			return findTarget(c.Name, newStands)
		})
	}
	t, err := findTarget(c.Name, newStands)
	if err != nil {
		return err
	}
	// Ctrl-C or SIGTERM stops the run between files and kills the hurl in
	// flight; the run then ends aborted on the stend page.
	ctx, stop := signalContext()
	defer stop()
	return c.run(ctx, t)
}

// run runs the suites of the target t until ctx ends, recorded in the
// history as a new run.
func (c *suiteCommand) run(ctx context.Context, t *target) error {
	if err := checkVars(c.Vars); err != nil {
		return err
	}
	if err := c.check(t); err != nil {
		return err
	}
	rec, err := startRecord(ctx, t)
	if err != nil {
		return err
	}
	return c.recorded(ctx, t, rec)
}

// attached runs the suites into the run c.Run of the history, which the
// agent claimed and keeps alive, on the target find returns. A run that is
// not running is refused as it is; any error after the attach, a target
// that is not found or not the run's included, ends the run aborted.
func (c *suiteCommand) attached(ctx context.Context,
	find func() (*target, error)) error {
	rec, run, err := attachRecord(ctx, c.Run, os.Stderr)
	if err != nil {
		return err
	}
	t, err := find()
	if err == nil {
		err = checkAttached(run, t)
	}
	if err != nil {
		rec.finish(err, "", "")
		return err
	}
	rec.warnTo(t.stderr)
	rec.revision(t)
	return c.recorded(ctx, t, rec)
}

// recorded runs the suites of the target t until ctx ends; rec records the
// run, and ends it once the coverage report is built.
func (c *suiteCommand) recorded(ctx context.Context, t *target,
	rec *recorder) (err error) {
	var report, coverReport string
	defer func() {
		if ctx.Err() != nil { // stopped: a copy would hold up its exit
			report = ""
		}
		rec.finish(err, report, coverReport)
	}()
	if c.Report {
		report = t.report
	}
	root := t.root
	suites, err := c.suites(root)
	if err != nil {
		return err
	}
	names := make([]string, len(suites))
	for i, s := range suites {
		names[i] = s.Name
	}
	fmt.Fprintf(t.stderr, "[INFO] Suites: %v\n", names)
	// a run of the agent has had no check of its seeds yet
	if err := errors.Join(t.checkSeeds(suites), t.checkResets(suites)); err != nil {
		return err
	}

	// Without a manifest the stend is at --url; with one it is the sidecar.
	base := c.base()
	var st testedStand = makeStand{root: root, base: base, stdout: t.stdout,
		stderr: t.stderr}
	ms, err := t.openStand(ctx)
	if err != nil {
		return err
	}
	if ms != nil {
		defer ms.close()
		fmt.Fprintf(t.stderr, "[INFO] Stand: %s, stend at %s\n", t.env.ID(), ms.base)
		st, base = ms, ms.base
	}
	ran, err := c.loop(ctx, t, st, base, suites, rec)
	if ran.reportErr != nil {
		report = "" // what is there is of an earlier run
	}
	switch {
	case ms == nil || ctx.Err() != nil:
	case c.skipCover:
		if t.env.Cover {
			fmt.Fprintln(t.stderr, "[INFO] coverage: skipped; "+
				"--report builds it")
		}
	case t.cover(ctx, ms):
		coverReport = t.env.CoverReportDir()
	}
	return err
}

// loop runs suites on the stand st, whose stend is at base; rec
// records them. The totals are of the files that ran, also with an error.
func (c *suiteCommand) loop(ctx context.Context, t *target, st testedStand,
	base string, suites []hurl.Suite,
	rec *recorder) (suiteTotals, error) {
	// The stend page shows the run live (best effort: a stend that is down or old
	// only gets a warning), under the id of the run in the history. A run that
	// returns early, on an error, ends aborted.
	rep := newReporter(base, t.root, rec, t.stderr)
	files, total := fileRuns(suites)
	rec.start(total)
	rep.start(files, total)
	finished := false
	defer func() { rep.end(!finished) }()

	ran, err := c.runSuites(ctx, t, st, rep, suiteQueue(suites))
	if err != nil {
		return ran, err
	}
	finished = true
	if c.Report && ran.reportErr == nil {
		printReportLink(t.stdout, t.report)
	}
	return ran, printTotals(t.stdout, ran)
}

// fileRuns returns the files of suites and the number of their runs: files ×
// matrix variants.
func fileRuns(suites []hurl.Suite) (files []string, total int) {
	for _, s := range suites {
		variants, _ := hurl.ExpandMatrix(s.Matrix)
		files = append(files, s.Files...)
		total += len(s.Files) * max(1, len(variants))
	}
	return files, total
}

// suiteQueue returns a closed channel that holds suites in their order: every
// receive takes the next one, whoever asks.
func suiteQueue(suites []hurl.Suite) <-chan hurl.Suite {
	queue := make(chan hurl.Suite, len(suites))
	for _, s := range suites {
		queue <- s
	}
	close(queue)
	return queue
}

// suiteTotals are the results of the suites that ran on one stand, or on all
// copies of a parallel run.
type suiteTotals struct {
	passed, failed int // file runs
	// reportErr tells why the report of the run could not be saved.
	reportErr error
}

// runSuites runs the suites it takes from queue on the stand st, each whole
// and in order, until the queue is empty; rep reports them. The error is for
// a run that stopped; a report that could not be saved is in the totals.
func (c *suiteCommand) runSuites(ctx context.Context, t *target,
	st testedStand, rep *reporter,
	queue <-chan hurl.Suite) (ran suiteTotals, err error) {
	if c.Report {
		// also after an error or a Ctrl-C: the report has the files that ran
		defer func() { ran.reportErr = st.saveReport(ctx) }()
	}
	opts := hurl.Options{Mode: hurl.ModeTest, VarFiles: c.Vars}
	if c.Verbose {
		opts.Mode = hurl.ModeVerbose
	}
	if c.Report {
		opts.Mode = hurl.ModeReport
	}

	// runFiles runs the suite files with the before and between resets,
	// injecting the variant's extra variables (extra) as --variable; variant
	// is the label of the matrix variant, "" without a matrix.
	runFiles := func(s hurl.Suite, variant string, extra []string) error {
		if err := resetAndSeed(ctx, st, s.Before, s.Seed); err != nil {
			return fmt.Errorf("reset before=%q (%s): %w", s.Before, s.Name, err)
		}
		o := opts
		o.ExtraVars, o.Variant = extra, variant
		o = st.options(o)
		for i, f := range s.Files {
			if i > 0 && s.Between != "none" && s.Between != "" {
				if err := resetAndSeed(ctx, st, s.Between, s.Seed); err != nil {
					return fmt.Errorf("reset between=%q (%s): %w", s.Between, s.Name, err)
				}
			}
			fmt.Fprintf(t.stderr, "[INFO] Running %s\n", f)
			rep.running(f)
			outcome, err := hurl.RunFile(ctx, f, o)
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return fmt.Errorf("interrupted at %s", f)
			}
			rep.done(f, variant, outcome)
			if outcome.OK {
				ran.passed++
			} else {
				ran.failed++
			}
		}
		return nil
	}

	for s := range queue {
		variants, dropped := hurl.ExpandMatrix(s.Matrix)
		if len(variants) == 0 {
			if err := runFiles(s, "", nil); err != nil {
				return ran, err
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
					return ran, fmt.Errorf("app-env-set %v (%s): %w", appEnv, s.Name, err)
				}
				usedAppEnv = true
			}
			if err := runFiles(s, v.Label, hurlExtra); err != nil {
				return ran, err
			}
		}
		if usedAppEnv {
			if err := st.appEnv(ctx, nil); err != nil {
				return ran, fmt.Errorf("app-env-reset (%s): %w", s.Name, err)
			}
		}
	}

	return ran, nil
}

// printTotals prints the last line of a run that ran all its files to w;
// failed files are its error, and so is a report that could not be saved.
func printTotals(w io.Writer, ran suiteTotals) error {
	fmt.Fprintf(w, "SUITE: passed=%d failed=%d (files=%d)\n", ran.passed,
		ran.failed, ran.passed+ran.failed)
	switch {
	case ran.reportErr != nil:
		return &reportError{failed: filesFailed(ran.failed),
			err: ran.reportErr}
	case ran.failed > 0:
		return filesFailed(ran.failed)
	}
	return nil
}

// filesFailed is the error of a run that ran all its files, this many of
// them failed.
type filesFailed int

func (n filesFailed) Error() string {
	return fmt.Sprintf("%d file(s) failed", int(n))
}

// reportError is the error of a run that ran all its files but could not
// save its report. Failed files matter more: with some it reads as
// filesFailed, and is one too.
type reportError struct {
	failed filesFailed // 0: every file passed
	err    error
}

func (e *reportError) Error() string {
	if e.failed > 0 {
		return e.failed.Error()
	}
	return e.err.Error()
}

// Unwrap returns the failed files, if any, and the error of the report.
func (e *reportError) Unwrap() []error {
	if e.failed > 0 {
		return []error{e.failed, e.err}
	}
	return []error{e.err}
}

// printReportLink prints a file:// link to the HTML report in dir to w.
func printReportLink(w io.Writer, dir string) {
	if abs, err := filepath.Abs(filepath.Join(dir, "index.html")); err == nil && hurl.FileExists(abs) {
		fmt.Fprintf(w, "[REPORT] HTML report: file://%s\n", abs)
	}
}
