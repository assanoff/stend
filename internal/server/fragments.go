package server

// The fragments of the pages that the live events swap (events.go): the
// rows of the runs and environments lists, and the parts of the run page.
// A page renders them the same way, so that a swap changes only what
// changed; what a fragment holds may grow with the pages, its ids and its
// place in the page are the contract of events.go.

import (
	"fmt"
	"html"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/server/ui"
	"github.com/assanoff/stend/internal/ui/shell"
)

// The ids of the bodies of the lists, which a stream swaps whole.
const (
	runsBodyID = "runs-rows"
	envsBodyID = "envs-rows"
)

// runRowID is the id of the row of the run id in the runs list.
func runRowID(id string) string {
	return "run-" + id
}

// envRowID is the id of the row of the environment id in the environments
// list.
func envRowID(id string) string {
	return "env-" + id
}

// oobAttr is the attribute that makes an element an out-of-band swap,
// which replaces the element of its id, if oob.
func oobAttr(oob bool) string {
	if oob {
		return ` hx-swap-oob="true"`
	}
	return ""
}

// esc escapes s for HTML text and attribute values; a carriage return
// becomes a character reference, since it would break a line of an event
// stream.
func esc(s string) string {
	return strings.ReplaceAll(html.EscapeString(s), "\r", "&#13;")
}

// runsBody is the body of the runs list: a row for each of runs, or a row
// that says there is none; an out-of-band swap if oob.
func runsBody(runs []history.Run, oob bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<tbody id="%s"%s>`+"\n", runsBodyID, oobAttr(oob))
	for _, r := range runs {
		b.WriteString(runRow(r, false))
	}
	if len(runs) == 0 {
		b.WriteString(`<tr class="runs-empty"><td colspan="7">No runs to ` +
			`show: stend suite records every run of a project here.` +
			"</td></tr>\n")
	}
	b.WriteString("</tbody>\n")
	return b.String()
}

// runRow is the row of the run r in the runs list, as stend runs list
// shows it: id, project (and copy), status, passed and failed, started and
// how long it took; an out-of-band swap if oob.
func runRow(r history.Run, oob bool) string {
	project := r.Project
	if r.Name != "" {
		project += "/" + r.Name
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<tr id="%s" class="run-row is-%s"%s>`,
		esc(runRowID(r.ID)), esc(string(r.Status)), oobAttr(oob))
	fmt.Fprintf(&b, `<td class="run-id"><a href="%s">%s</a></td>`,
		esc(ui.RunPath(r.ID)), esc(r.ID))
	fmt.Fprintf(&b, `<td class="run-project" title="%s">%s</td>`,
		esc(r.Dir), esc(project))
	fmt.Fprintf(&b, `<td>%s</td>`, statusTag(r))
	if r.StartedAt.IsZero() {
		b.WriteString(`<td></td><td></td><td></td><td></td>`)
	} else {
		fmt.Fprintf(&b, `<td class="run-passed">%d</td>`+
			`<td class="run-failed">%d</td><td>%s</td><td>%s</td>`,
			r.Passed, r.Failed, timeHTML(r.StartedAt), took(r))
	}
	b.WriteString("</tr>\n")
	return b.String()
}

// statusClasses are the classes of the tag of a status.
var statusClasses = map[history.Status]string{
	history.Running:     "tag-info",
	history.Passed:      "tag-success",
	history.Failed:      "tag-error",
	history.Aborted:     "tag-warning",
	history.Canceled:    "tag-gray",
	history.Interrupted: "tag-warning",
}

// statusTag is the tag of the status of the run r.
func statusTag(r history.Run) string {
	return fmt.Sprintf(`<span class="tag %s run-status">%s</span>`,
		statusClasses[r.Status], esc(string(r.Status)))
}

// runPart is a part of the run page that its live events fill: the inner
// HTML of the element marked data-sse-<name>.
type runPart struct {
	name, markup string
}

// runParts returns the parts of the page of the run r, of which the history
// keeps files, in the order the page shows them and its stream sends them:
// the status, the inputs, the files and the results of the run.
func runParts(r history.Run, files history.RunFiles) []runPart {
	return []runPart{
		{partStatus, runStatus(r)},
		{partInputs, runInputs(r)},
		{partFiles, runFileLinks(r, files)},
		{partResults, runResults(r.Results)},
	}
}

// runStatus is the part status of the page of the run r: its status,
// counts and times and the error it ended with.
func runStatus(r history.Run) string {
	var b strings.Builder
	b.WriteString(statusTag(r))
	if !r.StartedAt.IsZero() {
		fmt.Fprintf(&b, ` <span class="run-counts"><b>%d</b> passed, `+
			`<b>%d</b> failed`, r.Passed, r.Failed)
		if r.Total > 0 {
			fmt.Fprintf(&b, ` of %d`, r.Total)
		}
		fmt.Fprintf(&b, `</span> <span class="run-times">started %s`,
			timeHTML(r.StartedAt))
		if !r.FinishedAt.IsZero() {
			fmt.Fprintf(&b, `, took %s`, took(r))
		}
		b.WriteString(`</span>`)
	}
	if r.Error != "" {
		fmt.Fprintf(&b, `<p class="run-error">%s</p>`, esc(r.Error))
	}
	b.WriteString("\n")
	return b.String()
}

// triggers say, for a person, what made a run.
var triggers = map[history.Trigger]string{
	history.TriggerCLI:   "stend suite in a terminal",
	history.TriggerRerun: "stend rerun of stend v0.7",
	history.TriggerUI:    "the button Rerun of stend server v0.7",
}

// runInputs is the part inputs of the run page of r: what it ran, from
// where and on which stand, with the link to the UI of its stand through
// the proxy, and what made it.
func runInputs(r history.Run) string {
	var b strings.Builder
	item := func(name, value string) {
		fmt.Fprintf(&b, "<dt>%s</dt><dd>%s</dd>\n", name, value)
	}
	b.WriteString(`<dl class="run-inputs">` + "\n")
	item("Project", fmt.Sprintf(`<a href="/runs?%s">%s</a>`,
		esc(url.Values{"project": {r.Project}}.Encode()), esc(r.Project)))
	item("Directory", `<span class="code">`+esc(r.Dir)+`</span>`)
	item("Stand", standHTML(r))
	item("Revision", revisionHTML(r))
	version := "unknown"
	if r.StendVersion != "" {
		version = `<span class="code">` + esc(r.StendVersion) + `</span>`
	}
	item("stend", version)
	item("Trigger", esc(triggers[r.Trigger]))
	if r.RerunOf != "" {
		item("Rerun of", fmt.Sprintf(`<a class="run-id" href="%s">%s</a>`,
			esc(ui.RunPath(r.RerunOf)), esc(r.RerunOf)))
	}
	item("Created", timeHTML(r.CreatedAt))
	b.WriteString("</dl>\n")
	return b.String()
}

// standHTML is the stand of the run r among its inputs, with the link to
// its UI through the proxy (/envs/<id>/).
func standHTML(r history.Run) string {
	if r.Stand == "" {
		return `none: tested without <span class="code">.stend/stend.yaml` +
			`</span>`
	}
	s := `<span class="code">` + esc(r.Stand) + `</span>`
	if r.Name != "" {
		s += " (the copy " + esc(r.Name) + ")"
	}
	return s + fmt.Sprintf(` <a class="run-stand-link" href="/envs/%s/">%s`+
		`open its UI</a>`, esc(r.Stand),
		shell.IconHTML("external-link", false, "icon-sm"))
}

// shortRevision is how many characters of a revision the page shows; the
// whole of it is in the title.
const shortRevision = 12

// revisionHTML is the revision of the sources of the run r among its
// inputs, and whether they had uncommitted changes.
func revisionHTML(r history.Run) string {
	if r.Revision == "" {
		return "unknown: not in git"
	}
	s := fmt.Sprintf(`<span class="code" title="%s">%s</span>`,
		esc(r.Revision), esc(r.Revision[:min(len(r.Revision),
			shortRevision)]))
	if r.Dirty {
		s += " with uncommitted changes"
	}
	return s
}

// runFileLinks is the part files of the run page of r: the links to the
// files the history keeps of it, files, or why there are none.
func runFileLinks(r history.Run, files history.RunFiles) string {
	page := ui.RunPath(r.ID)
	var b strings.Builder
	link := func(kept bool, file, icon, text string) {
		if kept {
			fmt.Fprintf(&b, `<li><a href="%s">%s%s</a></li>`+"\n",
				esc(page+"/"+file), shell.IconHTML(icon, false, "icon-sm"),
				text)
		}
	}
	if files != (history.RunFiles{}) {
		b.WriteString(`<ul class="run-files">` + "\n")
		link(files.Report, history.ReportDir+"/", "file-text", "Report")
		link(files.Coverage, history.CoverageDir+"/", "code",
			"Coverage report")
		link(files.Log, history.LogFile, "file-text", "Log")
		b.WriteString("</ul>\n")
	}
	if note := files.Note(r); note != "" {
		fmt.Fprintf(&b, `<p class="run-files-note">%s</p>`+"\n",
			esc(sentence(note)))
	}
	return b.String()
}

// sentence returns s, a note of the history in lower case, as a sentence:
// with a capital and a full stop.
func sentence(s string) string {
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// runResults is the part results of the run page: the results as a tree
// of their suites, in the order the suites ran, the files of a suite and
// the matrix variants of a file; in a suite and in a file, what failed
// comes first.
func runResults(results []history.Result) string {
	if len(results) == 0 {
		return `<p class="text-muted">no results yet</p>` + "\n"
	}
	var b strings.Builder
	b.WriteString(`<ul class="run-results">` + "\n")
	for _, suite := range history.GroupResults(results, history.SuiteOf) {
		fmt.Fprintf(&b, `<li class="run-suite is-%s"><span `+
			`class="run-suite-name">%s</span> <span class="run-suite-count">`+
			`%d/%d</span><ul>`+"\n", groupState(suite), esc(suite.Name),
			suite.Passed, len(suite.Results))
		files := history.GroupResults(suite.Results, fileOf)
		history.FailedFirst(files, history.ResultGroup.Failed)
		for _, file := range files {
			_, name := history.SuiteFile(file.Name)
			if !matrix(file) {
				for _, res := range file.Results {
					b.WriteString(resultItem(res, `<span class="run-file">`+
						esc(name)+`</span>`))
				}
				continue
			}
			fmt.Fprintf(&b, `<li class="run-file-group is-%s"><span `+
				`class="run-file">%s</span> <span class="run-file-count">`+
				`%d/%d</span><ul>`+"\n", groupState(file), esc(name),
				file.Passed, len(file.Results))
			variants := history.GroupResults(file.Results, variantOf)
			history.FailedFirst(variants, history.ResultGroup.Failed)
			for _, v := range variants {
				for _, res := range v.Results {
					b.WriteString(resultItem(res, `<span class="run-variant">[`+
						esc(res.Variant)+`]</span>`))
				}
			}
			b.WriteString("</ul></li>\n")
		}
		b.WriteString("</ul></li>\n")
	}
	b.WriteString("</ul>\n")
	return b.String()
}

// resultItem is the item of the result res in the results of a run, which
// name names: its file in a suite, or its variant in a file.
func resultItem(res history.Result, name string) string {
	state, class := "ok", "tag-success"
	if !res.OK {
		state, class = "failed", "tag-error"
	}
	return fmt.Sprintf(`<li class="run-result is-%s" title="%s">`+
		`<span class="tag %s">%s</span> %s `+
		`<span class="run-asserts">%d/%d asserts</span> `+
		`<span class="run-ms">%d ms</span></li>`+"\n",
		state, esc(res.TestID), class, state, name,
		res.AssertsOK, res.Asserts, res.TimeMS)
}

// groupState is failed when a result of g failed, else ok.
func groupState(g history.ResultGroup) string {
	if g.Failed() {
		return "failed"
	}
	return "ok"
}

// matrix tells whether the results of g, those of a file, are of matrix
// variants.
func matrix(g history.ResultGroup) bool {
	return slices.ContainsFunc(g.Results, func(r history.Result) bool {
		return r.Variant != ""
	})
}

// fileOf and variantOf are the keys of the groups of the results of a
// suite and of a file.
func fileOf(res history.Result) string {
	return res.File
}

func variantOf(res history.Result) string {
	return res.Variant
}

// envsBody is the body of the environments list: a row for each of views,
// or a row that says there is none; an out-of-band swap if oob.
func envsBody(views []envView, oob bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<tbody id="%s"%s>`+"\n", envsBodyID, oobAttr(oob))
	for _, v := range views {
		b.WriteString(envRow(v, false))
	}
	if len(views) == 0 {
		b.WriteString(`<tr class="envs-empty"><td colspan="4">No ` +
			`environments yet: stend suite records the stand of a project ` +
			`with .stend/stend.yaml here.</td></tr>` + "\n")
	}
	b.WriteString("</tbody>\n")
	return b.String()
}

// stateClasses are the classes of the tag of the state of a stand.
var stateClasses = map[string]string{
	stateUp:      "tag-success",
	stateDown:    "tag-gray",
	stateForeign: "tag-warning",
	stateError:   "tag-error",
}

// envRow is the row of the environment of v in the environments list:
// its id, which opens its UI through the proxy (/envs/<id>/), its
// directory, the state of its stand and why it is not up, and its latest
// run; an out-of-band swap if oob.
func envRow(v envView, oob bool) string {
	e := v.env
	id := esc(e.ID)
	var b strings.Builder
	fmt.Fprintf(&b, `<tr id="%s" class="env-row is-%s"%s>`,
		esc(envRowID(e.ID)), esc(v.state), oobAttr(oob))
	open := "Open its UI through stend server"
	if host, ok := standHost(e.ID); ok {
		open += " at " + host
	}
	fmt.Fprintf(&b, `<td class="env-id"><a href="/envs/%s/" title="%s">%s%s`+
		`</a></td>`, id, esc(open), id,
		shell.IconHTML("external-link", false, "icon-sm"))
	fmt.Fprintf(&b, `<td class="env-dir">%s</td>`, esc(e.Dir))
	fmt.Fprintf(&b, `<td class="env-state-cell"><span class="tag %s `+
		`env-state">%s</span>`, stateClasses[v.state], esc(v.state))
	if v.message != "" {
		fmt.Fprintf(&b, `<p class="env-message">%s</p>`, esc(v.message))
	}
	b.WriteString(`</td><td class="env-last">`)
	if v.last.ID != "" {
		fmt.Fprintf(&b, `<a href="%s">%s</a> %s`, esc(ui.RunPath(v.last.ID)),
			esc(v.last.ID), statusTag(v.last))
	}
	b.WriteString("</td></tr>\n")
	return b.String()
}

// timeHTML is t as a page shows it, Dec 19 10:23 in the local time of the
// server, with the instant for scripts; empty for the zero t.
func timeHTML(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return fmt.Sprintf(`<time datetime="%s">%s</time>`,
		t.UTC().Format(time.RFC3339), clock(t))
}

// clock is t as a page writes it: Dec 19 10:23, in the local time of the
// server.
func clock(t time.Time) string {
	return t.Local().Format(history.ShortTime)
}

// took is how long the run r took once it ended, for a person: 45s,
// 3m05s, 1h02m; empty before its end.
func took(r history.Run) string {
	if r.FinishedAt.IsZero() || r.StartedAt.IsZero() {
		return ""
	}
	return history.FormatDuration(r.FinishedAt.Sub(r.StartedAt))
}
