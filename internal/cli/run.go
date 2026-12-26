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
// reset the DB (that is the job of `suite`, with --only for a part); it runs
// against the current state.
// With .stend/stend.yaml hurl runs inside the stand of the manifest.
type runCommand struct {
	Verbose bool     `long:"verbose" short:"v" description:"verbose hurl output"`
	Report  bool     `long:"report"  short:"r" description:"HTML, JSON and JUnit (junit.xml) reports in report/; with .stend/stend.yaml in the report of the stand, .stend/state/report or .stend/state/envs/NAME/report"`
	Vars    []string `long:"vars" description:"path to --variables-file (repeatable — overlay stack, later wins; otherwise <dir>/vars.env)"`
	Name    string   `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: run in the copy of the stand named NAME"`
	Args    struct {
		Path string `positional-arg-name:"suite|file" required:"yes" description:"suite directory (e.g. 01.foo or tests/01.foo) or a .hurl file"`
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
	opts := hurl.Options{Mode: hurl.ModeTest, VarFiles: c.Vars}
	if c.Verbose {
		opts.Mode = hurl.ModeVerbose
	}
	if c.Report {
		opts.Mode = hurl.ModeReport
	}

	var st testedStand = makeStand{stdout: t.stdout, stderr: t.stderr}
	if t.env != nil {
		ms, err := t.openStand(ctx)
		if err != nil {
			return err
		}
		defer ms.close()
		st = ms
	}

	// If the suite defines a matrix, run the files once per combination (parity
	// with the UI run). Values are injected as --variable.
	variants, dropped := hurl.ExpandMatrix(hurl.LoadMatrix(suiteDir))

	runFiles := func(variant string, extra []string) int {
		o := opts
		o.ExtraVars, o.Variant = extra, variant
		o = st.options(o)
		var failed int
		for _, f := range files {
			if ctx.Err() != nil {
				break
			}
			fmt.Fprintf(t.stderr, "[INFO] Running %s\n", f)
			// onLine=nil → hurl inherits stdout (colored terminal output).
			passed, err := hurl.Run(ctx, f, o, nil)
			if err != nil {
				fmt.Fprintf(t.stderr, "[ERROR] %v\n", err)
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
		failed = runFiles("", nil)
		total = len(files)
	} else {
		if dropped > 0 {
			fmt.Fprintf(t.stderr, "[WARN] matrix truncated to %d variants, %d dropped\n", hurl.MaxMatrixVariants, dropped)
		}
		fmt.Fprintf(t.stderr, "[INFO] matrix: %d variant(s) — %s\n", len(variants), hurl.MatrixSummary(hurl.LoadMatrix(suiteDir)))
		for _, v := range variants {
			if ctx.Err() != nil {
				break
			}
			fmt.Fprintf(t.stderr, "[INFO] ── variant: %s ──\n", v.Label)
			failed += runFiles(v.Label, v.Vars)
			total += len(files)
		}
	}
	if c.Report { // also after a Ctrl-C: the files that ran
		if err := st.saveReport(ctx); err != nil {
			return fmt.Errorf("save the report: %w", err)
		}
	}
	if ctx.Err() != nil {
		return fmt.Errorf("interrupted")
	}

	if c.Report {
		printReportLink(t.stdout, t.report)
	}
	if failed > 0 {
		return fmt.Errorf("%d/%d runs failed", failed, total)
	}
	return nil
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
