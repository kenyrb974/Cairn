package core

import (
	"slices"
	"time"
)

// What a person typed in the console, for what no connected system knows:
// a customer without a billing system, a VPS rented elsewhere, a service
// sold by hand. It is kept apart: its references always start with
// "manual:", its source has a kind of its own, so no rule and no automatic
// action takes it for what a billing system or a panel said.
const KindManual Kind = "manual"

const (
	ManualSystem = "manual"
	ManualSource = "saisie" // instance name; no other source may take it
)

// ManualRef is the reference of an entry.
func ManualRef(id string) SourceRef { return SourceRef{ManualSystem, ManualSource, id} }

// Manual reports whether the object was typed in the console.
func (r SourceRef) Manual() bool { return r.System == ManualSystem }

// Machine is what is only known of a machine typed in the console.
type Machine struct {
	Type        string    `json:"type"` // vps, dedicated, web, other
	Provider    string    `json:"provider,omitempty"`
	CustomerRef string    `json:"customer_ref,omitempty"` // it serves this customer only
	Renewal     time.Time `json:"renewal"`                // zero: unknown
	Backups     string    `json:"backups,omitempty"`      // where they are, as told: Cairn does not check
	Note        string    `json:"note,omitempty"`
}

// Manual holds every entry. Empty does not count the addresses nor
// the use of the servers: they describe what the systems show, they add
// nothing to it.
type Manual struct {
	Customers []Customer
	Services  []Service
	Nodes     []Node
	Ranges    []IPRange
	Reserved  []IPReservation
	// VPS are the services of Services that are a whole VM, among others.
	VPS Mapping
	// Own are the servers nobody pays for, by reference.
	Own map[string]OwnUse
}

func (m Manual) Empty() bool { return len(m.Customers)+len(m.Services)+len(m.Nodes) == 0 }

// WithManual returns the inventory with these entries, in place of those it
// may already hold. inv is not changed. A service goes on the server or
// the machine it names; a server already linked by a system keeps its link,
// so that an entry never takes a server away from the billing system.
func WithManual(inv *Inventory, m Manual) *Inventory {
	out := withManual(inv, m)
	if inv.Kept != nil {
		known := *inv
		known.known = nil
		out.known = withManual(known.Known(), m)
	}
	return out
}

func withManual(inv *Inventory, m Manual) *Inventory {
	out := *inv
	out.Sources = without(inv.Sources, func(s SourceInfo) bool { return s.Kind == KindManual })
	out.Customers = without(inv.Customers, func(c Customer) bool { return c.Ref.Manual() })
	out.Services = without(inv.Services, func(s Service) bool { return s.Ref.Manual() })
	out.Nodes = without(inv.Nodes, func(n Node) bool { return n.Ref.Manual() })
	out.Links = without(inv.Links, func(l Link) bool { return l.Service.Manual() })
	out.VMLinks = without(inv.VMLinks, func(l Link) bool { return l.Service.Manual() })
	out.Ranges, out.Reserved = m.Ranges, m.Reserved
	if len(m.Own) > 0 || slices.ContainsFunc(inv.Servers, func(s Server) bool { return s.Own != nil }) {
		out.Servers = slices.Clone(inv.Servers)
		for i := range out.Servers {
			s := &out.Servers[i]
			if s.Own = nil; len(m.Own) > 0 {
				if o, ok := m.Own[s.Ref.String()]; ok {
					s.Own = &o
				}
			}
		}
	}
	if m.Empty() {
		return &out
	}
	out.Sources = append(out.Sources, SourceInfo{Name: ManualSource, System: ManualSystem, Kind: KindManual, OK: true})
	out.Customers = append(out.Customers, m.Customers...)
	out.Nodes = append(out.Nodes, m.Nodes...)

	emails := map[string]string{}
	for _, c := range out.Customers {
		emails[c.Ref.String()] = c.Email
	}
	servers := map[string]SourceRef{}
	for _, s := range out.Servers {
		servers[s.Ref.String()] = s.Ref
	}
	typed := map[string]bool{}
	for _, s := range m.Services {
		typed[s.HostRef] = true
	}
	// What a person typed wins over what an extension says.
	out.Links = slices.DeleteFunc(out.Links, func(l Link) bool { return l.Method == LinkExtension && typed[l.Server.String()] })
	for _, l := range out.Links {
		delete(servers, l.Server.String())
	}
	for _, s := range m.Services {
		s.CustomerEmail = emails[s.CustomerRef]
		out.Services = append(out.Services, s)
		if srv, ok := servers[s.HostRef]; ok {
			out.Links = append(out.Links, Link{Service: s.Ref, Server: srv, Method: LinkMapping})
			delete(servers, s.HostRef)
		}
	}
	out.VMLinks = append(out.VMLinks, typedVMs(&out, m)...)
	return &out
}

// typedVMs ties the typed services to their VPS. One that a billing system
// already has is left to it.
func typedVMs(inv *Inventory, m Manual) []Link {
	only := Mapping{}
	for _, s := range m.Services {
		if vm := m.VPS[s.Ref.String()]; vm != "" && !slices.ContainsFunc(inv.VMLinks, func(l Link) bool { return l.Server.String() == vm }) {
			only[s.Ref.String()] = vm
		}
	}
	if len(only) == 0 {
		return nil
	}
	return LinkVMs(inv, only)
}

// without returns a new slice, even when nothing is removed.
func without[T any](list []T, drop func(T) bool) []T {
	return slices.DeleteFunc(slices.Clone(list), drop)
}
