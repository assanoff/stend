package hurl

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
)

// CheckContent reports whether the content is valid hurl; diag holds hurlfmt's
// diagnostics (stderr) of one that is not. The formatting is not judged: a text
// that hurlfmt would write in another way is valid. err is set only on startup
// problems (no hurlfmt binary).
func CheckContent(ctx context.Context, content string) (ok bool, diag string, err error) {
	_, ok, diag, err = hurlfmt(ctx, content)
	return ok, diag, err
}

// FormatContent runs `hurlfmt` (canonical formatting) on the content via stdin.
// On success formatted is the canonical .hurl; on a parse error formatted is
// empty and diag holds the diagnostics. err means the binary is missing.
func FormatContent(ctx context.Context, content string) (formatted, diag string, err error) {
	formatted, _, diag, err = hurlfmt(ctx, content)
	return formatted, diag, err
}

// hurlfmt runs hurlfmt on content and returns its stdout. ok is
// false when hurlfmt refused the content: diag then says why, and out is
// empty. err is for a hurlfmt that could not run.
func hurlfmt(ctx context.Context, content string) (out string, ok bool, diag string, err error) {
	cmd := exec.CommandContext(ctx, "hurlfmt")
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
