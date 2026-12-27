package mockserver

import (
	"errors"
	"fmt"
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
		return nil, http.StatusBadRequest, fmt.Errorf("read the form: %w", err)
	}
	st, err := editorStub(body)
	if errors.Is(err, errNotEditorForm) {
		return nil, http.StatusBadRequest, err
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
		return alertError(w, status, err.Error())
	}
	if _, err := u.store.Add(u.store.CurrentID(), st); err != nil {
		return alertError(w, http.StatusNotFound, err.Error())
	}
	u.sync()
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
		return alertError(w, status, err.Error())
	}
	session, id := sessionOf(u.store, r), r.PathValue("id")
	old, err := u.store.Stub(session, id)
	if err != nil {
		return alertError(w, stubStatus(err), err.Error())
	}
	body := old.Expect.Body
	hidden := body != nil && (body.Whole == nil || *body.Whole == mock.Equal(""))
	if st.Expect.Body == nil && hidden {
		st.Expect.Body = body
	}
	if _, err := u.store.Update(session, id, st); err != nil {
		return alertError(w, stubStatus(err), err.Error())
	}
	u.sync()
	return editorSaved(w)
}

// lockMock locks or unlocks one stub of the current session
// (POST /fragments/mock/{id}/lock|unlock) and answers with its card.
func (u *ui) lockMock(locked bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		changed := u.store.SetLocked([]string{r.PathValue("id")}, locked)
		if len(changed) == 0 {
			return alertError(w, http.StatusNotFound, "Mock not found")
		}
		u.sync()
		return templates.MockCard(*changed[0]).Render(r.Context(), w)
	}
}
