// Package docker is a stend plugin for running commands in the test
// environment's containers: hurl suites run a command that has no HTTP endpoint
// (e.g. a CronJob task) in a service of their own compose project, and check
// its exit code and output.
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
	"strings"
	"time"
)

// ErrNoService means the compose project has no running container of the service.
var ErrNoService = errors.New("no running container of the service")

// baseURL is the host in Docker API request URLs: the connection goes to the
// socket anyway. No API version is set, so Docker answers with its current one.
const baseURL = "http://docker"

// pollInterval is how often to check whether the command has finished if the
// output stream closed before Docker recorded the exit code.
const pollInterval = 50 * time.Millisecond

// Result is the outcome of a command.
type Result struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

// Client is a Docker Engine API client for the containers of one compose project.
type Client struct {
	http    *http.Client
	project string
}

// NewClient creates a Docker API client that uses the socket at socket for the
// compose project project.
func NewClient(socket, project string) *Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	return &Client{
		http:    &http.Client{Transport: transport},
		project: project,
	}
}

// Exec runs cmd in the container of the service service and waits for it to
// finish. A non-zero exit code is not an error: it is in Result.
func (c *Client) Exec(ctx context.Context, service string, cmd []string) (Result, error) {
	id, err := c.container(ctx, service)
	if err != nil {
		return Result{}, err
	}
	var created struct {
		ID string `json:"Id"`
	}
	create := map[string]any{
		"Cmd":          cmd,
		"AttachStdout": true,
		"AttachStderr": true,
	}
	if err = c.call(ctx, http.MethodPost, "/containers/"+id+"/exec", create, &created); err != nil {
		return Result{}, fmt.Errorf("create exec: %w", err)
	}
	var stdout, stderr bytes.Buffer
	if err = c.start(ctx, created.ID, &stdout, &stderr); err != nil {
		return Result{}, fmt.Errorf("start exec: %w", err)
	}
	code, err := c.exitCode(ctx, created.ID)
	if err != nil {
		return Result{}, err
	}
	// The output goes into a JSON answer, which holds UTF-8 only: binary
	// bytes become U+FFFD.
	return Result{
		ExitCode: code,
		Stdout:   strings.ToValidUTF8(stdout.String(), "\uFFFD"),
		Stderr:   strings.ToValidUTF8(stderr.String(), "\uFFFD"),
	}, nil
}

// container returns the id of the service's running container in its own project.
func (c *Client) container(ctx context.Context, service string) (string, error) {
	filters, err := json.Marshal(map[string][]string{
		"label": {
			"com.docker.compose.project=" + c.project,
			"com.docker.compose.service=" + service,
		},
	})
	if err != nil {
		return "", fmt.Errorf("encode filters: %w", err)
	}
	var containers []struct {
		ID string `json:"Id"`
	}
	path := "/containers/json?filters=" + url.QueryEscape(string(filters))
	if err = c.call(ctx, http.MethodGet, path, nil, &containers); err != nil {
		return "", fmt.Errorf("list containers: %w", err)
	}
	if len(containers) == 0 {
		return "", fmt.Errorf("%s/%s: %w", c.project, service, ErrNoService)
	}
	return containers[0].ID, nil
}

// start starts the exec and reads its output to the end: without a TTY Docker
// multiplexes stdout and stderr into a single stream of frames.
func (c *Client) start(ctx context.Context, execID string, stdout, stderr io.Writer) error {
	body, err := json.Marshal(map[string]bool{
		"Detach": false,
		"Tty":    false,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/exec/"+execID+"/start",
		bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return statusError(resp)
	}
	return demux(resp.Body, stdout, stderr)
}

// exitCode waits for the exec to finish and returns its exit code.
func (c *Client) exitCode(ctx context.Context, execID string) (int, error) {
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
			return 0, ctx.Err()
		case <-ticker.C:
		}
	}
}

// call sends a request to the Docker API with in as the JSON body and decodes
// the response into out.
func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return statusError(resp)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// statusError turns a Docker API error response into an error: the status and
// its text.
func statusError(resp *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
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
