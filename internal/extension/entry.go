package extension

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/turn"
	"github.com/kenyrb974/cairn/internal/webkit"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// What the customers send with the forms of their pages. The portal cannot
// talk to an extension: it leaves an entry in the database. The console
// takes it, checks it again and gives it to a process that knows this
// customer only, like the one that draws the page.

const entriesAtOnce = 4

// The words the customer reads, translated by the portal.
const (
	entryFailed      = "Cet envoi n'a pas pu être traité. Vérifiez la page avant de recommencer."
	entryUnavailable = "Cette page n'est pas disponible pour le moment. Réessayez plus tard."
	entryChanged     = "Cette page a changé entre-temps. Relisez-la, puis recommencez."
)

func (s *Supervisor) watchEntries(ctx context.Context) {
	if err := s.Portal.InterruptEntries(ctx, false, s.Now()); err != nil && ctx.Err() == nil {
		s.Logf("envois des clients : %v", err)
	}
	var work sync.WaitGroup
	defer work.Wait()
	places := make(chan struct{}, entriesAtOnce)
	t := time.NewTicker(s.Timing.Entries)
	defer t.Stop()
	for quiet := false; ; {
		select {
		case <-ctx.Done():
			return
		case places <- struct{}{}:
		}
		e, err := s.Portal.TakeEntry(ctx, false, s.Now())
		if err == nil {
			quiet = false
			work.Go(func() {
				defer func() { <-places }()
				s.guard("envois des clients", func() { s.takeEntry(ctx, e) })
			})
			continue
		}
		<-places
		if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil && !quiet {
			s.Logf("envois des clients : %v", err) // once, until it works again
			quiet = true
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Supervisor) takeEntry(ctx context.Context, e tenant.Entry) {
	res, err := s.runEntry(ctx, e)
	e.State = tenant.EntryDone
	switch {
	case err != nil:
		e.State, e.Message = tenant.EntryFailed, entryFailed
		if errors.Is(err, errEntryUnavailable) {
			e.Message = entryUnavailable
		} else if errors.Is(err, errEntryChanged) {
			e.Message = entryChanged
		}
		s.note(e.Extension, "formulaire "+e.Form+" d'un client non traité : "+err.Error())
	default:
		e.Message, e.Tone, e.Errors, e.Written = res.Message, res.Tone, res.Errors, true
	}
	now := s.Now().UTC().Truncate(time.Millisecond)
	e.EndedAt = &now
	// Cairn may be stopping: the customer waits for the answer.
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.Portal.EndEntry(end, e); err != nil {
		s.Logf("envois des clients : %v", err)
	}
}

var (
	errEntryUnavailable = errors.New("l'extension ou l'espace client n'est pas disponible")
	errEntryChanged     = errors.New("la page a changé depuis")
)

// runEntry trusts nothing of the entry: the portal is exposed.
func (s *Supervisor) runEntry(ctx context.Context, e tenant.Entry) (*protocol.FormResult, error) {
	ext, err := s.Store.ExtensionByID(ctx, e.Extension)
	if err != nil {
		return nil, errEntryUnavailable
	}
	ses := s.session(e.Extension)
	if ses == nil || ses.r.key != runKey(ext) || portalLabel(ext, "") == "" || !ses.can(PermEntries) {
		return nil, errEntryUnavailable
	}
	if set, err := s.Portal.PortalSettings(ctx); err != nil || !set.Open {
		return nil, errors.Join(errEntryUnavailable, err)
	}
	if owned, err := s.Portal.OwnedCustomers(ctx, s.Now()); err != nil || !slices.Contains(owned, e.Customer) {
		return nil, errors.Join(errEntryUnavailable, err)
	}
	// The page this customer has, not the one the portal says.
	pages, err := s.Portal.PortalPages(ctx, e.Customer)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(pages, func(p tenant.Page) bool { return p.Extension == e.Extension })
	if i < 0 {
		return nil, errEntryChanged
	}
	rights, err := s.senderOf(ctx, e)
	if err != nil {
		return nil, err
	}
	theirs, _ := pages[i].For(rights) // without the forms they may not send
	page, ok := theirs.Open(e.Path)
	if !ok {
		return nil, errEntryChanged
	}
	v := webkit.CopyForms(page.Views[e.Lang])
	f := FormOf(&v, e.Form)
	if f == nil {
		return nil, errEntryChanged
	}
	values, problems := ReadForm(f, func(name string) string { return e.Values[name] })
	if len(problems) > 0 || !maps.Equal(values, e.Values) { // hidden fields included
		return nil, errEntryChanged
	}
	view, err := s.customerView(ctx, e.Customer)
	if err != nil {
		return nil, err
	}
	about, err := s.customerOf(ctx, ext, view, e.Customer)
	if err != nil {
		return nil, err
	}
	release, err := s.reserve(ctx, e.Extension, e.Customer)
	if err != nil {
		return nil, err
	}
	defer release()
	var res protocol.FormResult
	err = s.forCustomer(ctx, ses.r, ext, e.Customer, s.Timing.Call+s.drawTime(ext), func(c context.Context, one *session) error {
		one.view.Store(view)
		one.sender = rights
		one.acting.Store(true)
		first, cancel := context.WithTimeout(c, s.Timing.Call)
		defer cancel()
		if err := one.conn.call(first, protocol.MethodPortalForm, formParams(e, rights, about, values), &res); err != nil {
			return err
		}
		one.acting.Store(false)
		res.Path = nil // they stay on the page of the form
		if err := checkResult(f, &res); err != nil {
			return err
		}
		if len(res.Errors) > 0 {
			return nil
		}
		// The form is done, whatever happens to the page.
		if err := s.drawViews(ctx, c, one, ext, e.Customer, view); err != nil {
			s.note(e.Extension, "page d'un client non refaite après son envoi : "+err.Error())
			s.stale.Store([2]string{e.Extension, e.Customer}, true)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if m := receives(ext); len(res.Errors) == 0 && m != nil && wantsEvent(m, ext.Granted, protocol.EventPortalForm) {
		data, _ := json.Marshal(protocol.PortalFormEvent{Customer: e.Customer, Path: e.Path, Form: e.Form, Collaborator: !rights.Owner})
		ev := protocol.Event{ID: "entry-" + e.ID, Type: protocol.EventPortalForm, Time: s.Now().UTC(), SchemaVersion: 1, Data: data}
		if err := s.queue(ctx, []store.ExtensionEvent{s.envelope(e.Extension, ev, nil)}); err != nil {
			s.note(e.Extension, "événement portal.form perdu : "+err.Error())
		}
	}
	return &res, nil
}

// senderOf reads again what the person who sent a form may do now.
func (s *Supervisor) senderOf(ctx context.Context, e tenant.Entry) (tenant.Rights, error) {
	if e.Access == "" {
		return tenant.OwnerRights(), nil // a portal of before: owners only
	}
	a, err := s.Portal.ClientAccess(ctx, e.Access)
	if err != nil {
		return tenant.Rights{}, err
	}
	if ok, err := tenant.Valid(ctx, s.Portal, a, s.Now()); err != nil || !ok || a.Customer != e.Customer || a.Account != e.Account {
		return tenant.Rights{}, errors.Join(errors.New("cette personne n'a plus accès à ce client"), err)
	}
	return a.Rights, nil
}

func formParams(e tenant.Entry, rights tenant.Rights, about protocol.PortalCustomer, values map[string]string) protocol.PortalFormParams {
	p := protocol.PortalFormParams{Path: e.Path, Lang: e.Lang, Customer: about, Form: e.Form, Values: values}
	if !rights.Owner {
		p.Collaborator = true
		for _, x := range tenant.Sections {
			if rights.Can(x) {
				p.Sections = append(p.Sections, x)
			}
		}
	}
	return p
}

// reserve waits until nothing else draws or changes the page of a customer:
// two forms never meet, and the answer to one is never followed by a page
// drawn before it.
func (s *Supervisor) reserve(ctx context.Context, extension, customer string) (func(), error) {
	for {
		release, err := s.entries.Take(ctx, extension+"/"+customer)
		if !errors.Is(err, turn.ErrHeld) {
			return release, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// customerView is what a customer sees of the last inventory.
func (s *Supervisor) customerView(ctx context.Context, customer string) (*tenant.View, error) {
	inv, err := s.inventory(ctx)
	if err != nil {
		return nil, err
	}
	links, err := s.Portal.HostLinks(ctx)
	if err != nil {
		return nil, err
	}
	return tenant.NewIndex(inv, store.ManualHosts(links), nil).View(tenant.Access{Customer: customer, Rights: tenant.OwnerRights()}, s.Now())
}
