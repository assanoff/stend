package hurl

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Verbose splits the `hurl --very-verbose` output of one request into sections
// for structured display (Response/Request/Details tabs). Parsing is lenient:
// an unrecognized line just doesn't land in any section but stays in Raw.
type Verbose struct {
	Meta     string   // "91 bytes in 52 ms" (from "Response: (received …)")
	RespHead []string // response lines "< …" (status + headers), prefix stripped
	RespBody string   // response body (pretty JSON if it is JSON; otherwise as is)
	ReqCurl  string   // curl command that reproduces the request
	ReqHead  []string // request lines "> …", prefix stripped
	ReqBody  string   // request body (pretty JSON if it is JSON)
	Raw      string   // full raw output
	HasResp  bool     // whether a response was recognized
	HasReq   bool     // whether a request was recognized
}

var (
	vbMetaRE  = regexp.MustCompile(`received (.+?)\)`)
	vbEntryRE = regexp.MustCompile(`^\* Executing entry (\d+)\s*$`)
)

// LastEntry cuts the section of the last executed entry out of the
// --very-verbose output of a multi-entry run (--to-entry): from its
// "* Executing entry N" to the end (including hurl errors printed after the
// entry). Returns the entry number (1-based) and the section. hurl stops a file
// at the first failure, so an N lower than expected means an earlier entry
// failed and the section is that entry's. No markers (e.g. hurl failed before
// the first request) → (0, raw).
func LastEntry(raw string) (int, string) {
	lines := strings.Split(raw, "\n")
	for i, line := range slices.Backward(lines) {
		if m := vbEntryRE.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n, strings.Join(lines[i:], "\n")
		}
	}
	return 0, raw
}

// ParseVerbose parses raw hurl --very-verbose output into sections.
func ParseVerbose(raw string) Verbose {
	v := Verbose{Raw: raw}
	var reqBody, respBody []string
	mode := "" // "", "reqbody", "respbody"

	for ln := range strings.SplitSeq(raw, "\n") {
		switch {
		case strings.HasPrefix(ln, "> "):
			v.ReqHead = append(v.ReqHead, strings.TrimPrefix(ln, "> "))
			v.HasReq, mode = true, ""
			continue
		case ln == ">":
			mode = ""
			continue
		case strings.HasPrefix(ln, "< "):
			v.RespHead = append(v.RespHead, strings.TrimPrefix(ln, "< "))
			v.HasResp, mode = true, ""
			continue
		case ln == "<":
			mode = ""
			continue
		}

		// "* …" lines (hurl info). "** …" (connection) lines don't match here.
		star := ln == "*" || strings.HasPrefix(ln, "* ")
		if !star {
			mode = ""
			continue
		}
		var content string
		if ln == "*" {
			content = ""
		} else {
			content = strings.TrimPrefix(ln, "* ")
		}
		trimmed := strings.TrimSpace(content)

		switch {
		case strings.Contains(ln, "Response: (received"):
			if m := vbMetaRE.FindStringSubmatch(ln); m != nil {
				v.Meta = m[1]
			}
			mode = ""
		case strings.HasPrefix(content, "curl "):
			v.ReqCurl = content
			v.HasReq = true
			mode = ""
		case trimmed == "Request body:":
			mode = "reqbody"
		case trimmed == "Response body:":
			mode = "respbody"
		case trimmed == "" && (mode == "reqbody" || mode == "respbody"):
			// an empty "*" ends the body.
			mode = ""
		case mode == "reqbody":
			reqBody = append(reqBody, content)
		case mode == "respbody":
			respBody = append(respBody, content)
		default:
			mode = ""
		}
	}

	v.ReqBody = prettyJSON(strings.Join(reqBody, "\n"))
	v.RespBody = prettyJSON(strings.Join(respBody, "\n"))
	if v.RespBody != "" {
		v.HasResp = true
	}
	return v
}

// prettyJSON indents JSON; non-JSON is returned as is (trimmed).
func prettyJSON(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var out bytes.Buffer
	if err := json.Indent(&out, []byte(s), "", "  "); err != nil {
		return s
	}
	return out.String()
}
