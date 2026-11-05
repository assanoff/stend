package scenario

import (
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
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// listPage lists bundles by service (GET /api/scenario).
func (m *Module) listPage(w http.ResponseWriter, r *http.Request) {
	ws, _ := hurlcore.DiscoverWorkspace(m.workspaceRoot)
	var v templates.ListView
	if ws != nil {
		for _, svc := range ws.Services {
			esc := url.QueryEscape(svc.Name)
			ss := templates.ServiceScenarios{Service: svc.Name, NewURL: "/api/scenario/edit?service=" + esc + "&new=1"}
			paths, _ := sc.Discover(svc.Dir)
			for _, p := range paths {
				name := strings.TrimSuffix(filepath.Base(p), ".scenario.yaml")
				ss.Scenarios = append(ss.Scenarios, templates.ScenarioLink{
					Name: name, EditURL: "/api/scenario/edit?service=" + esc + "&path=" + url.QueryEscape(p),
				})
			}
			v.Services = append(v.Services, ss)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.ListPage(v).Render(r.Context(), w)
}

// editPage is the bundle editor (GET /api/scenario/edit?service=[&path=|&new=1]).
func (m *Module) editPage(w http.ResponseWriter, r *http.Request) {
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
func (m *Module) importPage(w http.ResponseWriter, r *http.Request) {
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
func (m *Module) mutate(w http.ResponseWriter, r *http.Request) {
	fd := parseForm(r.FormValue)
	svc, _ := m.resolveService(fd.Service)
	q := r.URL.Query()
	i, _ := strconv.Atoi(q.Get("i"))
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
	_ = templates.FormFragment(m.formView(svc, fd)).Render(r.Context(), w)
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
func (m *Module) preview(w http.ResponseWriter, r *http.Request) {
	fd := parseForm(r.FormValue)
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(fd.Service)
	if err != nil {
		_ = templates.Preview("", err.Error()).Render(r.Context(), w)
		return
	}
	out, err := sc.Compile(fd.toScenario(), m.resolver(svc.Dir))
	if err != nil {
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
func (m *Module) save(w http.ResponseWriter, r *http.Request) {
	fd := parseForm(r.FormValue)
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(fd.Service)
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	s := fd.toScenario()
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
func (m *Module) run(w http.ResponseWriter, r *http.Request) {
	fd := parseForm(r.FormValue)
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(fd.Service)
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	s := fd.toScenario()
	clean, err := m.resolveSavePath(svc.Dir, fd.Path, s.Name)
	if err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	data, _ := sc.Marshal(s)
	if err := atomicWrite(clean, data); err != nil {
		_ = templates.Status(false, err.Error()).Render(r.Context(), w)
		return
	}
	events := "/api/scenario/events?service=" + url.QueryEscape(svc.Name) + "&path=" + url.QueryEscape(clean)
	_ = templates.RunView(events).Render(r.Context(), w)
}

// events compiles the saved bundle into ONE .hurl and streams the run line by line (SSE).
func (m *Module) events(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")

	svc, err := m.resolveService(r.URL.Query().Get("service"))
	if err != nil {
		sseEvent(w, rc, "done", `<div class="alert alert-error">`+html.EscapeString(err.Error())+`</div>`)
		return
	}
	clean, err := m.validateScenarioPath(svc.Dir, r.URL.Query().Get("path"))
	if err != nil {
		sseEvent(w, rc, "done", `<div class="alert alert-error">`+html.EscapeString(err.Error())+`</div>`)
		return
	}
	s, err := sc.Load(clean)
	if err != nil {
		sseEvent(w, rc, "done", `<div class="alert alert-error">`+html.EscapeString(err.Error())+`</div>`)
		return
	}
	out, err := sc.Compile(s, m.resolver(svc.Dir))
	if err != nil {
		sseEvent(w, rc, "done", `<div class="alert alert-error">`+html.EscapeString(err.Error())+`</div>`)
		return
	}
	dir, err := os.MkdirTemp("", "scenario-run-*")
	if err != nil {
		sseEvent(w, rc, "done", `<div class="alert alert-error">`+html.EscapeString(err.Error())+`</div>`)
		return
	}
	defer os.RemoveAll(dir)
	hurlPath := filepath.Join(dir, "scenario.hurl")
	_ = os.WriteFile(hurlPath, []byte(out.Hurl), 0o644)
	var varFiles []string
	if out.Vars != "" {
		varsPath := filepath.Join(dir, "vars.env")
		_ = os.WriteFile(varsPath, []byte(out.Vars), 0o644)
		varFiles = []string{varsPath}
	}

	emit := func(line string) { sseEvent(w, rc, "line", `<div>`+html.EscapeString(line)+`</div>`) }
	ok, rerr := hurlcore.Run(r.Context(), hurlPath,
		hurlcore.Options{Mode: hurlcore.ModeTest, VarFiles: varFiles, ExtraVars: m.extraVars}, emit)
	cls, msg := "alert-success", statusIcon(true)+" bundle passed"
	if rerr != nil {
		cls, msg = "alert-error", statusIcon(false)+" run error: "+html.EscapeString(rerr.Error())
	} else if !ok {
		cls, msg = "alert-error", statusIcon(false)+" bundle failed"
	}
	sseEvent(w, rc, "done", fmt.Sprintf(`<div class="alert %s">%s</div>`, cls, msg))
}

// formView builds an EditView from the parsed form + the service's ref options.
func (m *Module) formView(svc *hurlcore.Service, fd formData) templates.EditView {
	var opts []string
	if svc != nil {
		opts = m.refOptions(svc)
	}
	return templates.EditView{
		Service: fd.Service, Path: fd.Path, Name: fd.Name,
		Description: fd.Description, Vars: fd.Vars, Steps: fd.Steps, RefOptions: opts,
	}
}

// refOptions returns relative paths of all the service's .hurl tests (for the ref step select).
func (m *Module) refOptions(svc *hurlcore.Service) []string {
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
func (m *Module) relRef(serviceDir, p string) string {
	if rel, err := filepath.Rel(serviceDir, filepath.Clean(p)); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return p
}

// resolver reads a ref step's .hurl relative to the service directory.
func (m *Module) resolver(serviceDir string) sc.RefResolver {
	return func(ref string) (string, error) {
		b, err := os.ReadFile(filepath.Join(serviceDir, ref))
		return string(b), err
	}
}

// validateScenarioPath checks the path is inside <service>/scenarios with the .scenario.yaml suffix.
func (m *Module) validateScenarioPath(serviceDir, path string) (string, error) {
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
func (m *Module) resolveSavePath(serviceDir, path, name string) (string, error) {
	if path != "" {
		return m.validateScenarioPath(serviceDir, path)
	}
	if !nameRE.MatchString(name) {
		return "", fmt.Errorf("give a valid bundle name (letters/digits/._-)")
	}
	return filepath.Join(serviceDir, "scenarios", name+".scenario.yaml"), nil
}

// statusIcon returns the run status icon (as in the hurl module): a filled
// circle-check or circle-x in the status color.
func statusIcon(ok bool) string {
	if ok {
		return `<span role="img" aria-label="passed">` +
			shell.IconHTML("circle-check", true, "text-success") + `</span>`
	}
	return `<span role="img" aria-label="failed">` +
		shell.IconHTML("circle-x", true, "text-danger") + `</span>`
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
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// sseEvent writes an SSE event (multi-line data is split into lines).
func sseEvent(w http.ResponseWriter, rc *http.ResponseController, event, data string) {
	fmt.Fprintf(w, "event: %s\n", event)
	for line := range strings.SplitSeq(data, "\n") {
		fmt.Fprintf(w, "data: %s\n", line)
	}
	fmt.Fprint(w, "\n")
	_ = rc.Flush()
}
