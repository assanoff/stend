package compose

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/hurl"
)

const (
	// hurlDir holds the directories of the runs of hurl in the sidecar,
	// one for each Hurl.
	hurlDir = "/tmp/stend-hurl"
	// stopTimeout bounds the stop of hurl in the sidecar once the context
	// of its run has ended.
	stopTimeout = 10 * time.Second
)

// CopyPrefix starts the name of the directory a copy of a report goes into
// first, in the report directory; a copy that was stopped leaves it there.
const CopyPrefix = ".copy-"

var _ hurl.Remote = (*Hurl)(nil)

// Hurl runs hurl in the sidecar of a stand, as the hurl.Remote of the runs
// of stend suite and stend run. hurl works in the working directory of the
// sidecar, /opt/stend, where the tests/, mocks/ and scenarios/ of the
// manifest's dir are mounted, and reaches the services by their names, the
// same in every copy of the stand. This machine needs no hurl.
//
// Each Hurl has a directory of its own in the sidecar, with the report of
// its runs: hurl adds every run to the report it finds, so a report
// directory shared with other runs would mix them. Close removes it.
type Hurl struct {
	driver  environ.Driver
	env     *environ.Env
	dir     string // of this Hurl in the sidecar
	workDir string // of hurl in the sidecar
	runs    atomic.Int64
}

// NewHurl returns a Hurl that runs hurl in the sidecar of the stand env,
// whose services d runs.
func NewHurl(d environ.Driver, env *environ.Env) *Hurl {
	return &Hurl{
		driver:  d,
		env:     env,
		dir:     hurlDir + "/" + strings.ToLower(hurl.NewRunID()),
		workDir: workDir,
	}
}

// sidecarDirs are the directories of the manifest's dir that the sidecar
// mounts in its working directory.
var sidecarDirs = []string{"tests", "mocks", "scenarios"}

// Path returns the path at which hurl in the sidecar finds the file p of
// this machine: p relative to the manifest's dir, whose tests/, mocks/ and
// scenarios/ are mounted in the working directory of the sidecar. A file
// outside them is an error: the sidecar does not see it.
func (h *Hurl) Path(p string) (string, error) {
	m := h.env.Manifest
	dir := m.Path(m.Dir)
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	rel, ok := within(dir, abs)
	if !ok {
		// the same file through a symbolic link
		d, err1 := filepath.EvalSymlinks(dir)
		a, err2 := filepath.EvalSymlinks(abs)
		if err1 == nil && err2 == nil {
			rel, ok = within(d, a)
		}
	}
	if !ok {
		return "", fmt.Errorf("%s is not in %s, the dir of the manifest: "+
			"the sidecar sees only the files there", p, dir)
	}
	rel = filepath.ToSlash(rel)
	if top, _, _ := strings.Cut(rel, "/"); !slices.Contains(sidecarDirs, top) {
		return "", fmt.Errorf("%s is not in tests/, mocks/ or scenarios/ of "+
			"%s, the dir of the manifest: the sidecar sees only the files "+
			"there", p, dir)
	}
	return rel, nil
}

// within returns the path p relative to dir, when p is in dir.
func within(dir, p string) (string, bool) {
	rel, err := filepath.Rel(dir, p)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return rel, true
}

// ReportDir returns the directory in the sidecar that hurl writes the report
// of the runs of h into.
func (h *Hurl) ReportDir() string {
	return h.dir + "/report"
}

// Run runs hurl with args in the sidecar and returns its exit code. When ctx
// ends, Run also stops hurl in the sidecar: the end of docker exec
// leaves the command running in the container. The error is ctx.Err() then,
// or the error of the stop when hurl could not be stopped. A sidecar that
// is not running is environ.ErrNotRunning.
func (h *Hurl) Run(ctx context.Context, args []string, stdout,
	stderr io.Writer) (int, error) {
	n := h.runs.Add(1)
	cmd := append([]string{"sh", "-c", h.runScript(n), "hurl"}, args...)

	// The end of ctx during the run stops it at once; after the run the
	// stop is decided here: a run that ends with its context is stopped too.
	stopped := make(chan error, 1)
	cancelStop := context.AfterFunc(ctx, func() { stopped <- h.stop(ctx, n) })
	code, err := h.driver.Exec(ctx, h.env, h.service(), cmd,
		environ.Stdio{Stdout: stdout, Stderr: stderr})
	stopErr := error(nil)
	switch {
	case !cancelStop():
		stopErr = <-stopped
	case ctx.Err() != nil:
		stopErr = h.stop(ctx, n)
	}
	if stopErr != nil {
		return -1, fmt.Errorf("stop hurl in %s of the stand %s: %w",
			h.service(), h.env.ID(), stopErr)
	}
	switch {
	case ctx.Err() != nil:
		return -1, ctx.Err()
	case err != nil:
		return -1, err
	case code == 126 || code == 127:
		// the codes of a shell for a command it could not run; hurl's own
		// codes are 1 to 4
		return code, fmt.Errorf("hurl could not start in %s of the stand %s "+
			"(exit status %d): the sidecar needs an image of stend, which "+
			"has hurl", h.service(), h.env.ID(), code)
	}
	return code, nil
}

// The run n of hurl and its stop meet through two files in the directory of
// h: the run writes its pid before it looks for the mark of the stop, and the
// stop writes the mark before it reads the pid. So either the stop finds the
// pid and kills the run, hurl or the shell before it, or the run finds the
// mark and does not start hurl: the exec of a run may reach the container
// after its stop.

// runScript returns the shell script of the run n: its arguments are those
// of hurl.
func (h *Hurl) runScript(n int64) string {
	return "mkdir -p " + h.ReportDir() + " && echo $$ >" + h.file(n, "pid") +
		" || exit 126\n" +
		"[ -e " + h.file(n, "stop") + " ] && exit 130\n" +
		"cd " + h.workDir + " && exec hurl \"$@\""
}

// stopScript returns the shell script that stops the run n.
func (h *Hurl) stopScript(n int64) string {
	pid := h.file(n, "pid")
	return "mkdir -p " + h.dir + " && touch " + h.file(n, "stop") +
		" || exit 1\n" +
		"[ -f " + pid + " ] && kill -KILL \"$(cat " + pid + ")\" 2>/dev/null\n" +
		"exit 0"
}

// file returns the file of the run n with the extension ext.
func (h *Hurl) file(n int64, ext string) string {
	return h.dir + "/" + strconv.FormatInt(n, 10) + "." + ext
}

// stop stops the run n of hurl, which ctx ended, in the sidecar.
func (h *Hurl) stop(ctx context.Context, n int64) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	var stderr bytes.Buffer
	code, err := h.driver.Exec(ctx, h.env, h.service(),
		[]string{"sh", "-c", h.stopScript(n)}, environ.Stdio{Stderr: &stderr})
	switch {
	case errors.Is(err, environ.ErrNotRunning):
		return nil // and hurl is not running either
	case err != nil:
		return err
	case code != 0:
		return fmt.Errorf("exit status %d: %s", code,
			strings.TrimSpace(stderr.String()))
	}
	return nil
}

// CopyReport copies the report of the runs of h out of the sidecar into dir,
// in place of the report there (see replace). It comes as a tar stream that
// stend writes out, so its files belong to the user, not to root of the
// container. The coverage report dir/coverage stays as it is, and coverage/
// of the stream is left out. The entries of dir change, not dir itself: the
// sidecar of a stand mounts it.
func (h *Hurl) CopyReport(ctx context.Context, dir string) error {
	return ReplaceReport(dir, func(tmp string) error {
		return h.untarReport(ctx, tmp)
	})
}

// ReplaceReport puts the report that write writes into an empty directory
// in place of the report in dir (see replace). dir keeps its report when
// write fails; until then write may read it.
func ReplaceReport(dir string, write func(tmp string) error) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, CopyPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := write(tmp); err != nil {
		return err
	}
	return replace(dir, tmp)
}

// untarReport writes the report of the runs of h in the sidecar into dir.
func (h *Hurl) untarReport(ctx context.Context, dir string) error {
	pr, pw := io.Pipe()
	untarred := make(chan error, 1)
	go func() {
		err := untar(pr, dir)
		if err == nil {
			// the padding after the end of the archive
			_, err = io.Copy(io.Discard, pr)
		}
		pr.CloseWithError(err)
		untarred <- err
	}()
	var stderr bytes.Buffer
	code, err := h.driver.Exec(ctx, h.env, h.service(),
		[]string{"tar", "-c", "-f", "-", "-C", h.ReportDir(), "."},
		environ.Stdio{Stdout: pw, Stderr: &stderr})
	pw.Close()
	errUntar := <-untarred
	switch {
	case err != nil:
		return fmt.Errorf("copy the report out of the sidecar: %w", err)
	case code != 0:
		return fmt.Errorf("copy the report out of the sidecar: tar: exit "+
			"status %d: %s", code, strings.TrimSpace(stderr.String()))
	case errUntar != nil:
		return fmt.Errorf("copy the report out of the sidecar: %w", errUntar)
	}
	return nil
}

// untar writes the directories and regular files of the tar stream r into
// dir, without coverage/ at its top; a report has no other kinds of entries,
// and they are left out too. An entry outside dir is an error.
func untar(r io.Reader, dir string) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(hdr.Name)
		if name == "." {
			continue
		}
		if !filepath.IsLocal(name) {
			return fmt.Errorf("tar: %q is outside the report", hdr.Name)
		}
		if top, _, _ := strings.Cut(name, "/"); top == environ.CoverReport {
			continue
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		switch hdr.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(target, 0o755)
		case tar.TypeReg:
			err = writeOut(target, tr)
		}
		if err != nil {
			return err
		}
	}
}

// writeOut writes the file path, mode 0644, from r.
func writeOut(path string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// replace puts the entries of the directory src, which is in dir, in place
// of the entries of dir with the same names, and removes what copies that
// were stopped left, .copy-*. Nothing else of dir goes: the manifest's
// report key may name a directory that holds more than reports, and
// coverage/ there is the coverage report.
func replace(dir, src string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	old, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range old {
		p := filepath.Join(dir, e.Name())
		if p == src || !strings.HasPrefix(e.Name(), CopyPrefix) {
			continue
		}
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if err := os.RemoveAll(p); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(src, e.Name()), p); err != nil {
			return err
		}
	}
	return nil
}

// Close removes the directory of h in the sidecar, with its report. A
// sidecar that is not running has nothing to remove.
func (h *Hurl) Close(ctx context.Context) error {
	var stderr bytes.Buffer
	code, err := h.driver.Exec(ctx, h.env, h.service(),
		[]string{"rm", "-rf", h.dir}, environ.Stdio{Stderr: &stderr})
	switch {
	case errors.Is(err, environ.ErrNotRunning):
		return nil
	case err != nil:
		return err
	case code != 0:
		return fmt.Errorf("remove %s in %s: exit status %d: %s", h.dir,
			h.service(), code, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// service returns the sidecar's service.
func (h *Hurl) service() string {
	return h.env.Manifest.Stend.Service
}
