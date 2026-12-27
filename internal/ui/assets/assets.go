// Package assets embeds all UI static assets (vendored JS, CSS, favicon) so
// the stend ships as a single self-contained binary with no dependency on the
// filesystem layout or any CDN. Served under /assets (see core.Server). Fonts
// come from the system stacks and icons are inline SVG (shell.Icon), so there
// are no font files.
//
// This package lives under internal/ui/ next to the shared UI shell;
// mockserver and every other UI module share these assets.
package assets

import (
	"embed"
	"net/http"
)

// FS is the embedded asset filesystem, rooted at the assets directory.
//
//go:embed htmx.min.js hx-prompt.js hx-sse.js htmx-json-enc.js
//go:embed theme.js line-gutter.js
//go:embed hurl-editor.js hurl-nav.js hurl-steps.js
//go:embed mock-editor.js mermaid.min.js sortable.min.js scenario-dnd.js
//go:embed favicon.svg css/*.css
var FS embed.FS

// Handler returns an http.Handler that serves the embedded assets. Mount it so
// that requests are stripped of their route prefix before reaching it
// (e.g. behind http.StripPrefix("/assets/", Handler())). The browser has to
// revalidate them: embedded files have no time or ETag to cache them by, and a
// page after a new build of stend would otherwise run its old scripts.
func Handler() http.Handler {
	files := http.FileServerFS(FS)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}
