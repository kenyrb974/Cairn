package web

import (
	"cmp"
	"fmt"
	"html/template"
	"maps"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/icons"
	"github.com/kenyrb974/cairn/internal/sla"
	"github.com/kenyrb974/cairn/internal/status"
	static "github.com/kenyrb974/cairn/internal/web/assets"
	"github.com/kenyrb974/cairn/internal/webkit"
	"github.com/kenyrb974/cairn/sdk/protocol"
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
		"dayTime":     func(d time.Duration) string { return fmt.Sprintf("%02d:%02d", int(d.Hours()), int(d.Minutes())%60) },
		"ips":         joinIPs,
		"pct":         pct,
		"rate":        rateLabel,
		"rates":       ratesLabel,
		"missing":     missingLabel,
		"move":        moveLabel,
		"sizeGB":      func(f float64) string { return percentText(f) + " Go" },
		"icon":        icon,
		"asset":       static.URL,
		"appHead":     s.appHead,
		"join":        strings.Join,
		"negate":      func(c finance.Cents) finance.Cents { return -c },
		"pathEsc":     url.PathEscape,
		"machineType": machineTypeLabel,
		"celsius":     celsius,
		"watts":       func(v *float64) string { return wattsText(*v) },
		"fault":       faultLabel,
		"count": func(v *float64) string {
			if v == nil {
				return "—"
			}
			return countText(*v)
		},
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
		"explains":  s.canExplain,
		"stay":      stayLabel,
		"live":      func() bool { return s.Operator != nil },
		"transfers": func() bool { return s.transferStore() != nil && s.Jobs != nil && s.Operator != nil },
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
		"byteRate":  func(v *float64) string { return rateText(*v) },
		"age":       ageLabel,
		// status page and notices
		"stateLabel":   func(st status.State) string { return stateLabels[st] },
		"stateTone":    func(st status.State) string { return stateTones[st] },
		"overallLabel": func(st status.State) string { return overallLabels[st] },
		"overallIcon":  func(st status.State) string { return overallIcons[st] },
		"stageLabel":   func(st status.Stage) string { return stageLabels[st] },
		"noticeKind":   func(k status.Kind) string { return kindLabels[k] },
		"banners":      s.consoleBanners,
		// "chloe-smp : text of an anomaly": the name is printed, the text translated
		"lineName":    func(l string) string { return l[:lineText(l)] },
		"lineText":    func(l string) string { return l[lineText(l):] },
		"names":       func(list []string) string { return strings.Join(list, ", ") }, // written by operators: never translated
		"lasting":     lastingLabel,
		"verdict":     verdictLabel,
		"verdictTone": func(v sla.Verdict) string { return verdictTones[v] },
		"promised":    sla.Percent,
		"share":       func(v float64) string { return pctText(v) },
		// extensions: what they wrote is printed, never translated
		"extForm": func(d extensionScreenData, f *protocol.Form) extensionFormData {
			if f.Right == "" && !d.Acts { // a form with a right only shows to who holds it
				d.FormURL = ""
			}
			return extensionFormData{f, d.FormURL, d.CSRF, d.Errors}
		},
		"extTable":  func(d extensionScreenData, b protocol.Block) extTable { return arrangeTable(b, d.At) },
		"extChart":  webkit.Chart,
		"chartRows": webkit.ChartRows,
		"tabOpen":   tabOpen,
		"remaining": remainingLabel,
		"percent":   func(done, total int) int { return done * 100 / max(total, 1) },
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
	maps.Copy(m, s.Brand.Funcs())
	c := catalogs[lang]
	m["lang"] = func() string { return lang }
	m["tr"] = func(v any) any { return v }
	if c == nil {
		return m
	}
	m["tr"] = c.value
	for _, name := range []string{"status", "sev", "system", "kind", "linkLabel", "rule", "method", "source", "vmStatus", "dash", "plural", "truncate", "age", "size", "byteRate", "stateLabel", "lasting", "verdict", "overallLabel", "stageLabel", "noticeKind", "daysLabel", "lateLabel", "repeat", "viaLabel", "powerLabel", "machineType", "fault", "hostMethod", "problemLabel", "lineText", "stay", "missing", "rates", "sizeGB", "move"} {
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
	"paymenter":           "Paymenter",
	"fossbilling":         "FOSSBilling",
	"pterodactyl":         "Pterodactyl",
	"pelican":             "Pelican",
	"pufferpanel":         "PufferPanel",
	"proxmox":             "Proxmox VE",
	"proxmox-backups":     "Proxmox VE (vzdump)",
	"pbs":                 "Proxmox Backup Server",
	"pterodactyl-backups": "Pterodactyl",
	"pelican-backups":     "Pelican",
	"pufferpanel-backups": "PufferPanel",
	"s3":                  "S3",
	"gdrive":              "Google Drive",
	"dir":                 "Dossier",
	"discord":             "Discord",
	"cloudflare":          "Cloudflare",
	"ovh":                 "OVHcloud",
	"powerdns":            "PowerDNS",
	"loki":                "Loki",
	"prometheus":          "Prometheus",
	"redfish":             "Redfish",
	"ipmi":                "IPMI",
	"snmp":                "SNMP",
	"plesk":               "Plesk",
	"cpanel":              "cPanel",
	"directadmin":         "DirectAdmin",
	"manual":              "Saisi à la main",
	"bank":                "Relevé bancaire",
	"bill":                "Échéance",
	"extension":           "Extension",
	"agent":               "Agent",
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
	case core.KindSupport:
		return "Support"
	case core.KindLogs:
		return "Logs"
	case core.KindMetrics:
		return "Mesures"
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
	case core.LinkExtension:
		return "Donné par une extension"
	case core.LinkProbable:
		return "Probable (email + nom)"
	}
	return method
}

// refURL makes a SourceRef usable as one path segment.
func celsius(v any) string {
	switch v := v.(type) {
	case float64:
		return celsiusText(v)
	case *float64:
		return celsiusText(*v)
	}
	return "—"
}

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

func icon(name string) template.HTML { return icons.SVG(name) }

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
