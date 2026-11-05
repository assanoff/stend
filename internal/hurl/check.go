package hurl

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
)

// CheckContent runs `hurlfmt --check` on the content (via stdin).
// Returns (ok, diag): ok=true means the syntax is valid; otherwise diag holds
// hurlfmt's diagnostics (stderr). err is set only on startup problems (no
// hurlfmt binary).
func CheckContent(ctx context.Context, content string) (bool, string, error) {
	cmd := exec.CommandContext(ctx, "hurlfmt", "--check")
	cmd.Stdin = strings.NewReader(content)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return true, "", nil
	}
	if _, ok := errors.AsType[*exec.ExitError](err); ok {
		return false, strings.TrimSpace(stderr.String()), nil
	}
	return false, "", err
}

// FormatContent runs `hurlfmt` (canonical formatting) on the content via stdin.
// Returns (formatted, diag): on success formatted is the canonical .hurl;
// on a parse error formatted is empty and diag holds the diagnostics. err means
// the binary is missing.
func FormatContent(ctx context.Context, content string) (string, string, error) {
	cmd := exec.CommandContext(ctx, "hurlfmt")
	cmd.Stdin = strings.NewReader(content)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), "", nil
	}
	if _, ok := errors.AsType[*exec.ExitError](err); ok {
		return "", strings.TrimSpace(stderr.String()), nil
	}
	return "", "", err
}
