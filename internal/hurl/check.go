package hurl

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
)

// CheckContent runs `hurlfmt --check` on the content (via stdin).
// Returns (ok, diag): ok=true means the syntax is valid and the text is as
// hurlfmt formats it; otherwise diag holds hurlfmt's diagnostics (stderr). err
// is set only on startup problems (no hurlfmt binary).
func CheckContent(ctx context.Context, content string) (bool, string, error) {
	_, ok, diag, err := hurlfmt(ctx, content, "--check")
	return ok, diag, err
}

// FormatContent runs `hurlfmt` (canonical formatting) on the content via stdin.
// Returns (formatted, diag): on success formatted is the canonical .hurl;
// on a parse error formatted is empty and diag holds the diagnostics. err means
// the binary is missing.
func FormatContent(ctx context.Context, content string) (string, string, error) {
	formatted, _, diag, err := hurlfmt(ctx, content)
	return formatted, diag, err
}

// hurlfmt runs hurlfmt with args on content and returns its stdout. ok is
// false when hurlfmt refused the content: diag then says why, and out is
// empty. err is for a hurlfmt that could not run.
func hurlfmt(ctx context.Context, content string, args ...string) (out string,
	ok bool, diag string, err error) {
	cmd := exec.CommandContext(ctx, "hurlfmt", args...)
	cmd.Stdin = strings.NewReader(content)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	ok, err = runResult(cmd.Run())
	switch {
	case err != nil:
		return "", false, "", err
	case !ok:
		return "", false, strings.TrimSpace(stderr.String()), nil
	}
	return stdout.String(), true, "", nil
}
