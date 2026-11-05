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
func (m *Module) docPath(serviceDir, suite string) (string, error) {
	if !suiteNameRE.MatchString(suite) {
		return "", fmt.Errorf("invalid suite name")
	}
	return filepath.Join(serviceDir, "tests", suite, "doc.md"), nil
}

// docView serves the suite description (GET /api/hurl/doc?service=&suite=[&edit=1]):
// the rendered doc.md, or an empty state offering to create it; ?edit=1 opens the editor.
func (m *Module) docView(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(r)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	suite := r.URL.Query().Get("suite")
	path, err := m.docPath(svc.Dir, suite)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	content := ""
	exists := false
	if b, err := os.ReadFile(path); err == nil {
		content, exists = string(b), true
	}
	esc, sEsc := url.QueryEscape(svc.Name), url.QueryEscape(suite)
	edit := r.URL.Query().Get("edit") == "1"

	m.docHead(w, suite, esc, sEsc, exists, edit)
	switch {
	case edit || !exists:
		m.docEditor(w, esc, sEsc, content, exists)
	default:
		htmlOut, err := renderMarkdown(content)
		if err != nil {
			fmt.Fprintf(w, `<div class="alert alert-error">markdown: %s</div>`, html.EscapeString(err.Error()))
			return
		}
		fmt.Fprintf(w, `<div class="md-body">%s</div>`, htmlOut)
	}
}

// docHead writes the description panel header: the title plus an "Edit" button
// (when viewing an existing doc.md).
func (m *Module) docHead(w http.ResponseWriter, suite, esc, sEsc string, exists, edit bool) {
	fmt.Fprintf(w, `<div class="entry-head"><h2 class="entry-title">Description · %s</h2>`, html.EscapeString(suite))
	if exists && !edit {
		fmt.Fprintf(w, `<div class="entry-actions"><button class="btn btn-sm btn-outline" `+
			`hx-get="/api/hurl/doc?service=%s&suite=%s&edit=1" hx-target="#hurl-main" hx-swap="innerHTML">`+
			`%sEdit</button></div>`, esc, sEsc, shell.IconHTML("pencil", false, ""))
	}
	fmt.Fprint(w, `</div>`)
}

// docEditor writes the doc.md edit form (creating the file if it doesn't exist yet).
func (m *Module) docEditor(w http.ResponseWriter, esc, sEsc, content string, exists bool) {
	if !exists {
		fmt.Fprint(w, `<div class="empty-state"><div class="empty-state-text">This suite has no doc.md yet — describe the scenario and save</div></div>`)
	}
	// hx-encoding="application/json": htmx-json-enc.js posts the form as JSON.
	fmt.Fprintf(w, `<form hx-post="/api/hurl/doc" hx-encoding="application/json" hx-target="#hurl-main" hx-swap="innerHTML">`+
		`<input type="hidden" name="service" value="%s"/>`+
		`<input type="hidden" name="suite" value="%s"/>`+
		`<textarea class="code-editor" name="content" spellcheck="false" placeholder="# Suite description&#10;&#10;markdown…">%s</textarea>`+
		`<div class="mt-1 btn-group">`+
		`<button type="submit" class="btn btn-sm btn-primary">%sSave</button>`,
		esc, sEsc, html.EscapeString(content), shell.IconHTML("save", false, ""))
	if exists {
		fmt.Fprintf(w, `<button type="button" class="btn btn-sm btn-outline" hx-get="/api/hurl/doc?service=%s&suite=%s" hx-target="#hurl-main" hx-swap="innerHTML">Cancel</button>`, esc, sEsc)
	}
	fmt.Fprint(w, `</div></form>`)
}

// docSave writes tests/<suite>/doc.md (POST /api/hurl/doc, JSON {service, suite,
// content}) and returns the rendered view panel.
func (m *Module) docSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Suite   string `json:"suite"`
		Content string `json:"content"`
	}
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fmt.Fprint(w, `<div class="alert alert-error">malformed JSON</div>`)
		return
	}
	svc, err := m.serviceByName(req.Service)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	path, err := m.docPath(svc.Dir, req.Suite)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	if err := atomicWrite(path, req.Content); err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	esc, sEsc := url.QueryEscape(svc.Name), url.QueryEscape(req.Suite)
	htmlOut, err := renderMarkdown(req.Content)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">markdown: %s</div>`, html.EscapeString(err.Error()))
		return
	}
	m.docHead(w, req.Suite, esc, sEsc, true, false)
	fmt.Fprintf(w, `<div class="alert alert-success alert-transient">✓ saved: doc.md</div><div class="md-body">%s</div>`, htmlOut)
}
