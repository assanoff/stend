package cli

// stend test --parallel N: the suites of one run on N copies of the stand,
// side by side. A copy is a plain named copy of the stand, and runs the
// suites as stend suite does; what is shared is the queue of suites, the
// build of the sources and the run of the history.

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
)

// copies returns how many copies of the stand of the project m the run is
// asked to use: --parallel, else parallel of the manifest, else 1.
func (c *testCommand) copies(m *manifest.Manifest) (int, error) {
	n := 1
	if m.Parallel != nil {
		n = *m.Parallel
	}
	if c.Parallel != nil {
		n = *c.Parallel
	}
	if n < 1 || n > manifest.MaxParallel {
		return 0, fmt.Errorf("--parallel %d: want a number of copies from 1 to %d",
			n, manifest.MaxParallel)
	}
	return n, nil
}

// copyName returns the name of the copy i, from 2, that a parallel run adds
// to the stand name: default--2 beside the default stand, b--2 beside the
// copy b.
func copyName(name string, i int) string {
	return cmp.Or(name, environ.DefaultName) + "--" + strconv.Itoa(i)
}

// isCopyOf tells whether name is one that copyName gives a copy of the stand
// base, as default--2 of "" and b--3 of b.
func isCopyOf(name, base string) bool {
	num, ok := strings.CutPrefix(name,
		cmp.Or(base, environ.DefaultName)+"--")
	i, err := strconv.Atoi(num)
	return ok && err == nil && i >= 2 && name == copyName(base, i)
}

// standCopy is one of the stands of a parallel run.
type standCopy struct {
	// t is the target of the stand; its output, and that of its driver, has
	// the name of the copy in front of every line.
	t *target
	// tried tells that stend began to start the copy, up that it is up.
	tried, up      bool
	stdout, stderr *lineWriter // of t
	// ms is the stand once its suites could start.
	ms *manifestStand
	// ran are the totals of the suites the copy ran.
	ran suiteTotals
}

// parallel runs suites on n copies of the stand: that of t and n-1 beside it.
// The run is recorded once, on the stand of t.
func (c *testCommand) parallel(ctx context.Context, s *stands, t *target, suites []hurl.Suite, n int) error {
	var mu sync.Mutex
	copies := make([]*standCopy, n)
	for i := range copies {
		sc, err := newStandCopy(s, t, i+1, &mu)
		if err != nil {
			return err
		}
		copies[i] = sc
	}
	// the recorder warns between the lines of the copies
	t.stderr = &lineWriter{mu: &mu, w: s.stderr}
	rec, err := startRecord(ctx, t)
	if err != nil {
		return err
	}
	report, err := c.onCopies(ctx, s, t, copies, suites, rec)
	coverReport := ""
	if ctx.Err() != nil { // stopped: as a run on one stand
		report = ""
	} else if c.Report {
		var stands []*manifestStand
		for _, sc := range copies {
			if sc.ms != nil {
				stands = append(stands, sc.ms)
			}
		}
		if t.cover(ctx, stands...) {
			coverReport = t.env.CoverReportDir()
		}
	}
	for _, sc := range copies {
		sc.stdout.flush()
		sc.stderr.flush()
	}
	rec.finish(ctx, err, report, coverReport)
	shown := 0
	for _, sc := range copies {
		if sc.up || sc.tried {
			shown++
		}
		switch env := sc.t.env; {
		case sc.up:
			c.where(ctx, s, env)
		case sc.tried:
			_, _ = fmt.Fprintf(s.stdout, "%s did not come up\n"+
				"Remove it with: %s\n", env.ID(), downHint(env))
		}
	}
	if shown > 1 {
		_, _ = fmt.Fprintf(s.stdout, "Remove all of them with: %s\n",
			downHint(t.env))
	}
	return err
}

// newStandCopy returns the copy i, from 1, of a parallel run on the stand of
// t, which is the copy 1 itself. mu guards the output of s.
func newStandCopy(s *stands, t *target, i int, mu *sync.Mutex) (*standCopy, error) {
	env := t.env
	if i > 1 {
		beside, err := s.target(env.Manifest, env.Vars,
			copyName(env.Name, i))
		if err != nil {
			return nil, err
		}
		env = beside.env
		if env.Source == "" {
			// the compose files may need the sources to look at the copy
			env.Source = t.env.Source
		}
	}
	prefix := "[" + cmp.Or(env.Name, environ.DefaultName) + "] "
	stdout := &lineWriter{mu: mu, w: s.stdout, prefix: prefix}
	stderr := &lineWriter{mu: mu, w: s.stderr, prefix: prefix}
	own := *s
	own.stdout, own.stderr, own.driver = stdout, stderr, s.driverTo(stderr)
	return &standCopy{
		t: &target{
			root:   t.root,
			report: env.ReportDir(),
			stdout: stdout,
			stderr: stderr,
			s:      &own,
			env:    env,
		},
		stdout: stdout,
		stderr: stderr,
	}, nil
}

// onCopies brings the copies up and runs suites on them, recorded by rec. An
// error that is not a failed file stops all of them. report is the directory
// of the report of the run, "" without one: with --report it holds the files
// that ran, also after an error.
func (c *testCommand) onCopies(ctx context.Context, s *stands, t *target, copies []*standCopy, suites []hurl.Suite, rec *recorder) (report string, err error) {
	if err := t.checkResets(suites); err != nil {
		return "", err
	}
	_, _ = fmt.Fprintf(s.stderr, "[INFO] %d suites on %d copies of the stand\n",
		len(suites), len(copies))
	if len(c.Only) == 0 {
		warnOutside(s.stderr, t.root)
	}
	if err := c.bringUpCopies(ctx, s, copies); err != nil {
		return "", err
	}
	t.env, t.srcErr = copies[0].t.env, nil // as it is up
	if c.Report {
		parts, err := os.MkdirTemp(t.env.StateDir(), "parts-")
		if err != nil {
			return "", fmt.Errorf("make the directory of the reports of the "+
				"copies: %w", err)
		}
		defer func() { _ = os.RemoveAll(parts) }()
		for i, sc := range copies {
			sc.t.report = filepath.Join(parts, strconv.Itoa(i+1))
		}
	}
	_, total := fileRuns(suites)
	rec.start(ctx, total)
	queue := suiteQueue(longestFirst(ctx, s.stderr, t.root, suites, rec))
	suite := &suiteCommand{suiteOpts: c.suiteOpts}
	err = eachCopy(ctx, copies, func(ctx context.Context,
		sc *standCopy) error {
		ms, err := sc.t.openStand(ctx)
		if err != nil {
			return err
		}
		defer ms.close(ctx)
		sc.ms = ms
		_, _ = fmt.Fprintf(sc.t.stderr, "[INFO] Stand: %s, stend at %s\n",
			sc.t.env.ID(), ms.base)
		// which files the copy will run is not known: none is shown queued
		rep := newReporter(ms.base, sc.t.root, rec, sc.t.stderr)
		rep.start(ctx, nil, total)
		sc.ran, err = suite.runSuites(ctx, sc.t, ms, rep, queue)
		rep.end(ctx, err != nil)
		return err
	})
	totals := sumTotals(copies)
	if c.Report {
		merged, errMerge := mergeReports(t.report, copies, suites)
		if errMerge != nil {
			// the error of the run may be another: a failed file or reset
			_, _ = fmt.Fprintf(s.stderr, "[WARN] report: %v\n", errMerge)
			if totals.reportErr == nil {
				totals.reportErr = fmt.Errorf("merge the reports of the "+
					"copies: %w", errMerge)
			}
		}
		if merged {
			report = t.report
		}
	}
	if err != nil {
		return report, err
	}
	if report != "" {
		printReportLink(s.stdout, report)
	}
	return report, printTotals(s.stdout, totals)
}

// sumTotals returns the totals of all copies, with the first report that
// could not be copied and the stand it is of.
func sumTotals(copies []*standCopy) suiteTotals {
	var sum suiteTotals
	for _, sc := range copies {
		sum.passed += sc.ran.passed
		sum.failed += sc.ran.failed
		if sum.reportErr == nil && sc.ran.reportErr != nil {
			sum.reportErr = fmt.Errorf("%s: %w", sc.t.env.ID(),
				sc.ran.reportErr)
		}
	}
	return sum
}

// mergeReports puts one report of the reports of copies in place of the
// report in dir, in the order of suites as they were found, not in that in
// which the copies ran them: two runs compare file by file. It tells whether
// it did: without a file that ran the report in dir, of an earlier run, goes.
func mergeReports(dir string, copies []*standCopy, suites []hurl.Suite) (bool, error) {
	var parts []hurl.ReportPart
	for _, sc := range copies {
		if hurl.HasReport(sc.t.report) {
			parts = append(parts, hurl.ReportPart{Dir: sc.t.report})
		}
	}
	if len(parts) == 0 {
		return false, hurl.RemoveReport(dir)
	}
	err := compose.ReplaceReport(dir, func(tmp string) error {
		return hurl.MergeReports(tmp, parts, suites)
	})
	return err == nil, err
}

// longestFirst returns suites of the project at root in the order in which a
// parallel run hands them out, so that no long suite is left for the end,
// when the other copies are idle: by the time each of their files last took
// in the history of rec, longest first; a run of a part of the suites
// (--only) thus leaves the times of the others. A suite without a time may
// be long, so it goes before those with one. Otherwise suites keep their
// order; all of them do without a history, and when it cannot be read,
// which is a warning on stderr.
func longestFirst(ctx context.Context, stderr io.Writer, root string, suites []hurl.Suite, rec *recorder) []hurl.Suite {
	files, err := rec.fileTimes(ctx)
	if err != nil {
		if ctx.Err() == nil { // after a Ctrl-C the run stops: no warning
			_, _ = fmt.Fprintf(stderr, "[WARN] history: read the durations of "+
				"the suites: %v; they run in discovery order\n", err)
		}
		return suites
	}
	known := map[string]int{} // ms of a suite, by its name
	for _, s := range suites {
		for _, f := range s.Files {
			if ms, ok := files[relFile(root, f)]; ok {
				known[s.Name] += ms
			}
		}
	}
	if len(known) == 0 {
		return suites
	}
	duration := func(s hurl.Suite) int {
		if ms, ok := known[s.Name]; ok {
			return ms
		}
		return math.MaxInt
	}
	_, _ = fmt.Fprintln(stderr, "[INFO] Longest suites first, by the last "+
		"durations of their files")
	return slices.SortedStableFunc(slices.Values(suites),
		func(a, b hurl.Suite) int {
			return cmp.Compare(duration(b), duration(a))
		})
}

// bringUpCopies brings the copies up with one build of the sources, which
// writes into their directory: the first copy that is not left as it runs
// (--no-build) builds them, alone, and the others then start together. All
// of them get the sources and the coverage of the first copy, and ports of
// their own.
func (c *testCommand) bringUpCopies(ctx context.Context, s *stands, copies []*standCopy) error {
	first := copies[0]
	env, built, err := c.bringUp(ctx, s, first.t.env)
	if err != nil {
		return err
	}
	first.t.env, first.up = env, true

	start := func(ctx context.Context, s *stands, sc *standCopy) error {
		sc.tried = true
		up := &upCommand{
			Name: sc.t.env.Name, Source: env.Source, NoCover: !env.Cover, built: built,
		}
		started, err := up.start(ctx, s)
		if err != nil {
			return fmt.Errorf("start %s: %w", sc.t.env.ID(), err)
		}
		sc.t.env, sc.up = started, true
		return nil
	}
	var later []*standCopy
	for _, sc := range copies[1:] {
		services, err := s.driver.Services(ctx, sc.t.env)
		if err != nil {
			return err
		}
		switch {
		case c.asItRuns(s, sc.t.env, services):
			sc.up = true
		case !built:
			if err := start(ctx, s, sc); err != nil {
				return err
			}
			built = true
		default:
			later = append(later, sc)
		}
	}
	return eachCopy(ctx, later, func(ctx context.Context,
		sc *standCopy) error {
		return start(ctx, sc.t.s, sc)
	})
}

// eachCopy runs fn for every copy at the same time and waits for all of
// them. The first error ends the context of the others and is returned.
func eachCopy(ctx context.Context, copies []*standCopy, fn func(context.Context, *standCopy) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
	)
	for _, sc := range copies {
		wg.Go(func() {
			if err := fn(ctx, sc); err != nil {
				once.Do(func() {
					first = err
					cancel()
				})
			}
		})
	}
	wg.Wait()
	return first
}

// lineWriter writes whole lines to w, each with prefix in front, and keeps
// the start of a line until its end comes. The writers that share w share
// mu, so that their lines do not mix.
type lineWriter struct {
	mu     *sync.Mutex
	w      io.Writer
	prefix string
	rest   []byte // a line without its end
}

// Write writes the lines that p ends.
func (l *lineWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rest = append(l.rest, p...)
	end := bytes.LastIndexByte(l.rest, '\n') + 1
	if end == 0 {
		return len(p), nil
	}
	var out bytes.Buffer
	for line := range bytes.Lines(l.rest[:end]) {
		out.WriteString(l.prefix)
		out.Write(line)
	}
	l.rest = append(l.rest[:0], l.rest[end:]...)
	if _, err := l.w.Write(out.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}

// flush ends and writes a line kept without its end.
func (l *lineWriter) flush() {
	l.mu.Lock()
	kept := len(l.rest) > 0
	l.mu.Unlock()
	if kept {
		_, _ = l.Write([]byte("\n"))
	}
}
