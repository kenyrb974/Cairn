package portal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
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

// extensionPages are those this visitor may open, without what they may not
// see or send, and only while the customer can be read. A failure hides them,
// not the portal: the MongoDB account may date from before they existed.
func (s *Server) extensionPages(ctx context.Context, v *visit) []tenant.Page {
	if v.view == nil {
		return nil
	}
	list, err := s.Store.PortalPages(ctx, v.access.Customer)
	if err != nil {
		s.Logf("portal: pages of extensions (are the rights of deploy/mongo-portal.js up to date?): %v", err)
	}
	var out []tenant.Page
	for _, p := range list {
		if p, ok := p.For(v.access.Rights); ok {
			out = append(out, v.reachable(p))
		}
	}
	return out
}

// reachable leaves out the links that would open nothing for this visitor,
// and the request they may not make.
func (v *visit) reachable(p tenant.Page) tenant.Page {
	views := func(in map[string]protocol.View) map[string]protocol.View {
		out := map[string]protocol.View{}
		for lang, view := range in {
			var blocks []protocol.Block
			for _, b := range view.Blocks {
				if _, ok := v.asks(b.Service); b.Type == protocol.BlockTransferRequest && !ok {
					continue
				}
				if len(b.Links) > 0 {
					b.Links = slices.DeleteFunc(slices.Clone(b.Links), func(l protocol.Link) bool { return v.linkURL(p, l) == "" })
					if len(b.Links) == 0 {
						continue
					}
				}
				blocks = append(blocks, b)
			}
			view.Blocks = blocks
			out[lang] = view
		}
		return out
	}
	p.Views, p.More = views(p.Views), slices.Clone(p.More)
	for i := range p.More {
		p.More[i].Views = views(p.More[i].Views)
	}
	if p.Home != nil {
		home := *p.Home
		home.Views = views(home.Views)
		p.Home = &home
	}
	return p
}

// linkURL is where a link of a page leads, "" when this visitor cannot open
// it. Cairn only saves the paths of the manifest and the places of the
// contract.
func (v *visit) linkURL(p tenant.Page, l protocol.Link) string {
	if l.Portal == "" {
		if _, ok := p.Open(l.Path); !ok {
			return ""
		}
		return pageURL(p.Extension, l.Path)
	}
	if l.Portal == protocol.PlaceAccount {
		return "/compte"
	}
	if !slices.Contains(protocol.PortalPlaces, l.Portal) {
		return ""
	}
	i := slices.IndexFunc(v.menu(), func(m menuItem) bool { return m.Key == l.Portal })
	if i < 0 {
		return ""
	}
	if l.Service == "" {
		return v.menu()[i].URL
	}
	if v.view == nil || l.Portal != protocol.PlaceServices {
		return ""
	}
	sv, ok := v.view.Service(l.Service)
	if !ok {
		return ""
	}
	return "/services/" + sv.ID
}

func pageURL(extension, path string) string {
	return strings.TrimSuffix("/pages/"+extension+"/"+path, "/")
}

const extensionNotice = "extension"

// extensionNotices are what extensions told this customer. A collaborator
// gets those of the pages they open.
func (s *Server) extensionNotices(ctx context.Context, v *visit) []notice {
	if v.view == nil || !v.access.Owner && !slices.ContainsFunc(v.access.Sections, func(k string) bool { _, ok := tenant.PageOf(k); return ok }) {
		return nil
	}
	list, err := s.Store.PortalNotices(ctx, v.access.Customer)
	if err != nil {
		s.Logf("portal: notices of extensions (are the rights of deploy/mongo-portal.js up to date?): %v", err)
	}
	if len(list) == 0 {
		return nil
	}
	pages := s.extensionPages(ctx, v)
	var out []notice
	for _, n := range list {
		if n.Service != "" {
			if _, ok := v.view.Service(n.Service); !ok {
				continue
			}
		}
		link := protocol.Link{}
		if n.Link != nil {
			link = *n.Link
		} else if n.Service != "" {
			link = protocol.Link{Portal: protocol.PlaceServices, Service: n.Service}
		}
		i := slices.IndexFunc(pages, func(p tenant.Page) bool { return p.Extension == n.Extension })
		o := notice{Key: "ext:" + n.ID, Kind: extensionNotice, Tone: n.Tone, Text: msg{By: n.Title}, Body: msg{By: n.Body}, At: n.At}
		if i >= 0 {
			o.URL = v.linkURL(pages[i], link)
		} else if link.Portal != "" {
			o.URL = v.linkURL(tenant.Page{}, link)
		}
		if !v.access.Owner && (i < 0 || o.URL == "") {
			continue
		}
		out = append(out, o)
	}
	return out
}

// offers reports whether a kind of notification makes sense for this visitor.
func (s *Server) offers(ctx context.Context, v *visit, kind string) bool {
	if kind != tenant.MailPages {
		return v.set.Offered(kind)
	}
	for _, a := range v.accesses {
		pages, err := s.Store.PortalPages(ctx, a.Customer)
		if err == nil && slices.ContainsFunc(pages, func(p tenant.Page) bool { _, ok := p.For(a.Rights); return ok }) {
			return true
		}
		if told, err := s.Store.PortalNotices(ctx, a.Customer); err == nil && a.Owner && len(told) > 0 {
			return true
		}
	}
	return false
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
	visit    *visit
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
	Import   *importForm       // drawn by Cairn, in the page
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
			d := extensionData{Page: p, visit: v, Block: true, View: view, Title: view.Title}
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
func (d extensionData) URL(path string) string { return pageURL(d.Extension, path) }

// Place is the address of a link to a page of the portal.
func (d extensionData) Place(l protocol.Link) string { return d.visit.linkURL(d.Page, l) }

func (s *Server) extensionPage(w http.ResponseWriter, r *http.Request, v *visit) {
	d := s.extensionData(r, v, r.PathValue("extension"), r.PathValue("path"))
	if id := r.URL.Query().Get("envoi"); d != nil && id != "" {
		// Theirs, or it does not exist.
		if e, err := s.Store.EntryByID(r.Context(), id); err == nil && e.Customer == v.access.Customer && e.Extension == d.Extension && e.Path == d.Path &&
			(v.access.Owner || e.Account == v.access.Account) {
			s.showEntry(d, e)
		}
	}
	s.showExtension(w, r, http.StatusOK, v, d)
}

// extensionData: nil when this customer has no such page.
func (s *Server) extensionData(r *http.Request, v *visit, id, path string) *extensionData {
	for _, p := range s.extensionPages(r.Context(), v) {
		if p.Extension != id {
			continue
		}
		entry, tabs := p.Tabs(path)
		p, ok := p.Open(path)
		if !ok {
			return nil
		}
		if view, ok := p.Views[s.langOf(r)]; ok {
			d := &extensionData{Page: p, visit: v, Path: path, View: webkit.CopyForms(view), Versions: map[string]string{}, Errors: map[string]msg{}}
			d.Entry = entry
			for _, t := range tabs {
				d.Tabs = append(d.Tabs, extensionTab{URL: d.URL(t.Path), Label: t.LabelIn(s.langOf(r)), Open: t.Path == path})
			}
			for _, b := range d.View.Blocks {
				if b.Form != nil {
					d.Versions[b.Form.Name] = formVersion(b.Form)
				}
				if b.Type == protocol.BlockTransferRequest {
					d.Import = s.pageImport(r, v, d, b.Service)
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
	if d.Import != nil {
		d.Import.CSRF = d.CSRF
	}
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
	d := s.extensionData(r, v, r.PathValue("extension"), r.PathValue("path"))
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
		Account: v.access.Account, Access: v.access.ID, State: tenant.EntryWaiting, CreatedAt: now, ExpiresAt: now.Add(tenant.EntryTTL)}
	err = s.audited(r, v.access.Account, "client.form", v.access.Customer, "extension "+strings.TrimSuffix(e.Extension+"/"+e.Path, "/")+", formulaire "+e.Form+in.by, func(ctx context.Context) error {
		s.record(r, v.set, tenant.Event{ID: e.ID, Customer: e.Customer, Account: v.access.Account, API: in.by != "", Kind: tenant.EventForm, About: d.Page.LabelIn(e.Lang), State: e.State})
		return s.Store.SendEntry(ctx, e)
	})
	if err != nil {
		s.Logf("portal: form of an extension: %v", err)
		return refuse(http.StatusServiceUnavailable, m(errEntries.Error()))
	}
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
