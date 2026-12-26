package core

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// DNSValue is where a DNS record leads. Port is only of an SRV record.
type DNSValue struct {
	Target string `json:"target" bson:"target"`
	Port   uint16 `json:"port,omitempty" bson:"port,omitempty"`
}

func (v DNSValue) String() string {
	if v.Port == 0 {
		return v.Target
	}
	return fmt.Sprintf("%s:%d", v.Target, v.Port)
}

// ErrRecordChanged: the record no longer leads where Cairn saw it lead.
var ErrRecordChanged = errors.New("the DNS record has changed")

// RecordEditor is a DNS that lets Cairn change where a record leads, and
// nothing else of it.
type RecordEditor interface {
	// SetRecord makes a record of a zone, both by their native ids, lead to
	// `to`. When it does not lead to `from` it writes nothing: ErrRecordChanged.
	SetRecord(ctx context.Context, zone, record string, from, to DNSValue) error
}

// RecordMove is a DNS record that leads to a server, and what it may lead to
// once another server replaces it.
type RecordMove struct {
	Ref     SourceRef
	ZoneRef SourceRef
	Host    string
	Type    string
	Name    string
	From    DNSValue
	Proxied bool
	// Sure: the name was tied to this server or its service. Else it only
	// leads to its address and port.
	Sure bool
	// Options are the addresses it may lead to. The port counts for SRV only.
	Options []netip.AddrPort
	Guess   netip.AddrPort // the zero value: a person must choose
}

// MovableRecords lists the A, AAAA and SRV records that lead to the server
// `from`, for the server `to` that replaces it. ports gives the port that
// replaces one of the source, when it is known.
func MovableRecords(inv *Inventory, manual map[string]string, from, to Server, ports map[int]int) []RecordMove {
	r := newHostResolver(inv)
	owners := []SourceRef{from.Ref, to.Ref}
	var services []SourceRef
	for _, l := range inv.Links {
		if l.Safe() && slices.Contains(owners, l.Server) {
			services = append(services, l.Service)
		}
	}
	zones := map[string]SourceRef{}
	for _, z := range inv.Zones {
		zones[z.Ref.Instance+" "+CleanHost(z.Name)] = z.Ref
	}
	old := func(ip netip.Addr) bool {
		return slices.ContainsFunc(from.Endpoints, func(e netip.AddrPort) bool { return e.Addr() == ip }) &&
			!slices.ContainsFunc(to.Endpoints, func(e netip.AddrPort) bool { return e.Addr() == ip })
	}
	var out []RecordMove
	for _, h := range ResolveHosts(inv, manual) {
		if h.Node != nil {
			continue // the name of a machine, not of a server
		}
		mine := h.Service != nil && slices.Contains(services, *h.Service) || h.Server != nil && slices.Contains(owners, *h.Server)
		if !mine && (h.Service != nil || h.Server != nil) {
			continue
		}
		for _, rec := range h.Records {
			zone, ok := zones[rec.Ref.Instance+" "+CleanHost(h.Zone)]
			if !ok {
				continue
			}
			m := RecordMove{Ref: rec.Ref, ZoneRef: zone, Host: h.Name, Type: rec.Type, Name: rec.Name, From: DNSValue{rec.Value, rec.Port}, Proxied: rec.Proxied, Sure: mine && !h.Probable}
			switch rec.Type {
			case "A", "AAAA":
				ip, err := netip.ParseAddr(rec.Value)
				if err != nil || !mine || !old(ip) {
					continue // an address alone may be that of many servers
				}
				for _, e := range to.Endpoints {
					if a := netip.AddrPortFrom(e.Addr(), 0); e.Addr().Is4() == ip.Is4() && !slices.Contains(m.Options, a) {
						m.Options = append(m.Options, a)
					}
				}
				if len(m.Options) == 1 {
					m.Guess = m.Options[0]
				}
			case "SRV":
				if !slices.ContainsFunc(from.Endpoints, func(e netip.AddrPort) bool { return e.Port() == rec.Port && r.leads(rec.Value, e.Addr()) }) {
					continue
				}
				for _, e := range to.Endpoints {
					if !slices.Contains(m.Options, e) {
						m.Options = append(m.Options, e)
					}
				}
				m.Guess = guessEndpoint(m.Options, rec.Port, len(from.Endpoints), ports)
			default:
				continue
			}
			if len(m.Options) > 0 {
				out = append(out, m)
			}
		}
	}
	// Addresses first: an SRV record leads to a name that must be right.
	slices.SortStableFunc(out, func(a, b RecordMove) int {
		return strings.Compare(strings.TrimPrefix(a.Type, "A"), strings.TrimPrefix(b.Type, "A"))
	})
	return out
}

// guessEndpoint is the one that surely replaces a port, if any.
func guessEndpoint(options []netip.AddrPort, port uint16, had int, ports map[int]int) netip.AddrPort {
	want := func(p int) (found netip.AddrPort) {
		n := 0
		for _, o := range options {
			if int(o.Port()) == p {
				found = o
				n++
			}
		}
		if n != 1 {
			return netip.AddrPort{}
		}
		return found
	}
	if p, ok := ports[int(port)]; ok {
		return want(p)
	}
	if g := want(int(port)); g.IsValid() {
		return g
	}
	if len(options) == 1 && had == 1 {
		return options[0]
	}
	return netip.AddrPort{}
}

// leads tells whether a name, or an address, is known to lead to ip.
func (r *hostResolver) leads(name string, ip netip.Addr) bool {
	if a, err := netip.ParseAddr(name); err == nil {
		return a == ip
	}
	return slices.Contains(r.addrs[r.follow(CleanHost(name))], ip)
}

// Target is the value of a record for an address of its options. moved gives
// the addresses of the names that change at the same time. ErrNoName: no
// known name leads there, so an SRV record cannot.
func (m RecordMove) Target(inv *Inventory, moved map[string]netip.Addr, to netip.AddrPort) (DNSValue, error) {
	if m.Type != "SRV" {
		return DNSValue{Target: to.Addr().String()}, nil
	}
	if ip, ok := moved[m.From.Target]; ok {
		if ip == to.Addr() {
			return DNSValue{m.From.Target, to.Port()}, nil
		}
	} else if r := newHostResolver(inv); r.leads(m.From.Target, to.Addr()) {
		return DNSValue{m.From.Target, to.Port()}, nil
	}
	r := newHostResolver(inv)
	if n := r.nodeAddr[to.Addr()]; n != nil {
		return DNSValue{CleanHost(n.FQDN), to.Port()}, nil
	}
	return DNSValue{}, ErrNoName
}

// ErrNoName: an SRV record needs a name, and none is known for an address.
var ErrNoName = errors.New("no known name leads to this address")
