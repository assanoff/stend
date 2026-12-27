# UI assets (embedded)

Every file listed in the `//go:embed` directives of `assets.go` is compiled into the `stend`
binary and served under `/assets/` with `Cache-Control: no-cache`. Nothing is loaded from a CDN
or from disk at run time, so the UI works offline from any directory. There is no frontend build
step: the CSS and JS below are served as written.

Fonts come from the system stacks (`ui-sans-serif, system-ui, …` and `ui-monospace,
SFMono-Regular, …`, see `css/tokens.css`), so there are no font files. Icons are inline SVG
rendered by `shell.Icon` (`internal/ui/shell/icon.go`), so there is no icon font either.

## Third-party files

| File | Version | Source | License |
|---|---|---|---|
| `htmx.min.js` | 4.0.2 (`version="4.0.2"` inside the file) | `https://unpkg.com/htmx.org@4.0.2/dist/htmx.min.js` | 0BSD — Zero-Clause BSD (`LICENSE` in the npm package; `package.json` says `BSD-0-Clause`). The minified file carries no header. |
| `hx-prompt.js` | 4.0.2 (byte-identical to 4.0.1) | `https://unpkg.com/htmx.org@4.0.2/dist/ext/hx-prompt.js` (official htmx 4 extension; restores `hx-prompt`) | 0BSD (same package) |
| `hx-sse.js` | 4.0.2 | `https://unpkg.com/htmx.org@4.0.2/dist/ext/hx-sse.js` (official htmx 4 extension; `hx-sse:connect` streams, the live run progress of the Hurl navigation) | 0BSD (same package) |
| `mermaid.min.js` | 10.9.3 | `https://cdn.jsdelivr.net/npm/mermaid@10.9.3/dist/mermaid.min.js` (byte-identical, checked) | MIT (`package.json` of `mermaid@10.9.3`; it bundles other libraries, elkjs under EPL-2.0 among them: the list is in [NOTICE.md](../../../NOTICE.md)) |
| `sortable.min.js` | 1.15.2 (file header) | `https://cdn.jsdelivr.net/npm/sortablejs@1.15.2/Sortable.min.js` (byte-identical, checked) | MIT (file header) |
| Lucide icons, inlined in `internal/ui/shell/icon.go` | lucide-static 1.69.0 | `https://unpkg.com/lucide-static@1.69.0/icons/<name>.svg` — only the icons in use | ISC (`LICENSE` of `lucide-static@1.69.0`). `check`, `chevron-down`, `chevron-right`, `code`, `download`, `external-link`, `lock`, `moon`, `plus`, `trash-2`, `upload` and `x` derive from Feather: MIT, © Cole Bemis (same `LICENSE` file). |

## Files written in this repository

| File | Purpose |
|---|---|
| `css/tokens.css` | layer 1: design tokens — colors (shadcn/ui-style neutral palette, light and dark), status colors, type scale, spacing, radii, shadows |
| `css/base.css` | layer 2: element defaults — reset, typography, code, links, focus |
| `css/components.css` | layer 3: components — layout, navbar, page header, icons, buttons, forms, code editor, cards, tables, badges, tabs, alerts, code blocks, lists, modal, empty state, utilities |
| `css/pages.css` | layer 4: page styles — Hurl runner, markdown, scenario builder, querier, API docs, mock server (bar, sessions, history, mocks, editor, visualize) |
| `favicon.svg` | the stend mark (a dot in square brackets), follows the OS light/dark scheme |
| `htmx-json-enc.js` | htmx 4 extension (written here against `htmx.registerExtension`): sends the body as JSON for `hx-encoding="application/json"` |
| `theme.js` | light/dark theme, loaded first in `<head>` |
| `hurl-editor.js` | plain-text `.hurl` editor toolbar |
| `hurl-nav.js` | Hurl navigation: selection, run results, splitter, self-dismissing alerts |
| `hurl-steps.js` | per-step editing of a `.hurl` file |
| `line-gutter.js` | line numbers for textareas |
| `mock-editor.js` | add/remove rows in the mock editor tables (renumbers the rows) |
| `scenario-dnd.js` | drag-and-drop ordering of scenario steps (uses Sortable) |

## Notes

- Every page loads the same head assets (`shell.HeadAssets`: the four stylesheets, `theme.js`,
  htmx with its extensions, `mock-editor.js`), so a boosted navigation, which swaps
  only `<body>`, never lands on a page with missing styles or scripts.
- htmx 4 has no `hx-ext` attribute: an extension applies once its script is loaded. JSON bodies
  are opt-in per element with `hx-encoding="application/json"` (`htmx-json-enc.js`).
- Server-sent events go through `hx-sse.js` (see `internal/ui/sse`): a run view (Hurl runner,
  editor, steps, scenario builder) loads its stream with `hx-get` on load, the lines go to its
  log and the summary, report link and details come out of band; the Hurl navigation follows the
  live progress with `hx-sse:connect`. A run view put in with `innerHTML` needs `htmx.process`.
- `mermaid` stays on 10.x because the Visualize page calls `mermaid.init(...)`, which 11.x
  deprecates in favour of `mermaid.run`. It is loaded only on that page; the flow fragment waits
  for it, since a boosted visit loads the page's scripts asynchronously.
- `sortable.min.js` is loaded only by the scenario builder.
- When adding or replacing a file, add it to the `//go:embed` directives in `assets.go`, to the
  tables above and, when others wrote it, to [NOTICE.md](../../../NOTICE.md).

## Re-vendor

```sh
A=internal/ui/assets
curl -fsSL https://unpkg.com/htmx.org@4.0.2/dist/htmx.min.js -o $A/htmx.min.js
curl -fsSL https://unpkg.com/htmx.org@4.0.2/dist/ext/hx-prompt.js -o $A/hx-prompt.js
curl -fsSL https://unpkg.com/htmx.org@4.0.2/dist/ext/hx-sse.js -o $A/hx-sse.js
curl -fsSL https://cdn.jsdelivr.net/npm/mermaid@10.9.3/dist/mermaid.min.js -o $A/mermaid.min.js
curl -fsSL https://cdn.jsdelivr.net/npm/sortablejs@1.15.2/Sortable.min.js -o $A/sortable.min.js
```

Icons: to add one, fetch it from the same Lucide version and copy the elements inside `<svg>`
into the `icons` map of `internal/ui/shell/icon.go` under the Lucide name:

```sh
curl -fsSL https://unpkg.com/lucide-static@1.69.0/icons/<name>.svg
```

`go test ./internal/ui/shell` fails if a template or handler uses an icon name that is not in the
map.
