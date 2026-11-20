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
	// calls its own /api/querier to reset the DB between matrix variants
	// (truncate strategies; remigrate needs docker and is unavailable in the UI).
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

// treePage renders the navigation page: services → suites → files on the left (GET /api/hurl).
func (m *Module) treePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.Page(m.buildPageView()).Render(r.Context(), w)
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

// navFragment re-renders only the left navigation (GET /api/hurl/nav). The aside
// listens for the hurl-refresh-nav event (HX-Trigger from creating a suite/file)
// and swaps itself with this fragment, so new suites/files appear without a reload.
func (m *Module) navFragment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.NavAside(m.buildPageView()).Render(r.Context(), w)
}

// buildPageView builds the navigation model from the workspace (services → suites → files).
func (m *Module) buildPageView() templates.PageView {
	ws, _ := hurlcore.DiscoverWorkspace(m.workspaceRoot)
	view := templates.PageView{Root: m.workspaceRoot}
	if ws == nil {
		return view
	}
	for si, s := range ws.Services {
		esc := url.QueryEscape(s.Name)
		sv := templates.ServiceView{
			Name:          s.Name,
			Open:          si == 0,
			RunAllURL:     "/api/hurl/run?suite=all&service=" + esc,
			ConfigURL:     "/api/hurl/config?service=" + esc,
			EnvProjectURL: "/api/hurl/config?service=" + esc + "&file=.env.project",
			NewSuiteURL:   "/api/hurl/suite?service=" + esc,
			LiveID:        templates.LiveID(s.Name),
		}
		known := map[string]bool{}
		if s.Collection != nil {
			for _, suite := range s.Collection.Suites {
				known[suite.Name] = true
				suiteEsc := url.QueryEscape(suite.Name)
				suv := templates.SuiteView{
					Name:        suite.Name,
					Reset:       resetLabel(suite),
					ResetTitle:  resetTitle(suite),
					Matrix:      matrixLabel(suite),
					MatrixTitle: matrixTitle(suite),
					LiveID:      templates.SuiteLiveID(filepath.Join(s.Dir, "tests", suite.Name)),
					RunURL:      "/api/hurl/run?service=" + esc + "&suite=" + suiteEsc,
					ConfigURL:   "/api/hurl/config?service=" + esc + "&suite=" + suiteEsc,
					DocURL:      "/api/hurl/doc?service=" + esc + "&suite=" + suiteEsc,
					NewFileURL:  "/api/hurl/file?service=" + esc + "&suite=" + suiteEsc,
				}
				for _, f := range suite.Files {
					suv.Files = append(suv.Files, templates.FileView{
						Name:     filepath.Base(f),
						Path:     f,
						ResultID: templates.ResultID(f),
						RunURL:   "/api/hurl/run?service=" + esc + "&file=" + url.QueryEscape(f),
						FileURL:  "/api/hurl/file?service=" + esc + "&path=" + url.QueryEscape(f),
					})
					view.HasTest = true
					sv.FileCount++
				}
				sv.Suites = append(sv.Suites, suv)
			}
		}
		// Core discovery drops empty suites (directories without .hurl), but the UI
		// must show them: otherwise a suite just created with the button is invisible
		// and no file can be added to it. Mark it Open, so it's visibly empty and the
		// "+ file" button is at hand.
		for _, name := range emptySuiteDirs(s.Dir, known) {
			suiteEsc := url.QueryEscape(name)
			sv.Suites = append(sv.Suites, templates.SuiteView{
				Name:       name,
				Reset:      "no reset",
				ResetTitle: "before the suite: none",
				LiveID:     templates.SuiteLiveID(filepath.Join(s.Dir, "tests", name)),
				Open:       true,
				RunURL:     "/api/hurl/run?service=" + esc + "&suite=" + suiteEsc,
				ConfigURL:  "/api/hurl/config?service=" + esc + "&suite=" + suiteEsc,
				DocURL:     "/api/hurl/doc?service=" + esc + "&suite=" + suiteEsc,
				NewFileURL: "/api/hurl/file?service=" + esc + "&suite=" + suiteEsc,
			})
		}
		view.Services = append(view.Services, sv)
	}
	return view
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
// /api/hurl/run). mode=http runs "as plain HTTP" (no asserts, responses shown).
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
func (m *Module) events(w http.ResponseWriter, r *http.Request) {
	rc := sse.Start(w)

	// a single step (?index=): run just one request from the file.
	if r.URL.Query().Get("index") != "" {
		m.eventsStep(w, r, rc)
		return
	}

	files, err := m.resolveFiles(r)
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

	// If the suite defines a matrix, run the files once per combination, injecting
	// its values as --variable (on top of vars.env). The UI can't expand app-env
	// keys (no docker access to restart the container), so they are left out of the
	// UI matrix with a warning.
	suite := m.resolveSuite(r)
	var hurlMatrix, appEnvMatrix []hurlcore.MatrixVar
	if suite != nil {
		hurlMatrix, appEnvMatrix = hurlcore.FilterMatrix(suite.Matrix, suite.AppEnv)
	}
	variants, dropped := hurlcore.ExpandMatrix(hurlMatrix)
	if len(appEnvMatrix) > 0 {
		names := make([]string, 0, len(appEnvMatrix))
		for _, mv := range appEnvMatrix {
			names = append(names, mv.Name)
		}
		emit("⚠ the app-env matrix (" + strings.Join(names, ", ") + ") needs a container restart — run it via `stend suite` (CLI), not in the UI")
	}

	// A test run goes to the live progress of the navigation, file by file; a run
	// as plain HTTP is no test run and leaves it alone (track is nil).
	var track *liveTrack
	if !httpMode {
		track = m.trackRun(r, files, len(files)*max(1, len(variants)))
		defer track.end()
	}

	// runFiles runs the whole file list with the variant's extra variables (nil for
	// a regular run) and returns the passed/failed counters.
	runFiles := func(extra []string) (int, int) {
		var p, f int
		for _, file := range files {
			if runCtx.Err() != nil {
				break // the page of a run as plain HTTP has gone: no file to run for it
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
	if len(variants) == 0 {
		passed, failed = runFiles(nil)
	} else {
		if dropped > 0 {
			emit(fmt.Sprintf("⚠ matrix truncated to %d variants, %d dropped", hurlcore.MaxMatrixVariants, dropped))
		}
		emit(fmt.Sprintf("matrix: %d variant(s) — %s", len(variants), hurlcore.MatrixSummary(hurlMatrix)))
		for i, v := range variants {
			// Between variants we apply before-reset of the dataset (parity with `stend
			// suite`): without it state accumulates from variant to variant. UI supports
			// only truncate strategies (its own /api/querier); remigrate requires
			// docker → we warn about it. We don't reset before the first variant —
			// we preserve existing semantics (in-file truncate of the first file).
			if i > 0 && suite != nil {
				handled, rerr := hurlcore.ResetViaQuerier(runCtx, m.selfBase, suite.Before)
				switch {
				case rerr != nil:
					emit("⚠ reset before=" + suite.Before + " between variants: " + rerr.Error())
				case !handled:
					emit("⚠ before=" + suite.Before + " between matrix variants is unavailable in the UI (needs docker) — run the full pass via `stend suite`")
				}
			}
			emit("── variant: " + v.Label + " ──")
			p, f := runFiles(v.Vars)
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

// entryData builds a file's entry view model: action URLs + the description
// header + named steps (ParseSteps). Used by fileView and by step saving.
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

// resolveSuite returns the suite named by ?suite=<name>. Only for a single named
// suite: nil for "all" and for a single file.
func (m *Module) resolveSuite(r *http.Request) *hurlcore.Suite {
	suite := r.URL.Query().Get("suite")
	if suite == "" || suite == "all" {
		return nil
	}
	svc, err := m.resolveService(r)
	if err != nil || svc.Collection == nil {
		return nil
	}
	for i := range svc.Collection.Suites {
		if svc.Collection.Suites[i].Name == suite {
			return &svc.Collection.Suites[i]
		}
	}
	return nil
}

// resolveFiles returns the files to run (a single file= or the whole suite=all
// within the service ?service=), validating paths inside <serviceDir>/tests.
func (m *Module) resolveFiles(r *http.Request) ([]string, error) {
	svc, err := m.resolveService(r)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	suite := q.Get("suite")
	if suite == "all" {
		if svc.Collection == nil {
			return nil, fmt.Errorf("no suites found for service %s", svc.Name)
		}
		var files []string
		for _, s := range svc.Collection.Suites {
			files = append(files, s.Files...)
		}
		if len(files) == 0 {
			return nil, fmt.Errorf("no suites found for service %s", svc.Name)
		}
		return files, nil
	}
	if suite != "" {
		if svc.Collection != nil {
			for _, s := range svc.Collection.Suites {
				if s.Name == suite {
					if len(s.Files) == 0 {
						return nil, fmt.Errorf("suite is empty: %s", suite)
					}
					return s.Files, nil
				}
			}
		}
		return nil, fmt.Errorf("suite not found: %s", suite)
	}
	clean, err := m.validateFile(svc.Dir, q.Get("file"))
	if err != nil {
		return nil, err
	}
	return []string{clean}, nil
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
