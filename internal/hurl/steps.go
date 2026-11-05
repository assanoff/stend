package hurl

import (
	"fmt"
	"regexp"
	"strings"
)

// Step is one step of a .hurl file: the leading comment (title + description)
// plus the request itself (method/URL/expected status/#asserts). Raw is the
// step's source text as is (for editing); StartLine/EndLine are its 1-based
// line range in the file (to replace just that step when it is saved).
type Step struct {
	Index       int
	Title       string
	Description string
	Method      string
	URL         string
	Status      int
	Asserts     int
	Raw         string
	StartLine   int
	EndLine     int
}

// ParsedFile is a .hurl file split into steps without hurlfmt (tolerant of
// syntax errors): Header is the file's top description comment, Steps are the
// requests.
type ParsedFile struct {
	Header string
	Steps  []Step
}

var (
	// a request boundary is a method + a URL starting with http(s)://, {{ or /.
	// Requiring the URL prefix makes parsing robust against junk lines and broken
	// JSON bodies (method-like lines inside a body start with a quote or bracket,
	// not a URL).
	methodRE     = regexp.MustCompile(`^\s*(GET|QUERY|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+(https?://|\{\{|/)`)
	methodURLRE  = regexp.MustCompile(`^\s*(GET|QUERY|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+(\S+)`)
	httpStatusRE = regexp.MustCompile(`^\s*HTTP\s+(\d{3})\b`)
)

// ParseSteps splits a .hurl file into steps at request boundaries (method+URL
// outside triple backticks). It doesn't count braces, so a syntactically broken
// body (e.g. unbalanced {}) doesn't collapse the whole file into one step. A
// step's leading comment is the block of # lines right above the method, up to
// the first truly empty line (which also separates the file header from the
// first step).
func ParseSteps(content string) ParsedFile {
	lines := strings.Split(content, "\n")

	// 1) request boundaries (indexes of method lines outside triple backticks).
	var boundaries []int
	inTriple := false
	for li, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			inTriple = !inTriple
			continue
		}
		if inTriple {
			continue
		}
		if methodRE.MatchString(line) {
			boundaries = append(boundaries, li)
		}
	}

	pf := ParsedFile{Header: extractHeader(lines)}
	if len(boundaries) == 0 {
		return pf
	}

	// 2) where each step's leading comment starts (scan upward over # lines).
	commentStarts := make([]int, len(boundaries))
	for i, m := range boundaries {
		// skip the blank gap between the comment block and the method
		// (a common pattern: `# ====` ⏎ <blank> ⏎ POST).
		gap := m
		for gap-1 >= 0 && strings.TrimSpace(lines[gap-1]) == "" {
			gap--
		}
		cs := gap
		for cs-1 >= 0 && strings.HasPrefix(strings.TrimSpace(lines[cs-1]), "#") {
			cs--
		}
		if cs == gap { // no comment above the method: don't capture blank lines
			cs = m
		}
		if i > 0 && cs <= boundaries[i-1] { // don't run into the previous step
			cs = m
		}
		commentStarts[i] = cs
	}

	// 3) build the steps: [commentStart .. next commentStart-1].
	for i, m := range boundaries {
		start := commentStarts[i]
		end := len(lines) - 1
		if i+1 < len(boundaries) {
			end = commentStarts[i+1] - 1
		}
		block := lines[m : end+1]
		method, url := methodURL(lines[m])
		title, desc := titleDesc(lines[start:m])
		if title == "" {
			if title = strings.TrimSpace(method + " " + url); title == "" {
				title = fmt.Sprintf("Request %d", i)
			}
		}
		pf.Steps = append(pf.Steps, Step{
			Index:       i,
			Title:       title,
			Description: desc,
			Method:      method,
			URL:         url,
			Status:      findStatus(block),
			Asserts:     countAsserts(block),
			Raw:         strings.Join(lines[start:end+1], "\n"),
			StartLine:   start + 1,
			EndLine:     end + 1,
		})
	}
	return pf
}

// extractHeader returns the file's top description comment (up to the first
// empty line or the first method), skipping decorative lines (# ==== / # ----).
func extractHeader(lines []string) string {
	var out []string
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(t, "#") {
			break // an empty line or content ends the header
		}
		body, _ := commentBody(l)
		if isDecorative(body) {
			continue
		}
		out = append(out, body)
	}
	// trim leading/trailing empty lines
	for len(out) > 0 && out[0] == "" {
		out = out[1:]
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

// methodURL extracts the method and URL from a request line.
func methodURL(line string) (string, string) {
	m := methodURLRE.FindStringSubmatch(line)
	if m == nil {
		return "", ""
	}
	return m[1], m[2]
}

// findStatus returns the step's expected HTTP status (the `HTTP <code>` line), or 0.
func findStatus(block []string) int {
	for _, l := range block {
		if m := httpStatusRE.FindStringSubmatch(l); m != nil {
			n := 0
			for _, c := range m[1] {
				n = n*10 + int(c-'0')
			}
			return n
		}
	}
	return 0
}

// countAsserts counts the assert lines in the step's [Asserts] section (a rough
// estimate for display): non-empty, non-comment lines after [Asserts] up to an
// empty line or a new section.
func countAsserts(block []string) int {
	n, in := 0, false
	for _, l := range block {
		t := strings.TrimSpace(l)
		if t == "[Asserts]" {
			in = true
			continue
		}
		if !in {
			continue
		}
		if t == "" || strings.HasPrefix(t, "[") {
			break
		}
		if strings.HasPrefix(t, "#") {
			continue
		}
		n++
	}
	return n
}

// titleDesc splits a block of # comments into a title and a description:
// decorative lines are dropped and an empty comment (#) is a separator; the
// title runs up to the first separator, the description is the rest.
func titleDesc(commentLines []string) (title, desc string) {
	type item struct {
		text  string
		blank bool
	}
	var items []item
	for _, l := range commentLines {
		body, ok := commentBody(l)
		if !ok {
			continue
		}
		if body == "" {
			items = append(items, item{blank: true})
			continue
		}
		if isDecorative(body) {
			continue
		}
		items = append(items, item{text: body})
	}
	// trim leading/trailing separators
	for len(items) > 0 && items[0].blank {
		items = items[1:]
	}
	for len(items) > 0 && items[len(items)-1].blank {
		items = items[:len(items)-1]
	}
	var titleParts, descParts []string
	inDesc := false
	for _, it := range items {
		if it.blank {
			inDesc = true
			descParts = append(descParts, "")
			continue
		}
		if inDesc {
			descParts = append(descParts, it.text)
		} else {
			titleParts = append(titleParts, it.text)
		}
	}
	title = strings.Join(titleParts, " ")
	desc = strings.TrimSpace(strings.Join(descParts, "\n"))
	return title, desc
}

// commentBody returns the content of a # line (without leading spaces, the `#`
// and one space after it). ok=false if the line is not a comment.
func commentBody(line string) (string, bool) {
	t := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(t, "#") {
		return "", false
	}
	t = strings.TrimPrefix(t, "#")
	t = strings.TrimPrefix(t, " ")
	return strings.TrimRight(t, " \t\r"), true
}

// isDecorative reports a separator line (only =, -, * and spaces), e.g. `====` / `----`.
func isDecorative(body string) bool {
	if body == "" {
		return false
	}
	return strings.TrimLeft(body, "=-* ") == ""
}
