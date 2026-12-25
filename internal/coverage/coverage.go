// Package coverage builds a report of a service's code coverage by e2e tests.
//
// The data source is the GOCOVERDIR directory, where an instrumented binary
// (`go build -cover`) flushes its counters on a graceful process exit. The
// standard Go tooling does the decoding: `go tool covdata textfmt` turns the
// binary counters into a text profile, which we then read ourselves.
//
// A custom renderer is needed because the standard `go tool cover -html` puts
// all files into a single <select> with no percentages and no sorting: on a
// service with a hundred and fifty files you can't see where the gaps are. So
// this one has an index with percentages and sorting plus a page per file with
// line highlighting. The standard report is still saved alongside
// (coverage-go.html): it is more familiar and handy for cross-checking.
package coverage

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Options are the inputs for building a report.
type Options struct {
	// DataDirs are the GOCOVERDIR directories with the counters (covmeta.* +
	// covcounters.*): one for each copy of the service that ran, whose
	// counters add up.
	DataDirs []string
	SrcDir   string // service module root (for `go list` and reading sources)
	OutDir   string // where to write the report
	Title    string // report title (usually the service name)
}

// Summary is the total for the whole module.
type Summary struct {
	Statements int
	Covered    int
	Files      int
	IndexPath  string
	Profile    string
	// LeftOut are the packages of the module, sorted, that the profile has
	// and the sources do not, as after a change of the sources since the
	// build: their files are not in the report.
	LeftOut []string
}

// Percent returns the share of covered statements.
func (s Summary) Percent() float64 {
	if s.Statements == 0 {
		return 0
	}
	return float64(s.Covered) * 100 / float64(s.Statements)
}

// block is one coverage profile block (a line range with a statement count).
type block struct {
	startLine, endLine int
	numStmt, count     int
}

// fileCov is the coverage of one source file.
type fileCov struct {
	importPath string // package
	relPath    string // path from the module root, also what the reader sees
	outName    string // html page name
	blocks     []block
	stmts      int
	covered    int
}

func (f *fileCov) percent() float64 {
	if f.stmts == 0 {
		return 0
	}
	return float64(f.covered) * 100 / float64(f.stmts)
}

// Build builds the whole report: textfmt → parsing → html.
func Build(o Options) (Summary, error) {
	if len(o.DataDirs) == 0 || slices.Contains(o.DataDirs, "") || o.SrcDir == "" || o.OutDir == "" {
		return Summary{}, fmt.Errorf("coverage: --data, --src and --out are required")
	}
	// `go tool covdata` and `go list` run with Dir=SrcDir, so relative data and
	// report paths would resolve against the service sources rather than the
	// current directory. Make everything absolute before the first call.
	var err error
	dataDirs := make([]string, len(o.DataDirs))
	for i, dir := range o.DataDirs {
		if dataDirs[i], err = filepath.Abs(dir); err != nil {
			return Summary{}, err
		}
	}
	if o.OutDir, err = filepath.Abs(o.OutDir); err != nil {
		return Summary{}, err
	}
	if o.SrcDir, err = filepath.Abs(o.SrcDir); err != nil {
		return Summary{}, err
	}
	if err := os.MkdirAll(filepath.Join(o.OutDir, "files"), 0o755); err != nil {
		return Summary{}, err
	}
	for _, dir := range dataDirs {
		if err := hasCounters(dir); err != nil {
			return Summary{}, err
		}
	}

	profile := filepath.Join(o.OutDir, "coverage.out")
	if err := run(o.SrcDir, "go", "tool", "covdata", "textfmt",
		"-i="+strings.Join(dataDirs, ","), "-o="+profile); err != nil {
		return Summary{}, fmt.Errorf("go tool covdata textfmt: %w", err)
	}
	// The standard report alongside: without it there's nothing to cross-check if our renderer lies.
	_ = run(o.SrcDir, "go", "tool", "cover", "-html="+profile, "-o="+filepath.Join(o.OutDir, "coverage-go.html"))

	files, err := parseProfile(profile)
	if err != nil {
		return Summary{}, err
	}
	pkgs, err := listPackages(o.SrcDir)
	if err != nil {
		return Summary{}, err
	}

	list := make([]*fileCov, 0, len(files))
	leftOut := map[string]bool{}
	for _, f := range files {
		dir, ok := pkgs.dirs[f.importPath]
		if !ok {
			// a package of another module is not for the report
			if pkgs.inModule(f.importPath) {
				leftOut[f.importPath] = true
			}
			continue
		}
		rel, err := filepath.Rel(o.SrcDir, filepath.Join(dir, filepath.Base(f.relPath)))
		if err != nil {
			continue
		}
		f.relPath = filepath.ToSlash(rel)
		f.outName = strings.ReplaceAll(f.relPath, "/", "__") + ".html"
		list = append(list, f)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].relPath < list[j].relPath })

	sum := Summary{Files: len(list), IndexPath: filepath.Join(o.OutDir, "index.html"), Profile: profile,
		LeftOut: slices.Sorted(maps.Keys(leftOut))}
	for _, f := range list {
		sum.Statements += f.stmts
		sum.Covered += f.covered
		if err := writeFilePage(o, f); err != nil {
			return Summary{}, err
		}
	}
	if err := writeIndex(o, list, sum); err != nil {
		return Summary{}, err
	}
	return sum, nil
}

// hasCounters checks that the directory has anything to parse at all and
// explains what is missing: an empty GOCOVERDIR almost always means the
// container was killed without SIGTERM and the counters were never flushed.
func hasCounters(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("coverage: data directory %s is not accessible: %w", dir, err)
	}
	var meta, counters int
	for _, e := range entries {
		switch {
		case strings.HasPrefix(e.Name(), "covmeta."):
			meta++
		case strings.HasPrefix(e.Name(), "covcounters."):
			counters++
		}
	}
	if meta == 0 || counters == 0 {
		return fmt.Errorf("coverage: no data in %s (meta=%d, counters=%d).\n"+
			"Counters are written on graceful process exit: the container must be stopped\n"+
			"with SIGTERM (e.g. docker stop), and the binary built with -cover", dir, meta, counters)
	}
	return nil
}

// parseProfile reads a `go tool cover` text profile:
//
//	<import/path>/<file>.go:<l>.<c>,<l>.<c> <numStmt> <count>
func parseProfile(path string) (map[string]*fileCov, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = fh.Close() }()

	out := map[string]*fileCov{}
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		// Split the file name off at the last colon: import paths have none, and
		// the block coordinates follow it.
		colon := strings.LastIndex(line, ":")
		if colon < 0 {
			continue
		}
		name, rest := line[:colon], line[colon+1:]
		fields := strings.Fields(rest)
		if len(fields) != 3 {
			continue
		}
		rng := strings.Split(fields[0], ",")
		if len(rng) != 2 {
			continue
		}
		startLine, err1 := strconv.Atoi(strings.SplitN(rng[0], ".", 2)[0])
		endLine, err2 := strconv.Atoi(strings.SplitN(rng[1], ".", 2)[0])
		numStmt, err3 := strconv.Atoi(fields[1])
		count, err4 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			continue
		}

		f := out[name]
		if f == nil {
			f = &fileCov{importPath: filepath.ToSlash(filepath.Dir(name)), relPath: name}
			out[name] = f
		}
		f.blocks = append(f.blocks, block{startLine: startLine, endLine: endLine, numStmt: numStmt, count: count})
		f.stmts += numStmt
		if count > 0 {
			f.covered += numStmt
		}
	}
	return out, sc.Err()
}

// packages are the packages of the sources.
type packages struct {
	dirs    map[string]string // import path → directory on disk
	modules map[string]bool   // the paths of their modules
}

// inModule tells whether the import path is one of the modules of p.
func (p *packages) inModule(importPath string) bool {
	for m := range p.modules {
		if importPath == m || strings.HasPrefix(importPath, m+"/") {
			return true
		}
	}
	return false
}

// listPackages lists the packages of srcDir. It needs only their
// directories, so go list does not resolve their imports (-find), and a
// package that cannot be built, for a module that is not on this machine or
// an error in its files, does not cost the report the others (-e).
func listPackages(srcDir string) (*packages, error) {
	out, err := output(srcDir, "go", "list", "-e", "-find",
		"-json=ImportPath,Dir,Module,Error", "./...")
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	pkgs := &packages{dirs: map[string]string{}, modules: map[string]bool{}}
	var failed error
	dec := json.NewDecoder(strings.NewReader(out))
	for {
		var p struct {
			ImportPath, Dir string
			Module          *struct{ Path string }
			Error           *struct{ Err string }
		}
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read the output of go list: %w", err)
		}
		if p.Dir == "" {
			if p.Error != nil && failed == nil {
				failed = errors.New(p.Error.Err)
			}
			continue
		}
		pkgs.dirs[p.ImportPath] = p.Dir
		if p.Module != nil {
			pkgs.modules[p.Module.Path] = true
		}
	}
	// with -e a directory that is no module is a package with an error
	if len(pkgs.dirs) == 0 && failed != nil {
		return nil, fmt.Errorf("go list: %w", failed)
	}
	return pkgs, nil
}

// lineState is a line's state for highlighting.
type lineState int

const (
	lineNeutral   lineState = iota // not executable (declarations, braces, comments)
	lineCovered                    // all blocks on the line ran
	linePartial                    // some blocks on the line didn't run
	lineUncovered                  // no block on the line ran
)

// lineStates maps blocks onto lines. The granularity is a line, not a column:
// that is enough for eyeballing, and column rendering (as in go tool cover)
// reads worse anyway on one-line `if err != nil { return err }`.
func lineStates(f *fileCov, total int) ([]lineState, []int) {
	states := make([]lineState, total+1)
	counts := make([]int, total+1)
	hit := make([]bool, total+1)
	miss := make([]bool, total+1)
	for _, b := range f.blocks {
		for l := b.startLine; l <= b.endLine && l <= total; l++ {
			if l < 1 {
				continue
			}
			if b.count > 0 {
				hit[l] = true
				if b.count > counts[l] {
					counts[l] = b.count
				}
			} else {
				miss[l] = true
			}
		}
	}
	for l := 1; l <= total; l++ {
		switch {
		case hit[l] && miss[l]:
			states[l] = linePartial
		case hit[l]:
			states[l] = lineCovered
		case miss[l]:
			states[l] = lineUncovered
		}
	}
	return states, counts
}

func run(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func output(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	b, err := cmd.Output()
	return string(b), err
}

func esc(s string) string { return html.EscapeString(s) }
