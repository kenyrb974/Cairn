package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Pages of extensions in the customer portal. The program that runs all
// the time may know every customer, so it never draws them. For each
// customer Cairn starts the program once more, with only their data and
// none of the permissions that would show it another's, saves the page and
// ends the process. The portal, apart, reads the saved page.

// PortalStore is what drawing these pages needs.
type PortalStore interface {
	PortalSettings(ctx context.Context) (tenant.Settings, error)
	OwnedCustomers(ctx context.Context, now time.Time) ([]string, error)
	SavePortalPage(ctx context.Context, p tenant.Page) error
	PortalPages(ctx context.Context, customer string) ([]tenant.Page, error)
	TakeEntry(ctx context.Context, actions bool, now time.Time) (tenant.Entry, error)
	EndEntry(ctx context.Context, e tenant.Entry) error
	ClientAccess(ctx context.Context, id string) (tenant.Access, error)
	AddPortalNotice(ctx context.Context, n tenant.Notice) (bool, error)
	PortalNotices(ctx context.Context, customer string) ([]tenant.Notice, error)
	PrunePortalNotices(ctx context.Context, keep []string) error
	InterruptEntries(ctx context.Context, actions bool, now time.Time) error
	PrunePortalPages(ctx context.Context, keep []string, before time.Time) error
	HostLinks(ctx context.Context) ([]store.HostLink, error)
}

const (
	portalKeep     = 24 * time.Hour // a page that could not be drawn again goes away
	maxPortalViews = 8 << 20        // of one customer: MongoDB keeps them together
	portalFailures = 3              // in a row: leave the other customers for later
)

var portalLangs = []string{"fr", "en"}

// portalPages remembers what was drawn. Only watchPortal uses it.
type portalPages struct {
	drawn  map[[2]string]drawnPage // by extension and customer
	paused map[string]drawnPage    // by extension
}

type drawnPage struct {
	key string // of the run and of the inventory
	at  time.Time
}

func (s *Supervisor) watchPortal(ctx context.Context) {
	s.pages = portalPages{drawn: map[[2]string]drawnPage{}, paused: map[string]drawnPage{}}
	t := time.NewTicker(s.Timing.Portal)
	defer t.Stop()
	for {
		s.guard("pages de l'espace client", func() {
			if err := s.drawPortal(ctx); err != nil && ctx.Err() == nil {
				s.Logf("pages de l'espace client : %v", err)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// portalLabel is the name of the page an extension may show to customers,
// "" when it may not.
func portalLabel(e store.Extension, lang string) string {
	if !e.Enabled || e.RevokedAt != nil || !slices.Contains(e.Granted, PermPortal) {
		return ""
	}
	m, err := ManifestOf(e, e.Version)
	if err != nil || m.UI == nil || !slices.Contains(m.Permissions, PermPortal) {
		return ""
	}
	return m.In(lang).UI.Portal
}

func (s *Supervisor) drawPortal(ctx context.Context) error {
	list, err := s.Store.Extensions(ctx)
	if err != nil {
		return err
	}
	var speaking []string // the others said nothing, or are gone
	for _, e := range list {
		if mayNotify(e) {
			speaking = append(speaking, e.ID)
		}
	}
	if err := s.Portal.PrunePortalNotices(ctx, speaking); err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(e store.Extension) bool { return portalLabel(e, "") == "" })
	var keep []string
	for _, e := range list {
		keep = append(keep, e.ID)
	}
	if err := s.Portal.PrunePortalPages(ctx, keep, s.Now().Add(-portalKeep)); err != nil {
		return err
	}
	if len(list) == 0 {
		s.stale.Clear()
		return nil
	}
	if set, err := s.Portal.PortalSettings(ctx); err != nil {
		return err
	} else if !set.Open {
		s.stale.Clear()
		clear(s.pages.drawn) // all of them once it opens again
		return nil
	}
	customers, err := s.Portal.OwnedCustomers(ctx, s.Now())
	if err != nil {
		return err
	}
	s.stale.Range(func(k, _ any) bool { // an extension may name anyone
		id := k.([2]string)
		if !slices.Contains(keep, id[0]) || !slices.Contains(customers, id[1]) {
			s.stale.Delete(k)
		}
		return true
	})
	inv, err := s.inventory(ctx)
	if err != nil {
		return err
	}
	links, err := s.Portal.HostLinks(ctx)
	if err != nil {
		return err
	}
	ix := tenant.NewIndex(inv, store.ManualHosts(links), nil)
	for _, e := range list {
		s.drawExtension(ctx, e, ix, customers, inv.CollectedAt)
	}
	return ctx.Err()
}

func (s *Supervisor) drawExtension(ctx context.Context, e store.Extension, ix *tenant.Index, customers []string, at time.Time) {
	ses := s.session(e.ID)
	if ses == nil || ses.r.key != runKey(e) {
		return // not running well: neither would its page
	}
	r, key := ses.r, runKey(e)+at.String()+strings.Join(e.Networks, " ")
	fresh := func(d drawnPage) bool { return d.key == key && s.Now().Sub(d.at) < s.Timing.PortalEvery }
	if fresh(s.pages.paused[e.ID]) {
		return
	}
	failed := 0
	for _, c := range customers {
		if ctx.Err() != nil || r.ended() {
			return
		}
		id := [2]string{e.ID, c}
		if _, changed := s.stale.LoadAndDelete(id); !changed && fresh(s.pages.drawn[id]) {
			continue
		}
		view, err := ix.View(tenant.Access{Customer: c, Rights: tenant.OwnerRights()}, s.Now())
		if errors.Is(err, tenant.ErrNoCustomer) {
			continue
		}
		if err == nil {
			err = s.drawPage(ctx, r, e, c, view)
		}
		if ctx.Err() != nil || errors.Is(err, errStopping) {
			return
		}
		s.pages.drawn[id] = drawnPage{key, s.Now()}
		if err == nil {
			failed = 0
			continue
		}
		r.log.add(s.Now(), "cairn", fmt.Sprintf("page de l'espace client non préparée pour %s : %v", c, err))
		if failed++; failed == portalFailures {
			r.log.add(s.Now(), "cairn", "pages de l'espace client : trop d'échecs, les autres clients attendront")
			s.pages.paused[e.ID] = drawnPage{key, s.Now()}
			return
		}
	}
}

// drawPage draws the page of one customer in a process of its own.
func (s *Supervisor) drawPage(ctx context.Context, r *runner, e store.Extension, customer string, view *tenant.View) error {
	release, err := s.reserve(ctx, e.ID, customer)
	if err != nil {
		return err
	}
	defer release()
	return s.forCustomer(ctx, r, e, customer, s.drawTime(e), func(c context.Context, ses *session) error {
		return s.drawViews(ctx, c, ses, e, customer, view)
	})
}

// drawTime: one answer for each page and language, and no more time than that.
func (s *Supervisor) drawTime(e store.Extension) time.Duration {
	n := 1
	if m, err := ManifestOf(e, e.Version); err == nil {
		n += len(portalPagesOf(m))
		if m.UI != nil && m.UI.PortalWidget != "" {
			n++
		}
	}
	return time.Duration(n*len(portalLangs)) * s.Timing.Call
}

func portalPagesOf(m *Manifest) []PortalPageDecl {
	if m.UI == nil {
		return nil
	}
	return m.UI.PortalPages
}

// forCustomer starts the program once more, for one customer only, and kills
// it after work.
func (s *Supervisor) forCustomer(ctx context.Context, r *runner, e store.Extension, customer string, limit time.Duration, work func(ctx context.Context, ses *session) error) error {
	ctx, leave, err := r.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	ses, end, err := r.launch(ctx, e, customer, false)
	if err != nil {
		return err
	}
	defer end()
	return ses.within(ctx, limit, func(c context.Context) error { return work(c, ses) })
}

// within stops work that takes too long or too much memory, for a process
// serve does not watch.
func (ses *session) within(ctx context.Context, limit time.Duration, work func(ctx context.Context) error) error {
	c, cancel := context.WithTimeoutCause(ctx, limit, errors.New("elle n'a pas répondu à temps"))
	defer cancel()
	c, tooBig := context.WithCancelCause(c)
	defer tooBig(nil)
	go func() {
		t := time.NewTicker(ses.r.s.Timing.Watch)
		defer t.Stop()
		for {
			select {
			case <-c.Done():
				return
			case <-t.C:
				if u, err := ses.proc.Usage(); err == nil && u.MemoryBytes > ses.m.MemoryBytes() {
					tooBig(errors.New("elle a dépassé sa limite de mémoire"))
				}
			}
		}
	}()
	err := work(c)
	if err != nil && c.Err() != nil {
		err = context.Cause(c)
	}
	return err
}

// checkPortalView refuses what has no sense in a page of the portal. A link
// leads to one of paths, "" being the main page.
func checkPortalView(v *protocol.View, forms, requests bool, paths []string) error {
	for _, b := range v.Blocks {
		switch {
		case b.Type == "job" || b.Table != nil && len(b.Table.Paths) > 0:
			return fmt.Errorf("bloc %q refusé : ni travail ni lien de tableau dans l'espace client", b.Type)
		case b.Type == "links" || b.Type == "tabs":
			for _, l := range b.Links {
				if l.Portal != "" || l.Service != "" {
					if b.Type == "tabs" {
						return errors.New("onglet refusé : il mène à une page de l'extension")
					}
					if err := checkPlace(l); err != nil {
						return err
					}
					continue
				}
				if !slices.Contains(paths, l.Path) {
					return fmt.Errorf("lien %q refusé : attendu \"\" ou une page de ui.portal_pages", cut(l.Path, 60))
				}
			}
		case b.Type == protocol.BlockTransferRequest && !requests:
			return fmt.Errorf("bloc %q refusé : seulement dans une page, avec la permission %s", b.Type, PermRequests)
		case b.Type == "form" && !forms:
			return fmt.Errorf("formulaire refusé : seulement dans une page, avec la permission %s", PermEntries)
		case b.Type == "form" && b.Form != nil && b.Form.Right != "":
			return errors.New("formulaire refusé : les droits de l'équipe ne valent pas pour un client")
		}
	}
	return checkBlocks(v)
}

// drawViews asks for the page in each language, then saves it. The answers
// have until c ends, saving until ctx does.
func (s *Supervisor) drawViews(ctx, c context.Context, ses *session, e store.Extension, customer string, view *tenant.View) error {
	about, err := s.customerOf(ctx, e, view, customer)
	if err != nil {
		return err
	}
	ses.view.Store(view)
	page := tenant.Page{Extension: e.ID, Customer: customer, Shared: ses.m.UI.PortalShared, Forms: ses.can(PermEntries), Label: portalLabel(e, ""), Labels: map[string]string{}}
	pages := portalPagesOf(ses.m)
	paths, size := portalPaths(ses.m), 0
	draw := func(path string, widget bool) (map[string]protocol.View, error) {
		views := map[string]protocol.View{}
		for _, lang := range portalLangs {
			var v protocol.View
			if err := ses.conn.call(c, protocol.MethodPortal, protocol.PortalParams{Path: path, Lang: lang, Customer: about, Widget: widget}, &v); err != nil {
				return nil, err
			}
			if err := checkPortalView(&v, ses.can(PermEntries) && !widget, ses.can(PermRequests) && !widget, paths); err != nil {
				return nil, err
			}
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			if size += len(raw); size > maxPortalViews {
				return nil, fmt.Errorf("ses pages dépassent %d Mio pour un client", maxPortalViews>>20)
			}
			views[lang] = v
		}
		return views, nil
	}
	if page.Views, err = draw("", false); err != nil {
		return err
	}
	for i, p := range pages {
		sub := tenant.SubPage{Path: p.Path, Under: p.Under, OwnerOnly: p.OwnerOnly, Label: p.Label, Labels: map[string]string{}}
		if sub.Views, err = draw(p.Path, false); err != nil {
			return fmt.Errorf("page %q : %w", p.Path, err)
		}
		for _, lang := range portalLangs {
			sub.Labels[lang] = portalPagesOf(ses.m.In(lang))[i].Label
		}
		page.More = append(page.More, sub)
	}
	if title := ses.m.UI.PortalWidget; title != "" {
		page.Home = &tenant.SubPage{Label: title, Labels: map[string]string{}}
		if page.Home.Views, err = draw("", true); err != nil {
			return fmt.Errorf("bloc de l'accueil : %w", err)
		}
		for _, lang := range portalLangs {
			page.Home.Labels[lang] = ses.m.In(lang).UI.PortalWidget
		}
	}
	for _, lang := range portalLangs {
		page.Labels[lang] = portalLabel(e, lang)
	}
	// It may have been stopped while it was drawing.
	now, err := s.Store.ExtensionByID(ctx, e.ID)
	if err != nil {
		return err
	}
	if portalLabel(now, "") == "" || runKey(now) != ses.r.key {
		return errors.New("elle vient d'être arrêtée ou changée")
	}
	page.At = s.Now().UTC().Truncate(time.Millisecond)
	return s.Portal.SavePortalPage(ctx, page)
}
