package web

import (
	"cmp"
	"fmt"
	"html/template"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/status"
)

func (s *Server) funcs() template.FuncMap {
	return template.FuncMap{
		"money":       func(c finance.Cents) string { return c.String() },
		"neg":         func(c finance.Cents) bool { return c < 0 },
		"date":        func(t time.Time) string { return s.fmtTime(t, "02/01/2006") },
		"datetime":    func(t time.Time) string { return s.fmtTime(t, "02/01/2006 15:04") },
		"day":         func(d finance.Date) string { return d.Format("02/01/2006") },
		"iso":         func(t time.Time) string { return t.UTC().Format(time.RFC3339) },
		"month":       monthLabel,
		"status":      statusLabel,
		"tone":        statusTone,
		"sev":         sevLabel,
		"sevTone":     sevTone,
		"system":      systemLabel,
		"kind":        kindLabel,
		"linkLabel":   linkLabel,
		"refURL":      refURL,
		"ips":         joinIPs,
		"pct":         pct,
		"rate":        rateLabel,
		"icon":        icon,
		"asset":       assetURL,
		"join":        strings.Join,
		"negate":      func(c finance.Cents) finance.Cents { return -c },
		"pathEsc":     url.PathEscape,
		"machineType": machineTypeLabel,
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
		"live":      func() bool { return s.Operator != nil },
		"has":       func(list []string, v string) bool { return slices.Contains(list, v) },
		"truncate":  truncate,
		"method":    methodLabel,
		"source":    sourceLabel,
		"vmStatus":  vmStatusLabel,
		"daysLabel": daysLabel,
		"lateLabel": func(days int) string { return daysLabel(-days) },
		"daysTone":  daysTone,
		"repeat":    repeatLabel,
		"dueURL":    dueURL,
		"size":      sizeLabel,
		"age":       ageLabel,
		// status page and notices
		"stateLabel":   func(st status.State) string { return stateLabels[st] },
		"stateTone":    func(st status.State) string { return stateTones[st] },
		"overallLabel": func(st status.State) string { return overallLabels[st] },
		"stageLabel":   func(st status.Stage) string { return stageLabels[st] },
		"noticeKind":   func(k status.Kind) string { return kindLabels[k] },
		"banners":      s.consoleBanners,
		"names":        func(list []string) string { return strings.Join(list, ", ") }, // written by operators: never translated
		// extensions: what they wrote is printed, never translated
		"extTone": func(t string) string {
			if t == "error" {
				return "bad"
			}
			return cmp.Or(t, "info")
		},
		"extLink": func(p string) template.URL { return template.URL(p) }, // checked by extension.checkLink
		// network
		"viaLabel":     func(v string) string { return viaLabels[v] },
		"powerLabel":   func(st string) string { return firstNonEmpty(powerLabels[st], st) },
		"hostMethod":   func(m string) string { return hostMethodLabels[m] },
		"problemLabel": func(p string) string { return hostProblemLabels[p] },
		"rule": func(code string) string {
			if t, ok := ruleTextFR[code]; ok {
				return t
			}
			return code
		},
		"dash": func(s string) string {
			if strings.TrimSpace(s) == "" {
				return "—"
			}
			return s
		},
		"plural": func(n int, one, many string) string {
			if n == 1 || n == -1 || n == 0 {
				return one
			}
			return many
		},
		"num": func(n int) string { return groupDigits(strconv.Itoa(n)) },
		"progress": func(p int) barData {
			if p >= 100 {
				return barData{Pct: 100, Tone: "ok"}
			}
			return barData{Pct: p, Tone: "accent"}
		},
	}
}

// funcsFor returns the template functions for one language: labels made
// in Go are translated, dates follow the language.
func (s *Server) funcsFor(lang string) template.FuncMap {
	m := s.funcs()
	c := catalogs[lang]
	m["lang"] = func() string { return lang }
	m["tr"] = func(v any) any { return v }
	if c == nil {
		return m
	}
	m["tr"] = c.value
	for _, name := range []string{"status", "sev", "system", "kind", "linkLabel", "rule", "method", "source", "vmStatus", "dash", "plural", "truncate", "age", "size", "stateLabel", "overallLabel", "stageLabel", "noticeKind", "daysLabel", "lateLabel", "repeat", "viaLabel", "powerLabel", "machineType", "hostMethod", "problemLabel"} {
		if fn, ok := m[name]; ok {
			m[name] = translated(fn, c)
		}
	}
	m["join"] = func(list []string, sep string) string {
		out := make([]string, len(list))
		for i, v := range list {
			out[i] = c.text(v)
		}
		return strings.Join(out, sep)
	}
	if lang == "en" {
		m["date"] = func(t time.Time) string { return s.fmtTime(t, "2006-01-02") }
		m["datetime"] = func(t time.Time) string { return s.fmtTime(t, "2006-01-02 15:04") }
		m["day"] = func(d finance.Date) string { return d.Format("2006-01-02") }
		m["month"] = func(t time.Time) string { return t.Format("Jan 2006") }
		m["rate"] = func(r float64) string { return strconv.FormatFloat(r, 'f', 1, 64) + " %" }
	}
	return m
}

func (s *Server) fmtTime(t time.Time, layout string) string {
	if t.IsZero() {
		return "—"
	}
	return t.In(s.Loc).Format(layout)
}

var monthsFR = []string{"", "janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."}

func monthLabel(t time.Time) string { return fmt.Sprintf("%s %d", monthsFR[t.Month()], t.Year()) }

func statusLabel(st core.ServiceStatus) string {
	switch st {
	case core.StatusActive:
		return "Actif"
	case core.StatusSuspended:
		return "Suspendu"
	case core.StatusExpired:
		return "Expiré"
	case core.StatusCancelled:
		return "Résilié"
	case core.StatusPending:
		return "En attente"
	}
	if st == "" {
		return "Inconnu"
	}
	return string(st)
}

func statusTone(st core.ServiceStatus) string {
	switch st {
	case core.StatusActive:
		return "ok"
	case core.StatusSuspended:
		return "warn"
	case core.StatusExpired, core.StatusCancelled:
		return "muted"
	case core.StatusPending:
		return "info"
	}
	return "muted"
}

func sevLabel(s drift.Severity) string {
	switch s {
	case drift.High:
		return "Critique"
	case drift.Medium:
		return "Moyenne"
	case drift.Low:
		return "Faible"
	case drift.Info:
		return "Info"
	}
	return string(s)
}

func sevTone(s drift.Severity) string {
	switch s {
	case drift.High:
		return "bad"
	case drift.Medium:
		return "warn"
	case drift.Low:
		return "info"
	}
	return "muted"
}

var systemNames = map[string]string{
	"clientxcms":          "ClientXCMS",
	"whmcs":               "WHMCS",
	"pterodactyl":         "Pterodactyl",
	"pelican":             "Pelican",
	"proxmox":             "Proxmox VE",
	"proxmox-backups":     "Proxmox VE (vzdump)",
	"pbs":                 "Proxmox Backup Server",
	"pterodactyl-backups": "Pterodactyl",
	"pelican-backups":     "Pelican",
	"s3":                  "S3",
	"gdrive":              "Google Drive",
	"dir":                 "Dossier",
	"cloudflare":          "Cloudflare",
	"plesk":               "Plesk",
	"cpanel":              "cPanel",
	"directadmin":         "DirectAdmin",
	"manual":              "Saisi à la main",
	"bank":                "Relevé bancaire",
	"bill":                "Échéance",
}

func systemLabel(s string) string {
	if n, ok := systemNames[s]; ok {
		return n
	}
	if s == "" {
		return "—"
	}
	return s
}

func kindLabel(k core.Kind) string {
	switch k {
	case core.KindBilling:
		return "Facturation"
	case core.KindPanel:
		return "Panel"
	case core.KindHypervisor:
		return "Hyperviseur"
	case core.KindNetwork:
		return "Réseau"
	case core.KindBackup:
		return "Sauvegardes"
	case core.KindManual:
		return "Saisie dans Cairn"
	}
	return string(k)
}

func linkLabel(method string) string {
	switch method {
	case core.LinkMapping:
		return "Correspondance manuelle"
	case core.LinkExternalID:
		return "external_id"
	case core.LinkServerHint:
		return "Extension de facturation"
	case core.LinkProbable:
		return "Probable (email + nom)"
	}
	return method
}

// refURL makes a SourceRef usable as one path segment.
func refURL(r core.SourceRef) string { return url.PathEscape(r.String()) }

func joinIPs(ips []netip.Addr) string {
	if len(ips) == 0 {
		return "—"
	}
	out := make([]string, len(ips))
	for i, ip := range ips {
		out[i] = ip.String()
	}
	return strings.Join(out, ", ")
}

func pct(part, total int) int {
	if total <= 0 {
		return 0
	}
	p := part * 100 / total
	if p > 100 {
		return 100
	}
	return p
}

func rateLabel(r float64) string {
	return strings.Replace(strconv.FormatFloat(r, 'f', 1, 64), ".", ",", 1) + " %"
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func groupDigits(s string) string {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteRune(' ')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

func humanDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "moins d'une minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d jours", int(d.Hours()/24))
}

// icon returns a small inline SVG. Paths are drawn for Cairn, 24×24 grid,
// stroke only, so they follow the text colour.
func icon(name string) template.HTML {
	p, ok := iconPaths[name]
	if !ok {
		return ""
	}
	return template.HTML(`<svg class="icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false">` + p + `</svg>`)
}

var iconPaths = map[string]string{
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
	"x":         `<path d="M6 6l12 12M18 6 6 18"/>`,
	"clock":     `<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>`,
	"link":      `<path d="M10 14a4.5 4.5 0 0 0 6.4 0l3-3a4.5 4.5 0 0 0-6.4-6.4l-1 1"/><path d="M14 10a4.5 4.5 0 0 0-6.4 0l-3 3a4.5 4.5 0 0 0 6.4 6.4l1-1"/>`,
	"shield":    `<path d="M12 3 4.5 6v5.5c0 4.6 3.1 8 7.5 9.5 4.4-1.5 7.5-4.9 7.5-9.5V6z"/><path d="m8.5 12 2.5 2.5 4.5-5"/>`,
	"arrow":     `<path d="M5 12h14M13 6l6 6-6 6"/>`,
	"code":      `<path d="m8 7-5 5 5 5M16 7l5 5-5 5M13.5 4l-3 16"/>`,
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
	"lock":      `<rect x="4.5" y="10.5" width="15" height="10" rx="1.5"/><path d="M8 10.5V7a4 4 0 0 1 8 0v3.5"/>`,
}

type barData struct {
	Pct  int
	Tone string
}

var methodNames = map[string]string{
	"card": "Carte", "cb": "Carte", "stripe": "Carte (Stripe)", "paypal": "PayPal",
	"transfer": "Virement", "bank_transfer": "Virement", "sepa": "Prélèvement SEPA",
	"cash": "Espèces", "cheque": "Chèque", "check": "Chèque", "balance": "Solde client",
}

func methodLabel(m string) string {
	if n, ok := methodNames[strings.ToLower(m)]; ok {
		return n
	}
	if m == "" {
		return "—"
	}
	return m
}

func vmStatusLabel(s string) string {
	switch s {
	case "running":
		return "En marche"
	case "stopped":
		return "Arrêtée"
	case "paused":
		return "En pause"
	case "suspended":
		return "Suspendue"
	}
	if s == "" {
		return "—"
	}
	return s
}
