// Package powerdns reads the zones of a PowerDNS authoritative server, by its
// HTTP API (version 4.2 or later).
package powerdns

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const system = "powerdns"

var (
	_ core.Collector    = (*Adapter)(nil)
	_ core.RecordEditor = (*Adapter)(nil)
)

type Adapter struct {
	name string
	base string // of the server, without a slash
	http *httpx.Client
}

// New builds the adapter. baseURL is the address of the API, before /api/v1;
// ca is a path or a PEM, or "".
func New(name, baseURL, key, ca string) (*Adapter, error) {
	c := httpx.New(map[string]string{"X-API-Key": key, "Accept": "application/json"})
	if ca != "" {
		if err := c.WithCAFile(ca); err != nil {
			return nil, err
		}
	}
	base := strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/api/v1")
	return &Adapter{name: name, base: base + "/api/v1/servers/localhost", http: c}, nil
}

func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }
func (a *Adapter) Name() string                        { return a.name }
func (a *Adapter) System() string                      { return system }
func (a *Adapter) Kind() core.Kind                     { return core.KindNetwork }

type zone struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Kind   string  `json:"kind"`
	RRSets []rrset `json:"rrsets"`
}

type rrset struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	TTL     int      `json:"ttl"`
	Records []record `json:"records"`
}

type record struct {
	Content  string `json:"content"`
	Disabled bool   `json:"disabled"`
}

// readTypes are those Cairn follows.
var readTypes = []string{"A", "AAAA", "CNAME", "SRV"}

func (a *Adapter) zoneURL(id string) string { return a.base + "/zones/" + url.PathEscape(id) }

func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	var zones []zone
	if err := a.http.GetJSON(ctx, a.base+"/zones?dnssec=false", &zones); err != nil {
		return nil, fmt.Errorf("zones: %w", err)
	}
	p := &core.Partial{}
	for _, z := range zones {
		if z.ID == "" || z.Name == "" {
			return nil, errors.New("powerdns: a zone without a name")
		}
		name := core.CleanHost(z.Name)
		p.Zones = append(p.Zones, core.Zone{Ref: a.ref(z.ID), Name: name, Status: strings.ToLower(z.Kind)})
		var whole zone
		if err := a.http.GetJSON(ctx, a.zoneURL(z.ID), &whole); err != nil {
			return nil, fmt.Errorf("zone %s: %w", name, err)
		}
		for _, set := range whole.RRSets {
			if slices.Contains(readTypes, set.Type) {
				a.add(p, name, set)
			}
		}
	}
	return p, nil
}

func (a *Adapter) add(p *core.Partial, zone string, set rrset) {
	host := core.CleanHost(set.Name)
	for _, r := range set.Records {
		if r.Disabled {
			continue
		}
		ref := a.ref(recordID(set.Name, set.Type, r.Content))
		switch set.Type {
		case "A", "AAAA":
			if ip, err := netip.ParseAddr(r.Content); err == nil {
				p.IPs = append(p.IPs, core.IPRecord{Ref: ref, Addr: ip, Assigned: true, Label: host, Zone: zone})
			}
		case "CNAME":
			p.Records = append(p.Records, core.DNSRecord{Ref: ref, Type: set.Type, Name: host, Target: core.CleanHost(r.Content), Zone: zone})
		case "SRV":
			if v, ok := core.ParseSRV(r.Content); ok {
				p.Records = append(p.Records, core.DNSRecord{Ref: ref, Type: set.Type, Name: host, Target: v.Target, Port: v.Port, Zone: zone})
			}
		}
	}
}

func (a *Adapter) ref(id string) core.SourceRef {
	return core.SourceRef{System: system, Instance: a.name, ID: id}
}

// recordID: PowerDNS numbers no record. This tells one by what it says, so it
// is another once it leads elsewhere.
func recordID(name, typ, content string) string {
	return name + "/" + typ + "/" + strings.Join(strings.Fields(content), "/")
}

// value is where a record leads.
func value(typ, content string) (core.DNSValue, bool) {
	switch typ {
	case "A", "AAAA":
		ip, err := netip.ParseAddr(content)
		return core.DNSValue{Target: ip.String()}, err == nil
	case "SRV":
		v, ok := core.ParseSRV(content)
		return v.DNSValue, ok
	}
	return core.DNSValue{}, false
}

// lead gives the content that leads to v instead, the rest kept.
func lead(typ, content string, v core.DNSValue) string {
	if typ != "SRV" {
		return v.Target
	}
	s, _ := core.ParseSRV(content)
	s.DNSValue = v
	return s.String()
}

// SetRecord finds, under the name and type of a record it once read, the one
// that leads to from, and replaces it. The others of that name go back as they
// are: PowerDNS only replaces them together.
func (a *Adapter) SetRecord(ctx context.Context, zoneID, id string, from, to core.DNSValue) error {
	name, rest, _ := strings.Cut(id, "/")
	typ, was, ok := strings.Cut(rest, "/")
	if !ok || name == "" || !slices.Contains([]string{"A", "AAAA", "SRV"}, typ) {
		return fmt.Errorf("powerdns: a record of type %q is not changed", typ)
	}
	if typ == "SRV" {
		was = strings.ReplaceAll(was, "/", " ")
	}
	read := func() (zone, rrset, error) {
		var z zone
		q := url.Values{"rrset_name": {name}, "rrset_type": {typ}}
		if err := a.http.GetJSON(ctx, a.zoneURL(zoneID)+"?"+q.Encode(), &z); err != nil {
			return z, rrset{}, err
		}
		for _, set := range z.RRSets { // an old server gives them all
			if strings.EqualFold(set.Name, name) && set.Type == typ {
				return z, set, nil
			}
		}
		return z, rrset{}, nil
	}
	leads := func(set rrset, to core.DNSValue) []int {
		var out []int
		for i, r := range set.Records {
			if v, ok := value(typ, r.Content); ok && v == to && !r.Disabled {
				out = append(out, i)
			}
		}
		return out
	}
	z, set, err := read()
	if err != nil {
		return err
	}
	old := leads(set, from)
	switch {
	case len(old) == 0 && len(leads(set, to)) > 0:
		return nil // already done
	case len(old) == 0:
		return core.ErrRecordChanged
	case !slices.Contains([]string{"native", "master", "primary", "producer"}, strings.ToLower(z.Kind)):
		return &core.Refusal{Reason: "cette zone est une copie : change-la sur le serveur DNS principal"}
	}
	i := old[0]
	for _, j := range old { // two that differ by their priority only
		if sameRank(typ, set.Records[j].Content, was) {
			i = j
			break
		}
	}
	next := slices.Clone(set.Records)
	next[i].Content = lead(typ, next[i].Content, to)
	if slices.ContainsFunc(set.Records, func(r record) bool { return r.Content == next[i].Content }) {
		next = slices.Delete(next, i, i+1) // a set never holds one twice
	}
	change := map[string]any{"rrsets": []any{map[string]any{"name": set.Name, "type": typ, "ttl": set.TTL, "changetype": "REPLACE", "records": next}}}
	err = a.http.Patch(ctx, a.zoneURL(zoneID), change, nil)
	var refused *httpx.StatusError
	if errors.As(err, &refused) && refused.Code < http.StatusInternalServerError {
		return err // surely not written
	}
	// Otherwise only the server knows.
	_, now, rerr := read()
	switch {
	case rerr != nil:
		return fmt.Errorf("powerdns: nobody knows whether the record changed: %v, %v", err, rerr) // not wrapped: it is not a refusal
	case len(leads(now, to)) == 0 || len(leads(now, from)) >= len(old):
		return errors.Join(errors.New("powerdns: the record did not change"), err)
	}
	return nil
}

func sameRank(typ, a, b string) bool {
	x, ok := core.ParseSRV(a)
	y, ok2 := core.ParseSRV(b)
	return typ != "SRV" || ok && ok2 && x.Priority == y.Priority && x.Weight == y.Weight
}
