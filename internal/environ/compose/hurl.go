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
	"sync"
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
// Each Hurl has a directory of its own in the sidecar, with a report of each
// of its runs: hurl reads and writes the whole report it adds a run to, and
// to copy that report after every file costs more with every file. The
// reports stay there until CopyReport makes one of them on this machine;
// Close removes the directory.
//
// Several goroutines may call Run at the same time; CopyReport and Close come
// after the runs.
type Hurl struct {
	driver  environ.Driver
	env     *environ.Env
	dir     string // of this Hurl in the sidecar
	workDir string // of hurl in the sidecar

	mu      sync.Mutex
	runs    int
	reports []runReport // of the runs that ended, in their order
}

// runReport is the report of the run n of a Hurl, in a matrix variant.
type runReport struct {
	n       int
	variant string
}

// NewHurl returns a Hurl that runs hurl in the sidecar of the stand env,
// whose services d runs. The caller calls Close after the last run, to remove
// the directory of the Hurl in the sidecar.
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
		return "", fmt.Errorf("%s is not in %s, the dir of the manifest: the sidecar sees only the files there",
			p, dir)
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

// reportsDir returns the directory in the sidecar with the reports of the
// runs of h, each in a directory named by the number of the run.
func (h *Hurl) reportsDir() string {
	return h.dir + "/report"
}

// Run runs hurl in the sidecar and returns its exit code and, with r.Report,
// the report.json of the run: one exec does both. When ctx ends, Run also
// stops hurl in the sidecar: the end of docker exec leaves the command
// running in the container. The error is ctx.Err() then,
// or the error of the stop when hurl could not be stopped. A sidecar that
// is not running is environ.ErrNotRunning.
func (h *Hurl) Run(ctx context.Context, r hurl.RemoteRun) (int, []byte, error) {
	h.mu.Lock()
	h.runs++
	n := h.runs
	h.mu.Unlock()
	script, args := h.runScript(n), r.Args
	var report bytes.Buffer
	if r.Report {
		script = h.reportScript(n)
		args = append(hurl.ReportArgs(h.report(n)), args...)
		r.Stdout = &report
	}
	code, err := h.run(ctx, n, append([]string{"sh", "-c", script, "hurl"},
		args...), environ.Stdio{Stdout: r.Stdout, Stderr: r.Stderr})
	if err != nil || !r.Report {
		return code, nil, err
	}
	h.mu.Lock()
	h.reports = append(h.reports, runReport{n: n, variant: r.Variant})
	h.mu.Unlock()
	return code, report.Bytes(), nil
}

// run runs cmd, the script of the run n with its arguments, as Run says.
func (h *Hurl) run(ctx context.Context, n int, cmd []string,
	s environ.Stdio) (int, error) {
	// The end of ctx during the run stops it at once; after the run the
	// stop is decided here: a run that ends with its context is stopped too.
	stopped := make(chan error, 1)
	cancelStop := context.AfterFunc(ctx, func() { stopped <- h.stop(ctx, n) })
	code, err := h.driver.Exec(ctx, h.env, h.service(), cmd, s)
	var stopErr error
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
// after its stop. docker exec starts every command as the leader of a process
// group, and the stop kills the group: a run with a report has a shell that
// waits for hurl.

// runScript returns the shell script of the run n: its arguments are those
// of hurl.
func (h *Hurl) runScript(n int) string {
	return h.startScript(n, h.dir) + `exec hurl "$@"`
}

// reportScript is runScript of a run that writes its report into h.report(n)
// (see hurl.ReportArgs). Then it writes report.json to stdout, where hurl
// --test writes nothing.
func (h *Hurl) reportScript(n int) string {
	return h.startScript(n, h.report(n)) + fmt.Sprintf(`hurl "$@" >&2
code=$?
cat %s/report.json 2>/dev/null
exit $code`, h.report(n))
}

// startScript returns the start of the script of the run n, which makes the
// directory dir.
func (h *Hurl) startScript(n int, dir string) string {
	return fmt.Sprintf(`mkdir -p %s && echo $$ >%s || exit 126
[ -e %s ] && exit 130
cd %s || exit 126
`, dir, h.file(n, "pid"), h.file(n, "stop"), h.workDir)
}

// stopScript returns the shell script that stops the run n.
func (h *Hurl) stopScript(n int) string {
	return fmt.Sprintf(`mkdir -p %[1]s && touch %[2]s || exit 1
[ -f %[3]s ] && kill -KILL -"$(cat %[3]s)" 2>/dev/null
exit 0`, h.dir, h.file(n, "stop"), h.file(n, "pid"))
}

// report returns the directory of the report of the run n.
func (h *Hurl) report(n int) string {
	return h.reportsDir() + "/" + strconv.Itoa(n)
}

// file returns the file of the run n with the extension ext.
func (h *Hurl) file(n int, ext string) string {
	return h.dir + "/" + strconv.Itoa(n) + "." + ext
}

// stop stops the run n of hurl, which ctx ended, in the sidecar.
func (h *Hurl) stop(ctx context.Context, n int) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	return h.cleanUp(ctx, "sh", "-c", h.stopScript(n))
}

// cleanUp runs cmd, which stops a run of h or removes its files, in the
// sidecar. In a sidecar that is not running there is nothing to do.
func (h *Hurl) cleanUp(ctx context.Context, cmd ...string) error {
	var stderr bytes.Buffer
	code, err := h.driver.Exec(ctx, h.env, h.service(), cmd,
		environ.Stdio{Stderr: &stderr})
	switch {
	case errors.Is(err, environ.ErrNotRunning):
		return nil
	case err != nil:
		return err
	case code != 0:
		return fmt.Errorf("exit status %d: %s", code,
			strings.TrimSpace(stderr.String()))
	}
	return nil
}

// CopyReport puts one report of the runs of h (see hurl.MergeReports) into
// dir, in place of the report there (see replace). When no run left a report, as
// hurl leaves none of a file it cannot parse, the one there goes too: it is of
// an earlier run, and would pass for the one of this. The reports come out of the sidecar as one tar stream
// that stend writes out, so the files belong to the user, not to root of the
// container. The coverage report dir/coverage stays as it is. The entries of
// dir change, not dir itself: the sidecar of a stand mounts it.
func (h *Hurl) CopyReport(ctx context.Context, dir string) error {
	h.mu.Lock()
	reports := slices.Clone(h.reports)
	h.mu.Unlock()
	if len(reports) == 0 {
		return hurl.RemoveReport(dir)
	}
	found := false
	err := ReplaceReport(dir, func(tmp string) error {
		runs := filepath.Join(tmp, "runs")
		if err := h.untarReports(ctx, runs); err != nil {
			return err
		}
		var parts []hurl.ReportPart
		for _, r := range reports {
			part := filepath.Join(runs, strconv.Itoa(r.n))
			if hurl.HasReport(part) {
				p := hurl.ReportPart{Dir: part, Variant: r.variant}
				parts = append(parts, p)
			}
		}
		found = len(parts) > 0
		if found {
			if err := hurl.MergeReports(tmp, parts, nil); err != nil {
				return err
			}
		}
		return os.RemoveAll(runs)
	})
	if err != nil || found {
		return err
	}
	return hurl.RemoveReport(dir)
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
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := write(tmp); err != nil {
		return err
	}
	return replace(dir, tmp)
}

// untarReports writes the reports of the runs of h in the sidecar into dir.
func (h *Hurl) untarReports(ctx context.Context, dir string) error {
	pr, pw := io.Pipe()
	untarred := make(chan error, 1)
	go func() {
		err := untar(pr, dir)
		if err == nil {
			// the padding after the end of the archive
			_, err = io.Copy(io.Discard, pr)
		}
		_ = pr.CloseWithError(err)
		untarred <- err
	}()
	var stderr bytes.Buffer
	code, err := h.driver.Exec(ctx, h.env, h.service(),
		[]string{"tar", "-c", "-f", "-", "-C", h.reportsDir(), "."},
		environ.Stdio{Stdout: pw, Stderr: &stderr})
	_ = pw.Close()
	errUntar := <-untarred
	switch {
	case err != nil:
		return fmt.Errorf("copy the report out of the sidecar: %w", err)
	case code != 0:
		return fmt.Errorf("copy the report out of the sidecar: tar: exit status %d: %s",
			code, strings.TrimSpace(stderr.String()))
	case errUntar != nil:
		return fmt.Errorf("copy the report out of the sidecar: %w", errUntar)
	}
	return nil
}

// untar writes the directories and regular files of the tar stream r into
// dir; a report has no other kinds of entries, and they are left out. An
// entry outside dir is an error.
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

// writeOut writes the file target, mode 0644, from r.
func writeOut(target string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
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
	if err := h.cleanUp(ctx, "rm", "-rf", h.dir); err != nil {
		return fmt.Errorf("remove %s in %s: %w", h.dir, h.service(), err)
	}
	return nil
}

// service returns the sidecar's service.
func (h *Hurl) service() string {
	return h.env.Manifest.Stend.Service
}
