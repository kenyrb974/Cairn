package web

// The console is written in French. Other languages are produced from the
// French templates themselves, so that the templates stay plain HTML and a
// page needs no change to be translated:
//
//   - at startup, each template's source is rewritten for the language:
//     every run of text between tags, every attribute value and every
//     string literal inside an action is looked up in the catalog;
//   - every output of a field ({{.Title}}, {{.}}, {{$r.Label}}) goes
//     through tr, which translates strings built in Go (titles, messages,
//     labels), with patterns for formatted ones ("Écriture n°%d inscrite").
//
// French is the source language: a string missing from a catalog stays in
// French. TestCatalogCoversTemplates lists what a template change leaves
// untranslated.

import (
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// Languages of the console; the first is the default and the source.
var languages = []string{"fr", "en"}

const langCookie = "cairn_lang"

// catalog translates French strings into one language.
type catalog struct {
	exact    map[string]string
	patterns []pattern
}

type pattern struct {
	re  *regexp.Regexp
	out string // fmt format, every verb %s
}

var catalogs = map[string]*catalog{}

func newCatalog(maps ...map[string]string) *catalog {
	c := &catalog{exact: map[string]string{}}
	for _, m := range maps {
		for k, v := range m {
			if !strings.Contains(k, "{{") && verbRe.MatchString(k) {
				c.patterns = append(c.patterns, compilePattern(k, v))
				continue
			}
			c.exact[k] = v
		}
	}
	// Longest first: "%s : %d ajoutée(s)…" before "%s : %s".
	slices.SortFunc(c.patterns, func(a, b pattern) int { return len(b.re.String()) - len(a.re.String()) })
	return c
}

var verbRe = regexp.MustCompile(`%(\[\d+\])?[sdv]`)

func compilePattern(key, out string) pattern {
	var b strings.Builder
	b.WriteString(`(?s)^`) // what a system answers may hold line breaks
	last := 0
	for _, loc := range verbRe.FindAllStringIndex(key, -1) {
		b.WriteString(regexp.QuoteMeta(strings.ReplaceAll(key[last:loc[0]], "%%", "%")))
		if strings.HasSuffix(key[loc[0]:loc[1]], "d") {
			b.WriteString(`(-?[0-9][0-9  ]*)`)
		} else {
			b.WriteString(`(.+?)`)
		}
		last = loc[1]
	}
	b.WriteString(regexp.QuoteMeta(strings.ReplaceAll(key[last:], "%%", "%")))
	b.WriteString(`$`)
	out = regexp.MustCompile(`%(\[\d+\])?[dv]`).ReplaceAllString(out, "%${1}s")
	return pattern{re: regexp.MustCompile(b.String()), out: out}
}

// text translates one string; unknown strings come back unchanged.
func (c *catalog) text(s string) string {
	if c == nil || s == "" {
		return s
	}
	if t, ok := c.exact[s]; ok {
		return t
	}
	// Keep the spaces around a known string: " Annuler " -> " Cancel ".
	if trimmed := strings.TrimSpace(s); trimmed != s && trimmed != "" {
		if t, ok := c.exact[trimmed]; ok {
			i := strings.Index(s, trimmed)
			return s[:i] + t + s[i+len(trimmed):]
		}
	}
	if !hasLetter(s) {
		return s
	}
	for _, p := range c.patterns {
		m := p.re.FindStringSubmatch(s)
		if m == nil {
			continue
		}
		args := make([]any, len(m)-1)
		for i, a := range m[1:] {
			args[i] = c.text(a) // "Réseau" inside "réservé au rôle « Réseau »"
		}
		return fmt.Sprintf(p.out, args...)
	}
	return s
}

// value translates what a template prints: strings, string slices and
// errors; anything else is returned as is (template.HTML stays HTML).
func (c *catalog) value(v any) any {
	switch x := v.(type) {
	case string:
		return c.text(x)
	case error:
		if x == nil {
			return x
		}
		return c.text(x.Error())
	case fmt.Stringer:
		return v
	}
	return v
}

func hasLetter(s string) bool {
	return strings.IndexFunc(s, unicode.IsLetter) >= 0
}

// --- template source rewriting ---------------------------------------------

var (
	fieldOutputRe = regexp.MustCompile(`^\{\{(-? *)((?:\.|\$)[A-Za-z0-9_.]*|index [^{}()|]+)( *-?)\}\}$`)
	stringLitRe   = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	langAttrRe    = regexp.MustCompile(`<html lang="fr">`)
	compareRe     = regexp.MustCompile(`\b(eq|ne)\b`)
)

// translatedTemplates keeps the rewritten templates: the layout and the shared
// parts are used by every page, and rewriting them is slow.
var translatedTemplates sync.Map // lang + "\x00" + French source -> string

func translatedTemplate(src, lang string) string {
	c := catalogs[lang]
	if c == nil {
		return src
	}
	key := lang + "\x00" + src
	if v, ok := translatedTemplates.Load(key); ok {
		return v.(string)
	}
	out := translateTemplate(src, c, lang)
	translatedTemplates.Store(key, out)
	return out
}

// translateTemplate rewrites a French template source for catalog c.
func translateTemplate(src string, c *catalog, lang string) string {
	src = langAttrRe.ReplaceAllString(src, `<html lang="`+lang+`">`)
	var out strings.Builder
	var run strings.Builder // text and actions between two tags
	flush := func() {
		out.WriteString(c.run(run.String()))
		run.Reset()
	}
	for i := 0; i < len(src); {
		switch {
		case strings.HasPrefix(src[i:], "{{"):
			end := actionEnd(src, i)
			run.WriteString(src[i:end])
			i = end
		case strings.HasPrefix(src[i:], "<!--"):
			flush()
			end := strings.Index(src[i:], "-->")
			if end < 0 {
				end = len(src) - i - 3
			}
			out.WriteString(src[i : i+end+3])
			i += end + 3
		case src[i] == '<' && i+1 < len(src) && (isASCIILetter(src[i+1]) || src[i+1] == '/' || src[i+1] == '!'):
			flush()
			end := tagEnd(src, i)
			out.WriteString(c.tag(src[i:end]))
			i = end
		default:
			run.WriteByte(src[i])
			i++
		}
	}
	flush()
	return out.String()
}

func isASCIILetter(b byte) bool { return b|0x20 >= 'a' && b|0x20 <= 'z' }

// actionEnd returns the index after the "}}" closing the action at i,
// skipping string literals.
func actionEnd(src string, i int) int {
	j := i + 2
	for j < len(src) {
		switch {
		case src[j] == '"' || src[j] == '`':
			q := src[j]
			j++
			for j < len(src) && src[j] != q {
				if src[j] == '\\' && q == '"' {
					j++
				}
				j++
			}
			j++
		case strings.HasPrefix(src[j:], "}}"):
			return j + 2
		default:
			j++
		}
	}
	return len(src)
}

// tagEnd returns the index after the ">" closing the tag at i, skipping
// quoted attribute values and actions.
func tagEnd(src string, i int) int {
	j := i + 1
	for j < len(src) {
		switch {
		case strings.HasPrefix(src[j:], "{{"):
			j = actionEnd(src, j)
		case src[j] == '"' || src[j] == '\'':
			q := src[j]
			j++
			for j < len(src) && src[j] != q {
				if strings.HasPrefix(src[j:], "{{") {
					j = actionEnd(src, j)
					continue
				}
				j++
			}
			j++
		case src[j] == '>':
			return j + 1
		default:
			j++
		}
	}
	return len(src)
}

// tag translates the quoted attribute values of one tag.
func (c *catalog) tag(t string) string {
	var out strings.Builder
	for i := 0; i < len(t); {
		switch {
		case strings.HasPrefix(t[i:], "{{"):
			end := actionEnd(t, i)
			out.WriteString(c.action(t[i:end]))
			i = end
		case t[i] == '"':
			j := i + 1
			for j < len(t) && t[j] != '"' {
				if strings.HasPrefix(t[j:], "{{") {
					j = actionEnd(t, j)
					continue
				}
				j++
			}
			out.WriteByte('"')
			out.WriteString(c.run(t[i+1 : min(j, len(t))]))
			if j < len(t) {
				out.WriteByte('"')
			}
			i = j + 1
		default:
			out.WriteByte(t[i])
			i++
		}
	}
	return out.String()
}

// run translates text mixed with actions: the whole run if the catalog
// knows it (sentences around a value), otherwise each text piece.
func (c *catalog) run(r string) string {
	if strings.TrimSpace(r) == "" {
		return r
	}
	if dumpHook != nil && c == dumpCatalog {
		dumpHook("run", r)
	}
	trimmed := strings.TrimSpace(r)
	lead := r[:strings.Index(r, trimmed)]
	trail := r[len(lead)+len(trimmed):]
	if t, ok := c.exact[trimmed]; ok && strings.Contains(trimmed, "{{") {
		return lead + c.actions(t) + trail
	}
	var out strings.Builder
	for i := 0; i < len(r); {
		if strings.HasPrefix(r[i:], "{{") {
			end := actionEnd(r, i)
			out.WriteString(c.action(r[i:end]))
			i = end
			continue
		}
		j := strings.Index(r[i:], "{{")
		if j < 0 {
			j = len(r) - i
		}
		if dumpHook != nil && c == dumpCatalog {
			dumpHook("piece", r[i:i+j])
		}
		out.WriteString(c.text(r[i : i+j]))
		i += j
	}
	return out.String()
}

// actions rewrites the actions of an already translated run.
func (c *catalog) actions(r string) string {
	var out strings.Builder
	for i := 0; i < len(r); {
		if strings.HasPrefix(r[i:], "{{") {
			end := actionEnd(r, i)
			out.WriteString(c.action(r[i:end]))
			i = end
			continue
		}
		out.WriteByte(r[i])
		i++
	}
	return out.String()
}

// action wraps field outputs with tr and translates string literals.
func (c *catalog) action(a string) string {
	if m := fieldOutputRe.FindStringSubmatch(a); m != nil {
		return "{{" + m[1] + "tr (" + m[2] + ")" + m[3] + "}}"
	}
	if compareRe.MatchString(a) {
		return a // {{if eq .State "Actif"}} compares with a value built in Go
	}
	return stringLitRe.ReplaceAllStringFunc(a, func(lit string) string {
		s := lit[1 : len(lit)-1]
		if dumpHook != nil && c == dumpCatalog {
			dumpHook("lit", s)
		}
		if strings.Contains(s, `\`) {
			return lit
		}
		if t, ok := c.exact[s]; ok {
			return fmt.Sprintf("%q", t)
		}
		return lit
	})
}

// --- choosing the language -------------------------------------------------

// langOf returns the language of a request: the cookie set by /langue,
// otherwise the server default.
func (s *Server) langOf(r *http.Request) string {
	if c, err := r.Cookie(langCookie); err == nil && slices.Contains(languages, c.Value) {
		return c.Value
	}
	return s.lang()
}

func (s *Server) lang() string {
	if slices.Contains(languages, s.Lang) {
		return s.Lang
	}
	return languages[0]
}

// setLang stores the chosen language in a cookie and goes back to the page.
// It changes nothing but the display, so a plain link is enough.
func (s *Server) setLang(w http.ResponseWriter, r *http.Request) {
	lang := r.PathValue("lang")
	if !slices.Contains(languages, lang) {
		s.notFound(w, r)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: langCookie, Value: lang, Path: "/", HttpOnly: true, Secure: s.secure(r),
		SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 3600})
	next := r.URL.Query().Get("next")
	if u, err := url.Parse(next); err != nil || next == "" || u.IsAbs() || u.Host != "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, `\`) {
		next = "/"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// translated wraps a template function returning a string so that its
// result goes through the catalog.
func translated(fn any, c *catalog) any {
	v := reflect.ValueOf(fn)
	t := v.Type()
	if t.Kind() != reflect.Func || t.NumOut() != 1 || t.Out(0).Kind() != reflect.String {
		panic(fmt.Sprintf("i18n: cannot translate the result of %s", t))
	}
	return reflect.MakeFunc(t, func(args []reflect.Value) []reflect.Value {
		var out []reflect.Value
		if t.IsVariadic() {
			out = v.CallSlice(args)
		} else {
			out = v.Call(args)
		}
		return []reflect.Value{reflect.ValueOf(c.text(out[0].String())).Convert(t.Out(0))}
	}).Interface()
}

var dumpHook func(kind, s string)
var dumpCatalog *catalog

// uncovered lists the text of a template that catalog c does not
// translate: runs and pieces with letters, attribute values included.
func uncovered(src string, c *catalog) []string {
	var out []string
	dumpCatalog = c
	dumpHook = func(kind, s string) {
		s = strings.TrimSpace(s)
		switch kind {
		case "run":
			if _, ok := c.exact[s]; ok || !strings.Contains(s, "{{") {
				return
			}
			out = append(out, "run\t"+s)
		case "piece":
			if !hasLetter(s) || c.text(s) != s {
				return
			}
			out = append(out, s)
		}
	}
	defer func() { dumpHook, dumpCatalog = nil, nil }()
	translateTemplate(src, c, "en")
	return out
}
