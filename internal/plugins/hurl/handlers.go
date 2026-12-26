package hurl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/plugins/hurl/templates"
	"github.com/assanoff/stend/internal/ui/shell"
	"github.com/assanoff/stend/internal/ui/sse"
)

// Module is the Hurl Runner UI. workspaceRoot is the workspace root: the directory
// with the services' test bundles (or a single project directory itself, then it is
// one service, per-project mode). extraVars are variable overrides for in-container
// runs (the host-facing vars.env targets localhost; HURL_VAR_* from env set the
// container hosts, e.g. HURL_VAR_host=app:8080, HURL_VAR_stend_host=localhost:8081).
type Module struct {
	workspaceRoot string
	extraVars     []string
	// selfBase is the base URL of this same stend (http://localhost:<port>): the UI
	// calls its own /api/querier for the truncate resets of a run.
	selfBase string
	// live is the live progress of the runs the navigation shows (GET /api/hurl/live).
	live *live
}

func newModule(workspaceRoot, selfBase string) *Module {
	if workspaceRoot == "" {
		if wd, err := os.Getwd(); err == nil {
			workspaceRoot = wd
		} else {
			workspaceRoot = "."
		}
	}
	return &Module{workspaceRoot: workspaceRoot, extraVars: collectHurlVars(), selfBase: selfBase, live: newLive()}
}

// collectHurlVars collects HURL_VAR_<name>=<value> from the environment → ["<name>=<value>"].
func collectHurlVars() []string {
	var out []string
	for _, e := range os.Environ() {
		if after, ok := strings.CutPrefix(e, "HURL_VAR_"); ok {
			out = append(out, after)
		}
	}
	return out
}

// resolveService returns the selected service (?service=<name>). If the parameter
// is empty and the workspace has exactly one service, that one is used (per-project mode).
func (m *Module) resolveService(r *http.Request) (*hurlcore.Service, error) {
	ws, err := hurlcore.DiscoverWorkspace(m.workspaceRoot)
	if err != nil {
		return nil, err
	}
	name := r.URL.Query().Get("service")
	if name == "" {
		if len(ws.Services) == 1 {
			return &ws.Services[0], nil
		}
		return nil, fmt.Errorf("no service given (?service=)")
	}
	svc := ws.Service(name)
	if svc == nil {
		return nil, fmt.Errorf("service not found: %s", name)
	}
	return svc, nil
}

// serviceByName returns a service by name (for request bodies, which have no URL
// parameters). An empty name means the only service (per-project mode).
func (m *Module) serviceByName(name string) (*hurlcore.Service, error) {
	ws, err := hurlcore.DiscoverWorkspace(m.workspaceRoot)
	if err != nil {
		return nil, err
	}
	if name == "" {
		if len(ws.Services) == 1 {
			return &ws.Services[0], nil
		}
		return nil, fmt.Errorf("no service given")
	}
	svc := ws.Service(name)
	if svc == nil {
		return nil, fmt.Errorf("service not found: %s", name)
	}
	return svc, nil
}

// serviceDir returns a service's directory by name.
func (m *Module) serviceDir(name string) (string, error) {
	svc, err := m.serviceByName(name)
	if err != nil {
		return "", err
	}
	return svc.Dir, nil
}

// treePage renders the Hurl Runner page (GET /api/hurl): the suites on the left
// and, from the deep link of the address bar (?service=&suite=[&file=], what
// hx-push-url puts there), the panel of the selected suite and the view of its
// selected file, or the overview of the suite when no file is selected. A link to what is gone just opens the page with nothing selected.
// The page is also what htmx fetches to restore the history (back, forward).
func (m *Module) treePage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var view templates.PageView
	if suite := q.Get("suite"); suite != "" {
		if svc, err := m.resolveService(r); err == nil {
			if panel, err := m.suitePanel(svc, suite, q.Get("file")); err == nil {
				view = m.buildPageView(panel.Key)
				view.Suite = &panel
				if f, ok := selectedFile(panel); ok {
					entry := m.entryData(svc, f.Path)
					view.Entry = &entry
				} else if ov, err := suiteOverview(svc, panel.Name); err == nil {
					view.Overview = &ov
				}
			}
		}
	}
	if view.Suite == nil {
		view = m.buildPageView("")
	}
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.Page(view).Render(r.Context(), w)
}

// selectedFile is the file of panel marked selected.
func selectedFile(panel templates.SuitePanelView) (templates.FileView, bool) {
	for _, f := range panel.Files {
		if f.Selected {
			return f, true
		}
	}
	return templates.FileView{}, false
}

// emptySuiteDirs returns the sorted names of <serviceDir>/tests subdirectories not
// in known (i.e. without .hurl files, which core discovery skips). The UI navigation
// needs them so that a freshly created empty suite is visible and can be filled.
func emptySuiteDirs(serviceDir string, known map[string]bool) []string {
	entries, err := os.ReadDir(filepath.Join(serviceDir, "tests"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && !known[e.Name()] && suiteNameRE.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// serviceSuites returns the suites of svc the UI shows: the ones core discovery
// finds, then the empty ones (directories without .hurl files, which it drops),
// so a suite just created with the button is visible and a file can be added to
// it. An empty suite has no reset (its label says "no reset").
func serviceSuites(svc hurlcore.Service) []hurlcore.Suite {
	var suites []hurlcore.Suite
	known := map[string]bool{}
	if svc.Collection != nil {
		for _, suite := range svc.Collection.Suites {
			known[suite.Name] = true
			suites = append(suites, suite)
		}
	}
	for _, name := range emptySuiteDirs(svc.Dir, known) {
		suites = append(suites, hurlcore.Suite{Name: name})
	}
	return suites
}

// suiteKey is what the UI tells a suite of a service by: <service>/<suite>.
func suiteKey(service, suite string) string { return service + "/" + suite }

// navFragment re-renders only the left navigation (GET /api/hurl/nav). The aside
// listens for the hurl-refresh-nav event (HX-Trigger from creating a suite/file)
// and swaps itself with this fragment, so new suites/files appear without a reload.
// The fragment has no row selected: hurl-nav.js marks it again from the address.
func (m *Module) navFragment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.NavAside(m.buildPageView("")).Render(r.Context(), w)
}

// buildPageView builds the navigation model from the workspace: every service
// with the flat list of its suites; the suite of key (suiteKey) is selected.
func (m *Module) buildPageView(selected string) templates.PageView {
	ws, _ := hurlcore.DiscoverWorkspace(m.workspaceRoot)
	view := templates.PageView{Root: m.workspaceRoot}
	if ws == nil {
		return view
	}
	for _, s := range ws.Services {
		esc := url.QueryEscape(s.Name)
		sv := templates.ServiceView{
			Name:          s.Name,
			RunAllURL:     "/api/hurl/run?suite=all&service=" + esc,
			ConfigURL:     "/api/hurl/config?service=" + esc,
			EnvProjectURL: "/api/hurl/config?service=" + esc + "&file=.env.project",
			NewSuiteURL:   "/api/hurl/suite?service=" + esc,
			LiveID:        templates.LiveID(s.Name),
		}
		for _, suite := range serviceSuites(s) {
			key := suiteKey(s.Name, suite.Name)
			q := "service=" + esc + "&suite=" + url.QueryEscape(suite.Name)
			sv.Suites = append(sv.Suites, templates.SuiteView{
				Name:        suite.Name,
				Key:         key,
				Reset:       resetLabel(suite),
				ResetTitle:  resetTitle(suite),
				Matrix:      matrixLabel(suite),
				MatrixTitle: matrixTitle(suite),
				LiveID:      templates.SuiteLiveID(filepath.Join(s.Dir, "tests", suite.Name)),
				FileCount:   len(suite.Files),
				Case:        hurlcore.FileExists(hurlcore.SuiteCasePath(filepath.Join(s.Dir, "tests", suite.Name))),
				ViewURL:     "/api/hurl/suite?" + q + "&overview=1",
				PageURL:     "/api/hurl?" + q,
				Selected:    key == selected,
			})
			sv.FileCount += len(suite.Files)
		}
		view.Suites += len(sv.Suites)
		view.Files += sv.FileCount
		view.HasTest = view.HasTest || sv.FileCount > 0
		view.Services = append(view.Services, sv)
	}
	return view
}

// suiteView serves the panel of a suite (GET /api/hurl/suite?service=&suite=
// [&overview=1]): its status, actions and settings over its files with their
// live results. With overview=1, a pick in the navigation, the overview of the
// suite comes along out of band into the right panel; the panel's own
// re-render (hurl-refresh-nav) leaves that panel as it is.
func (m *Module) suiteView(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	q := r.URL.Query()
	svc, err := m.resolveService(r)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	panel, err := m.suitePanel(svc, q.Get("suite"), q.Get("file"))
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	_ = templates.SuitePanel(panel).Render(r.Context(), w)
	if q.Get("overview") == "1" {
		if ov, err := suiteOverview(svc, panel.Name); err == nil {
			_ = templates.MainOverview(ov).Render(r.Context(), w)
		}
	}
}

// suitePanel builds the panel model of the suite name of svc, with the file
// named file (a basename, may be empty) selected, and the files with a test
// case marked and counted. The statuses come from the
// live progress as they are now; it keeps them up to date from then on.
func (m *Module) suitePanel(svc *hurlcore.Service, name, file string) (templates.SuitePanelView, error) {
	suite, err := findSuite(svc, name)
	if err != nil {
		return templates.SuitePanelView{}, err
	}
	esc := url.QueryEscape(svc.Name)
	q := "service=" + esc + "&suite=" + url.QueryEscape(suite.Name)
	dir := filepath.Join(svc.Dir, "tests", suite.Name)
	status, slots := m.live.suite(dir, suite.Files)
	panel := templates.SuitePanelView{
		Service:     svc.Name,
		Name:        suite.Name,
		Key:         suiteKey(svc.Name, suite.Name),
		Dir:         "tests/" + suite.Name,
		Reset:       strings.Split(resetTitle(*suite), "\n"),
		Status:      status,
		ViewURL:     "/api/hurl/suite?" + q,
		RunURL:      "/api/hurl/run?" + q,
		ConfigURL:   "/api/hurl/config?" + q,
		OverviewURL: "/api/hurl/overview?" + q,
		PageURL:     "/api/hurl?" + q,
		NewFileURL:  "/api/hurl/file?" + q,
		SuiteCase:   hurlcore.FileExists(hurlcore.SuiteCasePath(dir)),
	}
	if note := cannotReset([]hurlcore.Suite{*suite}); note != "" {
		panel.Reset = append(panel.Reset, note)
	}
	if matrixLabel(*suite) != "" {
		panel.Matrix = strings.TrimPrefix(matrixTitle(*suite), "matrix: ")
	}
	for _, f := range suite.Files {
		fv := templates.FileView{
			Name:     filepath.Base(f),
			Path:     f,
			ResultID: templates.ResultID(f),
			Result:   slots[f],
			RunURL:   "/api/hurl/run?service=" + esc + "&file=" + url.QueryEscape(f),
			FileURL:  "/api/hurl/file?service=" + esc + "&path=" + url.QueryEscape(f),
			PageURL:  "/api/hurl?" + q + "&file=" + url.QueryEscape(filepath.Base(f)),
			Case:     hurlcore.FileExists(hurlcore.CasePath(f)),
			Selected: file != "" && filepath.Base(f) == file,
		}
		if fv.Case {
			panel.Cases++
		}
		if src, err := os.ReadFile(f); err == nil {
			pf := hurlcore.ParseSteps(string(src))
			fv.Desc, _, _ = strings.Cut(strings.TrimSpace(pf.Header), "\n")
			fv.Steps = len(pf.Steps)
		}
		panel.Files = append(panel.Files, fv)
	}
	return panel, nil
}

// findSuite is the suite name of svc, of those the UI shows (serviceSuites).
func findSuite(svc *hurlcore.Service, name string) (*hurlcore.Suite, error) {
	for _, s := range serviceSuites(*svc) {
		if s.Name == name {
			return &s, nil
		}
	}
	return nil, fmt.Errorf("suite not found: %s", name)
}

// treeJSON serves the workspace (services → suites) as JSON (GET /api/hurl/tree).
func (m *Module) treeJSON(w http.ResponseWriter, r *http.Request) {
	ws, err := hurlcore.DiscoverWorkspace(m.workspaceRoot)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(ws)
}

// statusIcon returns the HTML icon for a run status: pass → a filled
// circle-check (success color), fail → a filled circle-x (destructive color).
func statusIcon(ok bool) string {
	if ok {
		return `<span role="img" aria-label="passed">` +
			shell.IconHTML("circle-check", true, "text-success") + `</span>`
	}
	return `<span role="img" aria-label="failed">` +
		shell.IconHTML("circle-x", true, "text-danger") + `</span>`
}

// runFragment serves the run fragment, which connects to the SSE stream (GET
// /api/hurl/run). mode=http runs "as plain HTTP" (no asserts, responses shown),
// reset=none on the current data.
func (m *Module) runFragment(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	svc := q.Get("service")
	esc := url.QueryEscape(svc)
	suite := q.Get("suite")
	httpMode := q.Get("mode") == "http"
	modeQS, prefix := "", "RUN"
	if httpMode {
		modeQS, prefix = "&mode=http", "HTTP"
	}
	if q.Get("reset") == "none" {
		modeQS += "&reset=none"
	}
	var events, title string
	switch {
	case suite == "all":
		events = "/api/hurl/events?suite=all&service=" + esc + modeQS
		title = prefix + " ALL — " + svc
	case suite != "":
		events = "/api/hurl/events?service=" + esc + "&suite=" + url.QueryEscape(suite) + modeQS
		title = prefix + " — " + suite
	case q.Get("index") != "":
		file := q.Get("file")
		events = "/api/hurl/events?service=" + esc + "&file=" + url.QueryEscape(file) + "&index=" + url.QueryEscape(q.Get("index")) + modeQS
		title = prefix + " · step " + q.Get("index") + " — " + filepath.Base(file)
	default:
		file := q.Get("file")
		events = "/api/hurl/events?service=" + esc + "&file=" + url.QueryEscape(file) + modeQS
		title = prefix + " — " + filepath.Base(file)
	}
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.RunView(title, events).Render(r.Context(), w)
}

// events executes a run and streams hurl output line by line as SSE (GET /api/hurl/events)
// to the run view (internal/ui/sse: lines to its log, parts out of band). The run uses
// ModeReport, so HTML+JSON reports land in reportDir; afterwards the done part carries a
// detailed summary (from report.json) and the report part the link to the HTML report.
// Flushing goes through http.ResponseController: it gets past the middleware wrapper
// (statusRecorder implements Unwrap) even if that doesn't proxy Flush directly.
//
// A test run goes on to its end when its page goes (the run view is swapped out,
// the page is closed), like a run of `stend suite`: the navigation shows its
// progress, and the report has it. A run as plain HTTP is only a view and stops.
//
// A test run applies the resets of suite.conf as `stend suite` does: before, then
// between for the next files of the suite. One that needs more than the querier
// does not start: it says what runs it (cannotReset) and offers a run on the
// current data, reset=none. One step and plain HTTP always run on that.
func (m *Module) events(w http.ResponseWriter, r *http.Request) {
	rc := sse.Start(w)

	// a single step (?index=): run just one request from the file.
	if r.URL.Query().Get("index") != "" {
		m.eventsStep(w, r, rc)
		return
	}

	suites, err := m.resolveRun(r)
	if err != nil {
		sse.Message(w, rc, `<div class="alert alert-error">`+html.EscapeString(err.Error())+`</div>`)
		sse.Part(w, rc, "done", `<div class="alert alert-error">run did not start</div>`)
		return
	}

	// "plain HTTP" mode: just send the requests (--no-assert), no report. Not verbose
	// by default (terse output); the "verbose" checkbox (verbose=1) adds
	// --very-verbose (request/response bodies). Normal mode has a report and a per-file summary.
	httpMode := r.URL.Query().Get("mode") == "http"
	verbose := r.URL.Query().Get("verbose") == "1"
	current := httpMode || r.URL.Query().Get("reset") == "none"
	if why := cannotReset(suites); why != "" && !current {
		sse.Message(w, rc, `<div class="alert alert-warning">did not start: `+html.EscapeString(why)+`</div>`)
		q := r.URL.Query()
		q.Set("reset", "none")
		sse.Part(w, rc, "done", `<button class="btn btn-sm btn-outline" hx-get="/api/hurl/run?`+html.EscapeString(q.Encode())+
			`" hx-target="closest [data-run]" hx-swap="outerHTML">Run on the current data</button>`)
		return
	}
	dir := m.reportDir()
	if !httpMode {
		// a fresh report directory: hurl accumulates runs, so remove the old files.
		// Except report/coverage: it holds the coverage report and, above all, the
		// raw counters (covmeta is written at process start; deleting it under a
		// live app loses the next flush too).
		cleanReportDir(dir)
	}

	emit := func(line string) { sse.Line(w, rc, line) }
	runCtx := r.Context()
	if !httpMode {
		runCtx = context.WithoutCancel(runCtx)
	}

	// A suite with a matrix runs its files once per combination, with its values as
	// --variable (on top of vars.env). The UI can't expand app-env keys (no docker
	// access to restart the container), so they are left out of the UI matrix with a
	// warning.
	var files []string
	total := 0 // file runs: files × matrix variants
	for i, s := range suites {
		var appEnvMatrix []hurlcore.MatrixVar
		suites[i].Matrix, appEnvMatrix = hurlcore.FilterMatrix(s.Matrix, s.AppEnv)
		if len(appEnvMatrix) > 0 {
			names := make([]string, 0, len(appEnvMatrix))
			for _, mv := range appEnvMatrix {
				names = append(names, mv.Name)
			}
			emit("⚠ " + s.Name + ": the app-env matrix (" + strings.Join(names, ", ") + ") needs a container restart — run it via `stend suite` (CLI), not in the UI")
		}
		variants, _ := hurlcore.ExpandMatrix(suites[i].Matrix)
		files = append(files, s.Files...)
		total += len(s.Files) * max(1, len(variants))
	}

	// A test run goes to the live progress of the navigation, file by file; a run
	// as plain HTTP is no test run and leaves it alone (track is nil).
	var track *liveTrack
	stopped := false // a reset failed: no file runs after it
	if !httpMode {
		track = m.trackRun(r, files, total)
		defer func() { track.end(stopped) }()
	}

	if current {
		emit("on the current data: no resets")
	}

	// runSuite runs the files of s with its resets and the variant's extra
	// variables (nil for a regular run) and returns the passed/failed counters.
	runSuite := func(s hurlcore.Suite, extra []string) (int, int) {
		var p, f int
		for i, file := range s.Files {
			if runCtx.Err() != nil {
				break // the page of a run as plain HTTP has gone: no file to run for it
			}
			when, spec := "before", s.Before
			if i > 0 {
				when, spec = "between", s.Between
			}
			if !current && (i == 0 || spec != "none") {
				emit("reset " + when + ": " + spec)
				if _, err := hurlcore.ResetViaQuerier(runCtx, m.selfBase, spec); err != nil {
					emit("error: " + err.Error() + ": the run stops")
					stopped = true
					return p, f + 1
				}
			}
			vars := m.extraVars
			if len(extra) > 0 {
				vars = append(append([]string{}, m.extraVars...), extra...)
			}
			var opts hurlcore.Options
			if httpMode {
				flags := "--no-assert"
				if verbose {
					flags += " --very-verbose"
				}
				emit("$ hurl " + flags + " " + filepath.Base(file))
				opts = hurlcore.Options{Mode: hurlcore.ModeTest, ExtraVars: vars, IgnoreAsserts: true, VeryVerbose: verbose}
			} else {
				emit("$ hurl --test " + filepath.Base(file))
				opts = hurlcore.Options{Mode: hurlcore.ModeReport, ReportDir: dir, ExtraVars: vars}
			}
			track.running(file)
			began := time.Now()
			ok, err := hurlcore.Run(runCtx, file, opts, emit)
			track.done(file, opts, ok && err == nil, time.Since(began))
			if err != nil {
				emit("error: " + err.Error())
				f++
				continue
			}
			if ok {
				p++
			} else {
				f++
			}
		}
		return p, f
	}

	var passed, failed int
	for _, s := range suites {
		if stopped {
			break
		}
		variants, dropped := hurlcore.ExpandMatrix(s.Matrix)
		if len(variants) == 0 {
			p, f := runSuite(s, nil)
			passed += p
			failed += f
			continue
		}
		if dropped > 0 {
			emit(fmt.Sprintf("⚠ %s: matrix truncated to %d variants, %d dropped", s.Name, hurlcore.MaxMatrixVariants, dropped))
		}
		emit(fmt.Sprintf("%s: matrix, %d variant(s) — %s", s.Name, len(variants), hurlcore.MatrixSummary(s.Matrix)))
		for _, v := range variants {
			if stopped {
				break
			}
			emit("── variant: " + v.Label + " ──")
			p, f := runSuite(s, v.Vars)
			passed += p
			failed += f
			emit(fmt.Sprintf("   variant %s: passed=%d failed=%d", v.Label, p, f))
		}
	}

	// the passed/failed summary and the HTML report link go to the run header (next
	// to the title) as separate events; the details (failed asserts, totals) go to
	// done below the log. HTTP mode has no report (ModeTest without report).
	sse.Part(w, rc, "summary", renderSummary(passed, failed))
	if httpMode {
		sse.Part(w, rc, "done", `<p class="text-muted mt-2">HTTP mode: asserts ignored, responses shown</p>`)
	} else {
		sse.Part(w, rc, "report", m.reportLink())
		sse.Part(w, rc, "done", m.renderDone(dir))
	}
}

// cleanReportDir cleans the report directory before a run, keeping the coverage
// subdirectory (see the call above).
func cleanReportDir(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Name() == coverageSubdir {
			continue
		}
		_ = os.RemoveAll(filepath.Join(dir, e.Name()))
	}
}

// coverageSubdir is the coverage report subdirectory inside report/ (filled by
// `stend coverage report`).
const coverageSubdir = "coverage"

// reportLink returns the report links for the run header (the report event): the
// hurl HTML report and, once built, the service code coverage report.
func (m *Module) reportLink() string {
	ext := shell.IconHTML("external-link", false, "")
	links := `<a class="btn btn-sm btn-outline" href="/api/hurl/report/" target="_blank" rel="noopener">` +
		`HTML report` + ext + `</a>`
	if _, err := os.Stat(filepath.Join(m.reportDir(), coverageSubdir, "index.html")); err == nil {
		// Link the directory, not index.html: http.FileServer answers an explicit
		// index.html with a 301 to the canonical path.
		links += ` <a class="btn btn-sm btn-outline" href="/api/hurl/report/` + coverageSubdir +
			`/" target="_blank" rel="noopener">Coverage` + ext + `</a>`
	}
	return links
}

// eventsStep runs one step of a file (?file=&index=): it runs the source file up to
// and including that step (hurl --to-entry), so {{captures}} from earlier steps are
// set. Only the last executed entry goes to the Response/Request tabs, the full
// output goes to Details. hurl stops at the first failure: if an earlier step
// failed, it is shown with a warning. Earlier steps really send their requests, so
// the side effects (DB writes etc.) are the same as for a file run.
// mode=http → no asserts (in all steps), responses shown.
func (m *Module) eventsStep(w http.ResponseWriter, r *http.Request, rc *http.ResponseController) {
	fail := func(msg string) {
		sse.Message(w, rc, `<div class="alert alert-error">`+html.EscapeString(msg)+`</div>`)
		sse.Part(w, rc, "summary", renderSummary(0, 1))
	}
	svc, err := m.resolveService(r)
	if err != nil {
		fail(err.Error())
		return
	}
	clean, err := m.validateFile(svc.Dir, r.URL.Query().Get("file"))
	if err != nil {
		fail(err.Error())
		return
	}
	src, err := os.ReadFile(clean)
	if err != nil {
		fail(err.Error())
		return
	}
	idx, err := strconv.Atoi(r.URL.Query().Get("index"))
	pf := hurlcore.ParseSteps(string(src))
	if err != nil || idx < 0 || idx >= len(pf.Steps) {
		fail("step not found")
		return
	}
	step := pf.Steps[idx]
	toEntry := idx + 1 // steps are 0-based, hurl entries are 1-based

	// A step always runs verbose (--very-verbose) and its output is split into tabs
	// (Response/Request/Details). HTTP mode also skips asserts (just the request).
	httpMode := r.URL.Query().Get("mode") == "http"
	opts := hurlcore.Options{
		Mode:          hurlcore.ModeTest,
		VarFiles:      []string{filepath.Join(filepath.Dir(clean), "vars.env")},
		ExtraVars:     m.extraVars,
		VeryVerbose:   true,
		IgnoreAsserts: httpMode,
		ToEntry:       toEntry,
	}
	flags := "--test --very-verbose"
	if httpMode {
		flags = "--no-assert --very-verbose"
	}
	flags += " --to-entry " + strconv.Itoa(toEntry)
	// buffer the output (no line streaming) and parse it into sections at the end.
	var lines []string
	lines = append(lines, "$ hurl "+flags+" (step "+strconv.Itoa(idx)+": "+step.Title+")")
	collect := func(line string) { lines = append(lines, line) }
	ok, runErr := hurlcore.Run(r.Context(), clean, opts, collect)
	if runErr != nil {
		lines = append(lines, "error: "+runErr.Error())
		ok = false
	}
	raw := strings.Join(lines, "\n")
	last, section := hurlcore.LastEntry(raw)
	if !ok && last > 0 && last < toEntry {
		msg := fmt.Sprintf("stopped at step %d (%s): an earlier step failed, its result is shown below",
			last-1, pf.Steps[last-1].Title)
		sse.Message(w, rc, `<div class="alert alert-error">`+html.EscapeString(msg)+`</div>`)
	}
	passed, failed := 1, 0
	if !ok {
		passed, failed = 0, 1
	}
	sse.Part(w, rc, "summary", renderSummary(passed, failed))

	v := hurlcore.ParseVerbose(section)
	tv := templates.TabsView{
		Seed:         strconv.Itoa(idx),
		Meta:         v.Meta,
		RespHeadText: strings.Join(v.RespHead, "\n"),
		RespBody:     v.RespBody,
		ReqCurl:      v.ReqCurl,
		ReqHeadText:  strings.Join(v.ReqHead, "\n"),
		ReqBody:      v.ReqBody,
		Raw:          raw,
		HasResp:      v.HasResp,
		HasReq:       v.HasReq,
	}
	var tb bytes.Buffer
	_ = templates.RunTabs(tv).Render(r.Context(), &tb)
	sse.Part(w, rc, "done", tb.String())
}

// renderSummary returns a compact run result badge (icon + passed/failed) for the
// RunView header. Green when nothing failed, red otherwise.
func renderSummary(passed, failed int) string {
	cls := "tag-success"
	if failed > 0 {
		cls = "tag-error"
	}
	return fmt.Sprintf(`<span class="tag %s run-summary-tag">%s passed=%d failed=%d</span>`,
		cls, statusIcon(failed == 0), passed, failed)
}

// renderDone builds the done event fragment (below the log): failed assert
// details and the totals line. The passed/failed badge (renderSummary) and the
// HTML report link (reportLink) go to the run header as separate events; the
// per-file results go to the navigation through the live progress (trackRun).
// Empty if report.json can't be read.
func (m *Module) renderDone(dir string) string {
	var b strings.Builder
	rep, err := hurlcore.ParseReport(dir)
	if err != nil {
		return b.String()
	}
	s := rep.Summarize()

	// the right panel shows only failed assert details (passes are visible on the left).
	for _, f := range rep {
		fa := f.FailedAsserts()
		if len(fa) == 0 {
			continue
		}
		fmt.Fprintf(&b, `<div class="mt-2"><div class="run-failure">%s <span class="code">%s</span></div>`,
			statusIcon(false), html.EscapeString(filepath.Base(f.Filename)))
		for _, a := range fa {
			fmt.Fprintf(&b, `<pre class="code-block">%s</pre>`, html.EscapeString(a.Message))
		}
		b.WriteString(`</div>`)
	}

	fmt.Fprintf(&b, `<p class="text-muted mt-2">files %d/%d · entries %d · asserts %d (fail %d) · %dms</p>`,
		s.FilesPassed, s.Files, s.Entries, s.Asserts, s.AssertsFailed, s.TimeMS)
	// the HTML report link lives in the run header (report event → reportLink).
	return b.String()
}

// fileView serves a file's entry view: the description (header) + a list of named
// steps (GET /api/hurl/file?service=&path=). Parsing uses our own ParseSteps (no
// hurlfmt), so syntax errors in the file don't break it. The path is validated.
func (m *Module) fileView(w http.ResponseWriter, r *http.Request) {
	file := r.URL.Query().Get("path")
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(r)
	if err != nil {
		_ = templates.EntryView(templates.EntryViewData{Name: file, Error: err.Error()}).Render(r.Context(), w)
		return
	}
	clean, err := m.validateFile(svc.Dir, file)
	if err != nil {
		_ = templates.EntryView(templates.EntryViewData{Name: file, Error: err.Error()}).Render(r.Context(), w)
		return
	}
	_ = templates.EntryView(m.entryData(svc, clean)).Render(r.Context(), w)
}

// entryData builds a file's entry view model: action URLs + its test case + the
// description header + named steps (ParseSteps). Used by fileView and by step
// saving.
func (m *Module) entryData(svc *hurlcore.Service, clean string) templates.EntryViewData {
	esc := url.QueryEscape(svc.Name)
	data := templates.EntryViewData{
		Name:       filepath.Base(clean),
		Path:       clean,
		Service:    svc.Name,
		RunURL:     "/api/hurl/run?service=" + esc + "&file=" + url.QueryEscape(clean),
		HTTPRunURL: "/api/hurl/run?service=" + esc + "&file=" + url.QueryEscape(clean) + "&mode=http",
		EditURL:    "/api/hurl/edit?service=" + esc + "&path=" + url.QueryEscape(clean),
		ImportURL:  "/api/scenario/import?service=" + esc + "&path=" + url.QueryEscape(clean),
		Case:       caseData(caseTarget{svc: svc, path: clean}),
	}
	src, err := os.ReadFile(clean)
	if err != nil {
		data.Error = err.Error()
		return data
	}
	data.Source = string(src)
	pf := hurlcore.ParseSteps(string(src))
	data.Header = pf.Header
	for _, s := range pf.Steps {
		data.Steps = append(data.Steps, templates.StepView{
			Index: s.Index, Title: s.Title, Desc: s.Description,
			Method: s.Method, URL: s.URL, Status: s.Status, Asserts: s.Asserts, Raw: s.Raw,
		})
	}
	return data
}

// reportDir is the HTML/JSON report directory (shared by the workspace: it shows
// the latest run only, old files are removed before each run). In per-project
// docker mode workspaceRoot is the project directory → /opt/stend/report (rw layer).
func (m *Module) reportDir() string { return filepath.Join(m.workspaceRoot, "report") }

// hostReportDir is the report of the runs made on the host (`make suite`): the
// project's report/ mounted read-only, so a run from the UI, done as root in the
// container, never writes into it and leaves the host nothing it cannot remove.
func (m *Module) hostReportDir() string {
	return filepath.Join(m.workspaceRoot, "host-report")
}

// latestReportDir is the report directory of the latest run: the host's when its
// index.html is newer than the UI's, the UI's otherwise (also when the host report
// is not mounted). Both have coverage/: the same host directory is mounted there.
func (m *Module) latestReportDir() string {
	modified := func(dir string) time.Time {
		fi, err := os.Stat(filepath.Join(dir, "index.html"))
		if err != nil {
			return time.Time{}
		}
		return fi.ModTime()
	}
	if host := m.hostReportDir(); modified(host).After(modified(m.reportDir())) {
		return host
	}
	return m.reportDir()
}

// reportFiles serves the report of the latest run under /api/hurl/report/: the hurl
// HTML report and coverage/, whether the run was made from the UI or on the host.
func (m *Module) reportFiles() http.Handler {
	return http.StripPrefix("/api/hurl/report/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.FileServer(http.Dir(m.latestReportDir())).ServeHTTP(w, r)
	}))
}

// resolveRun returns the suites to run, at least one and each with a file: the
// one of ?suite=, all of them for suite=all, or that of ?file= with this file
// alone, without its matrix. The file must be inside <serviceDir>/tests.
func (m *Module) resolveRun(r *http.Request) ([]hurlcore.Suite, error) {
	svc, err := m.resolveService(r)
	if err != nil {
		return nil, err
	}
	name := r.URL.Query().Get("suite")
	if name == "" {
		clean, err := m.validateFile(svc.Dir, r.URL.Query().Get("file"))
		if err != nil {
			return nil, err
		}
		dir, err := filepath.Rel(filepath.Join(svc.Dir, "tests"), filepath.Dir(clean))
		if err != nil {
			return nil, err
		}
		s := hurlcore.LoadSuite(svc.Dir, dir)
		s.Files, s.Matrix = []string{clean}, nil
		return []hurlcore.Suite{s}, nil
	}
	var suites []hurlcore.Suite
	for _, s := range svc.Collection.Suites {
		switch {
		case name == "all" && len(s.Files) > 0:
			suites = append(suites, s)
		case name == s.Name && len(s.Files) == 0:
			return nil, fmt.Errorf("suite is empty: %s", name)
		case name == s.Name:
			return []hurlcore.Suite{s}, nil
		}
	}
	if len(suites) > 0 {
		return suites, nil
	}
	if name == "all" {
		return nil, fmt.Errorf("no suites found for service %s", svc.Name)
	}
	return nil, fmt.Errorf("suite not found: %s", name)
}

// validatePath cleans and checks a .hurl path: it must be inside
// <serviceDir>/tests and end with .hurl (no existence check, so it works for
// saving new files). Blocks path traversal (filepath.Clean + a strict prefix).
func (m *Module) validatePath(serviceDir, file string) (string, error) {
	if file == "" {
		return "", fmt.Errorf("no file path given")
	}
	clean := filepath.Clean(file)
	testsRoot := filepath.Join(serviceDir, "tests")
	if !strings.HasPrefix(clean, testsRoot+string(filepath.Separator)) || !strings.HasSuffix(clean, ".hurl") {
		return "", fmt.Errorf("invalid path: %s", file)
	}
	return clean, nil
}

// validateFile is validatePath + an existence check (for running/viewing).
func (m *Module) validateFile(serviceDir, file string) (string, error) {
	clean, err := m.validatePath(serviceDir, file)
	if err != nil {
		return "", err
	}
	if !hurlcore.FileExists(clean) {
		return "", fmt.Errorf("file not found: %s", file)
	}
	return clean, nil
}
