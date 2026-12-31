package web

import (
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/store"
)

// offer is something the team may do about a request, chosen by Cairn from
// what this account is allowed to do. The model only picks among them, by
// key: it cannot name another action nor another object. Picking one starts
// nothing: its link opens the usual page, where a person confirms.
//
// Suspending is left out on purpose: whether a customer is cut off is a
// matter of billing, not of a guess about an outage.
type offer struct {
	Key         string // action-1
	Label, Name string
	URL         string
}

const maxOffers = 8

func (s *Server) offersFor(ix *index, refs []string, runbooks []runbookHint) []offer {
	var out []offer
	add := func(label, name, to string) {
		if len(out) < maxOffers && !slices.ContainsFunc(out, func(o offer) bool { return o.URL == to }) {
			out = append(out, offer{"action-" + strconv.Itoa(len(out)+1), label, name, to})
		}
	}
	write := ix.who.CanWrite(store.PermInfra)
	transfers := s.transferStore() != nil && s.Jobs != nil && s.Operator != nil
	for _, ref := range refs {
		if l, ok := ix.linkSvc[ref]; ok {
			ref = l.Server.String()
		}
		page := "/infra/serveurs/" + url.PathEscape(ref) + "/redemarrer"
		if vm, ok := ix.inv.VPS(ref); ok && write {
			add("Redémarrer le serveur", firstNonEmpty(vm.Name, vm.Ref.ID), page)
			continue
		}
		srv, ok := ix.servers[ref]
		if !ok {
			continue
		}
		name := firstNonEmpty(srv.Name, srv.Ref.ID)
		if write && !srv.Suspended && srv.Can("restart") {
			add("Redémarrer le serveur", name, page)
			if transfers && srv.Ref.System != "extension" {
				add("Copier le serveur sur un autre", name, transfersPath+"/nouveau?source="+url.QueryEscape(ref))
			}
		}
		if t, ok := automate.TriggerByID("server_memory"); ok && s.Automations != nil && s.Automations.Offered(t) && ix.who.CanWrite(store.PermAutomations) && ix.who.CanRead(t.Perm) {
			add("Être prévenu quand sa mémoire est pleine", name, hintURL("quand", t.ID, ref))
		}
	}
	for _, b := range runbooks {
		add("Suivre la procédure", b.Title, b.URL)
	}
	return out
}

// codesOf are the anomalies of some objects.
func (ix *index) codesOf(refs []string) map[string]bool {
	out := map[string]bool{}
	if !ix.who.CanRead(store.PermIssues) {
		return out
	}
	for _, ref := range refs {
		for _, f := range ix.findings[ref] {
			out[f.Code] = true
		}
	}
	return out
}

// pickedOffer is an offer the model chose, and why.
type pickedOffer struct {
	offer
	Why string
}

func (e *explain) picked() []pickedOffer {
	var out []pickedOffer
	for _, x := range e.Answer.Actions {
		i := slices.IndexFunc(e.offers, func(o offer) bool { return o.Key == strings.TrimSpace(x.Key) })
		if i >= 0 && !slices.ContainsFunc(out, func(p pickedOffer) bool { return p.Key == e.offers[i].Key }) {
			out = append(out, pickedOffer{e.offers[i], x.Why})
		}
	}
	return out
}
