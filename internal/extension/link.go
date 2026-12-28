package extension

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Links between servers. An extension names two servers and a port. Cairn
// checks who owns them, and tells the machine: see package netguard.

const (
	maxLinks           = 5000 // of an extension
	maxCustomerLinks   = 100  // of a customer, from one extension
	linkRate           = 5.0  // per second, for the main program
	linkBurst          = 200.0
	customerLinkRate   = 1.0
	customerLinksBurst = 50.0
)

// Linker keeps the links. States and reasons are those of the protocol; From
// and To are references of servers.
type Linker interface {
	Link(ctx context.Context, l store.NetLink) (protocol.ServerLink, error)
	Unlink(ctx context.Context, l store.NetLink) error
	Links(ctx context.Context, extension string) ([]protocol.ServerLink, error)
}

// MayLink reports whether the links of an extension hold. Turning it off
// keeps them, so that an update cuts no game; withdrawing it does not.
func MayLink(e store.Extension) bool {
	return e.RevokedAt == nil && slices.Contains(e.Granted, PermServerLink)
}

func dropLinks(ctx context.Context, st Store, id string) error {
	ns, ok := st.(store.NetguardStore)
	if !ok {
		return nil
	}
	list, err := ns.NetLinks(ctx)
	if err != nil {
		return err
	}
	for _, l := range list {
		if l.Extension != id {
			continue
		}
		if err := ns.DeleteNetLink(ctx, l.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

// linkNames gives the references of the servers a session may name, and the
// way back. Those of a customer are only named by their services.
type linkNames struct {
	ref  func(name string) string
	name func(ref string) string // "": not to be told
}

func (ses *session) linkNames(ctx context.Context) (linkNames, *protocol.Error) {
	if ses.r.s.Linker == nil {
		return linkNames{}, fail(protocol.CodeUnavailable, "links between servers are not available here")
	}
	inv, err := ses.r.s.inventory(ctx)
	if err != nil {
		return linkNames{}, ses.unavailable(err)
	}
	if ses.customer == "" {
		if !ses.can(PermInfra) {
			return linkNames{}, ses.forbidden(PermInfra)
		}
		return linkNames{
			ref: func(name string) string {
				if _, ok := serverIn(inv, name); ok {
					return name
				}
				return ""
			},
			name: func(ref string) string { return ref },
		}, nil
	}
	view := ses.view.Load()
	if view == nil {
		return linkNames{}, fail(protocol.CodeNotFound, "not in the inventory")
	}
	services := map[string]string{}
	for _, x := range view.Services {
		if ref := view.ServerOf(inv, x.ID); ref != "" {
			services[ref] = x.ID
		}
	}
	return linkNames{
		ref:  func(name string) string { return view.ServerOf(inv, name) },
		name: func(ref string) string { return services[ref] },
	}, nil
}

func (ses *session) link(ctx context.Context, p protocol.LinkParams) (any, *protocol.Error) {
	s, id := ses.r.s, ses.r.ext.ID
	if p.Protocol == "" {
		p.Protocol = "tcp"
	}
	if p.Port == 0 || p.Protocol != "tcp" && p.Protocol != "udp" {
		return nil, fail(protocol.CodeInvalidParams, "it needs a port, and tcp or udp")
	}
	names, bad := ses.linkNames(ctx)
	if bad != nil {
		return nil, bad
	}
	if ses.customer != "" && !ses.sender.Can(tenant.SecServices) {
		return nil, fail(protocol.CodeForbidden, "this collaborator may not see the services of the customer")
	}
	from, okFrom := parseRef(names.ref(p.From))
	to, okTo := parseRef(names.ref(p.To))
	if p.Remove && ses.customer == "" { // a server that is gone still has its links
		if !okFrom {
			from, okFrom = parseRef(p.From)
		}
		if !okTo {
			to, okTo = parseRef(p.To)
		}
	}
	if !okFrom || !okTo || from == to {
		return nil, fail(protocol.CodeNotFound, "from, to: two servers of the inventory")
	}
	rate, burst := linkRate, linkBurst
	if ses.customer != "" {
		rate, burst = customerLinkRate, customerLinksBurst
	}
	b, _ := s.linking.LoadOrStore([2]string{id, ses.customer}, newBucket(rate, burst))
	if !b.(*bucket).take(s.Now()) {
		return nil, fail(protocol.CodeRateLimited, "too many links at once: wait a few seconds")
	}
	l := store.NewNetLink(from, to, p.Port, p.Protocol, "extension:"+id, s.Now())
	l.Extension = id
	out := protocol.ServerLink{From: p.From, To: p.To, Port: p.Port, Protocol: p.Protocol, State: protocol.LinkClosed}
	if p.Remove {
		if err := s.Linker.Unlink(ctx, l); err != nil {
			return nil, ses.unavailable(err)
		}
		return out, nil
	}

	ses.r.asking.Lock() // counted one at a time
	defer ses.r.asking.Unlock()
	have, err := s.Linker.Links(ctx, id)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	theirs, known := 0, false
	for _, x := range have {
		if ses.customer != "" && (names.name(x.From) != "" || names.name(x.To) != "") {
			theirs++
		}
		known = known || x.From == from.String() && x.To == to.String() && x.Port == p.Port && x.Protocol == p.Protocol
	}
	if !known && (len(have) >= maxLinks || theirs >= maxCustomerLinks) {
		return nil, fail(protocol.CodeQuota, fmt.Sprintf("%d links for an extension, %d for a customer", maxLinks, maxCustomerLinks))
	}
	got, err := s.Linker.Link(ctx, l)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	out.State, out.Why = got.State, got.Why
	return out, nil
}

func (ses *session) links(ctx context.Context) (any, *protocol.Error) {
	names, bad := ses.linkNames(ctx)
	if bad != nil {
		return nil, bad
	}
	list, err := ses.r.s.Linker.Links(ctx, ses.r.ext.ID)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	out := protocol.ServerLinks{Links: []protocol.ServerLink{}}
	for _, l := range list {
		if l.From, l.To = names.name(l.From), names.name(l.To); l.From != "" && l.To != "" {
			out.Links = append(out.Links, l)
		}
	}
	return out, nil
}

func parseRef(s string) (core.SourceRef, bool) {
	p := strings.SplitN(s, ":", 3)
	if len(p) != 3 || p[0] == "" || p[1] == "" || p[2] == "" || len(s) > 300 {
		return core.SourceRef{}, false
	}
	return core.SourceRef{System: p[0], Instance: p[1], ID: p[2]}, true
}
