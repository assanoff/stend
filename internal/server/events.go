package server

// Live events for the pages: GET /events streams, as server-sent events,
// the HTML fragments that htmx 4 swaps into a page while the history
// changes (hx-sse:connect of internal/ui/assets/hx-sse.js). The history is
// written by other processes, stend suite in a terminal, so the server
// polls it: one poller reads what was written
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
//	<section hx-sse:connect="/events?run=<id>">
//	  <div data-sse-status>runStatus</div>
//	  <div data-sse-inputs>runInputs</div>
//	  <div data-sse-files>runFileLinks</div>
//	  <div data-sse-results>runResults</div>
//	</section>
//
//   - at the start: the parts status, inputs, files and results
//     (sse.Part, the inner HTML of the element marked data-sse-<part>);
//   - when the run is written: the parts of the run that changed.
//
// The page renders the parts of the messages the stream starts with
// (runStream.start).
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
//   - when a run of the list is written: its row, <tr id="run-<id>"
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
//     is written, or the latest run of its stand is another one or has
//     another status, with the state of its stand looked up again; and
//     when the state of its stand changed, which the stream looks up for
//     every stand once stateEvery, since stend up and stend down in a
//     terminal write nothing.
//
// The lists are tables, so a list is swapped as its <tbody> and a row as
// its <tr>, never inside the <div> of sse.Part: the HTML parser drops a
// <tr> found in a <div>. The connecting element of a list is hidden. No
// connecting element has a target: every message is only out-of-band swaps.
// hx-config="sse.reconnectMaxDelay:5s" on the connecting element brings
// a page back soon after the server restarts.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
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
	// stateEvery is how often the stream of the environments page looks up
	// the states of its stands again: stend up and stend down in a
	// terminal change them without a write to the history.
	stateEvery = 15 * time.Second
)

// The parts of the run page that its stream fills (sse.Part): the elements
// marked data-sse-status, data-sse-inputs, data-sse-files and
// data-sse-results.
const (
	partStatus  = "status"
	partInputs  = "inputs"
	partFiles   = "files"
	partResults = "results"
)

// errStopping refuses a stream when the server stops.
var errStopping = errors.New("stend server is stopping")

// batch is what one poll found written: runs, without their results, and
// environments, each once, by the time of its latest write. A batch may be
// empty: every poll hands one out, so the stream of the environments page
// also looks up the states of its stands while nothing is written.
type batch struct {
	runs []history.Run
	envs []history.Env
}

// hub polls the history while a stream listens and hands every batch to
// every stream. A stream that falls behind is cut off, so a slow page
// holds up neither the poller nor the other pages. The poller starts with
// the first stream and stops with the last. The server closes the hub
// before the graceful stop of its HTTP server, which would otherwise wait
// on every open page.
type hub struct {
	ctx   context.Context // of the pollers, which outlive a stream; never ends
	store *history.Store
	log   *slog.Logger
	// interrupt marks the runs whose process went away interrupted.
	interrupt func(context.Context) error
	// read reads what was written since a cursor: Store.Changed.
	read       func(context.Context, history.Cursor) (history.Changes, error)
	every      time.Duration // pollEvery
	sweepEvery time.Duration // sweepEvery
	ping       time.Duration // streamPing
	buffer     int           // streamBuffer

	mu     sync.Mutex
	subs   map[chan batch]struct{}
	stop   context.CancelFunc // stops the poller; nil while none runs
	closed bool
	polls  sync.WaitGroup // the pollers, the stopped ones that still end
}

// newHub returns a hub of the history store that logs to log, and marks
// the runs whose process went away interrupted with interrupt. It works on
// after ctx ends, until close.
func newHub(ctx context.Context, store *history.Store, log *slog.Logger, interrupt func(context.Context) error) *hub {
	return &hub{
		ctx:        context.WithoutCancel(ctx),
		store:      store,
		log:        log,
		interrupt:  interrupt,
		read:       store.Changed,
		every:      pollEvery,
		sweepEvery: sweepEvery,
		ping:       streamPing,
		buffer:     streamBuffer,
		subs:       map[chan batch]struct{}{},
	}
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
		pctx, cancel := context.WithCancel(h.ctx)
		h.stop = cancel
		h.polls.Go(func() { h.poll(pctx, cur) })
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

// poll reads what was written from cur on, every h.every, until ctx ends,
// and hands it out; every h.sweepEvery it first marks the runs whose
// process went away interrupted. An error is logged once until the next
// read that goes well, and the poll goes on.
func (h *hub) poll(ctx context.Context, cur history.Cursor) {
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
		if time.Since(swept) >= h.sweepEvery {
			swept = time.Now()
			h.logOnce(ctx, &sweepErr, "Failed to interrupt the runs whose "+
				"process went away", h.interrupt(ctx))
		}
		changes, err := h.read(ctx, cur)
		h.logOnce(ctx, &readErr, "Failed to read the history", err)
		if err != nil {
			continue
		}
		cur = changes.Next
		h.send(ctx, seen.fresh(changes))
	}
}

// logOnce logs err with msg unless it is the error last logged, whose
// text last holds; nil clears last. Nothing is logged once ctx ends.
func (h *hub) logOnce(ctx context.Context, last *string, msg string, err error) {
	switch {
	case err == nil:
		*last = ""
	case ctx.Err() == nil && err.Error() != *last:
		*last = err.Error()
		h.log.WarnContext(ctx, msg, "error", err)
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

// fresh returns the rows of changes that were not handed out as they are,
// and keeps those of the millisecond of changes.Next.
func (rp *repeats) fresh(changes history.Changes) batch {
	var b batch
	runs := map[string]history.Run{}
	for _, r := range changes.Runs {
		if old, ok := rp.runs[r.ID]; !ok || !reflect.DeepEqual(old, r) {
			b.runs = append(b.runs, r)
		}
		if r.UpdatedAt.Equal(changes.Next.Runs) {
			runs[r.ID] = r
		}
	}
	envs := map[string]history.Env{}
	for _, e := range changes.Envs {
		if old, ok := rp.envs[e.ID]; !ok || old != e {
			b.envs = append(b.envs, e)
		}
		if e.UpdatedAt.Equal(changes.Next.Envs) {
			envs[e.ID] = e
		}
	}
	rp.runs, rp.envs = runs, envs
	return b
}

// message is one message of a stream: the markup of a part of the run
// page, the inner HTML of the element marked data-sse-<part> (sse.Part), or,
// without a part, out-of-band swaps of their own (sse.Message).
type message struct {
	part   string
	markup string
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
	ping := time.NewTicker(s.hub.ping)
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
					s.log.WarnContext(ctx, "Live events stream ended",
						"url", r.URL.String(), "error", err)
				}
				return
			}
			writeMessages(w, rc, msgs)
		case <-ping.C:
			// A write that finds the connection gone ends ctx.
			_, _ = fmt.Fprint(w, ": ping\n\n")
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
func writeMessages(w http.ResponseWriter, rc *http.ResponseController, msgs []message) {
	for _, m := range msgs {
		if m.part != "" {
			sse.Part(w, rc, m.part, m.markup)
		} else {
			sse.Message(w, rc, m.markup)
		}
	}
}

// runStream is the stream of the page of the run id: the parts of the run
// (runParts).
type runStream struct {
	s     *Server
	id    string
	run   history.Run       // the run as the page shows it
	shown map[string]string // the markup of the parts the page shows
}

// start returns the parts of the run; an unknown run is
// history.ErrNotFound.
func (st *runStream) start(ctx context.Context) ([]message, error) {
	run, err := st.s.store.Run(ctx, st.id)
	if err != nil {
		return nil, err
	}
	st.shown = map[string]string{}
	return st.parts(run), nil
}

// update returns the parts of the run that changed when b writes it.
func (st *runStream) update(ctx context.Context, b batch) ([]message, error) {
	written := func(r history.Run) bool { return r.ID == st.id }
	if !slices.ContainsFunc(b.runs, written) {
		return nil, nil
	}
	run, err := st.s.store.Run(ctx, st.id)
	if err != nil {
		return nil, err
	}
	return st.parts(run), nil
}

// parts returns the parts of the run that differ from those the page
// shows.
func (st *runStream) parts(run history.Run) []message {
	st.run = run
	var msgs []message
	for _, m := range runParts(run, st.s.keptFiles(run.ID)) {
		if old, ok := st.shown[m.part]; ok && old == m.markup {
			continue
		}
		st.shown[m.part] = m.markup
		msgs = append(msgs, m)
	}
	return msgs
}

// runsStream is the stream of the runs page: the runs of its filter.
type runsStream struct {
	s      *Server
	filter history.RunFilter
	ids    []string               // the runs the page shows, in order
	runs   map[string]history.Run // the same, as last written
	rows   map[string]string      // the rows of the runs the page shows
}

// start returns the whole list.
func (st *runsStream) start(ctx context.Context) ([]message, error) {
	runs, err := st.s.store.Runs(ctx, st.filter)
	if err != nil {
		return nil, err
	}
	st.ids = make([]string, len(runs))
	st.runs = make(map[string]history.Run, len(runs))
	st.rows = make(map[string]string, len(runs))
	for i, r := range runs {
		st.ids[i], st.runs[r.ID] = r.ID, r
		st.rows[r.ID] = runRow(r, true)
	}
	return []message{{markup: runsBody(runs, true)}}, nil
}

// update returns the rows of the runs b writes that differ from those the
// page shows. A run b brings into the filter, a new one, gives the whole
// list again.
func (st *runsStream) update(ctx context.Context, b batch) ([]message, error) {
	for _, r := range b.runs {
		if _, ok := st.runs[r.ID]; ok {
			st.runs[r.ID] = r
			continue
		}
		if st.matches(r) {
			return st.start(ctx)
		}
	}
	return changedRows(st.rows, st.ids, func(id string) string {
		return runRow(st.runs[id], true)
	}), nil
}

// changedRows returns a message of the rows of ids, as row renders them, that
// differ from those the page shows, and keeps them in shown; no message when
// none does.
func changedRows(shown map[string]string, ids []string, row func(id string) string) []message {
	var out strings.Builder
	for _, id := range ids {
		if markup := row(id); markup != shown[id] {
			shown[id] = markup
			out.WriteString(markup)
		}
	}
	if out.Len() == 0 {
		return nil
	}
	return []message{{markup: out.String()}}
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
	// looked is when the states of all the stands were last looked up.
	looked time.Time
}

// start returns the whole list, looking up the state of every stand.
func (st *envsStream) start(ctx context.Context) ([]message, error) {
	views, err := st.s.allEnvViews(ctx)
	if err != nil {
		return nil, err
	}
	st.views = make(map[string]envView, len(views))
	st.rows = make(map[string]string, len(views))
	for _, v := range views {
		st.views[v.env.ID] = v
		st.rows[v.env.ID] = envRow(v, true)
	}
	st.looked = time.Now()
	return []message{{markup: envsBody(views, true)}}, nil
}

// update returns the rows that differ from those the page shows, once the
// environments that b or the time may have changed (changed) are looked up
// again. An environment new to the list gives the whole list again.
func (st *envsStream) update(ctx context.Context, b batch) ([]message, error) {
	for _, e := range b.envs {
		if _, ok := st.views[e.ID]; !ok {
			return st.start(ctx)
		}
	}
	lookup, err := st.changed(ctx, b)
	if err != nil {
		return nil, err
	}
	views, err := st.s.envViews(ctx, lookup)
	if err != nil {
		return nil, err
	}
	for _, v := range views {
		st.views[v.env.ID] = v
	}
	if len(views) == len(st.views) {
		st.looked = time.Now()
	}
	ids := slices.Sorted(maps.Keys(st.views))
	return changedRows(st.rows, ids, func(id string) string {
		return envRow(st.views[id], true)
	}), nil
}

// changed returns the environments whose stands are looked up again, by id,
// which is what costs: those that b writes and those whose latest run b
// changes into another run or another status, and, every stateEvery, all,
// since stend up and stend down in a terminal change them without a write.
// The latest run of the others is kept as b writes it.
func (st *envsStream) changed(ctx context.Context, b batch) ([]history.Env, error) {
	envs := map[string]history.Env{}
	for _, e := range b.envs {
		if st.views[e.ID].env != e {
			envs[e.ID] = e
		}
	}
	for _, r := range b.runs {
		v, ok := st.views[r.Stand]
		if _, found := envs[r.Stand]; !ok || found {
			continue
		}
		last, err := st.s.lastRun(ctx, r.Stand)
		if err != nil {
			return nil, err
		}
		if last.ID != v.last.ID || last.Status != v.last.Status {
			envs[r.Stand] = v.env
			continue
		}
		v.last = last
		st.views[r.Stand] = v
	}
	if time.Since(st.looked) >= st.s.stateEvery {
		for id, v := range st.views {
			if _, ok := envs[id]; !ok {
				envs[id] = v.env
			}
		}
	}
	var sorted []history.Env
	for _, id := range slices.Sorted(maps.Keys(envs)) {
		sorted = append(sorted, envs[id])
	}
	return sorted, nil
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
func (s *Server) envViews(ctx context.Context, envs []history.Env) ([]envView, error) {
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
func (s *Server) lastRun(ctx context.Context, stand string) (history.Run, error) {
	runs, err := s.store.Runs(ctx, history.RunFilter{Stand: stand, Limit: 1})
	if err != nil || len(runs) == 0 {
		return history.Run{}, err
	}
	return runs[0], nil
}
