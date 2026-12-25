package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/assanoff/stend/internal/hurl"
)

// reporter posts the progress of a run to the stend (POST /api/hurl/progress),
// so its Hurl page shows a run made on the host as it goes, and hands the
// results to the recorder of the run in the history. One goroutine uses it:
// each copy of a parallel run has its own, over one recorder. Best
// effort: the run never depends on it. The first post that fails (the stend is
// down or too old to take the progress) turns the posts off with one warning.
type reporter struct {
	url     string
	root    string
	run     string
	service string
	client  *http.Client
	warn    io.Writer
	off     bool
	rec     *recorder
}

// newReporter reports a run of the project at root to the stend at base, under
// the id of the run rec records (a new id when rec is nil), and to rec;
// warnings go to warn.
func newReporter(base, root string, rec *recorder,
	warn io.Writer) *reporter {
	return &reporter{
		url:     base + "/api/hurl/progress",
		root:    root,
		run:     rec.runID(),
		service: filepath.Base(root),
		// a post waits on the stend at most this long: the run goes on.
		client: &http.Client{Timeout: 2 * time.Second},
		warn:   warn,
		rec:    rec,
	}
}

// start reports the start of the run over files, total file runs (files ×
// matrix variants), to the stend.
func (r *reporter) start(files []string, total int) {
	rel := make([]string, len(files))
	for i, f := range files {
		rel[i] = relFile(r.root, f)
	}
	r.send(hurl.Progress{Type: hurl.ProgressStart, Files: rel, Total: total})
}

// running reports that file runs.
func (r *reporter) running(file string) {
	r.send(hurl.Progress{Type: hurl.ProgressRunning, File: relFile(r.root, file)})
}

// done reports how file went in the matrix variant, "" without a matrix.
// The stend gets no variant: its page shows the file's latest run.
func (r *reporter) done(file, variant string, o hurl.Outcome) {
	rel := relFile(r.root, file)
	r.rec.done(rel, variant, o)
	r.send(hurl.Progress{Type: hurl.ProgressDone, File: rel, Result: &o})
}

// end reports the end of the run; aborted: before its last file.
func (r *reporter) end(aborted bool) {
	r.send(hurl.Progress{Type: hurl.ProgressEnd, Aborted: aborted})
}

// relFile is file relative to the project at root, with slashes, as the stend
// takes it and the history keeps it.
func relFile(root, file string) string {
	rel, err := filepath.Rel(root, file)
	if err != nil {
		return filepath.ToSlash(file)
	}
	return filepath.ToSlash(rel)
}

// send posts p, unless the reporter is off.
func (r *reporter) send(p hurl.Progress) {
	if r.off {
		return
	}
	p.Run, p.Service = r.run, r.service
	if err := r.post(p); err != nil {
		r.off = true
		fmt.Fprintf(r.warn, "[WARN] the stend UI will not show this run live: %v\n", err)
	}
}

// post posts p to the stend.
func (r *reporter) post(p hurl.Progress) error {
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	resp, err := r.client.Post(r.url, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("POST %s: %s %s", r.url, resp.Status, bytes.TrimSpace(msg))
	}
	return nil
}
