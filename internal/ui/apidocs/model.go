// Package apidocs holds the stend API docs data model and the interface that
// modules implement to publish their routes (Route + doc metadata). The core
// collects Groups from its plugins and renders the /api/docs page (templ). The
// package is a leaf (no dependencies on core/modules) so modules can import it
// without cycles.
package apidocs

// Documented is implemented by modules that want to appear in /api/docs. It is
// optional: the core collects a Group only from plugins that implement it.
type Documented interface {
	APIDoc() Group
}

// Group is the docs section of a single module.
type Group struct {
	Module string // slug (for anchors), e.g. "querier"
	Title  string // section title, e.g. "Querier"
	Routes []Route
}

// Route is a single documented route (left column: method/path/description/
// parameters/response type; right column: request and response examples).
type Route struct {
	Method      string  // QUERY|GET|POST|PUT|DELETE (badge color, see methodClass)
	Path        string  // /api/querier
	Anchor      string  // id for the TOC link (unique within the page)
	Desc        string  // short description
	ParamsLabel string  // caption above the table: "Parameters" | "Body — …"
	ParamsHead  string  // first column header: "Field" | "Name" (Type/Description are fixed)
	Params      []Param // table rows
	RespType    string  // e.g. "[]Row" | "ExecResult"
	RespDesc    string  // response note (plain text, not HTML)
	ReqExample  string  // request example (curl …), monospace box
	RespExample string  // response example, monospace box
}

// Param is a row of the parameters/body fields table.
type Param struct {
	Name     string
	Type     string
	Desc     string
	Required bool
}

// methodClass returns the badge color class of an HTTP method on the docs
// page: reads are info (blue), writes success/warning (green/amber), deletes
// destructive; QUERY and anything else keep the neutral outline badge.
func methodClass(method string) string {
	switch method {
	case "GET":
		return "tag-info"
	case "POST":
		return "tag-success"
	case "PUT", "PATCH":
		return "tag-warning"
	case "DELETE":
		return "tag-error"
	}
	return ""
}
