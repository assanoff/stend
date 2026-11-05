package cli

import (
	"fmt"
	"path/filepath"

	"github.com/assanoff/stend/internal/coverage"
)

// coverageCommand is `stend coverage`: a report on how much of the service code
// the e2e tests cover. The data comes from the instrumented binary's GOCOVERDIR;
// parsing is done by the standard `go tool covdata`, rendering by internal/coverage.
type coverageCommand struct {
	Report coverageReportCmd `command:"report" description:"build an HTML report from a GOCOVERDIR directory"`
	Open   coverageOpenCmd   `command:"open"   description:"open report/coverage/index.html in a browser"`
}

type coverageReportCmd struct {
	Data  string `long:"data"  description:"directory with coverage counters (GOCOVERDIR)" default:"report/coverage/data"`
	Src   string `long:"src"   description:"service module root" required:"true"`
	Out   string `long:"out"   description:"report directory" default:"report/coverage"`
	Title string `long:"title" description:"report title"`
}

func (c *coverageReportCmd) Execute(_ []string) error {
	title := c.Title
	if title == "" {
		title = filepath.Base(c.Src)
	}
	sum, err := coverage.Build(coverage.Options{
		DataDir: c.Data, SrcDir: c.Src, OutDir: c.Out, Title: title,
	})
	if err != nil {
		return err
	}
	abs, _ := filepath.Abs(sum.IndexPath)
	fmt.Printf("COVERAGE: %.1f%% of statements (%d/%d) in %d files\n",
		sum.Percent(), sum.Covered, sum.Statements, sum.Files)
	fmt.Printf("[REPORT] file://%s\n", abs)
	return nil
}

type coverageOpenCmd struct {
	Out string `long:"out" description:"report directory" default:"report/coverage"`
}

func (c *coverageOpenCmd) Execute(_ []string) error {
	abs, err := filepath.Abs(filepath.Join(c.Out, "index.html"))
	if err != nil {
		return err
	}
	fmt.Printf("[REPORT] Opening file://%s\n", abs)
	return openInBrowser(abs)
}
