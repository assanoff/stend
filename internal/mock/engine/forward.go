package engine

import (
	"crypto/tls"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/assanoff/stend/internal/mock"
)

// insecureTransport is shared by stubs that skip TLS verification.
var insecureTransport = sync.OnceValue(func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // opted in per stub
	return t
})

// stopAtRedirect hands a redirect back to the caller as the answer.
func stopAtRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// forward sends the captured request to the upstream of f (host plus the
// request path and query) and returns the upstream answer as a reply with
// the delay of f. The request headers are passed on, those listed in f
// replacing the originals.
func forward(f *mock.Forward, req *mock.Incoming) (*mock.Reply, error) {
	out, err := http.NewRequest(req.Method, f.Host+req.Path,
		strings.NewReader(req.BodyString))
	if err != nil {
		return nil, err
	}
	out.Header = req.Headers.Clone()
	if f.KeepHost {
		out.Host = req.Headers.Get("Host")
	}
	for name, list := range f.Headers {
		out.Header.Del(name)
		for _, item := range list {
			out.Header.Add(name, item)
		}
	}
	out.URL.RawQuery = req.QueryParams.Encode()
	slog.Debug("Forwarding request", "url", out.URL.String())

	client := &http.Client{}
	if !f.FollowRedirect {
		client.CheckRedirect = stopAtRedirect
	}
	if f.SkipVerifyTLS {
		client.Transport = insecureTransport()
	}
	resp, err := client.Do(out)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	headers := make(mock.Headers, len(resp.Header))
	for name, values := range resp.Header {
		headers[name] = values
	}
	return &mock.Reply{
		Status:  resp.StatusCode,
		Body:    string(answer),
		Headers: headers,
		Delay:   f.Delay,
	}, nil
}
