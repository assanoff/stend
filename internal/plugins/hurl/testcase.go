package hurl

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/plugins/hurl/templates"
)

// caseMD renders the context of a test case: GFM like md, a line break where
// the JSON string has one, as its writer meant, and raw HTML as escaped text
// (escapedHTML).
var caseMD = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithRendererOptions(
		gmhtml.WithHardWraps(),
		renderer.WithNodeRenderers(util.Prioritized(escapedHTML{}, 100)),
	),
)

// escapedHTML renders the raw HTML of Markdown as the text it is, escaped,
// where goldmark leaves it out: a context says "Super+Alt+Space is
// <M-A-SPACE>", which Markdown takes for a tag. Its priority, under the 1000
// of goldmark's HTML renderer, makes it the one that renders those nodes.
type escapedHTML struct{}

// RegisterFuncs takes over the inline raw HTML and the HTML blocks.
func (escapedHTML) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindRawHTML, renderRawHTML)
	reg.Register(ast.KindHTMLBlock, renderHTMLBlock)
}

// renderRawHTML writes inline raw HTML as escaped text.
func renderRawHTML(w util.BufWriter, src []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		segs := n.(*ast.RawHTML).Segments
		for i := range segs.Len() {
			seg := segs.At(i)
			_, _ = w.WriteString(html.EscapeString(string(seg.Value(src))))
		}
	}
	return ast.WalkSkipChildren, nil
}

// renderHTMLBlock writes an HTML block as a paragraph of escaped text, its
// lines kept.
func renderHTMLBlock(w util.BufWriter, src []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	b := n.(*ast.HTMLBlock)
	var text strings.Builder
	lines := b.Lines()
	for i := range lines.Len() {
		seg := lines.At(i)
		text.Write(seg.Value(src))
	}
	if b.HasClosure() {
		text.Write(b.ClosureLine.Value(src))
	}
	esc := html.EscapeString(strings.TrimRight(text.String(), "\n"))
	_, _ = w.WriteString("<p>" + strings.ReplaceAll(esc, "\n", "<br>\n") + "</p>\n")
	return ast.WalkSkipChildren, nil
}

// caseTarget is what a case describes: a test, by its .hurl file, or a suite.
type caseTarget struct {
	svc   *hurlcore.Service
	path  string // the .hurl file of a test, absolute
	suite string // the name of a suite, when path is empty
}

// caseTarget finds the target of a case request to svc: the test file path,
// or the suite named suite when no path is given. The path must be a .hurl
// file in the tests of svc, the suite one of its suite directories.
func (m *Module) caseTarget(svc *hurlcore.Service, path, suite string) (caseTarget, error) {
	if path != "" || suite == "" {
		clean, err := m.validateFile(svc.Dir, path)
		return caseTarget{svc: svc, path: clean}, err
	}
	dir := filepath.Join(svc.Dir, "tests", suite)
	if fi, err := os.Stat(dir); !suiteNameRE.MatchString(suite) || err != nil || !fi.IsDir() {
		return caseTarget{}, fmt.Errorf("suite not found: %s", suite)
	}
	return caseTarget{svc: svc, suite: suite}, nil
}

// file is the path of the case file of t.
func (t caseTarget) file() string {
	if t.suite != "" {
		return hurlcore.SuiteCasePath(filepath.Join(t.svc.Dir, "tests", t.suite))
	}
	return hurlcore.CasePath(t.path)
}

// name is the name a case of t takes when it is given none: the name of its
// file or directory without the number in front, "01.first-order.hurl" →
// "first-order".
func (t caseTarget) name() string {
	name := strings.TrimSuffix(filepath.Base(t.path), ".hurl")
	if t.suite != "" {
		name = t.suite
	}
	return leadingNumber.ReplaceAllString(name, "")
}

// leadingNumber is the "NN." in front of the name of a suite or a test.
var leadingNumber = regexp.MustCompile(`^\d+\.`)

// caseView serves the case of a test or a suite (GET /api/hurl/case?service=
// &path=<file.hurl> or &suite=<name> [&edit=1]): its card, or with edit=1 the
// form that writes it. Both take the place of the card, #case for a test and
// #suite-case for a suite.
func (m *Module) caseView(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	q := r.URL.Query()
	svc, err := m.resolveService(r)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	t, err := m.caseTarget(svc, q.Get("path"), q.Get("suite"))
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	v := caseData(t)
	if q.Get("edit") == "1" {
		_ = templates.CaseEditor(v).Render(r.Context(), w)
		return
	}
	_ = templates.CaseCard(v).Render(r.Context(), w)
}

// caseSave writes the case of a test or a suite (POST /api/hurl/case, JSON
// {service, path or suite, name, context, steps, proof}, the steps one per
// line) and answers with its card, and has the navigation and the suite panel
// re-render (HX-Trigger: hurl-refresh-nav) to mark it. A case needs a step:
// without one the form comes back saying so. An empty name is the file's (the
// directory's for a suite) without its number.
func (m *Module) caseSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Path    string `json:"path"`
		Suite   string `json:"suite"`
		Name    string `json:"name"`
		Context string `json:"context"`
		Steps   string `json:"steps"`
		Proof   string `json:"proof"`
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
	t, err := m.caseTarget(svc, req.Path, req.Suite)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	c := hurlcore.Case{
		Name:    cmp.Or(strings.TrimSpace(req.Name), t.name()),
		Context: strings.TrimSpace(unixLines(req.Context)),
		Steps:   caseSteps(req.Steps),
		Proof:   strings.TrimSpace(unixLines(req.Proof)),
	}
	if len(c.Steps) == 0 {
		v := caseData(t)
		v.Name, v.Context = c.Name, c.Context
		v.StepsText, v.ProofText = "", c.Proof
		v.Problem = "A test case needs at least one step"
		if t.suite != "" {
			v.Problem = "A suite case needs at least one scenario"
		}
		_ = templates.CaseEditor(v).Render(r.Context(), w)
		return
	}
	b, err := hurlcore.EncodeCase(c)
	if err == nil {
		err = atomicWrite(t.file(), string(b))
	}
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	v := caseData(t)
	v.Saved = true
	// the navigation and the suite panel mark the suites and tests with a case
	w.Header().Set("HX-Trigger", "hurl-refresh-nav")
	_ = templates.CaseCard(v).Render(r.Context(), w)
}

// caseData builds the case model of t, for its card and its form. A case file
// that is no case keeps its error and its text.
func caseData(t caseTarget) templates.CaseView {
	q := "service=" + url.QueryEscape(t.svc.Name)
	v := templates.CaseView{
		ID:      "case",
		Service: t.svc.Name,
		Path:    t.path,
		Suite:   t.suite,
		File:    filepath.Base(t.file()),
		Name:    t.name(),
	}
	if t.suite != "" {
		v.ID = "suite-case"
		q += "&suite=" + url.QueryEscape(t.suite)
	} else {
		q += "&path=" + url.QueryEscape(t.path)
	}
	v.URL, v.EditURL = "/api/hurl/case?"+q, "/api/hurl/case?"+q+"&edit=1"
	c, ok, err := hurlcore.ReadCaseFile(t.file())
	if err != nil {
		raw, _ := os.ReadFile(t.file())
		v.Exists, v.Error, v.Raw = true, err.Error(), string(raw)
		return v
	}
	if !ok {
		return v
	}
	v.Exists = true
	v.Name = cmp.Or(c.Name, v.Name)
	v.Context, v.HTML = c.Context, caseHTML(c.Context)
	for _, s := range c.Steps {
		if s = strings.TrimSpace(s); s != "" {
			v.Steps = append(v.Steps, s)
		}
	}
	v.StepsText = strings.Join(v.Steps, "\n")
	v.Proof, v.ProofText = proofViews(hurlcore.ParseProof(c.Proof)), c.Proof
	for i := range v.Proof {
		v.Proof[i].Kind = proofKind(v.Proof[i].Text)
	}
	return v
}

// overview serves the overview of a suite (GET /api/hurl/overview?service=
// &suite=): its case, then its tests with theirs.
func (m *Module) overview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(r)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	v, err := suiteOverview(svc, r.URL.Query().Get("suite"))
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	_ = templates.SuiteOverview(v).Render(r.Context(), w)
}

// suiteOverview builds the overview of the suite name of svc: its case and
// each of its files with its own, in the order they run.
func suiteOverview(svc *hurlcore.Service, name string) (templates.SuiteOverviewView, error) {
	suite, err := findSuite(svc, name)
	if err != nil {
		return templates.SuiteOverviewView{}, err
	}
	esc := url.QueryEscape(svc.Name)
	q := "service=" + esc + "&suite=" + url.QueryEscape(name)
	v := templates.SuiteOverviewView{
		Service: svc.Name,
		Name:    name,
		DocURL:  "/api/hurl/doc?" + q,
		Case:    caseData(caseTarget{svc: svc, suite: name}),
	}
	for _, f := range suite.Files {
		t := templates.OverviewTest{
			Name:    filepath.Base(f),
			FileURL: "/api/hurl/file?service=" + esc + "&path=" + url.QueryEscape(f),
			PageURL: "/api/hurl?" + q + "&file=" + url.QueryEscape(filepath.Base(f)),
			Case:    caseData(caseTarget{svc: svc, path: f}),
		}
		if t.Case.Exists {
			v.Cases++
		}
		v.Tests = append(v.Tests, t)
	}
	return v, nil
}

// caseHTML is the context of a case rendered from Markdown, or as plain text
// should goldmark fail.
func caseHTML(context string) string {
	if strings.TrimSpace(context) == "" {
		return ""
	}
	var b bytes.Buffer
	if err := caseMD.Convert([]byte(context), &b); err != nil {
		return "<p>" + html.EscapeString(context) + "</p>"
	}
	return b.String()
}

// proofViews is the proof of a case for its card, level by level.
func proofViews(items []hurlcore.ProofItem) []templates.ProofView {
	var out []templates.ProofView
	for _, it := range items {
		out = append(out, templates.ProofView{Text: it.Text, Items: proofViews(it.Items)})
	}
	return out
}

// proofKind is the kind of a top line of a proof: "fail" for the one of
// failure ("If unsuccessful", "On failure", "При ошибке"), "ok" for the one of
// success ("On success", "При успехе"), "" for the rest. The lines under them
// are not looked at: "no error is shown" is a line of success.
func proofKind(text string) string {
	t := strings.ToLower(text)
	for _, w := range []string{"unsuccess", "fail", "неуспе", "неудач", "ошибк", "провал"} {
		if strings.Contains(t, w) {
			return "fail"
		}
	}
	if strings.Contains(t, "success") || strings.Contains(t, "успе") {
		return "ok"
	}
	return ""
}

// caseSteps is the steps of the form, one per line, blank lines left out.
func caseSteps(text string) []string {
	var steps []string
	for l := range strings.SplitSeq(unixLines(text), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			steps = append(steps, l)
		}
	}
	return steps
}

// unixLines is s with the \r\n line breaks of a form as \n.
func unixLines(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
