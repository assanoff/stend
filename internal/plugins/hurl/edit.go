package hurl

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/plugins/hurl/templates"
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

// save validates the path (inside <serviceDir>/tests, .hurl), runs hurlfmt
// --check and writes the file atomically (POST /api/hurl/save, JSON {service, path, content}).
func (m *Module) save(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "malformed JSON"})
		return
	}
	dir, err := m.serviceDir(req.Service)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	clean, err := m.validatePath(dir, req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ok, diag, err := hurlcore.CheckContent(r.Context(), req.Content)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": "hurlfmt --check failed", "diag": diag})
		return
	}
	if err := atomicWrite(clean, req.Content); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": clean})
}

// stepSave replaces one step of a file (POST /api/hurl/step, JSON {service, path,
// index, content}): it rereads the file, finds the step's line range via
// ParseSteps, splices the new text in and writes atomically. Returns the
// updated entry-view fragment (htmx swap of #hurl-main).
func (m *Module) stepSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Path    string `json:"path"`
		Index   int    `json:"index"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "malformed JSON"})
		return
	}
	svc, err := m.serviceByName(req.Service)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	clean, err := m.validateFile(svc.Dir, req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// validate the step's hurl before writing (a pure syntax check via hurlfmt,
	// tolerant to formatting). Invalid input is not written: otherwise, e.g.,
	// unbalanced braces break the split into steps. diag holds the error's line:column.
	if _, diag, err := hurlcore.FormatContent(r.Context(), req.Content); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	} else if diag != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": "invalid hurl", "diag": diag})
		return
	}
	orig, err := os.ReadFile(clean)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	pf := hurlcore.ParseSteps(string(orig))
	if req.Index < 0 || req.Index >= len(pf.Steps) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "step not found"})
		return
	}
	st := pf.Steps[req.Index]
	lines := strings.Split(string(orig), "\n")
	if st.StartLine < 1 || st.EndLine > len(lines) {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "step range is stale, reload the page"})
		return
	}
	out := make([]string, 0, len(lines))
	out = append(out, lines[:st.StartLine-1]...)
	out = append(out, strings.Split(req.Content, "\n")...)
	out = append(out, lines[st.EndLine:]...)
	if err := atomicWrite(clean, strings.Join(out, "\n")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// re-render the entry view with fresh steps (ranges/indexes recomputed).
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.EntryView(m.entryData(svc, clean)).Render(r.Context(), w)
}

// check runs hurlfmt --check on the content (POST /api/hurl/check, JSON {content}).
func (m *Module) check(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "malformed JSON"})
		return
	}
	ok, diag, err := hurlcore.CheckContent(r.Context(), req.Content)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "diag": diag})
}

// format canonicalizes the content via hurlfmt (POST /api/hurl/format, JSON {content}).
func (m *Module) format(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "malformed JSON"})
		return
	}
	formatted, diag, err := hurlcore.FormatContent(r.Context(), req.Content)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if diag != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "diag": diag})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "formatted": formatted})
}

// editPage renders the file editor page (GET /api/hurl/edit?service=&path=).
func (m *Module) editPage(w http.ResponseWriter, r *http.Request) {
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
	view := templates.EditView{Service: svc.Name, Path: clean, Name: filepath.Base(clean), Content: string(content)}
	// an htmx request from the entry view gets a fragment for #hurl-main (the
	// tree stays); a direct link gets the whole page.
	if r.Header.Get("HX-Request") != "" {
		_ = templates.EditPane(view).Render(r.Context(), w)
		return
	}
	_ = templates.EditPage(view).Render(r.Context(), w)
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
func (m *Module) createSuite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	name := promptAnswer(r)
	if !suiteNameRE.MatchString(name) {
		fmt.Fprint(w, `<div class="alert alert-error">invalid suite name (letters/digits/._-, e.g. 10.my-suite)</div>`)
		return
	}
	sd, err := m.serviceDir(r.URL.Query().Get("service"))
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	dir := filepath.Join(sd, "tests", name)
	if _, err := os.Stat(dir); err == nil {
		fmt.Fprintf(w, `<div class="alert alert-error">suite already exists: %s</div>`, html.EscapeString(name))
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	w.Header().Set("HX-Trigger", "hurl-refresh-nav")
	fmt.Fprintf(w, `<div class="empty-state"><div class="empty-state-text">suite <b>%s</b> created — pick it on the left and add a test file with the + button of its panel</div></div>`, html.EscapeString(name))
}

// createFile creates the test file tests/<suite>/<name>.hurl from the template
// (POST /api/hurl/file?service=&suite=, the name comes from the HX-Prompt header).
// Opens the new file in the editor (#hurl-main) and sends HX-Trigger:hurl-refresh-nav.
func (m *Module) createFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.serviceByName(r.URL.Query().Get("service"))
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	suite := r.URL.Query().Get("suite")
	if !suiteNameRE.MatchString(suite) {
		fmt.Fprint(w, `<div class="alert alert-error">invalid suite name</div>`)
		return
	}
	name := strings.TrimSuffix(promptAnswer(r), ".hurl")
	if !fileNameRE.MatchString(name) {
		fmt.Fprint(w, `<div class="alert alert-error">invalid file name (letters/digits/._-, e.g. 01.my-test)</div>`)
		return
	}
	path := filepath.Join(svc.Dir, "tests", suite, name+".hurl")
	if _, err := os.Stat(path); err == nil {
		fmt.Fprintf(w, `<div class="alert alert-error">file already exists: %s.hurl</div>`, html.EscapeString(name))
		return
	}
	if err := atomicWrite(path, newFileSkeleton); err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	w.Header().Set("HX-Trigger", "hurl-refresh-nav")
	view := templates.EditView{Service: svc.Name, Path: path, Name: filepath.Base(path), Content: newFileSkeleton}
	_ = templates.EditPane(view).Render(r.Context(), w)
}

// varsFile returns the path of a suite's vars.env in the service, validating the name.
func (m *Module) varsFile(serviceDir, suite string) (string, error) {
	if !suiteNameRE.MatchString(suite) {
		return "", fmt.Errorf("invalid suite name")
	}
	return filepath.Join(serviceDir, "tests", suite, "vars.env"), nil
}

// getVars reads a suite's vars.env (GET /api/hurl/vars?service=&suite=<name>).
func (m *Module) getVars(w http.ResponseWriter, r *http.Request) {
	sd, err := m.serviceDir(r.URL.Query().Get("service"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	path, err := m.varsFile(sd, r.URL.Query().Get("suite"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "content": ""})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "content": string(content)})
}

// saveVars writes a suite's vars.env (POST /api/hurl/vars, JSON {service, suite, content}).
func (m *Module) saveVars(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Suite   string `json:"suite"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "malformed JSON"})
		return
	}
	sd, err := m.serviceDir(req.Service)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	path, err := m.varsFile(sd, req.Suite)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := atomicWrite(path, req.Content); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": path})
}

// atomicWrite writes a file atomically: a temp file in the same directory +
// rename. Creates the parent directory (within the already validated tests/).
func atomicWrite(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hurl-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
