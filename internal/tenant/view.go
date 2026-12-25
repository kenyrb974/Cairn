package tenant

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Index is one inventory, prepared once and shared by every request. It
// has no exported way to its content but View.
type Index struct {
	inv      *core.Inventory
	hosts    map[string][]core.Host // by service
	backups  map[string][]core.Backup
	coverage map[string]core.BackupCoverage
	servers  map[string]core.Server
	links    map[string]core.Link // safe ones, by service
}

// NewIndex prepares an inventory. manual are the hostnames attached to a
// service by hand (hostname -> SourceRef string).
func NewIndex(inv *core.Inventory, manual map[string]string) *Index {
	ix := &Index{inv: inv, hosts: map[string][]core.Host{}, backups: map[string][]core.Backup{}, coverage: map[string]core.BackupCoverage{},
		servers: map[string]core.Server{}, links: map[string]core.Link{}}
	dedicated := map[string][]netip.Addr{}
	for _, s := range inv.Services {
		dedicated[s.Ref.String()] = s.IPs
	}
	for _, h := range core.ResolveHosts(inv, manual) {
		if h.Service != nil && trustedHost(h, dedicated[h.Service.String()]) {
			k := h.Service.String()
			ix.hosts[k] = append(ix.hosts[k], h)
		}
	}
	for _, b := range inv.Backups {
		if b.Target != nil {
			k := b.Target.String()
			ix.backups[k] = append(ix.backups[k], b)
		}
	}
	for _, c := range core.Coverage(inv) {
		ix.coverage[c.Target.String()] = c
	}
	for _, s := range inv.Servers {
		ix.servers[s.Ref.String()] = s
	}
	for _, l := range inv.Links {
		if l.Safe() { // a likely link may be someone else's server
			ix.links[l.Service.String()] = l
		}
	}
	return ix
}

// trustedHost: a customer often chooses the name of their service. A rule
// that goes by this name would hand them any hostname they ask for, and
// the address of a machine is shared with others. Only facts count: chosen
// by the hoster, leads to the address and port of their server, or to an
// address the billing system gives to this service alone.
func trustedHost(h core.Host, dedicated []netip.Addr) bool {
	switch {
	case h.Probable:
		return false
	case h.Method == core.HostManual, h.Method == core.HostEndpoint:
		return true
	case h.Method != core.HostAddress:
		return false
	}
	return slices.ContainsFunc(h.Records, func(r core.HostRecord) bool {
		ip, err := netip.ParseAddr(r.Value)
		return err == nil && slices.Contains(dedicated, ip)
	})
}

// View is what one access may see. Everything in it belongs to the
// customer; what is internal to the hoster (native ids, machines, private
// addresses, storage places) is not in it at all.
type View struct {
	Name     string
	At       time.Time // when the systems were read
	Partial  bool      // a system did not answer: things may be missing
	Services []Service
}

type Service struct {
	ID      string
	Name    string
	Product string // "" when the billing system only gives a number
	Status  core.ServiceStatus
	Due     time.Time
	Server  *Server // nil: no server that is surely theirs
	Hosts   []Host
	Backups Backups
	ref     string
}

type Server struct {
	Name      string
	Suspended bool
	Addresses []string // public ones
}

type Host struct {
	Name string
	// Hidden: visitors go through Cloudflare, the address of the server
	// does not show in the DNS.
	Hidden bool
	Direct bool
}

type Backups struct {
	Known  bool // Cairn reads the backups of this kind of server
	Late   bool // no good backup recent enough
	LastOK *time.Time
	List   []Backup // newest first
}

type Backup struct {
	Name     string
	At       time.Time
	Size     int64
	Status   core.BackupStatus
	Verified string // "ok", "failed", "" when not checked
}

func (b Backup) Failed() bool { return b.Status == core.BackupFailed || b.Verified == "failed" }

// ErrNoCustomer: the customer is not in the last inventory (closed, or the
// billing system did not answer). Nothing can be proved theirs.
var ErrNoCustomer = errors.New("customer not in the inventory")

// ID is the public identifier of a service: stable, and silent about the
// systems of the hoster.
func ID(ref string) string { return Hash("service|" + ref)[:16] }

// View returns what an access opens. The caller has checked, on this very
// request, that the access is valid.
func (ix *Index) View(a Access, now time.Time) (*View, error) {
	owner, err := ix.customer(a.Customer)
	if err != nil {
		return nil, err
	}
	v := &View{Name: firstOf(owner.Name, owner.Email), At: ix.inv.CollectedAt, Partial: len(ix.inv.Errors) > 0}
	for _, s := range ix.inv.Services {
		if ix.owns(owner, s) && a.service(s.Ref.String()) {
			v.Services = append(v.Services, ix.service(s, now))
		}
	}
	return v, nil
}

func (ix *Index) customer(ref string) (core.Customer, error) {
	for _, c := range ix.inv.Customers {
		if c.Ref.String() == ref {
			return c, nil
		}
	}
	return core.Customer{}, ErrNoCustomer
}

// owns goes by the customer number of the billing system. An inventory
// read by an earlier Cairn does not have it: the address then decides,
// when no other customer of that system has it.
func (ix *Index) owns(c core.Customer, s core.Service) bool {
	// Typed in the console: it names its customer, of any system.
	if s.Ref.Manual() || s.CustomerRef != "" {
		return s.CustomerRef == c.Ref.String()
	}
	if s.Ref.System != c.Ref.System || s.Ref.Instance != c.Ref.Instance {
		return false
	}
	if s.CustomerID != "" {
		return s.CustomerID == c.Ref.ID
	}
	if !sameEmail(s.CustomerEmail, c.Email) {
		return false
	}
	return !slices.ContainsFunc(ix.inv.Customers, func(o core.Customer) bool {
		return o.Ref != c.Ref && o.Ref.System == c.Ref.System && o.Ref.Instance == c.Ref.Instance && sameEmail(o.Email, c.Email)
	})
}

func sameEmail(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	return a != "" && strings.EqualFold(a, b)
}

func (ix *Index) service(s core.Service, now time.Time) Service {
	ref := s.Ref.String()
	out := Service{ID: ID(ref), Name: firstOf(s.Name, s.Product), Product: s.Product, Status: s.Status, Due: s.DueDate, ref: ref}
	if strings.Trim(s.Product, "0123456789") == "" {
		out.Product = ""
	}
	for _, h := range ix.hosts[ref] {
		out.Hosts = append(out.Hosts, Host{Name: h.Name, Hidden: h.Via == core.ViaTunnel || h.Via == core.ViaProxy, Direct: h.Via == core.ViaDirect})
	}
	l, ok := ix.links[ref]
	if !ok {
		return out
	}
	srv, ok := ix.servers[l.Server.String()]
	if !ok {
		return out
	}
	out.Server = &Server{Name: srv.Name, Suspended: srv.Suspended, Addresses: publicAddresses(srv)}
	key := srv.Ref.String()
	c := ix.coverage[key]
	out.Backups.Known, out.Backups.Late = c.Covered, c.Stale(now)
	if c.LastOK != nil {
		at := c.LastOK.CreatedAt
		out.Backups.LastOK = &at
	}
	for _, b := range ix.backups[key] {
		out.Backups.List = append(out.Backups.List, Backup{Name: b.Name, At: b.CreatedAt, Size: b.Size, Status: b.Status, Verified: b.Verified})
	}
	slices.SortStableFunc(out.Backups.List, func(a, b Backup) int { return b.At.Compare(a.At) })
	return out
}

func publicAddresses(s core.Server) []string {
	var out []string
	public := func(ip netip.Addr) bool {
		return ip.IsValid() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !sharedSpace.Contains(ip.Unmap())
	}
	for _, ep := range s.Endpoints {
		if public(ep.Addr()) {
			out = append(out, ep.String())
		}
	}
	if len(s.Endpoints) == 0 {
		for _, ip := range s.IPs {
			if public(ip) {
				out = append(out, ip.String())
			}
		}
	}
	return out
}

// sharedSpace (RFC 6598) is not public, though IsPrivate says nothing of it.
var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

// ServiceRefs turns public ids into references, for the rights of a
// collaborator. An id that is not in the view is refused.
func (v *View) ServiceRefs(ids []string) ([]string, bool) {
	var out []string
	for _, id := range ids {
		s, ok := v.Service(id)
		if !ok {
			return nil, false
		}
		out = append(out, s.ref)
	}
	return out, true
}

// Service finds one of the services of the view.
func (v *View) Service(id string) (Service, bool) {
	for _, s := range v.Services {
		if s.ID == id {
			return s, true
		}
	}
	return Service{}, false
}

// HasCustomer reports whether a customer is in the last inventory.
func (ix *Index) HasCustomer(ref string) bool {
	_, err := ix.customer(ref)
	return err == nil
}

// CustomerByEmail finds the only customer, of all billing systems, with an
// address. "" when there is none or more than one.
func (ix *Index) CustomerByEmail(email string) (ref string) {
	for _, c := range ix.inv.Customers {
		if sameEmail(c.Email, email) {
			if ref != "" {
				return ""
			}
			ref = c.Ref.String()
		}
	}
	return ref
}

func firstOf(list ...string) string {
	for _, s := range list {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
