// Package codec fixes the JSON and YAML conventions of the mock engine: the
// shape of every document the admin API, the mock files and the session
// archive exchange with clients.
//
// JSON output keeps the layout clients have always compared against: object
// keys sorted, the characters <, > and & escaped, nil slices and maps written
// as null, indented documents using four spaces. JSON input matches member
// names case-insensitively and tolerates duplicate names and invalid UTF-8.
package codec

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"strconv"

	"go.yaml.in/yaml/v3"
)

// Write holds the options for every JSON document the engine produces.
var Write = json.JoinOptions(
	json.Deterministic(true),
	json.FormatNilSliceAsNull(true),
	json.FormatNilMapAsNull(true),
	jsontext.EscapeForHTML(true),
	jsontext.EscapeForJS(true),
	jsontext.AllowInvalidUTF8(true),
)

// Read holds the options for decoding client input.
var Read = json.JoinOptions(
	json.MatchCaseInsensitiveNames(true),
	jsontext.AllowDuplicateNames(true),
	jsontext.AllowInvalidUTF8(true),
)

var indented = json.JoinOptions(
	Write,
	jsontext.Multiline(true),
	jsontext.WithIndent("    "),
	jsontext.SpaceAfterColon(true),
)

// Marshal returns the compact JSON encoding of v.
func Marshal(v any) ([]byte, error) {
	return json.Marshal(v, Write)
}

// WriteIndented writes v to w as indented JSON followed by a newline.
func WriteIndented(w io.Writer, v any) error {
	data, err := json.Marshal(v, indented)
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

// Unmarshal decodes data, which must hold exactly one JSON value, into v.
func Unmarshal(data []byte, v any) error {
	return json.Unmarshal(data, v, Read)
}

// DecodeFirst decodes the first JSON value of r into v and ignores the rest
// of the stream. An input without any value yields io.EOF.
func DecodeFirst(r io.Reader, v any) error {
	dec := jsontext.NewDecoder(r, Read)
	value, err := dec.ReadValue()
	if err != nil {
		return err
	}
	return json.Unmarshal(value, v, Read)
}

var errTrailing = errors.New("invalid character after top-level value")

// ParseAny decodes a JSON document into plain Go values: map[string]any,
// []any, string, float64, bool and nil. When an object repeats a name, the
// last value wins.
func ParseAny(data []byte) (any, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data),
		jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	v, err := readValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return nil, errTrailing
	}
	return v, nil
}

var errNotObject = errors.New("JSON value is not an object")

// ParseObject is ParseAny restricted to a top-level object. A JSON null is
// accepted and yields a nil map.
func ParseObject(data []byte) (map[string]any, error) {
	v, err := ParseAny(data)
	if err != nil {
		return nil, err
	}
	switch v := v.(type) {
	case nil:
		return map[string]any(nil), nil
	case map[string]any:
		return v, nil
	}
	return nil, errNotObject
}

func readValue(dec *jsontext.Decoder) (any, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case 'n':
		return nil, nil
	case 't', 'f':
		return tok.Bool(), nil
	case '"':
		return tok.String(), nil
	case '0':
		f, err := strconv.ParseFloat(tok.String(), 64)
		if err != nil {
			return nil, err
		}
		return f, nil
	case '[':
		list := []any{}
		for dec.PeekKind() != ']' {
			item, err := readValue(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		_, err = dec.ReadToken()
		return list, err
	case '{':
		obj := map[string]any{}
		for dec.PeekKind() != '}' {
			name, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			key := name.String() // the token is only valid until the next read
			item, err := readValue(dec)
			if err != nil {
				return nil, err
			}
			obj[key] = item
		}
		_, err = dec.ReadToken()
		return obj, err
	}
	return nil, errors.New("unexpected JSON token " + tok.String())
}

// YAML returns the YAML encoding of v in the library's default layout (four
// spaces of indentation), as used by the admin API and the session archive.
func YAML(v any) ([]byte, error) {
	return yaml.Marshal(v)
}

// YAMLTwoSpace returns the YAML encoding of v indented by two spaces, the
// layout of hand-written mock files.
func YAMLTwoSpace(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
