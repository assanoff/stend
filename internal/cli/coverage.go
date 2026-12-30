package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/hurl"
)

// coverageCommand is `stend coverage`: a report on how much of the service code
// the e2e tests cover. The data comes from the instrumented binary's GOCOVERDIR;
// parsing is done by the standard `go tool covdata`, rendering by internal/coverage.
// With .stend/stend.yaml the defaults are those of the stand: its counters,
// the sources of the application and coverage/ in its report directory.
type coverageCommand struct {
	Report coverageReportCommand `command:"report" description:"build the HTML report from the counters the service wrote (GOCOVERDIR)"`
	Open   coverageOpenCommand   `command:"open"   description:"open the coverage report in a browser"`
}

type coverageReportCommand struct {
	Data  string `long:"data"  value-name:"DIR" description:"directory with coverage counters (GOCOVERDIR); default: report/coverage/data, with .stend/stend.yaml the counters of the stand"`
	Src   string `long:"src"   value-name:"DIR" description:"service module root; required without .stend/stend.yaml, else the sources of the application"`
	Out   string `long:"out"   value-name:"DIR" description:"report directory; default: report/coverage, with .stend/stend.yaml coverage/ in the report directory of the stand"`
	Title string `long:"title" value-name:"TITLE" description:"the title of the report; default: the project, or without .stend/stend.yaml the name of --src"`
	Name  string `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: build that of the copy of the stand named NAME"`
}

func (c *coverageReportCommand) Execute(args []string) error {
	if err := noMore("coverage report", args); err != nil {
		return err
	}
	t, err := findTarget(c.Name, newStands)
	if err != nil {
		return err
	}
	o, err := c.options(t)
	if err != nil {
		return err
	}
	return writeCoverage(t.stdout, t.stderr, coverage.Build, o)
}

// options returns the options of the report of the target t: those of the
// command, the rest from the stand of the manifest, or without one the
// defaults of report/.
func (c *coverageReportCommand) options(t *target) (coverage.Options, error) {
	o := coverage.Options{SrcDir: c.Src, OutDir: c.Out, Title: c.Title}
	if t.env == nil {
		if o.SrcDir == "" {
			return o, errors.New("the required flag `--src' was not specified")
		}
		o.DataDirs = []string{cmp.Or(c.Data, filepath.Join("report", "coverage", "data"))}
		o.OutDir = cmp.Or(o.OutDir, filepath.Join("report", "coverage"))
		o.Title = cmp.Or(o.Title, filepath.Base(o.SrcDir))
		return o, nil
	}
	o.SrcDir = cmp.Or(o.SrcDir, t.env.Source)
	if o.SrcDir == "" {
		return o, fmt.Errorf("--src: the sources of the application are "+
			"not known: %w", sourcesUnknown(t.env, t.srcErr))
	}
	o.DataDirs = []string{cmp.Or(c.Data, t.env.CoverDir())}
	o.OutDir = cmp.Or(o.OutDir, t.env.CoverReportDir())
	o.Title = cmp.Or(o.Title, t.env.Manifest.Project)
	return o, nil
}

// writeCoverage builds the coverage report with o by build, and prints its
// summary and its link to w; a warning about the packages it leaves out goes
// to stderr.
func writeCoverage(w, stderr io.Writer, build func(coverage.Options) (coverage.Summary, error), o coverage.Options) error {
	sum, err := build(o)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(sum.IndexPath)
	if err != nil {
		return err
	}
	if len(sum.LeftOut) > 0 {
		_, _ = fmt.Fprintf(stderr, "[WARN] coverage: left out of the report, "+
			"not among the packages of %s: %s\n", o.SrcDir,
			strings.Join(sum.LeftOut, ", "))
	}
	_, _ = fmt.Fprintf(w, "COVERAGE: %.1f%% of statements (%d/%d) in "+
		"%d files\n", sum.Percent(), sum.Covered, sum.Statements, sum.Files)
	_, _ = fmt.Fprintf(w, "[REPORT] file://%s\n", abs)
	return nil
}

type coverageOpenCommand struct {
	Out  string `long:"out" value-name:"DIR" description:"report directory; default: report/coverage, with .stend/stend.yaml coverage/ in the report directory of the stand"`
	Name string `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: open that of the copy of the stand named NAME"`
}

func (c *coverageOpenCommand) Execute(args []string) error {
	if err := noMore("coverage open", args); err != nil {
		return err
	}
	t, err := findTarget(c.Name, newStands)
	if err != nil {
		return err
	}
	out := cmp.Or(c.Out, filepath.Join(t.report, environ.CoverReport))
	abs, err := filepath.Abs(filepath.Join(out, "index.html"))
	if err != nil {
		return err
	}
	if !hurl.FileExists(abs) {
		return fmt.Errorf("coverage report not found: %s "+
			"(run `stend coverage report` first)", abs)
	}
	return openReport(t.stdout, abs)
}
