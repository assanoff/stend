package hurl

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/ui/sse"
)

// livePing is how often an idle live stream sends a comment, so a proxy keeps
// it open and a page that is gone is noticed.
const livePing = 25 * time.Second

// maxProgress bounds the body of a step: a run of many files names them all.
const maxProgress = 1 << 20

// progress takes a step of a run made outside the UI (POST /api/hurl/progress:
// `stend suite` on the host) to the live progress of the pages. The service is
// the one of that name or, if the stend has a single service, that one: the
// project is mounted into the container under another name. Paths are relative
// to the service directory and must be .hurl files under its tests/.
func (m *module) progress(w http.ResponseWriter, r *http.Request) {
	var p hurlcore.Progress
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxProgress)).Decode(&p); err != nil {
		http.Error(w, "progress: "+err.Error(), http.StatusBadRequest)
		return
	}
	if p.Run == "" {
		http.Error(w, "progress: no run", http.StatusBadRequest)
		return
	}
	svc, err := m.progressService(p.Service)
	if err != nil {
		http.Error(w, "progress: "+err.Error(), http.StatusNotFound)
		return
	}
	if err := m.applyProgress(svc, p); err != nil {
		http.Error(w, "progress: "+err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// applyProgress hands step p of a run of svc to the live progress.
func (m *module) applyProgress(svc *hurlcore.Service, p hurlcore.Progress) error {
	switch p.Type {
	case hurlcore.ProgressStart:
		files := make([]string, 0, len(p.Files))
		for _, rel := range p.Files {
			f, err := m.serviceFile(svc.Dir, rel)
			if err != nil {
				return err
			}
			files = append(files, f)
		}
		m.live.start(svc.Name, p.Run, files, p.Total)
	case hurlcore.ProgressRunning:
		f, err := m.serviceFile(svc.Dir, p.File)
		if err != nil {
			return err
		}
		m.live.running(svc.Name, p.Run, f)
	case hurlcore.ProgressDone:
		f, err := m.serviceFile(svc.Dir, p.File)
		if err != nil {
			return err
		}
		if p.Result == nil {
			return fmt.Errorf("done of %s without its result", p.File)
		}
		m.live.done(svc.Name, p.Run, f, *p.Result)
	case hurlcore.ProgressEnd:
		m.live.end(svc.Name, p.Run, p.Aborted)
	default:
		return fmt.Errorf("unknown step %q", p.Type)
	}
	return nil
}

// progressService is the service of a run reported by name: the one of that
// name, otherwise the only service of the stend.
func (m *module) progressService(name string) (*hurlcore.Service, error) {
	ws, err := hurlcore.DiscoverWorkspace(m.workspaceRoot)
	if err != nil {
		return nil, err
	}
	if svc := ws.Service(name); svc != nil {
		return svc, nil
	}
	if len(ws.Services) == 1 {
		return &ws.Services[0], nil
	}
	return nil, fmt.Errorf("service not found: %s", name)
}

// serviceFile is the absolute path of rel, a path relative to the service
// directory dir with slashes; it must be a .hurl file under dir/tests.
func (m *module) serviceFile(dir, rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") {
		return "", fmt.Errorf("invalid path: %q", rel)
	}
	return m.validatePath(dir, filepath.Join(dir, filepath.FromSlash(rel)))
}

// navServices is the navigation of the page: every service with the files of
// its suites, as buildPageView lists them.
func (m *module) navServices() []navService {
	ws, err := hurlcore.DiscoverWorkspace(m.workspaceRoot)
	if err != nil {
		return nil
	}
	out := make([]navService, 0, len(ws.Services))
	for _, s := range ws.Services {
		ns := navService{name: s.Name}
		if s.Collection != nil {
			for _, suite := range s.Collection.Suites {
				ns.files = append(ns.files, suite.Files...)
			}
		}
		out = append(out, ns)
	}
	return out
}

// liveStream streams the live progress to a page (GET /api/hurl/live, the
// hx-sse:connect of the navigation): the state of its navigation first, then
// every change, as unnamed messages of out-of-band swaps. It ends when the page
// goes or the stend closes the progress (Plugin.CloseStreams).
func (m *module) liveStream(w http.ResponseWriter, r *http.Request) {
	rc := sse.Start(w)
	ch, state, cancel := m.live.subscribe(m.navServices())
	defer cancel()
	if state != "" {
		sse.Message(w, rc, state)
	}
	ping := time.NewTicker(livePing)
	defer ping.Stop()
	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return
			}
			sse.Message(w, rc, msg)
		case <-ping.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			_ = rc.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

// liveTrack reports a test run of the UI to the live progress, file by file. A
// nil track (a run as plain HTTP) reports nothing.
type liveTrack struct {
	live         *live
	service, run string
}

// trackRun starts a test run of files, total file runs (files × matrix
// variants), of the service of r (resolveRun has found it).
func (m *module) trackRun(r *http.Request, files []string, total int) *liveTrack {
	svc, err := m.resolveService(r)
	if err != nil {
		return nil
	}
	t := &liveTrack{live: m.live, service: svc.Name, run: hurlcore.NewRunID()}
	m.live.start(t.service, t.run, files, total)
	return t
}

// running marks file as running.
func (t *liveTrack) running(file string) {
	if t != nil {
		t.live.running(t.service, t.run, file)
	}
}

// done records how the run of file with opts went: ok after took.
func (t *liveTrack) done(file string, opts hurlcore.Options, ok bool, took time.Duration) {
	if t != nil {
		t.live.done(t.service, t.run, file, hurlcore.RunOutcome(file, opts, ok, took))
	}
}

// end closes the run, aborted when a reset stopped it. Its page going does not:
// a test run of the UI goes on to its end.
func (t *liveTrack) end(aborted bool) {
	if t != nil {
		t.live.end(t.service, t.run, aborted)
	}
}
