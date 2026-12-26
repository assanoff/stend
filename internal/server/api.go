package server

// The JSON API of the server, under /api/: the projects, runs and
// environments of the history. An error is {"error": "..."} with the
// status its kind means: 404 for what is not found, 409 for a change the
// state of the history refuses, 400 for bad input.

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/skit/rest"
	"github.com/assanoff/skit/rest/router"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/stand"
)

// Defaults and bounds of the API.
const (
	// defaultLimit is how many runs GET /api/runs returns without ?limit=.
	defaultLimit = 100
	// maxLookups is how many lookups of the states of stands go at once:
	// each runs docker compose.
	maxLookups = 4
	// maxBody bounds the body of a request.
	maxBody = 1 << 20
)

// stateTimeout bounds the lookup of the state of one environment; a
// variable for the tests.
var stateTimeout = 10 * time.Second

// The states of an environment in the API.
const (
	stateUp      = "up"      // its sidecar runs
	stateDown    = "down"    // it is not up: stend up starts it
	stateForeign = "foreign" // its containers are another checkout's
	// stateError: its state is not known: its manifest does not load, or
	// Docker does not answer.
	stateError = "error"
)

// apiRoutes adds the routes of the API to r.
func (s *Server) apiRoutes(r *router.Router) {
	r.HandleFunc("GET /api/projects", s.listProjects)
	r.HandleFunc("POST /api/projects", s.addProject)
	r.HandleFunc("DELETE /api/projects/{name}", s.removeProject)
	r.HandleFunc("GET /api/runs", s.listRuns)
	r.HandleFunc("GET /api/runs/{id}", s.getRun)
	r.HandleFunc("GET /api/envs", s.listEnvs)
}

// projectJSON is a project in the API.
type projectJSON struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
	// Manifest tells whether Dir has .stend/stend.yaml.
	Manifest bool      `json:"manifest"`
	AddedAt  time.Time `json:"added_at"`
}

// toProject returns p in the API.
func toProject(p history.Project) projectJSON {
	return projectJSON{Name: p.Name, Dir: p.Dir, Manifest: p.Manifest,
		AddedAt: p.AddedAt}
}

// runJSON is a run in the API; see history.Run. Results are only those of
// GET /api/runs/{id}.
type runJSON struct {
	ID           string          `json:"id"`
	Project      string          `json:"project"`
	Dir          string          `json:"dir"`
	Stand        string          `json:"stand"`
	Name         string          `json:"name"`
	Status       history.Status  `json:"status"`
	Trigger      history.Trigger `json:"trigger"`
	RerunOf      string          `json:"rerun_of,omitzero"`
	Revision     string          `json:"revision"`
	Dirty        bool            `json:"dirty"`
	StendVersion string          `json:"stend_version"`
	Total        int             `json:"total"`
	Passed       int             `json:"passed"`
	Failed       int             `json:"failed"`
	PID          int             `json:"pid,omitzero"`
	Error        string          `json:"error,omitzero"`
	CreatedAt    time.Time       `json:"created_at"`
	StartedAt    time.Time       `json:"started_at,omitzero"`
	FinishedAt   time.Time       `json:"finished_at,omitzero"`
	UpdatedAt    time.Time       `json:"updated_at"`
	Results      []resultJSON    `json:"results,omitzero"`
}

// resultJSON is the result of a file run in the API; see history.Result.
type resultJSON struct {
	Seq       int    `json:"seq"`
	File      string `json:"file"`
	TestID    string `json:"test_id"`
	Variant   string `json:"variant,omitzero"`
	OK        bool   `json:"ok"`
	TimeMS    int    `json:"time_ms"`
	AssertsOK int    `json:"asserts_ok"`
	Asserts   int    `json:"asserts"`
}

// toRun returns r in the API, with its results when withResults is set:
// an empty list for a run that has none yet.
func toRun(r history.Run, withResults bool) runJSON {
	out := runJSON{
		ID:           r.ID,
		Project:      r.Project,
		Dir:          r.Dir,
		Stand:        r.Stand,
		Name:         r.Name,
		Status:       r.Status,
		Trigger:      r.Trigger,
		RerunOf:      r.RerunOf,
		Revision:     r.Revision,
		Dirty:        r.Dirty,
		StendVersion: r.StendVersion,
		Total:        r.Total,
		Passed:       r.Passed,
		Failed:       r.Failed,
		PID:          r.PID,
		Error:        r.Error,
		CreatedAt:    r.CreatedAt,
		StartedAt:    r.StartedAt,
		FinishedAt:   r.FinishedAt,
		UpdatedAt:    r.UpdatedAt,
	}
	if withResults {
		out.Results = make([]resultJSON, len(r.Results))
		for i, res := range r.Results {
			out.Results[i] = resultJSON(res)
		}
	}
	return out
}

// envJSON is an environment in the API: its row in the history and the
// state of its stand on this machine.
type envJSON struct {
	ID   string `json:"id"`
	Dir  string `json:"dir"`  // the project directory of its last run
	Name string `json:"name"` // copy name, "" for the default stand
	// State is up, down, foreign or error; Message says why it is not up.
	State   string `json:"state"`
	Message string `json:"message,omitzero"`
	// UpdatedAt is the time of the latest write of its row.
	UpdatedAt time.Time `json:"updated_at"`
}

// listProjects answers the projects that are not removed, by name.
func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.Projects(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]projectJSON, len(ps))
	for i, p := range ps {
		out[i] = toProject(p)
	}
	respond(w, r, http.StatusOK, struct {
		Projects []projectJSON `json:"projects"`
	}{out})
}

// addProject records the project of the directory {dir}: the project of
// its manifest, or a project of the history only, named after the
// directory, without one.
func (s *Server) addProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dir string `json:"dir"`
	}
	if !decode(w, r, &req) {
		return
	}
	ref, err := projectOfDir(req.Dir)
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	p, err := s.store.EnsureProject(r.Context(), ref.Name, ref.Dir,
		ref.Manifest)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, toProject(p))
}

// projectOfDir returns the project of the directory dir, an absolute
// path, as stand.ProjectOf finds it; the error says why dir is not the
// directory of a project.
func projectOfDir(dir string) (stand.ProjectRef, error) {
	switch {
	case dir == "":
		return stand.ProjectRef{},
			errors.New("dir: the directory of the project is needed")
	case !filepath.IsAbs(dir):
		return stand.ProjectRef{},
			fmt.Errorf("dir %s: want an absolute path", dir)
	}
	return stand.ProjectOf(filepath.Clean(dir))
}

// removeProject hides the project {name}; its runs stay.
func (s *Server) removeProject(w http.ResponseWriter, r *http.Request) {
	err := s.store.RemoveProject(r.Context(), r.PathValue("name"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listRuns answers the runs, newest first, of ?project= and ?status=,
// at most ?limit= of them (0 for all), without their results.
func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	f, err := runFilter(r.URL.Query())
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	if !s.interruptStale(w, r) {
		return
	}
	runs, err := s.store.Runs(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]runJSON, len(runs))
	for i, run := range runs {
		out[i] = toRun(run, false)
	}
	respond(w, r, http.StatusOK, struct {
		Runs []runJSON `json:"runs"`
	}{out})
}

// statusList lists statuses for a person: running, passed, … or
// interrupted.
func statusList() string {
	words := make([]string, len(statuses))
	for i, st := range statuses {
		words[i] = string(st)
	}
	last := len(words) - 1
	return strings.Join(words[:last], ", ") + " or " + words[last]
}

// runFilter returns the filter of the runs the query q selects: the runs
// of ?project= in ?status=, the newest ?limit= of them (0 for all,
// defaultLimit without it).
func runFilter(q url.Values) (history.RunFilter, error) {
	f := history.RunFilter{
		Project: q.Get("project"),
		Status:  history.Status(q.Get("status")),
		Limit:   defaultLimit,
	}
	if st := f.Status; st != "" && !slices.Contains(statuses, st) {
		return f, fmt.Errorf("status %s: want %s", st, statusList())
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return f, fmt.Errorf("limit %s: want a number, 0 for all the "+
				"runs", v)
		}
		f.Limit = n
	}
	return f, nil
}

// getRun answers the run {id} with its results.
func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	if !s.interruptStale(w, r) {
		return
	}
	run, err := s.store.Run(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, toRun(run, true))
}

// interruptStale marks the runs whose process went away interrupted before
// they are read, so that none of them shows running, as stend runs does.
// It tells whether it went well; when not, it has answered the error.
func (s *Server) interruptStale(w http.ResponseWriter,
	r *http.Request) bool {
	if err := s.sweep(r.Context()); err != nil {
		s.fail(w, r, err)
		return false
	}
	return true
}

// sweep marks the runs whose process went away interrupted.
func (s *Server) sweep(ctx context.Context) error {
	_, err := s.store.InterruptStale(ctx)
	return err
}

// listEnvs answers the environments of the history, by id, with the state
// of their stands, which it looks up at the same time.
func (s *Server) listEnvs(w http.ResponseWriter, r *http.Request) {
	envs, err := s.store.Envs(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]envJSON, len(envs))
	var wg sync.WaitGroup
	for i, e := range envs {
		wg.Go(func() { out[i] = s.toEnv(r.Context(), e) })
	}
	wg.Wait()
	respond(w, r, http.StatusOK, struct {
		Envs []envJSON `json:"envs"`
	}{out})
}

// toEnv returns the environment e in the API, with the state of its stand.
func (s *Server) toEnv(ctx context.Context, e history.Env) envJSON {
	out := envJSON{ID: e.ID, Dir: e.Dir, Name: e.Name,
		UpdatedAt: e.UpdatedAt}
	out.State, out.Message = s.envState(ctx, e)
	return out
}

// envState returns the state of the stand of the environment e on this
// machine, and why it is not up. It waits while maxLookups other lookups
// go, and gives up on Docker after stateTimeout.
func (s *Server) envState(ctx context.Context,
	e history.Env) (state, msg string) {
	select {
	case s.lookups <- struct{}{}:
		defer func() { <-s.lookups }()
	case <-ctx.Done():
		return stateError, ctx.Err().Error()
	}
	ctx, cancel := context.WithTimeout(ctx, stateTimeout)
	defer cancel()
	if _, err := s.sidecar(ctx, e); err != nil {
		return stateOf(err), err.Error()
	}
	return stateUp, ""
}

// sidecar returns the base URL on this machine of the sidecar of the stand
// of the environment e: the stand its directory and name open now
// (internal/stand). A stand that is not up is a stand.ErrNotUp, one of
// another checkout an environ.ErrForeign.
func (s *Server) sidecar(ctx context.Context, e history.Env) (string,
	error) {
	env, err := s.stands.Open(e.Dir, e.Name)
	if err != nil {
		return "", err
	}
	if env.ID() != e.ID {
		return "", fmt.Errorf("%s is now the project %s, whose stand is %s",
			e.Dir, env.Manifest.Project, env.ID())
	}
	return stand.SidecarURL(ctx, s.driver, env)
}

// stateOf returns the state of a stand whose sidecar is not found for err.
func stateOf(err error) string {
	switch {
	case errors.Is(err, stand.ErrNotUp):
		return stateDown
	case errors.Is(err, environ.ErrForeign):
		return stateForeign
	}
	return stateError
}

// decode reads the JSON body of r, at most maxBody, into v; an empty body
// leaves v as it is. It tells whether it went well; when not, it has
// answered 400.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err == nil && len(body) > 0 {
		err = json.Unmarshal(body, v)
	}
	if err != nil {
		badRequest(w, r, "the body is not the JSON the request takes: "+
			err.Error())
		return false
	}
	return true
}

// fail answers r with err: with the status its kind means; a 500 is
// logged.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	writeError(w, r, s.statusOf(r, err), err.Error())
}

// statusOf returns the status of the answer of r that fails with err: the
// one its kind means, or 500, which it logs.
func (s *Server) statusOf(r *http.Request, err error) int {
	switch {
	case errors.Is(err, history.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, history.ErrConflict):
		return http.StatusConflict
	case errors.Is(err, history.ErrInvalid):
		return http.StatusBadRequest
	}
	s.log.ErrorContext(r.Context(), "Failed to answer a request", "method",
		r.Method, "path", r.URL.Path, "error", err)
	return http.StatusInternalServerError
}

// badRequest answers r with 400 and msg.
func badRequest(w http.ResponseWriter, r *http.Request, msg string) {
	writeError(w, r, http.StatusBadRequest, msg)
}

// respond answers r with status and v as JSON.
func respond(w http.ResponseWriter, r *http.Request, status int, v any) {
	_ = rest.Respond(r.Context(), w, rest.JSONStatus(v, status))
}
