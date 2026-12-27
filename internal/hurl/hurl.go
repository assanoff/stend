// Package hurl is stend's single runner engine: the collection model, suite
// discovery, running the `hurl` binary with a per-line callback (which drives
// the SSE progress in the UI), the truncate resets through the querier and
// report parsing. The CLI (`stend suite`, `stend test` and `stend run`) and the
// UI hurl module use it. The remigrate reset is not part of it: it runs
// commands of the project, and lives in the calling layer.
package hurl

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// Mode is the hurl output mode.
type Mode int

// The output modes of hurl.
const (
	ModeTest    Mode = iota // --test
	ModeVerbose             // --test --verbose
	ModeReport              // --test with the HTML, JSON and JUnit reports in <dir>
)

// Options are the parameters for running a single file.
type Options struct {
	Mode Mode
	// VarFiles are --variables-file paths, applied in order (a later file
	// overrides an earlier one, as in hurl). Empty → the default <dir>/vars.env
	// next to the file (if present). Missing files are skipped silently. The
	// stack enables per-group/per-variant variable overlays (base + overlay).
	VarFiles      []string
	ReportDir     string   // HTML report directory for ModeReport; empty → "report"
	ExtraVars     []string // extra "name=value" variables → --variable (override vars files)
	IgnoreAsserts bool     // --no-assert: don't fail on asserts ("plain HTTP" mode)
	VeryVerbose   bool     // --very-verbose: show request/response (bodies) in the log
	ToEntry       int      // --to-entry N (1-based): run the file up to entry N; 0 runs it all
	// Variant is the label of the matrix variant of the run, which names it
	// in junit.xml (ModeReport); "" without a matrix.
	Variant string
	// Remote starts hurl elsewhere, as in the sidecar of a stand; nil runs
	// the hurl of this machine.
	Remote Remote
	// Stdout and Stderr get the output of a run with Remote; nil is that of
	// this process.
	Stdout io.Writer
	Stderr io.Writer
}

// Remote runs hurl elsewhere than on this machine: in the sidecar of a stand,
// which sees the files of the project at other paths and keeps the reports
// until the caller of the runs copies them to this machine.
type Remote interface {
	// Path returns the path at which hurl finds the file p of this machine.
	Path(p string) (string, error)
	// Run runs hurl and returns its exit code and, with r.Report, the
	// report.json of this run, empty when hurl wrote none. The error is for a
	// hurl that could not run, or that the end of ctx stopped: ctx.Err(), or
	// another error when hurl could not be stopped.
	Run(ctx context.Context, r RemoteRun) (code int, report []byte, err error)
}

// RemoteRun is a run of hurl by a Remote.
type RemoteRun struct {
	Args []string
	// Report makes hurl write a report (see ReportArgs) into a directory of
	// this run alone: hurl reads and writes the whole report it adds a run to.
	Report bool
	// Variant is that of Options.
	Variant        string
	Stdout, Stderr io.Writer
}

// Suite is one suite: files (sorted by name) plus reset strategies from suite.conf.
type Suite struct {
	Name    string
	Before  string      // remigrate (default) | truncate:t1,t2 | none
	Between string      // none (default) | remigrate | truncate:t1,t2
	Matrix  []MatrixVar // [matrix] section: run the suite once per variant
	AppEnv  []string    // matrix keys applied as application env
	Seed    []string    // seeds/<name>.sql to load after a reset, in order
	Files   []string
}

// MatrixVar is one matrix variable ([matrix] section of suite.conf): a name
// and its values. Variable order is preserved (deterministic expansion).
type MatrixVar struct {
	Name   string
	Values []string
}

// Collection is a project's suite tree (rooted at <root>/tests).
type Collection struct {
	Root   string
	Suites []Suite
}

// FileExists reports whether the path exists and is a file.
func FileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// SortedHurlFiles returns the directory's *.hurl files sorted by name.
func SortedHurlFiles(dir string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.hurl"))
	if err != nil {
		return nil, err
	}
	slices.Sort(matches)
	return matches, nil
}

// Run runs `hurl --test --jobs 1 <file>` (+verbose/report, +vars.env if
// present). onLine != nil → stdout/stderr are streamed line by line to the
// callback (for SSE), one call at a time; onLine == nil → they inherit
// os.Stdout/os.Stderr (colored CLI output). Returns (passed, err): err is set
// only when hurl can't be started (no hurl binary); failing tests →
// (false, nil). A run that the end of ctx stopped is (false, nil) too: only
// ctx.Err() tells it from failing tests. With opts.Remote hurl runs there (see
// runRemote), and its output goes to opts.Stdout and opts.Stderr: a callback is
// an error.
func Run(ctx context.Context, file string, opts Options, onLine func(string)) (bool, error) {
	if opts.Remote != nil {
		if onLine != nil {
			return false, errRemoteLines
		}
		ok, _, err := runRemote(ctx, file, opts)
		return ok, err
	}
	args := buildArgs(file, opts)
	if opts.Mode != ModeReport {
		return runLocal(ctx, args, onLine)
	}
	dir := reportDir(opts)
	// the report directory must exist before hurl starts.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, fmt.Errorf("make the report directory: %w", err)
	}
	junit, err := os.MkdirTemp("", "stend-junit-")
	if err != nil {
		return false, fmt.Errorf("make a directory for the JUnit report: %w",
			err)
	}
	defer func() { _ = os.RemoveAll(junit) }()
	part := filepath.Join(junit, reportJUnit)
	ok, err := runLocal(ctx, append([]string{"--report-junit", part},
		args...), onLine)
	if err != nil || ctx.Err() != nil {
		return ok, err
	}
	return ok, addJUnit(dir, part, file, opts.Variant)
}

// RunFile runs file as Run does, its output on the terminal, and returns how
// it went (see RunOutcome); with opts.Remote from the report of this run
// alone. The outcome of a run that ctx stopped is not OK.
func RunFile(ctx context.Context, file string, opts Options) (Outcome, error) {
	began := time.Now()
	if opts.Remote == nil {
		ok, err := Run(ctx, file, opts, nil)
		if err != nil || ctx.Err() != nil {
			return Outcome{}, err
		}
		o := RunOutcome(file, opts, ok, time.Since(began))
		o.OK = ok // the report may only have an earlier run of the file
		return o, nil
	}
	ok, report, err := runRemote(ctx, file, opts)
	if err != nil {
		return Outcome{}, err
	}
	// hurl writes no report of a file it could not parse. Without one that
	// reads, as with RunOutcome, only ok and the time are known.
	o := Outcome{TimeMS: int(time.Since(began).Milliseconds())}
	var rep Report
	if json.Unmarshal(report, &rep) == nil && len(rep) == 1 {
		o = rep[0].outcome()
	}
	o.OK = ok
	return o, nil
}

// runLocal runs the hurl of this machine with args, as Run says.
func runLocal(ctx context.Context, args []string, onLine func(string)) (bool, error) {
	cmd := exec.CommandContext(ctx, "hurl", args...)

	if onLine == nil {
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return runResult(cmd.Run())
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return false, err
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	const maxLine = 1 << 20 // bounds a line of the output that onLine takes
	var mu sync.Mutex       // onLine takes a line at a time, whichever pipe has it
	scan := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(nil, maxLine)
		for sc.Scan() {
			mu.Lock()
			onLine(sc.Text())
			mu.Unlock()
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() { scan(stdout) })
	wg.Go(func() { scan(stderr) })
	wg.Wait()
	return runResult(cmd.Wait())
}

// reportDir is the HTML/JSON report directory (ModeReport); empty → "report".
func reportDir(opts Options) string {
	return cmp.Or(opts.ReportDir, "report")
}

// buildArgs builds the hurl command line from Options. It is a pure function
// (apart from FileExists for vars files), split out for testability.
// Vars order: first the VarFiles stack (in order, a later file overrides an
// earlier one, as hurl's --variables-file does), then ExtraVars via --variable
// (these override the files). Empty VarFiles → the default <dir>/vars.env next
// to the file. Missing vars files are skipped silently.
func buildArgs(file string, opts Options) []string {
	args := hurlArgs(file, varFiles(file, opts), opts)
	if opts.Mode == ModeReport {
		// html for the UI iframe; json for the detailed summary (ParseReport).
		// Both go to the same directory; hurl accumulates consecutive runs.
		dir := reportDir(opts)
		args = append([]string{"--report-html", dir, "--report-json", dir},
			args...)
	}
	return args
}

// ReportArgs returns the arguments with which hurl writes the report of a
// run into dir, which has no report yet.
func ReportArgs(dir string) []string {
	return []string{"--report-html", dir, "--report-json", dir,
		"--report-junit", path.Join(dir, reportJUnit)}
}

// varFiles returns the vars files of the run of file that exist: VarFiles,
// or the default <dir>/vars.env next to the file.
func varFiles(file string, opts Options) []string {
	files := opts.VarFiles
	if len(files) == 0 {
		// default: vars.env next to the suite file.
		files = []string{filepath.Join(filepath.Dir(file), "vars.env")}
	}
	var out []string
	for _, vf := range files {
		if FileExists(vf) {
			out = append(out, vf)
		}
	}
	return out
}

// hurlArgs builds the hurl command line of file with the vars files varFiles,
// without the report of ModeReport.
func hurlArgs(file string, varFiles []string, opts Options) []string {
	args := []string{"--test", "--jobs", "1"}
	if opts.Mode == ModeVerbose {
		args = append(args, "--verbose")
	}
	if opts.IgnoreAsserts {
		args = append(args, "--no-assert")
	}
	if opts.VeryVerbose {
		args = append(args, "--very-verbose")
	}
	if opts.ToEntry > 0 {
		args = append(args, "--to-entry", strconv.Itoa(opts.ToEntry))
	}
	args = append(args, file)
	for _, vf := range varFiles {
		args = append(args, "--variables-file", vf)
	}
	for _, kv := range opts.ExtraVars {
		args = append(args, "--variable", kv)
	}
	return args
}

// errRemoteLines is the error of a run with a Remote and a callback of
// lines: only the CLI runs hurl in a stand, and it writes to the terminal.
var errRemoteLines = errors.New("hurl: a run in a stand writes to the " +
	"terminal: it takes no callback of lines")

// runRemote runs file with opts.Remote, its output on the terminal unless
// opts.Stdout and opts.Stderr say otherwise. hurl gets the paths of this
// machine as the remote sees them. In ModeReport the remote keeps the report
// of the run, and report is its report.json. A run stopped by the end of ctx
// is not ok and no error, as a local hurl killed by it.
func runRemote(ctx context.Context, file string,
	opts Options) (ok bool, report []byte, err error) {
	args, err := remoteArgs(opts.Remote, file, opts)
	if err != nil {
		return false, nil, err
	}
	if colored() {
		args = append([]string{"--color"}, args...)
	}
	run := RemoteRun{
		Args:    args,
		Report:  opts.Mode == ModeReport,
		Variant: opts.Variant,
		Stdout:  opts.Stdout,
		Stderr:  opts.Stderr,
	}
	if run.Stdout == nil {
		run.Stdout = os.Stdout
	}
	if run.Stderr == nil {
		run.Stderr = os.Stderr
	}
	code, report, err := opts.Remote.Run(ctx, run)
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			err = nil
		}
		return false, nil, err
	}
	return code == 0, report, nil
}

// remoteArgs returns the arguments of hurl run by r: those of buildArgs, with
// the paths of this machine as r sees them and without the report.
func remoteArgs(r Remote, file string, opts Options) ([]string, error) {
	remoteFile, err := r.Path(file)
	if err != nil {
		return nil, err
	}
	var vars []string
	for _, vf := range varFiles(file, opts) {
		p, err := r.Path(vf)
		if err != nil {
			return nil, err
		}
		vars = append(vars, p)
	}
	return hurlArgs(remoteFile, vars, opts), nil
}

// colored tells whether a hurl that runs elsewhere, without a terminal,
// should color its output as a local one does: what it writes goes to the
// stderr of this process, a terminal, and NO_COLOR is not set.
func colored() bool {
	return os.Getenv("NO_COLOR") == "" && stderrIsTerminal()
}

// stderrIsTerminal tells whether the stderr of this process is a terminal;
// a variable for the tests.
var stderrIsTerminal = func() bool {
	return term.IsTerminal(int(os.Stderr.Fd()))
}

// runResult interprets the exec error: failing tests (ExitError) → (false,nil);
// a startup problem (no binary, etc.) → (false,err).
func runResult(err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	if _, ok := errors.AsType[*exec.ExitError](err); ok {
		return false, nil
	}
	return false, err
}

// Discover finds the suites under <root>/tests and fills in their reset
// strategies from suite.conf.
func Discover(root string) (*Collection, error) {
	names, err := discoverSuiteNames(root)
	if err != nil {
		return nil, err
	}
	c := &Collection{Root: root}
	for _, name := range names {
		c.Suites = append(c.Suites, LoadSuite(root, name))
	}
	return c, nil
}

// LoadSuite returns the suite <root>/tests/<name> with its files and what its
// suite.conf says, whether or not Discover lists it.
func LoadSuite(root, name string) Suite {
	dir := filepath.Join(root, "tests", name)
	s := parseConf(filepath.Join(dir, "suite.conf"))
	s.Name = name
	s.Files, _ = SortedHurlFiles(dir)
	return s
}

// discoverSuiteNames returns the names of the suites: those of
// tests/suite.list, in its order, or without it the directories tests/*/ that
// have *.hurl files, sorted, minus those of tests/.suiteignore.
func discoverSuiteNames(root string) ([]string, error) {
	testsDir := filepath.Join(root, "tests")
	if list := filepath.Join(testsDir, "suite.list"); FileExists(list) {
		return readListLines(list)
	}
	ignore := loadSuiteignore(filepath.Join(testsDir, ".suiteignore"))
	entries, err := os.ReadDir(testsDir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		files, _ := SortedHurlFiles(filepath.Join(testsDir, e.Name()))
		if len(files) == 0 || ignore[e.Name()] {
			continue
		}
		names = append(names, e.Name()) // ReadDir sorts them
	}
	return names, nil
}

func readListLines(file string) ([]string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out, sc.Err()
}

func loadSuiteignore(file string) map[string]bool {
	m := map[string]bool{}
	if lines, err := readListLines(file); err == nil {
		for _, l := range lines {
			m[l] = true
		}
	}
	return m
}

// LoadMatrix reads the [matrix] section from <suiteDir>/suite.conf.
// Empty dir, missing file or missing section → nil. Used by the CLI `stend run`.
func LoadMatrix(suiteDir string) []MatrixVar {
	if suiteDir == "" {
		return nil
	}
	return parseConf(filepath.Join(suiteDir, "suite.conf")).Matrix
}

// parseConf returns what suite.conf says of a suite, without its name and its
// files: before/between, `env =` and `seed =` (outside sections) plus the
// [matrix] section (lines `name = v1, v2, …`, see matrixValues). The defaults,
// also without the file, are before=remigrate and between=none.
func parseConf(file string) Suite {
	c := Suite{Before: "remigrate", Between: "none"}
	f, err := os.Open(file)
	if err != nil {
		return c
	}
	defer func() { _ = f.Close() }()
	section := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)

		if section == "matrix" {
			if values := matrixValues(val); key != "" && len(values) > 0 {
				c.Matrix = append(c.Matrix, MatrixVar{Name: key, Values: values})
			}
			continue
		}

		reset := strings.Join(strings.Fields(val), "")
		switch key {
		case "env":
			c.AppEnv = splitTrim(val)
		case "seed":
			c.Seed = splitTrim(val)
		case "before":
			c.Before = cmp.Or(reset, c.Before)
		case "between":
			c.Between = cmp.Or(reset, c.Between)
		}
	}
	return c
}

// emptyValue is the empty string as a value of the [matrix] section.
const emptyValue = `""`

// matrixValues returns the values of a line of the [matrix] section, which
// commas separate. "" is the empty value; one that is left out, as after a
// trailing comma, is none.
func matrixValues(s string) []string {
	values := splitTrim(s)
	for i, v := range values {
		if v == emptyValue {
			values[i] = ""
		}
	}
	return values
}

// splitTrim splits s at its commas, trims spaces and drops empty parts.
func splitTrim(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, ",") {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}
