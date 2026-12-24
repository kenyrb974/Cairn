package core

import (
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// How a hostname was attached to a customer's service.
const (
	HostManual   = "manual"   // chosen in the console
	HostName     = "name"     // the service is named after the hostname or its domain
	HostEndpoint = "endpoint" // it leads to the address and port of one server
	HostAddress  = "address"  // it leads to the address of one server or service
	HostLabel    = "label"    // its first label is the name of one service
)

// Ways to reach a hostname.
const (
	ViaTunnel   = "tunnel"
	ViaProxy    = "proxy"    // Cloudflare's proxy, then a public address
	ViaDirect   = "direct"   // the address is public in the DNS
	ViaExternal = "external" // a name outside the zones that were read
	ViaNone     = "none"     // no DNS record
)

// Problems of a hostname.
const (
	HostTunnelUnknown = "tunnel_unknown" // deleted, or of an account Cairn does not read
	HostTunnelDown    = "tunnel_down"
	HostNoRoute       = "no_route" // the tunnel does not serve this hostname
	HostNoDNS         = "no_dns"   // the tunnel serves it but no record leads there
	HostStopped       = "service_stopped"
)

const tunnelDomain = ".cfargotunnel.com"

// Host is a hostname of the DNS or of a tunnel, with where it leads and
// whose it is.
type Host struct {
	Name     string        `json:"name"`
	Zone     string        `json:"zone,omitempty"`
	Records  []HostRecord  `json:"records"`
	Via      string        `json:"via"`
	Tunnel   *SourceRef    `json:"tunnel,omitempty"`
	TunnelID string        `json:"tunnel_id,omitempty"` // known even when the tunnel is not
	Routes   []TunnelRoute `json:"routes,omitempty"`
	Node     *SourceRef    `json:"node,omitempty"` // the name of a panel node, not of a customer
	Service  *SourceRef    `json:"service,omitempty"`
	Server   *SourceRef    `json:"server,omitempty"`
	Method   string        `json:"method,omitempty"`
	// Probable: a likely owner, to be confirmed.
	Probable bool `json:"probable,omitempty"`
	// Candidates share the address this hostname leads to.
	Candidates []SourceRef `json:"candidates,omitempty"`
	Problems   []string    `json:"problems,omitempty"`
}

type HostRecord struct {
	Ref     SourceRef `json:"ref"`
	Type    string    `json:"type"`
	Name    string    `json:"name"`
	Value   string    `json:"value"`
	Port    uint16    `json:"port,omitempty"`
	Proxied bool      `json:"proxied,omitempty"`
}

// CleanHost is the form under which hostnames are compared and stored.
func CleanHost(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

// ResolveHosts follows every hostname to its tunnel, server and service.
// manual maps a hostname to a service SourceRef string and wins over any
// rule; a service that no longer exists is ignored.
func ResolveHosts(inv *Inventory, manual map[string]string) []Host {
	r := newHostResolver(inv)
	names := make([]string, 0, len(r.hosts))
	for n := range r.hosts {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]Host, 0, len(names))
	for _, n := range names {
		out = append(out, r.resolve(n, manual[n]))
	}
	return out
}

type hostResolver struct {
	inv        *Inventory
	hosts      map[string]*Host
	addrs      map[string][]netip.Addr
	cname      map[string]string
	srv        map[string][]DNSRecord // by hostname, without _service._proto
	tunnels    map[string]*Tunnel     // by native id
	services   map[string]*Service
	servers    map[string]*Server
	bySvc      map[string]Link
	bySrv      map[string]Link
	nodeName   map[string]*Node
	nodeAddr   map[netip.Addr]*Node
	named      map[string][]*Service // lower-case service name
	byAddr     map[netip.Addr][]*Server
	byEndpoint map[netip.AddrPort][]*Server
	svcAddr    map[netip.Addr][]*Service
}

func newHostResolver(inv *Inventory) *hostResolver {
	r := &hostResolver{inv: inv, hosts: map[string]*Host{}, addrs: map[string][]netip.Addr{}, cname: map[string]string{}, srv: map[string][]DNSRecord{},
		tunnels: map[string]*Tunnel{}, services: map[string]*Service{}, servers: map[string]*Server{}, bySvc: map[string]Link{}, bySrv: map[string]Link{},
		nodeName: map[string]*Node{}, nodeAddr: map[netip.Addr]*Node{}, named: map[string][]*Service{}, byAddr: map[netip.Addr][]*Server{},
		byEndpoint: map[netip.AddrPort][]*Server{}, svcAddr: map[netip.Addr][]*Service{}}
	for _, rec := range inv.IPs {
		name := CleanHost(rec.Label)
		if name == "" {
			continue
		}
		r.addrs[name] = append(r.addrs[name], rec.Addr)
		h := r.host(name, rec.Zone)
		typ := "AAAA"
		if rec.Addr.Is4() {
			typ = "A"
		}
		h.Records = append(h.Records, HostRecord{Ref: rec.Ref, Type: typ, Name: name, Value: rec.Addr.String(), Proxied: rec.Proxied})
	}
	for _, rec := range inv.Records {
		name := CleanHost(rec.Name)
		host := name
		if rec.Type == "SRV" {
			host = afterService(name)
			r.srv[host] = append(r.srv[host], rec)
		} else {
			if strings.HasPrefix(name, "_") || strings.Contains(name, "._") {
				continue // DKIM keys, certificate validation...
			}
			r.cname[name] = CleanHost(rec.Target)
		}
		h := r.host(host, rec.Zone)
		h.Records = append(h.Records, HostRecord{Ref: rec.Ref, Type: rec.Type, Name: name, Value: CleanHost(rec.Target), Port: rec.Port, Proxied: rec.Proxied})
	}
	for i := range inv.Tunnels {
		t := &inv.Tunnels[i]
		r.tunnels[strings.ToLower(t.Ref.ID)] = t
		for _, route := range t.Routes {
			name := CleanHost(route.Hostname)
			r.host(name, r.zoneOf(name))
		}
	}
	for i := range inv.Services {
		s := &inv.Services[i]
		r.services[s.Ref.String()] = s
		if n := strings.TrimPrefix(CleanHost(s.Name), "www."); n != "" {
			r.named[n] = append(r.named[n], s)
		}
		for _, ip := range s.IPs {
			r.svcAddr[ip] = append(r.svcAddr[ip], s)
		}
	}
	for _, l := range inv.Links {
		r.bySvc[l.Service.String()] = l
		r.bySrv[l.Server.String()] = l
	}
	for i := range inv.Nodes {
		n := &inv.Nodes[i]
		if n.Ref.Manual() {
			continue // it must not hide the node a panel gives
		}
		fqdn := CleanHost(n.FQDN)
		if fqdn == "" {
			continue
		}
		r.nodeName[fqdn] = n
		for _, ip := range r.addrs[fqdn] {
			r.nodeAddr[ip] = n
		}
	}
	for i := range inv.Servers {
		s := &inv.Servers[i]
		r.servers[s.Ref.String()] = s
		seen := slices.Clone(s.IPs)
		for _, ep := range s.Endpoints {
			r.byEndpoint[ep] = append(r.byEndpoint[ep], s)
			if !slices.Contains(seen, ep.Addr()) {
				seen = append(seen, ep.Addr())
			}
		}
		for _, ip := range seen {
			r.byAddr[ip] = append(r.byAddr[ip], s)
		}
	}
	return r
}

func (r *hostResolver) host(name, zone string) *Host {
	h, ok := r.hosts[name]
	if !ok {
		h = &Host{Name: name, Zone: zone, Records: []HostRecord{}}
		r.hosts[name] = h
	}
	return h
}

func (r *hostResolver) zoneOf(name string) string {
	best := ""
	for _, z := range r.inv.Zones {
		if n := CleanHost(z.Name); (name == n || strings.HasSuffix(name, "."+n)) && len(n) > len(best) {
			best = n
		}
	}
	return best
}

// afterService drops the _service._proto labels of an SRV name.
func afterService(name string) string {
	for strings.HasPrefix(name, "_") {
		_, rest, ok := strings.Cut(name, ".")
		if !ok {
			return name
		}
		name = rest
	}
	return name
}

// follow walks the CNAMEs that were read and returns the last name.
func (r *hostResolver) follow(name string) string {
	for range 10 {
		next, ok := r.cname[name]
		if !ok {
			break
		}
		name = next
	}
	return name
}

func (r *hostResolver) resolve(name, manual string) Host {
	h := *r.hosts[name]
	end := r.follow(name)
	addrs := r.addrs[end]
	proxied := slices.ContainsFunc(h.Records, func(x HostRecord) bool { return x.Proxied })
	var t *Tunnel
	switch {
	case strings.HasSuffix(end, tunnelDomain):
		h.Via, h.TunnelID = ViaTunnel, strings.TrimSuffix(end, tunnelDomain)
		if t = r.tunnels[h.TunnelID]; t == nil {
			h.Problems = append(h.Problems, HostTunnelUnknown)
		}
	case len(h.Records) == 0:
		// Known from a tunnel only.
		h.Via, t = ViaNone, r.serving(name)
		h.Problems = append(h.Problems, HostNoDNS)
	case proxied:
		h.Via = ViaProxy
	case len(addrs) > 0 || len(r.srv[name]) > 0:
		h.Via = ViaDirect
	default:
		h.Via = ViaExternal
	}
	if t != nil {
		ref := t.Ref
		h.Tunnel, h.TunnelID, h.Routes = &ref, t.Ref.ID, routesFor(t, name)
		if t.Status == "down" || t.Status == "inactive" {
			h.Problems = append(h.Problems, HostTunnelDown)
		}
		if h.Via == ViaTunnel && t.RoutesRead && len(h.Routes) == 0 {
			h.Problems = append(h.Problems, HostNoRoute)
		}
	}
	r.own(&h, addrs, manual)
	if h.Service != nil {
		if s := r.services[h.Service.String()]; s.Status == StatusSuspended || s.Status == StatusExpired || s.Status == StatusCancelled {
			h.Problems = append(h.Problems, HostStopped)
		}
	}
	return h
}

// serving finds the tunnel with a route for a name.
func (r *hostResolver) serving(name string) *Tunnel {
	for i := range r.inv.Tunnels {
		if len(routesFor(&r.inv.Tunnels[i], name)) > 0 {
			return &r.inv.Tunnels[i]
		}
	}
	return nil
}

// routesFor returns the routes of a name, exact ones before wildcards.
func routesFor(t *Tunnel, name string) []TunnelRoute {
	var exact, wild []TunnelRoute
	for _, rt := range t.Routes {
		h := CleanHost(rt.Hostname)
		if h == name {
			exact = append(exact, rt)
		} else if strings.HasPrefix(h, "*.") && strings.HasSuffix(name, h[1:]) {
			wild = append(wild, rt)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return wild
}

// own finds the customer's service behind a hostname. The first rule that
// gives exactly one answer wins.
func (r *hostResolver) own(h *Host, addrs []netip.Addr, manual string) {
	if s, ok := r.services[manual]; ok {
		r.setService(h, s, HostManual)
		return
	}
	if n, ok := r.nodeName[h.Name]; ok {
		ref := n.Ref
		h.Node = &ref
		return
	}
	bare := strings.TrimPrefix(strings.TrimPrefix(h.Name, "*."), "www.")
	for n := bare; strings.Contains(n, "."); _, n, _ = strings.Cut(n, ".") {
		if s := oneService(r.named[n]); s != nil {
			r.setService(h, s, HostName)
			return
		}
	}

	// Address and port: from SRV records and from the tunnel's routes.
	var hits []*Server
	addHits := func(list []*Server) {
		for _, s := range list {
			if !slices.Contains(hits, s) {
				hits = append(hits, s)
			}
		}
	}
	for _, rec := range r.srv[h.Name] {
		addHits(r.at(CleanHost(rec.Target), rec.Port))
	}
	for _, rt := range h.Routes {
		if name, port, ok := origin(rt.Service); ok {
			addHits(r.at(name, port))
			if ip, err := netip.ParseAddr(name); err == nil {
				addrs = append(slices.Clone(addrs), ip)
			}
		}
	}
	if len(hits) == 1 {
		r.setServer(h, hits[0], HostEndpoint)
		return
	}
	if len(hits) > 1 {
		h.setCandidates(hits)
		return
	}

	// Address alone. A node's address may serve other customers tomorrow.
	shared := false
	var bySvc []*Service
	for _, ip := range addrs {
		addHits(r.byAddr[ip])
		_, node := r.nodeAddr[ip]
		shared = shared || node
		for _, s := range r.svcAddr[ip] {
			if !slices.Contains(bySvc, s) {
				bySvc = append(bySvc, s)
			}
		}
	}
	if s := oneService(bySvc); s != nil && len(hits) <= 1 {
		r.setService(h, s, HostAddress)
		h.Probable = h.Probable || shared
		return
	}
	if len(hits) == 1 {
		r.setServer(h, hits[0], HostAddress)
		h.Probable = h.Probable || shared
		return
	}
	label, _, _ := strings.Cut(bare, ".")
	if s := oneService(r.named[label]); s != nil {
		r.setService(h, s, HostLabel)
		h.Probable = true
		return
	}
	h.setCandidates(hits)
}

func (h *Host) setCandidates(list []*Server) {
	for _, s := range list {
		h.Candidates = append(h.Candidates, s.Ref)
	}
}

// at returns the servers listening on a name (or address) and port.
func (r *hostResolver) at(name string, port uint16) []*Server {
	var addrs []netip.Addr
	if ip, err := netip.ParseAddr(name); err == nil {
		addrs = []netip.Addr{ip}
	} else {
		name = r.follow(name)
		addrs = r.addrs[name]
	}
	var out []*Server
	for _, ip := range addrs {
		for _, s := range r.byEndpoint[netip.AddrPortFrom(ip, port)] {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	// The panel may only know the private address of the node.
	node := r.nodeName[name]
	for _, ip := range addrs {
		if node == nil {
			node = r.nodeAddr[ip]
		}
	}
	if node == nil {
		return nil
	}
	for i := range r.inv.Servers {
		s := &r.inv.Servers[i]
		if s.Ref.System == node.Ref.System && s.Ref.Instance == node.Ref.Instance && s.NodeID == node.Ref.ID &&
			slices.ContainsFunc(s.Endpoints, func(ep netip.AddrPort) bool { return ep.Port() == port }) {
			out = append(out, s)
		}
	}
	return out
}

func (r *hostResolver) setService(h *Host, s *Service, method string) {
	ref := s.Ref
	h.Service, h.Method = &ref, method
	if l, ok := r.bySvc[ref.String()]; ok {
		srv := l.Server
		h.Server = &srv
	}
}

func (r *hostResolver) setServer(h *Host, s *Server, method string) {
	ref := s.Ref
	h.Server, h.Method = &ref, method
	if l, ok := r.bySrv[ref.String()]; ok {
		if _, known := r.services[l.Service.String()]; known {
			svc := l.Service
			h.Service, h.Probable = &svc, !l.Safe()
		}
	}
}

// oneService returns the only service, or the only active one.
func oneService(list []*Service) *Service {
	if len(list) == 1 {
		return list[0]
	}
	var active *Service
	for _, s := range list {
		if s.Status == StatusActive {
			if active != nil {
				return nil
			}
			active = s
		}
	}
	return active
}

// origin splits the address a tunnel route sends to. localhost is the
// machine that runs cloudflared, which Cloudflare does not name.
func origin(service string) (string, uint16, bool) {
	u, err := url.Parse(service)
	if err != nil || u.Hostname() == "" || u.Hostname() == "localhost" {
		return "", 0, false
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && ip.IsLoopback() {
		return "", 0, false
	}
	port := map[string]int{"http": 80, "https": 443, "ssh": 22, "rdp": 3389, "smb": 445}[u.Scheme]
	if u.Port() != "" {
		port, _ = strconv.Atoi(u.Port())
	}
	if port < 1 || port > 65535 {
		return "", 0, false
	}
	return CleanHost(u.Hostname()), uint16(port), true
}
