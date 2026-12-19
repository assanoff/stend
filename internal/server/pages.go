package server

// The pages of the server, in the browser: the projects of the history and
// its runs, live through the events of events.go. A page is a templ
// component of internal/server/ui; the rows that the events swap are the
// fragments of fragments.go, rendered the same way on the page and in its
// stream.

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/assanoff/skit/rest/router"

	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/server/ui"
)

// statuses are the states a run is filtered by, in the order of its life.
var statuses = []history.Status{history.Queued, history.Running,
	history.Passed, history.Failed, history.Aborted, history.Canceled,
	history.Interrupted}

// pageRoutes adds the routes of the pages to r.
func (s *Server) pageRoutes(r *router.Router) {
	r.HandleFunc("GET /{$}", home)
	r.HandleFunc("GET /projects", s.projectsPage)
	r.HandleFunc("POST /projects", s.addProjectPage)
	r.HandleFunc("GET /runs", s.runsPage)
}

// home sends the root to the first page of the navigation.
func home(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, ui.Nav()[0].Href, http.StatusFound)
}

// projectsPage answers the projects page.
func (s *Server) projectsPage(w http.ResponseWriter, r *http.Request) {
	var v ui.ProjectsView
	if !s.fillProjects(w, r, &v) {
		return
	}
	s.render(w, r, http.StatusOK, ui.ProjectsPage(v))
}

// addProjectPage adds the project of the directory of the form, as POST
// /api/projects does, and answers the projects page with it, or with why
// it was not added (400) and the directory as it was given.
func (s *Server) addProjectPage(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	status := http.StatusOK
	var v ui.ProjectsView
	p, err := s.addProjectForm(r)
	var bad badInput
	switch {
	case err == nil:
		v.Added = "Added the project " + p.Name + ": " + p.Dir
	case errors.As(err, &bad):
		status, v.Error = http.StatusBadRequest, bad.Error()
		v.Dir = r.PostFormValue("dir")
	default:
		s.failPage(w, r, err)
		return
	}
	if !s.fillProjects(w, r, &v) {
		return
	}
	s.render(w, r, status, ui.ProjectsPage(v))
}

// badInput is an error of a form that a person can correct.
type badInput struct {
	error
}

// addProjectForm records the project of the directory of the form of r;
// a form or a directory that is not one is a badInput.
func (s *Server) addProjectForm(r *http.Request) (history.Project, error) {
	if err := r.ParseForm(); err != nil {
		return history.Project{}, badInput{err}
	}
	dir := strings.TrimSpace(r.PostFormValue("dir"))
	name, root, hasManifest, err := projectOfDir(dir)
	if err != nil {
		return history.Project{}, badInput{err}
	}
	return s.store.EnsureProject(r.Context(), name, root, hasManifest)
}

// fillProjects fills v with the projects of the history and their latest
// runs. It tells whether it went well; when not, it has answered the
// error.
func (s *Server) fillProjects(w http.ResponseWriter, r *http.Request,
	v *ui.ProjectsView) bool {
	ctx := r.Context()
	if _, err := s.store.InterruptStale(ctx); err != nil {
		s.failPage(w, r, err)
		return false
	}
	projects, err := s.store.Projects(ctx)
	if err != nil {
		s.failPage(w, r, err)
		return false
	}
	holds, err := s.holds(ctx)
	if err != nil {
		s.failPage(w, r, err)
		return false
	}
	now := time.Now()
	v.Projects = make([]ui.ProjectRow, len(projects))
	for i, p := range projects {
		runs, err := s.store.Runs(ctx, history.RunFilter{Project: p.Name,
			Limit: 1})
		if err != nil {
			s.failPage(w, r, err)
			return false
		}
		v.Projects[i] = ui.ProjectRow{Name: p.Name, Dir: p.Dir,
			Manifest: p.Manifest}
		if len(runs) > 0 {
			v.Projects[i].Last = lastRun(runs[0], holds[runs[0].Stand], now)
		}
	}
	return true
}

// lastRun returns the run r as the row of its project shows it, with the
// hold of its stand at now.
func lastRun(r history.Run, hold history.Hold, now time.Time) ui.LastRun {
	when := r.StartedAt
	if when.IsZero() {
		when = r.CreatedAt
	}
	return ui.LastRun{
		ID:         r.ID,
		StatusHTML: statusTag(r, hold, now),
		WhenHTML:   timeHTML(when),
		Started:    !r.StartedAt.IsZero(),
		Passed:     r.Passed,
		Failed:     r.Failed,
	}
}

// holds returns the holds of the stands of the history, by id.
func (s *Server) holds(ctx context.Context) (map[string]history.Hold,
	error) {
	envs, err := s.store.Envs(ctx)
	if err != nil {
		return nil, err
	}
	holds := make(map[string]history.Hold, len(envs))
	for _, e := range envs {
		holds[e.ID] = e.Hold
	}
	return holds, nil
}

// runsPage answers the runs page of the filter of ?project=, ?status= and
// ?limit=, as GET /api/runs takes them; a filter that is not valid is a
// page that says why (400).
func (s *Server) runsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	v := ui.RunsView{Project: q.Get("project"), Status: q.Get("status"),
		Limit: q.Get("limit")}
	for _, st := range statuses {
		v.Statuses = append(v.Statuses, string(st))
	}
	projects, err := s.store.Projects(ctx)
	if err != nil {
		s.failPage(w, r, err)
		return
	}
	for _, p := range projects {
		v.Projects = append(v.Projects, p.Name)
	}
	if v.Project != "" && !hasProject(projects, v.Project) {
		v.Projects = append(v.Projects, v.Project)
	}
	f, err := runFilter(q)
	if err != nil {
		v.Error = err.Error()
		s.render(w, r, http.StatusBadRequest, ui.RunsPage(v))
		return
	}
	if _, err := s.store.InterruptStale(ctx); err != nil {
		s.failPage(w, r, err)
		return
	}
	runs, err := s.store.Runs(ctx, f)
	if err != nil {
		s.failPage(w, r, err)
		return
	}
	holds, err := s.holds(ctx)
	if err != nil {
		s.failPage(w, r, err)
		return
	}
	v.RowsHTML = runsBody(runs, holds, time.Now(), false)
	v.Events = runsEvents(v.Project, v.Status, v.Limit)
	s.render(w, r, http.StatusOK, ui.RunsPage(v))
}

// hasProject tells whether projects hold the project name.
func hasProject(projects []history.Project, name string) bool {
	for _, p := range projects {
		if p.Name == name {
			return true
		}
	}
	return false
}

// runsEvents returns the URL of the live events of the runs list of the
// filter project, status and limit ("" for none).
func runsEvents(project, status, limit string) string {
	q := url.Values{"page": {"runs"}}
	if project != "" {
		q.Set("project", project)
	}
	if status != "" {
		q.Set("status", status)
	}
	if limit != "" {
		q.Set("limit", limit)
	}
	return "/events?" + q.Encode()
}

// render answers r with status and the page c.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int,
	c templ.Component) {
	var b bytes.Buffer
	if err := c.Render(r.Context(), &b); err != nil {
		s.failPage(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b.Bytes())
}

// failPage answers a page that cannot be made with err, as plain text with
// the status its kind means; a 500 is logged.
func (s *Server) failPage(w http.ResponseWriter, r *http.Request,
	err error) {
	http.Error(w, err.Error(), s.statusOf(r, err))
}
