package mockserver

import (
	"errors"
	"io"
	"net/http"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/plugins/mockserver/templates"
)

// The mock editor and the lock buttons of the mock cards post to UI routes
// of their own rather than to the admin API: the editor sends its flat form
// (see editorStub), which PUT /mocks/{id} does not read — it takes a stub in
// the file format — and the API lock routes take a bare JSON array of IDs,
// which an htmx form cannot send. These routes answer with HTML for htmx and
// leave the API untouched.

// editorFailure answers a rejected editor form with an alert for the error
// box of the editor. htmx 4 swaps 4xx/5xx responses too, so the message
// shows up next to the form.
func editorFailure(w http.ResponseWriter, status int, err error) error {
	return writeHTML(w, status, alert("alert-error", err.Error()))
}

// editorSaved answers a saved editor form: an empty body (the editor closes)
// and a trigger that refreshes the mock list and the session views.
func editorSaved(w http.ResponseWriter) error {
	w.Header().Set("HX-Trigger", "session-data-updated")
	return writeHTML(w, http.StatusOK, "")
}

// editorRequest reads the stub described by the posted editor form.
func editorRequest(r *http.Request) (*mock.Stub, int, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, http.StatusBadRequest, errors.New("failed to read the form")
	}
	st, err := editorStub(body)
	if errors.Is(err, errNotEditorForm) {
		return nil, http.StatusBadRequest, errors.New("not a mock editor form")
	}
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	if err := st.Prepare(); err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	return st, http.StatusOK, nil
}

// createMock adds the stub of the editor form to the current session
// (POST /fragments/mock).
func (u *ui) createMock(w http.ResponseWriter, r *http.Request) error {
	st, status, err := editorRequest(r)
	if err != nil {
		return editorFailure(w, status, err)
	}
	if _, err := u.store.Add(u.store.CurrentID(), st); err != nil {
		return editorFailure(w, http.StatusNotFound, err)
	}
	u.synced()
	return editorSaved(w)
}

// updateMock replaces a stub of the current session with the editor form
// (PUT /fragments/mock/{id}). The store keeps the stub's identity and hits; the
// quota and the lock flag come from the form. The form has no inputs for
// conditions on body fields, and shows "equal to an empty string" as none:
// these stay unless it sets a body condition.
func (u *ui) updateMock(w http.ResponseWriter, r *http.Request) error {
	st, status, err := editorRequest(r)
	if err != nil {
		return editorFailure(w, status, err)
	}
	session, id := u.sessionOf(r), r.PathValue("id")
	old, err := u.store.Stub(session, id)
	if err != nil {
		return editorFailure(w, stubStatus(err), err)
	}
	if body := old.Expect.Body; st.Expect.Body == nil && body != nil &&
		(body.Whole == nil || *body.Whole == mock.Equal("")) {
		st.Expect.Body = body
	}
	if _, err := u.store.Update(session, id, st); err != nil {
		return editorFailure(w, stubStatus(err), err)
	}
	u.synced()
	return editorSaved(w)
}

// lockMock locks or unlocks one stub of the current session
// (POST /fragments/mock/{id}/lock|unlock) and answers with its card.
func (u *ui) lockMock(locked bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		changed := u.store.SetLocked([]string{r.PathValue("id")}, locked)
		if len(changed) == 0 {
			return writeHTML(w, http.StatusNotFound, alert("alert-error", "Mock not found"))
		}
		u.synced()
		return templates.MockCard(*changed[0]).Render(r.Context(), w)
	}
}

// synced writes the session back to the source file, when the plugin wired
// it (file-first mode).
func (u *ui) synced() {
	if u.sync != nil {
		u.sync()
	}
}
