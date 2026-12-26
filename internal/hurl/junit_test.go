package hurl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// junitOf returns junit.xml as hurl 8.0.1 writes it for a run of file, with
// result, "" for a file that passed.
func junitOf(file, result string) string {
	errs, failures := "0", "0"
	switch {
	case strings.HasPrefix(result, "<error>"):
		errs = "1"
	case result != "":
		failures = "1"
	}
	return `<?xml version="1.0" encoding="UTF-8"?><testsuites><testsuite ` +
		`tests="1" errors="` + errs + `" failures="` + failures +
		`"><testcase id="` + file + `" name="` + file + `" time="0.251">` +
		result + `</testcase></testsuite></testsuites>`
}

// assertFailure is what hurl writes of a failed assert of a response body
// that has a control character.
const assertFailure = "<failure>Assert failure\n" +
	"  --&gt; tests/02.b/01.bad.hurl:4:0\n   |\n 4 | body == \"a\"\n" +
	"   |   actual:   string &lt;x\x01]]&gt;&gt;\n   |</failure>"

// mergedJUnit is junit.xml of 01.a, passed, and of 02.b in two matrix
// variants, the second failed.
const mergedJUnit = `<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
	`<testsuites>` +
	`<testsuite name="tests/01.a" tests="1" errors="0" failures="0" time="0.251">` +
	`<testcase id="tests/01.a/01.ok.hurl" name="tests/01.a/01.ok.hurl" ` +
	`time="0.251"></testcase></testsuite>` +
	`<testsuite name="tests/02.b" tests="2" errors="0" failures="1" time="0.502">` +
	`<testcase id="tests/02.b/01.bad.hurl" ` +
	`name="tests/02.b/01.bad.hurl [who=x &amp; y]" time="0.251"></testcase>` +
	`<testcase id="tests/02.b/01.bad.hurl" ` +
	`name="tests/02.b/01.bad.hurl [who=z]" time="0.251">` +
	"<failure>Assert failure\n" +
	"  --&gt; tests/02.b/01.bad.hurl:4:0\n   |\n 4 | body == \"a\"\n" +
	"   |   actual:   string &lt;x\ufffd]]&gt;&gt;\n   |</failure>" +
	`</testcase></testsuite></testsuites>`

func readString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestMergeReports_JUnit: junit.xml has a testsuite for every suite, in
// their order, and names the matrix variants; a merge of merged reports, as
// after a parallel run, keeps both.
func TestMergeReports_JUnit(t *testing.T) {
	part := func(variant, junit string) ReportPart {
		dir := copyPart(t, "part2")
		if err := os.RemoveAll(filepath.Join(dir, "store")); err != nil {
			t.Fatal(err)
		}
		if junit != "" {
			writeFile(t, filepath.Join(dir, "junit.xml"), junit)
		}
		return ReportPart{Dir: dir, Variant: variant}
	}
	bad := "tests/02.b/01.bad.hurl"
	first, second := t.TempDir(), t.TempDir()
	if err := MergeReports(first, []ReportPart{
		part("who=x & y", junitOf(bad, "")),
		part("who=z", junitOf(bad, assertFailure)),
		part("", ""), // hurl could not parse the file
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := MergeReports(second, []ReportPart{
		part("", junitOf("tests/01.a/01.ok.hurl", ""))}, nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := MergeReports(dir, []ReportPart{{Dir: first}, {Dir: second}},
		mergeSuites); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, filepath.Join(dir, "junit.xml")); got !=
		mergedJUnit {
		t.Errorf("junit.xml:\n%s\nwant:\n%s", got, mergedJUnit)
	}

	err := MergeReports(t.TempDir(), []ReportPart{part("", "<testsuites>")},
		nil)
	if err == nil || !strings.Contains(err.Error(), "read the JUnit report") {
		t.Errorf("err = %v, want junit.xml that cannot be read", err)
	}
}

// TestRun_LocalJUnit: the hurl of this machine writes a JUnit report of its
// run alone, which stend adds to that of the report directory under the path
// of the file in the project: hurl itself panics on a report with the
// control character of an earlier failure.
func TestRun_LocalJUnit(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "hurl"), "#!/bin/sh\n"+
		"while [ \"$1\" != --report-junit ]; do shift; done\n"+
		"[ -e \"$2\" ] && exit 134\n"+
		"[ -z \"$FAKE_JUNIT\" ] || printf %s \"$FAKE_JUNIT\" >\"$2\"\n")
	if err := os.Chmod(filepath.Join(bin, "hurl"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	run := func(file, variant, result string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(file))
		if result == "unparsable" {
			t.Setenv("FAKE_JUNIT", "")
		} else {
			t.Setenv("FAKE_JUNIT", junitOf(path, result))
		}
		ok, err := Run(t.Context(), path, Options{Mode: ModeReport,
			Variant: variant}, nil)
		if !ok || err != nil {
			t.Fatalf("Run = %v, %v", ok, err)
		}
	}
	run("tests/01.a/01.ok.hurl", "", "")
	run("tests/02.b/01.bad.hurl", "who=x & y", "")
	run("tests/02.b/01.bad.hurl", "who=z", assertFailure)
	run("tests/02.b/02.syntax.hurl", "", "unparsable")
	if got := readString(t, filepath.Join("report", "junit.xml")); got !=
		mergedJUnit {
		t.Errorf("junit.xml:\n%s\nwant:\n%s", got, mergedJUnit)
	}
}
