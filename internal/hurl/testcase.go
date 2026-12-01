package hurl

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Case is the test case of a .hurl file: what the test checks, in words a
// reader who has never seen the API can follow. It is <name>.json beside
// <name>.hurl in the suite directory; the hurl file is how the test checks it.
// The runs never read it (they take *.hurl only): it is for the people who
// read the suite, and the e2e-writer agent of the feature workflow writes it
// with the test.
//
// Steps are what a user or another service does and what they see after it,
// in the words of the domain: no paths, methods or status codes. Context is
// what exists before the steps and the rules that matter (Markdown). Proof
// says what shows success and what shows failure, as "*" lines nested by
// their stars (ParseProof); its lines, one by one:
//
//	proof:
//	* On success
//	** The survey is in the list only where the city and the brand match
//	* If unsuccessful
//	** The survey is in the list of another city or brand
type Case struct {
	Name    string   `json:"name"`
	Context string   `json:"context"`
	Steps   []string `json:"steps"`
	Proof   string   `json:"proof"`
}

// SuiteCaseFile is the file of the case of a suite, in its directory: the
// same four fields one level up. The suite is a feature and its tests are its
// scenarios: Context says what the feature is for and what its tests share,
// Steps are its scenarios (about one per test, in their order), Proof says
// what shows the feature works. A test cannot be named suite.hurl: its case
// would be this file.
const SuiteCaseFile = "suite.json"

// CasePath is the path of the test case of the .hurl file hurlFile.
func CasePath(hurlFile string) string {
	return strings.TrimSuffix(hurlFile, ".hurl") + ".json"
}

// SuiteCasePath is the path of the case of the suite in the directory dir.
func SuiteCasePath(dir string) string {
	return filepath.Join(dir, SuiteCaseFile)
}

// ReadCase reads the test case of the .hurl file hurlFile (ReadCaseFile).
func ReadCase(hurlFile string) (Case, bool, error) {
	return ReadCaseFile(CasePath(hurlFile))
}

// ReadCaseFile reads the case file path, of a test or a suite; ok is false when
// there is none. A file that is not a case (no JSON object) is an error naming
// the file.
func ReadCaseFile(path string) (c Case, ok bool, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Case{}, false, nil
	}
	if err != nil {
		return Case{}, false, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return Case{}, false, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return c, true, nil
}

// EncodeCase is c as its file holds it: the four fields in their order,
// indented by two spaces, quotes and < > & as they are rather than \u
// escapes, and a newline at the end.
func EncodeCase(c Case) ([]byte, error) {
	if c.Steps == nil {
		c.Steps = []string{} // "steps": [], never null
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(c); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// ProofItem is a line of the proof of a case with the lines nested under it.
type ProofItem struct {
	Text  string
	Items []ProofItem
}

// proofLine is a line of a proof: its text and its depth, the count of its
// stars.
type proofLine struct {
	depth int
	text  string
}

// ParseProof splits proof into its "*" lines, nested by the count of their
// stars: "** x" under the "* y" above it. A line without stars (or "**bold**",
// stars with no space after them) goes on with the line above it; text before
// the first star line is an item of its own.
func ParseProof(proof string) []ProofItem {
	var lines []proofLine
	for l := range strings.SplitSeq(proof, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		stars := len(l) - len(strings.TrimLeft(l, "*"))
		switch {
		case stars > 0 && stars < len(l) && (l[stars] == ' ' || l[stars] == '\t'):
			lines = append(lines, proofLine{depth: stars, text: strings.TrimSpace(l[stars:])})
		case len(lines) > 0:
			lines[len(lines)-1].text += " " + l
		default:
			lines = append(lines, proofLine{depth: 1, text: l})
		}
	}
	items, _ := nestProof(lines, 1)
	return items
}

// nestProof makes items of the lines from the first one to the first one less
// deep than depth, each with the deeper lines after it as its items; it
// returns them and the lines left.
func nestProof(lines []proofLine, depth int) ([]ProofItem, []proofLine) {
	var items []ProofItem
	for len(lines) > 0 && lines[0].depth >= depth {
		item := ProofItem{Text: lines[0].text}
		item.Items, lines = nestProof(lines[1:], lines[0].depth+1)
		items = append(items, item)
	}
	return items, lines
}
