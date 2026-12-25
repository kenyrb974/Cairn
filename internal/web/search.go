package web

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// The search page answers "who is this?" from one field: a name, an email,
// a number, a domain, or the address of an abuse report. It only reads the
// latest inventory, and each group of results needs the permission of its area.

const searchLimit = 10 // rows per group; the rest is on the group's page

// target is what the operator typed, understood as an address or a host.
type target struct {
	Text   string
	Prefix netip.Prefix // a single address is a /32 or /128
	Host   string       // the text without scheme, path and port
	Port   uint16       // 0: not given
}

func parseTarget(raw string) target {
	raw = strings.TrimSpace(raw)
	t := target{Text: raw}
	if p, err := netip.ParsePrefix(raw); err == nil {
		t.Prefix = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()).Masked()
		return t
	}
	// Reports often hold a whole URL.
	host := raw
	if _, rest, ok := strings.Cut(host, "://"); ok {
		host = rest
	}
	host, _, _ = strings.Cut(host, "/")
	if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		t.setAddr(a)
		return t
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		if n, err := strconv.ParseUint(p, 10, 16); err == nil {
			host, t.Port = h, uint16(n)
			if a, err := netip.ParseAddr(h); err == nil {
				t.setAddr(a)
				return t
			}
		}
	}
	t.Host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host != raw && strings.Contains(host, ".") {
		t.Text = host // search the host, not the URL around it
	}
	return t
}

func (t *target) setAddr(a netip.Addr) {
	a = a.Unmap().WithZone("")
	t.Prefix = netip.PrefixFrom(a, a.BitLen())
}

// holder is one server or service that has the searched address.
type holder struct {
	Addrs    string
	Server   *serverRow
	Service  *core.Service
	Customer *core.Customer
}

// holders lists who has an address of p. With a port, only the servers
// that have it are kept; portMissed reports that none does, in which case
// every server of the address is returned.
func (ix *index) holders(p netip.Prefix, port uint16) (out []holder, portMissed bool) {
	covered := map[string]bool{} // services shown through their server
	var exact, all []holder
	for _, srv := range ix.inv.Servers {
		var addrs []string
		hasPort := false
		listed := map[netip.Addr]bool{}
		for _, ap := range srv.Endpoints {
			if a := ap.Addr().Unmap(); p.Contains(a) {
				listed[a] = true
				if port == 0 || ap.Port() == port {
					addrs = append(addrs, ap.String())
				}
				hasPort = hasPort || ap.Port() == port
			}
		}
		for _, a := range srv.IPs {
			if a = a.Unmap(); p.Contains(a) && !listed[a] {
				listed[a] = true
				addrs = append(addrs, a.String())
			}
		}
		if len(listed) == 0 {
			continue
		}
		if len(addrs) == 0 { // the address, with other ports
			addrs = append(addrs, joinPorts(srv.Endpoints, p))
		}
		row := ix.serverRow(srv)
		h := holder{Addrs: strings.Join(addrs, ", "), Server: &row, Service: row.Service}
		if row.Service != nil {
			h.Customer = ix.customerOf(*row.Service)
		}
		all = append(all, h)
		if hasPort {
			exact = append(exact, h)
		}
	}
	out = all
	if port != 0 {
		if len(exact) > 0 {
			out = exact
		} else {
			portMissed = len(all) > 0
		}
	}
	for _, h := range all {
		if h.Service != nil {
			covered[h.Service.Ref.String()] = true
		}
	}
	if port != 0 && len(exact) > 0 {
		return out, false
	}
	// Billing may know the address of a service that no panel server has.
	for _, sv := range ix.inv.Services {
		if covered[sv.Ref.String()] {
			continue
		}
		var addrs []netip.Addr
		for _, a := range sv.IPs {
			if p.Contains(a.Unmap()) {
				addrs = append(addrs, a)
			}
		}
		if len(addrs) > 0 {
			out = append(out, holder{Addrs: joinIPs(addrs), Service: &sv, Customer: ix.customerOf(sv)})
		}
	}
	return out, portMissed
}

func joinPorts(ports []netip.AddrPort, p netip.Prefix) string {
	var out []string
	for _, ap := range ports {
		if p.Contains(ap.Addr().Unmap()) {
			out = append(out, ap.String())
		}
	}
	return strings.Join(out, ", ")
}

type searchData struct {
	Q          string
	IsAddr     bool // the text is an address, or a domain that has one
	Holders    []holder
	Shared     bool // several servers on one address and no port given
	PortMissed bool
	Customers  []customerRow
	Services   []serviceRow
	Servers    []serverRow
	Nodes      []core.Node
	VMs        []core.VM
	DNS        []dnsRow
	Addresses  []addressRow      // reservations and ranges
	More       map[string]string // group -> page with every result
	Empty      bool
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	who := viewerOf(r)
	d := ix.search(r.URL.Query().Get("q"), who.CanRead(store.PermCustomers), who.CanRead(store.PermInfra), who.CanRead(store.PermNetwork))
	d.Addresses = s.findAddresses(ix, d.Q)
	d.Empty = d.Empty && len(d.Addresses) == 0
	s.render(w, r, http.StatusOK, "search", view{Title: "Recherche", Nav: "search", Snapshot: snap, Data: d})
}

func (ix *index) search(q string, billing, infra, network bool) searchData {
	t := parseTarget(q)
	d := searchData{Q: strings.TrimSpace(q), More: map[string]string{}}
	if d.Q == "" {
		return d
	}
	prefixes := []netip.Prefix{}
	if t.Prefix.IsValid() {
		prefixes = append(prefixes, t.Prefix)
	} else if network || infra || billing {
		// A domain leads to whoever has the address it points to.
		for _, rec := range ix.inv.IPs {
			a := rec.Addr.Unmap()
			if p := netip.PrefixFrom(a, a.BitLen()); a.IsValid() && t.Host != "" && strings.EqualFold(rec.Label, t.Host) && !slices.Contains(prefixes, p) {
				prefixes = append(prefixes, p)
			}
		}
	}
	d.IsAddr = len(prefixes) > 0 && (billing || infra)
	if d.IsAddr {
		for _, p := range prefixes {
			hs, missed := ix.holders(p, t.Port)
			d.Holders = append(d.Holders, hs...)
			d.PortMissed = d.PortMissed || missed
			d.Shared = d.Shared || t.Port == 0 && p.IsSingleIP() && len(hs) > 1
		}
	}
	if d.IsAddr { // who a machine typed in the console serves
		for _, n := range ix.findNodes(t, prefixes, false) {
			if n.Machine == nil {
				continue
			}
			for _, row := range ix.typedOn(n, nil) {
				h := holder{Addrs: n.FQDN, Service: row.Service}
				if row.Service != nil {
					h.Customer = ix.customerOf(*row.Service)
				} else {
					h.Customer = ix.customerByRef(n.Machine.CustomerRef)
				}
				same := func(o holder) bool {
					return h.Service != nil && o.Service != nil && o.Service.Ref == h.Service.Ref ||
						h.Service == nil && h.Customer != nil && o.Customer != nil && o.Customer.Ref == h.Customer.Ref
				}
				if (h.Service != nil || h.Customer != nil) && !slices.ContainsFunc(d.Holders, same) {
					d.Holders = append(d.Holders, h)
				}
			}
		}
	}
	if infra {
		nodes := ix.findNodes(t, prefixes, billing)
		if len(nodes) > searchLimit {
			d.More["nodes"], nodes = "/infra/nodes", nodes[:searchLimit]
		}
		d.Nodes = nodes
	}
	if t.Prefix.IsValid() {
		if network {
			for _, row := range ix.findDNS(url.Values{}) {
				if t.Prefix.Contains(row.Addr.Unmap()) {
					d.DNS = append(d.DNS, row)
				}
			}
		}
	} else {
		qv := url.Values{"q": {t.Text}}
		if billing {
			for _, c := range firstRows(&d, "customers", "/facturation/clients", qv, ix.findCustomers(qv)) {
				d.Customers = append(d.Customers, ix.customerRow(c))
			}
			d.Services = firstRows(&d, "services", "/facturation/services", qv, ix.findServices(qv))
		}
		if infra {
			d.Servers = firstRows(&d, "servers", "/infra/serveurs", qv, ix.findServers(qv))
			d.VMs = firstRows(&d, "vms", "/infra/nodes", qv, ix.findVMs(qv))
		}
		if network {
			d.DNS = firstRows(&d, "dns", "/reseau", qv, ix.findDNS(qv))
		}
	}
	d.Empty = !d.IsAddr && len(d.Customers)+len(d.Services)+len(d.Servers)+len(d.Nodes)+len(d.VMs)+len(d.DNS) == 0
	return d
}

// findNodes lists the machines with this name or one of these addresses.
// A machine is known by an address or by a hostname, which the DNS records
// of the inventory turn into addresses. With customers, a machine typed in
// the console is also found by the name of the customer it is rented for.
func (ix *index) findNodes(t target, prefixes []netip.Prefix, customers bool) []core.Node {
	has := func(a netip.Addr) bool {
		return slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(a.Unmap()) })
	}
	hosts := map[string]bool{} // hostnames that lead to a searched address
	for _, rec := range ix.inv.IPs {
		if has(rec.Addr) {
			hosts[strings.ToLower(rec.Label)] = true
		}
	}
	text := strings.ToLower(t.Text)
	var out []core.Node
	for _, n := range ix.inv.Nodes {
		at := parseTarget(n.FQDN)
		byAddr := at.Prefix.IsValid() && has(at.Prefix.Addr()) || at.Host != "" && hosts[at.Host]
		hay := n.Name + " " + n.FQDN
		if n.Machine != nil {
			hay += " " + n.Machine.Provider
			if c := ix.customerByRef(n.Machine.CustomerRef); c != nil && customers {
				hay += " " + c.Name + " " + c.Email
			}
		}
		if byAddr || !t.Prefix.IsValid() && (contains(hay, text) || strings.EqualFold(n.Ref.ID, text)) {
			out = append(out, n)
		}
	}
	slices.SortStableFunc(out, func(a, b core.Node) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

// firstRows keeps the first results of a group and links to the others.
func firstRows[T any](d *searchData, group, page string, qv url.Values, rows []T) []T {
	if len(rows) <= searchLimit {
		return rows
	}
	d.More[group] = page + "?" + qv.Encode()
	return rows[:searchLimit]
}
