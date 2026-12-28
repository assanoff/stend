package cli

// --only of stend suite and stend test: a part of the suites, run as a full
// run runs them.

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/assanoff/stend/internal/hurl"
)

// suites returns the suites to run of the project whose tests/ is in the
// absolute directory root, in their order: those that --only names, or all
// of them without it. No suite at all is an error, and so is one of
// tests/suite.list without files: a typo there would leave its tests out.
func (o suiteOpts) suites(root string) ([]hurl.Suite, error) {
	col, err := hurl.Discover(root)
	if err != nil {
		return nil, err
	}
	if len(col.Suites) == 0 {
		return nil, fmt.Errorf("no suites found under %s/tests/", root)
	}
	if len(o.Only) == 0 {
		for _, s := range col.Suites {
			if len(s.Files) == 0 {
				return nil, fmt.Errorf("tests/suite.list: %s: no *.hurl files "+
					"in %s", s.Name, filepath.Join(root, "tests", s.Name))
			}
		}
		return col.Suites, nil
	}
	return selectSuites(root, col.Suites, o.Only)
}

// maxOutside is how many files warnOutside names.
const maxOutside = 10

// warnOutside warns on w of the tests of the project at root that no run
// reaches: a green run would hide them.
func warnOutside(w io.Writer, root string) {
	col, err := hurl.Discover(root)
	if err != nil {
		return // the run tells it
	}
	files, err := col.Outside()
	if err != nil {
		_, _ = fmt.Fprintf(w, "[WARN] look for tests outside the suites: %v\n", err)
		return
	}
	if len(files) == 0 {
		return
	}
	more := ""
	if n := len(files) - maxOutside; n > 0 {
		files, more = files[:maxOutside], fmt.Sprintf(" and %d more", n)
	}
	_, _ = fmt.Fprintf(w, "[WARN] in no suite, so not run: %s%s (a suite is a "+
		"directory right in tests/, not a link; tests/.suiteignore leaves out "+
		"what is not a test)\n", strings.Join(files, ", "), more)
}

// check returns an error when --only names something that is not there, or
// a suite a seed that cannot be loaded, so that such a command ends before it
// records a run or starts a stand. Without --only, suites that cannot be found
// are an error of the run.
func (o suiteOpts) check(t *target) error {
	suites, err := o.suites(t.root)
	switch {
	case err == nil:
		return t.checkSeeds(suites)
	case len(o.Only) > 0:
		return err
	}
	return nil // the run meets the error again, and is recorded with it
}

// selectSuites returns those of suites that only names, in the order of
// suites: whole ones, and of a suite of which it names files only these, in
// the order of the suite. A value that names none of them is an error.
func selectSuites(root string, suites []hurl.Suite, only []string) ([]hurl.Suite, error) {
	chosen := map[string]bool{} // files
	for _, value := range only {
		files := namedFiles(root, suites, value)
		if len(files) == 0 {
			return nil, unknownOnly(root, suites, value)
		}
		for _, f := range files {
			chosen[f] = true
		}
	}
	var out []hurl.Suite
	for _, s := range suites {
		s.Files = slices.DeleteFunc(slices.Clone(s.Files),
			func(f string) bool { return !chosen[f] })
		if len(s.Files) > 0 {
			out = append(out, s)
		}
	}
	return out, nil
}

// namedFiles returns the files of suites that value names: all of a suite,
// or one. value is a path in tests/ of root, in root, or in the working
// directory, as for stend run; only suites are looked at, so that another
// directory with the name of a suite does not hide it.
func namedFiles(root string, suites []hurl.Suite, value string) []string {
	if value == "" {
		return nil
	}
	paths := []string{filepath.Join(root, "tests", value), filepath.Join(root, value)}
	if abs, err := filepath.Abs(value); err == nil {
		paths = append(paths, abs)
	}
	for _, p := range paths {
		for _, s := range suites {
			if p == filepath.Join(root, "tests", s.Name) {
				return s.Files
			}
			if slices.Contains(s.Files, p) {
				return []string{p}
			}
		}
	}
	return nil
}

// unknownOnly is the error of a value of --only that names none of suites:
// it lists them, and tells apart what suite.list or .suiteignore leaves out.
func unknownOnly(root string, suites []hurl.Suite, value string) error {
	why := "no such suite or .hurl file of a suite"
	files, _, err := resolveHurlPath(value, root)
	if err == nil && filepath.Ext(files[0]) == ".hurl" {
		why = "not in a suite of the project, which tests/suite.list and " +
			"tests/.suiteignore choose (stend run runs it, without resets)"
	}
	return fmt.Errorf("--only %s: %s; the suites are %s", value, why,
		strings.Join(suiteNames(suites), ", "))
}

// checkVars returns an error for the first file of --vars that does not
// exist: hurl would run without it, on the variables of another
// environment.
func checkVars(files []string) error {
	for _, f := range files {
		if !hurl.FileExists(f) {
			return fmt.Errorf("--vars %s: no such file", f)
		}
	}
	return nil
}
