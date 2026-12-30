package mock

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/assanoff/stend/internal/mock/codec"
)

// BodyCond matches the request body in one of two ways: a single condition
// on the raw text (Whole), or conditions on values of a JSON document
// addressed by selectors such as "order.items[0].id" (Fields).
type BodyCond struct {
	Whole  *Cond
	Fields map[string]Cond
}

// formContentType is the only content type whose body is turned into JSON
// before field conditions are checked.
const formContentType = "application/x-www-form-urlencoded"

// IsForm reports whether a Content-Type is that of a form-encoded body, in any
// case and with any parameters: many clients add a charset.
func IsForm(contentType string) bool {
	// An error here is one of the parameters: the type is still known.
	name, _, _ := mime.ParseMediaType(contentType)
	return name == formContentType
}

// test reports whether a request body satisfies the condition. Field
// conditions need a JSON object (a form-encoded body is converted first);
// a field the document lacks is compared as an empty string.
func (b *BodyCond) test(h http.Header, raw string) bool {
	if b.Whole != nil {
		return b.Whole.test(raw)
	}
	text := raw
	if IsForm(h.Get("Content-Type")) {
		text = formToJSON(raw)
	}
	doc, err := codec.ParseObject([]byte(text))
	if err != nil {
		return false
	}
	for sel, c := range b.Fields {
		if !c.test(textOf(lookup(doc, sel))) {
			return false
		}
	}
	return true
}

// formToJSON renders a form-encoded body as a JSON object of string lists.
// A body that does not parse is returned unchanged.
func formToJSON(raw string) string {
	values, err := url.ParseQuery(raw)
	if err != nil {
		slog.Warn("Form body does not parse; matching it as is", "error", err)
		return raw
	}
	data, err := codec.Marshal(values)
	if err != nil {
		slog.Warn("Form body has no JSON form; matching it as is", "error", err)
		return raw
	}
	return string(data)
}

// textOf renders a decoded JSON value for comparison.
func textOf(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	}
	return fmt.Sprintf("%#v", v)
}

var (
	// bracketKey splits "head[inner]tail" at the first bracket pair.
	bracketKey = regexp.MustCompile(`^([^\[]*)\[([^\]]+)\](.*)$`)
	// lastIndex splits "name[3]" into its name and the trailing index.
	lastIndex = regexp.MustCompile(`^(.+)\[([0-9]+)\]$`)
)

// lookup resolves a selector against a decoded document. "." separates
// object keys and a trailing "[n]" (possibly repeated) indexes an array.
// A bracket holding something other than an integer reads an object key:
// "meta[a.b]" reads key "a.b" of "meta", and the text before the first
// bracket is used as one key even when it contains dots. Indexing a value
// that is not an array leaves it as is. A missing step yields nil.
func lookup(doc any, sel string) any {
	cur := doc
	for {
		key, rest := nextStep(sel)
		key, indexes := splitIndexes(key)
		if obj, ok := cur.(map[string]any); ok {
			cur = obj[key]
		} else {
			cur = nil
		}
		for _, i := range indexes {
			list, ok := cur.([]any)
			if !ok {
				continue
			}
			if i < 0 || i >= len(list) {
				cur = nil
				break
			}
			cur = list[i]
		}
		if rest == "" {
			return cur
		}
		sel = rest
	}
}

// nextStep returns the first key of a selector and the remaining selector.
func nextStep(sel string) (key, rest string) {
	key, rest, _ = strings.Cut(sel, ".")
	m := bracketKey.FindStringSubmatch(sel)
	if m == nil {
		return key, rest
	}
	if _, err := strconv.Atoi(m[2]); err == nil {
		return key, rest
	}
	if m[1] == "" {
		return m[2], strings.TrimPrefix(m[3], ".")
	}
	return m[1], "[" + m[2] + "]" + m[3]
}

// splitIndexes strips trailing "[n]" groups from a key and returns them in
// reading order. An index too large for an int is reported as -1.
func splitIndexes(key string) (string, []int) {
	var indexes []int
	for {
		m := lastIndex.FindStringSubmatch(key)
		if m == nil {
			break
		}
		n, err := strconv.Atoi(m[2])
		if err != nil {
			n = -1
		}
		indexes = append(indexes, n)
		key = m[1]
	}
	slices.Reverse(indexes)
	return key, indexes
}

// MarshalJSONTo writes the single condition, or the map of field
// conditions.
func (b BodyCond) MarshalJSONTo(enc *jsontext.Encoder) error {
	if b.Whole != nil {
		return json.MarshalEncode(enc, b.Whole)
	}
	return json.MarshalEncode(enc, b.Fields)
}

// UnmarshalJSONFrom reads a single condition when the value is one (a
// string, or an object naming a valid matcher); any other object is read
// as a map of field conditions.
func (b *BodyCond) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	raw, err := dec.ReadValue()
	if err != nil {
		return err
	}
	var whole Cond
	if json.Unmarshal(raw, &whole, dec.Options()) == nil {
		*b = BodyCond{Whole: &whole}
		return nil
	}
	var fields map[string]Cond
	if err := json.Unmarshal(raw, &fields, dec.Options()); err != nil {
		return err
	}
	*b = BodyCond{Fields: fields}
	return nil
}

// MarshalYAML writes the single condition, or the map of field conditions.
func (b BodyCond) MarshalYAML() (any, error) {
	if b.Whole != nil {
		return b.Whole, nil
	}
	return b.Fields, nil
}

// UnmarshalYAML mirrors UnmarshalJSONFrom.
func (b *BodyCond) UnmarshalYAML(n *yaml.Node) error {
	var whole Cond
	if n.Decode(&whole) == nil {
		*b = BodyCond{Whole: &whole}
		return nil
	}
	var fields map[string]Cond
	if err := n.Decode(&fields); err != nil {
		return err
	}
	*b = BodyCond{Fields: fields}
	return nil
}
