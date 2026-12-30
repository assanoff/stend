package mockserver

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/mock/codec"
)

const mimeYAML = "application/x-yaml"

// apiError is an error carrying the HTTP status it is answered with.
type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func fail(status int, msg string) error {
	return &apiError{status: status, msg: msg}
}

// endpoint is a handler that reports failures as errors.
type endpoint func(http.ResponseWriter, *http.Request) error

// serve adapts an endpoint: an error is answered as {"message": ...} with
// its status (500 when it carries none).
func serve(fn endpoint) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := fn(w, r)
		if err == nil {
			return
		}
		status := http.StatusInternalServerError
		if e, ok := errors.AsType[*apiError](err); ok {
			status = e.status
		}
		writeJSON(w, status, map[string]string{"message": err.Error()})
	})
}

// writeJSON answers with compact JSON.
func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := codec.Marshal(v)
	if err != nil {
		slog.Error("Failed to encode response", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// wantsYAML reports whether the client asked for YAML.
func wantsYAML(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), mimeYAML)
}

// respond answers 200 with v as YAML when the client accepts it, otherwise
// as indented JSON.
func respond(w http.ResponseWriter, r *http.Request, v any) error {
	encode, contentType := codec.MarshalIndented, "application/json; charset=UTF-8"
	if wantsYAML(r) {
		encode, contentType = codec.YAML, mimeYAML
	}
	data, err := encode(v)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", contentType)
	_, err = w.Write(data)
	return err
}

// decodeAs decodes body by content type: JSON for application/json, YAML
// for a YAML type or no type at all. Other types are refused with 415.
func decodeAs(contentType string, body io.Reader, v any) error {
	ct := strings.ToLower(contentType)
	switch {
	case strings.Contains(ct, "application/json"):
		if err := codec.DecodeFirst(body, v); err != nil {
			return fail(http.StatusBadRequest, err.Error())
		}
	case ct == "" || strings.Contains(ct, "yaml"):
		err := decodeYAML(body, v)
		if errors.Is(err, io.EOF) {
			err = errors.New("empty payload") // nothing, or only comments
		}
		if err != nil {
			return fail(http.StatusBadRequest, err.Error())
		}
	default:
		return fail(http.StatusUnsupportedMediaType, "unsupported media type")
	}
	return nil
}

// errDocuments refuses a second YAML document: its mocks would be lost.
var errDocuments = errors.New("more than one YAML document: write all of it " +
	"in one, without ---")

// decodeYAML decodes the only YAML document of r. Empty ones after it, as a
// last --- leaves, are no harm. An input without any yields io.EOF.
func decodeYAML(r io.Reader, v any) error {
	dec := yaml.NewDecoder(r)
	if err := dec.Decode(v); err != nil {
		return err
	}
	for {
		var next any
		switch err := dec.Decode(&next); {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		case next != nil:
			return errDocuments
		}
	}
}

// decodeBody decodes the request body by its content type (see decodeAs).
func decodeBody(r *http.Request, v any) error {
	return decodeAs(r.Header.Get("Content-Type"), r.Body, v)
}

// decodeJSON decodes a JSON request body.
func decodeJSON(r *http.Request, v any) error {
	if err := codec.DecodeFirst(r.Body, v); err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	return nil
}

// notifyChanged asks htmx to refresh the fragments that depend on the
// session data (mock list, sessions bar, summary).
func notifyChanged(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Trigger", "session-data-updated")
	}
}
