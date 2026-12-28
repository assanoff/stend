package mockserver

import (
	"cmp"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/archive"
	"github.com/assanoff/stend/internal/mock/codec"
)

// admin implements the JSON/YAML admin endpoints over the session store.
type admin struct {
	store *mock.Store
}

// sessionOf returns the ID of the session that the "session" query parameter
// names, or of the current one.
func sessionOf(store *mock.Store, r *http.Request) string {
	if id := r.URL.Query().Get("session"); id != "" {
		return id
	}
	return store.CurrentID()
}

// queryBool reads a boolean query parameter; anything unparsable is false.
func queryBool(r *http.Request, name string) bool {
	v, _ := strconv.ParseBool(r.URL.Query().Get(name))
	return v
}

// attachment names the file a download is saved as: <prefix>-<id>.<ext>,
// the ID cut to eight characters, or fallback when there is no ID.
func attachment(w http.ResponseWriter, r *http.Request, prefix, id, fallback string) {
	name := fallback
	if id != "" {
		name = prefix + "-" + id[:min(len(id), 8)]
	}
	ext := "json"
	if wantsYAML(r) {
		ext = "yaml"
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+"."+ext+`"`)
}

func (a *admin) listMocks(w http.ResponseWriter, r *http.Request) error {
	sid := sessionOf(a.store, r)
	if id := r.URL.Query().Get("id"); id != "" {
		st, err := a.store.Stub(sid, id)
		if err != nil {
			return fail(http.StatusNotFound, err.Error())
		}
		return respond(w, r, []*mock.Stub{st})
	}
	stubs, err := a.store.Stubs(sid)
	if err != nil {
		return fail(http.StatusNotFound, err.Error())
	}
	return respond(w, r, stubs)
}

// addMocks stores the posted stubs in the current session and answers
// with all its stubs. A stub that is not valid refuses the request, which then
// changes nothing. "reset=true" resets first; "session=<name>" (or the
// older "newSession") starts a new session first. It returns the IDs of
// the added stubs.
func (a *admin) addMocks(w http.ResponseWriter, r *http.Request) ([]string, error) {
	stubs, err := readStubs(r)
	if err != nil {
		return nil, err
	}
	for _, st := range stubs {
		if err := st.Prepare(); err != nil {
			return nil, fail(http.StatusBadRequest, err.Error())
		}
	}
	// Only now: a request that is refused changes nothing.
	if queryBool(r, "reset") {
		a.store.Reset(false)
	}
	q := r.URL.Query()
	if name := cmp.Or(q.Get("session"), q.Get("newSession")); name != "" {
		a.store.Open(name)
	}
	sid := a.store.CurrentID()
	ids, err := a.store.Add(sid, stubs...)
	if err != nil {
		return nil, fail(http.StatusNotFound, err.Error())
	}
	all, err := a.store.Stubs(sid)
	if err != nil {
		return nil, fail(http.StatusInternalServerError, err.Error())
	}
	notifyChanged(w, r)
	return ids, respond(w, r, all)
}

// setLocked reads a list of stub IDs and locks or unlocks them.
func (a *admin) setLocked(locked bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		var ids []string
		if err := decodeBody(r, &ids); err != nil {
			return err
		}
		changed := a.store.SetLocked(ids, locked)
		notifyChanged(w, r)
		writeJSON(w, http.StatusOK, changed)
		return nil
	}
}

// stubStatus maps a store error on a stub to a status: unknown stub is
// 404, anything else 500.
func stubStatus(err error) int {
	if errors.Is(err, mock.ErrNoStub) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

func (a *admin) updateMock(w http.ResponseWriter, r *http.Request) error {
	sid := sessionOf(a.store, r)
	var next mock.Stub
	if err := decodeBody(r, &next); err != nil {
		return err
	}
	next.Quota = nil // the mock keeps its own
	updated, err := a.store.Update(sid, r.PathValue("id"), &next)
	if err != nil {
		return fail(stubStatus(err), err.Error())
	}
	notifyChanged(w, r)
	return respond(w, r, updated)
}

func (a *admin) deleteMock(w http.ResponseWriter, r *http.Request) error {
	if err := a.store.Delete(sessionOf(a.store, r), r.PathValue("id")); err != nil {
		return fail(stubStatus(err), err.Error())
	}
	notifyChanged(w, r)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *admin) verify(w http.ResponseWriter, r *http.Request) error {
	rep, err := a.store.Verify(r.URL.Query().Get("session"))
	if err != nil {
		return fail(http.StatusNotFound, err.Error())
	}
	return respond(w, r, rep)
}

// The number of records in an answer with the history.
const (
	defaultHistoryLimit = 200
	maxHistoryLimit     = 1000
)

// historyLimit reads the "limit" query parameter; without a number from 1 to
// maxHistoryLimit it is the default.
func historyLimit(q url.Values) int {
	n, err := strconv.Atoi(q.Get("limit"))
	if err != nil || n <= 0 || n > maxHistoryLimit {
		return defaultHistoryLimit
	}
	return n
}

// historyFilter reads the history query: path (a regular expression),
// method, status, only_failed and limit.
func historyFilter(r *http.Request) mock.Filter {
	q := r.URL.Query()
	f := mock.Filter{
		Path:       q.Get("path"),
		Method:     strings.ToUpper(q.Get("method")),
		OnlyFailed: queryBool(r, "only_failed"),
		Limit:      historyLimit(q),
	}
	if n, err := strconv.Atoi(q.Get("status")); err == nil {
		f.Status = n
	}
	return f
}

// filteredHistory returns the filtered history of the requested session.
func (a *admin) filteredHistory(r *http.Request) (string, []*mock.Record, error) {
	sid := sessionOf(a.store, r)
	records, err := a.store.History(sid)
	if err != nil {
		return "", nil, fail(http.StatusNotFound, err.Error())
	}
	return sid, historyFilter(r).Apply(records), nil
}

func (a *admin) history(w http.ResponseWriter, r *http.Request) error {
	_, records, err := a.filteredHistory(r)
	if err != nil {
		return err
	}
	return respond(w, r, records)
}

func (a *admin) exportHistory(w http.ResponseWriter, r *http.Request) error {
	sid, records, err := a.filteredHistory(r)
	if err != nil {
		return err
	}
	attachment(w, r, "history", sid, "history")
	return respond(w, r, records)
}

// historyFlow answers the history as sequence diagram steps. An optional
// JSON body names the caller and target headers.
func (a *admin) historyFlow(w http.ResponseWriter, r *http.Request) error {
	sess, err := a.store.Session(sessionOf(a.store, r))
	if err != nil {
		return fail(http.StatusNotFound, err.Error())
	}
	var opts mock.FlowOptions
	err = codec.DecodeFirst(r.Body, &opts)
	if err != nil && !errors.Is(err, io.EOF) {
		return fail(http.StatusBadRequest, err.Error())
	}
	return respond(w, r, mock.Flow(sess, opts))
}

func (a *admin) sessions(w http.ResponseWriter, r *http.Request) error {
	return respond(w, r, a.store.Sessions())
}

func (a *admin) summaries(w http.ResponseWriter, r *http.Request) error {
	return respond(w, r, a.store.Summaries())
}

func (a *admin) newSession(w http.ResponseWriter, r *http.Request) error {
	s := a.store.Open(r.URL.Query().Get("name"))
	return respond(w, r, s.Summary)
}

func (a *admin) renameSession(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	s, err := a.store.Rename(body.ID, body.Name)
	if err != nil {
		return fail(http.StatusNotFound, err.Error())
	}
	return respond(w, r, s.Summary)
}

func (a *admin) importSessions(w http.ResponseWriter, r *http.Request) error {
	var sessions []*mock.Session
	if err := decodeJSON(r, &sessions); err != nil {
		return err
	}
	if err := replaceSessions(a.store, sessions); err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	return respond(w, r, a.store.Summaries())
}

// replaceSessions replaces the sessions of store with imported ones, or none
// of them when the archive cannot keep one under its id.
func replaceSessions(store *mock.Store, sessions []*mock.Session) error {
	for _, s := range sessions {
		if s == nil { // Import drops it
			continue
		}
		if err := archive.CheckID(s.ID); err != nil {
			return err
		}
	}
	store.Import(sessions)
	return nil
}

func (a *admin) exportSessions(w http.ResponseWriter, r *http.Request) error {
	id := r.URL.Query().Get("session")
	var export []*mock.Session
	if id == "" {
		export = a.store.Sessions()
	} else {
		s, err := a.store.Session(id)
		if err != nil {
			return fail(http.StatusNotFound, err.Error())
		}
		export = append(export, s)
	}
	attachment(w, r, "session", id, "sessions")
	return respond(w, r, export)
}

func (a *admin) reset(w http.ResponseWriter, r *http.Request) error {
	a.store.Reset(queryBool(r, "force"))
	writeJSON(w, http.StatusOK, map[string]string{"message": "Reset successful"})
	return nil
}
