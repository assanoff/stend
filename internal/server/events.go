package server

// Live events for the pages: GET /events streams, as server-sent events,
// the HTML fragments that htmx 4 swaps into a page while the history
// changes (hx-sse:connect of internal/ui/assets/hx-sse.js). The history is
// written by other processes, stend suite in a terminal and the children
// of the agent, so the server polls it: one poller reads what was written
// (history.Store.Changed) once a second while a page listens, and hands
// it to the stream of every page, which sends what changed in that page.
//
// The contract between the streams and the pages
//
// Every message is unnamed: hx-sse.js swaps the markup of an unnamed
// message, and only dispatches a named one as a DOM event. A stream starts
// with the whole state of its page, so a page that connects again, after
// a stream was cut off or the server restarted, is whole again; after
// that it sends a fragment only when it differs from the one the page
// shows. A message swaps by element ids and data-sse-<part> attributes;
// one that a page lacks is skipped. The fragments are those of
// fragments.go, which a page renders the same way.
//
// The run page (GET /runs/<id> of pages.go), GET /events?run=<id>:
//
//	<section hx-sse:connect="/events?run=<id>"
//	    hx-target="find [data-sse-log]" hx-swap="beforeend">
//	  <div data-sse-status>runStatus</div>
//	  <div data-sse-actions>runActions</div>
//	  <div data-sse-inputs>runInputs</div>
//	  <div data-sse-files>runFileLinks</div>
//	  <div data-sse-results>runResults</div>
//	  <div data-sse-log>sse.LinesHTML</div>
//	</section>
//
//   - at the start: the parts status, actions, inputs, files and results
//     (sse.Part, the inner HTML of the element marked data-sse-<part>), the
//     part log emptied, then the complete lines of runs/<id>/log.txt so
//     far, as lines (sse.Lines): those of its last logMax bytes, after a
//     line that says where the rest is when there is more;
//   - when the run is written, or the hold of its stand changes or ends:
//     the parts of the run that changed;
//   - once a second, the new complete lines of the log: lines (sse.Lines),
//     one <div> each, which go to the end of the log, the target of the
//     section.
//
// The page renders the parts and the log of the messages the stream starts
// with (runStream.start).
//
// The runs page (GET /runs of pages.go), GET /events?page=runs, with the
// filter of GET /api/runs (project=, status=, limit=):
//
//	<div hidden hx-sse:connect="/events?page=runs&project=orders"></div>
//	<table>…<tbody id="runs-rows">runRow…</tbody></table>
//
//   - at the start, and when a run the list does not show comes to match
//     its filter (a new run): the whole list, <tbody id="runs-rows"
//     hx-swap-oob="true">, newest first, or with a row that says there is
//     none;
//   - when a run of the list is written, or the hold of the stand of a
//     queued one changes or ends: its row, <tr id="run-<id>"
//     hx-swap-oob="true">.
//
// The environments page (GET /envs of pages.go), GET /events?page=envs:
//
//	<div hidden hx-sse:connect="/events?page=envs"></div>
//	<table>…<tbody id="envs-rows">envRow…</tbody></table>
//
//   - at the start, and when an environment new to the list is written:
//     the whole list, <tbody id="envs-rows" hx-swap-oob="true">, by id,
//     or with a row that says there is none;
//   - the row of an environment, <tr id="env-<id>" hx-swap-oob="true">,
//     when it differs from the one the page shows: when the environment
//     is written (its hold), or the latest run of its stand is another one
//     or has another status, with the state of its stand looked up again;
//     when the hold it shows ends; and when the state of its stand
//     changed, which the stream looks up for every stand once stateEvery,
//     since stend up and stend down in a terminal write nothing.
//
// The lists are tables, so a list is swapped as its <tbody> and a row as
// its <tr>, never inside the <div> of sse.Part: the HTML parser drops a
// <tr> found in a <div>. The connecting element of a list is hidden and
// has no target: the messages of a list are only out-of-band swaps.
// hx-config="sse.reconnectMaxDelay:5s" on the connecting element brings
// a page back soon after the server restarts.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/ui/sse"
)

// The pace and the bounds of the live events.
const (
	// pollEvery is how often the poller reads what was written.
	pollEvery = time.Second
	// sweepEvery is how often the poller marks the runs whose process went
	// away interrupted, so that a page does not show them running.
	sweepEvery = history.HeartbeatEvery
	// streamBuffer is how many polls a stream may fall behind before it is
	// cut off: htmx connects again and gets the whole state.
	streamBuffer = 64
	// streamPing is how often an idle stream sends a comment, so that a
	// connection that went away is noticed.
	streamPing = 25 * time.Second
	// logMax is the most of a log that one message carries: the end of
	// the log at the start of a stream, then each read of new lines.
	logMax = 256 << 10
	// stateEvery is how often the stream of the environments page looks up
	// the states of its stands again: stend up and stend down in a
	// terminal change them without a write to the history.
	stateEvery = 15 * time.Second
)

// The parts of the run page that its stream fills (sse.Part): the elements
// marked data-sse-status, data-sse-actions, data-sse-inputs,
// data-sse-files, data-sse-results and data-sse-log.
const (
	partStatus  = "status"
	partActions = "actions"
	partInputs  = "inputs"
	partFiles   = "files"
	partResults = "results"
	partLog     = "log"
)

// logFile is the output of the agent's children in the files of a run.
const logFile = "log.txt"

// errStopping refuses a stream when the server stops.
var errStopping = errors.New("stend server is stopping")

// batch is what one poll found written: runs, without their results, and
// environments, each once, by the time of its latest write. A batch may be
// empty: every poll hands one out, so a stream also reads its log once a
// poll.
type batch struct {
	runs []history.Run
	envs []history.Env
}

// hasRun tells whether b holds the run id.
func (b batch) hasRun(id string) bool {
	for _, r := range b.runs {
		if r.ID == id {
			return true
		}
	}
	return false
}

// hasEnv tells whether b holds the environment id.
func (b batch) hasEnv(id string) bool {
	for _, e := range b.envs {
		if e.ID == id {
			return true
		}
	}
	return false
}

// hub polls the history while a stream listens and hands every batch to
// every stream. A stream that falls behind is cut off, so a slow page
// holds up neither the poller nor the other pages. The poller starts with
// the first stream and stops with the last. As a worker.Runnable, the hub
// ends the streams when the server stops: Stop comes before the HTTP
// server's, whose graceful stop would otherwise wait on every open page.
type hub struct {
	store  *history.Store
	log    *slog.Logger
	every  time.Duration // pollEvery
	sweep  time.Duration // sweepEvery
	states time.Duration // stateEvery
	buffer int           // streamBuffer

	mu     sync.Mutex
	subs   map[chan batch]struct{}
	stop   context.CancelFunc // stops the poller; nil while none runs
	closed bool
	polls  sync.WaitGroup // the pollers, the stopped ones that still end
}

// newHub returns a hub of the history store that logs to log.
func newHub(store *history.Store, log *slog.Logger) *hub {
	return &hub{store: store, log: log, every: pollEvery, sweep: sweepEvery,
		states: stateEvery, buffer: streamBuffer,
		subs: map[chan batch]struct{}{}}
}

// subscribe adds a stream: it returns the batches for it and the cancel of
// the subscription. The first stream starts the poller from the latest
// writes, before it returns, so a stream that reads the state of its page
// after subscribe misses no write. A hub that is closed refuses the stream
// (errStopping).
func (h *hub) subscribe(ctx context.Context) (<-chan batch, func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, nil, errStopping
	}
	if h.stop == nil {
		cur, err := h.store.Latest(ctx)
		if err != nil {
			return nil, nil, err
		}
		pctx, cancel := context.WithCancel(context.Background())
		h.stop = cancel
		h.polls.Add(1)
		go h.poll(pctx, cur)
	}
	ch := make(chan batch, h.buffer)
	h.subs[ch] = struct{}{}
	return ch, func() { h.unsubscribe(ch) }, nil
}

// unsubscribe ends the stream of ch.
func (h *hub) unsubscribe(ch chan batch) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drop(ch)
}

// drop ends the stream of ch, closing it, and stops the poller when no
// stream is left. Called with mu held.
func (h *hub) drop(ch chan batch) {
	if _, ok := h.subs[ch]; !ok {
		return
	}
	delete(h.subs, ch)
	close(ch)
	if len(h.subs) == 0 && h.stop != nil {
		h.stop()
		h.stop = nil
	}
}

// close ends every stream, refuses new ones and waits for the poller to
// end, so the history can be closed after it. Calls after the first do
// nothing more.
func (h *hub) close() {
	h.mu.Lock()
	h.closed = true
	for ch := range h.subs {
		h.drop(ch)
	}
	h.mu.Unlock()
	h.polls.Wait()
}

// Name names the hub among the runnables of the server.
func (h *hub) Name() string {
	return "events"
}

// Start waits for the server to stop.
func (h *hub) Start(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Stop ends the streams of the pages.
func (h *hub) Stop(context.Context) error {
	h.close()
	return nil
}

// poll reads what was written from cur on, every h.every, until ctx ends,
// and hands it out; every h.sweep it first marks the runs whose process
// went away interrupted. An error is logged once until the next read that
// goes well, and the poll goes on.
func (h *hub) poll(ctx context.Context, cur history.Cursor) {
	defer h.polls.Done()
	tick := time.NewTicker(h.every)
	defer tick.Stop()
	var (
		seen              repeats
		swept             time.Time
		sweepErr, readErr string
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if time.Since(swept) >= h.sweep {
			swept = time.Now()
			_, err := h.store.InterruptStale(ctx)
			h.logOnce(ctx, &sweepErr, "runs whose process went away "+
				"cannot be marked interrupted", err)
		}
		ch, err := h.store.Changed(ctx, cur)
		h.logOnce(ctx, &readErr, "the history cannot be read", err)
		if err != nil {
			continue
		}
		cur = ch.Next
		h.send(ctx, seen.fresh(ch))
	}
}

// logOnce logs err with msg unless it is the error last logged, whose
// text last holds; nil clears last. Nothing is logged once ctx ends.
func (h *hub) logOnce(ctx context.Context, last *string, msg string,
	err error) {
	switch {
	case err == nil:
		*last = ""
	case ctx.Err() == nil && err.Error() != *last:
		*last = err.Error()
		h.log.WarnContext(ctx, "live events: "+msg, "error", err)
	}
}

// send hands b to every stream; a stream whose buffer is full is cut off.
// A poller that was stopped (ctx) hands out nothing: a new poller may
// already serve streams that read their state after its batch.
func (h *hub) send(ctx context.Context, b batch) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	for ch := range h.subs {
		select {
		case ch <- b:
		default:
			h.drop(ch)
		}
	}
}

// repeats are the rows of the latest millisecond of the cursor as the
// poller handed them out. Changed returns them again, so a row of them is
// handed out again only when it differs: written twice in that
// millisecond.
type repeats struct {
	runs map[string]history.Run
	envs map[string]history.Env
}

// fresh returns the rows of ch that were not handed out as they are, and
// keeps those of the millisecond of ch.Next.
func (p *repeats) fresh(ch history.Changes) batch {
	var b batch
	runs := map[string]history.Run{}
	for _, r := range ch.Runs {
		if old, ok := p.runs[r.ID]; !ok || !reflect.DeepEqual(old, r) {
			b.runs = append(b.runs, r)
		}
		if r.UpdatedAt.Equal(ch.Next.Runs) {
			runs[r.ID] = r
		}
	}
	envs := map[string]history.Env{}
	for _, e := range ch.Envs {
		if old, ok := p.envs[e.ID]; !ok || !reflect.DeepEqual(old, e) {
			b.envs = append(b.envs, e)
		}
		if e.UpdatedAt.Equal(ch.Next.Envs) {
			envs[e.ID] = e
		}
	}
	p.runs, p.envs = runs, envs
	return b
}

// message is one message of a stream: the markup of a part of the run
// page (sse.Part), lines of its log (sse.Lines), or, with neither,
// out-of-band swaps of their own (sse.Message).
type message struct {
	part   string
	markup string
	lines  []string
}

// stream is what the page of one stream shows: the messages of its state,
// and those of what a batch changes in it.
type stream interface {
	start(ctx context.Context) ([]message, error)
	update(ctx context.Context, b batch) ([]message, error)
}

// serveEvents streams the live events of a page, GET /events?run=<id>,
// ?page=runs or ?page=envs: the state of the page, then what changes in
// it, until the page goes or the server stops. An error before the stream
// starts is answered as by the API.
func (s *Server) serveEvents(w http.ResponseWriter, r *http.Request) {
	st, err := s.newStream(r.URL.Query())
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	ctx := r.Context()
	batches, unsubscribe, err := s.hub.subscribe(ctx)
	if errors.Is(err, errStopping) {
		writeError(w, r, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer unsubscribe()
	if !s.interruptStale(w, r) {
		return
	}
	msgs, err := st.start(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rc := sse.Start(w)
	writeMessages(w, rc, msgs)
	ping := time.NewTicker(streamPing)
	defer ping.Stop()
	for {
		select {
		case b, ok := <-batches:
			if !ok {
				return
			}
			msgs, err := st.update(ctx, b)
			if err != nil {
				if ctx.Err() == nil {
					s.log.WarnContext(ctx, "live events: a stream ends",
						"url", r.URL.String(), "error", err)
				}
				return
			}
			writeMessages(w, rc, msgs)
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			_ = rc.Flush()
		case <-ctx.Done():
			return
		}
	}
}

// newStream returns the stream of the page the query q names.
func (s *Server) newStream(q url.Values) (stream, error) {
	run, page := q.Get("run"), q.Get("page")
	switch {
	case run != "" && page == "":
		return &runStream{s: s, id: run}, nil
	case run == "" && page == "runs":
		f, err := runFilter(q)
		if err != nil {
			return nil, err
		}
		return &runsStream{s: s, filter: f}, nil
	case run == "" && page == "envs":
		return &envsStream{s: s}, nil
	}
	return nil, errors.New("the events of what page: want ?run=<id>, " +
		"?page=runs or ?page=envs")
}

// writeMessages writes msgs to the stream of w.
func writeMessages(w http.ResponseWriter, rc *http.ResponseController,
	msgs []message) {
	for _, m := range msgs {
		switch {
		case m.part != "":
			sse.Part(w, rc, m.part, m.markup)
		case m.lines != nil:
			sse.Lines(w, rc, m.lines)
		default:
			sse.Message(w, rc, m.markup)
		}
	}
}

// runStream is the stream of the page of the run id: the parts of the run
// (runView.parts) and its log.
type runStream struct {
	s     *Server
	id    string
	run   history.Run       // the run as the page shows it
	held  time.Time         // the end of the hold of its stand it shows
	shown map[string]string // the markup of the parts the page shows
	logAt int64             // the end of the log the page shows
}

// start returns the parts and the log of the run; an unknown run is
// history.ErrNotFound.
func (st *runStream) start(ctx context.Context) ([]message, error) {
	run, err := st.s.store.Run(ctx, st.id)
	if err != nil {
		return nil, err
	}
	st.shown = map[string]string{}
	msgs, err := st.parts(ctx, run)
	if err != nil {
		return nil, err
	}
	log, err := st.logStart()
	return append(msgs, log...), err
}

// update returns the parts of the run that changed when b writes it or its
// stand, or when the hold of its stand that the page shows ended, and the
// new lines of its log.
func (st *runStream) update(ctx context.Context,
	b batch) ([]message, error) {
	var msgs []message
	stand := st.run.Stand
	ended := !st.held.IsZero() && !st.held.After(time.Now())
	if ended || b.hasRun(st.id) || (stand != "" && b.hasEnv(stand)) {
		run, err := st.s.store.Run(ctx, st.id)
		if err != nil {
			return nil, err
		}
		if msgs, err = st.parts(ctx, run); err != nil {
			return nil, err
		}
	}
	log, err := st.logNext()
	return append(msgs, log...), err
}

// parts returns the parts of the run that differ from those the page
// shows.
func (st *runStream) parts(ctx context.Context,
	run history.Run) ([]message, error) {
	st.run = run
	v := runView{run: run, files: st.s.keptFiles(run.ID),
		agent: st.s.cfg.Agent, now: time.Now()}
	if run.Stand != "" {
		var err error
		v.hold, _, err = st.s.store.Held(ctx, run.Stand, v.now)
		if err != nil {
			return nil, err
		}
	}
	st.held = v.hold.Until
	var msgs []message
	for _, p := range v.parts() {
		if old, ok := st.shown[p.name]; ok && old == p.markup {
			continue
		}
		st.shown[p.name] = p.markup
		msgs = append(msgs, message{part: p.name, markup: p.markup})
	}
	return msgs, nil
}

// logStart returns the log of the run so far: the part emptied, then the
// complete lines of its last logMax bytes, after a line that says where
// the rest is when there is more.
func (st *runStream) logStart() ([]message, error) {
	msgs := []message{{part: partLog}}
	st.logAt = 0
	f := st.s.openLog(st.id)
	if f == nil {
		return msgs, nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	from := max(fi.Size()-logMax, 0)
	buf, err := readAt(f, from, fi.Size()-from)
	if err != nil {
		return nil, err
	}
	var lines []string
	if from > 0 {
		// The first line is cut: the lines start after it.
		cut := bytes.IndexByte(buf, '\n') + 1
		buf, from = buf[cut:], from+int64(cut)
		lines = append(lines, fmt.Sprintf("[%d bytes of the log before "+
			"these lines: /runs/%s/%s]", from, st.id, logFile))
	}
	end := bytes.LastIndexByte(buf, '\n') + 1
	st.logAt = from + int64(end)
	lines = append(lines, logLines(buf[:end])...)
	if len(lines) > 0 {
		msgs = append(msgs, message{lines: lines})
	}
	return msgs, nil
}

// logNext returns the complete lines of the log written since the page
// got its end, at most logMax bytes of them; a line longer than that comes
// cut. A log that became shorter was written anew: the page gets it from
// the start again.
func (st *runStream) logNext() ([]message, error) {
	f := st.s.openLog(st.id)
	if f == nil {
		return nil, nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	switch size := fi.Size(); {
	case size < st.logAt:
		return st.logStart()
	case size == st.logAt:
		return nil, nil
	}
	buf, err := readAt(f, st.logAt, min(fi.Size()-st.logAt, logMax))
	if err != nil {
		return nil, err
	}
	end := bytes.LastIndexByte(buf, '\n') + 1
	if end == 0 && len(buf) == logMax {
		end = len(buf)
	}
	if end == 0 {
		return nil, nil
	}
	st.logAt += int64(end)
	return []message{{lines: logLines(buf[:end])}}, nil
}

// openLog opens the log of the run id; nil when it has none, or none that
// can be opened inside the files of the run.
func (s *Server) openLog(id string) *os.File {
	root, err := s.store.OpenRunDir(id)
	if err != nil {
		return nil
	}
	defer root.Close()
	f, err := root.Open(logFile)
	if err != nil {
		return nil
	}
	return f
}

// readAt reads n bytes of f from the byte at.
func readAt(f *os.File, at, n int64) ([]byte, error) {
	buf := make([]byte, n)
	k, err := f.ReadAt(buf, at)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return buf[:k], err
}

// logLines returns the lines of text, complete lines of a log, as a
// terminal shows them: each from its last carriage return on, in valid
// UTF-8.
func logLines(text []byte) []string {
	s := strings.TrimSuffix(string(text), "\n")
	var lines []string
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if i := strings.LastIndexByte(line, '\r'); i >= 0 {
			line = line[i+1:]
		}
		lines = append(lines, strings.ToValidUTF8(line, "\uFFFD"))
	}
	return lines
}

// runsStream is the stream of the runs page: the runs of its filter, with
// the holds of their stands.
type runsStream struct {
	s      *Server
	filter history.RunFilter
	ids    []string                // the runs the page shows, in order
	shown  map[string]history.Run  // the same, as shown
	holds  map[string]history.Hold // the holds of the stands, by id
	at     time.Time               // the time the rows were last drawn at
}

// start returns the whole list.
func (st *runsStream) start(ctx context.Context) ([]message, error) {
	runs, err := st.s.store.Runs(ctx, st.filter)
	if err != nil {
		return nil, err
	}
	envs, err := st.s.store.Envs(ctx)
	if err != nil {
		return nil, err
	}
	st.holds = make(map[string]history.Hold, len(envs))
	for _, e := range envs {
		st.holds[e.ID] = e.Hold
	}
	st.ids = make([]string, len(runs))
	st.shown = make(map[string]history.Run, len(runs))
	for i, r := range runs {
		st.ids[i], st.shown[r.ID] = r.ID, r
	}
	st.at = time.Now()
	return []message{{markup: runsBody(runs, st.holds, st.at, true)}}, nil
}

// update returns the rows of the list that b changes: its runs, and the
// queued ones whose stand b holds or releases, or whose hold ended since
// the rows were drawn. A run b brings into the filter, a new one, gives
// the whole list again.
func (st *runsStream) update(ctx context.Context,
	b batch) ([]message, error) {
	now := time.Now()
	stands := map[string]bool{}
	for id, h := range st.holds {
		if h.Active(st.at) && !h.Active(now) {
			stands[id] = true
		}
	}
	for _, e := range b.envs {
		if !reflect.DeepEqual(st.holds[e.ID], e.Hold) {
			st.holds[e.ID] = e.Hold
			stands[e.ID] = true
		}
	}
	var rows []history.Run
	changed := map[string]bool{}
	for _, r := range b.runs {
		if old, ok := st.shown[r.ID]; ok {
			if reflect.DeepEqual(old, r) {
				continue
			}
			st.shown[r.ID] = r
			rows = append(rows, r)
			changed[r.ID] = true
			continue
		}
		if st.matches(r) {
			return st.start(ctx)
		}
	}
	for _, id := range st.ids {
		r := st.shown[id]
		if r.Status == history.Queued && stands[r.Stand] && !changed[id] {
			rows = append(rows, r)
		}
	}
	st.at = now
	if len(rows) == 0 {
		return nil, nil
	}
	var out strings.Builder
	for _, r := range rows {
		out.WriteString(runRow(r, st.holds[r.Stand], now, true))
	}
	return []message{{markup: out.String()}}, nil
}

// matches tells whether the run r is one of the filter of the list.
func (st *runsStream) matches(r history.Run) bool {
	f := st.filter
	return (f.Project == "" || r.Project == f.Project) &&
		(f.Status == "" || r.Status == f.Status)
}

// envsStream is the stream of the environments page: the environments of
// the history, with the state of their stands and their latest runs.
type envsStream struct {
	s     *Server
	views map[string]envView // the environments as last looked up, by id
	rows  map[string]string  // the markup of their rows as the page shows
	at    time.Time          // the time the rows were last drawn at
	// looked is when the states of all the stands were last looked up.
	looked time.Time
}

// start returns the whole list, looking up the state of every stand.
func (st *envsStream) start(ctx context.Context) ([]message, error) {
	views, err := st.s.allEnvViews(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	st.views = make(map[string]envView, len(views))
	st.rows = make(map[string]string, len(views))
	for _, v := range views {
		st.views[v.env.ID] = v
		st.rows[v.env.ID] = envRow(v, now, true)
	}
	st.at, st.looked = now, now
	return []message{{markup: envsBody(views, now, true)}}, nil
}

// update returns the rows that differ from those the page shows: of the
// environments that b writes and of those whose latest run b changes into
// another run or another status, with the states of their stands looked
// up again; of those whose hold ended since the rows were drawn; and,
// every stateEvery, of those whose stand changed its state, which stend up
// and stend down in a terminal do without a write. An environment new to
// the list gives the whole list again.
func (st *envsStream) update(ctx context.Context,
	b batch) ([]message, error) {
	now := time.Now()
	lookup := map[string]bool{}
	for _, e := range b.envs {
		v, ok := st.views[e.ID]
		if !ok {
			return st.start(ctx)
		}
		if !reflect.DeepEqual(v.env, e) {
			v.env = e
			st.views[e.ID] = v
			lookup[e.ID] = true
		}
	}
	stands := map[string]bool{}
	for _, r := range b.runs {
		if _, ok := st.views[r.Stand]; ok && !lookup[r.Stand] {
			stands[r.Stand] = true
		}
	}
	redraw := map[string]bool{}
	for stand := range stands {
		last, err := st.s.lastRun(ctx, stand)
		if err != nil {
			return nil, err
		}
		v := st.views[stand]
		if last.ID != v.last.ID || last.Status != v.last.Status {
			lookup[stand] = true
			continue
		}
		v.last = last
		st.views[stand] = v
		redraw[stand] = true
	}
	for id, v := range st.views {
		if v.env.Hold.Active(st.at) && !v.env.Hold.Active(now) {
			redraw[id] = true
		}
	}
	if time.Since(st.looked) >= st.s.hub.states {
		for id := range st.views {
			lookup[id] = true
		}
	}
	if len(lookup) > 0 {
		var envs []history.Env
		for _, id := range slices.Sorted(maps.Keys(lookup)) {
			envs = append(envs, st.views[id].env)
		}
		views, err := st.s.envViews(ctx, envs)
		if err != nil {
			return nil, err
		}
		for _, v := range views {
			st.views[v.env.ID] = v
			redraw[v.env.ID] = true
		}
		if len(lookup) == len(st.views) {
			st.looked = time.Now()
		}
	}
	st.at = now
	var out strings.Builder
	for _, id := range slices.Sorted(maps.Keys(redraw)) {
		row := envRow(st.views[id], now, true)
		if row != st.rows[id] {
			st.rows[id] = row
			out.WriteString(row)
		}
	}
	if out.Len() == 0 {
		return nil, nil
	}
	return []message{{markup: out.String()}}, nil
}

// envView is an environment as its row shows it: its row in the history,
// the state of its stand and why it is not up, and its latest run (no ID:
// none).
type envView struct {
	env     history.Env
	state   string
	message string
	last    history.Run
}

// allEnvViews returns the views of the environments of the history, by
// id, looking them up at the same time.
func (s *Server) allEnvViews(ctx context.Context) ([]envView, error) {
	envs, err := s.store.Envs(ctx)
	if err != nil {
		return nil, err
	}
	return s.envViews(ctx, envs)
}

// envViews returns the views of envs, in their order, looking them up at
// the same time.
func (s *Server) envViews(ctx context.Context,
	envs []history.Env) ([]envView, error) {
	views := make([]envView, len(envs))
	errs := make([]error, len(envs))
	var wg sync.WaitGroup
	for i, e := range envs {
		wg.Go(func() {
			views[i].env = e
			views[i].last, errs[i] = s.lastRun(ctx, e.ID)
			views[i].state, views[i].message = s.envState(ctx, e)
		})
	}
	wg.Wait()
	return views, errors.Join(errs...)
}

// lastRun returns the newest run of the stand; no ID when it has none.
func (s *Server) lastRun(ctx context.Context,
	stand string) (history.Run, error) {
	runs, err := s.store.Runs(ctx, history.RunFilter{Stand: stand, Limit: 1})
	if err != nil || len(runs) == 0 {
		return history.Run{}, err
	}
	return runs[0], nil
}
