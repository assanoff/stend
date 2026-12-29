package script

import (
	"bytes"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/Masterminds/sprig/v3"
	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"
)

// sprigFuncs is built once; template.Funcs copies it into each template.
var sprigFuncs = sync.OnceValue(sprig.TxtFuncMap)

// execute renders a Go template with the request available as .Request.
// The template name shows up in error messages.
func execute(src string, req *mock.Incoming) ([]byte, error) {
	tmpl, err := template.New("engine").
		Funcs(sprigFuncs()).
		Funcs(helpers()).
		Parse(src)
	if err != nil {
		return nil, failed("failed to parse dynamic template", err)
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, map[string]any{"Request": *req}); err != nil {
		return nil, failed("failed to execute dynamic template", err)
	}
	return out.Bytes(), nil
}

// renderYAML reads the rendered template as a YAML reply. Whatever does not
// decode is left empty: a template mistake still yields an answer.
func renderYAML(src string, req *mock.Incoming) (*mock.Reply, error) {
	out, err := execute(src, req)
	if err != nil {
		return nil, err
	}
	r := &mock.Reply{}
	if err := yaml.Unmarshal(out, r); err != nil {
		slog.Warn("Template output is not a complete YAML reply", "error", err)
	}
	return r, nil
}

// renderJSON reads the rendered template as a JSON object. A body that is
// not a string (an object, a list, a number or null) is sent as its JSON
// text.
func renderJSON(src string, req *mock.Incoming) (*mock.Reply, error) {
	out, err := execute(src, req)
	if err != nil {
		return nil, err
	}
	doc, err := codec.ParseObject(out)
	if err != nil {
		return nil, failed("failed to unmarshal response from dynamic template", err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	if _, ok := doc["body"].(string); !ok {
		text, err := codec.Marshal(doc["body"])
		if err != nil {
			return nil, failed("failed to marshal response body as JSON", err)
		}
		doc["body"] = string(text)
	}
	return replyFromDoc(doc), nil
}

// replyFromDoc fills a reply from a decoded JSON object leniently: members
// are read in name order and matched to the reply fields ignoring case; a
// member that does not decode is skipped and the reading goes on.
func replyFromDoc(doc map[string]any) *mock.Reply {
	r := &mock.Reply{}
	for _, name := range slices.Sorted(maps.Keys(doc)) {
		v := doc[name]
		switch {
		case strings.EqualFold(name, "body"):
			if s, ok := v.(string); ok {
				r.Body = s
			}
		case strings.EqualFold(name, "status"):
			if n, ok := wholeNumber(v); ok {
				r.Status = int(n)
			}
		case strings.EqualFold(name, "delay"):
			readDelay(v, &r.Delay)
		case strings.EqualFold(name, "headers"):
			readHeaders(v, r)
		}
	}
	return r
}

// wholeNumber returns v as an int64 when it is an integral number in range.
func wholeNumber(v any) (int64, bool) {
	if i, ok := v.(int64); ok {
		return i, true
	}
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) || f < math.MinInt64 || f >= -math.MinInt64 {
		return 0, false
	}
	return int64(f), true
}

// readDelay decodes a delay given in nanoseconds or as {min, max}; null
// clears it. A value that does not decode leaves the delay unchanged. The
// range is not validated: the engine treats a max below min as min.
func readDelay(v any, d *mock.Delay) {
	switch v := v.(type) {
	case nil:
		*d = mock.Delay{}
	case float64, int64:
		if n, ok := wholeNumber(v); ok {
			*d = mock.Delay{Min: time.Duration(n), Max: time.Duration(n)}
		}
	case map[string]any:
		var next mock.Delay
		for _, name := range slices.Sorted(maps.Keys(v)) {
			var bound *time.Duration
			switch {
			case strings.EqualFold(name, "min"):
				bound = &next.Min
			case strings.EqualFold(name, "max"):
				bound = &next.Max
			}
			if bound == nil || v[name] == nil {
				continue
			}
			n, ok := wholeNumber(v[name])
			if !ok {
				return
			}
			*bound = time.Duration(n)
		}
		*d = next
	}
}

// readHeaders adds the headers of v to r. A value must be a string, null
// (an empty value) or a list of those; any other value leaves the header
// without values. A v that is not an object is skipped.
func readHeaders(v any, r *mock.Reply) {
	obj, ok := v.(map[string]any)
	if !ok {
		return
	}
	if r.Headers == nil {
		r.Headers = mock.Headers{}
	}
	for name, item := range obj {
		r.Headers[name] = headerValues(item)
	}
}

func headerValues(v any) mock.OneOrMany[string] {
	switch v := v.(type) {
	case nil:
		return mock.OneOrMany[string]{""}
	case string:
		return mock.OneOrMany[string]{v}
	case []any:
		out := make(mock.OneOrMany[string], 0, len(v))
		for _, item := range v {
			switch item := item.(type) {
			case nil:
				out = append(out, "")
			case string:
				out = append(out, item)
			default:
				return nil
			}
		}
		return out
	}
	return nil
}
