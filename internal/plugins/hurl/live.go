package hurl

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/plugins/hurl/templates"
	"github.com/assanoff/stend/internal/ui/shell"
)

// liveBuffer is how many messages a page may fall behind before it is cut off:
// it reconnects (hx-sse:connect) and gets the whole state anew.
const liveBuffer = 64

// phase is where a file is in a run.
type phase int

const (
	phaseQueued phase = iota + 1
	phaseRunning
	phaseDone
)

// fileState is the latest run of a file: the run it belongs to, its phase and,
// once done, its outcome and when it ended.
type fileState struct {
	run     string
	phase   phase
	outcome hurlcore.Outcome
	at      time.Time
}

// liveRun is the latest run of a service: what its status in the navigation shows.
type liveRun struct {
	id               string
	total            int
	finished, failed int
	started, ended   time.Time
	over, aborted    bool
}

// navService is a service of the navigation and its files (absolute paths): what
// a page shows, so what the state it gets on connect covers.
type navService struct {
	name  string
	files []string
}

// live is the live progress of the runs for the Hurl navigation: the latest run
// of every file and of every service, whether the run is made in the UI or by
// `stend suite` on the host, and the pages that follow it (GET /api/hurl/live).
// Every change goes to the pages as htmx out-of-band swaps: the result slot of a
// file (templates.ResultID), the status of a suite in the navigation
// (templates.SuiteLiveID) and in its panel (templates.SuiteDetailID), the run
// status of a service (templates.LiveID) and the count of the file runs left in
// every run (templates.TotalID). A page that lacks an element (the panel of
// another suite is open) just skips its swap.
type live struct {
	mu     sync.Mutex
	files  map[string]fileState
	runs   map[string]*liveRun
	pages  map[chan string]struct{}
	closed bool
	now    func() time.Time
}

func newLive() *live {
	return &live{
		files: map[string]fileState{},
		runs:  map[string]*liveRun{},
		pages: map[chan string]struct{}{},
		now:   time.Now,
	}
}

// start begins run of service over files, total file runs (files × matrix
// variants): its files are queued, and it takes the status of the service.
func (l *live) start(service, run string, files []string, total int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := &liveRun{id: run, total: total, started: l.now()}
	l.runs[service] = r
	parts := []string{statusHTML(service, r)}
	for _, f := range files {
		l.files[f] = fileState{run: run, phase: phaseQueued}
		parts = append(parts, slotHTML(f, l.files[f]))
	}
	parts = append(parts, l.suites(files)...)
	l.send(append(parts, l.totalHTML()))
}

// running marks file as running in run.
func (l *live) running(_, run, file string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.files[file] = fileState{run: run, phase: phaseRunning}
	parts := append([]string{slotHTML(file, l.files[file])}, l.suites([]string{file})...)
	l.send(append(parts, l.totalHTML()))
}

// done records how file went in run; the status counts it while run is the
// latest of service.
func (l *live) done(service, run, file string, o hurlcore.Outcome) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.files[file] = fileState{run: run, phase: phaseDone, outcome: o, at: l.now()}
	parts := append([]string{slotHTML(file, l.files[file])}, l.suites([]string{file})...)
	parts = append(parts, l.totalHTML())
	if r := l.runs[service]; r != nil && r.id == run {
		r.finished++
		if !o.OK {
			r.failed++
		}
		parts = append(parts, statusHTML(service, r))
	}
	l.send(parts)
}

// end closes run of service. An aborted run clears the files it never finished,
// so none of them stays queued or running.
func (l *live) end(service, run string, aborted bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var parts []string
	if r := l.runs[service]; r != nil && r.id == run {
		r.over, r.aborted, r.ended = true, aborted, l.now()
		parts = append(parts, statusHTML(service, r))
	}
	if aborted {
		var cleared []string
		for f, st := range l.files {
			if st.run == run && st.phase != phaseDone {
				delete(l.files, f)
				cleared = append(cleared, f)
				parts = append(parts, slotHTML(f, fileState{}))
			}
		}
		parts = append(parts, l.suites(cleared)...)
		if len(cleared) > 0 {
			parts = append(parts, l.totalHTML())
		}
	}
	l.send(parts)
}

// subscribe adds a page showing nav. It returns the messages for the page, the
// state of nav to swap in first (all of it: a file or service that has not run is
// cleared) and the cancel of the subscription. The state and the subscription
// are taken together, so the page misses no change between them.
func (l *live) subscribe(nav []navService) (<-chan string, string, func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch := make(chan string, liveBuffer)
	if l.closed {
		close(ch)
		return ch, "", func() {}
	}
	var parts []string
	for _, s := range nav {
		parts = append(parts, statusHTML(s.name, l.runs[s.name]))
		for _, f := range s.files {
			parts = append(parts, slotHTML(f, l.files[f]))
		}
		parts = append(parts, l.suites(s.files)...)
	}
	parts = append(parts, l.totalHTML())
	l.pages[ch] = struct{}{}
	cancel := func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if _, ok := l.pages[ch]; ok {
			delete(l.pages, ch)
			close(ch)
		}
	}
	return ch, strings.Join(parts, ""), cancel
}

// close ends every page and refuses new ones: a stopping server waits on no stream.
func (l *live) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	for ch := range l.pages {
		delete(l.pages, ch)
		close(ch)
	}
}

// suites are the out-of-band swaps of the status of the suites of files, in the
// navigation and in the panel, each suite once, in the order of files. Called
// with mu held.
func (l *live) suites(files []string) []string {
	var parts []string
	seen := map[string]bool{}
	now := l.now()
	for _, f := range files {
		dir := filepath.Dir(f)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		states := l.suiteStates(dir)
		parts = append(parts, suiteHTML(dir, states, now), suiteDetailHTML(dir, states, now, true))
	}
	return parts
}

// suiteStates are the states of the files of the suite in dir that have one.
// Called with mu held.
func (l *live) suiteStates(dir string) []fileState {
	var states []fileState
	for g, st := range l.files {
		if filepath.Dir(g) == dir {
			states = append(states, st)
		}
	}
	return states
}

// suite is the state of the suite in dir for its panel, rendered in place (no
// out-of-band swap): its status and the result slot of each of files. The live
// progress keeps them up to date from then on.
func (l *live) suite(dir string, files []string) (string, map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	slots := make(map[string]string, len(files))
	for _, f := range files {
		slots[f] = slotSpan(f, l.files[f], false)
	}
	return suiteDetailHTML(dir, l.suiteStates(dir), l.now(), false), slots
}

// totalHTML is the out-of-band swap of the count of the file runs left in every
// run: running and queued; empty when no run goes. Called with mu held.
func (l *live) totalHTML() string {
	var queued, running int
	for _, st := range l.files {
		switch st.phase {
		case phaseQueued:
			queued++
		case phaseRunning:
			running++
		}
	}
	if queued+running == 0 {
		return fmt.Sprintf(`<div id="%s" class="live-total" hx-swap-oob="true"></div>`+"\n", templates.TotalID)
	}
	return fmt.Sprintf(`<div id="%s" class="live-total" title="test files left in the runs that go" hx-swap-oob="true">`+
		`%s<span><b>%d</b> left</span><span>%d running</span><span>%d queued</span></div>`+"\n",
		templates.TotalID, shell.IconHTML("loader-circle", false, "spin"), queued+running, running, queued)
}

// send hands parts to every page as one message; a page whose buffer is full is
// cut off rather than holding the run up. Called with mu held.
func (l *live) send(parts []string) {
	if len(parts) == 0 {
		return
	}
	msg := strings.Join(parts, "")
	for ch := range l.pages {
		select {
		case ch <- msg:
		default:
			delete(l.pages, ch)
			close(ch)
		}
	}
}

// slotHTML is the out-of-band swap of the result slot of file in state st; the
// zero state is an empty slot (hidden by CSS).
func slotHTML(file string, st fileState) string {
	return slotSpan(file, st, true)
}

// slotSpan is the result slot of file in state st, an out-of-band swap if oob.
func slotSpan(file string, st fileState, oob bool) string {
	id := templates.ResultID(file)
	var cls, title, body string
	switch st.phase {
	case phaseQueued:
		cls, title = " is-queued", "queued"
		body = shell.IconHTML("circle-dashed", false, "")
	case phaseRunning:
		cls, title = " is-running", "running"
		body = shell.IconHTML("loader-circle", false, "spin")
	case phaseDone:
		o := st.outcome
		cls, title = " is-fail", fmt.Sprintf("%dms", o.TimeMS)
		if o.OK {
			cls = " is-ok"
		}
		body = shell.StatusIcon(o.OK) + `<span class="fr-time">` + title + `</span>`
		if o.Counted {
			title = fmt.Sprintf("asserts %d/%d · requests %d · %dms", o.AssertsOK, o.AssertsTotal, o.Requests, o.TimeMS)
			body += fmt.Sprintf(`<span class="fr-asserts">%d/%d</span>`, o.AssertsOK, o.AssertsTotal)
		}
	default:
		return fmt.Sprintf(`<span id="%s" class="file-result"%s></span>`+"\n", id, oobAttr(oob))
	}
	return fmt.Sprintf(`<span id="%s" class="file-result%s" title="%s"%s>%s</span>`+"\n",
		id, cls, title, oobAttr(oob), body)
}

// oobAttr is the attribute that makes an element an out-of-band swap, if oob.
func oobAttr(oob bool) string {
	if oob {
		return ` hx-swap-oob="true"`
	}
	return ""
}

// statusHTML is the out-of-band swap of the run status of service for its latest
// run r; nil (no run yet) is an empty status.
func statusHTML(service string, r *liveRun) string {
	id := templates.LiveID(service)
	if r == nil {
		return fmt.Sprintf(`<span id="%s" class="svc-live" hx-swap-oob="true"></span>`+"\n", id)
	}
	var cls, title, body string
	passed := r.finished - r.failed
	switch {
	case !r.over:
		cls = "is-running"
		title = fmt.Sprintf("run in progress: %d of %d file runs done, %d failed", r.finished, r.total, r.failed)
		body = shell.IconHTML("loader-circle", false, "spin") + fmt.Sprintf("<span>%d/%d</span>", r.finished, r.total)
		if r.failed > 0 {
			body += `<span class="svc-live-fail">` + shell.StatusIcon(false) + fmt.Sprintf("<span>%d</span></span>", r.failed)
		}
	case r.aborted:
		cls = "is-aborted"
		title = fmt.Sprintf("last run aborted after %d of %d file runs", r.finished, r.total)
		body = shell.IconHTML("circle-x", false, "") + fmt.Sprintf("<span>aborted %d/%d</span>", r.finished, r.total)
	default:
		took := runTime(r.ended.Sub(r.started))
		cls = "is-ok"
		if r.failed > 0 {
			cls = "is-fail"
		}
		title = fmt.Sprintf("last run: %d of %d file runs passed in %s", passed, r.total, took)
		body = shell.StatusIcon(r.failed == 0) + fmt.Sprintf("<span>%d/%d</span><span>%s</span>", passed, r.total, took)
	}
	return fmt.Sprintf(`<span id="%s" class="svc-live %s" title="%s" hx-swap-oob="true">%s</span>`+"\n",
		id, cls, title, body)
}

// suiteCount is how the files of a suite that have a state stand.
type suiteCount struct {
	n, queued, running, done, failed int
	last                             time.Time // when the last done file ended
}

// countSuite counts states, the states of the files of a suite.
func countSuite(states []fileState) suiteCount {
	c := suiteCount{n: len(states)}
	for _, st := range states {
		switch st.phase {
		case phaseQueued:
			c.queued++
		case phaseRunning:
			c.running++
		case phaseDone:
			c.done++
			if !st.outcome.OK {
				c.failed++
			}
			if st.at.After(c.last) {
				c.last = st.at
			}
		}
	}
	return c
}

// suiteHTML is the out-of-band swap of the status of the suite in dir in the
// navigation, whose files have states (the files that have not run have none):
// running while a file is queued or running, then passed or failed and how long
// ago at now; no state is an empty status.
func suiteHTML(dir string, states []fileState, now time.Time) string {
	id := templates.SuiteLiveID(dir)
	c := countSuite(states)
	if c.n == 0 {
		return fmt.Sprintf(`<span id="%s" class="suite-live" hx-swap-oob="true"></span>`+"\n", id)
	}
	var cls, title, body string
	switch {
	case c.queued+c.running > 0:
		cls = "is-running"
		title = fmt.Sprintf("%d files: %d done, %d running, %d queued, %d failed",
			c.n, c.done, c.running, c.queued, c.failed)
		icon := shell.IconHTML("circle-dashed", false, "")
		if c.running > 0 {
			icon = shell.IconHTML("loader-circle", false, "spin")
		}
		body = `<span class="sl-pill">` + icon + fmt.Sprintf("<span>%d/%d</span></span>", c.done, c.n)
		if c.failed > 0 {
			cls += " has-fail"
		}
	default:
		cls = "is-ok"
		if c.failed > 0 {
			cls = "is-fail"
		}
		title = fmt.Sprintf("%d of %d files passed", c.n-c.failed, c.n)
		body = `<span class="sl-pill">` + shell.StatusIcon(c.failed == 0) +
			fmt.Sprintf("<span>%d/%d</span></span>", c.n-c.failed, c.n) + agoHTML(c.last, now)
	}
	return fmt.Sprintf(`<span id="%s" class="suite-live %s" title="%s" hx-swap-oob="true">%s</span>`+"\n",
		id, cls, title, body)
}

// suiteDetailHTML is the status of the suite in dir in its panel, an
// out-of-band swap if oob: a badge (queued, running, passed, failed or not run)
// with the counts of the files that have states and how long ago at now the
// last of them ended.
func suiteDetailHTML(dir string, states []fileState, now time.Time, oob bool) string {
	id := templates.SuiteDetailID(dir)
	c := countSuite(states)
	var cls, badge string
	switch {
	case c.n == 0:
		cls, badge = "is-idle", shell.IconHTML("circle-dashed", false, "")+"not run yet"
	case c.running > 0:
		cls, badge = "is-running", shell.IconHTML("loader-circle", false, "spin")+"running"
	case c.queued > 0:
		cls, badge = "is-running", shell.IconHTML("circle-dashed", false, "")+"queued"
	case c.failed > 0:
		cls, badge = "is-fail", shell.StatusIcon(false)+"failed"
	default:
		cls, badge = "is-ok", shell.StatusIcon(true)+"passed"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div id="%s" class="suite-status %s"%s><span class="ss-badge">%s</span>`, id, cls, oobAttr(oob), badge)
	if c.n > 0 {
		fmt.Fprintf(&b, `<span class="ss-stat is-ok">passed <b>%d</b></span>`, c.done-c.failed)
		fmt.Fprintf(&b, `<span class="ss-stat is-fail">failed <b>%d</b></span>`, c.failed)
		if left := c.queued + c.running; left > 0 {
			fmt.Fprintf(&b, `<span class="ss-stat">left <b>%d</b></span>`, left)
		} else {
			b.WriteString(agoHTML(c.last, now))
		}
	}
	b.WriteString("</div>\n")
	return b.String()
}

// agoHTML is how long ago at now t was, as a <time> hurl-nav.js keeps current;
// empty for the zero t.
func agoHTML(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	return fmt.Sprintf(`<time class="ago" datetime="%s" title="%s">%s</time>`,
		t.UTC().Format(time.RFC3339), t.Local().Format("2006-01-02 15:04:05"), ago(now.Sub(t)))
}

// ago is a time span, short, the way hurl-nav.js writes it: just now, 5m ago,
// 3h ago, 2d ago.
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
}

// runTime is the time of a run, short: 1.5s, 1m23s.
func runTime(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return d.Round(time.Second).String()
}
