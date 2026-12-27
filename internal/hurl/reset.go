package hurl

// DB reset via the querier, shared by the CLI (`stend suite`) and the runs of
// the UI. truncate strategies call /api/querier of the running stend directly (the
// same endpoint as `stend db truncate`). remigrate runs commands of the project
// and is NOT done here; the caller decides: the CLI runs it, the UI does not
// start such a run (see QuerierResets).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// resetTimeout bounds a truncate through the querier.
const resetTimeout = 30 * time.Second

// The prefixes of the reset strategies the querier does.
const (
	truncatePrefix        = "truncate:"
	truncateRestartPrefix = "truncate-restart:"
)

// ResetViaQuerier applies a truncate DB reset strategy by POSTing to stend's
// /api/querier at the base URL base. Returns (handled, err):
//
//	""/"none"               → (true, nil)  — no reset needed
//	"truncate:t1,t2"        → (true, err)  — TRUNCATE t1,t2 CASCADE
//	"truncate-restart:t1,…" → (true, err)  — + RESTART IDENTITY (resets sequences)
//	"remigrate" / other     → (false, nil) — the caller runs commands of the project
//
// handled=false means "the querier can't do this reset"; the caller decides
// what to do.
func ResetViaQuerier(ctx context.Context, base, spec string) (bool, error) {
	if tables, ok := strings.CutPrefix(spec, truncateRestartPrefix); ok {
		return true, truncateQuerier(ctx, base, tables, true)
	}
	if tables, ok := strings.CutPrefix(spec, truncatePrefix); ok {
		return true, truncateQuerier(ctx, base, tables, false)
	}
	return QuerierResets(spec), nil
}

// QuerierResets tells whether ResetViaQuerier does the reset spec.
func QuerierResets(spec string) bool {
	return spec == "" || spec == "none" ||
		strings.HasPrefix(spec, truncatePrefix) ||
		strings.HasPrefix(spec, truncateRestartPrefix)
}

// truncateQuerier sends POST /api/querier {operation:truncate, tables, restart_identity}.
func truncateQuerier(ctx context.Context, base, csv string, restart bool) error {
	tables := splitTrim(csv)
	if len(tables) == 0 {
		return fmt.Errorf("truncate: no tables given (%q)", csv)
	}
	// Strings and a bool: there is nothing here that JSON cannot encode.
	body, _ := json.Marshal(map[string]any{
		"operation":        "truncate",
		"tables":           tables,
		"restart_identity": restart,
	})
	url := strings.TrimRight(base, "/") + "/api/querier"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: resetTimeout}
	resp, err := client.Do(req)
	if err != nil { // it names the URL
		if ctx.Err() != nil { // interrupted: stend may well be up
			return fmt.Errorf("truncate %v: request to stend: %w", tables, err)
		}
		return fmt.Errorf("truncate %v: request to stend, which may not be up "+
			"(start it or check its address): %w", tables, err)
	}
	defer func() { _ = resp.Body.Close() }()
	// The answer is only quoted in an error: what could be read of it will do.
	const maxAnswer = 1 << 20
	out, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("truncate %v: querier %d: %s", tables, resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return nil
}
