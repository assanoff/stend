// Package templates holds the templ components of the Hurl Runner pages, the
// data they render and the DOM ids that the live progress swaps.
package templates

import (
	"hash/fnv"
	"strconv"
	"strings"
)

// ResultID is the DOM id of the result slot of a file in the navigation (file is
// its absolute path): the live progress swaps it out of band.
func ResultID(file string) string { return "fr-" + domHash(file) }

// LiveID is the DOM id of the run status of a service in the navigation: the
// live progress swaps it out of band.
func LiveID(service string) string { return "live-" + domHash(service) }

// SuiteLiveID is the DOM id of the run status of a suite in the navigation (dir is
// the absolute suite directory, the directory of its files): the live progress
// swaps it out of band.
func SuiteLiveID(dir string) string { return "sl-" + domHash(dir) }

// SuiteDetailID is the DOM id of the run status of a suite in its panel (dir as
// for SuiteLiveID): the live progress swaps it out of band.
func SuiteDetailID(dir string) string { return "sd-" + domHash(dir) }

// TotalID is the DOM id of the count of the file runs left in every run, in the
// navigation header: the live progress swaps it out of band.
const TotalID = "hurl-live-total"

// plural is n with noun, an s added unless n is 1: "1 test", "4 tests".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// fileDesc is the line under a file name in the suite panel: its requests and
// the first line of its description, "3 requests · Create an order".
func fileDesc(f FileView) string {
	var parts []string
	if f.Steps > 0 {
		parts = append(parts, plural(f.Steps, "request"))
	}
	if f.Desc != "" {
		parts = append(parts, f.Desc)
	}
	return strings.Join(parts, " · ")
}

// caseLabel is what a case is called on its card: "Suite case" or "Test case".
func caseLabel(v CaseView) string {
	if v.Suite != "" {
		return "Suite case"
	}
	return "Test case"
}

// casesLine is the line of the cases of a suite in its panel: "suite and 3 of
// 5 tests", or "3 of 5 tests, no suite case".
func casesLine(v SuitePanelView) string {
	tests := strconv.Itoa(v.Cases) + " of " + plural(len(v.Files), "test")
	if v.SuiteCase {
		return "suite and " + tests
	}
	return tests + ", no suite case"
}

// domHash is a short hash of key that is safe in a DOM id.
func domHash(key string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return strconv.FormatUint(h.Sum64(), 36)
}

// PageView is the Hurl Runner page model: a flat list of the suites of every
// service on the left, the panel of the selected suite (its files) in the
// middle, the view/run panel of a file on the right.
type PageView struct {
	Root     string // workspace root (for the caption)
	Services []ServiceView
	HasTest  bool
	Suites   int // suites of every service
	Files    int // test files of every service
	// Suite is the panel of the selected suite (?suite=), nil when none is.
	Suite *SuitePanelView
	// Entry is the view of the selected file (?file=), nil when none is.
	Entry *EntryViewData
	// Overview is the overview of the selected suite when no file is: its
	// case and the cases of its tests.
	Overview *SuiteOverviewView
}

// ServiceView is one service in the navigation: a header with its actions over
// the flat list of its suites.
type ServiceView struct {
	Name          string
	FileCount     int
	RunAllURL     string // /api/hurl/run?suite=all&service=<name>
	ConfigURL     string // /api/hurl/config?service=<name>: all configs
	EnvProjectURL string // /api/hurl/config?service=<name>&file=.env.project: test config
	NewSuiteURL   string // /api/hurl/suite?service=<name>: create a suite (hx-prompt)
	Error         string // what of its tests cannot be read
	LiveID        string // DOM id of the run status (LiveID)
	Suites        []SuiteView
}

// ConfigView is the service config management fragment (in #hurl-main).
type ConfigView struct {
	Service string
	Files   []ConfigFile
}

// ConfigFile is one editable service config: .env* or tests/<suite>/vars.env.
type ConfigFile struct {
	Name    string // display name
	RelPath string // path relative to the service directory (for save)
	Content string
	Mode    string // file permissions, e.g. "-rw-------"
	Missing bool   // the file doesn't exist yet (created on save)
	Error   string // why the file cannot be read; it is not edited then
}

// SuiteView is a suite row in the navigation: its name, labels and live status.
// A click opens its panel (ViewURL) in the middle and puts PageURL in the address bar.
type SuiteView struct {
	Name        string
	Key         string // <service>/<suite>: what hurl-nav.js marks selected by
	Reset       string // short label of the reset strategy (before/between)
	ResetTitle  string // the whole reset strategy, with its tables
	Matrix      string // short label of the variable matrix (empty → none)
	MatrixTitle string // the matrix with its variables
	LiveID      string // DOM id of the run status of the suite (SuiteLiveID)
	FileCount   int
	Case        bool   // it has a suite case (suite.json)
	ViewURL     string // /api/hurl/suite?service=&suite=<name>&overview=1: the panel and the overview
	PageURL     string // /api/hurl?service=&suite=<name>: the page with the panel open
	Selected    bool
}

// SuitePanelView is the panel of a suite: its status, actions and settings
// over the list of its files, each with its live result.
type SuitePanelView struct {
	Service     string
	Name        string
	Key         string   // <service>/<suite> (SuiteView.Key)
	Dir         string   // the suite directory relative to the service: tests/<name>
	Reset       []string // the reset strategy, a line per phase (before, between)
	Matrix      string   // the matrix with its variables (empty → none)
	Status      string   // the live status, rendered (SuiteDetailID)
	ViewURL     string   // /api/hurl/suite?service=&suite=: re-render on hurl-refresh-nav
	RunURL      string   // /api/hurl/run?service=&suite=<name>: run the whole suite
	ConfigURL   string   // /api/hurl/config?service=&suite=<name>: the suite's vars.env
	OverviewURL string   // /api/hurl/overview?service=&suite=<name>: its case and its tests'
	PageURL     string   // /api/hurl?service=&suite=<name>: the page with the overview open
	NewFileURL  string   // /api/hurl/file?service=&suite=<name>: create a test file (hx-prompt)
	Files       []FileView
	Cases       int  // files with a test case (<name>.json)
	SuiteCase   bool // the suite has its case (suite.json)
}

// SuiteOverviewView is the overview of a suite in the right panel: the suite
// case (the feature), then each test with its case (the scenarios), so the
// suite reads from the feature down to the steps of each scenario.
type SuiteOverviewView struct {
	Service string
	Name    string
	DocURL  string // /api/hurl/doc?service=&suite=<name>: its doc.md
	Case    CaseView
	Tests   []OverviewTest
	Cases   int // tests with a case
}

// OverviewTest is a test in the overview of its suite.
type OverviewTest struct {
	Name    string // the .hurl file name
	FileURL string // /api/hurl/file?service=&path=: its view
	PageURL string // /api/hurl?service=&suite=&file=: the page with it open
	Case    CaseView
}

// FileView is a file in the suite panel + its view/run URLs.
type FileView struct {
	Name     string // basename
	Path     string // absolute path
	Desc     string // the first line of its description (header comment)
	Steps    int    // requests in it
	ResultID string // DOM id of the result slot (ResultID of Path)
	Result   string // the result slot, rendered with the live state
	RunURL   string // /api/hurl/run?service=&file=<escaped>
	FileURL  string // /api/hurl/file?service=&path=<escaped> (entry-view)
	PageURL  string // /api/hurl?service=&suite=&file=<name>: the page with it open
	Case     bool   // it has a test case, <name>.json beside it
	Selected bool
}

// EntryViewData is a file's entry view: the description (header comment) + a list
// of named steps (parsed without hurlfmt, tolerant to errors) + the source.
type EntryViewData struct {
	Name       string
	Path       string // absolute path (for saving a single step)
	Service    string
	Header     string // file description (the top comment)
	Steps      []StepView
	Source     string
	Hash       string // names Source; a save of a step tells by it whether the file is still that
	RunURL     string
	HTTPRunURL string // "plain HTTP" run: no asserts, responses shown
	EditURL    string
	ImportURL  string
	Error      string
	Case       CaseView // the test case, over the steps
}

// CaseView is the case of a test (<name>.json beside it) or of a suite
// (suite.json): its card, or the form that writes it. Without one Exists is
// false and the card offers to write it. ID is the DOM id of the card, which
// the form and the card replace.
type CaseView struct {
	ID      string // "case" for a test, "suite-case" for a suite
	Service string
	Path    string // the .hurl file of a test, absolute
	Suite   string // the suite of a suite case (Path is empty)
	File    string // the case file, <name>.json or suite.json
	Exists  bool
	Name    string
	Context string      // as written (the form)
	HTML    string      // Context rendered from Markdown (the card)
	Steps   []string    // one per entry (the card)
	Proof   []ProofView // the proof, nested by its stars (the card)
	// The form takes the steps one per line and the proof as written.
	StepsText string
	ProofText string
	Error     string // the case file is there but is no case
	Raw       string // with Error: the file as it is
	Problem   string // the form was refused: why
	Saved     bool   // just written: the card says so
	URL       string // /api/hurl/case?service=&path=: the card
	EditURL   string // the form
}

// ProofView is a line of the proof of a case with the lines under it; Kind is
// "ok" for the line of success, "fail" for the one of failure.
type ProofView struct {
	Text  string
	Kind  string
	Items []ProofView
}

// StepView is one step of a file in the entry view: a human-readable title/description,
// a short request summary and the step's source text (for inline editing).
type StepView struct {
	Index   int
	Title   string
	Desc    string
	Method  string
	URL     string
	Status  int
	Asserts int
	Raw     string
}

// TabsView is the result of running one step, split into tabs
// (Response/Request/Details). Section lines are already joined (to keep the
// template simple). Seed is a unique id/name suffix for the radio tabs (the step
// index), so tab groups of different steps don't clash.
type TabsView struct {
	Seed         string
	Meta         string // "91 bytes in 52 ms": goes into the Response tab title
	RespHeadText string // status + response headers
	RespBody     string // response body (pretty JSON)
	ReqCurl      string // curl command
	ReqHeadText  string // request headers
	ReqBody      string // request body (pretty JSON)
	Raw          string // full verbose output (the Details tab)
	HasResp      bool
	HasReq       bool
}
