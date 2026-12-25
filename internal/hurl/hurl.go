// Package hurl is stend's single runner engine: the collection model, suite
// discovery, running the `hurl` binary with a per-line callback (which drives
// the SSE progress in the UI) and report parsing. Used by the CLI
// (`stend suite`/`run`) and the UI hurl module. DB reset (remigrate/truncate)
// is NOT part of it: that is stack orchestration (make) and lives in the
// calling layer.
package hurl

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/term"
)

// Mode is the hurl output mode.
type Mode int

const (
	ModeTest    Mode = iota // --test
	ModeVerbose             // --test --verbose
	ModeReport              // --test --report-html <dir> --report-json <dir>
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
	// Remote starts hurl elsewhere, as in the sidecar of a stand; nil runs
	// the hurl of this machine.
	Remote Remote
	// Stdout and Stderr get the output of a run with Remote; nil is that of
	// this process.
	Stdout io.Writer
	Stderr io.Writer
}

// Remote runs hurl elsewhere than on this machine: in the sidecar of a stand,
// which sees the files of the project at other paths and writes the report
// into a directory of its own.
type Remote interface {
	// Path returns the path at which hurl finds the file p of this machine.
	Path(p string) (string, error)
	// ReportDir returns the directory hurl writes the report into (ModeReport).
	ReportDir() string
	// Run runs hurl with args, its output to stdout and stderr, and returns
	// its exit code. The error is for a hurl that could not run, or that the
	// end of ctx stopped: ctx.Err(), or another error when hurl could not be
	// stopped.
	Run(ctx context.Context, args []string, stdout, stderr io.Writer) (int, error)
	// CopyReport puts the report hurl wrote into dir of this machine, in
	// place of the report there; dir/coverage stays as it is.
	CopyReport(ctx context.Context, dir string) error
}

// Suite is one suite: files (sorted by name) plus reset strategies from suite.conf.
type Suite struct {
	Name    string
	Before  string      // remigrate (default) | truncate:t1,t2 | none
	Between string      // none (default) | remigrate | truncate:t1,t2
	Matrix  []MatrixVar // [matrix] section: run the suite once per variant
	AppEnv  []string    // matrix keys applied as application env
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
	sort.Strings(matches)
	return matches, nil
}

// Run runs `hurl --test --jobs 1 <file>` (+verbose/report, +vars.env if
// present). onLine != nil → stdout/stderr are streamed line by line to the
// callback (for SSE); onLine == nil → they inherit os.Stdout/os.Stderr
// (colored CLI output). Returns (passed, err): err is set only when hurl can't
// be started (no hurl binary); failing tests → (false, nil). With opts.Remote
// hurl runs there (see runRemote), and its output goes to opts.Stdout and
// opts.Stderr: a callback is an error.
func Run(ctx context.Context, file string, opts Options, onLine func(string)) (bool, error) {
	if opts.Remote != nil {
		if onLine != nil {
			return false, errRemoteLines
		}
		return runRemote(ctx, file, opts)
	}
	if opts.Mode == ModeReport {
		// the report directory must exist before hurl starts.
		_ = os.MkdirAll(reportDir(opts), 0o755)
	}
	cmd := exec.CommandContext(ctx, "hurl", buildArgs(file, opts)...)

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
	done := make(chan struct{}, 2)
	scan := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			onLine(sc.Text())
		}
		done <- struct{}{}
	}
	go scan(stdout)
	go scan(stderr)
	<-done
	<-done
	return runResult(cmd.Wait())
}

// reportDir is the HTML/JSON report directory (ModeReport); empty → "report".
func reportDir(opts Options) string {
	if opts.ReportDir != "" {
		return opts.ReportDir
	}
	return "report"
}

// buildArgs builds the hurl command line from Options. It is a pure function
// (apart from FileExists for vars files), split out for testability.
// Vars order: first the VarFiles stack (in order, a later file overrides an
// earlier one, as hurl's --variables-file does), then ExtraVars via --variable
// (these override the files). Empty VarFiles → the default <dir>/vars.env next
// to the file. Missing vars files are skipped silently.
func buildArgs(file string, opts Options) []string {
	return hurlArgs(file, varFiles(file, opts), reportDir(opts), opts)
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

// hurlArgs builds the hurl command line of file with the vars files varFiles
// and the report directory report (ModeReport).
func hurlArgs(file string, varFiles []string, report string, opts Options) []string {
	args := []string{"--test", "--jobs", "1"}
	switch opts.Mode {
	case ModeVerbose:
		args = append(args, "--verbose")
	case ModeReport:
		// html for the UI iframe; json for the detailed summary (ParseReport).
		// Both go to the same directory; hurl accumulates consecutive runs.
		args = append(args, "--report-html", report, "--report-json", report)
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
// opts.Stdout and opts.Stderr say otherwise. hurl
// gets the paths of this machine as the remote sees them and writes the
// report into the remote's directory; in ModeReport the report then comes
// back to the report directory of Options, so that it is there after every
// file, as with a local hurl. A run stopped by the end of ctx is
// (false, nil), as a local hurl killed by it.
func runRemote(ctx context.Context, file string, opts Options) (bool, error) {
	r := opts.Remote
	args, err := remoteArgs(r, file, opts)
	if err != nil {
		return false, err
	}
	if colored() {
		args = append([]string{"--color"}, args...)
	}
	stdout, stderr := opts.Stdout, opts.Stderr
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	code, err := r.Run(ctx, args, stdout, stderr)
	switch {
	case err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return false, nil
	case err != nil:
		return false, err
	case opts.Mode == ModeReport && ctx.Err() == nil:
		if err := r.CopyReport(ctx, reportDir(opts)); err != nil {
			return code == 0, err
		}
	}
	return code == 0, nil
}

// remoteArgs returns the arguments of hurl run by r: those of buildArgs, with
// the paths of this machine as r sees them and r's report directory.
func remoteArgs(r Remote, file string, opts Options) ([]string, error) {
	path, err := r.Path(file)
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
	return hurlArgs(path, vars, r.ReportDir(), opts), nil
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
		files, _ := SortedHurlFiles(filepath.Join(root, "tests", name))
		cf := readConf(root, name)
		c.Suites = append(c.Suites, Suite{Name: name, Before: cf.Before, Between: cf.Between, Matrix: cf.Matrix, AppEnv: cf.AppEnv, Files: files})
	}
	return c, nil
}

// discoverSuiteNames: tests/suite.list (in its order) or tests/*/ with *.hurl
// (sorted), minus tests/.suiteignore.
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
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}

func readListLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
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

func loadSuiteignore(path string) map[string]bool {
	m := map[string]bool{}
	if lines, err := readListLines(path); err == nil {
		for _, l := range lines {
			m[l] = true
		}
	}
	return m
}

// suiteConf is a parsed suite.conf.
type suiteConf struct {
	Before  string
	Between string
	Matrix  []MatrixVar // [matrix] section
	AppEnv  []string    // application env keys: `env = FLAG_X, …`
}

// readConf reads tests/<suite>/suite.conf (defaults: before=remigrate, between=none).
func readConf(root, suite string) suiteConf {
	return parseConf(filepath.Join(root, "tests", suite, "suite.conf"))
}

// LoadMatrix reads the [matrix] section from <suiteDir>/suite.conf.
// Empty dir, missing file or missing section → nil. Used by the CLI `stend run`.
func LoadMatrix(suiteDir string) []MatrixVar {
	if suiteDir == "" {
		return nil
	}
	return parseConf(filepath.Join(suiteDir, "suite.conf")).Matrix
}

// parseConf parses suite.conf: before/between and `env =` (outside sections)
// plus the [matrix] section (lines `name = v1, v2, …`, see matrixValues).
func parseConf(path string) suiteConf {
	c := suiteConf{Before: "remigrate", Between: "none"}
	f, err := os.Open(path)
	if err != nil {
		return c
	}
	defer f.Close()
	section := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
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

		if key == "env" { // comma-separated application env keys
			c.AppEnv = splitTrim(val, ",")
			continue
		}

		val = strings.Join(strings.Fields(val), "")
		if val == "" {
			continue
		}
		switch key {
		case "before":
			c.Before = val
		case "between":
			c.Between = val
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
	values := splitTrim(s, ",")
	for i, v := range values {
		if v == emptyValue {
			values[i] = ""
		}
	}
	return values
}

// splitTrim splits s by sep, trims spaces and drops empty parts.
func splitTrim(s, sep string) []string {
	var out []string
	for p := range strings.SplitSeq(s, sep) {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}
