package hurl

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
)

// The files of a report directory of hurl.
const (
	reportJSON  = "report.json"
	reportHTML  = "index.html"
	reportJUnit = "junit.xml"
	reportStore = "store" // the pages of the files and the bodies of responses
)

// HasReport tells whether a run of hurl wrote a report into dir: one that
// only had files hurl could not parse did not.
func HasReport(dir string) bool {
	return FileExists(filepath.Join(dir, reportJSON))
}

// storeFile matches the files hurl puts into store: a page or a body of a
// response, named by a UUID.
var storeFile = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}[-_]`)

// RemoveReport removes the report from the directory dir, and nothing else: the
// directory may be one of the project, and coverage/ in it has the raw counters
// of a service that is running. No report is no error.
func RemoveReport(dir string) error {
	store := filepath.Join(dir, reportStore)
	entries, err := os.ReadDir(store)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var files []string
	for _, e := range entries {
		if storeFile.MatchString(e.Name()) {
			files = append(files, filepath.Join(store, e.Name()))
		}
	}
	for _, name := range []string{reportJSON, reportHTML, reportJUnit} {
		files = append(files, filepath.Join(dir, name))
	}
	for _, file := range files {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	_ = os.Remove(store) // fails when it is not there or holds something else
	return nil
}

// ReportPart is a report that MergeReports puts together with others.
type ReportPart struct {
	Dir string
	// Variant is the matrix variant all files of the report ran in, which
	// the report does not name yet; "" is none.
	Variant string
}

// MergeReports writes into the directory dir one report of parts, in the
// order they ran: reports of one file each, or of copies of a stand that
// shared suites between them, each suite run whole by one copy. It is the
// report one hurl would have left: the files of dir/store have unique names,
// report.json has the entries of all parts as they are, and index.html is
// the page of the first part with the rows of all of them. junit.xml has the
// test cases of all parts, a testsuite for every suite. The entries come in the
// order of suites, and in the order they ran in a suite, whichever part ran it
// and when it did; without suites, in the order of parts. dir holds no
// report yet; parts, at least one, all have one (see HasReport).
func MergeReports(dir string, parts []ReportPart, suites []Suite) error {
	ranks := make(map[string]int, len(suites))
	for i, s := range suites {
		ranks[path.Join("tests", s.Name)] = i
	}
	rank := func(suiteDir string) int {
		if r, ok := ranks[suiteDir]; ok {
			return r
		}
		return len(suites)
	}

	// Read the parts and copy their pages and bodies into dir.
	var page []byte
	var entries []reportEntry
	var cases junitReport
	for _, part := range parts {
		p, es, err := readReport(part.Dir)
		if err != nil {
			return fmt.Errorf("read the report %s: %w", part.Dir, err)
		}
		junit, err := readJUnit(filepath.Join(part.Dir, reportJUnit))
		if err != nil {
			return err
		}
		junit.addVariant(part.Variant)
		cases.add(junit)
		if page == nil {
			page = p
		}
		for i := range es {
			es[i].rank = rank(path.Dir(es[i].filename))
		}
		entries = append(entries, es...)
		err = os.CopyFS(filepath.Join(dir, reportStore),
			os.DirFS(filepath.Join(part.Dir, reportStore)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("copy the report %s: %w", part.Dir, err)
		}
	}

	// Order the runs by their suites, whichever part ran them.
	slices.SortStableFunc(entries, func(a, b reportEntry) int {
		return a.rank - b.rank
	})
	slices.SortStableFunc(cases.Suites, func(a, b junitSuite) int {
		return rank(a.Name) - rank(b.Name)
	})

	// Write the three files of the report.
	index, err := mergedPage(page, entries)
	if err != nil {
		return err
	}
	results := make([][]byte, len(entries))
	for i, e := range entries {
		results[i] = e.result
	}
	data := slices.Concat([]byte("["), bytes.Join(results, []byte(",")),
		[]byte("]\n"))
	err = os.WriteFile(filepath.Join(dir, reportJSON), data, 0o644)
	if err != nil {
		return err
	}
	if err := cases.write(filepath.Join(dir, reportJUnit)); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, reportHTML), index, 0o644)
}

// reportEntry is the run of a file in a report.
type reportEntry struct {
	filename string
	success  bool
	result   []byte // its element of report.json, as hurl wrote it
	row      []byte // its row of index.html
	rank     int    // of its suite
}

// readReport returns index.html of the report in dir and the entries of the
// report: hurl adds an element to report.json and a row to index.html for
// every run, in the same order.
func readReport(dir string) (page []byte, entries []reportEntry, err error) {
	data, err := os.ReadFile(filepath.Join(dir, reportJSON))
	if err != nil {
		return nil, nil, err
	}
	var results []json.RawMessage
	if err := json.Unmarshal(data, &results); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", reportJSON, err)
	}
	page, err = os.ReadFile(filepath.Join(dir, reportHTML))
	if err != nil {
		return nil, nil, err
	}
	_, body, _, err := cutRows(page)
	if err != nil {
		return nil, nil, err
	}
	rows := bytes.SplitAfter(body, rowEnd)
	rows = rows[:len(rows)-1] // what follows the last row
	if len(rows) != len(results) {
		return nil, nil, fmt.Errorf("%s has %d rows, %s %d entries",
			reportHTML, len(rows), reportJSON, len(results))
	}
	for i, r := range results {
		var f FileResult
		if err := json.Unmarshal(r, &f); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", reportJSON, err)
		}
		entries = append(entries, reportEntry{
			filename: f.Filename,
			success:  f.Success,
			result:   r,
			row:      bytes.TrimSpace(rows[i]),
		})
	}
	return page, entries, nil
}

// The parts of index.html of hurl that a merge changes: the rows of its
// table and the three counts above it.
var (
	rowsStart = []byte("<tbody>")
	rowsEnd   = []byte("</tbody>")
	rowEnd    = []byte("</tr>")
	countLine = regexp.MustCompile(
		`(<div class="count">(Executed|Succeeded|Failed): )[^<]*`)
)

// cutRows cuts index.html of hurl around the rows of its table.
func cutRows(page []byte) (before, rows, after []byte, err error) {
	before, rest, ok := bytes.Cut(page, rowsStart)
	rows, after, ok2 := bytes.Cut(rest, rowsEnd)
	if !ok || !ok2 {
		return nil, nil, nil, fmt.Errorf("%s has no table of files as hurl writes it", reportHTML)
	}
	return before, rows, after, nil
}

// mergedPage returns page, an index.html of hurl, with the rows of entries
// and their counts.
func mergedPage(page []byte, entries []reportEntry) ([]byte, error) {
	before, _, after, err := cutRows(page)
	if err != nil {
		return nil, err
	}
	passed := 0
	for _, e := range entries {
		if e.success {
			passed++
		}
	}
	total := len(entries)
	counts := map[string]string{
		"Executed":  fmt.Sprintf("%d (100%%)", total),
		"Succeeded": share(passed, total),
		"Failed":    share(total-passed, total),
	}
	before = countLine.ReplaceAllFunc(before, func(line []byte) []byte {
		m := countLine.FindSubmatch(line)
		return append(slices.Clone(m[1]), counts[string(m[2])]...)
	})
	const indent = "\n        "
	rows := make([][]byte, len(entries))
	for i, e := range entries {
		rows[i] = e.row
	}
	return slices.Concat(before, rowsStart, []byte(indent),
		bytes.Join(rows, []byte("\n")), []byte("\n"+indent), rowsEnd,
		after), nil
}

// share returns n of total as hurl shows it: 1 (50.0%).
func share(n, total int) string {
	return fmt.Sprintf("%d (%.1f%%)", n, float64(n)*100/float64(max(total, 1)))
}
