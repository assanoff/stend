package compose

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/assanoff/stend/internal/environ"
)

// Exec runs cmd in the running service and returns its exit code, by docker
// exec in its container. Without s.TTY the command gets no terminal, and
// without s.Stdin no input. A service that is not running is
// environ.ErrNotRunning, not an exit code: docker's own errors share the
// code 1 with the command.
//
// The driver asks compose for the container of a service once, not before
// each command: a ps takes as long as the exec, more on a busy machine. A
// remembered container that docker no longer runs commands in, as after up
// recreated the stand, is looked up again and the command runs in the new
// one. With s.Stdin the driver always asks: a command cannot be run again
// once its input was read.
func (d *Driver) Exec(ctx context.Context, env *environ.Env, service string, cmd []string, s environ.Stdio) (int, error) {
	if err := checkService(service); err != nil {
		return -1, err
	}
	if len(cmd) == 0 {
		return -1, errors.New("exec: no command")
	}
	c, err := d.address(env)
	if err != nil {
		return -1, err
	}
	v, _ := d.targets.LoadOrStore(targetKey{c.Project, service}, &target{})
	t := v.(*target)
	notRunning := fmt.Errorf("%s of the stand %s is %w", service, c.Project,
		environ.ErrNotRunning)
	again := s.Stdin == nil // whether a command may be run again
	for try := 0; ; try++ {
		id, ok, err := t.container(ctx, c, service, !again)
		switch {
		case err != nil:
			return -1, err
		case !ok:
			return -1, notRunning
		}
		code, refused, err := c.exec(ctx, id, cmd, s, again)
		if !refused {
			return code, err
		}
		t.forget(id)
		if try > 0 {
			return -1, notRunning
		}
	}
}

// targetKey names a service of a stand.
type targetKey struct{ project, service string }

// target is the container Exec runs the commands of one service in.
type target struct {
	mu sync.Mutex // held during ps, so that concurrent calls ask once
	id string     // "" until ps found a running one
}

// container returns the ID of the running container of service; ok is false
// when it has none. It asks compose when none is remembered, or with fresh.
func (t *target) container(ctx context.Context, c *Command, service string, fresh bool) (id string, ok bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.id != "" && !fresh {
		return t.id, true, nil
	}
	containers, err := c.ps(ctx, service)
	if err != nil {
		return "", false, err
	}
	t.id, ok = execContainer(containers)
	return t.id, ok, nil
}

// forget drops the container id, unless another one was found since.
func (t *target) forget(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.id == id {
		t.id = ""
	}
}

// oneOff is the label of a container of compose run, which ps shows with
// those of the service.
const oneOff = "com.docker.compose.oneoff=True"

// execContainer returns the ID of the container to run a command in, the
// first of the service's replicas, as compose exec takes it; ok is false
// when none runs. The ID rather than the name: another project may get the
// name of a removed container, one with container_name, but never its ID.
func execContainer(containers []container) (id string, ok bool) {
	run := slices.DeleteFunc(slices.Clone(containers), func(c container) bool {
		return c.State != "running" || strings.Contains(c.Labels, oneOff)
	})
	if len(run) == 0 {
		return "", false
	}
	first := slices.MinFunc(run, func(a, b container) int {
		return cmp.Or(cmp.Compare(len(a.Name), len(b.Name)),
			strings.Compare(a.Name, b.Name))
	})
	return first.ID, true
}

// exec runs cmd in the container id by docker exec and returns its exit
// code. With check, refused tells that docker did not run cmd because the
// container is gone or does not run; nothing was written to s then.
func (c *Command) exec(ctx context.Context, id string, cmd []string,
	s environ.Stdio, check bool) (code int, refused bool, err error) {
	args := []string{"exec"}
	switch {
	case s.TTY:
		args = append(args, "-it")
	case s.Stdin != nil:
		args = append(args, "-i")
	}
	args = append(append(args, id), cmd...)
	var held *holdback
	if check {
		held = &holdback{stdout: s.Stdout, stderr: s.Stderr}
		s.Stdout, s.Stderr = writerFunc(held.out), writerFunc(held.err)
	}
	err = c.run(ctx, "docker exec", args, s)
	if e, ok := errors.AsType[*Error](err); ok {
		code, err = e.Code, nil
	} else if err != nil {
		code = -1
	}
	if held == nil {
		return code, false, err
	}
	if code == 1 && held.refusal(id) {
		return -1, true, nil
	}
	// What is held back is written in every case, and the error of docker
	// wins over that of the write.
	errFlush := held.flush()
	if err == nil && errFlush != nil {
		return -1, false, errFlush
	}
	return code, false, err
}

const (
	// daemonError starts what docker writes to stderr when the daemon
	// refuses a request.
	daemonError = "Error response from daemon: "
	// maxRefusal bounds the stderr held back to see whether it is one.
	maxRefusal = 4096
)

// holdback passes the output of docker exec on, but holds stderr back while
// it may still be the daemon's refusal to run the command: the caller is not
// to see it when the command runs in another container instead. Its methods
// write one at a time: the two streams may be one writer.
type holdback struct {
	stdout, stderr io.Writer // nil drops the stream

	mu     sync.Mutex
	held   bytes.Buffer
	passed bool // the command ran: nothing is held back any more
}

func (h *holdback) out(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil // no sign that the command ran
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.release(); err != nil {
		return 0, err
	}
	return write(h.stdout, p)
}

func (h *holdback) err(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.passed {
		return write(h.stderr, p)
	}
	h.held.Write(p)
	b := h.held.Bytes()
	n := min(len(b), len(daemonError))
	if string(b[:n]) == daemonError[:n] && len(b) <= maxRefusal {
		return len(p), nil
	}
	return len(p), h.release()
}

// release writes what is held back and holds nothing from now on; h.mu is
// held.
func (h *holdback) release() error {
	h.passed = true
	if h.held.Len() == 0 {
		return nil
	}
	_, err := write(h.stderr, h.held.Bytes())
	h.held.Reset()
	return err
}

// flush is release for a command that has ended.
func (h *holdback) flush() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.release()
}

// refusal tells whether the output of docker exec is only the daemon saying
// that the container id is gone, stopped, paused or restarting. The daemon
// names it as it was asked, or by its full ID, which starts with id.
func (h *holdback) refusal(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.passed {
		return false
	}
	line, ok := strings.CutPrefix(strings.TrimSpace(h.held.String()),
		daemonError)
	if !ok || strings.Contains(line, "\n") {
		return false
	}
	id = regexp.QuoteMeta(id)
	return regexp.MustCompile(`^(No such container: ` + id + `|[Cc]ontainer ` +
		id + `[0-9a-f]* is (not running|paused, .*|restarting, .*))$`).
		MatchString(line)
}

// write writes p to w; a nil w takes it all.
func write(w io.Writer, p []byte) (int, error) {
	if w == nil {
		return len(p), nil
	}
	return w.Write(p)
}

// writerFunc is a function as an io.Writer.
type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) {
	return f(p)
}
