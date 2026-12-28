package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/webkit"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// ErrNotRunning: the extension cannot show anything now.
var ErrNotRunning = errors.New("cette extension ne tourne pas en ce moment")

// ErrNoAPI: it does not serve the API.
var ErrNoAPI = errors.New("cette extension n'a rien dans l'API")

const (
	maxBlocks = 50
	maxRows   = 500
	maxCols   = 12
	maxText   = webkit.MaxText
	maxCell   = 500
	maxCode   = 16 << 10

	maxLongRows = 2000 // of a table cut into pages
	maxSeries   = 4
	maxPoints   = 120
)

// Screen is what the console may offer for a running extension.
type Screen struct {
	ID, Name     string
	Menu, Widget string     // "" when it has none
	Pages        []PageDecl // more entries of the menu, and tabs
	Widgets      []WidgetDecl
	Needs        []string // console permissions an account must hold to see it
	Rights       []RightDecl
	Roles        map[string][]string // who holds each right, by name; administrators hold all
}

// Screens lists the pages and blocks of the running extensions, by id, with
// their names in a language.
func (s *Supervisor) Screens(lang string) []Screen {
	s.init()
	s.mu.Lock()
	ids := make([]string, 0, len(s.runners))
	for id := range s.runners {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	slices.Sort(ids)
	var out []Screen
	for _, id := range ids {
		ses := s.session(id)
		if ses == nil || ses.m.UI == nil {
			continue
		}
		m := ses.m.In(lang)
		sc := Screen{ID: id, Name: m.Name, Needs: ConsolePerms(ses.granted), Rights: m.Rights, Roles: s.rolesOf(id)}
		if ses.can(PermPage) {
			sc.Menu, sc.Pages = m.UI.Menu, m.UI.Pages
		}
		if ses.can(PermWidget) {
			sc.Widget, sc.Widgets = m.UI.Widget, m.UI.Widgets
		}
		if sc.Menu != "" || sc.Widget != "" || len(sc.Widgets) > 0 {
			out = append(out, sc)
		}
	}
	return out
}

func (s *Supervisor) rolesOf(id string) map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.roles[id]
}

// Page asks an extension to describe its page.
func (s *Supervisor) Page(ctx context.Context, id string, p protocol.PageParams) (*protocol.View, error) {
	return s.view(ctx, id, PermPage, protocol.MethodPage, p)
}

// Widget asks an extension to describe one of its blocks.
func (s *Supervisor) Widget(ctx context.Context, id string, p protocol.PageParams) (*protocol.View, error) {
	return s.view(ctx, id, PermWidget, protocol.MethodWidget, p)
}

// API asks an extension to answer a request of the API. The caller must
// hold ConsolePerms of what was granted: the console checks it first.
func (s *Supervisor) API(ctx context.Context, id string, p protocol.APIParams) (json.RawMessage, error) {
	ses := s.session(id)
	if ses == nil {
		return nil, ErrNotRunning
	}
	if !ses.can(PermAPI) {
		return nil, ErrNoAPI
	}
	c, cancel := context.WithTimeout(ctx, s.Timing.Call)
	defer cancel()
	var out json.RawMessage
	if err := ses.conn.call(c, protocol.MethodAPI, p, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Supervisor) view(ctx context.Context, id, perm, method string, p protocol.PageParams) (*protocol.View, error) {
	ses := s.session(id)
	if ses == nil {
		return nil, ErrNotRunning
	}
	if !ses.can(perm) {
		return nil, fmt.Errorf("permission %s absente", perm)
	}
	c, cancel := context.WithTimeout(ctx, s.Timing.Call)
	defer cancel()
	var v protocol.View
	if err := ses.conn.call(c, method, p, &v); err != nil {
		return nil, err
	}
	if err := checkView(&v); err != nil {
		return nil, err
	}
	if slices.ContainsFunc(v.Blocks, func(b protocol.Block) bool { return b.Type == "form" }) && (perm != PermPage || !ses.can(PermForm)) {
		return nil, fmt.Errorf("formulaire refusé : seulement dans une page, avec la permission %s", PermForm)
	}
	if err := ses.m.keepForms(&v, p.Rights); err != nil {
		return nil, err
	}
	return &v, nil
}

// checkLink keeps a link inside the pages of the extension.
func checkLink(p string) error {
	u, err := url.Parse(p)
	if err != nil || len(p) > 1000 || u.Scheme != "" || u.Host != "" || u.Opaque != "" || u.Fragment != "" || strings.HasPrefix(p, "/") ||
		strings.ContainsAny(p, "\\\"<>") || slices.Contains(strings.Split(u.Path, "/"), "..") {
		return fmt.Errorf("lien %q refusé : attendu un chemin relatif à la page", cut(p, 60))
	}
	return nil
}

// checkView is for the pages of the team.
func checkView(v *protocol.View) error {
	for _, b := range v.Blocks {
		if b.Type == protocol.BlockTransferRequest {
			return fmt.Errorf("bloc %q refusé : seulement dans l'espace client", b.Type)
		}
		if slices.ContainsFunc(b.Links, func(l protocol.Link) bool { return l.Portal != "" || l.Service != "" }) {
			return errors.New("lien refusé : les pages de l'espace client ne s'ouvrent que depuis l'espace client")
		}
	}
	return checkBlocks(v)
}

// checkPlace is for a link to a page of the customer portal.
func checkPlace(l protocol.Link) error {
	if l.Path != "" || !slices.Contains(protocol.PortalPlaces, l.Portal) || len(l.Service) > 100 || l.Service != "" && l.Portal != protocol.PlaceServices {
		return fmt.Errorf("lien vers la page %q de l'espace client refusé : page inconnue, path en trop, ou service ailleurs que dans services", cut(l.Portal, 40))
	}
	return nil
}

// checkBlocks keeps a page to a reasonable size and to known blocks. The
// console escapes every text: nothing here is HTML.
func checkBlocks(v *protocol.View) error {
	if len(v.Blocks) > maxBlocks {
		return fmt.Errorf("page de plus de %d blocs", maxBlocks)
	}
	v.Title = cut(v.Title, 120)
	tones := []string{"", "ok", "warn", "error", "info"}
	forms, tables, asks := map[string]bool{}, map[string]bool{}, false
	for i := range v.Blocks {
		b := &v.Blocks[i]
		if !slices.Contains(tones, b.Tone) {
			return fmt.Errorf("ton %q inconnu", cut(b.Tone, 40))
		}
		if b.Type != "code" { // half a file would be worse than none
			b.Text = cut(b.Text, maxText)
		}
		switch b.Type {
		case "code":
			if strings.TrimSpace(b.Text) == "" || len(b.Text) > maxCode {
				return fmt.Errorf("code : vide, ou de plus de %d Kio", maxCode>>10)
			}
			b.Title = cut(b.Title, 120)
		case "heading", "text", "notice", "section":
		case "stats":
			if len(b.Stats) > maxCols {
				return fmt.Errorf("plus de %d chiffres dans un bloc", maxCols)
			}
			for j := range b.Stats {
				if !slices.Contains(tones, b.Stats[j].Tone) {
					return fmt.Errorf("ton %q inconnu", cut(b.Stats[j].Tone, 40))
				}
				b.Stats[j].Label, b.Stats[j].Value = cut(b.Stats[j].Label, 80), cut(b.Stats[j].Value, 80)
			}
		case "table":
			rows := maxRows
			if o := b.Table; o != nil {
				if err := checkTable(o, len(b.Rows), tones); err != nil {
					return fmt.Errorf("tableau %q : %w", cut(o.Name, 40), err)
				}
				if tables[o.Name] {
					return fmt.Errorf("deux tableaux %q", o.Name)
				}
				tables[o.Name] = true
				if o.PageSize > 0 {
					rows = maxLongRows
				}
			}
			if len(b.Columns) == 0 || len(b.Columns) > maxCols || len(b.Rows) > rows {
				return fmt.Errorf("tableau : 1 à %d colonnes et %d lignes au plus", maxCols, rows)
			}
			for j := range b.Columns {
				b.Columns[j] = cut(b.Columns[j], 80)
			}
			for _, r := range b.Rows {
				if len(r) != len(b.Columns) {
					return errors.New("tableau : une ligne n'a pas autant de cases que de colonnes")
				}
				for j := range r {
					r[j] = cut(r[j], maxCell)
				}
			}
		case "list":
			if len(b.Items) > maxRows {
				return fmt.Errorf("liste de plus de %d lignes", maxRows)
			}
			for j := range b.Items {
				b.Items[j] = cut(b.Items[j], maxCell)
			}
		case "links", "tabs":
			if len(b.Links) > maxRows {
				return fmt.Errorf("plus de %d liens dans un bloc", maxRows)
			}
			for j := range b.Links {
				if err := checkLink(b.Links[j].Path); err != nil {
					return err
				}
				b.Links[j].Label = cut(b.Links[j].Label, maxCell)
			}
		case "form":
			if b.Form == nil || forms[b.Form.Name] {
				return errors.New("formulaire vide, ou deux du même nom")
			}
			if err := checkForm(b.Form); err != nil {
				return fmt.Errorf("formulaire %q : %w", cut(b.Form.Name, 40), err)
			}
			forms[b.Form.Name] = true
		case protocol.BlockTransferRequest:
			if asks || b.Service == "" || len(b.Service) > 100 {
				return fmt.Errorf("bloc %q : un seul par page, avec l'ID d'un service", b.Type)
			}
			asks = true
		case "chart":
			if b.Chart == nil {
				return errors.New("graphique vide")
			}
			if err := checkChart(b.Chart); err != nil {
				return fmt.Errorf("graphique %q : %w", cut(b.Chart.Title, 40), err)
			}
		case "progress":
			if b.Total <= 0 || b.Done < 0 || b.Done > b.Total {
				return errors.New("avancement : entre 0 et un total positif")
			}
		case "job":
			if b.Job == "" || len(b.Job) > 40 {
				return errors.New("travail sans identifiant valable")
			}
		default:
			return fmt.Errorf("bloc %q inconnu", cut(b.Type, 40))
		}
	}
	return nil
}

func checkTable(o *protocol.TableOptions, rows int, tones []string) error {
	switch {
	case !keyRE.MatchString(o.Name):
		return errors.New("nom invalide")
	case o.PageSize != 0 && (o.PageSize < 5 || o.PageSize > 100):
		return errors.New("page_size : entre 5 et 100")
	case len(o.Paths) != 0 && len(o.Paths) != rows:
		return errors.New("paths : un par ligne")
	case len(o.Tones) > 50:
		return errors.New("tones : 50 au plus")
	}
	for text, tone := range o.Tones {
		if tone == "" || !slices.Contains(tones, tone) {
			return fmt.Errorf("ton %q inconnu pour %q", cut(tone, 40), cut(text, 40))
		}
	}
	for _, p := range o.Paths {
		if err := checkLink(p); err != nil {
			return err
		}
	}
	return nil
}

func checkChart(c *protocol.Chart) error {
	if c.Title = cut(c.Title, 120); c.Title == "" {
		return errors.New("il manque son titre")
	}
	if c.Kind != protocol.ChartBars && c.Kind != protocol.ChartLines {
		return fmt.Errorf("genre %q inconnu", cut(c.Kind, 40))
	}
	if len(c.Series) == 0 || len(c.Series) > maxSeries || len(c.Labels) == 0 || len(c.Labels) > maxPoints {
		return fmt.Errorf("1 à %d séries et 1 à %d valeurs", maxSeries, maxPoints)
	}
	c.Unit = cut(c.Unit, 10)
	for i := range c.Labels {
		c.Labels[i] = cut(c.Labels[i], 40)
	}
	for i := range c.Series {
		x := &c.Series[i]
		x.Name = cut(x.Name, 60)
		if len(x.Values) != len(c.Labels) {
			return fmt.Errorf("la série %q n'a pas une valeur par étiquette", x.Name)
		}
		for _, v := range x.Values {
			if v != nil && math.Abs(*v) > 1e15 {
				return errors.New("valeur trop grande")
			}
		}
	}
	return nil
}

// Needs lists the console permissions a caller must hold to see what a
// running extension answers. False when it does not run.
func (s *Supervisor) Needs(id string) ([]string, bool) {
	ses := s.session(id)
	if ses == nil {
		return nil, false
	}
	return ConsolePerms(ses.granted), true
}
