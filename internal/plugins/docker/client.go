// Package docker is a stend plugin for the test environment's containers: hurl
// suites run a command that has no HTTP endpoint (e.g. a CronJob task) in a
// service of their own compose project and check its exit code and output,
// read a service's log, and stop and start a service to see how the rest of the
// environment copes without it.
//
// It talks to the Docker Engine API over a unix socket, with no docker CLI in
// the image. It sees only the containers of its own compose project (the
// com.docker.compose.project label): one service's environment does not touch
// anyone else's.
package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	// errNoService means the compose project has no container of the service.
	errNoService = errors.New("no container of the service")
	// errNotRunning means the service has containers, but none of them runs.
	errNotRunning = errors.New("the service is not running")
)

// baseURL is the host in Docker API request URLs: the connection goes to the
// socket anyway. No API version is set, so Docker answers with its current one.
const baseURL = "http://docker"

// pollInterval is how often to check whether the command has finished if the
// output stream closed before Docker recorded the exit code.
const pollInterval = 50 * time.Millisecond

// execResult is the outcome of a command.
type execResult struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

// logsOptions selects the part of a container's log.
type logsOptions struct {
	// Since keeps the lines written at or after it; zero keeps all of them.
	Since time.Time
	// Tail keeps only the last Tail lines; 0 keeps all of them.
	Tail int
}

// client is a Docker Engine API client for the containers of one compose project.
type client struct {
	http    *http.Client
	project string
}

// container is a container of a compose service.
type container struct {
	ID    string `json:"Id"`
	State string `json:"State"`
}

// newClient creates a Docker API client that uses the socket at socket for the
// compose project project.
func newClient(socket, project string) *client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	return &client{http: &http.Client{Transport: transport}, project: project}
}

// Exec runs cmd in a running container of the service service and waits for it
// to finish. A non-zero exit code is not an error: it is in the result. When ctx
// ends, Exec returns its error, but the command goes on in the container.
func (c *client) Exec(ctx context.Context, service string, cmd []string) (execResult, error) {
	id, err := c.running(ctx, service)
	if err != nil {
		return execResult{}, err
	}
	var created struct {
		ID string `json:"Id"`
	}
	create := map[string]any{"Cmd": cmd, "AttachStdout": true, "AttachStderr": true}
	if err = c.call(ctx, http.MethodPost, "/containers/"+id+"/exec", create, &created); err != nil {
		return execResult{}, fmt.Errorf("create exec: %w", err)
	}
	var stdout, stderr bytes.Buffer
	if err = c.startExec(ctx, created.ID, &stdout, &stderr); err != nil {
		return execResult{}, fmt.Errorf("start exec: %w", err)
	}
	code, err := c.exitCode(ctx, created.ID)
	if err != nil {
		return execResult{}, err
	}
	// The output goes into a JSON answer, which holds UTF-8 only: binary
	// bytes become U+FFFD.
	return execResult{
		ExitCode: code,
		Stdout:   strings.ToValidUTF8(stdout.String(), "\uFFFD"),
		Stderr:   strings.ToValidUTF8(stderr.String(), "\uFFFD"),
	}, nil
}

// Logs returns the log of the service's container, stdout and stderr merged in
// the order they were written. The container need not be running; when the
// service is scaled, the log is of one of its containers.
func (c *client) Logs(ctx context.Context, service string, opts logsOptions) (string, error) {
	list, err := c.containers(ctx, service)
	if err != nil {
		return "", err
	}
	id := list[0].ID
	var inspect struct {
		Config struct {
			Tty bool `json:"Tty"`
		} `json:"Config"`
	}
	if err = c.call(ctx, http.MethodGet, "/containers/"+id+"/json", nil, &inspect); err != nil {
		return "", fmt.Errorf("inspect container: %w", err)
	}
	query := url.Values{"stdout": {"1"}, "stderr": {"1"}}
	if !opts.Since.IsZero() {
		query.Set("since", fmt.Sprintf("%d.%09d", opts.Since.Unix(), opts.Since.Nanosecond()))
	}
	if opts.Tail > 0 {
		query.Set("tail", strconv.Itoa(opts.Tail))
	}
	resp, err := c.send(ctx, http.MethodGet, "/containers/"+id+"/logs?"+query.Encode(), nil)
	if err != nil {
		return "", fmt.Errorf("read logs: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var log bytes.Buffer
	if inspect.Config.Tty {
		// With a TTY the log is a single raw stream.
		_, err = io.Copy(&log, resp.Body)
	} else {
		err = demux(resp.Body, &log, &log)
	}
	if err != nil {
		return "", fmt.Errorf("read logs: %w", err)
	}
	return strings.ToValidUTF8(log.String(), "\uFFFD"), nil
}

// Stop stops every container of the service and returns how many there are; a
// stopped one stays as it is. Docker sends SIGTERM and kills the process after
// the container's stop timeout (10 s unless compose sets stop_grace_period).
func (c *client) Stop(ctx context.Context, service string) (int, error) {
	return c.each(ctx, service, "stop")
}

// Start starts every container of the service and returns how many there are; a
// running one stays as it is.
func (c *client) Start(ctx context.Context, service string) (int, error) {
	return c.each(ctx, service, "start")
}

// each applies action (stop or start) to every container of the service.
func (c *client) each(ctx context.Context, service, action string) (int, error) {
	list, err := c.containers(ctx, service)
	if err != nil {
		return 0, err
	}
	for _, ct := range list {
		resp, err := c.send(ctx, http.MethodPost, "/containers/"+ct.ID+"/"+action, nil)
		if err != nil {
			return 0, fmt.Errorf("%s container: %w", action, err)
		}
		_ = resp.Body.Close()
	}
	return len(list), nil
}

// running returns the id of a running container of the service.
func (c *client) running(ctx context.Context, service string) (string, error) {
	list, err := c.containers(ctx, service)
	if err != nil {
		return "", err
	}
	for _, ct := range list {
		if ct.State == "running" {
			return ct.ID, nil
		}
	}
	return "", fmt.Errorf("%s/%s: %w", c.project, service, errNotRunning)
}

// containers returns the containers of the service in its own project, running
// or not. The one-off containers of `docker compose run` are not the service's.
func (c *client) containers(ctx context.Context, service string) ([]container, error) {
	filters, err := json.Marshal(map[string][]string{
		"label": {
			"com.docker.compose.project=" + c.project,
			"com.docker.compose.service=" + service,
			"com.docker.compose.oneoff=False",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("encode filters: %w", err)
	}
	var list []container
	path := "/containers/json?all=1&filters=" + url.QueryEscape(string(filters))
	if err = c.call(ctx, http.MethodGet, path, nil, &list); err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("%s/%s: %w", c.project, service, errNoService)
	}
	return list, nil
}

// startExec starts the exec and reads its output to the end: without a TTY
// Docker multiplexes stdout and stderr into a single stream of frames.
func (c *client) startExec(ctx context.Context, execID string, stdout, stderr io.Writer) error {
	start := map[string]bool{"Detach": false, "Tty": false}
	resp, err := c.send(ctx, http.MethodPost, "/exec/"+execID+"/start", start)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return demux(resp.Body, stdout, stderr)
}

// exitCode waits for the exec to finish and returns its exit code.
func (c *client) exitCode(ctx context.Context, execID string) (int, error) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		var inspect struct {
			Running  bool `json:"Running"`
			ExitCode int  `json:"ExitCode"`
		}
		if err := c.call(ctx, http.MethodGet, "/exec/"+execID+"/json", nil, &inspect); err != nil {
			return 0, fmt.Errorf("inspect exec: %w", err)
		}
		if !inspect.Running {
			return inspect.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("wait for exec to finish: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

// call sends a request to the Docker API with in as the JSON body and decodes
// the response into out.
func (c *client) call(ctx context.Context, method, path string, in, out any) error {
	resp, err := c.send(ctx, method, path, in)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return json.NewDecoder(resp.Body).Decode(out)
}

// send sends a request to the Docker API with in as the JSON body (nil for
// none) and returns the response for the caller to read and close. A status
// other than 2xx is an error, except 304: stop and start answer it when the
// container is already in that state.
func (c *client) send(ctx context.Context, method, path string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if (resp.StatusCode < 200 || resp.StatusCode > 299) && resp.StatusCode != http.StatusNotModified {
		defer func() { _ = resp.Body.Close() }()
		return nil, statusError(resp)
	}
	return resp, nil
}

// maxErrorText bounds the text of an error of the Docker API.
const maxErrorText = 4096

// statusError turns a Docker API error response into an error: the status and
// its text, or what could be read of it.
func statusError(resp *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorText))
	return fmt.Errorf("docker api %s: %s", resp.Status, bytes.TrimSpace(msg))
}

// demux parses Docker's multiplexed stream: a frame is an 8-byte header
// (stream type: 1 is stdout, 2 is stderr; size is big-endian in bytes 4..7)
// followed by the data.
func demux(r io.Reader, stdout, stderr io.Writer) error {
	header := make([]byte, 8)
	for {
		if _, err := io.ReadFull(r, header); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("read frame header: %w", err)
		}
		w := stdout
		if header[0] == 2 {
			w = stderr
		}
		if _, err := io.CopyN(w, r, int64(binary.BigEndian.Uint32(header[4:]))); err != nil {
			return fmt.Errorf("read frame: %w", err)
		}
	}
}
