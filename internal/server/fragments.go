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
	"path"
	"slices"
	"strings"
	"time"

	"github.com/assanoff/stend/internal/history"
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

// runsBody is the body of the runs list: a row for each of runs, whose
// stands have the holds of holds, at now, or a row that says there is
// none; an out-of-band swap if oob.
func runsBody(runs []history.Run, holds map[string]history.Hold,
	now time.Time, oob bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<tbody id="%s"%s>`+"\n", runsBodyID, oobAttr(oob))
	for _, r := range runs {
		b.WriteString(runRow(r, holds[r.Stand], now, false))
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
// how long it took. hold is the hold of its stand, now the time it is
// shown at; an out-of-band swap if oob.
func runRow(r history.Run, hold history.Hold, now time.Time,
	oob bool) string {
	project := r.Project
	if r.Name != "" {
		project += "/" + r.Name
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<tr id="%s" class="run-row is-%s"%s>`,
		esc(runRowID(r.ID)), esc(string(r.Status)), oobAttr(oob))
	fmt.Fprintf(&b, `<td class="run-id"><a href="/runs/%s">%s</a></td>`,
		esc(r.ID), esc(r.ID))
	fmt.Fprintf(&b, `<td class="run-project" title="%s">%s</td>`,
		esc(r.Dir), esc(project))
	fmt.Fprintf(&b, `<td>%s</td>`, statusTag(r, hold, now))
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
	history.Queued:      "tag-gray",
	history.Running:     "tag-info",
	history.Passed:      "tag-success",
	history.Failed:      "tag-error",
	history.Aborted:     "tag-warning",
	history.Canceled:    "tag-gray",
	history.Interrupted: "tag-warning",
}

// statusTag is the tag of the status of the run r: a queued run whose
// stand hold holds at now is waiting, a running one whose cancel was
// requested is canceling.
func statusTag(r history.Run, hold history.Hold, now time.Time) string {
	text := string(r.Status)
	switch {
	case r.Status == history.Queued && hold.Active(now):
		text = "waiting: held until " + clock(hold.Until)
	case r.Status == history.Running && r.CancelRequested:
		text = "canceling"
	}
	return fmt.Sprintf(`<span class="tag %s run-status">%s</span>`,
		statusClasses[r.Status], esc(text))
}

// runView is a run as its page shows it: the run with its results, the
// hold of its stand and the files the history keeps of it, at now; agent
// tells whether the server executes the queue.
type runView struct {
	run   history.Run
	hold  history.Hold
	files keptFiles
	agent bool
	now   time.Time
}

// runPart is a part of the run page that its live events fill: the inner
// HTML of the element marked data-sse-<name>.
type runPart struct {
	name, markup string
}

// parts returns the parts of the run page of v, in the order the page
// shows them and its stream sends them: the status, the buttons, the
// inputs, the files and the results of the run.
func (v runView) parts() []runPart {
	return []runPart{
		{partStatus, runStatus(v)},
		{partActions, runActions(v.run)},
		{partInputs, runInputs(v.run)},
		{partFiles, runFileLinks(v.run, v.files)},
		{partResults, runResults(v.run.Results)},
	}
}

// runStatus is the part status of the run page of v: its status, counts
// and times, why it waits and the error it ended with.
func runStatus(v runView) string {
	r, hold, now := v.run, v.hold, v.now
	var b strings.Builder
	b.WriteString(statusTag(r, hold, now))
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
	if r.Status == history.Queued && hold.Active(now) {
		fmt.Fprintf(&b, `<p class="run-waiting">the stand is held until `+
			`%s by %s</p>`, timeHTML(hold.Until), esc(holder(hold.By)))
	}
	if r.Status == history.Queued && !v.agent {
		b.WriteString(`<p class="run-waiting">this stend server runs no ` +
			`agent: the run waits in the queue until stend server --agent ` +
			`runs</p>`)
	}
	if r.Error != "" {
		fmt.Fprintf(&b, `<p class="run-error">%s</p>`, esc(r.Error))
	}
	b.WriteString("\n")
	return b.String()
}

// runActions is the part actions of the run page of r: its buttons Rerun
// and Cancel, as stend rerun and stend cancel allow them, with why one
// cannot be used. A rerun needs the stand of a run; a cancel, a run that
// waits in the queue or that the agent runs: a run of stend suite in a
// terminal is stopped there.
func runActions(r history.Run) string {
	id := esc(r.ID)
	var b, note strings.Builder
	b.WriteString(`<div class="btn-group">`)
	rerun := shell.IconHTML("rotate-ccw", false, "") + "Rerun"
	if r.Stand != "" {
		fmt.Fprintf(&b, `<form class="inline-form" method="post" `+
			`action="/runs/%s/rerun"><button type="submit" `+
			`class="btn btn-outline" title="Queue a run of the same stand">`+
			`%s</button></form>`, id, rerun)
	} else {
		fmt.Fprintf(&b, `<button type="button" class="btn btn-outline" `+
			`disabled>%s</button>`, rerun)
		note.WriteString("Tested without .stend/stend.yaml: only a run of " +
			"a stand can be rerun.")
	}
	cancel := shell.IconHTML("x", false, "") + "Cancel"
	switch {
	case r.Status == history.Queued ||
		r.Status == history.Running && r.Agent() && !r.CancelRequested:
		fmt.Fprintf(&b, `<form class="inline-form" method="post" `+
			`action="/runs/%s/cancel"><button type="submit" `+
			`class="btn btn-danger">%s</button></form>`, id, cancel)
	case r.Status == history.Running:
		fmt.Fprintf(&b, `<button type="button" class="btn btn-danger" `+
			`disabled>%s</button>`, cancel)
		if note.Len() > 0 {
			note.WriteString(" ")
		}
		if r.Agent() {
			note.WriteString("Cancel requested: the agent stops the run, " +
				"and it ends canceled.")
		} else {
			fmt.Fprintf(&note, "It runs in a terminal: stop it with Ctrl-C "+
				"in its terminal (pid %d).", r.PID)
		}
	}
	b.WriteString(`</div>`)
	if note.Len() > 0 {
		fmt.Fprintf(&b, `<p class="run-actions-note">%s</p>`,
			esc(note.String()))
	}
	b.WriteString("\n")
	return b.String()
}

// triggers say, for a person, what made a run.
var triggers = map[history.Trigger]string{
	history.TriggerCLI:   "stend suite in a terminal",
	history.TriggerRerun: "stend rerun",
	history.TriggerUI:    "the button Rerun of a page",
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
		item("Rerun of", fmt.Sprintf(`<a class="run-id" href="/runs/%s">`+
			`%s</a>`, esc(r.RerunOf), esc(r.RerunOf)))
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
// inputs, and whether they had uncommitted changes. A run of the agent
// learns it when its suites start.
func revisionHTML(r history.Run) string {
	switch {
	case r.Revision != "":
		s := fmt.Sprintf(`<span class="code" title="%s">%s</span>`,
			esc(r.Revision), esc(r.Revision[:min(len(r.Revision),
				shortRevision)]))
		if r.Dirty {
			s += " with uncommitted changes"
		}
		return s
	case !r.Agent():
		return "unknown: not in git"
	case !r.Status.Final():
		return "not known yet: stend suite records it when it starts"
	}
	return "unknown: not in git, or the suites did not start"
}

// keptFiles tells which files of a run the history keeps: its report, its
// coverage report and its log.
type keptFiles struct {
	report, coverage, log bool
}

// runFileLinks is the part files of the run page of r: the links to the
// files the history keeps of it, files, or why there are none.
func runFileLinks(r history.Run, files keptFiles) string {
	id := esc(r.ID)
	var b strings.Builder
	link := func(kept bool, href, icon, text string) {
		if kept {
			fmt.Fprintf(&b, `<li><a href="/runs/%s/%s">%s%s</a></li>`+"\n",
				id, href, shell.IconHTML(icon, false, "icon-sm"), text)
		}
	}
	kept := files != keptFiles{}
	if kept {
		b.WriteString(`<ul class="run-files">` + "\n")
		link(files.report, "report/", "file-text", "Report")
		link(files.coverage, "coverage/", "code", "Coverage report")
		link(files.log, logFile, "file-text", "Log")
		b.WriteString("</ul>\n")
	}
	var note string
	switch {
	case !kept && !r.Status.Final():
		note = "No files yet: the report and the coverage report are kept " +
			"when the run ends."
	case !kept:
		note = "No report, coverage report or log is kept for this run."
	case files.report && r.Stand == "":
		note = "The report may hold earlier runs too: without " +
			".stend/stend.yaml hurl adds each run to the report/ of the " +
			"project."
	}
	if note != "" {
		fmt.Fprintf(&b, `<p class="run-files-note">%s</p>`+"\n", esc(note))
	}
	return b.String()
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
	for _, suite := range groupResults(results, suiteOf) {
		fmt.Fprintf(&b, `<li class="run-suite is-%s"><span `+
			`class="run-suite-name">%s</span> <span class="run-suite-count">`+
			`%d/%d</span><ul>`+"\n", suite.state(), esc(suite.name),
			suite.passed, len(suite.results))
		files := groupResults(suite.results, fileOf)
		failedFirst(files)
		for _, file := range files {
			if !file.matrix() {
				for _, res := range file.results {
					b.WriteString(resultItem(res, `<span class="run-file">`+
						esc(file.short())+`</span>`))
				}
				continue
			}
			fmt.Fprintf(&b, `<li class="run-file-group is-%s"><span `+
				`class="run-file">%s</span> <span class="run-file-count">`+
				`%d/%d</span><ul>`+"\n", file.state(), esc(file.short()),
				file.passed, len(file.results))
			variants := groupResults(file.results, variantOf)
			failedFirst(variants)
			for _, v := range variants {
				for _, res := range v.results {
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

// resultGroup is the results of a suite, a file or a variant, in the
// order they ran, and how many of them passed.
type resultGroup struct {
	name    string
	results []history.Result
	passed  int
}

// failed tells whether a result of g failed.
func (g resultGroup) failed() bool {
	return g.passed < len(g.results)
}

// state is failed when a result of g failed, else ok.
func (g resultGroup) state() string {
	if g.failed() {
		return "failed"
	}
	return "ok"
}

// matrix tells whether the results of g, those of a file, are of matrix
// variants.
func (g resultGroup) matrix() bool {
	return slices.ContainsFunc(g.results, func(r history.Result) bool {
		return r.Variant != ""
	})
}

// short is the name of the file of g, a group of a file, in its suite.
func (g resultGroup) short() string {
	_, name := suiteFile(g.name)
	return name
}

// groupResults returns results grouped by what key gives each, the groups
// in the order of their first result.
func groupResults(results []history.Result,
	key func(history.Result) string) []resultGroup {
	var groups []resultGroup
	at := map[string]int{}
	for _, res := range results {
		k := key(res)
		i, ok := at[k]
		if !ok {
			i = len(groups)
			at[k] = i
			groups = append(groups, resultGroup{name: k})
		}
		groups[i].results = append(groups[i].results, res)
		if res.OK {
			groups[i].passed++
		}
	}
	return groups
}

// suiteOf, fileOf and variantOf are the keys of the groups of results.
func suiteOf(res history.Result) string {
	suite, _ := suiteFile(res.File)
	return suite
}

func fileOf(res history.Result) string {
	return res.File
}

func variantOf(res history.Result) string {
	return res.Variant
}

// failedFirst orders the groups that failed before those that passed,
// each in the order they ran.
func failedFirst(groups []resultGroup) {
	slices.SortStableFunc(groups, func(a, b resultGroup) int {
		return rank(a) - rank(b)
	})
}

// rank is 0 for a group that failed, 1 for one that passed.
func rank(g resultGroup) int {
	if g.failed() {
		return 0
	}
	return 1
}

// suiteFile returns the suite of file, a path of the project with slashes
// (tests/<suite>/<file>.hurl), and the file in the suite.
func suiteFile(file string) (suite, name string) {
	rest, _ := strings.CutPrefix(file, "tests/")
	suite, name, ok := strings.Cut(rest, "/")
	if !ok {
		return path.Dir(file), path.Base(file)
	}
	return suite, name
}

// envsBody is the body of the environments list: a row for each of views
// at now, or a row that says there is none; an out-of-band swap if oob.
func envsBody(views []envView, now time.Time, oob bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<tbody id="%s"%s>`+"\n", envsBodyID, oobAttr(oob))
	for _, v := range views {
		b.WriteString(envRow(v, now, false))
	}
	if len(views) == 0 {
		b.WriteString(`<tr class="envs-empty"><td colspan="6">No ` +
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
// directory, the state of its stand and why it is not up, its hold at now,
// its latest run and the buttons that hold and release it; an out-of-band
// swap if oob. A hold that ended by now is not shown.
func envRow(v envView, now time.Time, oob bool) string {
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
	b.WriteString(`</td><td class="env-hold">`)
	held := e.Hold.Active(now)
	switch {
	case held && e.Hold.By == history.ByUser:
		fmt.Fprintf(&b, `held until %s by a person`, timeHTML(e.Hold.Until))
	case held:
		fmt.Fprintf(&b, `held until %s by the failed run <a class="run-id" `+
			`href="/runs/%s">%s</a>`, timeHTML(e.Hold.Until),
			esc(e.Hold.By), esc(e.Hold.By))
	default:
		b.WriteString(`<span class="text-muted">not held</span>`)
	}
	b.WriteString(`</td><td class="env-last">`)
	if v.last.ID != "" {
		fmt.Fprintf(&b, `<a href="/runs/%s">%s</a> %s`, esc(v.last.ID),
			esc(v.last.ID), statusTag(v.last, e.Hold, now))
	}
	b.WriteString(`</td><td class="env-actions">`)
	b.WriteString(holdButtons(e.ID, held))
	b.WriteString("</td></tr>\n")
	return b.String()
}

// holdFors are the holds the buttons of an environment offer: the value of
// the field for, as POST /envs/{id}/hold takes it, the text of the button
// and how long it holds, in words.
var holdFors = []struct{ value, text, long string }{
	{"30m", "30 m", "30 minutes"},
	{"2h", "2 h", "2 hours"},
}

// holdButtons are the buttons that hold the environment id for a person,
// as stend env hold --for does, and, when it is held, the one that ends
// its hold, whoever holds it, as stend env hold --release does.
func holdButtons(id string, held bool) string {
	id = esc(id)
	var b strings.Builder
	b.WriteString(`<div class="btn-group">`)
	for _, f := range holdFors {
		fmt.Fprintf(&b, `<form class="inline-form" method="post" `+
			`action="/envs/%s/hold"><input type="hidden" name="for" `+
			`value="%s"><button type="submit" class="btn btn-outline btn-xs" `+
			`title="Keep the agent off the stand for %s from now">%sHold %s`+
			`</button></form>`, id, f.value, f.long,
			shell.IconHTML("lock", false, ""), f.text)
	}
	if held {
		fmt.Fprintf(&b, `<form class="inline-form" method="post" `+
			`action="/envs/%s/release"><button type="submit" `+
			`class="btn btn-ghost btn-xs" title="End the hold: the agent `+
			`runs the queue on the stand again">%sRelease</button></form>`,
			id, shell.IconHTML("lock-open", false, ""))
	}
	b.WriteString(`</div>`)
	return b.String()
}

// holder names who holds a stand, by as the history records it.
func holder(by string) string {
	if by == history.ByUser {
		return "a person"
	}
	return "the failed run " + by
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
	return t.Local().Format("Jan 02 15:04")
}

// took is how long the run r took once it ended, for a person: 45s,
// 3m05s, 1h02m; empty before its end.
func took(r history.Run) string {
	if r.FinishedAt.IsZero() || r.StartedAt.IsZero() {
		return ""
	}
	d := max(r.FinishedAt.Sub(r.StartedAt).Round(time.Second), 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", d/time.Second)
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", d/time.Minute,
			d%time.Minute/time.Second)
	}
	return fmt.Sprintf("%dh%02dm", d/time.Hour, d%time.Hour/time.Minute)
}
