package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/assanoff/stend/internal/hurl"
)

// runCommand is `stend run`: it runs a .hurl file, or those of a directory in
// the order of their names, on the state the database is in: the resets are
// those of stend suite, with --only for a part. With .stend/stend.yaml hurl
// runs inside the stand of the manifest.
type runCommand struct {
	Verbose bool     `long:"verbose" short:"v" description:"print verbose hurl output"`
	Report  bool     `long:"report"  short:"r" description:"write HTML, JSON and JUnit (junit.xml) reports in report/; with .stend/stend.yaml in the report of the stand, .stend/state/report or .stend/state/envs/NAME/report"`
	Vars    []string `long:"vars" value-name:"FILE" description:"take the variables of FILE in place of vars.env of the suite and over vars of the manifest (repeatable, the later wins)"`
	Name    string   `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: run in the copy of the stand named NAME"`
	Args    struct {
		Path string `positional-arg-name:"suite|dir|file.hurl" required:"yes" description:"a suite (01.foo or tests/01.foo), a directory of .hurl files or one file"`
	} `positional-args:"yes" required:"yes"`
}

func (c *runCommand) Execute(args []string) error {
	if err := noMore("run", args); err != nil {
		return err
	}
	t, err := findTarget(c.Name, newStands)
	if err != nil {
		return err
	}
	// Ctrl-C or SIGTERM kills the hurl in flight, here or in the sidecar.
	ctx, stop := signalContext()
	defer stop()
	return c.run(ctx, t)
}

// run runs the file or suite of the arguments on the target t until ctx
// ends.
func (c *runCommand) run(ctx context.Context, t *target) error {
	if err := checkVars(c.Vars); err != nil {
		return err
	}
	files, suiteDir, err := resolveHurlPath(c.Args.Path, t.testsRoot())
	if err != nil {
		return err
	}
	var st testedStand = makeStand{stdout: t.stdout, stderr: t.stderr}
	if t.env != nil {
		ms, err := t.openTests(ctx)
		if err != nil {
			return err
		}
		defer ms.close(ctx)
		st = ms
	}

	// The files run once for every combination of the matrix of the suite, as
	// in stend suite; without a matrix once.
	matrix, err := hurl.LoadMatrix(suiteDir)
	if err != nil {
		return fmt.Errorf("suite %s: %w", filepath.Base(suiteDir), err)
	}
	variants, dropped := hurl.ExpandMatrix(matrix)
	if dropped > 0 {
		_, _ = fmt.Fprintf(t.stderr, "[WARN] matrix truncated to %d variants, "+
			"%d dropped\n", hurl.MaxMatrixVariants, dropped)
	}
	if len(variants) > 0 {
		_, _ = fmt.Fprintf(t.stderr, "[INFO] matrix: %d variant(s) — %s\n",
			len(variants), hurl.MatrixSummary(matrix))
	} else {
		variants = []hurl.Variant{{}}
	}
	opts := hurlOptions(c.Vars, c.Verbose, c.Report)
	var failed, total int
	for _, v := range variants {
		if ctx.Err() != nil {
			break
		}
		if v.Label != "" {
			_, _ = fmt.Fprintf(t.stderr, "[INFO] ── variant: %s ──\n", v.Label)
		}
		total += len(files)
		o := opts
		o.ExtraVars, o.Variant = v.Vars, v.Label
		if o, err = st.options(o); err != nil {
			return err
		}
		for _, f := range files {
			if ctx.Err() != nil {
				break
			}
			_, _ = fmt.Fprintf(t.stderr, "[INFO] Running %s\n", f)
			// without onLine hurl writes to the terminal itself, in colors
			passed, err := hurl.Run(ctx, f, o, nil)
			if err != nil {
				_, _ = fmt.Fprintf(t.stderr, "[ERROR] %v\n", err)
			}
			if err != nil || !passed {
				failed++
			}
		}
	}
	if c.Report { // also after a Ctrl-C: the files that ran
		if err := st.saveReport(ctx); err != nil {
			return fmt.Errorf("save the report: %w", err)
		}
	}
	if ctx.Err() != nil {
		return errInterrupted
	}

	if c.Report {
		printReportLink(t.stdout, t.report)
	}
	if failed > 0 {
		return fmt.Errorf("%d/%d runs failed", failed, total)
	}
	return nil
}

// errInterrupted is the error of a run that Ctrl-C or SIGTERM stopped.
var errInterrupted = errors.New("interrupted")

// hurlOptions returns the options of hurl for the flags --vars, --verbose and
// --report.
func hurlOptions(varFiles []string, verbose, report bool) hurl.Options {
	mode := hurl.ModeTest
	if report {
		mode = hurl.ModeReport
	}
	return hurl.Options{Mode: mode, Verbose: verbose, VarFiles: varFiles}
}

// resolveHurlPath expands the argument into a list of .hurl files and the suite
// directory: file → ([file], ""); directory → (*.hurl, directory); bare suite
// name → (tests/<name>/*.hurl, tests/<name>). The directory is needed to read
// suite.conf (the matrix); for a single file it is empty (no matrix). A
// relative path is looked up in the working directory, then, when root is
// set, in root, the directory with tests/ of a manifest, and in its tests/:
// a file there is named like a suite, 01.foo/01.a.hurl.
func resolveHurlPath(path, root string) ([]string, string, error) {
	files := []string{path}
	dirs := []string{path, filepath.Join("tests", path)}
	if root != "" && !filepath.IsAbs(path) {
		files = append(files, filepath.Join(root, path),
			filepath.Join(root, "tests", path))
		dirs = append(dirs, filepath.Join(root, path),
			filepath.Join(root, "tests", path))
	}
	for _, f := range files {
		if hurl.FileExists(f) {
			return []string{f}, "", nil
		}
	}
	for _, d := range dirs {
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
