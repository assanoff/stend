package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
)

// suiteCommand is `stend suite`: it runs the suites of the project with their
// resets and matrices, and a failed file is an error once all of them ran.
// Without .stend/stend.yaml, or with STEND_MANIFEST=0, make remigrates the
// database and restarts the application, and hurl runs on this machine; with
// it the suites run inside the stand of the manifest (see stand.go).
type suiteCommand struct {
	// URL is before suiteOpts, since --help shows the flags in this order.
	URL string `long:"url" env:"STEND_URL" value-name:"URL" description:"base URL of the stend API, without .stend/stend.yaml (default http://localhost:8081)"`

	suiteOpts

	// skipCover leaves out the coverage report after the run, and with it
	// the restart of the application: stend test without --report.
	skipCover bool
	// urlFlag tells whether --url is on the command line: URL may also come
	// from STEND_URL. Execute of the package sets it.
	urlFlag func() bool
}

// suiteOpts are the flags of stend suite that stend test takes too.
type suiteOpts struct {
	Verbose bool   `long:"verbose" short:"v" description:"print verbose hurl output"`
	Report  bool   `long:"report"  short:"r" description:"write HTML, JSON and JUnit (junit.xml) reports in report/, with a link to it at the end; with .stend/stend.yaml in the report of the stand, .stend/state/report or .stend/state/envs/NAME/report"`
	Name    string `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: test the copy of the stand named NAME"`

	Only []string `long:"only" value-name:"SUITE" description:"run only this suite (02.orders) or .hurl file of a suite (02.orders/01.create.hurl), with the resets and the matrix of the suite (repeatable; they run in the order of the project); default: every suite"`
	Vars []string `long:"vars" value-name:"FILE" description:"take the variables of FILE in place of vars.env of each suite and over vars of the manifest (repeatable, the later wins)"`
}

// noSuites returns an error for the arguments args of the command cmd, which
// takes suites only with --only, and says how to run a part.
func noSuites(cmd string, args []string) error {
	if err := noMore(cmd, args); err != nil {
		return fmt.Errorf("%w: stend %s runs every suite of the project, "+
			"or those of --only <suite|file.hurl>; "+
			"stend run <suite|dir|file.hurl> runs one on a stand that is up, "+
			"without the resets", err, cmd)
	}
	return nil
}

func (c *suiteCommand) Execute(args []string) error {
	if err := noSuites("suite", args); err != nil {
		return err
	}
	t, err := findTarget(c.Name, newStands)
	if err != nil {
		return err
	}
	if t.env != nil {
		if c.urlFlag != nil && c.urlFlag() {
			return fmt.Errorf("--url %s: the suites of a project with "+
				".stend/stend.yaml run in its stand; %s=0 tests the stend at "+
				"--url", c.URL, manifest.ManifestVar)
		}
		warnStendURL(t.stderr)
	}
	// Ctrl-C or SIGTERM stops the run between files and kills the hurl in
	// flight; the run then ends aborted on the stend page.
	ctx, stop := signalContext()
	defer stop()
	return c.run(ctx, t)
}

// warnStendURL warns of a STEND_URL that a run in the stand of a manifest does
// not use. It is no error: the client commands take it.
func warnStendURL(stderr io.Writer) {
	if v := os.Getenv("STEND_URL"); strings.TrimSpace(v) != "" {
		_, _ = fmt.Fprintf(stderr, "[WARN] STEND_URL=%s is not used: the "+
			"suites run in the stand of .stend/stend.yaml\n", v)
	}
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

// recorded runs the suites of the target t until ctx ends; rec records the
// run, and ends it once the coverage report is built.
func (c *suiteCommand) recorded(ctx context.Context, t *target, rec *recorder) (err error) {
	var report, coverReport string
	defer func() {
		if ctx.Err() != nil { // stopped: a copy would hold up its exit
			report = ""
		}
		rec.finish(ctx, err, report, coverReport)
	}()
	if c.Report {
		report = t.report
	}
	suites, err := c.suites(t.root)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(t.stderr, "[INFO] Suites: %v\n", suiteNames(suites))
	if len(c.Only) == 0 {
		warnOutside(t.stderr, t.root)
	}
	if err := t.checkResets(suites); err != nil {
		return err
	}

	// Without a manifest the stend is at --url; with one it is the sidecar.
	base := baseURL(c.URL)
	var st testedStand = makeStand{
		root: t.root, base: base, stdout: t.stdout, stderr: t.stderr,
	}
	var ms *manifestStand
	if t.env != nil {
		ms, err = t.openTests(ctx)
		if err != nil {
			return err
		}
		defer ms.close(ctx)
		_, _ = fmt.Fprintf(t.stderr, "[INFO] Stand: %s, stend at %s\n",
			t.env.ID(), ms.base)
		st, base = ms, ms.base
	}
	ran, err := c.loop(ctx, t, st, base, suites, rec)
	if ran.reportErr != nil || !hurl.HasReport(t.report) {
		report = "" // of an earlier run, or none at all
	}
	// only a stand of a manifest has coverage, and a run that was stopped
	// does not build its report
	if ms == nil || ctx.Err() != nil {
		return err
	}
	if c.skipCover {
		if t.env.Cover {
			_, _ = fmt.Fprintln(t.stderr, "[INFO] coverage: skipped; "+
				"--report builds it")
		}
		return err
	}
	if t.cover(ctx, ms) {
		coverReport = t.env.CoverReportDir()
	}
	return err
}

// loop runs suites on the stand st, whose stend is at base; rec
// records them. The totals are of the files that ran, also with an error.
func (c *suiteCommand) loop(ctx context.Context, t *target, st testedStand, base string, suites []hurl.Suite, rec *recorder) (suiteTotals, error) {
	// The stend page shows the run live (best effort: a stend that is down or old
	// only gets a warning), under the id of the run in the history. A run that
	// returns early, on an error, ends aborted.
	rep := newReporter(base, t.root, rec, t.stderr)
	files, total := fileRuns(suites)
	rec.start(ctx, total)
	rep.start(ctx, files, total)
	finished := false
	defer func() { rep.end(ctx, !finished) }()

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

// suiteNames returns the names of suites.
func suiteNames(suites []hurl.Suite) []string {
	names := make([]string, len(suites))
	for i, s := range suites {
		names[i] = s.Name
	}
	return names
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
func (c *suiteCommand) runSuites(ctx context.Context, t *target, st testedStand, rep *reporter, queue <-chan hurl.Suite) (ran suiteTotals, err error) {
	if c.Report {
		// also after an error or a Ctrl-C: the report has the files that ran
		defer func() { ran.reportErr = st.saveReport(ctx) }()
	}
	opts := hurlOptions(c.Vars, c.Verbose, c.Report)

	// runFiles runs the suite files with the before and between resets,
	// injecting the variant's extra variables (extra) as --variable; variant
	// is the label of the matrix variant, "" without a matrix.
	runFiles := func(s hurl.Suite, variant string, extra []string) error {
		if err := resetAndSeed(ctx, st, s.Before, s.Seed); err != nil {
			return fmt.Errorf("reset before=%q (%s): %w", s.Before, s.Name, err)
		}
		o := opts
		o.ExtraVars, o.Variant = extra, variant
		o, err := st.options(o)
		if err != nil {
			return err
		}
		for i, f := range s.Files {
			if i > 0 && s.Between != "none" && s.Between != "" {
				if err := resetAndSeed(ctx, st, s.Between, s.Seed); err != nil {
					return fmt.Errorf("reset between=%q (%s): %w", s.Between, s.Name, err)
				}
			}
			_, _ = fmt.Fprintf(t.stderr, "[INFO] Running %s\n", f)
			rep.running(ctx, f)
			outcome, err := hurl.RunFile(ctx, f, o)
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return fmt.Errorf("%w at %s", errInterrupted, f)
			}
			rep.done(ctx, f, variant, outcome)
			if outcome.OK {
				ran.passed++
			} else {
				ran.failed++
			}
		}
		return nil
	}

	// runMatrix runs s once for each of variants, the application with the
	// variables of the variant it takes, and with its own after the last one
	// or an error.
	runMatrix := func(s hurl.Suite, variants []hurl.Variant) (err error) {
		usedAppEnv := false
		defer func() {
			if !usedAppEnv {
				return
			}
			errReset := resetAppEnv(ctx, st)
			switch {
			case errReset == nil:
			case err == nil:
				err = fmt.Errorf("app-env-reset (%s): %w", s.Name, errReset)
			default:
				_, _ = fmt.Fprintf(t.stderr, "[WARN] app-env-reset (%s): %v\n",
					s.Name, errReset)
			}
		}()
		for _, v := range variants {
			_, _ = fmt.Fprintf(t.stderr, "[INFO] ── %s variant: %s ──\n",
				s.Name, v.Label)
			appEnv, hurlExtra := splitVars(v.Vars, s.AppEnv)
			if len(appEnv) > 0 {
				usedAppEnv = true
				if err := st.appEnv(ctx, appEnv); err != nil {
					return fmt.Errorf("app-env-set %v (%s): %w", appEnv, s.Name, err)
				}
			}
			if err := runFiles(s, v.Label, hurlExtra); err != nil {
				return err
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
		if dropped > 0 {
			_, _ = fmt.Fprintf(t.stderr, "[WARN] %s: matrix truncated to %d, "+
				"%d dropped\n", s.Name, hurl.MaxMatrixVariants, dropped)
		}
		_, _ = fmt.Fprintf(t.stderr, "[INFO] %s: matrix, %d variant(s)\n",
			s.Name, len(variants))
		if err := runMatrix(s, variants); err != nil {
			return ran, err
		}
	}

	return ran, nil
}

// splitVars splits vars, the NAME=value of a matrix variant: those whose names
// are in appKeys, the keys of env in suite.conf, go to the application, the
// rest to hurl.
func splitVars(vars, appKeys []string) (appEnv, hurlExtra []string) {
	for _, kv := range vars {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(appKeys, name) {
			appEnv = append(appEnv, kv)
		} else {
			hurlExtra = append(hurlExtra, kv)
		}
	}
	return appEnv, hurlExtra
}

// printTotals prints the last line of a run that ran all its files to w;
// failed files are its error, and so is a report that could not be saved.
func printTotals(w io.Writer, ran suiteTotals) error {
	_, _ = fmt.Fprintf(w, "SUITE: passed=%d failed=%d (files=%d)\n", ran.passed,
		ran.failed, ran.passed+ran.failed)
	switch {
	case ran.reportErr != nil:
		return &reportError{failed: filesFailedError(ran.failed), err: ran.reportErr}
	case ran.failed > 0:
		return filesFailedError(ran.failed)
	}
	return nil
}

// filesFailedError is the error of a run that ran all its files, this many of
// them failed.
type filesFailedError int

func (n filesFailedError) Error() string {
	return fmt.Sprintf("%d file(s) failed", int(n))
}

// reportError is the error of a run that ran all its files but could not
// save its report. Failed files matter more: with some it reads as
// filesFailedError, and is one too.
type reportError struct {
	failed filesFailedError // 0: every file passed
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
		_, _ = fmt.Fprintf(w, "[REPORT] HTML report: file://%s\n", abs)
	}
}
