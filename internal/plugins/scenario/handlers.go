package scenario

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/plugins/scenario/templates"
	sc "github.com/assanoff/stend/internal/scenario"
	"github.com/assanoff/stend/internal/ui/shell"
	"github.com/assanoff/stend/internal/ui/sse"
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// listPage lists bundles by service (GET /api/scenario).
func (m *module) listPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	ws, err := hurlcore.DiscoverWorkspace(m.workspaceRoot)
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	var v templates.ListView
	for _, svc := range ws.Services {
		esc := url.QueryEscape(svc.Name)
		ss := templates.ServiceScenarios{Service: svc.Name, NewURL: "/api/scenario/edit?service=" + esc + "&new=1"}
		paths, err := sc.Discover(svc.Dir)
		if err != nil {
			_ = templates.Status(false, "list the scenarios of "+svc.Name+": "+err.Error()).Render(r.Context(), w)
			return
		}
		for _, p := range paths {
			name := strings.TrimSuffix(filepath.Base(p), ".scenario.yaml")
			ss.Scenarios = append(ss.Scenarios, templates.ScenarioLink{
				Name: name, EditURL: "/api/scenario/edit?service=" + esc + "&path=" + url.QueryEscape(p),
			})
		}
		v.Services = append(v.Services, ss)
	}
	_ = templates.ListPage(v).Render(r.Context(), w)
}

// editPage is the bundle editor (GET /api/scenario/edit?service=[&path=|&new=1]).
func (m *module) editPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(r.URL.Query().Get("service"))
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	s := &sc.Scenario{}
	path := r.URL.Query().Get("path")
	if path != "" {
		clean, err := m.validateScenarioPath(svc.Dir, path)
		if err != nil {
			_ = templates.Status(false, err.Error()).Render(r.Context(), w)
			return
		}
		if loaded, err := sc.Load(clean); err == nil {
			s = loaded
		}
		path = clean
	}
	_ = templates.EditPage(templates.ToEditView(svc.Name, path, s, m.refOptions(svc))).Render(r.Context(), w)
}

// importPage is "To scenario" from hurl: a .hurl test → a bundle with one ref step
// (GET /api/scenario/import?service=&path=<abs .hurl>).
func (m *module) importPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(r.URL.Query().Get("service"))
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	hp := r.URL.Query().Get("path")
	if hp == "" || !strings.HasSuffix(hp, ".hurl") {
		_ = templates.Status(false, "invalid .hurl path").Render(r.Context(), w)
		return
	}
	s := sc.FromRef(m.relRef(svc.Dir, hp))
	_ = templates.EditPage(templates.ToEditView(svc.Name, "", s, m.refOptions(svc))).Render(r.Context(), w)
}

// mutate applies an operation (add_ref/add_hurl/remove/up/down/reorder) to the steps
// parsed from the form and re-renders the form (POST /api/scenario/mutate?op=&i=).
func (m *module) mutate(w http.ResponseWriter, r *http.Request) {
	fd := parseForm(r.FormValue)
	var refs []string // none to offer without a service: the form keeps its steps
	if svc, err := m.resolveService(fd.Service); err == nil {
		refs = m.refOptions(svc)
	}
	q := r.URL.Query()
	i, err := strconv.Atoi(q.Get("i"))
	if err != nil {
		i = -1 // no step
	}
	switch q.Get("op") {
	case "add_ref":
		fd.Steps = append(fd.Steps, templates.StepView{Kind: "ref"})
	case "add_hurl":
		fd.Steps = append(fd.Steps, templates.StepView{Kind: "hurl"})
	case "remove":
		if i >= 0 && i < len(fd.Steps) {
			fd.Steps = append(fd.Steps[:i], fd.Steps[i+1:]...)
		}
	case "up":
		if i > 0 && i < len(fd.Steps) {
			fd.Steps[i-1], fd.Steps[i] = fd.Steps[i], fd.Steps[i-1]
		}
	case "down":
		if i >= 0 && i < len(fd.Steps)-1 {
			fd.Steps[i+1], fd.Steps[i] = fd.Steps[i], fd.Steps[i+1]
		}
	case "reorder":
		fd.Steps = reorderSteps(fd.Steps, q.Get("order"))
	}
	reindex(fd.Steps)
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.FormFragment(formView(fd, refs)).Render(r.Context(), w)
}

// reorderSteps reorders steps by a list of original indexes "2,0,1" (drag-drop);
// duplicates/out-of-range are ignored, missing ones are appended at the end.
func reorderSteps(steps []templates.StepView, order string) []templates.StepView {
	if order == "" {
		return steps
	}
	seen := make([]bool, len(steps))
	out := make([]templates.StepView, 0, len(steps))
	for tok := range strings.SplitSeq(order, ",") {
		idx, err := strconv.Atoi(strings.TrimSpace(tok))
		if err != nil || idx < 0 || idx >= len(steps) || seen[idx] {
			continue
		}
		seen[idx] = true
		out = append(out, steps[idx])
	}
	for i, was := range seen {
		if !was {
			out = append(out, steps[i])
		}
	}
	return out
}

// preview compiles the form into .hurl (POST /api/scenario/preview).
func (m *module) preview(w http.ResponseWriter, r *http.Request) {
	fd := parseForm(r.FormValue)
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(fd.Service)
	if err != nil {
		_ = templates.Preview("", err.Error()).Render(r.Context(), w)
		return
	}
	out, err := sc.Compile(fd.toScenario(), sc.DirResolver(svc.Dir))
	if err != nil {
		if errors.Is(err, sc.ErrRef) {
			w.WriteHeader(http.StatusBadRequest)
		}
		_ = templates.Preview("", err.Error()).Render(r.Context(), w)
		return
	}
	diag := ""
	if ok, d, cerr := hurlcore.CheckContent(r.Context(), out.Hurl); cerr == nil && !ok {
		diag = d
	}
	_ = templates.Preview(out.Hurl, diag).Render(r.Context(), w)
}

// save serializes the form to YAML and writes it to <service>/scenarios (POST /api/scenario/save).
func (m *module) save(w http.ResponseWriter, r *http.Request) {
	fd := parseForm(r.FormValue)
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(fd.Service)
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	s := fd.toScenario()
	if err := refusedRef(svc.Dir, s); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	clean, err := m.resolveSavePath(svc.Dir, fd.Path, s.Name)
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	data, err := sc.Marshal(s)
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	if err := atomicWrite(clean, data); err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	_ = templates.Status(true, "saved: "+clean).Render(r.Context(), w)
}

// run saves the bundle and serves the SSE run fragment (POST /api/scenario/run).
func (m *module) run(w http.ResponseWriter, r *http.Request) {
	fd := parseForm(r.FormValue)
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(fd.Service)
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	s := fd.toScenario()
	if err := refusedRef(svc.Dir, s); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	clean, err := m.resolveSavePath(svc.Dir, fd.Path, s.Name)
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	data, err := sc.Marshal(s)
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	if err := atomicWrite(clean, data); err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	events := "/api/scenario/events?service=" + url.QueryEscape(svc.Name) + "&path=" + url.QueryEscape(clean)
	_ = templates.RunView(events).Render(r.Context(), w)
}

// events compiles the saved bundle into ONE .hurl and streams the run line by line (SSE).
func (m *module) events(w http.ResponseWriter, r *http.Request) {
	rc := sse.Start(w)
	fail := func(err error) {
		sse.Part(w, rc, "done", `<div class="alert alert-error">`+html.EscapeString(err.Error())+`</div>`)
	}

	svc, err := m.resolveService(r.URL.Query().Get("service"))
	if err != nil {
		fail(err)
		return
	}
	clean, err := m.validateScenarioPath(svc.Dir, r.URL.Query().Get("path"))
	if err != nil {
		fail(err)
		return
	}
	s, err := sc.Load(clean)
	if err != nil {
		fail(err)
		return
	}
	out, err := sc.Compile(s, sc.DirResolver(svc.Dir))
	if err != nil {
		fail(err)
		return
	}
	dir, err := os.MkdirTemp("", "scenario-run-*")
	if err != nil {
		fail(err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	hurlPath := filepath.Join(dir, "scenario.hurl")
	if err := os.WriteFile(hurlPath, []byte(out.Hurl), 0o644); err != nil {
		fail(err)
		return
	}
	var varFiles []string
	if out.Vars != "" {
		varsPath := filepath.Join(dir, "vars.env")
		if err := os.WriteFile(varsPath, []byte(out.Vars), 0o644); err != nil {
			fail(err)
			return
		}
		varFiles = []string{varsPath}
	}

	emit := func(line string) { sse.Line(w, rc, line) }
	ok, rerr := hurlcore.Run(r.Context(), hurlPath,
		hurlcore.Options{Mode: hurlcore.ModeTest, VarFiles: varFiles, ExtraVars: m.extraVars}, emit)
	cls, msg := "alert-success", shell.StatusIcon(true)+" bundle passed"
	if rerr != nil {
		cls, msg = "alert-error", shell.StatusIcon(false)+" run error: "+html.EscapeString(rerr.Error())
	} else if !ok {
		cls, msg = "alert-error", shell.StatusIcon(false)+" bundle failed"
	}
	sse.Part(w, rc, "done", fmt.Sprintf(`<div class="alert %s">%s</div>`, cls, msg))
}

// formView builds an EditView from the parsed form + the service's ref options.
func formView(fd formData, refs []string) templates.EditView {
	return templates.EditView{
		Service: fd.Service, Path: fd.Path, Name: fd.Name,
		Description: fd.Description, Vars: fd.Vars, Steps: fd.Steps, RefOptions: refs,
	}
}

// refOptions returns relative paths of all the service's .hurl tests (for the ref step select).
func (m *module) refOptions(svc *hurlcore.Service) []string {
	var out []string
	if svc.Collection != nil {
		for _, s := range svc.Collection.Suites {
			for _, f := range s.Files {
				out = append(out, m.relRef(svc.Dir, f))
			}
		}
	}
	return out
}

// relRef makes a path relative to the service directory (otherwise returns it as is).
func (m *module) relRef(serviceDir, p string) string {
	rel, err := filepath.Rel(serviceDir, filepath.Clean(p))
	if err != nil || strings.HasPrefix(rel, "..") {
		return p
	}
	return rel
}

// refusedRef returns the error of the first ref of s that is not a test of the
// service (sc.ErrRef), nil without one. A ref that is only missing is not
// refused: the preview and the run tell it.
func refusedRef(serviceDir string, s *sc.Scenario) error {
	resolve := sc.DirResolver(serviceDir)
	for i, step := range s.Steps {
		if !step.IsRef() {
			continue
		}
		if _, err := resolve(step.Ref); errors.Is(err, sc.ErrRef) {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	return nil
}

// validateScenarioPath checks the path is inside <service>/scenarios with the .scenario.yaml suffix.
func (m *module) validateScenarioPath(serviceDir, path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("no path given")
	}
	clean := filepath.Clean(path)
	root := filepath.Join(serviceDir, "scenarios")
	if !strings.HasPrefix(clean, root+string(filepath.Separator)) || !strings.HasSuffix(clean, ".scenario.yaml") {
		return "", fmt.Errorf("invalid path: %s", path)
	}
	return clean, nil
}

// resolveSavePath returns the given path or <service>/scenarios/<name>.scenario.yaml.
func (m *module) resolveSavePath(serviceDir, path, name string) (string, error) {
	if path != "" {
		return m.validateScenarioPath(serviceDir, path)
	}
	if !nameRE.MatchString(name) {
		return "", fmt.Errorf("give a valid bundle name (letters/digits/._-)")
	}
	return filepath.Join(serviceDir, "scenarios", name+".scenario.yaml"), nil
}

// atomicWrite writes a file atomically (temp+rename), creating the directory.
func atomicWrite(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".scenario-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
