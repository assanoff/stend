package hurl

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// junitReport is a JUnit report, as hurl writes it and CI systems read it.
// hurl adds a testsuite without a name for every run; stend puts the test
// cases of a suite into one testsuite with its name.
type junitReport struct {
	XMLName xml.Name     `xml:"testsuites"`
	Suites  []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Errors   int         `xml:"errors,attr"`
	Failures int         `xml:"failures,attr"`
	Time     string      `xml:"time,attr"`
	Cases    []junitCase `xml:"testcase"`
}

// junitCase is the run of a file: hurl gives it the path of the file as id
// and as name. CI systems tell test cases apart by their names, so stend adds
// the matrix variant to the name.
type junitCase struct {
	ID   string `xml:"id,attr"`
	Name string `xml:"name,attr"`
	Time string `xml:"time,attr"`
	// Result is the failure or the error of hurl, as it wrote it.
	Result string `xml:",innerxml"`
}

// readJUnit reads the JUnit report file; without one the report is empty:
// hurl writes none for a file it could not parse.
func readJUnit(file string) (junitReport, error) {
	var r junitReport
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	// hurl shows the values of a failed assert as they are, with characters
	// that XML does not allow
	text := strings.Map(xmlRune, string(data))
	if err := xml.Unmarshal([]byte(text), &r); err != nil {
		return r, fmt.Errorf("read the JUnit report %s: %w", file, err)
	}
	return r, nil
}

// xmlRune returns r, or the replacement character when XML does not allow r.
func xmlRune(r rune) rune {
	switch {
	case r == '\t', r == '\n', r == '\r':
		return r
	case r >= ' ' && r <= 0xd7ff, r >= 0xe000 && r <= 0xfffd, r >= 0x10000:
		return r
	}
	return '\ufffd'
}

// write writes r into file.
func (r *junitReport) write(file string) error {
	data, err := xml.Marshal(r)
	if err != nil {
		return fmt.Errorf("write the JUnit report %s: %w", file, err)
	}
	return os.WriteFile(file, append([]byte(xml.Header), data...), 0o644)
}

// addVariant adds the matrix variant to the names of the test cases of r; ""
// is none.
func (r *junitReport) addVariant(variant string) {
	if variant == "" {
		return
	}
	for _, s := range r.Suites {
		for i := range s.Cases {
			s.Cases[i].Name += " [" + variant + "]"
		}
	}
}

// add adds the test cases of other to r, each to the testsuite of its
// directory, after those that are there.
func (r *junitReport) add(other junitReport) {
	for _, s := range other.Suites {
		if len(s.Cases) == 0 {
			continue
		}
		// hurl runs one file, and a testsuite of stend has one directory
		name := path.Dir(s.Cases[0].ID)
		i := slices.IndexFunc(r.Suites, func(s junitSuite) bool {
			return s.Name == name
		})
		if i < 0 {
			i = len(r.Suites)
			r.Suites = append(r.Suites, junitSuite{Name: name})
		}
		into := &r.Suites[i]
		into.Tests += s.Tests
		into.Errors += s.Errors
		into.Failures += s.Failures
		into.Cases = append(into.Cases, s.Cases...)
		var seconds float64
		for _, c := range into.Cases {
			t, _ := strconv.ParseFloat(c.Time, 64) // hurl's own number
			seconds += t
		}
		into.Time = strconv.FormatFloat(seconds, 'f', 3, 64)
	}
}

// addJUnit adds the JUnit report part of a run of file in the matrix variant
// to that of the report directory dir, as hurl adds runs to its other
// reports. hurl does not add to it itself: it panics on a report in which it
// wrote a character that XML does not allow. file is named relative to the
// working directory, the project, when it is below it.
func addJUnit(dir, part, file, variant string) error {
	run, err := readJUnit(part)
	if err != nil {
		return err
	}
	name := file
	if wd, err := os.Getwd(); err == nil && filepath.IsAbs(file) {
		rel, err := filepath.Rel(wd, file)
		if err == nil && filepath.IsLocal(rel) {
			name = rel
		}
	}
	name = filepath.ToSlash(name)
	for _, s := range run.Suites {
		for i := range s.Cases {
			s.Cases[i].ID, s.Cases[i].Name = name, name
		}
	}
	run.addVariant(variant)
	if len(run.Suites) == 0 {
		return nil
	}
	all, err := readJUnit(filepath.Join(dir, reportJUnit))
	if err != nil {
		return err
	}
	all.add(run)
	return all.write(filepath.Join(dir, reportJUnit))
}
