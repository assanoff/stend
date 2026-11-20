package templates

import (
	"hash/fnv"
	"strconv"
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

// domHash is a short hash of key that is safe in a DOM id.
func domHash(key string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return strconv.FormatUint(h.Sum64(), 36)
}

// PageView is the Hurl Runner page model: services → suites → files navigation
// on the left, the view/run panel on the right.
type PageView struct {
	Root     string // workspace root (for the caption)
	Services []ServiceView
	HasTest  bool
}

// ServiceView is one service in the navigation (an accordion of suites).
type ServiceView struct {
	Name          string
	Open          bool // expanded by default (the first service)
	FileCount     int
	RunAllURL     string // /api/hurl/run?suite=all&service=<name>
	ConfigURL     string // /api/hurl/config?service=<name>: all configs
	EnvProjectURL string // /api/hurl/config?service=<name>&file=.env.project: test config
	NewSuiteURL   string // /api/hurl/suite?service=<name>: create a suite (hx-prompt)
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
}

// SuiteView is a suite in the navigation (collapsible; collapsed by default).
type SuiteView struct {
	Name        string
	Reset       string // short label of the reset strategy (before/between)
	ResetTitle  string // the whole reset strategy, with its tables
	Matrix      string // short label of the variable matrix (empty → none)
	MatrixTitle string // the matrix with its variables
	LiveID      string // DOM id of the run status of the suite (SuiteLiveID)
	Open        bool   // expanded (false by default: on first open only directories are visible)
	RunURL      string // /api/hurl/run?service=&suite=<name>: run the whole suite
	ConfigURL   string // /api/hurl/config?service=&suite=<name>: the suite's vars.env
	DocURL      string // /api/hurl/doc?service=&suite=<name>: suite description (doc.md)
	NewFileURL  string // /api/hurl/file?service=&suite=<name>: create a test file (hx-prompt)
	Files       []FileView
}

// FileView is a file in the navigation + its view/run URLs.
type FileView struct {
	Name     string // basename
	Path     string // absolute path
	ResultID string // DOM id of the result slot (ResultID of Path)
	RunURL   string // /api/hurl/run?service=&file=<escaped>
	FileURL  string // /api/hurl/file?service=&path=<escaped> (entry-view)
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
	RunURL     string
	HTTPRunURL string // "plain HTTP" run: no asserts, responses shown
	EditURL    string
	ImportURL  string
	Error      string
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
