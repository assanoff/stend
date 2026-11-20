package hurl

import (
	"fmt"
	"strings"
	"testing"
	"time"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/plugins/hurl/templates"
)

const (
	fileA = "/w/svc/tests/01.s/01.a.hurl"
	fileB = "/w/svc/tests/01.s/02.b.hurl"
)

// nav is the navigation of the tests: service svc with files a and b.
var nav = []navService{{name: "svc", files: []string{fileA, fileB}}}

// newTestLive is a live whose clock stands still at t0, then moves by step.
func newTestLive(step time.Duration) *live {
	l := newLive()
	t0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	calls := 0
	l.now = func() time.Time {
		calls++
		return t0.Add(time.Duration(calls-1) * step)
	}
	return l
}

// next returns the message waiting for the page: every change is sent while it is made.
func next(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case m, ok := <-ch:
		if !ok {
			t.Fatal("the page is cut off")
		}
		return m
	default:
		t.Fatal("no message for the page")
		return ""
	}
}

// slot returns the out-of-band swap of the result slot of file in msg.
func slot(t *testing.T, msg, file string) string {
	t.Helper()
	open := fmt.Sprintf(`<span id="%s"`, templates.ResultID(file))
	i := strings.Index(msg, open)
	if i < 0 {
		t.Fatalf("no slot of %s in %s", file, msg)
	}
	j := strings.Index(msg[i:], "</span>\n")
	if j < 0 {
		t.Fatalf("slot of %s is not closed in %s", file, msg)
	}
	return msg[i : i+j+len("</span>")]
}

// status returns the out-of-band swap of the run status of service in msg.
func status(t *testing.T, msg, service string) string {
	t.Helper()
	open := fmt.Sprintf(`<span id="%s"`, templates.LiveID(service))
	i := strings.Index(msg, open)
	if i < 0 {
		t.Fatalf("no status of %s in %s", service, msg)
	}
	j := strings.Index(msg[i:], "</span>\n")
	if j < 0 {
		t.Fatalf("status of %s is not closed in %s", service, msg)
	}
	return msg[i : i+j+len("</span>")]
}

// assertHas fails unless s has every one of want.
func assertHas(t *testing.T, what, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("%s = %s\nwant %q in it", what, s, w)
		}
	}
}

var (
	passed = hurlcore.Outcome{OK: true, TimeMS: 13, AssertsOK: 65, AssertsTotal: 65, Requests: 5, Counted: true}
	failed = hurlcore.Outcome{OK: false, TimeMS: 829, AssertsOK: 95, AssertsTotal: 104, Requests: 9, Counted: true}
)

// TestLiveSnapshot: a page that opens gets the state of every file of its
// navigation and of every service, empty for what has not run, so a reload or
// a restarted stend leaves no stale result behind.
func TestLiveSnapshot(t *testing.T) {
	l := newTestLive(0)

	_, snap, cancel := l.subscribe(nav)
	cancel()

	assertHas(t, "slot a before a run", slot(t, snap, fileA), `class="file-result"`, `hx-swap-oob="true"></span>`)
	assertHas(t, "status before a run", status(t, snap, "svc"), `class="svc-live"`, `hx-swap-oob="true"></span>`)

	l.start("svc", "r1", []string{fileA, fileB}, 2)
	l.done("svc", "r1", fileA, passed)
	_, snap, cancel = l.subscribe(nav)
	cancel()

	assertHas(t, "slot a after its run", slot(t, snap, fileA), "is-ok", "13ms", "65/65")
	assertHas(t, "slot b of the run", slot(t, snap, fileB), "is-queued")
	assertHas(t, "status of the run", status(t, snap, "svc"), "is-running", "1/2")
}

// TestLiveRun: the page sees a run as it goes: the files of the run are queued,
// the running one spins, a finished one shows its time and asserts, and the
// service counts the file runs.
func TestLiveRun(t *testing.T) {
	l := newTestLive(83 * time.Second)
	ch, _, cancel := l.subscribe(nav)
	defer cancel()

	l.start("svc", "r1", []string{fileA, fileB}, 2)
	msg := next(t, ch)
	assertHas(t, "status at the start", status(t, msg, "svc"), "is-running", "0/2")
	assertHas(t, "slot a at the start", slot(t, msg, fileA), "is-queued")
	assertHas(t, "slot b at the start", slot(t, msg, fileB), "is-queued")

	l.running("svc", "r1", fileA)
	assertHas(t, "slot a running", slot(t, next(t, ch), fileA), "is-running")

	l.done("svc", "r1", fileA, passed)
	msg = next(t, ch)
	assertHas(t, "slot a passed", slot(t, msg, fileA), "is-ok", `"fr-time">13ms<`, `"fr-asserts">65/65<`,
		`title="asserts 65/65 · requests 5 · 13ms"`)
	assertHas(t, "status after a", status(t, msg, "svc"), "1/2")

	l.running("svc", "r1", fileB)
	next(t, ch)
	l.done("svc", "r1", fileB, failed)
	msg = next(t, ch)
	assertHas(t, "slot b failed", slot(t, msg, fileB), "is-fail", "829ms", "95/104")
	assertHas(t, "status after b", status(t, msg, "svc"), "2/2", `<span class="svc-live-fail">`, "<span>1</span>",
		`title="run in progress: 2 of 2 file runs done, 1 failed"`)

	l.end("svc", "r1", false)
	assertHas(t, "status at the end", status(t, next(t, ch), "svc"), "is-fail", "1/2", "1m23s",
		`title="last run: 1 of 2 file runs passed in 1m23s"`)
}

// TestLiveRunPassed: a run with no failure ends green.
func TestLiveRunPassed(t *testing.T) {
	l := newTestLive(1500 * time.Millisecond)
	ch, _, cancel := l.subscribe(nav)
	defer cancel()

	l.start("svc", "r1", []string{fileA}, 1)
	next(t, ch)
	l.done("svc", "r1", fileA, passed)
	next(t, ch)
	l.end("svc", "r1", false)

	assertHas(t, "status at the end", status(t, next(t, ch), "svc"), "is-ok", "1/1", "1.5s")
}

// TestLiveRunUncounted: a file run without a report shows its result and time,
// no asserts.
func TestLiveRunUncounted(t *testing.T) {
	l := newTestLive(0)
	ch, _, cancel := l.subscribe(nav)
	defer cancel()
	l.start("svc", "r1", []string{fileA}, 1)
	next(t, ch)

	l.done("svc", "r1", fileA, hurlcore.Outcome{OK: true, TimeMS: 40})

	got := slot(t, next(t, ch), fileA)
	assertHas(t, "slot a", got, "is-ok", "40ms", `title="40ms"`)
	if strings.Contains(got, "fr-asserts") {
		t.Errorf("slot a = %s: asserts of a run without a report", got)
	}
}

// TestLiveAbort: an aborted run keeps the files it finished and clears the ones
// it never got to, so no file stays queued or running forever.
func TestLiveAbort(t *testing.T) {
	l := newTestLive(0)
	ch, _, cancel := l.subscribe(nav)
	defer cancel()
	l.start("svc", "r1", []string{fileA, fileB}, 2)
	next(t, ch)
	l.done("svc", "r1", fileA, passed)
	next(t, ch)
	l.running("svc", "r1", fileB)
	next(t, ch)

	l.end("svc", "r1", true)

	msg := next(t, ch)
	assertHas(t, "status", status(t, msg, "svc"), "is-aborted", "aborted 1/2")
	assertHas(t, "slot b", slot(t, msg, fileB), `class="file-result"`, `hx-swap-oob="true"></span>`)
	if strings.Contains(msg, templates.ResultID(fileA)) {
		t.Errorf("message %s: the finished file a is cleared", msg)
	}
}

// TestLiveNewerRun: a run started over another one of the same service takes
// the status; the older one still updates the files it runs.
func TestLiveNewerRun(t *testing.T) {
	l := newTestLive(0)
	ch, _, cancel := l.subscribe(nav)
	defer cancel()
	l.start("svc", "r1", []string{fileA, fileB}, 2)
	next(t, ch)
	l.start("svc", "r2", []string{fileA}, 1)
	next(t, ch)

	l.done("svc", "r1", fileB, passed)

	msg := next(t, ch)
	assertHas(t, "slot b", slot(t, msg, fileB), "is-ok")
	if strings.Contains(msg, templates.LiveID("svc")) {
		t.Errorf("message %s: the older run changes the status", msg)
	}
	l.end("svc", "r1", true)
	if len(ch) != 0 {
		t.Errorf("message %s: the end of the older run changes the page", <-ch)
	}
}

// TestLiveSlowPage: a page that does not keep up is cut off instead of holding
// the runs up; it reconnects and gets the state anew.
func TestLiveSlowPage(t *testing.T) {
	l := newTestLive(0)
	ch, _, cancel := l.subscribe(nav)
	defer cancel()

	for range liveBuffer + 1 {
		l.running("svc", "r1", fileA)
	}

	n := 0
	for range ch {
		n++
	}
	if n != liveBuffer {
		t.Errorf("the page got %d messages before it was cut off, want %d", n, liveBuffer)
	}
}

// TestLiveClose: closing ends every page, and a page that comes after has
// nothing to wait for, so a stopping server does not wait on them.
func TestLiveClose(t *testing.T) {
	l := newTestLive(0)
	ch, _, cancel := l.subscribe(nav)
	defer cancel()

	l.close()

	if _, ok := <-ch; ok {
		t.Error("an open page is not ended")
	}
	late, _, lateCancel := l.subscribe(nav)
	defer lateCancel()
	if _, ok := <-late; ok {
		t.Error("a page that comes after the close is not ended")
	}
}

// fileC is a file of another suite of svc.
const fileC = "/w/svc/tests/02.t/01.c.hurl"

// suiteStatus returns the out-of-band swap of the status of the suite in dir in msg.
func suiteStatus(t *testing.T, msg, dir string) string {
	t.Helper()
	open := fmt.Sprintf(`<span id="%s"`, templates.SuiteLiveID(dir))
	i := strings.Index(msg, open)
	if i < 0 {
		t.Fatalf("no status of suite %s in %s", dir, msg)
	}
	j := strings.Index(msg[i:], "</span>\n")
	if j < 0 {
		t.Fatalf("status of suite %s is not closed in %s", dir, msg)
	}
	return msg[i : i+j+len("</span>")]
}

// TestLiveSuiteStatus: a suite shows how its files go, so a collapsed suite tells
// the run too: queued, running, then passed or failed; a change of a file touches
// its own suite only.
func TestLiveSuiteStatus(t *testing.T) {
	const s1, s2 = "/w/svc/tests/01.s", "/w/svc/tests/02.t"
	l := newTestLive(0)
	ch, snap, cancel := l.subscribe([]navService{{name: "svc", files: []string{fileA, fileB, fileC}}})
	defer cancel()
	assertHas(t, "suite before a run", suiteStatus(t, snap, s1), `class="suite-live" hx-swap-oob="true"></span>`)

	l.start("svc", "r1", []string{fileA, fileB}, 2)
	msg := next(t, ch)
	got := suiteStatus(t, msg, s1)
	assertHas(t, "suite at the start", got, "is-running", "0/2")
	if strings.Contains(got, "spin") {
		t.Errorf("suite at the start = %s: spins while its files only wait", got)
	}
	if strings.Contains(msg, templates.SuiteLiveID(s2)) {
		t.Errorf("start of 01.s touches 02.t: %s", msg)
	}

	l.running("svc", "r1", fileA)
	assertHas(t, "suite with a running file", suiteStatus(t, next(t, ch), s1), "is-running", "0/2", "spin")

	l.done("svc", "r1", fileA, passed)
	assertHas(t, "suite after a", suiteStatus(t, next(t, ch), s1), "is-running", "1/2",
		`title="2 files: 1 done, 0 running, 1 queued, 0 failed"`)

	l.done("svc", "r1", fileB, failed)
	assertHas(t, "suite after b", suiteStatus(t, next(t, ch), s1), "is-fail", "1/2",
		`title="1 of 2 files passed"`)

	_, snap, cancel2 := l.subscribe([]navService{{name: "svc", files: []string{fileA, fileB, fileC}}})
	cancel2()
	assertHas(t, "suite in the state", suiteStatus(t, snap, s1), "is-fail", "1/2")
	assertHas(t, "other suite in the state", suiteStatus(t, snap, s2), `class="suite-live" hx-swap-oob="true"></span>`)
}

// TestLiveSuitePassed: a suite whose files all passed is green.
func TestLiveSuitePassed(t *testing.T) {
	l := newTestLive(0)
	ch, _, cancel := l.subscribe(nav)
	defer cancel()
	l.start("svc", "r1", []string{fileA, fileB}, 2)
	next(t, ch)
	l.done("svc", "r1", fileA, passed)
	next(t, ch)

	l.done("svc", "r1", fileB, passed)

	assertHas(t, "suite", suiteStatus(t, next(t, ch), "/w/svc/tests/01.s"), "is-ok", "2/2")
}
