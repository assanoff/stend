package hurl

import (
	"context"
	"encoding/json"
	"os/exec"
)

// EntrySpec is one .hurl entry from the AST (`hurlfmt --out json`): method,
// URL, expected HTTP status and number of asserts. A subset of the AST for the
// entry view (it only shows the file's structure, it doesn't run it).
type EntrySpec struct {
	Method  string `json:"method"`
	URL     string `json:"url"`
	Status  int    `json:"status"`
	Asserts int    `json:"asserts"`
}

// astFile is the raw `hurlfmt --out json` output (only the fields we need).
type astFile struct {
	Entries []struct {
		Request struct {
			Method string `json:"method"`
			URL    string `json:"url"`
		} `json:"request"`
		Response struct {
			Status  int               `json:"status"`
			Asserts []json.RawMessage `json:"asserts"`
		} `json:"response"`
	} `json:"entries"`
}

// ParseEntries runs `hurlfmt --out json <file>` and extracts a subset of the
// AST (method/URL/expected status/#asserts per entry) for the entry view.
// Returns an error if the hurlfmt binary is missing or the file doesn't parse.
func ParseEntries(ctx context.Context, file string) ([]EntrySpec, error) {
	out, err := exec.CommandContext(ctx, "hurlfmt", "--out", "json", file).Output()
	if err != nil {
		return nil, err
	}
	var af astFile
	if err := json.Unmarshal(out, &af); err != nil {
		return nil, err
	}
	specs := make([]EntrySpec, 0, len(af.Entries))
	for _, e := range af.Entries {
		specs = append(specs, EntrySpec{
			Method:  e.Request.Method,
			URL:     e.Request.URL,
			Status:  e.Response.Status,
			Asserts: len(e.Response.Asserts),
		})
	}
	return specs, nil
}
