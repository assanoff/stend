package server

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/history"
)

// wait bounds every wait of the tests of the live events.
const wait = 5 * time.Second

// testClock is a clock the tests move.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// move moves the clock by d.
func (c *testClock) move(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// hubBed is a hub that polls every millisecond the history of a test
// clock, with the project orders.
type hubBed struct {
	t      *testing.T
	h      *hub
	store  *history.Store
	clock  *testClock
	orders history.Project
}

// newHubBed returns a new hubBed; its hub is closed at the end of the
// test.
func newHubBed(t *testing.T) *hubBed {
	t.Helper()
	clock := &testClock{t: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	store, err := history.Open(t.Context(), t.TempDir(),
		history.WithClock(clock.now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	orders, err := store.EnsureProject(t.Context(), "orders", "/src/orders",
		true)
	if err != nil {
		t.Fatal(err)
	}
	h := newHub(store, quiet, func(ctx context.Context) error {
		_, err := store.InterruptStale(ctx)
		return err
	})
	// A test reads between its writes: a large buffer keeps its stream
	// from being cut off meanwhile.
	h.every, h.sweepEvery, h.buffer = time.Millisecond, time.Hour, 10000
	t.Cleanup(h.close)
	return &hubBed{t: t, h: h, store: store, clock: clock, orders: orders}
}

// subscribe subscribes to the hub; the subscription ends with the test.
func (b *hubBed) subscribe() <-chan batch {
	b.t.Helper()
	ch, cancel, err := b.h.subscribe(b.t.Context())
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(cancel)
	return ch
}

// cli records a running run of stend suite without a stand: a project
// without a manifest, whose runs never wait for each other.
func (b *hubBed) cli() history.Run {
	b.t.Helper()
	r, err := b.store.CreateRun(b.t.Context(), history.NewRun{
		ProjectID: b.orders.ID, Dir: "/src/orders",
		Trigger: history.TriggerCLI, PID: 4242})
	if err != nil {
		b.t.Fatal(err)
	}
	return r
}

// next returns the next batch of ch that is not empty.
func next(t *testing.T, ch <-chan batch) batch {
	t.Helper()
	timeout := time.After(wait)
	for {
		select {
		case b, ok := <-ch:
			if !ok {
				t.Fatal("the stream was cut off")
			}
			if len(b.runs)+len(b.envs) > 0 {
				return b
			}
		case <-timeout:
			t.Fatal("no batch")
		}
	}
}

// waitFor fails the test unless cond comes true in time.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain: %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// polling tells whether the hub has a poller running: one that was not
// stopped.
func polling(h *hub) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stop != nil
}

// waitPollerEnd waits for the pollers of h to end, which they must: no
// stream may subscribe meanwhile.
func waitPollerEnd(t *testing.T, h *hub) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		h.polls.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(wait):
		t.Fatal("the poller goes on")
	}
}

// TestHub_RunChanges: every change of a run comes out once, in order, the
// second of two writes in one millisecond too; an environment that
// changes comes out as well.
func TestHub_RunChanges(t *testing.T) {
	b := newHubBed(t)
	ch := b.subscribe()
	ctx := t.Context()

	type step struct {
		what  string
		write func(id string) (bool, error)
		check func(r history.Run) bool
	}
	r := b.cli()
	steps := []step{
		{"total", func(id string) (bool, error) {
			return b.store.SetTotal(ctx, id, 2)
		}, func(r history.Run) bool { return r.Total == 2 && r.Passed == 0 }},
		// In the same millisecond as the total.
		{"a result that passed", func(id string) (bool, error) {
			return b.store.AddResult(ctx, id, history.Result{
				File: "tests/orders/list.hurl", OK: true})
		}, func(r history.Run) bool { return r.Passed == 1 }},
		{"a result that failed", func(id string) (bool, error) {
			b.clock.move(time.Millisecond)
			return b.store.AddResult(ctx, id, history.Result{
				File: "tests/orders/create.hurl"})
		}, func(r history.Run) bool { return r.Passed == 1 && r.Failed == 1 }},
		{"the end", func(id string) (bool, error) {
			b.clock.move(time.Second)
			return b.store.FinishRun(ctx, id, history.Failed, "")
		}, func(r history.Run) bool { return r.Status == history.Failed }},
	}
	got := next(t, ch)
	if len(got.runs) != 1 || got.runs[0].ID != r.ID ||
		got.runs[0].Status != history.Running {
		t.Fatalf("the new run: %+v", got)
	}
	for _, s := range steps {
		if ok, err := s.write(r.ID); err != nil || !ok {
			t.Fatalf("%s: %t, %v", s.what, ok, err)
		}
		got := next(t, ch)
		if len(got.runs) != 1 || got.runs[0].ID != r.ID ||
			!s.check(got.runs[0]) || len(got.envs) != 0 {
			t.Fatalf("%s: %+v", s.what, got)
		}
	}

	err := b.store.EnsureEnv(ctx, "stend-orders", b.orders.ID, "/src/orders",
		"")
	if err != nil {
		t.Fatal(err)
	}
	got = next(t, ch)
	if len(got.envs) != 1 || len(got.runs) != 0 ||
		!got.envs[0].Hold.Until.IsZero() {
		t.Fatalf("the environment: %+v", got)
	}
	// In the same millisecond as the environment.
	until := b.clock.now().Add(time.Hour)
	if err := b.store.Hold(ctx, "stend-orders", until,
		history.ByUser); err != nil {
		t.Fatal(err)
	}
	got = next(t, ch)
	if len(got.envs) != 1 || !got.envs[0].Hold.Until.Equal(until) {
		t.Errorf("the hold: %+v", got)
	}

	// Nothing comes out again.
	for range 20 {
		select {
		case got := <-ch:
			if len(got.runs)+len(got.envs) > 0 {
				t.Fatalf("a repeat: %+v", got)
			}
		case <-time.After(wait):
			t.Fatal("no poll")
		}
	}
}

// TestHub_Subscribers: two streams get the same batches; the poller stops
// with the last one and starts again, from the latest writes, with the
// next.
func TestHub_Subscribers(t *testing.T) {
	b := newHubBed(t)
	ch1, cancel1, err := b.h.subscribe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ch2, cancel2, err := b.h.subscribe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r := b.cli()
	for i, ch := range []<-chan batch{ch1, ch2} {
		if got := next(t, ch); len(got.runs) != 1 || got.runs[0].ID != r.ID {
			t.Errorf("stream %d: %+v", i+1, got)
		}
	}

	cancel1()
	for range ch1 { // the batches it had yet to read, then its end
	}
	b.clock.move(time.Millisecond)
	r2 := b.cli()
	if got := next(t, ch2); got.runs[0].ID != r2.ID {
		t.Errorf("the stream left: %+v", got)
	}
	if !polling(b.h) {
		t.Error("the poller stopped with a stream left")
	}

	cancel2()
	if polling(b.h) {
		t.Error("the poller goes on without a stream")
	}
	waitPollerEnd(t, b.h)
	cancel2() // twice: nothing more

	// Written while nobody listens: only the rows of the latest
	// millisecond come again.
	b.clock.move(time.Millisecond)
	b.cli()
	b.clock.move(time.Millisecond)
	r4 := b.cli()
	ch3 := b.subscribe()
	if got := next(t, ch3); len(got.runs) != 1 || got.runs[0].ID != r4.ID {
		t.Errorf("after the restart: %+v, want only %s", got, r4.ID)
	}
	b.clock.move(time.Millisecond)
	r5 := b.cli()
	if got := next(t, ch3); len(got.runs) != 1 || got.runs[0].ID != r5.ID {
		t.Errorf("after the restart: %+v, want %s", got, r5.ID)
	}
}

// TestHub_Slow: a stream that does not read is cut off once its buffer is
// full; the others go on.
func TestHub_Slow(t *testing.T) {
	b := newHubBed(t)
	b.h.buffer = 2
	slow := b.subscribe()
	// The fast stream reads every batch as it comes.
	fast := make(chan batch, 100)
	in := b.subscribe()
	go func() {
		defer close(fast)
		for got := range in {
			fast <- got
		}
	}()
	r := b.cli()
	if got := next(t, fast); got.runs[0].ID != r.ID {
		t.Fatalf("fast: %+v", got)
	}
	waitFor(t, "the slow stream to be cut off", func() bool {
		b.h.mu.Lock()
		defer b.h.mu.Unlock()
		return len(b.h.subs) == 1
	})
	n := 0
	for range slow {
		n++
	}
	if n != b.h.buffer {
		t.Errorf("the slow stream got %d batches, want %d", n, b.h.buffer)
	}

	b.clock.move(time.Millisecond)
	r2 := b.cli()
	if got := next(t, fast); got.runs[0].ID != r2.ID {
		t.Errorf("fast after the slow one: %+v", got)
	}
	if !polling(b.h) {
		t.Error("the poller stopped with a stream left")
	}
}

// TestHub_Close: closing ends the streams and the poller and refuses new
// streams.
func TestHub_Close(t *testing.T) {
	b := newHubBed(t)
	ch := b.subscribe()
	b.h.close()
	for range ch {
	}
	if polling(b.h) {
		t.Error("the poller runs after close")
	}
	waitPollerEnd(t, b.h)
	if _, _, err := b.h.subscribe(t.Context()); err != errStopping {
		t.Errorf("subscribe after close: %v", err)
	}
	b.h.close()
}

// TestHub_Sweep: the poller marks a run whose process went away
// interrupted, and the change comes out.
func TestHub_Sweep(t *testing.T) {
	b := newHubBed(t)
	b.h.sweepEvery = 0
	ch := b.subscribe()
	r := b.cli()
	if got := next(t, ch); got.runs[0].Status != history.Running {
		t.Fatalf("the new run: %+v", got)
	}
	b.clock.move(history.StaleAfter + time.Millisecond)
	got := next(t, ch)
	if got.runs[0].ID != r.ID || got.runs[0].Status != history.Interrupted {
		t.Errorf("the stale run: %+v", got.runs[0])
	}
}

// syncBuffer is a buffer that a logger and a test use at once.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// TestHub_ReadErrors: while the history cannot be read, the error is
// logged once and the streams get nothing; once it can, the poll goes on
// from where it was, and the writes made meanwhile come out.
func TestHub_ReadErrors(t *testing.T) {
	b := newHubBed(t)
	var logs syncBuffer
	b.h.log = slog.New(slog.NewTextHandler(&logs, nil))
	var failing atomic.Bool
	failed := make(chan struct{})
	var once sync.Once
	read := b.h.read
	b.h.read = func(ctx context.Context,
		cur history.Cursor) (history.Changes, error) {
		if failing.Load() {
			once.Do(func() { close(failed) })
			return history.Changes{}, errors.New("disk I/O error")
		}
		return read(ctx, cur)
	}
	ch := b.subscribe()
	first := b.cli()
	if got := next(t, ch); got.runs[0].ID != first.ID {
		t.Fatalf("the first run: %+v", got)
	}

	failing.Store(true)
	// The poll reads and hands out in turn: once a read has failed, what
	// the reads before it found is already in ch.
	select {
	case <-failed:
	case <-t.Context().Done():
		t.Fatal("no read after the history began to fail")
	}
	for len(ch) > 0 {
		<-ch
	}
	b.clock.move(time.Second)
	meanwhile := b.cli()
	select {
	case got := <-ch:
		t.Errorf("a batch while the reads fail: %+v", got)
	case <-time.After(50 * time.Millisecond): // 50 polls
	}
	failing.Store(false)
	got := next(t, ch)
	if len(got.runs) != 1 || got.runs[0].ID != meanwhile.ID {
		t.Errorf("after the errors: %+v, want the run %s", got, meanwhile.ID)
	}
	n := strings.Count(logs.String(), "Failed to read the history")
	if n != 1 {
		t.Errorf("logged %d times, want once:\n%s", n, logs.String())
	}
}

// TestEvents_Ping: an idle stream sends a comment now and then, so that a
// connection that went away is noticed.
func TestEvents_Ping(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	s.hub.ping = 10 * time.Millisecond
	start(t, s)
	req, err := http.NewRequestWithContext(t.Context(), "GET",
		"http://"+s.Addr().String()+"/events?page=runs", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	timeout := time.After(wait)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("the stream ended")
			}
			if line == ": ping" {
				return
			}
		case <-timeout:
			t.Fatal("no ping")
		}
	}
}

// TestRepeats: the rows of the cursor's millisecond come out once, and
// again only when they changed.
func TestRepeats(t *testing.T) {
	t1 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Millisecond)
	a := history.Run{ID: "A", UpdatedAt: t1}
	bRun := history.Run{ID: "B", UpdatedAt: t2}
	e := history.Env{ID: "stend-orders", UpdatedAt: t2}
	ch := history.Changes{Runs: []history.Run{a, bRun},
		Envs: []history.Env{e}, Next: history.Cursor{Runs: t2, Envs: t2}}
	var p repeats
	if got := p.fresh(ch); len(got.runs) != 2 || len(got.envs) != 1 {
		t.Errorf("first: %+v", got)
	}
	again := history.Changes{Runs: []history.Run{bRun},
		Envs: []history.Env{e}, Next: ch.Next}
	if got := p.fresh(again); len(got.runs)+len(got.envs) != 0 {
		t.Errorf("the same rows again: %+v", got)
	}
	bRun.Passed = 1
	e.Hold.By = history.ByUser
	again = history.Changes{Runs: []history.Run{bRun},
		Envs: []history.Env{e}, Next: ch.Next}
	if got := p.fresh(again); len(got.runs) != 1 || got.runs[0].Passed != 1 ||
		len(got.envs) != 1 {
		t.Errorf("changed in the same millisecond: %+v", got)
	}
}

// events is an open stream of /events.
type events struct {
	t    *testing.T
	msgs chan string
	done chan struct{} // closed when the stream ends
}

// openEvents opens /events with query on the running server s and reads
// its messages (their data, lines joined) until the end of the test.
func openEvents(t *testing.T, s *Server, query string) *events {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, "GET",
		"http://"+s.Addr().String()+"/events"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK ||
		resp.Header.Get("Content-Type") != "text/event-stream" {
		_ = resp.Body.Close()
		t.Fatalf("GET /events%s: %s %s", query, resp.Status,
			resp.Header.Get("Content-Type"))
	}
	e := &events{t: t, msgs: make(chan string, 100),
		done: make(chan struct{})}
	go func() {
		defer close(e.done)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(nil, 4<<20)
		var data []string
		for sc.Scan() {
			switch line := sc.Text(); {
			case line == "":
				if data != nil {
					e.msgs <- strings.Join(data, "\n")
				}
				data = nil
			case strings.HasPrefix(line, "data: "):
				data = append(data, strings.TrimPrefix(line, "data: "))
			}
		}
	}()
	return e
}

// next returns the next message.
func (e *events) next() string {
	e.t.Helper()
	select {
	case m := <-e.msgs:
		return m
	case <-time.After(wait):
		e.t.Fatal("no message")
		return ""
	}
}

// want checks that the next message holds every one of parts.
func (e *events) want(what string, parts ...string) string {
	e.t.Helper()
	m := e.next()
	for _, p := range parts {
		if !strings.Contains(m, p) {
			e.t.Fatalf("%s: message\n%s\nwithout %q", what, m, p)
		}
	}
	return m
}

// part is the start of the message of a part of the run page.
func part(name string) string {
	return `<div hx-swap-oob="innerHTML:find [data-sse-` + name + `]">`
}

// newEventsServer returns a running server whose poller polls every few
// milliseconds, with the project orders in dir.
func newEventsServer(t *testing.T, drv environ.Driver,
	dir string) (*Server, history.Project) {
	t.Helper()
	s := newServer(t, Config{Driver: drv})
	s.hub.every = 2 * time.Millisecond
	start(t, s)
	p, err := s.store.EnsureProject(t.Context(), "orders", dir, true)
	if err != nil {
		t.Fatal(err)
	}
	return s, p
}

// TestEvents_Run: the stream of a run page starts with its status, its
// results and its log, then follows the run and the new lines of its log.
func TestEvents_Run(t *testing.T) {
	s, orders := newEventsServer(t, &fakeDriver{}, "/src/orders")
	ctx := t.Context()
	r, err := s.store.CreateRun(ctx, history.NewRun{ProjectID: orders.ID,
		Dir: "/src/orders", Stand: "stend-orders",
		Trigger: history.TriggerCLI, PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(s.store.RunDir(r.ID), history.LogFile)
	writeFile(t, log, "up <app>\r\nstarted\nhalf a li")

	e := openEvents(t, s, "?run="+r.ID)
	e.want("status", part(partStatus), `run-status">running<`)
	e.want("actions", part(partActions), "/rerun", "Ctrl-C")
	e.want("inputs", part(partInputs), "/src/orders")
	e.want("files", part(partFiles), "/log.txt")
	e.want("results", part(partResults), "no results yet")
	if m := e.next(); m != part(partLog)+"</div>" {
		t.Errorf("the log emptied: %q", m)
	}
	if m := e.next(); m != "<div>up &lt;app&gt;</div>\n<div>started</div>" {
		t.Errorf("the log so far: %q", m)
	}

	_, err = s.store.AddResult(ctx, r.ID, history.Result{
		File: "tests/01.orders/02.create.hurl", Variant: "locale=de",
		TimeMS: 30, AssertsOK: 1, Asserts: 2})
	if err != nil {
		t.Fatal(err)
	}
	e.want("status after a result", part(partStatus),
		"<b>0</b> passed, <b>1</b> failed")
	e.want("results after a result", part(partResults),
		`<span class="run-suite-name">01.orders</span>`,
		`<span class="run-file">02.create.hurl</span>`,
		`[locale=de]`, `1/2 asserts`, `title="orders/create[locale=de]"`)

	f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprint(f, "ne\n10%\r100%\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	if m := e.next(); m != "<div>half a line</div>\n<div>100%</div>" {
		t.Errorf("new lines: %q", m)
	}

	if _, err := s.store.FinishRun(ctx, r.ID, history.Failed,
		"1 file failed"); err != nil {
		t.Fatal(err)
	}
	e.want("status at the end", part(partStatus), `run-status">failed<`,
		", took ", `<p class="run-error">1 file failed</p>`)
	m := e.want("actions at the end", part(partActions), "/rerun")
	if strings.Contains(m, "Cancel") {
		t.Errorf("an ended run can be canceled: %s", m)
	}

	// The results did not change at the end: the log comes next.
	f, err = os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprint(f, "suite exited with status 1\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	if m := e.next(); m != "<div>suite exited with status 1</div>" {
		t.Errorf("a line after the end: %q", m)
	}
}

// TestEvents_RunQueued: the status of a queued run says that its stand is
// held, and changes when the hold does.
func TestEvents_RunQueued(t *testing.T) {
	s, orders := newEventsServer(t, &fakeDriver{}, "/src/orders")
	ctx := t.Context()
	err := s.store.EnsureEnv(ctx, "stend-orders", orders.ID, "/src/orders",
		"")
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.store.CreateRun(ctx, history.NewRun{ProjectID: orders.ID,
		Dir: "/src/orders", Stand: "stend-orders",
		Trigger: history.TriggerRerun})
	if err != nil {
		t.Fatal(err)
	}
	e := openEvents(t, s, "?run="+r.ID)
	e.want("status", part(partStatus), `run-status">queued<`)
	e.want("actions", part(partActions), "/cancel")
	e.want("inputs", part(partInputs))
	e.want("files", part(partFiles), "No files yet")
	e.want("results", part(partResults))
	e.want("log", part(partLog))

	err = s.store.Hold(ctx, "stend-orders", time.Now().Add(time.Hour),
		history.ByUser)
	if err != nil {
		t.Fatal(err)
	}
	e.want("status when held", part(partStatus), "waiting: held until",
		"the stand is held until", "by a person")

	// Its results did not change: the status, the buttons, the revision it
	// no longer waits for and the files.
	if _, err := s.store.RequestCancel(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	e.want("status when canceled", part(partStatus),
		`run-status">canceled<`)
	if m := e.want("actions when canceled", part(partActions),
		"/rerun"); strings.Contains(m, "/cancel") {
		t.Errorf("a canceled run can be canceled: %s", m)
	}
	e.want("inputs when canceled", part(partInputs),
		"unknown: not in git, or the suites did not start")
	e.want("files when canceled", part(partFiles),
		"No report, coverage report or log is kept for this run.")
}

// TestEvents_Refused: a stream of nothing known is refused before it
// starts.
func TestEvents_Refused(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	for query, want := range map[string]struct {
		status int
		msg    string
	}{
		"":                              {400, "want ?run=<id>"},
		"?page=projects":                {400, "want ?run=<id>"},
		"?run=ABC&page=runs":            {400, "want ?run=<id>"},
		"?page=runs&status=done":        {400, "status done: want queued"},
		"?page=runs&limit=-1":           {400, "limit -1: want a number"},
		"?run=NOSUCHRUN2345678":         {404, "no run NOSUCHRUN2345678"},
		"?run=../../etc/passwd":         {404, "no run ../../etc/passwd"},
		"?run=NOSUCHRUN2345678&page=xx": {400, "want ?run=<id>"},
	} {
		a := call(s, "GET", "/events"+query, "")
		wantError(t, a, want.status, want.msg)
	}

	s.hub.close()
	a := call(s, "GET", "/events?page=runs", "")
	wantError(t, a, 503, "stend server is stopping")
}

// TestEvents_Runs: the stream of the runs page starts with the list of its
// filter, then swaps the rows that change, the queued ones whose stand is
// held too, and the whole list for a new run.
func TestEvents_Runs(t *testing.T) {
	s, orders := newEventsServer(t, &fakeDriver{}, "/src/orders")
	ctx := t.Context()
	legacy, err := s.store.EnsureProject(ctx, "legacy", "/src/legacy", false)
	if err != nil {
		t.Fatal(err)
	}
	err = s.store.EnsureEnv(ctx, "stend-orders", orders.ID, "/src/orders",
		"")
	if err != nil {
		t.Fatal(err)
	}
	passed, err := s.store.CreateRun(ctx, history.NewRun{
		ProjectID: orders.ID, Dir: "/src/orders", Stand: "stend-orders",
		Name: "", Trigger: history.TriggerCLI, PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.FinishRun(ctx, passed.ID, history.Passed,
		""); err != nil {
		t.Fatal(err)
	}
	queued, err := s.store.Rerun(ctx, passed.ID, history.TriggerUI, "v1")
	if err != nil {
		t.Fatal(err)
	}

	e := openEvents(t, s, "?page=runs&project=orders")
	m := e.want("the list", `<tbody id="runs-rows" hx-swap-oob="true">`,
		`<tr id="run-`+queued.ID+`" class="run-row is-queued">`,
		`<tr id="run-`+passed.ID+`" class="run-row is-passed">`,
		`<a href="/runs/`+passed.ID+`">`, `run-status">passed<`)
	if strings.Index(m, queued.ID) > strings.Index(m, passed.ID) {
		t.Errorf("the list is not newest first:\n%s", m)
	}

	// A run of another project: nothing; the hold of the stand of the
	// queued run: its row.
	if _, err := s.store.CreateRun(ctx, history.NewRun{ProjectID: legacy.ID,
		Dir: "/src/legacy", Trigger: history.TriggerCLI,
		PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	err = s.store.Hold(ctx, "stend-orders", time.Now().Add(time.Hour),
		history.ByUser)
	if err != nil {
		t.Fatal(err)
	}
	m = e.want("the held queued run",
		`<tr id="run-`+queued.ID+`" class="run-row is-queued"`+
			` hx-swap-oob="true">`, "waiting: held until")
	if strings.Contains(m, passed.ID) || strings.Contains(m, "tbody") {
		t.Errorf("more than the queued run:\n%s", m)
	}

	if _, err := s.store.RequestCancel(ctx, queued.ID); err != nil {
		t.Fatal(err)
	}
	e.want("the canceled run", `<tr id="run-`+queued.ID+
		`" class="run-row is-canceled" hx-swap-oob="true">`)

	added, err := s.store.CreateRun(ctx, history.NewRun{
		ProjectID: orders.ID, Dir: "/src/orders", Stand: "stend-orders_b",
		Name: "b", Trigger: history.TriggerCLI, PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	e.want("the list with a new run", `<tbody id="runs-rows"`,
		`<tr id="run-`+added.ID+`"`, `orders/b</td>`, queued.ID, passed.ID)
}

// TestEvents_Envs: the stream of the environments page starts with every
// environment, then swaps the row whose hold changes or whose latest run
// is another or has another status, and the whole list for a new one.
func TestEvents_Envs(t *testing.T) {
	drv := &fakeDriver{services: map[string][]environ.Service{
		"stend-orders": upServices}}
	dir := newProject(t, "orders")
	s, orders := newEventsServer(t, drv, dir)
	ctx := t.Context()
	if err := s.store.EnsureEnv(ctx, "stend-orders", orders.ID, dir,
		""); err != nil {
		t.Fatal(err)
	}

	e := openEvents(t, s, "?page=envs")
	m := e.want("the list", `<tbody id="envs-rows" hx-swap-oob="true">`,
		`<tr id="env-stend-orders" class="env-row is-up">`,
		`<a href="/envs/stend-orders/" title="Open its UI through stend `+
			`server at orders.localhost">stend-orders<svg`,
		`<span class="tag tag-success env-state">up</span></td>`,
		`<td class="env-hold"><span class="text-muted">not held</span>`,
		`<td class="env-last"></td>`, `action="/envs/stend-orders/hold"`)
	if strings.Contains(m, "held until") || strings.Contains(m, "release") {
		t.Errorf("a hold in the list:\n%s", m)
	}

	r, err := s.store.CreateRun(ctx, history.NewRun{ProjectID: orders.ID,
		Dir: dir, Stand: "stend-orders", Trigger: history.TriggerCLI,
		PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	e.want("a run on the stand", `<tr id="env-stend-orders" `+
		`class="env-row is-up" hx-swap-oob="true">`,
		`<a href="/runs/`+r.ID+`">`, `run-status">running<`)

	// A result changes neither the latest run nor its status: no row.
	if _, err := s.store.AddResult(ctx, r.ID, history.Result{
		File: "tests/orders/list.hurl", OK: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.FinishRun(ctx, r.ID, history.Passed,
		""); err != nil {
		t.Fatal(err)
	}
	e.want("the end of the run", `<tr id="env-stend-orders"`,
		`run-status">passed<`)

	err = s.store.Hold(ctx, "stend-orders", time.Now().Add(time.Hour),
		history.ByUser)
	if err != nil {
		t.Fatal(err)
	}
	e.want("the hold", `<tr id="env-stend-orders"`, "held until",
		"by a person", `action="/envs/stend-orders/release"`)

	if err := s.store.EnsureEnv(ctx, "stend-orders_b", orders.ID, dir,
		"b"); err != nil {
		t.Fatal(err)
	}
	m = e.want("the list with a new stand", `<tbody id="envs-rows"`,
		`<tr id="env-stend-orders"`, `<tr id="env-stend-orders_b" `+
			`class="env-row is-down">`)
	if strings.Index(m, `"env-stend-orders"`) >
		strings.Index(m, `"env-stend-orders_b"`) {
		t.Errorf("the list is not by id:\n%s", m)
	}
}

// TestEvents_HoldEnds: when the hold of a stand ends by itself, which
// writes nothing, the stream of each page sends what the page shows of it
// again, without the hold and without looking the stand up: the row of the
// stand, the row of its queued run and the status of that run.
func TestEvents_HoldEnds(t *testing.T) {
	drv := &countingDriver{calls: map[string]int{}}
	drv.services = map[string][]environ.Service{}
	drv.errs = map[string]error{}
	dir := newProject(t, "orders")
	s, orders := newEventsServer(t, drv, dir)
	ctx := t.Context()
	if err := s.store.EnsureEnv(ctx, "stend-orders", orders.ID, dir,
		""); err != nil {
		t.Fatal(err)
	}
	r, err := s.store.CreateRun(ctx, history.NewRun{ProjectID: orders.ID,
		Dir: dir, Stand: "stend-orders", Trigger: history.TriggerUI})
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Second).Truncate(time.Millisecond)
	err = s.store.Hold(ctx, "stend-orders", until, history.ByUser)
	if err != nil {
		t.Fatal(err)
	}

	envs := openEvents(t, s, "?page=envs")
	envs.want("the list", `<tbody id="envs-rows"`, "held until",
		`run-status">waiting: held until`, "/release")
	runs := openEvents(t, s, "?page=runs")
	runs.want("the list", `<tbody id="runs-rows"`,
		`run-status">waiting: held until`)
	run := openEvents(t, s, "?run="+r.ID)
	run.want("status", part(partStatus), "waiting: held until",
		"the stand is held until")
	for range 5 {
		run.next() // the other parts and the log
	}
	if time.Now().After(until) {
		t.Fatal("the hold ended before the pages were shown")
	}
	lookups := drv.count("stend-orders")

	m := envs.want("the row", `<tr id="env-stend-orders" `+
		`class="env-row is-down" hx-swap-oob="true">`,
		`<span class="text-muted">not held</span>`,
		`run-status">queued</span>`)
	if strings.Contains(m, "held until") || strings.Contains(m, "/release") {
		t.Errorf("the row of a hold that ended:\n%s", m)
	}
	if time.Now().Before(until) {
		t.Error("the row came before the hold ended")
	}
	runs.want("the row of the queued run", `<tr id="run-`+r.ID+
		`" class="run-row is-queued" hx-swap-oob="true">`,
		`<span class="tag tag-gray run-status">queued</span>`)
	m = run.want("status", part(partStatus), `run-status">queued<`)
	if strings.Contains(m, "held") {
		t.Errorf("the status of a hold that ended:\n%s", m)
	}
	if n := drv.count("stend-orders"); n != lookups {
		t.Errorf("%d lookups of the stand when its hold ended, want none",
			n-lookups)
	}
}

// TestEvents_EnvStates: the stream of the environments page looks up the
// states of its stands again once a while, and sends the row of a stand
// whose state changed, which stend up and stend down in a terminal do
// without a write: only those rows, and one round of lookups at a time.
func TestEvents_EnvStates(t *testing.T) {
	drv := &countingDriver{calls: map[string]int{}}
	drv.services = map[string][]environ.Service{}
	drv.errs = map[string]error{}
	s := newServer(t, Config{Driver: drv})
	s.hub.every = 2 * time.Millisecond
	s.stateEvery = 50 * time.Millisecond
	start(t, s)
	ctx := t.Context()
	dir := newProject(t, "orders")
	orders, err := s.store.EnsureProject(ctx, "orders", dir, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "b"} {
		id := "stend-orders"
		if name != "" {
			id += "_" + name
		}
		if err := s.store.EnsureEnv(ctx, id, orders.ID, dir,
			name); err != nil {
			t.Fatal(err)
		}
	}

	e := openEvents(t, s, "?page=envs")
	e.want("the list", `<tr id="env-stend-orders" class="env-row is-down">`,
		`<tr id="env-stend-orders_b" class="env-row is-down">`)

	drv.set("stend-orders", upServices, nil)
	m := e.want("the stand up", `<tr id="env-stend-orders" `+
		`class="env-row is-up" hx-swap-oob="true">`)
	if strings.Contains(m, "env-stend-orders_b") {
		t.Errorf("a row that did not change:\n%s", m)
	}

	// Nothing changes: no row, and the lookups go on at their pace.
	began, before := time.Now(), drv.count("stend-orders_b")
	select {
	case m := <-e.msgs:
		t.Errorf("a message while nothing changed:\n%s", m)
	case <-time.After(300 * time.Millisecond):
	}
	n := drv.count("stend-orders_b") - before
	most := int(time.Since(began)/s.stateEvery) + 1
	if n < 1 || n > most {
		t.Errorf("%d rounds of lookups in %s, want 1 to %d", n,
			time.Since(began), most)
	}

	drv.set("stend-orders_b", nil, fmt.Errorf("cannot connect to the "+
		"Docker daemon"))
	e.want("the error of a stand", `<tr id="env-stend-orders_b" `+
		`class="env-row is-error" hx-swap-oob="true">`,
		`<p class="env-message">cannot connect to the Docker daemon</p>`)
}

// TestEvents_Stop: the server stops at once with a page open: its stream
// ends first.
func TestEvents_Stop(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	stop := start(t, s)
	e := openEvents(t, s, "?page=runs")
	e.want("the list", `<tbody id="runs-rows"`)

	began := time.Now()
	stop()
	if took := time.Since(began); took > shutdownTimeout/2 {
		t.Errorf("the stop took %s", took)
	}
	select {
	case <-e.done:
	case <-time.After(wait):
		t.Error("the stream goes on after the stop")
	}
}

// TestEvents_PageGoes: the poller stops when the last page goes.
func TestEvents_PageGoes(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	s.hub.every = 2 * time.Millisecond
	start(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, "GET",
		"http://"+s.Addr().String()+"/events?page=runs", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if !polling(s.hub) {
		t.Error("no poller with a page open")
	}
	cancel()
	waitFor(t, "the poller to stop", func() bool { return !polling(s.hub) })
	waitPollerEnd(t, s.hub)
}

// TestRunStream_Log: the log at the start of a stream is its end, after a
// line that says where the rest is; a line comes once it is complete, one
// longer than a message comes cut, and a log written anew comes from its
// start again.
func TestRunStream_Log(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	id := "AAAAAAAAAAAAAAAA"
	st := &runStream{s: s, id: id}
	msgs, err := st.logStart()
	if err != nil || len(msgs) != 1 || msgs[0].part != partLog ||
		msgs[0].markup != "" {
		t.Fatalf("no log: %+v, %v", msgs, err)
	}
	if msgs, err := st.logNext(); err != nil || msgs != nil {
		t.Fatalf("no log yet: %+v, %v", msgs, err)
	}

	log := filepath.Join(s.store.RunDir(id), history.LogFile)
	for _, text := range []string{"", "half a line"} {
		writeFile(t, log, text)
		msgs, err := st.logStart()
		if err != nil || len(msgs) != 1 || msgs[0].part != partLog {
			t.Errorf("a log of %q: %+v, %v; want no line", text, msgs, err)
		}
	}
	line := strings.Repeat("x", 99) + "\n" // 100 bytes
	writeFile(t, log, strings.Repeat(line, logMax/100+10))
	msgs, err = st.logStart()
	if err != nil || len(msgs) != 2 {
		t.Fatalf("a long log: %d messages, %v", len(msgs), err)
	}
	lines := msgs[1].lines
	size := int64(len(line) * (logMax/100 + 10))
	head := fmt.Sprintf("[%d bytes of the log before these lines: "+
		"/runs/%s/log.txt]", size-int64(len(line)*(len(lines)-1)), id)
	if lines[0] != head || lines[1] != line[:99] ||
		lines[len(lines)-1] != line[:99] || st.logAt != size {
		t.Errorf("a long log: %q ... %q, at %d of %d", lines[0], lines[1],
			st.logAt, size)
	}

	appendTo := func(text string) {
		t.Helper()
		f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
	appendTo("no end")
	if msgs, err := st.logNext(); err != nil || msgs != nil {
		t.Errorf("a line without its end: %+v, %v", msgs, err)
	}
	appendTo(" yet\n")
	if msgs, err := st.logNext(); err != nil || len(msgs) != 1 ||
		strings.Join(msgs[0].lines, "|") != "no end yet" {
		t.Errorf("the line once complete: %+v, %v", msgs, err)
	}
	appendTo(strings.Repeat("y", logMax+5))
	msgs, err = st.logNext()
	if err != nil || len(msgs) != 1 || len(msgs[0].lines) != 1 ||
		len(msgs[0].lines[0]) != logMax {
		t.Errorf("a line longer than a message: %d messages, %v", len(msgs),
			err)
	}

	writeFile(t, log, "anew\n")
	if _, err := st.logStart(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, log, "a\n")
	if msgs, err := st.logNext(); err != nil || len(msgs) != 2 ||
		msgs[0].part != partLog || strings.Join(msgs[1].lines, "|") != "a" {
		t.Errorf("a log written anew: %+v, %v", msgs, err)
	}
}

// TestLogLines: lines as a terminal shows them.
func TestLogLines(t *testing.T) {
	got := logLines([]byte("a\r\n\nload 10%\rload 100%\nbad \xff\n"))
	want := []string{"a", "", "load 100%", "bad \uFFFD"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("logLines = %q, want %q", got, want)
	}
}
