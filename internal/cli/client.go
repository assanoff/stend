package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const defaultStendURL = "http://localhost:8081"

// clientOpts is the shared base URL flag for the HTTP client subcommands
// (db/publish/mocks). It is embedded into each such command. Precedence:
// --url > env STEND_URL > default (the default port of `stend serve`).
type clientOpts struct {
	URL string `long:"url" env:"STEND_URL" description:"base URL of the stend API (default http://localhost:8081)"`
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

// request is doRequest for a command: Ctrl-C or SIGTERM ends it.
func request(method, base, path, contentType string,
	body []byte) ([]byte, error) {
	ctx, stop := signalContext()
	defer stop()
	return doRequest(ctx, method, base, path, contentType, body)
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
