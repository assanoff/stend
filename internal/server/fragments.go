package server

// The fragments of the pages that the live events swap (events.go): the
// rows of the runs and environments lists, and the status and results of
// the run page. A page renders them the same way, so that a swap changes
// only what changed; what a fragment holds may grow with the pages, its
// ids and its place in the page are the contract of events.go.

import (
	"fmt"
	"html"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/assanoff/stend/internal/history"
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

// runStatus is the part status of the run page of r: its status, counts
// and times, why it waits and the error it ended with. hold is the hold of
// its stand, now the time it is shown at.
func runStatus(r history.Run, hold history.Hold, now time.Time) string {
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
	if r.Error != "" {
		fmt.Fprintf(&b, `<p class="run-error">%s</p>`, esc(r.Error))
	}
	b.WriteString("\n")
	return b.String()
}

// runResults is the part results of the run page: the results by suite,
// in the order the suites ran, failed first in each suite, with their
// matrix variants.
func runResults(results []history.Result) string {
	if len(results) == 0 {
		return `<p class="text-muted">no results yet</p>` + "\n"
	}
	var suites []string
	bySuite := map[string][]history.Result{}
	for _, res := range results {
		suite, _ := suiteFile(res.File)
		if _, ok := bySuite[suite]; !ok {
			suites = append(suites, suite)
		}
		bySuite[suite] = append(bySuite[suite], res)
	}
	var b strings.Builder
	b.WriteString(`<ul class="run-results">` + "\n")
	for _, suite := range suites {
		list := bySuite[suite]
		slices.SortStableFunc(list, func(a, b history.Result) int {
			return failedFirst(a.OK) - failedFirst(b.OK)
		})
		passed := 0
		for _, res := range list {
			if res.OK {
				passed++
			}
		}
		fmt.Fprintf(&b, `<li class="run-suite"><span class="run-suite-name">`+
			`%s</span> <span class="run-suite-count">%d/%d</span><ul>`+"\n",
			esc(suite), passed, len(list))
		for _, res := range list {
			b.WriteString(resultItem(res))
		}
		b.WriteString("</ul></li>\n")
	}
	b.WriteString("</ul>\n")
	return b.String()
}

// resultItem is the item of the result res in the results of a run.
func resultItem(res history.Result) string {
	state, class := "ok", "tag-success"
	if !res.OK {
		state, class = "failed", "tag-error"
	}
	_, file := suiteFile(res.File)
	variant := ""
	if res.Variant != "" {
		variant = ` <span class="run-variant">[` + esc(res.Variant) +
			`]</span>`
	}
	return fmt.Sprintf(`<li class="run-result is-%s" title="%s">`+
		`<span class="tag %s">%s</span> <span class="run-file">%s</span>%s `+
		`<span class="run-asserts">%d/%d asserts</span> `+
		`<span class="run-ms">%d ms</span></li>`+"\n",
		state, esc(res.TestID), class, state, esc(file), variant,
		res.AssertsOK, res.Asserts, res.TimeMS)
}

// failedFirst orders a result that failed before one that passed.
func failedFirst(ok bool) int {
	if ok {
		return 1
	}
	return 0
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
// at now; an out-of-band swap if oob.
func envsBody(views []envView, now time.Time, oob bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<tbody id="%s"%s>`+"\n", envsBodyID, oobAttr(oob))
	for _, v := range views {
		b.WriteString(envRow(v, now, false))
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
// its id, which opens its UI (/envs/<id>/), its directory, the state of
// its stand, its hold at now and its latest run; an out-of-band swap if
// oob.
func envRow(v envView, now time.Time, oob bool) string {
	e := v.env
	var b strings.Builder
	fmt.Fprintf(&b, `<tr id="%s" class="env-row is-%s"%s>`,
		esc(envRowID(e.ID)), esc(v.state), oobAttr(oob))
	fmt.Fprintf(&b, `<td class="env-id"><a href="/envs/%s/">%s</a></td>`,
		esc(e.ID), esc(e.ID))
	fmt.Fprintf(&b, `<td class="env-dir">%s</td>`, esc(e.Dir))
	fmt.Fprintf(&b, `<td><span class="tag %s env-state" title="%s">%s`+
		`</span></td>`, stateClasses[v.state], esc(v.message), esc(v.state))
	b.WriteString(`<td class="env-hold">`)
	if e.Hold.Active(now) {
		fmt.Fprintf(&b, `held until %s by %s`, timeHTML(e.Hold.Until),
			esc(holder(e.Hold.By)))
	}
	b.WriteString(`</td><td class="env-last">`)
	if v.last.ID != "" {
		fmt.Fprintf(&b, `<a href="/runs/%s">%s</a> %s`, esc(v.last.ID),
			esc(v.last.ID), statusTag(v.last, e.Hold, now))
	}
	b.WriteString("</td></tr>\n")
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
