package shell

import (
	"html"
	"strings"

	"github.com/a-h/templ"
)

// Icon renders an inline SVG icon from the embedded Lucide set (see icons).
// It is the single entry point for icons in templates:
//
//	@shell.Icon("play", false, "")
//	@shell.Icon("circle-check", true, "text-success")
//
// filled fills the icon's first shape with currentColor and draws the rest of
// it in the page background color (a solid "badge" look, e.g. a filled circle
// with a light check mark; see .icon-filled in components.css). extra holds
// additional classes: a size (icon-sm, icon-lg) or a color (text-muted,
// text-success, text-danger, text-warning). The default size is 1rem.
func Icon(name string, filled bool, extra string) templ.Component {
	return templ.Raw(IconHTML(name, filled, extra))
}

// IconHTML returns the markup of Icon as a string, for Go code that builds HTML
// fragments by hand (SSE events, fmt-based handlers). An unknown name renders
// an empty <svg data-icon-missing> so the gap is visible in the DOM; the shell
// tests check that every name used in templates exists.
func IconHTML(name string, filled bool, extra string) string {
	inner, ok := icons[name]
	cls := "icon"
	if filled {
		cls += " icon-filled"
	}
	if extra != "" {
		cls += " " + extra
	}
	var b strings.Builder
	b.WriteString(`<svg class="`)
	b.WriteString(html.EscapeString(cls))
	b.WriteString(`" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"`)
	b.WriteString(` fill="none" stroke="currentColor" stroke-width="2"`)
	b.WriteString(` stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"`)
	if !ok {
		b.WriteString(` data-icon-missing="`)
		b.WriteString(html.EscapeString(name))
		b.WriteString(`"`)
	}
	b.WriteString(`>`)
	b.WriteString(inner)
	b.WriteString(`</svg>`)
	return b.String()
}

// icons holds the inner markup of the icons the UI uses, copied from
// lucide-static v1.69.0 (https://lucide.dev, ISC license; check, chevron-down,
// chevron-right, code, download, external-link, lock, moon, plus, trash-2,
// upload and x derive from Feather, MIT). Only icons in use are embedded; to add one, copy the elements
// inside <svg> of icons/<name>.svg from the same package version (see
// internal/ui/assets/README.md).
//
// Former Material Symbols names → Lucide: unfold_less → chevrons-down-up,
// unfold_more → chevrons-up-down, science → flask-conical, play_arrow → play,
// add → plus, article → book-open, description → file-text, edit → pencil,
// playlist_add → list-plus, expand_more → chevron-down, http → globe,
// delete → trash-2, check_circle → circle-check, cancel → circle-x,
// dark_mode → moon, light_mode → sun.
var icons = map[string]string{
	"book-open": `<path d="M12 5v16"/><path d="M20.001 19A2 2 0 0022 17V5a2 2 0 ` +
		`00-1.999-2L16 3.002A5 5 0 0012 5a5 5 0 00-4-2H4a2 2 0 00-2 2v12a2 2 0 ` +
		`001.999 2H8a5 5 0 014 2 5 5 0 014-2z"/>`,
	"check":         `<path d="M20 6 9 17l-5-5"/>`,
	"chevron-down":  `<path d="m6 9 6 6 6-6"/>`,
	"chevron-right": `<path d="m9 18 6-6-6-6"/>`,
	"chevrons-down-up": `<path d="m7 20 5-5 5 5"/>` +
		`<path d="m7 4 5 5 5-5"/>`,
	"chevrons-up-down": `<path d="m7 15 5 5 5-5"/>` +
		`<path d="m7 9 5-5 5 5"/>`,
	"circle-dashed": `<path d="M10.1 2.182a10 10 0 0 1 3.8 0"/>` +
		`<path d="M13.9 21.818a10 10 0 0 1-3.8 0"/>` +
		`<path d="M17.609 3.721a10 10 0 0 1 2.69 2.7"/>` +
		`<path d="M2.182 13.9a10 10 0 0 1 0-3.8"/>` +
		`<path d="M20.279 17.609a10 10 0 0 1-2.7 2.69"/>` +
		`<path d="M21.818 10.1a10 10 0 0 1 0 3.8"/>` +
		`<path d="M3.721 6.391a10 10 0 0 1 2.7-2.69"/>` +
		`<path d="M6.391 20.279a10 10 0 0 1-2.69-2.7"/>`,
	"circle-check": `<circle cx="12" cy="12" r="10"/>` +
		`<path d="m16 9-5.5 5.5L8 12"/>`,
	"circle-x": `<circle cx="12" cy="12" r="10"/>` +
		`<path d="m15 9-6 6"/><path d="m9 9 6 6"/>`,
	"code": `<path d="m16 18 6-6-6-6"/><path d="m8 6-6 6 6 6"/>`,
	"download": `<path d="M12 15V3"/><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/>` +
		`<path d="m7 10 5 5 5-5"/>`,
	"drama": `<path d="M10 11h.01"/><path d="M14 6h.01"/><path d="M18 6h.01"/>` +
		`<path d="M6.5 13.1h.01"/><path d="M22 5c0 9-4 12-6 12s-6-3-6-12c0-2 2-3 6-3s6 1 6 3"/>` +
		`<path d="M17.4 9.9c-.8.8-2 .8-2.8 0"/>` +
		`<path d="M10.1 7.1C9 7.2 7.7 7.7 6 8.6c-3.5 2-4.7 3.9-3.7 5.6 4.5 7.8 9.5 8.4 ` +
		`11.2 7.4.9-.5 1.9-2.1 1.9-4.7"/><path d="M9.1 16.5c.3-1.1 1.4-1.7 2.4-1.4"/>`,
	"external-link": `<path d="M15 3h6v6"/><path d="M10 14 21 3"/>` +
		`<path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`,
	"file-text": `<path d="M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 ` +
		`1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z"/>` +
		`<path d="M14 2v5a1 1 0 0 0 1 1h5"/><path d="M10 9H8"/>` +
		`<path d="M16 13H8"/><path d="M16 17H8"/>`,
	"flask-conical": `<path d="M14 2v6a2 2 0 0 0 .245.96l5.51 10.08A2 2 0 0 1 ` +
		`18 22H6a2 2 0 0 1-1.755-2.96l5.51-10.08A2 2 0 0 0 10 8V2"/>` +
		`<path d="M6.453 15h11.094"/><path d="M8.5 2h7"/>`,
	"globe": `<circle cx="12" cy="12" r="10"/>` +
		`<path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/>` +
		`<path d="M2 12h20"/>`,
	"grip-vertical": `<circle cx="9" cy="12" r="1"/><circle cx="9" cy="5" r="1"/>` +
		`<circle cx="9" cy="19" r="1"/><circle cx="15" cy="12" r="1"/>` +
		`<circle cx="15" cy="5" r="1"/><circle cx="15" cy="19" r="1"/>`,
	"inbox": `<polyline points="22 12 16 12 14 15 10 15 8 12 2 12"/>` +
		`<path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 ` +
		`16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/>`,
	"list-plus": `<path d="M16 5H3"/><path d="M11 12H3"/><path d="M16 19H3"/>` +
		`<path d="M18 9v6"/><path d="M21 12h-6"/>`,
	"loader-circle": `<path d="M21 12a9 9 0 1 1-6.219-8.56"/>`,
	"lock": `<rect width="18" height="11" x="3" y="11" rx="2" ry="2"/>` +
		`<path d="M7 11V7a5 5 0 0 1 10 0v4"/>`,
	"lock-open": `<rect width="18" height="11" x="3" y="11" rx="2" ry="2"/>` +
		`<path d="M7 11V7a5 5 0 0 1 9.9-1"/>`,
	"moon": `<path d="M20.985 12.486a9 9 0 1 1-9.473-9.472c.405-.022.617.46.402.803` +
		`a6 6 0 0 0 8.268 8.268c.344-.215.825-.004.803.401"/>`,
	"pencil": `<path d="M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 ` +
		`0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z"/>` +
		`<path d="m15 5 4 4"/>`,
	"play": `<path d="M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 ` +
		`3.458l-12 7A2 2 0 0 1 5 19z"/>`,
	"plus": `<path d="M5 12h14"/><path d="M12 5v14"/>`,
	"refresh-cw": `<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/>` +
		`<path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/>` +
		`<path d="M8 16H3v5"/>`,
	"rotate-ccw": `<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/>` +
		`<path d="M3 3v5h5"/>`,
	"save": `<path d="M15.2 3a2 2 0 0 1 1.4.6l3.8 3.8a2 2 0 0 1 .6 1.4V19a2 2 0 0 ` +
		`1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z"/>` +
		`<path d="M17 21v-7a1 1 0 0 0-1-1H8a1 1 0 0 0-1 1v7"/>` +
		`<path d="M7 3v4a1 1 0 0 0 1 1h7"/>`,
	"settings": `<path d="M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 ` +
		`3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 ` +
		`0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 ` +
		`2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 ` +
		`0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915"/>` +
		`<circle cx="12" cy="12" r="3"/>`,
	"sun": `<circle cx="12" cy="12" r="4"/><path d="M12 2v2"/><path d="M12 20v2"/>` +
		`<path d="m4.93 4.93 1.41 1.41"/><path d="m17.66 17.66 1.41 1.41"/>` +
		`<path d="M2 12h2"/><path d="M20 12h2"/>` +
		`<path d="m6.34 17.66-1.41 1.41"/><path d="m19.07 4.93-1.41 1.41"/>`,
	"trash-2": `<path d="M10 11v6"/><path d="M14 11v6"/>` +
		`<path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/><path d="M3 6h18"/>` +
		`<path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/>`,
	"upload": `<path d="M12 3v12"/><path d="m17 8-5-5-5 5"/>` +
		`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/>`,
	"workflow": `<rect width="8" height="8" x="3" y="3" rx="2"/><path d="M7 11v4a2 2 0 0 0 2 2h4"/>` +
		`<rect width="8" height="8" x="13" y="13" rx="2"/>`,
	"x": `<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`,
}
