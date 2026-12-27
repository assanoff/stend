package server

// The files of a run, under /runs/<id>/: its report/, coverage/ and
// log.txt, as the history keeps them in runs/<id>/ of the home directory.

import (
	"errors"
	"io/fs"
	"net/http"
	"path"

	"github.com/assanoff/skit/rest/router"

	"github.com/assanoff/stend/internal/history"
)

// fileRoutes adds the routes of the files of a run to r.
func (s *Server) fileRoutes(r *router.Router) {
	r.HandleFunc("GET /runs/{id}/"+history.ReportDir+"/", s.runFiles)
	r.HandleFunc("GET /runs/{id}/"+history.CoverageDir+"/", s.runFiles)
	r.HandleFunc("GET /runs/{id}/"+history.LogFile, s.runLog)
}

// runLog serves log.txt of the run {id}: the log of a run of the
// agent of v0.7, as plain text.
func (s *Server) runLog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	s.runFiles(w, r)
}

// runFiles serves the file of the path of r from the directory of the run
// {id}, opened as an os.Root, so that neither .. nor a symbolic link leads
// out of it. The browser takes each file for the type it is served as
// (nosniff): a report page cannot pass for a script, nor a log for a page.
// A page of a run is a sandbox of an origin of its own: without a manifest
// the report is a copy of the report/ of the project, which may hold any
// page, and a page of the server's origin could change the history. Its
// scripts run, as the report and the coverage report need them.
func (s *Server) runFiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	root, err := s.store.OpenRunDir(id)
	if err != nil {
		if !errors.Is(err, history.ErrNotFound) {
			s.log.ErrorContext(r.Context(), "Failed to open the files of "+
				"a run", "path", r.URL.Path, "error", err)
		}
		http.NotFound(w, r)
		return
	}
	defer func() { _ = root.Close() }()
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts")
	http.StripPrefix("/runs/"+id,
		http.FileServerFS(runFS{root.FS()})).ServeHTTP(w, r)
}

// keptFiles returns which files the history keeps of the run id, as its
// page links them: report/ and coverage/ with their index.html, and
// log.txt. A file that cannot be read inside the directory of the run is
// not kept.
func (s *Server) keptFiles(id string) history.RunFiles {
	root, err := s.store.OpenRunDir(id)
	if err != nil {
		return history.RunFiles{}
	}
	defer func() { _ = root.Close() }()
	has := func(name string) bool {
		fi, err := root.Stat(name)
		return err == nil && fi.Mode().IsRegular()
	}
	return history.RunFiles{
		Report:   has(path.Join(history.ReportDir, history.IndexFile)),
		Coverage: has(path.Join(history.CoverageDir, history.IndexFile)),
		Log:      has(history.LogFile),
	}
}

// runFS is the files of a run, through its os.Root. A file that is not
// there is not found, and so is one that the root refuses, as the target
// of a symbolic link outside the directory: http.FileServerFS would answer
// that with 500.
type runFS struct {
	fsys fs.FS
}

// Open opens the file name of the run.
func (f runFS) Open(name string) (fs.File, error) {
	file, err := f.fsys.Open(name)
	if err != nil && !errors.Is(err, fs.ErrPermission) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return file, err
}
