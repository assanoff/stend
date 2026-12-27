package mockserver

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"
)

// File-first mode: the mock configuration lives in a git-versioned file
// (STEND_INITIAL_MOCKS, e.g. mocks/mocks.yml). Edits made in the UI are
// written back to it; the runtime session can be reloaded from it.
//
// A session keeps its stubs newest first, while the file lists them in the
// order they are loaded (oldest first), so every write reverses the list.

// decodeSource returns the stubs in the text of a source file, in file order, as
// the start of a stand reads them. An error in the YAML or in a field of a mock
// leaves none; a stub that fails Prepare is among them, for the store to skip.
func decodeSource(text []byte) ([]*mock.Stub, error) {
	var stubs []*mock.Stub
	err := yaml.Unmarshal(text, &stubs)
	if err == nil {
		return stubs, nil
	}
	if _, _, named := parseSource(string(text)); named != nil {
		err = named // with the line of the mock
	}
	return nil, err
}

// readSourceText returns the source file as text. A missing file (or no
// file configured) reads as empty: the file is created on save.
func readSourceText(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}

// replaceFile atomically replaces path with data. The file keeps its mode
// and owner; a new one gets the owner of its directory. In a stand this is
// root writing into the checkout of a user, who goes on editing the file.
func replaceFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	like, err := os.Stat(path)
	if err == nil {
		err = os.Chmod(tmp, like.Mode().Perm())
	} else {
		like, err = os.Stat(filepath.Dir(path))
	}
	if err != nil {
		return err
	}
	// Only root may give a file away: written by another user it is theirs.
	_ = copyOwner(tmp, like)
	return os.Rename(tmp, path)
}

// fileForm returns the stub as written to the source file: without its
// runtime state, and without a context that sets no limit. A reply without a
// status gets the 200 it is sent with, which the store sets on the first hit.
func fileForm(st *mock.Stub) mock.Stub {
	c := *st
	c.Meta = nil
	if c.Quota != nil && c.Quota.Times == 0 {
		c.Quota = nil
	}
	if c.Reply != nil && c.Reply.Status == 0 {
		r := *c.Reply
		r.Status = http.StatusOK
		c.Reply = &r
	}
	return c
}

// parseSource reads the text of a source file whole: its document, with a list
// of entries, and the stub of each entry with the defaults of Prepare. The list
// is empty when the text holds nothing but comments. A text of which stend
// loads only a part is an error: written back, the file would lose the rest.
func parseSource(text string) (*yaml.Node, []*mock.Stub, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(text))
	err := dec.Decode(&doc)
	switch {
	case errors.Is(err, io.EOF):
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Tag: "!!null"}}}
	case err != nil:
		return nil, nil, err
	default:
		if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
			return nil, nil, errors.New("only the first of its YAML documents is loaded")
		}
	}
	list := doc.Content[0]
	if list.Tag == "!!null" {
		list.Kind, list.Tag, list.Value, list.Column = yaml.SequenceNode, "!!seq", "", 1
	}
	if list.Kind != yaml.SequenceNode {
		return nil, nil, errors.New("it is not a list of mocks")
	}
	stubs := make([]*mock.Stub, len(list.Content))
	for i, entry := range list.Content {
		stubs[i] = &mock.Stub{}
		err := entry.Decode(stubs[i])
		if err == nil {
			err = stubs[i].Prepare()
		}
		if err != nil {
			return nil, nil, fmt.Errorf("line %d: %w", entry.Line, err)
		}
	}
	return &doc, stubs, nil
}

// requestOf identifies a stub in the file by its request conditions.
// Editing the answer keeps the identity, so the entry is updated in place
// with its comments; editing the request makes it a new entry.
func requestOf(st *mock.Stub) string {
	data, _ := codec.Marshal(st.Expect) // text only, which always has a JSON form
	return string(data)
}

// formOf returns the file form of a stub as text, the same for equal stubs.
func formOf(st *mock.Stub) string {
	data, _ := codec.Marshal(fileForm(st)) // text and numbers: as in requestOf
	return string(data)
}

// formsOf returns the set of the file forms of stubs.
func formsOf(stubs []*mock.Stub) map[string]bool {
	forms := make(map[string]bool, len(stubs))
	for _, st := range stubs {
		forms[formOf(st)] = true
	}
	return forms
}

// syncSource brings the source file in line with the session stubs while
// editing it entry by entry: entries whose stub is unchanged stay byte for
// byte (comments and layout included), changed entries are re-encoded keeping
// the comments around them, entries without a stub are removed and new stubs
// are appended. An entry is compared as the session holds it, with the
// defaults of Prepare. A file whose entries are all unchanged is not written,
// nor is one that parseSource does not read, before the edit or after it.
func syncSource(path string, stubs []*mock.Stub) error {
	raw, err := readSourceText(path)
	if err != nil {
		return err
	}
	doc, olds, err := parseSource(raw)
	if err != nil {
		return err
	}
	list := doc.Content[0]

	wanted := slices.Clone(stubs)
	slices.Reverse(wanted) // the order of the file
	// The stubs that have no entry yet.
	byRequest := make(map[string]*mock.Stub, len(wanted))
	for _, st := range wanted {
		byRequest[requestOf(st)] = st
	}
	// What the file holds in place of each entry; nil for a removed one.
	entries := make([]*yaml.Node, len(list.Content))
	unchanged := 0

	for i, entry := range list.Content {
		key := requestOf(olds[i])
		want, ok := byRequest[key]
		if !ok {
			continue
		}
		delete(byRequest, key)
		if formOf(olds[i]) == formOf(want) {
			entries[i] = entry
			unchanged++
			continue
		}
		node, err := stubNode(want)
		if err != nil {
			return err
		}
		node.HeadComment, node.LineComment, node.FootComment =
			entry.HeadComment, entry.LineComment, entry.FootComment
		entries[i] = node
	}
	var added []*yaml.Node
	for _, st := range wanted {
		key := requestOf(st)
		if byRequest[key] == nil {
			continue
		}
		delete(byRequest, key)
		node, err := stubNode(st)
		if err != nil {
			return err
		}
		added = append(added, node)
	}

	if unchanged == len(entries) && len(added) == 0 {
		return nil
	}
	text, err := editText(raw, list, entries, added)
	if err != nil {
		return err
	}
	list.Content = slices.DeleteFunc(slices.Concat(entries, added),
		func(n *yaml.Node) bool { return n == nil })
	if !holds(text, doc) {
		// A layout editText does not know, such as a list in brackets: the
		// encoder lays the whole file out anew.
		out, err := codec.YAMLTwoSpace(doc)
		if err != nil {
			return err
		}
		text = string(out)
	}
	if _, _, err := parseSource(text); err != nil {
		return fmt.Errorf("the file would not load after the change: %w", err)
	}
	return replaceFile(path, []byte(text))
}

// editText edits the text of the source file: entries has a node for each
// entry of list, the entry itself to leave it, another one to write in its
// place, or nil to remove it. The added nodes go after the last entry, or below
// a text without entries, with a blank line between: a comment right above an
// entry is of that entry. All other lines stay as they are.
func editText(text string, list *yaml.Node, entries, added []*yaml.Node) (string, error) {
	if len(entries) == 0 {
		for strings.TrimSpace(text) != "" && !strings.HasSuffix(text, "\n\n") {
			text += "\n"
		}
		written, err := entryLines(added, list.Column)
		return text + strings.Join(written, ""), err
	}
	// The entries are edited from the last one up, so that the lines above the
	// edited one keep their numbers. lines[first:end] is what is replaced.
	lines := strings.SplitAfter(strings.TrimSuffix(text, "\n")+"\n", "\n")
	next := len(lines) // the line with the dash of the entry below
	for i, entry := range slices.Backward(list.Content) {
		// Entries of a list in brackets share a line, and so are not above next.
		// The text is of no use then, and holds refuses it, but the indexes have
		// to stay within lines.
		first := max(min(entry.Line, next)-1, 0)
		for first > 0 && !strings.HasPrefix(strings.TrimSpace(lines[first]), "-") {
			first--
		}
		end := next
		for end > first+1 && isBetween(lines[end-1], list.Column) {
			end--
		}
		next = first
		var write []*yaml.Node
		switch entries[i] {
		case entry: // replaces nothing; the added nodes go below the last entry
			first = end
		case nil: // with the comment above it and the blank lines above that
			for first > 0 && strings.HasPrefix(strings.TrimSpace(lines[first-1]), "#") {
				first--
			}
			for first > 0 && strings.TrimSpace(lines[first-1]) == "" {
				first--
			}
			next = first
		default:
			write = append(write, entries[i])
		}
		if i == len(entries)-1 {
			write = append(write, added...)
		}
		written, err := entryLines(write, list.Column)
		if err != nil {
			return "", err
		}
		lines = slices.Replace(lines, first, end, written...)
	}
	return strings.Join(lines, ""), nil
}

// isBetween reports whether a line below an entry is not part of it: it is
// blank, or a comment that is not indented deeper than the dash, which is in
// the given column.
func isBetween(line string, column int) bool {
	text := strings.TrimSpace(line)
	return text == "" || text[0] == '#' && strings.Index(line, "#") < column
}

// entryLines encodes nodes as entries of a list whose dashes are in the given
// column. The comments around an entry are not written: the text has them.
func entryLines(nodes []*yaml.Node, column int) ([]string, error) {
	var lines []string
	for _, node := range nodes {
		entry := *node
		entry.HeadComment, entry.FootComment = "", ""
		data, err := codec.YAMLTwoSpace([]*yaml.Node{&entry})
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(string(data)) {
			lines = append(lines, strings.Repeat(" ", column-1)+line)
		}
	}
	return lines, nil
}

// holds reports whether a text has the values of the list in doc. A text
// without a list has those of an empty one.
func holds(text string, doc *yaml.Node) bool {
	var got, want []any
	return yaml.Unmarshal([]byte(text), &got) == nil && doc.Decode(&want) == nil &&
		(len(got)+len(want) == 0 || reflect.DeepEqual(got, want))
}

// stubNode encodes the file form of a stub as a YAML node.
func stubNode(st *mock.Stub) (*yaml.Node, error) {
	clean := fileForm(st)
	var n yaml.Node
	if err := n.Encode(&clean); err != nil {
		return nil, err
	}
	return &n, nil
}
