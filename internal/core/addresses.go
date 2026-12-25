package core

import (
	"net/netip"
	"slices"
	"strings"
	"time"
)

// IPRange is a block of addresses the host owns or rents, as typed in the
// console. Two ranges never overlap, so an address is in one at most.
type IPRange struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Prefix  netip.Prefix `json:"prefix"`
	Gateway netip.Addr   `json:"gateway"` // zero: unknown
	Note    string       `json:"note,omitempty"`
}

// IPReservation sets an address aside. It is a record: nothing is
// configured on the network.
type IPReservation struct {
	Addr     netip.Addr `json:"addr"`
	Label    string     `json:"label"`
	Customer string     `json:"customer,omitempty"` // reference
	Host     string     `json:"host,omitempty"`     // reference of the machine it is for
	Until    time.Time  `json:"until"`              // last day, zero: no end
	Note     string     `json:"note,omitempty"`
}

// Expired reports whether the last day is over.
func (r IPReservation) Expired(now time.Time) bool {
	return !r.Until.IsZero() && !now.Before(r.Until.AddDate(0, 0, 1))
}

// AddressUse is one thing that has an address: a panel server, a service
// of the billing system, or a machine.
type AddressUse struct {
	Server   *SourceRef
	Service  *SourceRef
	Node     *SourceRef // the machine itself, or the one the server runs on
	Customer string     // reference, "" when unknown
	Ports    []uint16
	// Exclusive: it has the whole address, as a VPS does. Panel servers
	// share theirs and only own their ports.
	Exclusive bool
}

func (u AddressUse) String() string {
	switch {
	case u.Server != nil:
		return "server " + u.Server.String()
	case u.Service != nil:
		return "service " + u.Service.String()
	case u.Node != nil:
		return "machine " + u.Node.String()
	}
	return "unknown"
}

// AddressConflict: two things claim the same address (or the same port of
// it), or something uses an address reserved for something else.
type AddressConflict struct {
	Addr     netip.Addr
	Port     uint16 // 0: the whole address
	Reserved bool   // A uses what is reserved for something else; no B
	A, B     AddressUse
}

// States of an address in a range, by order of importance.
const (
	AddrConflict = "conflict"
	AddrUsed     = "used"
	AddrReserved = "reserved"
	AddrGateway  = "gateway"
	AddrDNS      = "dns" // only a DNS record knows it
	AddrFree     = "free"
	AddrEdge     = "edge" // first or last address of the block
)

type AddressInfo struct {
	Addr        netip.Addr
	State       string
	Uses        []AddressUse
	Names       []string       // DNS names that lead to it
	Reservation *IPReservation // even expired
	Expired     bool
	Conflicts   []AddressConflict
}

// AddressBook tells who has which address, from an inventory.
type AddressBook struct {
	Ranges    []IPRange
	now       time.Time
	uses      map[netip.Addr][]AddressUse
	names     map[netip.Addr][]string
	reserved  map[netip.Addr]IPReservation
	conflicts map[netip.Addr][]AddressConflict
	emails    map[string]string // customer reference -> email
}

// NewAddressBook reads the inventory. now decides which reservations are
// over.
func NewAddressBook(inv *Inventory, now time.Time) *AddressBook {
	b := &AddressBook{Ranges: inv.Ranges, now: now, uses: map[netip.Addr][]AddressUse{}, names: map[netip.Addr][]string{},
		reserved: map[netip.Addr]IPReservation{}, conflicts: map[netip.Addr][]AddressConflict{}, emails: map[string]string{}}

	byEmail := map[string][]string{} // "system:instance:email", and the email alone
	for _, c := range inv.Customers {
		ref, email := c.Ref.String(), cleanEmail(c.Email)
		b.emails[ref] = email
		if email != "" {
			local := c.Ref.System + ":" + c.Ref.Instance + ":" + email
			byEmail[local] = append(byEmail[local], ref)
			byEmail[email] = append(byEmail[email], ref)
		}
	}
	unique := func(key string) string {
		if refs := byEmail[key]; len(refs) == 1 {
			return refs[0]
		}
		return ""
	}
	customerOf := func(s Service) string {
		if s.CustomerRef != "" {
			return s.CustomerRef
		}
		if s.CustomerID != "" {
			ref := SourceRef{s.Ref.System, s.Ref.Instance, s.CustomerID}.String()
			if _, ok := b.emails[ref]; ok {
				return ref
			}
		}
		return unique(s.Ref.System + ":" + s.Ref.Instance + ":" + cleanEmail(s.CustomerEmail))
	}

	services := map[string]Service{}
	for _, s := range inv.Services {
		services[s.Ref.String()] = s
	}
	onServer, linked := map[string]Service{}, map[string]bool{}
	for _, l := range inv.Links {
		if s, ok := services[l.Service.String()]; ok {
			onServer[l.Server.String()] = s
			linked[l.Service.String()] = true
		}
	}
	panels := map[string]bool{}
	for _, s := range inv.Sources {
		if s.Kind == KindPanel {
			panels[s.System] = true
		}
	}

	nodes := map[string]*SourceRef{}
	for _, n := range inv.Nodes {
		ref := n.Ref
		nodes[ref.String()] = &ref
	}

	shown := map[string]bool{} // service + address already told by its server
	for _, srv := range inv.Servers {
		ref := srv.Ref
		base := AddressUse{Server: &ref, Customer: unique(cleanEmail(srv.OwnerEmail))}
		if srv.NodeID != "" {
			base.Node = &SourceRef{ref.System, ref.Instance, srv.NodeID}
		}
		if s, ok := onServer[ref.String()]; ok {
			sref := s.Ref
			base.Service = &sref
			if c := customerOf(s); c != "" {
				base.Customer = c
			}
		}
		ports := map[netip.Addr][]uint16{}
		for _, ip := range srv.IPs {
			ports[cleanAddr(ip)] = nil
		}
		for _, ep := range srv.Endpoints {
			a := cleanAddr(ep.Addr())
			if ep.Port() != 0 && !slices.Contains(ports[a], ep.Port()) {
				ports[a] = append(ports[a], ep.Port())
			} else if _, ok := ports[a]; !ok {
				ports[a] = nil
			}
		}
		for a, p := range ports {
			u := base
			slices.Sort(p)
			u.Ports = p
			b.add(a, u)
			if u.Service != nil {
				shown[u.Service.String()+" "+a.String()] = true
			}
		}
	}
	for _, s := range inv.Services {
		if s.Status != StatusActive && s.Status != StatusPending && s.Status != StatusSuspended {
			continue // it gave its address back
		}
		ref := s.Ref
		for _, ip := range s.IPs {
			a := cleanAddr(ip)
			if key := ref.String() + " " + a.String(); !shown[key] {
				shown[key] = true
				b.add(a, AddressUse{Service: &ref, Node: nodes[s.HostRef], Customer: customerOf(s),
					Exclusive: !linked[ref.String()] && s.HostRef == "" && !panels[s.PanelType]})
			}
		}
	}

	for _, rec := range inv.IPs {
		a, name := cleanAddr(rec.Addr), CleanHost(rec.Label)
		if name != "" && !slices.Contains(b.names[a], name) {
			b.names[a] = append(b.names[a], name)
		}
	}
	byName := map[string][]netip.Addr{}
	for a, names := range b.names {
		slices.Sort(names)
		for _, n := range names {
			byName[n] = append(byName[n], a)
		}
	}
	for _, n := range inv.Nodes {
		ref := n.Ref
		u := AddressUse{Node: &ref}
		if n.Machine != nil {
			u.Customer = n.Machine.CustomerRef
			u.Exclusive = u.Customer != ""
		}
		host := CleanHost(n.FQDN)
		if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
			b.add(cleanAddr(a), u)
			continue
		}
		for _, a := range byName[host] {
			b.add(a, u)
		}
	}

	for _, r := range inv.Reserved {
		r.Addr = cleanAddr(r.Addr)
		b.reserved[r.Addr] = r
	}
	// Only the declared ranges are judged: elsewhere, two sites may well use
	// the same private address.
	for a, uses := range b.uses {
		if _, ok := b.RangeOf(a); ok {
			b.conflicts[a] = b.judge(a, uses)
		}
	}
	return b
}

func cleanAddr(a netip.Addr) netip.Addr { return a.Unmap().WithZone("") }

func cleanEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (b *AddressBook) add(a netip.Addr, u AddressUse) {
	if a.IsValid() && !a.IsUnspecified() {
		b.uses[a] = append(b.uses[a], u)
	}
}

// same: both are known to be the same customer.
func (b *AddressBook) same(x, y string) bool {
	return x != "" && (x == y || b.emails[x] != "" && b.emails[x] == b.emails[y])
}

func (b *AddressBook) judge(a netip.Addr, uses []AddressUse) []AddressConflict {
	var out []AddressConflict
	for i, x := range uses {
		for _, y := range uses[i+1:] {
			switch {
			case x.Server != nil && y.Server != nil:
				for _, p := range x.Ports {
					if slices.Contains(y.Ports, p) {
						out = append(out, AddressConflict{Addr: a, Port: p, A: x, B: y})
						break // one port is enough to tell
					}
				}
			// A machine that is not rented to a customer shares its address with what runs on it.
			case x.plainMachine() || y.plainMachine():
			case (x.Exclusive || y.Exclusive) && !b.same(x.Customer, y.Customer):
				out = append(out, AddressConflict{Addr: a, A: x, B: y})
			}
		}
	}
	if r, ok := b.reserved[a]; ok && !r.Expired(b.now) {
		for _, u := range uses {
			if !b.fits(r, u) {
				out = append(out, AddressConflict{Addr: a, Reserved: true, A: u})
				break
			}
		}
	}
	return out
}

func (u AddressUse) plainMachine() bool {
	return u.Node != nil && u.Server == nil && u.Service == nil && !u.Exclusive
}

// fits: u is what the address was reserved for.
func (b *AddressBook) fits(r IPReservation, u AddressUse) bool {
	return b.same(r.Customer, u.Customer) || r.Host != "" && u.Node != nil && u.Node.String() == r.Host
}

// Blocker returns what already uses the address and is not what this
// reservation is for.
func (b *AddressBook) Blocker(r IPReservation) (AddressUse, bool) {
	for _, u := range b.uses[cleanAddr(r.Addr)] {
		if !b.fits(r, u) {
			return u, true
		}
	}
	return AddressUse{}, false
}

// RangeOf returns the range that holds the address.
func (b *AddressBook) RangeOf(a netip.Addr) (IPRange, bool) {
	a = cleanAddr(a)
	for _, r := range b.Ranges {
		if r.Prefix.Contains(a) {
			return r, true
		}
	}
	return IPRange{}, false
}

// At tells all that is known of one address.
func (b *AddressBook) At(a netip.Addr) AddressInfo {
	a = cleanAddr(a)
	i := AddressInfo{Addr: a, Uses: b.uses[a], Names: b.names[a], Conflicts: b.conflicts[a]}
	if r, ok := b.reserved[a]; ok {
		i.Reservation, i.Expired = &r, r.Expired(b.now)
	}
	rg, inRange := b.RangeOf(a)
	switch {
	case len(i.Conflicts) > 0:
		i.State = AddrConflict
	case len(i.Uses) > 0:
		i.State = AddrUsed
	case i.Reservation != nil && !i.Expired:
		i.State = AddrReserved
	case inRange && a == rg.Gateway:
		i.State = AddrGateway
	case len(i.Names) > 0:
		i.State = AddrDNS
	case inRange && rg.edge(a):
		i.State = AddrEdge
	default:
		i.State = AddrFree
	}
	return i
}

// Known lists the addresses of a range that are not simply free, in order.
func (b *AddressBook) Known(r IPRange) []netip.Addr {
	seen := map[netip.Addr]bool{}
	mark := func(a netip.Addr) {
		if a.IsValid() && r.Prefix.Contains(a) {
			seen[a] = true
		}
	}
	for a := range b.uses {
		mark(a)
	}
	for a := range b.names {
		mark(a)
	}
	for a := range b.reserved {
		mark(a)
	}
	mark(r.Gateway)
	mark(r.Prefix.Addr())
	if last := r.Last(); r.edge(last) {
		mark(last)
	}
	out := make([]netip.Addr, 0, len(seen))
	for a := range seen {
		out = append(out, a)
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return out
}

// NextFree returns the first free address of a range.
func (b *AddressBook) NextFree(r IPRange) (netip.Addr, bool) {
	// At most one step more than the known addresses.
	for a := r.Prefix.Addr(); a.IsValid() && r.Prefix.Contains(a); a = a.Next() {
		if b.At(a).State == AddrFree {
			return a, true
		}
	}
	return netip.Addr{}, false
}

// Conflicts lists the conflicts of the declared ranges, in address order.
func (b *AddressBook) Conflicts() []AddressConflict {
	var out []AddressConflict
	for _, c := range b.conflicts {
		out = append(out, c...)
	}
	slices.SortStableFunc(out, func(x, y AddressConflict) int { return x.Addr.Compare(y.Addr) })
	return out
}

// Outside lists the networks (/24 or /64) of the addresses in use that no
// range holds, with how many addresses each has. Private addresses of the
// containers' own machine (loopback, link-local) are left out.
func (b *AddressBook) Outside() map[netip.Prefix]int {
	out := map[netip.Prefix]int{}
	for a := range b.uses {
		if _, ok := b.RangeOf(a); ok || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() {
			continue
		}
		bits := 24
		if a.Is6() {
			bits = 64
		}
		if p, err := a.Prefix(bits); err == nil {
			out[p]++
		}
	}
	return out
}

// edge: the network or the broadcast address of an IPv4 block, or the
// first address of an IPv6 one. Never offered, but it may be used.
func (r IPRange) edge(a netip.Addr) bool {
	if r.Prefix.Bits() >= r.Prefix.Addr().BitLen()-1 {
		return false // /31, /32: every address is usable
	}
	return a == r.Prefix.Addr() || a.Is4() && a == r.Last()
}

// Last is the last address of the range.
func (r IPRange) Last() netip.Addr {
	raw := r.Prefix.Addr().AsSlice()
	for i := r.Prefix.Bits(); i < len(raw)*8; i++ {
		raw[i/8] |= 1 << (7 - i%8)
	}
	a, _ := netip.AddrFromSlice(raw)
	return a
}

// Size is the number of addresses, 0 when there are more than 2^32.
func (r IPRange) Size() int {
	host := r.Prefix.Addr().BitLen() - r.Prefix.Bits()
	if host > 32 {
		return 0
	}
	return int(int64(1) << host)
}
