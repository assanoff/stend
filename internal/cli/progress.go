package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
// effort: the run never depends on it. The first post that fails turns the posts
// off with one line: a warning, or only a note when the stend is there and has
// nowhere to show the run (errNotTaken).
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

// postTimeout is how long a post waits on the stend: the run goes on.
const postTimeout = 2 * time.Second

// newReporter reports a run of the project at root to the stend at base, under
// the id of the run rec records (a new id when rec is nil), and to rec;
// warnings go to warn.
func newReporter(base, root string, rec *recorder, warn io.Writer) *reporter {
	return &reporter{
		url:     base + "/api/hurl/progress",
		root:    root,
		run:     rec.runID(),
		service: filepath.Base(root),
		client:  &http.Client{Timeout: postTimeout},
		warn:    warn,
		rec:     rec,
	}
}

// start reports the start of the run over files, total file runs (files ×
// matrix variants), to the stend.
func (r *reporter) start(ctx context.Context, files []string, total int) {
	rel := make([]string, len(files))
	for i, f := range files {
		rel[i] = relFile(r.root, f)
	}
	r.send(ctx, hurl.Progress{Type: hurl.ProgressStart, Files: rel, Total: total})
}

// running reports that file runs.
func (r *reporter) running(ctx context.Context, file string) {
	r.send(ctx, hurl.Progress{Type: hurl.ProgressRunning, File: relFile(r.root, file)})
}

// done reports how file went in the matrix variant, "" without a matrix.
// The stend gets no variant: its page shows the file's latest run.
func (r *reporter) done(ctx context.Context, file, variant string, o hurl.Outcome) {
	rel := relFile(r.root, file)
	r.rec.done(ctx, rel, variant, o)
	r.send(ctx, hurl.Progress{Type: hurl.ProgressDone, File: rel, Result: &o})
}

// end reports the end of the run; aborted: before its last file.
func (r *reporter) end(ctx context.Context, aborted bool) {
	r.send(ctx, hurl.Progress{Type: hurl.ProgressEnd, Aborted: aborted})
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

// send posts p, unless the reporter is off, also when ctx has ended: the page
// gets the end of a run that was stopped.
func (r *reporter) send(ctx context.Context, p hurl.Progress) {
	if r.off {
		return
	}
	p.Run, p.Service = r.run, r.service
	err := r.post(context.WithoutCancel(ctx), p)
	switch {
	case errors.Is(err, errNotTaken):
		r.off = true
		_, _ = fmt.Fprintf(r.warn, "[INFO] the stend UI does not show this "+
			"run live: that stend has no copy of the tests of %s, or is "+
			"too old\n", r.service)
	case err != nil:
		r.off = true
		_, _ = fmt.Fprintf(r.warn, "[WARN] the stend UI will not show this "+
			"run live: %v\n", err)
	}
}

// errNotTaken is the error of a stend that does not take the progress of the
// project: without a copy of its tests, or without the route, it answers 404.
var errNotTaken = errors.New("the stend does not take the progress")

// post posts p to the stend.
func (r *reporter) post(ctx context.Context, p hurl.Progress) error {
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url,
		bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return errNotTaken
	}
	if resp.StatusCode != http.StatusNoContent {
		// a body that cannot be read is left out: the status is the error
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("POST %s: %s %s", r.url, resp.Status,
			bytes.TrimSpace(msg))
	}
	return nil
}
