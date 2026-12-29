package script

import (
	"bytes"
	"fmt"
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

// errOutput is what a template that rendered no reply was doing.
const errOutput = "failed to unmarshal response from dynamic template"

// renderYAML reads the rendered template as a YAML reply.
func renderYAML(src string, req *mock.Incoming) (*mock.Reply, error) {
	out, err := execute(src, req)
	if err != nil {
		return nil, err
	}
	r := &mock.Reply{}
	if err := yaml.Unmarshal(out, r); err != nil {
		return nil, failed(errOutput, err)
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
		return nil, failed(errOutput, err)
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
	r, err := replyFromDoc(doc)
	if err != nil {
		return nil, failed(errOutput, err)
	}
	return r, nil
}

// replyFromDoc fills a reply from a decoded JSON object: members are read in
// name order and matched to the reply fields ignoring case. A null is a field
// left out, and a value of another type an error.
func replyFromDoc(doc map[string]any) (*mock.Reply, error) {
	r := &mock.Reply{}
	for _, name := range slices.Sorted(maps.Keys(doc)) {
		v := doc[name]
		if v == nil {
			continue
		}
		var err error
		switch {
		case strings.EqualFold(name, "body"):
			if s, ok := v.(string); ok {
				r.Body = s
			}
		case strings.EqualFold(name, "status"):
			var n int64
			n, err = wholeNumber(v)
			r.Status = int(n)
		case strings.EqualFold(name, "delay"):
			r.Delay, err = readDelay(v)
		case strings.EqualFold(name, "headers"):
			r.Headers, err = readHeaders(v)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return r, nil
}

// wholeNumber returns v, an integral number in range, as an int64.
func wholeNumber(v any) (int64, error) {
	switch v := v.(type) {
	case int64:
		return v, nil
	case float64:
		if v == math.Trunc(v) && v >= math.MinInt64 && v < -math.MinInt64 {
			return int64(v), nil
		}
	}
	return 0, fmt.Errorf("%#v is not a whole number", v)
}

// readDelay decodes a delay given in nanoseconds or as {min, max}. The range is
// not validated: the engine treats a max below min as min.
func readDelay(v any) (mock.Delay, error) {
	obj, ok := v.(map[string]any)
	if !ok {
		n, err := wholeNumber(v)
		return mock.Delay{Min: time.Duration(n), Max: time.Duration(n)}, err
	}
	var d mock.Delay
	for _, name := range slices.Sorted(maps.Keys(obj)) {
		var bound *time.Duration
		switch {
		case strings.EqualFold(name, "min"):
			bound = &d.Min
		case strings.EqualFold(name, "max"):
			bound = &d.Max
		}
		if bound == nil || obj[name] == nil {
			continue
		}
		n, err := wholeNumber(obj[name])
		if err != nil {
			return mock.Delay{}, fmt.Errorf("%s: %w", name, err)
		}
		*bound = time.Duration(n)
	}
	return d, nil
}

// readHeaders returns the headers of v, an object. A value must be a string,
// null (an empty value) or a list of those.
func readHeaders(v any) (mock.Headers, error) {
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%#v is not an object", v)
	}
	h := mock.Headers{}
	for name, item := range obj {
		list, ok := item.([]any)
		if !ok {
			list = []any{item}
		}
		values := make(mock.OneOrMany[string], len(list))
		for i, value := range list {
			text, ok := value.(string)
			if !ok && value != nil {
				return nil, fmt.Errorf("%s: %#v is not a string", name, value)
			}
			values[i] = text
		}
		h[name] = values
	}
	return h, nil
}
