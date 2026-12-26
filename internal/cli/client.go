package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/assanoff/stend/internal/stand"
)

const defaultStendURL = "http://localhost:8081"

// clientOpts is the base URL of the stend that a command talks to: --url >
// env STEND_URL > default (the default port of `stend serve`).
type clientOpts struct {
	URL string `long:"url" env:"STEND_URL" description:"base URL of the stend API (default http://localhost:8081)"`
}

// sidecarOpts are the flags of the HTTP client subcommands (db/publish/mocks),
// embedded into each of them. In a project with a manifest the stend they talk
// to is the sidecar of its stand, unless --url or STEND_URL names one.
type sidecarOpts struct {
	URL  string `long:"url" env:"STEND_URL" description:"base URL of the stend API (default: with .stend/stend.yaml the sidecar of the stand, else http://localhost:8081)"`
	Name string `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: the sidecar of the copy of the stand named NAME"`
}

// base returns the normalized base URL (without a trailing slash).
func (c clientOpts) base() string {
	v := strings.TrimSpace(c.URL)
	if v == "" {
		v = defaultStendURL
	}
	return strings.TrimRight(v, "/")
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

// request is doRequest to the stend of the command: Ctrl-C or SIGTERM ends it.
func (c sidecarOpts) request(method, path, contentType string,
	body []byte) ([]byte, error) {
	ctx, stop := signalContext()
	defer stop()
	base, err := c.find(ctx, newStands)
	if err != nil {
		return nil, err
	}
	return doRequest(ctx, method, base, path, contentType, body)
}

// find returns the base URL of the stend of the command: --url or STEND_URL;
// without them, in a project with a manifest, the sidecar of its stand, which
// has to be up: what listens on the default port is not of the project;
// without a manifest, or with STEND_MANIFEST=0, the default. newStands gives
// the stands of a project with a manifest.
func (c sidecarOpts) find(ctx context.Context,
	newStands func() (*stands, error)) (string, error) {
	base := clientOpts{URL: c.URL}.base()
	if strings.TrimSpace(c.URL) != "" {
		if c.Name != "" {
			return "", fmt.Errorf("--name %s: --url or STEND_URL names the "+
				"stend already, %s: leave one of them out", c.Name, base)
		}
		return base, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	_, ok, err := findManifest(dir, c.Name)
	if err != nil {
		return "", err
	}
	if !ok {
		return base, nil
	}
	s, err := newStands()
	if err != nil {
		return "", err
	}
	env, err := s.find(c.Name)
	if err != nil {
		return "", err
	}
	url, err := stand.SidecarURL(ctx, s.driver, env)
	if errors.Is(err, stand.ErrNotUp) {
		return "", fmt.Errorf("%w; --url names a stend that runs elsewhere",
			err)
	}
	return url, err
}

// doRequest sends method to base+path with a body (may be nil) and returns the
// response body. Non-2xx → an error with the body; a network error comes with a hint.
func doRequest(ctx context.Context, method, base, path, contentType string,
	body []byte) ([]byte, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, r)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil { // interrupted: the stack may well be up
			return nil, fmt.Errorf("request to stend (%s%s): %w", base, path, err)
		}
		return nil, fmt.Errorf("request to stend (%s%s): %w — is the stack up?", base, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("stend %d: %s", resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// printBytes prints the response body to stdout, adding a newline if needed.
func printBytes(b []byte) error {
	_, err := os.Stdout.Write(b)
	if err == nil && (len(b) == 0 || b[len(b)-1] != '\n') {
		fmt.Fprintln(os.Stdout)
	}
	return err
}

// splitCSV splits a CSV string, trimming spaces and dropping empty items.
func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
