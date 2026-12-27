// Package icons holds the icons shared by the console and the customer portal.
package icons

import "html/template"

// SVG returns a small inline SVG. Paths are drawn for Cairn, 24×24 grid,
// stroke only, so they follow the text colour.
func SVG(name string) template.HTML {
	p, ok := paths[name]
	if !ok {
		return ""
	}
	return template.HTML(`<svg class="icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false">` + p + `</svg>`)
}

var paths = map[string]string{
	"dashboard": `<rect x="3" y="3" width="7" height="9" rx="1.5"/><rect x="14" y="3" width="7" height="5" rx="1.5"/><rect x="14" y="12" width="7" height="9" rx="1.5"/><rect x="3" y="16" width="7" height="5" rx="1.5"/>`,
	"users":     `<circle cx="9" cy="8" r="3.5"/><path d="M2.5 20c.8-3.6 3.4-5.5 6.5-5.5s5.7 1.9 6.5 5.5"/><path d="M16 4.8a3.3 3.3 0 0 1 0 6.4M18 14.6c1.9.7 3.1 2.5 3.5 5.4"/>`,
	"receipt":   `<path d="M6 3h12v18l-3-2-3 2-3-2-3 2z"/><path d="M9 8h6M9 12h6M9 16h3"/>`,
	"server":    `<rect x="3" y="4" width="18" height="7" rx="1.5"/><rect x="3" y="13" width="18" height="7" rx="1.5"/><path d="M7 7.5h.01M7 16.5h.01M11 7.5h6M11 16.5h6"/>`,
	"archive":   `<rect x="3" y="4" width="18" height="5" rx="1"/><path d="M5 9v10a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V9M10 13h4"/>`,
	"cpu":       `<rect x="6" y="6" width="12" height="12" rx="1.5"/><rect x="9.5" y="9.5" width="5" height="5"/><path d="M9 2v4M15 2v4M9 18v4M15 18v4M2 9h4M2 15h4M18 9h4M18 15h4"/>`,
	"globe":     `<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c2.5 2.6 3.8 5.6 3.8 9s-1.3 6.4-3.8 9c-2.5-2.6-3.8-5.6-3.8-9S9.5 5.6 12 3z"/>`,
	"alert":     `<path d="M12 3.5 21.5 20h-19z"/><path d="M12 10v4.5M12 17.5h.01"/>`,
	"chart":     `<path d="M3 3v18h18"/><path d="M7 15l4-4 3 3 6-7"/>`,
	"book":      `<path d="M4 5.5A2.5 2.5 0 0 1 6.5 3H20v15H6.5A2.5 2.5 0 0 0 4 20.5z"/><path d="M4 20.5A2.5 2.5 0 0 0 6.5 23H20v-5"/>`,
	"history":   `<path d="M3 12a9 9 0 1 0 2.6-6.4L3 8"/><path d="M3 3v5h5M12 7v5l3.5 2"/>`,
	"plug":      `<path d="M9 2v5M15 2v5M6 7h12v4a6 6 0 0 1-12 0z"/><path d="M12 17v5"/>`,
	"download":  `<path d="M12 3v12M7 10l5 5 5-5M4 20h16"/>`,
	"search":    `<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>`,
	"check":     `<path d="M4 12.5 9 17.5 20 6.5"/>`,
	"menu":      `<path d="M4 7h16M4 12h16M4 17h16"/>`,
	"x":         `<path d="M6 6l12 12M18 6 6 18"/>`,
	"clock":     `<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>`,
	"link":      `<path d="M10 14a4.5 4.5 0 0 0 6.4 0l3-3a4.5 4.5 0 0 0-6.4-6.4l-1 1"/><path d="M14 10a4.5 4.5 0 0 0-6.4 0l-3 3a4.5 4.5 0 0 0 6.4 6.4l1-1"/>`,
	"shield":    `<path d="M12 3 4.5 6v5.5c0 4.6 3.1 8 7.5 9.5 4.4-1.5 7.5-4.9 7.5-9.5V6z"/><path d="m8.5 12 2.5 2.5 4.5-5"/>`,
	"arrow":     `<path d="M5 12h14M13 6l6 6-6 6"/>`,
	"code":      `<path d="m8 7-5 5 5 5M16 7l5 5-5 5M13.5 4l-3 16"/>`,
	"chat":      `<path d="M4 5h16v11H9l-5 4z"/>`,
	"key":       `<circle cx="8" cy="15" r="4"/><path d="m11 12 9-9M17 6l3 3M14.5 8.5l2 2"/>`,
	"user":      `<circle cx="12" cy="8" r="4"/><path d="M4 21c.9-4.2 4-6.5 8-6.5s7.1 2.3 8 6.5"/>`,
	"logout":    `<path d="M15 4h3.5A1.5 1.5 0 0 1 20 5.5v13a1.5 1.5 0 0 1-1.5 1.5H15M10 16l-4-4 4-4M6 12h10"/>`,
	"megaphone": `<path d="M4 10v4a1 1 0 0 0 1 1h3l8 4.5v-15L8 9H5a1 1 0 0 0-1 1z"/><path d="M8 15v4.5h3V17M19.5 9.5a3.5 3.5 0 0 1 0 5"/>`,
	"pulse":     `<path d="M2.5 12h4.5l2.5-7 5 14 2.5-7h4.5"/>`,
	"refresh":   `<path d="M20 11a8 8 0 0 0-14.7-4.4L3 9M4 13a8 8 0 0 0 14.7 4.4L21 15"/><path d="M3 4v5h5M21 20v-5h-5"/>`,
	"sliders":   `<path d="M4 7h9M17 7h3M4 17h3M11 17h9"/><circle cx="15" cy="7" r="2"/><circle cx="9" cy="17" r="2"/>`,
	"up":        `<path d="M12 19V5M6 11l6-6 6 6"/>`,
	"down":      `<path d="M12 5v14M6 13l6 6 6-6"/>`,
	"plus":      `<path d="M12 5v14M5 12h14"/>`,
	"pause":     `<rect x="6" y="5" width="4" height="14" rx="1"/><rect x="14" y="5" width="4" height="14" rx="1"/>`,
	"play":      `<path d="M7 4.5v15l12-7.5z"/>`,
	"bulb":      `<path d="M9 18h6M10 21h4"/><path d="M8.5 14.5a6 6 0 1 1 7 0c-.6.5-1 1.2-1 2h-5c0-.8-.4-1.5-1-2z"/>`,
	"pin":       `<path d="M12 21.5c4.3-4.4 6.5-8 6.5-11a6.5 6.5 0 0 0-13 0c0 3 2.2 6.6 6.5 11z"/><circle cx="12" cy="10.5" r="2.3"/>`,
	"terminal":  `<rect x="3" y="4" width="18" height="16" rx="1.5"/><path d="m7 9 3 3-3 3M12.5 15H17"/>`,
	"phone":     `<rect x="6.5" y="2.5" width="11" height="19" rx="2.5"/><path d="M10.5 18.5h3"/>`,
	"lock":      `<rect x="4.5" y="10.5" width="15" height="10" rx="1.5"/><path d="M8 10.5V7a4 4 0 0 1 8 0v3.5"/>`,
	"trash":     `<path d="M4 6.5h16M9 6.5V4h6v2.5M6 6.5 7 20.5h10l1-14"/><path d="M10 10.5v6M14 10.5v6"/>`,
	"pencil":    `<path d="M4 20l1-4.5L16.5 4a1.8 1.8 0 0 1 2.5 0l1 1a1.8 1.8 0 0 1 0 2.5L8.5 19z"/><path d="m14.5 6 3.5 3.5"/>`,
	"eye":       `<path d="M2.5 12C4.6 7.8 8 5.5 12 5.5s7.4 2.3 9.5 6.5c-2.1 4.2-5.5 6.5-9.5 6.5S4.6 16.2 2.5 12z"/><circle cx="12" cy="12" r="3"/>`,
	"filter":    `<path d="M3.5 5h17l-6.5 8v6.5l-4-2V13z"/>`,
	"copy":      `<rect x="8.5" y="8.5" width="12" height="12" rx="1.5"/><path d="M15.5 8.5V5A1.5 1.5 0 0 0 14 3.5H5A1.5 1.5 0 0 0 3.5 5v9A1.5 1.5 0 0 0 5 15.5h3.5"/>`,
	"send":      `<path d="M21 3.5 3 10.5l7 3.5 3.5 7z"/><path d="M21 3.5 10 14"/>`,
	"login":     `<path d="M9 4H5.5A1.5 1.5 0 0 0 4 5.5v13A1.5 1.5 0 0 0 5.5 20H9M14 16l4-4-4-4M18 12H8"/>`,
	"left":      `<path d="M19 12H5M11 6l-6 6 6 6"/>`,
	"external":  `<path d="M14 4h6v6M20 4l-9 9M10 5H5.5A1.5 1.5 0 0 0 4 6.5v12A1.5 1.5 0 0 0 5.5 20h12a1.5 1.5 0 0 0 1.5-1.5V14"/>`,
	"calendar":  `<rect x="3.5" y="5" width="17" height="15.5" rx="1.5"/><path d="M3.5 10h17M8 3v4M16 3v4"/>`,
}
