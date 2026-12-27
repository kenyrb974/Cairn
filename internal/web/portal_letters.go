package web

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The texts of the e-mails to customers. Each has Cairn's own words until the
// hoster, or their distribution, writes others.

const lettersPath = "/systeme/espace-client/emails"

func (s *Server) portalLetterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+lettersPath, s.space(store.PermUsers, s.lettersPage))
	mux.HandleFunc("GET "+lettersPath+"/{kind}/{lang}", s.space(store.PermUsers, s.letterPage))
	mux.HandleFunc("POST "+lettersPath+"/{kind}/{lang}", s.writer(store.PermUsers, s.letterSave))
}

type letterRow struct {
	tenant.LetterKind
	Langs []letterChoice
}

type letterChoice struct {
	Lang, URL string
	Subject   string
	Own       bool // written by the hoster
}

type lettersData struct {
	Rows []letterRow
	Mail bool
}

type letterData struct {
	Kind    tenant.LetterKind
	Lang    string
	Text    tenant.Letter
	Own     bool // a text of the console is saved
	Preview *tenant.Letter
	Error   string
}

func letterURL(kind, lang string) string { return lettersPath + "/" + kind + "/" + lang }

func (s *Server) lettersPage(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.portalStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	set, err := ts.PortalSettings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	set = set.With(s.Distribution.Portal())
	d := lettersData{Mail: set.Mail != nil}
	for _, k := range tenant.Letters {
		row := letterRow{LetterKind: k}
		for _, lang := range tenant.LetterLangs {
			text, own := set.LetterText(k.ID, lang)
			row.Langs = append(row.Langs, letterChoice{lang, letterURL(k.ID, lang), text.Subject, own})
		}
		d.Rows = append(d.Rows, row)
	}
	s.render(w, r, http.StatusOK, "portal_letters", view{Title: "Textes des e-mails aux clients", Nav: "portal", Crumbs: []crumb{{"Espace client", "/systeme/espace-client"}}, Data: d})
}

func (s *Server) letterPage(w http.ResponseWriter, r *http.Request) {
	s.showLetter(w, r, http.StatusOK, nil)
}

func (s *Server) showLetter(w http.ResponseWriter, r *http.Request, code int, change func(*letterData, string)) {
	k, ok := tenant.LetterOf(r.PathValue("kind"))
	lang := r.PathValue("lang")
	ts, open := s.portalStore()
	if !ok || !open || !slices.Contains(tenant.LetterLangs, lang) {
		s.notFound(w, r)
		return
	}
	set, err := ts.PortalSettings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := letterData{Kind: k, Lang: lang}
	_, d.Own = set.LetterText(k.ID, lang)
	d.Text, _ = set.With(s.Distribution.Portal()).LetterText(k.ID, lang)
	name := cmp.Or(set.Title, s.Brand.Current().Name, tenant.DefaultTitle)
	if change != nil {
		change(&d, name)
	} else {
		p := k.Example(d.Text, name)
		d.Preview = &p
	}
	s.render(w, r, code, "portal_letter", view{Title: k.Label, Nav: "portal",
		Crumbs: []crumb{{"Espace client", "/systeme/espace-client"}, {"Textes des e-mails aux clients", lettersPath}}, Data: d})
}

func (s *Server) letterSave(w http.ResponseWriter, r *http.Request) {
	c := tenant.CustomLetter{Kind: r.PathValue("kind"), Lang: r.PathValue("lang"), Subject: r.PostFormValue("subject"), Text: r.PostFormValue("text")}
	do := r.PostFormValue("do")
	if do != "reset" {
		if err := c.Check(); err != nil {
			s.showLetter(w, r, http.StatusUnprocessableEntity, func(d *letterData, _ string) {
				d.Text, d.Error = tenant.Letter{Subject: c.Subject, Text: c.Text}, err.Error()
			})
			return
		}
	}
	text := tenant.Letter{Subject: c.Subject, Text: c.Text}
	if do == "preview" {
		s.showLetter(w, r, http.StatusOK, func(d *letterData, name string) {
			p := d.Kind.Example(text, name)
			d.Text, d.Preview = text, &p
		})
		return
	}
	k, ok := tenant.LetterOf(c.Kind)
	ts, open := s.portalStore()
	if !ok || !open || !slices.Contains(tenant.LetterLangs, c.Lang) {
		s.notFound(w, r)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	set, err := ts.PortalSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A text that is already the starting one is not a choice: it keeps
	// following Cairn's or the distribution's.
	start, _ := tenant.Settings{}.With(s.Distribution.Portal()).LetterText(k.ID, c.Lang)
	done, detail := "Texte enregistré.", c.Kind+", "+c.Lang
	if do == "reset" || text == start {
		set, done, detail = set.WithLetter(k.ID, c.Lang, nil), "Texte de départ remis.", detail+", texte de départ"
	} else {
		set = set.WithLetter(k.ID, c.Lang, &text)
	}
	if err := s.audited(ctx, viewerOf(r).Name(), "portal.letter", "portal", detail, func() error { return ts.SavePortalSettings(ctx, set) }); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: done})
	http.Redirect(w, r, letterURL(url.PathEscape(c.Kind), url.PathEscape(c.Lang)), http.StatusSeeOther)
}
