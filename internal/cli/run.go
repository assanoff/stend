package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/assanoff/stend/internal/hurl"
)

// runCommand is `stend run <suite|file>`: runs a single .hurl file or a directory
// (in ascending name order) through the shared internal/hurl engine. It does not
// reset the DB (that is the job of `suite`/`make`); it runs against the current state.
type runCommand struct {
	Verbose bool     `long:"verbose" short:"v" description:"verbose hurl output"`
	Report  bool     `long:"report"  short:"r" description:"HTML report in report/"`
	Vars    []string `long:"vars" description:"path to --variables-file (repeatable — overlay stack, later wins; otherwise <dir>/vars.env)"`
	Args    struct {
		Path string `positional-arg-name:"suite|file" required:"yes" description:"suite directory (e.g. 01.foo or tests/01.foo) or a .hurl file"`
	} `positional-args:"yes" required:"yes"`
}

func (c *runCommand) Execute(_ []string) error {
	files, suiteDir, err := resolveHurlPath(c.Args.Path)
	if err != nil {
		return err
	}
	opts := hurl.Options{Mode: hurl.ModeTest, VarFiles: c.Vars}
	if c.Verbose {
		opts.Mode = hurl.ModeVerbose
	}
	if c.Report {
		opts.Mode = hurl.ModeReport
	}

	// If the suite defines a matrix, run the files once per combination (parity
	// with the UI run). Values are injected as --variable.
	variants, dropped := hurl.ExpandMatrix(hurl.LoadMatrix(suiteDir))

	runFiles := func(extra []string) int {
		o := opts
		o.ExtraVars = extra
		var failed int
		for _, f := range files {
			fmt.Fprintf(os.Stderr, "[INFO] Running %s\n", f)
			// onLine=nil → hurl inherits stdout (colored terminal output).
			passed, err := hurl.Run(context.Background(), f, o, nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[ERROR] %v\n", err)
				failed++
				continue
			}
			if !passed {
				failed++
			}
		}
		return failed
	}

	var failed, total int
	if len(variants) == 0 {
		failed = runFiles(nil)
		total = len(files)
	} else {
		if dropped > 0 {
			fmt.Fprintf(os.Stderr, "[WARN] matrix truncated to %d variants, %d dropped\n", hurl.MaxMatrixVariants, dropped)
		}
		fmt.Fprintf(os.Stderr, "[INFO] matrix: %d variant(s) — %s\n", len(variants), hurl.MatrixSummary(hurl.LoadMatrix(suiteDir)))
		for _, v := range variants {
			fmt.Fprintf(os.Stderr, "[INFO] ── variant: %s ──\n", v.Label)
			failed += runFiles(v.Vars)
			total += len(files)
		}
	}

	if c.Report {
		printReportLink()
	}
	if failed > 0 {
		return fmt.Errorf("%d/%d runs failed", failed, total)
	}
	return nil
}

// resolveHurlPath expands the argument into a list of .hurl files and the suite
// directory: file → ([file], ""); directory → (*.hurl, directory); bare suite
// name → (tests/<name>/*.hurl, tests/<name>). The directory is needed to read
// suite.conf (the matrix); for a single file it is empty (no matrix).
func resolveHurlPath(path string) ([]string, string, error) {
	if hurl.FileExists(path) {
		return []string{path}, "", nil
	}
	for _, d := range []string{path, filepath.Join("tests", path)} {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			files, err := hurl.SortedHurlFiles(d)
			if err != nil {
				return nil, "", err
			}
			if len(files) == 0 {
				return nil, "", fmt.Errorf("no *.hurl files in %s", d)
			}
			return files, d, nil
		}
	}
	return nil, "", fmt.Errorf("no .hurl file or suite directory found: %q", path)
}
