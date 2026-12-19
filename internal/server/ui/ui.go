// Package ui is the pages of stend server: templ components in the shared
// shell (internal/ui/shell) with the server's navigation, Nav. The handlers
// of internal/server fill their views. The rows and parts of a page that
// the live events swap are the markup of internal/server (fragments.go),
// which a view carries as it is, so that the page and its stream render
// them the same way.
package ui

import (
	"net/url"

	"github.com/a-h/templ"

	"github.com/assanoff/stend/internal/ui/shell"
)

// The slugs of the pages in the navigation.
const (
	SlugProjects = "projects"
	SlugRuns     = "runs"
	SlugEnvs     = "envs"
)

// Nav is the navigation of stend server.
func Nav() []shell.NavItem {
	return []shell.NavItem{
		{Label: "Projects", Href: "/projects", Slug: SlugProjects},
		{Label: "Runs", Href: "/runs", Slug: SlugRuns},
		{Label: "Environments", Href: "/envs", Slug: SlugEnvs},
	}
}

// ProjectsView is the projects page.
type ProjectsView struct {
	Projects []ProjectRow
	// Dir is the directory in the form that adds a project: the one a
	// person gave when it was not added.
	Dir string
	// Added says which project the form added; Error why it added none.
	Added string
	Error string
}

// ProjectRow is a project in the list of the projects page.
type ProjectRow struct {
	Name string
	Dir  string
	// Manifest tells whether Dir has .stend/stend.yaml: the agent can run
	// the project.
	Manifest bool
	Last     LastRun // its latest run; no ID when it has none
}

// LastRun is the latest run of a project as its row shows it.
type LastRun struct {
	ID string
	// StatusHTML is the markup of the tag of its status, WhenHTML of the
	// time it started, or was queued when it has not started.
	StatusHTML string
	WhenHTML   string
	Started    bool // it started: Passed and Failed count
	Passed     int
	Failed     int
}

// RunsView is the runs page.
type RunsView struct {
	// Projects and Statuses are what the filter offers.
	Projects []string
	Statuses []string
	// Project, Status and Limit are the filter of the page, as its query
	// gives them; "" for none.
	Project string
	Status  string
	Limit   string
	// Events is the URL of the live events of the list.
	Events string
	// RowsHTML is the markup of the body of the list, <tbody
	// id="runs-rows">, which the events swap.
	RowsHTML string
	// Error says why the filter is not valid: the page shows no list.
	Error string
}

// RunView is the page of a run.
type RunView struct {
	ID      string
	Project string // the project of the run; "" when there is no such run
	// Events is the URL of the live events of the run; "" when the page
	// shows no run.
	Events string
	// The parts of the run that the events fill, as the markup of the
	// inner HTML of the elements marked data-sse-status, -actions,
	// -inputs, -files and -results: its status, its buttons Rerun and
	// Cancel, its inputs, the links to its files and its results.
	StatusHTML  string
	ActionsHTML string
	InputsHTML  string
	FilesHTML   string
	ResultsHTML string
	// LogHTML is the markup of the lines of its log so far, which the
	// events add to; LogNote says why there are none.
	LogHTML string
	LogNote string
	// Error says why the run is not shown, or why an action on it was
	// refused.
	Error string
}

// EnvsView is the environments page.
type EnvsView struct {
	// Events is the URL of the live events of the list.
	Events string
	// RowsHTML is the markup of the body of the list, <tbody
	// id="envs-rows">, which the events swap.
	RowsHTML string
	// Error says why a hold or a release was refused.
	Error string
}

// runsURL is the runs page of the project.
func runsURL(project string) templ.SafeURL {
	return templ.SafeURL("/runs?" + url.Values{"project": {project}}.Encode())
}

// RunPath is the path of the page of the run id: every link to a run is
// built with it.
func RunPath(id string) string {
	return "/runs/" + url.PathEscape(id)
}

// runURL is the page of the run id.
func runURL(id string) templ.SafeURL {
	return templ.SafeURL(RunPath(id))
}
