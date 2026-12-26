package hurl

// DB reset via the querier, shared by the CLI (`stend suite`) and the runs of
// the UI. truncate strategies call /api/querier of the running stend directly (the
// same endpoint as `stend db truncate`), without going through make and curl.
// remigrate needs external orchestration (stack migrations) and is NOT done
// here; the caller decides: the CLI runs it, the UI does not start such a run
// (see QuerierResets).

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

var resetHTTPClient = &http.Client{Timeout: 30 * time.Second}

// ResetViaQuerier applies a truncate DB reset strategy by POSTing to stend's
// /api/querier at the base URL base. Returns (handled, err):
//
//	""/"none"               → (true, nil)  — no reset needed
//	"truncate:t1,t2"        → (true, err)  — TRUNCATE t1,t2 CASCADE
//	"truncate-restart:t1,…" → (true, err)  — + RESTART IDENTITY (resets sequences)
//	"remigrate" / other     → (false, nil) — needs external orchestration (make/docker)
//
// handled=false means "the querier can't do this reset"; the caller decides
// what to do.
func ResetViaQuerier(ctx context.Context, base, spec string) (bool, error) {
	switch {
	case spec == "" || spec == "none":
		return true, nil
	case strings.HasPrefix(spec, "truncate-restart:"):
		return true, truncateQuerier(ctx, base, strings.TrimPrefix(spec, "truncate-restart:"), true)
	case strings.HasPrefix(spec, "truncate:"):
		return true, truncateQuerier(ctx, base, strings.TrimPrefix(spec, "truncate:"), false)
	default:
		return false, nil
	}
}

// QuerierResets tells whether ResetViaQuerier does the reset spec.
func QuerierResets(spec string) bool {
	return spec == "" || spec == "none" ||
		strings.HasPrefix(spec, "truncate:") ||
		strings.HasPrefix(spec, "truncate-restart:")
}

// truncateQuerier sends POST /api/querier {operation:truncate, tables, restart_identity}.
func truncateQuerier(ctx context.Context, base, csv string, restart bool) error {
	tables := splitTrim(csv, ",")
	if len(tables) == 0 {
		return fmt.Errorf("truncate: no tables given (%q)", csv)
	}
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
	resp, err := resetHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("truncate %v via %s: %w — is the stack up?", tables, url, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("truncate %v: querier %d: %s", tables, resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return nil
}
