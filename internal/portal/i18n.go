package portal

import (
	"cmp"
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/icons"
	"github.com/kenyrb974/cairn/internal/webkit"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// The portal is written in French; english.go gives the English of each
// text. TestEnglish fails when one is missing.

const langCookie = "cairn_lang" // the same as the console's

var languages = []string{"fr", "en"}

// msg is a text to translate when it is shown, with its values.
type msg struct {
	Text string
	Args []any             // strings and times
	Raw  bool              // written by someone: shown as it is
	By   map[string]string // the same, in every language
}

func m(text string, args ...any) msg { return msg{Text: text, Args: args} }

func raw(text string) msg { return msg{Text: text, Raw: true} }

func translate(lang, text string) string {
	if lang == "en" {
		if en, ok := english[text]; ok {
			return en
		}
	}
	return text
}

func (s *Server) say(lang string, x msg) string {
	if x.By != nil {
		return x.By[lang]
	}
	if x.Raw || x.Text == "" {
		return x.Text
	}
	text := translate(lang, x.Text)
	if len(x.Args) == 0 {
		return text
	}
	args := slices.Clone(x.Args)
	for i, a := range args {
		if t, ok := a.(time.Time); ok {
			args[i] = s.date(t)
		}
	}
	return fmt.Sprintf(text, args...)
}

// langOf: the choice made, else what the browser asks for, else the
// default of the portal.
func (s *Server) langOf(r *http.Request) string {
	if c, err := r.Cookie(langCookie); err == nil && slices.Contains(languages, c.Value) {
		return c.Value
	}
	for part := range strings.SplitSeq(r.Header.Get("Accept-Language"), ",") {
		tag, _, _ := strings.Cut(part, ";")
		tag, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(tag)), "-")
		if slices.Contains(languages, tag) {
			return tag
		}
	}
	if slices.Contains(languages, s.Lang) {
		return s.Lang
	}
	return "fr"
}

func (s *Server) setLang(w http.ResponseWriter, r *http.Request) {
	lang := r.PathValue("lang")
	if !slices.Contains(languages, lang) {
		http.NotFound(w, r)
		return
	}
	http.SetCookie(w, s.cookie(r, langCookie, lang, 365*24*time.Hour))
	http.Redirect(w, r, webkit.LocalPath(r.URL.Query().Get("next")), http.StatusSeeOther)
}

func (s *Server) date(t time.Time) string { return t.In(s.Loc).Format("02/01/2006") }

var (
	withMenu    = []string{"home", "services", "service", "statistics", "usage", "backups", "backup", "export", "protections", "notifications", "members", "member", "requests", "handovers", "handover", "account", "app", "security", "history", "incidents", "tickets", "twofactor", "extension", "error"}
	withoutMenu = []string{"login", "code", "forgot", "reset", "invite", "message", "noaccess"}
)

// parse prepares every page in every language.
func (s *Server) parse() error {
	s.pages = map[string]*template.Template{}
	for _, lang := range languages {
		funcs := s.funcs(lang)
		maps.Copy(funcs, s.Brand.Funcs())
		funcs["mark"] = s.Brand.Mark
		add := func(layout string, names []string) error {
			for _, name := range names {
				t, err := template.New(layout+".html").Funcs(funcs).ParseFS(templates, "templates/"+layout+".html", "templates/parts.html", "templates/"+name+".html")
				if err != nil {
					return err
				}
				s.pages[lang+"/"+name] = t
			}
			return nil
		}
		if err := add("layout", withMenu); err != nil {
			return err
		}
		if err := add("bare", withoutMenu); err != nil {
			return err
		}
	}
	return nil
}

var statusLabels = map[core.ServiceStatus]string{
	core.StatusActive: "Actif", core.StatusSuspended: "Suspendu", core.StatusExpired: "Expiré",
	core.StatusCancelled: "Résilié", core.StatusPending: "En attente",
}

var statusTones = map[core.ServiceStatus]string{
	core.StatusActive: "ok", core.StatusSuspended: "bad", core.StatusExpired: "bad", core.StatusPending: "warn",
}

func (s *Server) funcs(lang string) template.FuncMap {
	return template.FuncMap{
		"lang": func() string { return lang },
		"t": func(text string, args ...any) string {
			return s.say(lang, msg{Text: text, Args: args})
		},
		"say":  func(x msg) string { return s.say(lang, x) },
		"icon": icons.SVG,
		"date": func(t time.Time) string { return s.date(t) },
		"datetime": func(t time.Time) string {
			return t.In(s.Loc).Format("02/01/2006 15:04")
		},
		"iso":  func(t time.Time) string { return t.UTC().Format(time.RFC3339) },
		"size": func(n int64) string { return size(lang, n) },
		"status": func(st core.ServiceStatus) string {
			if l, ok := statusLabels[st]; ok {
				return translate(lang, l)
			}
			return string(st)
		},
		"tone": func(st core.ServiceStatus) string {
			if tone, ok := statusTones[st]; ok {
				return tone
			}
			return "muted"
		},
		"share": func(v *float64) string {
			if v == nil {
				return "—"
			}
			return fmt.Sprintf("%.0f %%", *v)
		},
		"count": func(v *float64) string {
			if v == nil {
				return "—"
			}
			return fmt.Sprintf("%.0f", *v)
		},
		"extChart":  webkit.Chart,
		"chartRows": webkit.ChartRows,
		"percent":   func(done, total int) int { return done * 100 / max(total, 1) },
		"cellTone": func(o *protocol.TableOptions, text string) string {
			if o == nil {
				return ""
			}
			return o.Tones[text]
		},
		"extTone": func(t string) string { // package extension has checked it
			if t == "error" {
				return "bad"
			}
			return cmp.Or(t, "info")
		},
		"section": func(key string) string { return translate(lang, sectionLabels[key]) },
		"mail":    func(s string) bool { return strings.Contains(s, "@") && !strings.Contains(s, "/") },
	}
}

func size(lang string, n int64) string {
	units := []string{"o", "Kio", "Mio", "Gio", "Tio"}
	if lang == "en" {
		units = []string{"B", "KiB", "MiB", "GiB", "TiB"}
	}
	v, i := float64(n), 0
	for v >= 1024 && i < len(units)-1 {
		v, i = v/1024, i+1
	}
	if i == 0 {
		return fmt.Sprintf("%d %s", n, units[0])
	}
	out := fmt.Sprintf("%.1f %s", v, units[i])
	if lang == "fr" {
		out = strings.Replace(out, ".", ",", 1)
	}
	return out
}
