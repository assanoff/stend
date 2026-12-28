package hurl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/assanoff/stend/internal/projectfile"
	"github.com/assanoff/stend/internal/ui/shell"
)

// md renders markdown for suite descriptions (doc.md). GFM: tables, strikethrough,
// autolinks. Without WithUnsafe raw HTML in .md is escaped (safe).
var md = goldmark.New(goldmark.WithExtensions(extension.GFM))

// renderMarkdown converts markdown to HTML.
func renderMarkdown(src string) (string, error) {
	var buf bytes.Buffer
	if err := md.Convert([]byte(src), &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// docPath returns the service's tests/<suite>/doc.md path, validating the suite name.
func (m *module) docPath(serviceDir, suite string) (string, error) {
	if !suiteNameRE.MatchString(suite) {
		return "", fmt.Errorf("invalid suite name: %q", suite)
	}
	return filepath.Join(serviceDir, "tests", suite, "doc.md"), nil
}

// docView serves the suite description (GET /api/hurl/doc?service=&suite=[&edit=1]):
// the rendered doc.md, or an empty state offering to create it; ?edit=1 opens the editor.
func (m *module) docView(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(r)
	if err != nil {
		alertError(w, err.Error())
		return
	}
	suite := r.URL.Query().Get("suite")
	path, err := m.docPath(svc.Dir, suite)
	if err != nil {
		alertError(w, err.Error())
		return
	}
	content := ""
	exists := false
	if b, err := os.ReadFile(path); err == nil {
		content, exists = string(b), true
	}
	serviceQuery, suiteQuery := url.QueryEscape(svc.Name), url.QueryEscape(suite)
	edit := r.URL.Query().Get("edit") == "1"

	m.docHead(w, suite, serviceQuery, suiteQuery, exists, edit)
	switch {
	case edit || !exists:
		m.docEditor(w, serviceQuery, suiteQuery, content, exists)
	default:
		htmlOut, err := renderMarkdown(content)
		if err != nil {
			alertError(w, "markdown: "+err.Error())
			return
		}
		_, _ = fmt.Fprintf(w, `<div class="md-body">%s</div>`, htmlOut)
	}
}

// docHead writes the description panel header: the title plus an "Edit" button
// (when viewing an existing doc.md). serviceQuery and suiteQuery are the names
// escaped for a URL query, here and in docEditor.
func (m *module) docHead(w http.ResponseWriter, suite, serviceQuery, suiteQuery string, exists, edit bool) {
	_, _ = fmt.Fprintf(w, `<div class="entry-head"><h2 class="entry-title">Description · %s</h2>`, html.EscapeString(suite))
	if exists && !edit {
		_, _ = fmt.Fprintf(w, `<div class="entry-actions"><button class="btn btn-sm btn-outline" hx-get="/api/hurl/doc?service=%s&suite=%s&edit=1" hx-target="#hurl-main" hx-swap="innerHTML">%sEdit</button></div>`,
			serviceQuery, suiteQuery, shell.IconHTML("pencil", false, ""))
	}
	_, _ = fmt.Fprint(w, `</div>`)
}

// docEditor writes the doc.md edit form (creating the file if it doesn't exist yet).
func (m *module) docEditor(w http.ResponseWriter, serviceQuery, suiteQuery, content string, exists bool) {
	if !exists {
		_, _ = fmt.Fprint(w, `<div class="empty-state"><div class="empty-state-text">This suite has no doc.md yet — describe the scenario and save</div></div>`)
	}
	// hx-encoding="application/json": htmx-json-enc.js posts the form as JSON.
	_, _ = fmt.Fprintf(w, `<form hx-post="/api/hurl/doc" hx-encoding="application/json" hx-target="#hurl-main" hx-swap="innerHTML">`+
		`<input type="hidden" name="service" value="%s"/>`+
		`<input type="hidden" name="suite" value="%s"/>`+
		`<textarea class="code-editor" name="content" spellcheck="false" placeholder="# Suite description&#10;&#10;markdown…">%s</textarea>`+
		`<div class="mt-1 btn-group">`+
		`<button type="submit" class="btn btn-sm btn-primary">%sSave</button>`,
		serviceQuery, suiteQuery, html.EscapeString(content), shell.IconHTML("save", false, ""))
	if exists {
		_, _ = fmt.Fprintf(w, `<button type="button" class="btn btn-sm btn-outline" hx-get="/api/hurl/doc?service=%s&suite=%s" hx-target="#hurl-main" hx-swap="innerHTML">Cancel</button>`, serviceQuery, suiteQuery)
	}
	_, _ = fmt.Fprint(w, `</div></form>`)
}

// docSave writes tests/<suite>/doc.md (POST /api/hurl/doc, JSON {service, suite,
// content}) and returns the rendered view panel.
func (m *module) docSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Suite   string `json:"suite"`
		Content string `json:"content"`
	}
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		alertError(w, "malformed JSON")
		return
	}
	svc, err := m.serviceByName(req.Service)
	if err != nil {
		alertError(w, err.Error())
		return
	}
	path, err := m.docPath(svc.Dir, req.Suite)
	if err != nil {
		alertError(w, err.Error())
		return
	}
	if err := projectfile.Write(path, []byte(req.Content)); err != nil {
		alertError(w, err.Error())
		return
	}
	serviceQuery, suiteQuery := url.QueryEscape(svc.Name), url.QueryEscape(req.Suite)
	htmlOut, err := renderMarkdown(req.Content)
	if err != nil {
		alertError(w, "markdown: "+err.Error())
		return
	}
	m.docHead(w, req.Suite, serviceQuery, suiteQuery, true, false)
	_, _ = fmt.Fprintf(w, `<div class="alert alert-success alert-transient">✓ saved: doc.md</div><div class="md-body">%s</div>`, htmlOut)
}
