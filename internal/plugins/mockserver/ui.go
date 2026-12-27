package mockserver

import (
	"cmp"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"
	"github.com/assanoff/stend/internal/plugins/mockserver/templates"
)

// ui serves the HTML pages and htmx fragments of the mock server.
type ui struct {
	store      *mock.Store
	status     func() loadStatus
	sourceFile string // the git-versioned mock file (file-first); "" is off
	sync       func() // writes the session back to sourceFile; nil is off
}

// writeHTML answers with an HTML snippet.
func writeHTML(w http.ResponseWriter, status int, html string) error {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	w.WriteHeader(status)
	_, err := io.WriteString(w, html)
	return err
}

// alert renders a status line; text is escaped.
func alert(class, text string) string {
	return `<div class="alert ` + class + `">` + htmltemplate.HTMLEscapeString(text) + `</div>`
}

// sessionOf returns the session named by the "session" query parameter,
// or the current one.
func (u *ui) sessionOf(r *http.Request) string {
	if id := r.URL.Query().Get("session"); id != "" {
		return id
	}
	return u.store.CurrentID()
}

// sessionOrEmpty returns the session, or an empty one when it is unknown.
func (u *ui) sessionOrEmpty(id string) *mock.Session {
	if s, err := u.store.Session(id); err == nil {
		return s
	}
	return &mock.Session{ID: id, History: []*mock.Record{}, Mocks: []*mock.Stub{}}
}

func (u *ui) index(w http.ResponseWriter, r *http.Request) error {
	http.Redirect(w, r, "/api/mockserver/history", http.StatusFound)
	return nil
}

func (u *ui) historyPage(w http.ResponseWriter, r *http.Request) error {
	sid := u.sessionOf(r)
	f := filterState(r, sid)
	history := f.Filter().Apply(u.sessionOrEmpty(sid).History)
	return templates.HistoryPage(u.store.Sessions(), sid, history, f).Render(r.Context(), w)
}

func (u *ui) historyList(w http.ResponseWriter, r *http.Request) error {
	sid := u.sessionOf(r)
	history := filterState(r, sid).Filter().Apply(u.sessionOrEmpty(sid).History)
	return templates.HistoryList(sid, history).Render(r.Context(), w)
}

// filterState reads the history filter form.
func filterState(r *http.Request, sid string) templates.HistoryFilterState {
	q := r.URL.Query()
	limit := 200
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n <= 1000 {
		limit = n
	}
	return templates.HistoryFilterState{
		SessionID:   sid,
		PathPattern: q.Get("path"),
		Method:      strings.ToUpper(q.Get("method")),
		Status:      q.Get("status"),
		OnlyFailed:  q.Get("only_failed") == "true",
		Limit:       limit,
		ExportURL:   exportURL(sid, q),
	}
}

// exportURL links the history download with the current filters (the
// last value of each parameter) and the session.
func exportURL(sid string, q url.Values) string {
	params := url.Values{}
	for name, values := range q {
		if len(values) > 0 {
			params.Set(name, values[len(values)-1])
		}
	}
	if sid != "" {
		params.Set("session", sid)
	}
	return "/api/mockserver/history/export?" + params.Encode()
}

// historyDetail shows one record, found by its request time. A failure is a
// modal with the reason: htmx 4 swaps 4xx answers into #modal-container too.
func (u *ui) historyDetail(w http.ResponseWriter, r *http.Request) error {
	at := r.URL.Query().Get("id")
	sid := u.sessionOf(r)
	if sid == "" || at == "" {
		return u.detailFailure(w, r, http.StatusBadRequest, "Missing parameters")
	}
	s, err := u.store.Session(sid)
	if err != nil {
		return u.detailFailure(w, r, http.StatusNotFound, "Session not found")
	}
	for _, rec := range s.History {
		if rec.Request.Date.Format(time.RFC3339Nano) == at {
			return templates.HistoryDetail(*rec).Render(r.Context(), w)
		}
	}
	return u.detailFailure(w, r, http.StatusNotFound, "Entry not found")
}

// detailFailure answers the history detail with an error modal.
func (u *ui) detailFailure(w http.ResponseWriter, r *http.Request, status int, msg string) error {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	w.WriteHeader(status)
	return templates.ErrorModal("Request details", msg).Render(r.Context(), w)
}

func (u *ui) mocksPage(w http.ResponseWriter, r *http.Request) error {
	sid := u.sessionOf(r)
	stubs := u.sessionOrEmpty(sid).Mocks
	return templates.MocksPage(u.store.Sessions(), sid, stubs).Render(r.Context(), w)
}

func (u *ui) mocksList(w http.ResponseWriter, r *http.Request) error {
	stubs := u.sessionOrEmpty(u.sessionOf(r)).Mocks
	return templates.MocksList(stubs).Render(r.Context(), w)
}

// mockEditor renders the editor for the stub given by "id", or an empty
// one.
func (u *ui) mockEditor(w http.ResponseWriter, r *http.Request) error {
	var st *mock.Stub
	if id := r.URL.Query().Get("id"); id != "" {
		st, _ = u.store.Stub(u.sessionOf(r), id)
	}
	return templates.MockEditor(st).Render(r.Context(), w)
}

func (u *ui) visualizePage(w http.ResponseWriter, r *http.Request) error {
	sid := u.sessionOf(r)
	return templates.VisualizePage(u.store.Sessions(), sid).Render(r.Context(), w)
}

func (u *ui) sessionsList(w http.ResponseWriter, r *http.Request) error {
	sid := u.sessionOf(r)
	return templates.SessionsListItems(u.store.Sessions(), sid).Render(r.Context(), w)
}

func (u *ui) sessionSummary(w http.ResponseWriter, r *http.Request) error {
	return templates.SessionSummaryInner(u.store.Summaries()).Render(r.Context(), w)
}

// verifySummary renders only the inner report (the innerHTML of
// #verify-summary). It sets no HX-Trigger: the panel is refreshed by the
// form response itself, and a trigger would loop.
func (u *ui) verifySummary(w http.ResponseWriter, r *http.Request) error {
	rep, err := u.store.Verify(r.URL.Query().Get("session"))
	if err != nil {
		return writeHTML(w, http.StatusNotFound, alert("alert-error", err.Error()))
	}
	return templates.VerifySummaryInner(&rep).Render(r.Context(), w)
}

func (u *ui) initialStatus(w http.ResponseWriter, _ *http.Request) error {
	if u.status == nil {
		return writeHTML(w, http.StatusOK, "")
	}
	st := u.status()
	if strings.TrimSpace(st.Message) == "" {
		return writeHTML(w, http.StatusOK, "")
	}
	class := "alert-success"
	if !st.Success {
		class = "alert-error"
	}
	return writeHTML(w, http.StatusOK, alert(class, st.Message))
}

func (u *ui) importModal(w http.ResponseWriter, r *http.Request) error {
	return templates.ImportSessionsModal().Render(r.Context(), w)
}

// importSessions replaces all sessions with an uploaded or pasted export
// (YAML or JSON).
func (u *ui) importSessions(w http.ResponseWriter, r *http.Request) error {
	data, err := importPayload(r)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, errNoPayload) {
			msg = "Upload a file or paste the data"
		}
		return templates.ImportResult(msg, false).Render(r.Context(), w)
	}
	var sessions []*mock.Session
	if yaml.Unmarshal(data, &sessions) != nil {
		sessions = nil
		if codec.Unmarshal(data, &sessions) != nil {
			return templates.ImportResult("Failed to parse the payload", false).
				Render(r.Context(), w)
		}
	}
	sessions = slices.DeleteFunc(sessions, func(s *mock.Session) bool {
		return s == nil
	})
	if len(sessions) == 0 {
		return templates.ImportResult("Empty session list", false).Render(r.Context(), w)
	}
	u.store.Import(sessions)
	w.Header().Set("HX-Trigger", "session-data-updated")
	return templates.ImportResult("Sessions imported", true).Render(r.Context(), w)
}

var errNoPayload = errors.New("no file and no pasted text")

// importPayload returns the uploaded file, or else the pasted text.
func importPayload(r *http.Request) ([]byte, error) {
	if file, header, err := r.FormFile("file"); err == nil && header != nil {
		defer file.Close()
		return io.ReadAll(file)
	}
	text := r.FormValue("payload")
	if strings.TrimSpace(text) == "" {
		return nil, errNoPayload
	}
	return []byte(text), nil
}

// mocksSource renders the raw YAML tab with the source file. With
// file-first off it shows a hint instead.
func (u *ui) mocksSource(w http.ResponseWriter, r *http.Request) error {
	text, err := readSourceText(u.sourceFile)
	if err != nil {
		return writeHTML(w, http.StatusInternalServerError, alert("alert-error",
			"Failed to read mocks.yml: "+err.Error()))
	}
	return templates.MocksSource(u.sourceFile, text, u.sourceFile == "").Render(r.Context(), w)
}

// saveSource writes the raw YAML from the tab to the source file and
// reloads the current session from it. Text that does not parse leaves
// the file untouched.
func (u *ui) saveSource(w http.ResponseWriter, r *http.Request) error {
	if u.sourceFile == "" {
		return writeHTML(w, http.StatusOK, alert("alert-error",
			"File-first is not configured: STEND_INITIAL_MOCKS is empty"))
	}
	text := []byte(r.FormValue("raw"))
	if len(text) == 0 {
		var err error
		if text, err = io.ReadAll(r.Body); err != nil {
			return writeHTML(w, http.StatusOK, alert("alert-error", "Failed to read the payload"))
		}
	}
	stubs, err := decodeSource(text)
	if err != nil {
		return writeHTML(w, http.StatusConflict, alert("alert-error",
			"YAML did not parse: "+err.Error()))
	}
	if err := writeSourceText(u.sourceFile, text); err != nil {
		return writeHTML(w, http.StatusOK, alert("alert-error",
			"Failed to write the file: "+err.Error()))
	}
	return u.replaceMocks(w, text, stubs, "mocks.yml saved and reloaded")
}

// reloadSource replaces the stubs of the current session with the source
// file, dropping runtime edits in favour of the git version. A file that does
// not parse leaves the session as it is.
func (u *ui) reloadSource(w http.ResponseWriter, _ *http.Request) error {
	if u.sourceFile == "" {
		return writeHTML(w, http.StatusOK, alert("alert-error", "File-first is not configured"))
	}
	text, err := os.ReadFile(u.sourceFile)
	if err != nil {
		return writeHTML(w, http.StatusOK, alert("alert-error",
			"Failed to read mocks.yml: "+err.Error()))
	}
	stubs, err := decodeSource(text)
	if err != nil {
		return writeHTML(w, http.StatusConflict, alert("alert-error",
			"Failed to read mocks.yml: "+err.Error()))
	}
	return u.replaceMocks(w, text, stubs, "Reloaded from mocks.yml")
}

// replaceMocks replaces the stubs of the current session with those decoded
// from text, the source file, and answers that it is done. A stub that is not
// valid is skipped, as at the start of a stand. The answer is then a 409 with
// its line and the reason, so that a script does not take the file for loaded.
func (u *ui) replaceMocks(w http.ResponseWriter, text []byte, stubs []*mock.Stub, done string) error {
	if err := u.store.Replace(u.store.CurrentID(), stubs); err != nil {
		return writeHTML(w, http.StatusOK, alert("alert-error", err.Error()))
	}
	w.Header().Set("HX-Trigger", "session-data-updated")
	if _, _, err := parseSource(string(text)); err != nil {
		return writeHTML(w, http.StatusConflict,
			alert("alert-error", done+", but not whole: "+err.Error()))
	}
	return writeHTML(w, http.StatusOK,
		alert("alert-success alert-transient", "✓ "+done))
}

// visualization renders the request flow of a session as a Mermaid graph.
func (u *ui) visualization(w http.ResponseWriter, r *http.Request) error {
	sid := u.sessionOf(r)
	q := r.URL.Query()
	view := templates.VisualizationViewModel{
		SessionID:  sid,
		SrcHeader:  cmp.Or(q.Get("src"), "X-Flow-Source"),
		DestHeader: cmp.Or(q.Get("dest"), "X-Flow-Dest"),
	}
	if s, err := u.store.Session(sid); err == nil {
		view.HasData = len(s.History) > 0
		view.SessionName = s.Name
		view.RequestCount = len(s.History)
		view.AvailableHeaders = popularHeaders(s.History)
		view.Graph, view.Nodes, view.ProxyCount = mermaid(s, view.SrcHeader)
	}
	return templates.Visualization(view).Render(r.Context(), w)
}

// mermaid draws the history as a left-to-right Mermaid graph: caller to
// mock server and back for every record, plus the upstream hop of
// forwarding stubs. It returns the graph, the sorted node labels and the
// number of forwarded records.
func mermaid(s *mock.Session, srcHeader string) (string, []string, int) {
	if len(s.History) == 0 {
		return "", nil, 0
	}
	stubs := make(map[string]*mock.Stub, len(s.Mocks))
	for _, st := range s.Mocks {
		if st.Meta != nil {
			stubs[st.Meta.ID] = st
		}
	}
	var b strings.Builder
	b.WriteString("graph LR\n")
	ids := map[string]string{}
	declared := map[string]bool{}
	node := func(label string) string {
		id, ok := ids[label]
		if !ok {
			id = fmt.Sprintf("N%d", len(ids)+1)
			ids[label] = id
		}
		if !declared[id] {
			declared[id] = true
			fmt.Fprintf(&b, "    %s[\"%s\"]\n", id, label)
		}
		return id
	}
	proxied := 0
	for _, rec := range s.History {
		caller := cmp.Or(rec.Request.Headers.Get(srcHeader), "Client")
		from, server := node(caller), node("MockServer")
		edge := strings.TrimSpace(rec.Request.Method + " " + rec.Request.Path)
		fmt.Fprintf(&b, "    %s -->|%s| %s\n", from, edge, server)
		fmt.Fprintf(&b, "    %s -->|%d| %s\n", server, rec.Response.Status, from)
		st := stubs[rec.Hit.MockID]
		if rec.Hit.MockID != "" && st != nil && st.Forward != nil {
			proxied++
			upstream := node(st.Forward.Host)
			fmt.Fprintf(&b, "    %s -->|proxy| %s\n", server, upstream)
			fmt.Fprintf(&b, "    %s -->|response| %s\n", upstream, server)
		}
	}
	return b.String(), slices.Sorted(maps.Keys(ids)), proxied
}

// popularHeaders returns up to ten request header names, the most frequent
// first (ties by name).
func popularHeaders(history []*mock.Record) []string {
	counts := map[string]int{}
	for _, rec := range history {
		for name := range rec.Request.Headers {
			counts[name]++
		}
	}
	names := slices.Collect(maps.Keys(counts))
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(counts[b]-counts[a], strings.Compare(a, b))
	})
	return names[:min(len(names), 10)]
}
