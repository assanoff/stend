package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/assanoff/stend/internal/stand"
)

// defaultStendURL is the stend at the default port of stend serve.
const defaultStendURL = "http://localhost:8081"

// sidecarOpts are the flags of the HTTP client subcommands (db/publish/mocks),
// embedded into each of them. In a project with a manifest the stend they talk
// to is the sidecar of its stand, unless --url or STEND_URL names one.
type sidecarOpts struct {
	URL  string `long:"url" env:"STEND_URL" value-name:"URL" description:"base URL of the stend API (default: with .stend/stend.yaml the sidecar of the stand, else http://localhost:8081)"`
	Name string `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: talk to the sidecar of the copy of the stand named NAME"`
}

// baseURL returns url, --url or STEND_URL, without a trailing slash, and
// defaultStendURL when it is empty.
func baseURL(url string) string {
	return strings.TrimRight(cmp.Or(strings.TrimSpace(url),
		defaultStendURL), "/")
}

// httpClient sends the requests of the client commands.
var httpClient = &http.Client{Timeout: 30 * time.Second}

// request is doRequest to the stend of the command: Ctrl-C or SIGTERM ends it.
func (c sidecarOpts) request(method, path, contentType string, body []byte) ([]byte, error) {
	ctx, stop := signalContext()
	defer stop()
	base, err := c.find(ctx, newStands)
	if err != nil {
		return nil, err
	}
	return doRequest(ctx, method, base, path, contentType, body)
}

// send is request with the answer printed to stdout.
func (c sidecarOpts) send(method, path, contentType string, body []byte) error {
	out, err := c.request(method, path, contentType, body)
	if err != nil {
		return err
	}
	return printBytes(out)
}

// sendJSON is send of v as the JSON body of a POST.
func (c sidecarOpts) sendJSON(path string, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.send("POST", path, "application/json", body)
}

// find returns the base URL of the stend of the command: --url or STEND_URL;
// without them, in a project with a manifest, the sidecar of its stand, which
// has to be up: what listens on the default port is not of the project;
// without a manifest, or with STEND_MANIFEST=0, the default. newStands gives
// the stands of a project with a manifest.
func (c sidecarOpts) find(ctx context.Context, newStands func() (*stands, error)) (string, error) {
	base := baseURL(c.URL)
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

// doRequest sends method to base+path with body, nil for none, and returns
// the body of the answer. An answer other than 2xx is an error with its body;
// the error of a stend that does not answer has a hint.
func doRequest(ctx context.Context, method, base, path, contentType string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, base+path,
		bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil { // interrupted: the stack may well be up
			return nil, fmt.Errorf("request to stend (%s%s): %w", base, path,
				err)
		}
		return nil, fmt.Errorf("request to stend (%s%s), which may not be up: %w",
			base, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read the answer of stend (%s %s%s): %w", method,
			base, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("stend %d: %s", resp.StatusCode,
			bytes.TrimSpace(out))
	}
	return out, nil
}

// printBytes prints b to stdout, with a newline at the end when it has none.
func printBytes(b []byte) error {
	if !bytes.HasSuffix(b, []byte("\n")) {
		b = append(b, '\n')
	}
	_, err := os.Stdout.Write(b)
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
