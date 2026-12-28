package hurl

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/plugins/hurl/templates"
	"github.com/assanoff/stend/internal/projectfile"
)

// suiteNameRE matches a valid suite name: a single segment (no separators/`..`),
// following the NN.name convention (letters/digits/._-).
var suiteNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// writeJSON writes a JSON response with the given status code.
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// jsonError answers with status and {"ok": false, "error": msg}.
func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}

// alertError writes msg as the error alert of a fragment. Here and in the other
// fragments the error of the write is dropped: it says that the client has gone,
// and nobody is left to tell.
func alertError(w io.Writer, msg string) {
	_, _ = fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(msg))
}

// textHash names the text of a file, so that an editor can say which one it had.
func textHash(text []byte) string {
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

// errChanged is the error of an editor whose text is not the one on disk.
var errChanged = errors.New("the file has changed since it was opened here:" +
	" open it again, your text is not saved")

// checkUnchanged returns errChanged when the file at path is not the text that
// hash names any more: somebody edited or removed it, in an IDE say. A client
// that gives no hash writes over whatever is there.
func checkUnchanged(path, hash string) error {
	if hash == "" {
		return nil
	}
	text, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return errChanged
	}
	if err != nil {
		return err
	}
	if textHash(text) != hash {
		return errChanged
	}
	return nil
}

// unchanged is checkUnchanged for a handler: it answers the error, 409 for
// errChanged, and reports whether the handler goes on.
func unchanged(w http.ResponseWriter, path, hash string) bool {
	err := checkUnchanged(path, hash)
	switch {
	case errors.Is(err, errChanged):
		jsonError(w, http.StatusConflict, err.Error())
	case err != nil:
		jsonError(w, http.StatusInternalServerError, err.Error())
	}
	return err == nil
}

// save validates the path (inside <serviceDir>/tests, .hurl), runs hurlfmt
// --check and writes the file atomically (POST /api/hurl/save, JSON {service,
// path, content, hash}). hash names the text the editor had opened; the answer
// has the one of the new text.
func (m *module) save(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Path    string `json:"path"`
		Content string `json:"content"`
		Hash    string `json:"hash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "malformed JSON")
		return
	}
	dir, err := m.serviceDir(req.Service)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	clean, err := m.validatePath(dir, req.Path)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	ok, diag, err := hurlcore.CheckContent(r.Context(), req.Content)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": "hurlfmt --check failed", "diag": diag})
		return
	}
	if !unchanged(w, clean, req.Hash) {
		return
	}
	if err := projectfile.Write(clean, []byte(req.Content)); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": clean,
		"hash": textHash([]byte(req.Content))})
}

// stepSave replaces one step of a file (POST /api/hurl/step, JSON {service, path,
// index, content, hash}): it rereads the file, finds the step's line range via
// ParseSteps, splices the new text in and writes atomically. hash names the text
// the page was made of: in another one index may be another step. Returns the
// updated entry-view fragment (htmx swap of #hurl-main).
func (m *module) stepSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Path    string `json:"path"`
		Index   int    `json:"index"`
		Content string `json:"content"`
		Hash    string `json:"hash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "malformed JSON")
		return
	}
	svc, err := m.serviceByName(req.Service)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	clean, err := m.validateFile(svc.Dir, req.Path)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Validate the step's hurl before writing (a pure syntax check via hurlfmt,
	// tolerant to formatting). Invalid input is not written: otherwise, e.g.,
	// unbalanced braces break the split into steps. diag holds the error's line:column.
	_, diag, err := hurlcore.FormatContent(r.Context(), req.Content)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if diag != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": "invalid hurl", "diag": diag})
		return
	}
	if !unchanged(w, clean, req.Hash) {
		return
	}
	orig, err := os.ReadFile(clean)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	pf := hurlcore.ParseSteps(string(orig))
	if req.Index < 0 || req.Index >= len(pf.Steps) {
		jsonError(w, http.StatusBadRequest, "step not found")
		return
	}
	st := pf.Steps[req.Index]
	lines := strings.Split(string(orig), "\n")
	if st.StartLine < 1 || st.EndLine > len(lines) {
		jsonError(w, http.StatusConflict, "step range is stale, reload the page")
		return
	}
	out := make([]string, 0, len(lines))
	out = append(out, lines[:st.StartLine-1]...)
	out = append(out, strings.Split(req.Content, "\n")...)
	out = append(out, lines[st.EndLine:]...)
	if err := projectfile.Write(clean, []byte(strings.Join(out, "\n"))); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Re-render the entry view with fresh steps (ranges/indexes recomputed).
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.EntryView(m.entryData(svc, clean)).Render(r.Context(), w)
}

// check runs hurlfmt --check on the content (POST /api/hurl/check, JSON {content}).
func (m *module) check(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "malformed JSON")
		return
	}
	ok, diag, err := hurlcore.CheckContent(r.Context(), req.Content)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "diag": diag})
}

// format canonicalizes the content via hurlfmt (POST /api/hurl/format, JSON {content}).
func (m *module) format(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "malformed JSON")
		return
	}
	formatted, diag, err := hurlcore.FormatContent(r.Context(), req.Content)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if diag != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "diag": diag})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "formatted": formatted})
}

// editPage renders the file editor page (GET /api/hurl/edit?service=&path=).
func (m *module) editPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(r)
	if err != nil {
		_ = templates.EditError(err.Error()).Render(r.Context(), w)
		return
	}
	clean, err := m.validateFile(svc.Dir, r.URL.Query().Get("path"))
	if err != nil {
		_ = templates.EditError(err.Error()).Render(r.Context(), w)
		return
	}
	content, err := os.ReadFile(clean)
	if err != nil {
		_ = templates.EditError(err.Error()).Render(r.Context(), w)
		return
	}
	view := editView(svc.Name, clean, content)
	// An htmx request from the entry view gets a fragment for #hurl-main (the
	// tree stays); a direct link gets the whole page.
	if r.Header.Get("HX-Request") != "" {
		_ = templates.EditPane(view).Render(r.Context(), w)
		return
	}
	_ = templates.EditPage(view).Render(r.Context(), w)
}

// editView is the editor of the file at path, whose text is content.
func editView(service, path string, content []byte) templates.EditView {
	return templates.EditView{
		Service: service, Path: path, Name: filepath.Base(path),
		Content: string(content), Hash: textHash(content),
	}
}

// fileNameRE matches a valid test file name: a segment of letters/digits/._-
// (the NN.name convention); the .hurl suffix is added automatically if missing.
var fileNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// newFileSkeleton is the template for a new .hurl: a description header + one
// named step (a heading comment per the ParseSteps convention), valid for hurlfmt.
const newFileSkeleton = `# Test file title.
# A short description of the scenario.

# ============================================================
# Step 0: example request
#
# Replace the URL/asserts with real ones (see the other files in the suite).
GET https://example.com
HTTP 200
`

// promptAnswer returns the hx-prompt answer of an htmx request. The htmx 4
// hx-prompt extension sends it in the HX-Prompt header URI-encoded
// (encodeURI); a value that does not decode is used as is.
func promptAnswer(r *http.Request) string {
	v := r.Header.Get("HX-Prompt")
	if dec, err := url.PathUnescape(v); err == nil {
		v = dec
	}
	return strings.TrimSpace(v)
}

// createSuite creates the suite directory <serviceDir>/tests/<name>
// (POST /api/hurl/suite?service=<name>, the name comes from the HX-Prompt header).
// Returns an HTML fragment for #hurl-main and HX-Trigger:hurl-refresh-nav (the
// navigation re-renders itself from a fresh /api/hurl/nav fragment).
func (m *module) createSuite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	name := promptAnswer(r)
	if !suiteNameRE.MatchString(name) {
		alertError(w, "invalid suite name (letters/digits/._-, e.g. 10.my-suite)")
		return
	}
	sd, err := m.serviceDir(r.URL.Query().Get("service"))
	if err != nil {
		alertError(w, err.Error())
		return
	}
	dir := filepath.Join(sd, "tests", name)
	if _, err := os.Stat(dir); err == nil {
		alertError(w, "suite already exists: "+name)
		return
	}
	if err := projectfile.MkdirAll(dir); err != nil {
		alertError(w, err.Error())
		return
	}
	w.Header().Set("HX-Trigger", "hurl-refresh-nav")
	_, _ = fmt.Fprintf(w, `<div class="empty-state"><div class="empty-state-text">suite <b>%s</b> created — pick it on the left and add a test file with the + button of its panel</div></div>`, html.EscapeString(name))
}

// createFile creates the test file tests/<suite>/<name>.hurl from the template
// (POST /api/hurl/file?service=&suite=, the name comes from the HX-Prompt header).
// Opens the new file in the editor (#hurl-main) and sends HX-Trigger:hurl-refresh-nav.
func (m *module) createFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.serviceByName(r.URL.Query().Get("service"))
	if err != nil {
		alertError(w, err.Error())
		return
	}
	suite := r.URL.Query().Get("suite")
	if !suiteNameRE.MatchString(suite) {
		alertError(w, "invalid suite name")
		return
	}
	name := strings.TrimSuffix(promptAnswer(r), ".hurl")
	if !fileNameRE.MatchString(name) {
		alertError(w, "invalid file name (letters/digits/._-, e.g. 01.my-test)")
		return
	}
	path := filepath.Join(svc.Dir, "tests", suite, name+".hurl")
	err = projectfile.Create(path, []byte(newFileSkeleton))
	if errors.Is(err, fs.ErrExist) {
		alertError(w, "file already exists: "+name+".hurl")
		return
	}
	if err != nil {
		alertError(w, err.Error())
		return
	}
	w.Header().Set("HX-Trigger", "hurl-refresh-nav")
	view := editView(svc.Name, path, []byte(newFileSkeleton))
	_ = templates.EditPane(view).Render(r.Context(), w)
}

// varsFile returns the path of a suite's vars.env in the service, validating the name.
func (m *module) varsFile(serviceDir, suite string) (string, error) {
	if !suiteNameRE.MatchString(suite) {
		return "", fmt.Errorf("invalid suite name")
	}
	return filepath.Join(serviceDir, "tests", suite, "vars.env"), nil
}

// varsView reads a suite's vars.env (GET /api/hurl/vars?service=&suite=<name>).
func (m *module) varsView(w http.ResponseWriter, r *http.Request) {
	sd, err := m.serviceDir(r.URL.Query().Get("service"))
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	path, err := m.varsFile(sd, r.URL.Query().Get("suite"))
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "content": ""})
			return
		}
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "content": string(content)})
}

// varsSave writes a suite's vars.env (POST /api/hurl/vars, JSON {service, suite, content}).
func (m *module) varsSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Suite   string `json:"suite"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "malformed JSON")
		return
	}
	sd, err := m.serviceDir(req.Service)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	path, err := m.varsFile(sd, req.Suite)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := projectfile.Write(path, []byte(req.Content)); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": path})
}
