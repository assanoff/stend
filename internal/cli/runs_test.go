package cli

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/assanoff/stend/internal/history"
)

// runsT0 is when the history of the runs tests begins: in the past, so
// that a run left running then has lost its process by now.
var runsT0 = time.Date(2025, 12, 19, 10, 0, 0, 0, time.UTC)

// runsBed is a history of the runs tests, on a clock the test moves: the
// project orders-api with a manifest and its stands, and users without one.
type runsBed struct {
	t      *testing.T
	s      *history.Store
	home   string
	now    time.Time // the clock of the store
	orders history.Project
	users  history.Project
}

// Stands of orders-api in the runs tests.
const (
	ordersStand = "stend-orders-api"   // the default stand
	ordersB     = "stend-orders-api_b" // the copy b
	ordersC     = "stend-orders-api_c" // the copy c
)

// newRunsBed returns a new runsBed whose clock is at runsT0.
func newRunsBed(t *testing.T) *runsBed {
	t.Helper()
	b := &runsBed{t: t, home: t.TempDir(), now: runsT0}
	s, err := history.Open(t.Context(), b.home,
		history.WithClock(func() time.Time { return b.now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	b.s = s
	ctx := t.Context()
	if b.orders, err = s.EnsureProject(ctx, "orders-api", "/src/orders-api",
		true); err != nil {
		t.Fatal(err)
	}
	if b.users, err = s.EnsureProject(ctx, "users", "/src/users",
		false); err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{ordersStand: "", ordersB: "b",
		ordersC: "c"} {
		if err := s.EnsureEnv(ctx, id, b.orders.ID, "/src/orders-api",
			name); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

// move moves the clock of the bed by d.
func (b *runsBed) move(d time.Duration) {
	b.now = b.now.Add(d)
}

// cli records a running run of stend suite of the project p on stand,
// the copy name, with the process pid.
func (b *runsBed) cli(p history.Project, stand, name string,
	pid int) history.Run {
	b.t.Helper()
	r, err := b.s.CreateRun(b.t.Context(), history.NewRun{ProjectID: p.ID,
		Dir: p.Dir, Stand: stand, Name: name, Trigger: history.TriggerCLI,
		Revision:     "0123456789abcdef0123456789abcdef01234567",
		StendVersion: "v1.2.3", PID: pid})
	if err != nil {
		b.t.Fatal(err)
	}
	return r
}

// queue records a queued rerun of the run of orders-api rerunOf on stand,
// the copy name.
func (b *runsBed) queue(stand, name, rerunOf string) history.Run {
	b.t.Helper()
	r, err := b.s.CreateRun(b.t.Context(), history.NewRun{
		ProjectID: b.orders.ID, Dir: b.orders.Dir, Stand: stand, Name: name,
		Trigger: history.TriggerRerun, RerunOf: rerunOf,
		StendVersion: "v1.2.3"})
	if err != nil {
		b.t.Fatal(err)
	}
	return r
}

// results records the results of the running run id, each "file variant
// ok", and sets its total to their number.
func (b *runsBed) results(id string, results ...history.Result) {
	b.t.Helper()
	ctx := b.t.Context()
	if _, err := b.s.SetTotal(ctx, id, len(results)); err != nil {
		b.t.Fatal(err)
	}
	for _, res := range results {
		if ok, err := b.s.AddResult(ctx, id, res); err != nil || !ok {
			b.t.Fatalf("AddResult(%s): %t, %v", id, ok, err)
		}
	}
}

// finish ends the running run id with status and the error msg.
func (b *runsBed) finish(id string, status history.Status, msg string) {
	b.t.Helper()
	ok, err := b.s.FinishRun(b.t.Context(), id, status, msg)
	if err != nil || !ok {
		b.t.Fatalf("FinishRun(%s, %s): %t, %v", id, status, ok, err)
	}
}

// testResult returns a result of file in variant: ok with 2 asserts in 10 ms,
// or failed with 1 of 3.
func testResult(file, variant string, ok bool) history.Result {
	if ok {
		return history.Result{File: file, Variant: variant, OK: true,
			TimeMS: 10, AssertsOK: 2, Asserts: 2}
	}
	return history.Result{File: file, Variant: variant, TimeMS: 20,
		AssertsOK: 1, Asserts: 3}
}

// at sets the clock of the bed to d after runsT0.
func (b *runsBed) at(d time.Duration) {
	b.now = runsT0.Add(d)
}

// fill records a run of every kind in b and returns their ids, by kind;
// the clock ends at 10:05:03 of runsT0.
func (b *runsBed) fill() map[string]string {
	b.t.Helper()
	ctx := b.t.Context()
	ids := map[string]string{}

	failed := b.cli(b.orders, ordersStand, "", 100).ID
	b.results(failed,
		testResult("tests/01.orders/01.create.hurl", "locale=en", true),
		testResult("tests/01.orders/02.bad.hurl", "locale=en", false),
		testResult("tests/01.orders/01.create.hurl", "locale=kk", true),
		testResult("tests/01.orders/02.bad.hurl", "locale=kk", false),
		testResult("tests/02.users/01.list.hurl", "", true))
	b.at(65 * time.Second)
	b.finish(failed, history.Failed, "")
	ids["failed"] = failed

	b.at(2 * time.Minute)
	passed := b.cli(b.users, "", "", 101).ID
	b.results(passed, testResult("tests/smoke/01.ping.hurl", "", true))
	b.at(2*time.Minute + 12*time.Second)
	b.finish(passed, history.Passed, "")
	ids["passed"] = passed

	b.at(3 * time.Minute)
	aborted := b.cli(b.orders, ordersB, "b", 102).ID
	b.finish(aborted, history.Aborted, "the stand stend-orders-api_b is "+
		"not up: stend up --name b starts it")
	ids["aborted"] = aborted

	b.at(4 * time.Minute)
	held := b.queue(ordersB, "b", failed).ID
	err := b.s.Hold(ctx, ordersB, b.now.Add(time.Hour), history.ByUser)
	if err != nil {
		b.t.Fatal(err)
	}
	ids["held"] = held

	b.at(5 * time.Minute)
	running := b.cli(b.orders, ordersStand, "", 103).ID
	b.results(running,
		testResult("tests/01.orders/01.create.hurl", "", true))
	ids["running"] = running

	b.at(5*time.Minute + time.Second)
	ids["queued"] = b.queue(ordersStand, "", "").ID

	b.at(5*time.Minute + 2*time.Second)
	canceled := b.queue(ordersB, "b", "").ID
	if _, err := b.s.RequestCancel(ctx, canceled); err != nil {
		b.t.Fatal(err)
	}
	ids["canceled"] = canceled

	b.at(5*time.Minute + 3*time.Second)
	canceling := b.queue(ordersC, "c", "").ID
	r, ok, err := b.s.Claim(ctx, 200)
	if err != nil || !ok || r.ID != canceling {
		b.t.Fatalf("Claim: %s, %t, %v; want %s", r.ID, ok, err, canceling)
	}
	if _, err := b.s.RequestCancel(ctx, canceling); err != nil {
		b.t.Fatal(err)
	}
	ids["canceling"] = canceling
	return ids
}

// list runs runs list with c on the history of b at now, in UTC, and
// returns its output.
func (b *runsBed) list(c runsListCmd, now time.Time) string {
	b.t.Helper()
	var out bytes.Buffer
	if err := c.run(b.t.Context(), b.s, &out, now); err != nil {
		b.t.Fatal(err)
	}
	return out.String()
}

// show runs runs show of id on the history of b at now, in UTC.
func (b *runsBed) show(id string, now time.Time) (string, error) {
	b.t.Helper()
	var out bytes.Buffer
	c := runsShowCmd{}
	c.Args.ID = id
	err := c.run(b.t.Context(), b.s, &out, now)
	return out.String(), err
}

// lines returns the lines of out, with the ids of ids, a kind to its run,
// written as <kind>, padded to the 16 characters of an id.
func lines(out string, ids map[string]string) string {
	for kind, id := range ids {
		out = strings.ReplaceAll(out, id, padID("<"+kind+">"))
	}
	return out
}

// named returns out with the ids of ids, a kind to its run, written as
// <kind>, and the home of b as HOME.
func (b *runsBed) named(out string, ids map[string]string) string {
	for kind, id := range ids {
		out = strings.ReplaceAll(out, id, "<"+kind+">")
	}
	return strings.ReplaceAll(out, b.home, "HOME")
}

// padID pads s to the length of an id.
func padID(s string) string {
	return s + strings.Repeat(" ", max(16-len(s), 0))
}

// wantWithin checks that every line of out is at most width wide.
func wantWithin(t *testing.T, out string, width int) {
	t.Helper()
	for line := range strings.Lines(out) {
		line = strings.TrimSuffix(line, "\n")
		if n := utf8.RuneCountInString(line); n > width {
			t.Errorf("a line of %d characters, more than %d:\n%s", n, width,
				line)
		}
	}
}

// TestRunsList: runs list prints the newest runs first in a table of 80
// columns: the copy with its project, the counts, start and duration of
// the runs that started, the waiting of a queued run on a held stand.
func TestRunsList(t *testing.T) {
	b := newRunsBed(t)
	ids := b.fill()
	now := b.now.Add(time.Minute)

	out := b.list(runsListCmd{Limit: 20}, now)

	want := `ID                PROJECT       STATUS     PASS  FAIL  STARTED       TIME
<canceling>       orders-api/c  canceling  0     0     Dec 19 10:05  1m00s
<canceled>        orders-api/b  canceled
<queued>          orders-api    queued
<running>         orders-api    running    1     0     Dec 19 10:05  1m03s
<held>            orders-api/b  waiting: held until Dec 19 11:04
<aborted>         orders-api/b  aborted    0     0     Dec 19 10:03  0s
<passed>          users         passed     1     0     Dec 19 10:02  12s
<failed>          orders-api    failed     3     2     Dec 19 10:00  1m05s
`
	if got := lines(out, ids); got != want {
		t.Errorf("runs list:\n%s\nwant:\n%s", got, want)
	}
	wantWithin(t, out, listWidth)
}

// TestRunsList_Filters: --project, --limit and --all select the runs.
func TestRunsList_Filters(t *testing.T) {
	b := newRunsBed(t)
	ids := b.fill()
	now := b.now.Add(time.Minute)
	for _, tt := range []struct {
		name string
		cmd  runsListCmd
		want []string
	}{
		{"project", runsListCmd{Project: "users", Limit: 20},
			[]string{"passed"}},
		{"limit", runsListCmd{Limit: 2},
			[]string{"canceling", "canceled"}},
		{"limit of a project", runsListCmd{Project: "orders-api", Limit: 3},
			[]string{"canceling", "canceled", "queued"}},
		{"all", runsListCmd{Limit: 1, All: true},
			[]string{"canceling", "canceled", "queued", "running", "held",
				"aborted", "passed", "failed"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out := b.list(tt.cmd, now)
			var got []string
			for line := range strings.Lines(lines(out, ids)) {
				kind, ok := strings.CutPrefix(strings.Fields(line)[0], "<")
				if ok {
					got = append(got, strings.TrimSuffix(kind, ">"))
				}
			}
			if strings.Join(got, " ") != strings.Join(tt.want, " ") {
				t.Errorf("runs %v, want %v:\n%s", got, tt.want, out)
			}
		})
	}
}

// TestRunsList_Empty: an empty history, and a project without runs, say
// so.
func TestRunsList_Empty(t *testing.T) {
	b := newRunsBed(t)
	if out := b.list(runsListCmd{Limit: 20}, b.now); out != "no runs\n" {
		t.Errorf("runs list of an empty history: %q", out)
	}
	b.fill()
	out := b.list(runsListCmd{Project: "nope", Limit: 20}, b.now)
	if out != "no runs of the project nope\n" {
		t.Errorf("runs list --project nope: %q", out)
	}
}

// TestRunsList_Width: a project name too long for 80 columns is cut, and
// the table keeps its columns.
func TestRunsList_Width(t *testing.T) {
	b := newRunsBed(t)
	long := strings.Repeat("customer-notifications-", 2) + "service"
	p, err := b.s.EnsureProject(t.Context(), long, "/src/"+long, true)
	if err != nil {
		t.Fatal(err)
	}
	id := b.cli(p, "stend-"+long+"_b", "b", 100).ID
	b.move(time.Hour + 2*time.Minute + 3*time.Second)
	b.finish(id, history.Interrupted, "")

	out := b.list(runsListCmd{Limit: 20}, b.now)

	want := `ID                PROJECT           STATUS       PASS  FAIL  STARTED       TIME
<run>             customer-notifi…  interrupted  0     0     Dec 19 10:00  1h02m
`
	if got := lines(out, map[string]string{"run": id}); got != want {
		t.Errorf("runs list:\n%s\nwant:\n%s", got, want)
	}
	wantWithin(t, out, listWidth)
}

// TestPrintTable: the columns are as wide as their widest cell, a short
// row runs on over the columns after it, and the column to fit is cut
// down to its head.
func TestPrintTable(t *testing.T) {
	rows := [][]string{
		{"A", "BB", "C"},
		{"aaaa", "b", "c"},
		{"a", "a long last cell"},
	}
	for _, tt := range []struct {
		width int
		want  string
	}{
		{80, "A     BB  C\naaaa  b   c\na     a long last cell\n"},
		{20, "A     BB  C\naaaa  b   c\na     a long last cell\n"},
		{10, "A     BB  C\naaaa  b   c\na     a long last cell\n"},
	} {
		var out bytes.Buffer
		printTable(&out, rows, 1, tt.width)
		if out.String() != tt.want {
			t.Errorf("width %d:\n%s\nwant:\n%s", tt.width, out.String(),
				tt.want)
		}
	}
	var out bytes.Buffer
	printTable(&out, [][]string{{"ID", "NAME", "X"}, {"1", "a-long-name",
		"y"}}, 1, 12)
	if want := "ID  NAME   X\n1   a-lo…  y\n"; out.String() != want {
		t.Errorf("cut:\n%s\nwant:\n%s", out.String(), want)
	}
}

// TestDuration: durations as runs list and show print them.
func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                                     "0s",
		-time.Second:                          "0s",
		400 * time.Millisecond:                "0s",
		59*time.Second + 600*time.Millisecond: "1m00s",
		65 * time.Second:                      "1m05s",
		59*time.Minute + 59*time.Second:       "59m59s",
		time.Hour + 2*time.Minute + 3*time.Second: "1h02m",
		50 * time.Hour: "50h00m",
	} {
		if got := duration(d); got != want {
			t.Errorf("duration(%v) = %s, want %s", d, got, want)
		}
	}
}

// TestRunsShow: runs show prints the inputs and state of a run, its
// results by suite with their variants, failed first, and the paths of
// the files its directory holds.
func TestRunsShow(t *testing.T) {
	b := newRunsBed(t)
	ids := b.fill()
	now := b.now.Add(time.Minute)
	dir := b.s.RunDir(ids["failed"])
	writeProject(t, dir, map[string]string{
		"report/index.html":   "<html></html>",
		"coverage/index.html": "<html></html>",
	})

	out, err := b.show(ids["failed"], now)
	if err != nil {
		t.Fatal(err)
	}

	want := `run        <failed>
project    orders-api
directory  /src/orders-api
stand      stend-orders-api
trigger    cli
revision   0123456789abcdef0123456789abcdef01234567
stend      v1.2.3
status     failed
files      3 passed, 2 failed of 5
created    2025-12-19 10:00:00
started    2025-12-19 10:00:00
finished   2025-12-19 10:01:05
duration   1m05s

01.orders
  FAIL  02.bad.hurl     [locale=en]  1/3 asserts  20 ms
  FAIL  02.bad.hurl     [locale=kk]  1/3 asserts  20 ms
  ok    01.create.hurl  [locale=en]  2/2 asserts  10 ms
  ok    01.create.hurl  [locale=kk]  2/2 asserts  10 ms
02.users
  ok  01.list.hurl  2/2 asserts  10 ms

report    HOME/runs/<failed>/report/index.html
coverage  HOME/runs/<failed>/coverage/index.html
`
	if got := b.named(out, ids); got != want {
		t.Errorf("runs show:\n%s\nwant:\n%s", got, want)
	}
}

// TestRunsShow_Kinds: runs show of a run of each other kind: without a
// manifest, its report may hold earlier runs; an aborted run, its error;
// a queued run on a held stand, who holds it; a running run, its pid and
// the cancel asked for.
func TestRunsShow_Kinds(t *testing.T) {
	b := newRunsBed(t)
	ids := b.fill()
	now := b.now.Add(time.Minute)
	writeProject(t, b.s.RunDir(ids["passed"]),
		map[string]string{"report/index.html": "<html></html>"})
	writeProject(t, b.s.RunDir(ids["canceling"]),
		map[string]string{"log.txt": "up\n"})
	for _, tt := range []struct {
		kind string
		want []string
	}{
		{"passed", []string{
			"stand      none: tested without .stend/stend.yaml\n",
			"status     passed\nfiles      1 passed, 0 failed of 1\n",
			"smoke\n  ok  01.ping.hurl  2/2 asserts  10 ms\n",
			"report  HOME/runs/<passed>/report/index.html\n" +
				"the report may hold earlier runs too: without " +
				".stend/stend.yaml hurl adds each run to the report/ of " +
				"the project\n",
		}},
		{"aborted", []string{
			"stand      stend-orders-api_b (the copy b)\n",
			"status     aborted\nfiles      0 passed, 0 failed of 0\n",
			"duration   0s\nerror      the stand stend-orders-api_b is " +
				"not up: stend up --name b starts it\n\nno results\n\n" +
				"no report, coverage report or log is kept for this run\n",
		}},
		{"held", []string{
			"trigger    rerun\nrerun of   <failed>\nrevision   unknown: " +
				"not in git\n",
			"status     queued, waiting: the stand is held until " +
				"2025-12-19 11:04:00 by a person\ncreated    " +
				"2025-12-19 10:04:00\n\nno results\n\nno files yet: the " +
				"report and the coverage report are kept when the run ends\n",
		}},
		{"running", []string{
			"status     running (pid 103)\nfiles      1 passed, 0 failed " +
				"of 1\n",
			"started    2025-12-19 10:05:00\nduration   1m03s\n",
		}},
		{"canceling", []string{
			"status     running (pid 200), cancel requested\n",
			"no results\n\nlog  HOME/runs/<canceling>/log.txt\n",
		}},
		{"canceled", []string{
			"status     canceled\ncreated    2025-12-19 10:05:02\n" +
				"finished   2025-12-19 10:05:02\n\nno results\n\nno " +
				"report, coverage report or log is kept for this run\n",
		}},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			out, err := b.show(ids[tt.kind], now)
			if err != nil {
				t.Fatal(err)
			}
			got := b.named(out, ids)
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("runs show has no\n%s\nin:\n%s", w, got)
				}
			}
		})
	}
}

// TestRunsShow_Prefix: a run is shown by the start of its id, in either
// case; a start of no run, or of several, is an error that says so.
func TestRunsShow_Prefix(t *testing.T) {
	b := newRunsBed(t)
	// 33 runs give two whose ids start with the same of 32 letters
	first := map[byte]string{}
	var a, c string
	for range 33 {
		id := b.cli(b.users, "", "", 100).ID
		b.finish(id, history.Passed, "")
		if prev, ok := first[id[0]]; ok {
			a, c = prev, id
			break
		}
		first[id[0]] = id
	}
	if a == "" {
		t.Fatal("no two ids with the same first letter")
	}

	out, err := b.show(strings.ToLower(a[:len(commonPrefix(a, c))+1]), b.now)
	if err != nil || !strings.HasPrefix(out, "run        "+a+"\n") {
		t.Errorf("runs show of a prefix of %s: %v\n%s", a, err, out)
	}

	shared := commonPrefix(a, c)
	_, err = b.show(shared, b.now)
	if !errors.Is(err, history.ErrInvalid) ||
		!strings.Contains(err.Error(), shared+" is the start of the ids of "+
			"2 runs: ") || !strings.Contains(err.Error(), a) ||
		!strings.Contains(err.Error(), c) {
		t.Errorf("runs show of %s, the start of %s and %s: %v", shared, a, c,
			err)
	}

	_, err = b.show("NOSUCHRUN", b.now)
	if !errors.Is(err, history.ErrNotFound) ||
		err.Error() != "no run NOSUCHRUN" {
		t.Errorf("runs show of an unknown run: %v", err)
	}
}

// stderrOf returns what the stend of r printed on stderr, without the
// warning of a test binary built for coverage, which runs with no
// GOCOVERDIR.
func stderrOf(r result) string {
	return strings.ReplaceAll(r.stderr, "warning: GOCOVERDIR not set, no "+
		"coverage data emitted\n", "")
}

// commonPrefix returns the start a and b share.
func commonPrefix(a, b string) string {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return a[:n]
}

// TestRuns_Execute: runs list and runs show through stend itself, on a
// history of STEND_HOME: a run left running by a process that went away
// shows interrupted; an unknown id and bad arguments are errors.
func TestRuns_Execute(t *testing.T) {
	b := newRunsBed(t)
	failed := b.cli(b.orders, ordersStand, "", 100).ID
	b.results(failed, testResult("tests/01.orders/01.create.hurl", "", false))
	b.move(3 * time.Second)
	b.finish(failed, history.Failed, "")
	b.move(time.Second)
	stale := b.cli(b.users, "", "", 101).ID
	if err := b.s.Close(); err != nil {
		t.Fatal(err)
	}
	env := []string{"STEND_HOME=" + b.home, "TZ=UTC"}
	dir := t.TempDir()

	r := runStend(t, dir, env, "runs", "list")
	want := lines(`ID                PROJECT     STATUS       PASS  FAIL  STARTED       TIME
<stale>           users       interrupted  0     0     Dec 19 10:00  0s
<failed>          orders-api  failed       0     1     Dec 19 10:00  3s
`, nil)
	got := lines(r.stdout, map[string]string{"stale": stale,
		"failed": failed})
	if r.code != 0 || got != want || stderrOf(r) != "" {
		t.Errorf("runs list: exit %d\nstdout:\n%s\nwant:\n%s\nstderr:\n%s",
			r.code, got, want, r.stderr)
	}

	r = runStend(t, dir, env, "runs", "show", strings.ToLower(failed[:12]))
	if r.code != 0 || !strings.HasPrefix(r.stdout, "run        "+failed) ||
		!strings.Contains(r.stdout, "01.orders\n  FAIL  01.create.hurl") {
		t.Errorf("runs show: exit %d\nstdout:\n%s\nstderr:\n%s", r.code,
			r.stdout, r.stderr)
	}

	for _, tt := range []struct {
		args []string
		err  string
	}{
		{[]string{"runs", "show", "NOSUCHRUN"}, "no run NOSUCHRUN\n"},
		{[]string{"runs", "show"}, "the required argument `id` was not " +
			"provided\n"},
		{[]string{"runs", "show", failed, "x"},
			"runs show: too many arguments: x\n"},
		{[]string{"runs", "list", "x"}, "runs list: too many arguments: x\n"},
		{[]string{"runs", "list", "--limit", "0"},
			"--limit 0: want 1 or more, or --all for every run\n"},
	} {
		r := runStend(t, dir, env, tt.args...)
		if r.code != 1 || r.stdout != "" || stderrOf(r) != tt.err {
			t.Errorf("%v: exit %d, want 1 and %q\nstdout:\n%s\nstderr:\n%s",
				tt.args, r.code, tt.err, r.stdout, r.stderr)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 0 {
		t.Errorf("runs wrote into the working directory: %v, %v", entries,
			err)
	}
}
