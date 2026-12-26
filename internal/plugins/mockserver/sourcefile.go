package mockserver

import (
	"os"
	"path/filepath"
	"slices"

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

// readSource parses the source file into stubs, in file order.
func readSource(path string) ([]*mock.Stub, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var stubs []*mock.Stub
	if err := yaml.Unmarshal(data, &stubs); err != nil {
		return nil, err
	}
	return stubs, nil
}

// readSourceText returns the source file as text. A missing file (or no
// file configured) reads as empty: the file is created on save.
func readSourceText(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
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

// writeSourceText saves text typed in the raw YAML tab as is, comments and
// layout included.
func writeSourceText(path string, text []byte) error {
	if path == "" {
		return os.ErrInvalid
	}
	return replaceFile(path, text)
}

// fileForm returns the stub as written to the source file: without its
// runtime state, and without a context that sets no limit.
func fileForm(st *mock.Stub) mock.Stub {
	c := *st
	c.Meta = nil
	if c.Quota != nil && c.Quota.Times == 0 {
		c.Quota = nil
	}
	return c
}

// inFileOrder returns the session stubs in file order, nil ones dropped.
func inFileOrder(stubs []*mock.Stub) []*mock.Stub {
	out := slices.Clone(stubs)
	slices.Reverse(out)
	return slices.DeleteFunc(out, func(st *mock.Stub) bool { return st == nil })
}

// renderSource renders stubs as a whole new source file.
func renderSource(stubs []*mock.Stub) ([]byte, error) {
	ordered := inFileOrder(stubs)
	clean := make([]mock.Stub, len(ordered))
	for i, st := range ordered {
		clean[i] = fileForm(st)
	}
	return codec.YAMLTwoSpace(clean)
}

// writeSource rewrites the source file from scratch. An empty path is a
// no-op.
func writeSource(path string, stubs []*mock.Stub) error {
	if path == "" {
		return nil
	}
	data, err := renderSource(stubs)
	if err != nil {
		return err
	}
	return replaceFile(path, data)
}

// requestOf identifies a stub in the file by its request conditions.
// Editing the answer keeps the identity, so the entry is updated in place
// with its comments; editing the request makes it a new entry.
func requestOf(st *mock.Stub) string {
	data, _ := codec.Marshal(st.Expect)
	return string(data)
}

// sameStub reports whether two stubs have the same file form.
func sameStub(a, b *mock.Stub) bool {
	x, _ := codec.Marshal(fileForm(a))
	y, _ := codec.Marshal(fileForm(b))
	return string(x) == string(y)
}

// syncSource brings the source file in line with the session stubs while
// editing it at the node level: entries whose stub is unchanged stay
// byte for byte (comments and layout included), changed entries are
// re-encoded keeping the comments around them, entries without a stub
// are removed and new stubs are appended. A file whose entries are all
// unchanged is not written: encoding alone would change its layout. A
// missing file, or one that is not a YAML list, is rewritten from scratch.
func syncSource(path string, stubs []*mock.Stub) error {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return writeSource(path, stubs)
	}
	var doc yaml.Node
	if yaml.Unmarshal(raw, &doc) != nil || len(doc.Content) == 0 ||
		doc.Content[0].Kind != yaml.SequenceNode {
		return writeSource(path, stubs)
	}
	list := doc.Content[0]

	wanted := inFileOrder(stubs)
	byRequest := make(map[string]*mock.Stub, len(wanted))
	for _, st := range wanted {
		byRequest[requestOf(st)] = st
	}
	placed := make(map[string]bool, len(wanted))
	kept := make([]*yaml.Node, 0, len(wanted))
	unchanged := 0

	for _, entry := range list.Content {
		var old mock.Stub
		if entry.Decode(&old) != nil {
			continue
		}
		key := requestOf(&old)
		want, ok := byRequest[key]
		if !ok || placed[key] {
			continue
		}
		placed[key] = true
		if sameStub(&old, want) {
			kept = append(kept, entry)
			unchanged++
			continue
		}
		node, err := stubNode(want)
		if err != nil {
			return err
		}
		node.HeadComment, node.LineComment, node.FootComment =
			entry.HeadComment, entry.LineComment, entry.FootComment
		kept = append(kept, node)
	}
	for _, st := range wanted {
		key := requestOf(st)
		if placed[key] {
			continue
		}
		node, err := stubNode(st)
		if err != nil {
			return err
		}
		kept = append(kept, node)
		placed[key] = true
	}

	if unchanged == len(list.Content) && unchanged == len(kept) {
		return nil
	}
	list.Content = kept
	out, err := codec.YAMLTwoSpace(&doc)
	if err != nil {
		return err
	}
	return replaceFile(path, out)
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
