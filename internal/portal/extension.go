package portal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webkit"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Pages of extensions. The console had them drawn, one process for each
// customer, and saved them (tenant.Page): the portal only reads those of the
// customer of the current access, never runs an extension nor talks to one. A
// form is left in the database (tenant.Entry), where the console takes it.

// extensionPages: only an owner sees them, and only while the customer can be
// read. A failure hides them, not the portal: the MongoDB account may date
// from before they existed.
func (s *Server) extensionPages(ctx context.Context, v *visit) []tenant.Page {
	if !v.access.Owner || v.view == nil {
		return nil
	}
	list, err := s.Store.PortalPages(ctx, v.access.Customer)
	if err != nil {
		s.Logf("portal: pages of extensions (are the rights of deploy/mongo-portal.js up to date?): %v", err)
	}
	return list
}

func (s *Server) extensionMenu(ctx context.Context, v *visit, lang string) []menuItem {
	var out []menuItem
	for _, p := range s.extensionPages(ctx, v) {
		out = append(out, menuItem{Key: "ext:" + p.Extension, URL: "/pages/" + p.Extension, Icon: "plug", Label: p.LabelIn(lang), Literal: true})
		for _, m := range p.More {
			if m.Under != "" {
				continue
			}
			out = append(out, menuItem{Key: "ext:" + p.Extension + "/" + m.Path, URL: "/pages/" + p.Extension + "/" + m.Path, Icon: "plug", Label: m.LabelIn(lang), Literal: true, Sub: true})
		}
	}
	return out
}

const (
	entryPatience = 8 * time.Second // then the customer comes back later
	entryEvery    = 200 * time.Millisecond
)

type extensionData struct {
	tenant.Page
	CSRF     string
	Block    bool   // on the home page
	Title    string // of the block
	Entry    string // of the menu
	Tabs     []extensionTab
	Path     string // of the open page, "" for the main one
	View     protocol.View
	Versions map[string]string // by form, see formVersion
	Errors   map[string]msg    // by form and field: "order.size"
	Problem  msg               // nothing was sent
	Result   *flash            // of the form
	Pending  string            // entry with no answer yet
}

type extensionTab struct {
	URL, Label string
	Open       bool
}

// extensionBlocks are those of the home page.
func (s *Server) extensionBlocks(ctx context.Context, v *visit, lang string) []extensionData {
	var out []extensionData
	for _, p := range s.extensionPages(ctx, v) {
		if p.Home == nil {
			continue
		}
		if view, ok := p.Home.Views[lang]; ok && len(view.Blocks) > 0 {
			d := extensionData{Page: p, Block: true, View: view, Title: view.Title}
			if d.Title == "" {
				d.Title = p.Home.LabelIn(lang)
			}
			out = append(out, d)
		}
	}
	return out
}

// URL of a page of the same extension. Both parts were checked: Cairn only
// saves the paths of the manifest.
func (d extensionData) URL(path string) string {
	return strings.TrimSuffix("/pages/"+d.Extension+"/"+path, "/")
}

func (s *Server) extensionPage(w http.ResponseWriter, r *http.Request, v *visit) {
	d := s.extensionData(r, v, r.PathValue("path"))
	if id := r.URL.Query().Get("envoi"); d != nil && id != "" {
		// Theirs, or it does not exist.
		if e, err := s.Store.EntryByID(r.Context(), id); err == nil && e.Customer == v.access.Customer && e.Extension == d.Extension && e.Path == d.Path {
			s.showEntry(d, e)
		}
	}
	s.showExtension(w, r, http.StatusOK, v, d)
}

// extensionData: nil when this customer has no such page.
func (s *Server) extensionData(r *http.Request, v *visit, path string) *extensionData {
	for _, p := range s.extensionPages(r.Context(), v) {
		if p.Extension != r.PathValue("extension") {
			continue
		}
		entry, tabs := p.Tabs(path)
		p, ok := p.Open(path)
		if !ok {
			return nil
		}
		if view, ok := p.Views[s.langOf(r)]; ok {
			d := &extensionData{Page: p, Path: path, View: webkit.CopyForms(view), Versions: map[string]string{}, Errors: map[string]msg{}}
			d.Entry = entry
			for _, t := range tabs {
				d.Tabs = append(d.Tabs, extensionTab{URL: d.URL(t.Path), Label: t.LabelIn(s.langOf(r)), Open: t.Path == path})
			}
			for _, b := range d.View.Blocks {
				if b.Form != nil {
					d.Versions[b.Form.Name] = formVersion(b.Form)
				}
			}
			return d
		}
	}
	return nil
}

func (s *Server) showExtension(w http.ResponseWriter, r *http.Request, code int, v *visit, d *extensionData) {
	if d == nil {
		s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Page introuvable", Data: "Cette page n'existe pas, ou n'est plus proposée."})
		return
	}
	d.CSRF = v.sess.csrf
	title := d.View.Title
	if title == "" {
		title = d.LabelIn(s.langOf(r))
	}
	s.render(w, r, code, "extension", v, page{Title: title, Literal: true, Nav: strings.TrimSuffix("ext:"+d.Extension+"/"+d.Entry, "/"), Data: *d})
}

// showEntry puts the answer to a form in its page.
func (s *Server) showEntry(d *extensionData, e tenant.Entry) {
	if !e.Over(s.Now()) {
		d.Pending = e.ID
		return
	}
	d.Result = &flash{Tone: "bad", Text: m("Cet envoi n'a pas pu être traité. Vérifiez la page avant de recommencer.")}
	switch {
	case e.Written:
		d.Result.Text = raw(e.Message)
		if e.Tone != "error" && len(e.Errors) == 0 {
			d.Result.Tone = "ok"
			if e.Tone == "warn" {
				d.Result.Tone = "warn"
			}
			if e.Message == "" {
				d.Result.Text = m("C'est envoyé.")
			}
		} else if e.Message == "" {
			d.Result.Text = m("Corrigez les champs signalés, puis recommencez.")
		}
	case english[e.Message] != "":
		d.Result.Text = m(e.Message)
	}
	for name, text := range e.Errors {
		d.Errors[e.Form+"."+name] = raw(text)
	}
}

// inputProblems: the words of webkit.ReadForm, as the portal speaks.
var inputProblems = map[string]string{
	"Écris un nombre.":       "Écrivez un nombre.",
	"Écris une date.":        "Écrivez une date.",
	"Choisis dans la liste.": "Choisissez dans la liste.",
}

var errEntries = errors.New("Les envois ne sont pas disponibles pour le moment : contactez-nous")

func (s *Server) extensionSend(w http.ResponseWriter, r *http.Request, v *visit) {
	d := s.extensionData(r, v, r.PathValue("path"))
	if d == nil {
		s.showExtension(w, r, 0, v, nil)
		return
	}
	e, code := s.sendForm(r, v, d, sentForm{name: r.PostFormValue("formulaire"), version: r.PostFormValue("version"), agreed: r.PostFormValue("confirmation") == "oui",
		value: func(name string) string { return r.PostFormValue("champ." + name) }})
	if code != 0 {
		s.showExtension(w, r, code, v, d)
		return
	}
	if e = s.waitEntry(r.Context(), e); len(e.Errors) > 0 {
		// Shown again with what was typed: nothing was done.
		s.showEntry(d, e)
		s.showExtension(w, r, http.StatusUnprocessableEntity, v, d)
		return
	}
	s.redirect(w, r, v, d.URL(d.Path)+"?envoi="+url.QueryEscape(e.ID), nil)
}

type sentForm struct {
	name, version string
	agreed        bool
	value         func(field string) string
	by            string // for the audit
}

// sendForm leaves a form to the console. The status is 0 when it was left;
// otherwise d.Problem and d.Errors say why.
func (s *Server) sendForm(r *http.Request, v *visit, d *extensionData, in sentForm) (tenant.Entry, int) {
	refuse := func(code int, text msg) (tenant.Entry, int) {
		d.Problem = text
		return tenant.Entry{}, code
	}
	f := webkit.FormOf(&d.View, in.name)
	// What they agreed to is what they saw, hidden fields included.
	if f == nil || in.version != d.Versions[f.Name] {
		return refuse(http.StatusConflict, m("Cette page a changé entre-temps. Relisez-la, puis recommencez."))
	}
	values, problems := webkit.ReadForm(f, in.value)
	for name, text := range problems {
		if own := inputProblems[text]; own != "" {
			text = own
		}
		d.Errors[f.Name+"."+name] = m(text)
	}
	if f.Confirm != "" && !in.agreed {
		d.Errors[f.Name+"."] = m("Cochez la case pour donner votre accord")
	}
	if len(d.Errors) > 0 {
		return refuse(http.StatusUnprocessableEntity, m("Corrigez les champs signalés, puis recommencez."))
	}
	ctx, now := r.Context(), s.Now().UTC()
	open, err := s.Store.OpenEntries(ctx, v.access.Customer, now)
	switch {
	case err != nil:
		s.Logf("portal: form of an extension (are the rights of deploy/mongo-portal.js up to date?): %v", err)
		return refuse(http.StatusServiceUnavailable, m(errEntries.Error()))
	case open >= tenant.MaxEntriesOpen || !s.entries.Allow(v.access.Customer, now):
		return refuse(http.StatusTooManyRequests, m("Trop d'envois à la suite. Attendez un peu, puis recommencez."))
	}
	e := tenant.Entry{ID: tenant.NewID(), Extension: d.Extension, Customer: v.access.Customer, Path: d.Path, Form: f.Name, Lang: s.langOf(r), Values: values,
		State: tenant.EntryWaiting, CreatedAt: now, ExpiresAt: now.Add(tenant.EntryTTL)}
	err = s.audited(r, v.access.Account, "client.form", v.access.Customer, "extension "+strings.TrimSuffix(e.Extension+"/"+e.Path, "/")+", formulaire "+e.Form+in.by, func(ctx context.Context) error {
		return s.Store.SendEntry(ctx, e)
	})
	if err != nil {
		s.Logf("portal: form of an extension: %v", err)
		return refuse(http.StatusServiceUnavailable, m(errEntries.Error()))
	}
	s.record(r, v.set, tenant.Event{ID: e.ID, Customer: e.Customer, Account: v.access.Account, API: in.by != "", Kind: tenant.EventForm, About: d.Page.LabelIn(e.Lang), State: e.State})
	return e, 0
}

func (s *Server) waitEntry(ctx context.Context, e tenant.Entry) tenant.Entry {
	ctx, cancel := context.WithTimeout(ctx, s.patience)
	defer cancel()
	t := time.NewTicker(entryEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return e
		case <-t.C:
		}
		if now, err := s.Store.EntryByID(ctx, e.ID); err == nil {
			if e = now; e.Over(s.Now()) {
				return e
			}
		}
	}
}

// formVersion changes with what the form asks or would do.
func formVersion(f *protocol.Form) string {
	raw, _ := json.Marshal(f)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}
