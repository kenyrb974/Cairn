// Package pterodactyl reads a Pterodactyl or Pelican panel through its
// Application API. Both panels expose the same routes and server fields
// (checked in both source trees), so one adapter serves both.
package pterodactyl

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const perPage = 100 // API maximum

type Adapter struct {
	name    string
	system  string // "pterodactyl" or "pelican"
	baseURL string
	http    *httpx.Client
	power   *httpx.Client // Client API, nil without a client key

	pace  time.Duration        // between two measures
	asked map[string]time.Time // last measure asked for each server, by uuid
}

// New builds an adapter. system must be "pterodactyl" or "pelican".
// caFile may be empty; otherwise it is a PEM CA trusted for this source only.
func New(name, system, baseURL, token, caFile string) (*Adapter, error) {
	if system != "pterodactyl" && system != "pelican" {
		return nil, fmt.Errorf("pterodactyl adapter: unsupported system %q", system)
	}
	c := httpx.New(map[string]string{
		"Authorization": "Bearer " + token,
		"Accept":        "application/json",
	})
	if caFile != "" {
		if err := c.WithCAFile(caFile); err != nil {
			return nil, fmt.Errorf("%s %q: %w", system, name, err)
		}
	}
	return &Adapter{name: name, system: system, baseURL: strings.TrimRight(baseURL, "/"), http: c, pace: usagePace}, nil
}

// WithClient replaces the HTTP client (tests).
func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }

func (a *Adapter) Name() string    { return a.name }
func (a *Adapter) System() string  { return a.system }
func (a *Adapter) Kind() core.Kind { return core.KindPanel }

// --- wire types -----------------------------------------------------------

type pagination struct {
	Total       int `json:"total"`
	CurrentPage int `json:"current_page"`
	TotalPages  int `json:"total_pages"`
}

type item[T any] struct {
	Attributes T `json:"attributes"`
}

type list[T any] struct {
	Data []item[T] `json:"data"`
	Meta struct {
		Pagination pagination `json:"pagination"`
	} `json:"meta"`
}

type allocation struct {
	ID       int    `json:"id"`
	IP       string `json:"ip"`
	Alias    string `json:"alias"`
	Port     int    `json:"port"`
	Assigned bool   `json:"assigned"`
}

type user struct {
	ID       int    `json:"id"`
	Email    string `json:"email"`
	Username string `json:"username"`
}

type server struct {
	ID         int     `json:"id"`
	ExternalID *string `json:"external_id"`
	UUID       string  `json:"uuid"`
	Name       string  `json:"name"`
	Suspended  bool    `json:"suspended"`
	Status     *string `json:"status"`
	User       int     `json:"user"`
	Node       int     `json:"node"`
	Allocation int     `json:"allocation"` // the main one
	Limits     *struct {
		Memory int64 `json:"memory"` // MiB, 0: no limit
		Disk   int64 `json:"disk"`
		CPU    int64 `json:"cpu"` // percent of a core, 0: no limit
	} `json:"limits"`
	Relationships relationships `json:"relationships"`
}

type relationships struct {
	Allocations *list[allocation] `json:"allocations"`
	User        *struct {
		Attributes user `json:"attributes"`
	} `json:"user"`
}

// UnmarshalJSON: with nothing in it, PHP writes an empty array and not an
// empty object. Pterodactyl 2 does so when no "include" was asked.
func (r *relationships) UnmarshalJSON(b []byte) error {
	if string(b) == "[]" {
		*r = relationships{}
		return nil
	}
	type plain relationships // without this method
	return json.Unmarshal(b, (*plain)(r))
}

type node struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	FQDN string `json:"fqdn"`

	Scheme        string `json:"scheme"`         // http or https, of Wings
	DaemonListen  int    `json:"daemon_listen"`  // its port
	DaemonConnect int    `json:"daemon_connect"` // Pelican: the port seen from outside, when it differs

	Maintenance        bool  `json:"maintenance_mode"`
	Memory             int64 `json:"memory"`              // MiB
	MemoryOverallocate int64 `json:"memory_overallocate"` // percent, -1: no check
	Disk               int64 `json:"disk"`                // MiB
	DiskOverallocate   int64 `json:"disk_overallocate"`   // percent, -1: no check
	Allocated          *struct {
		Memory int64 `json:"memory"`
		Disk   int64 `json:"disk"`
	} `json:"allocated_resources"`
}

// resources is nil when the panel does not say what the node offers.
func (n node) resources(unlimited int) *core.Resources {
	if n.Allocated == nil || n.Memory <= 0 || n.Disk <= 0 {
		return nil
	}
	return &core.Resources{
		MemoryTotal: n.Memory, MemoryLimit: overallocated(n.Memory, n.MemoryOverallocate), MemorySold: n.Allocated.Memory,
		DiskTotal: n.Disk, DiskLimit: overallocated(n.Disk, n.DiskOverallocate), DiskSold: n.Allocated.Disk,
		Unlimited: unlimited,
	}
}

// overallocated applies the panel's percentage. -1 turns the panel's check
// off: the machine itself is then the only sensible limit.
func overallocated(total, pct int64) int64 {
	if pct <= 0 {
		return total
	}
	return total + total*pct/100
}

// --- collection -----------------------------------------------------------

// Collect lists servers (with allocations and owner), nodes and their
// allocations. It only issues GET requests.
func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	p := &core.Partial{}

	servers, err := fetchAll[server](ctx, a, "/api/application/servers", url.Values{"include": {"allocations,user"}})
	if err != nil {
		return nil, fmt.Errorf("servers: %w", err)
	}
	unlimited := map[int]int{}   // node -> servers without a limit
	used := map[int]int{}        // node -> allocations held by a server
	incomplete := map[int]bool{} // nodes with at least one incomplete server response
	for _, s := range servers {
		if al := s.Relationships.Allocations; al != nil {
			used[s.Node] += len(al.Data)
			if s.Allocation != 0 && !slices.ContainsFunc(al.Data, func(d item[allocation]) bool { return d.Attributes.ID == s.Allocation }) {
				incomplete[s.Node] = true
			}
		} else {
			incomplete[s.Node] = true
		}
		if s.Limits != nil && (s.Limits.Memory == 0 || s.Limits.Disk == 0) {
			unlimited[s.Node]++
		}
	}

	nodes, err := fetchAll[node](ctx, a, "/api/application/nodes", nil)
	if err != nil {
		return nil, fmt.Errorf("nodes: %w", err)
	}
	allocations, err := httpx.Each(ctx, len(nodes), func(ctx context.Context, i int) (ports, error) {
		id := nodes[i].ID
		p, err := a.ports(ctx, id, used[id], !incomplete[id])
		if err != nil {
			return p, fmt.Errorf("node %d allocations: %w", id, err)
		}
		return p, nil
	})
	if err != nil {
		return nil, err
	}
	primary := make(map[int]map[int]allocation)
	for i, n := range nodes {
		primary[n.ID] = allocations[i].assigned
		cn := core.Node{Ref: a.ref(n.ID), Name: n.Name, FQDN: n.FQDN, AllocationsTotal: allocations[i].total, AllocationsUsed: allocations[i].used,
			Maintenance: n.Maintenance, Resources: n.resources(unlimited[n.ID])}
		if n.Scheme == "https" {
			cn.TLSPort = cmp.Or(n.DaemonConnect, n.DaemonListen)
		}
		p.Nodes = append(p.Nodes, cn)
	}
	for _, s := range servers {
		if al, ok := primary[s.Node][s.Allocation]; ok {
			rel := s.Relationships.Allocations
			switch {
			case rel == nil:
				s.Relationships.Allocations = &list[allocation]{Data: []item[allocation]{{Attributes: al}}}
			case !slices.ContainsFunc(rel.Data, func(d item[allocation]) bool { return d.Attributes.ID == s.Allocation }):
				s.Relationships.Allocations = &list[allocation]{Data: append([]item[allocation]{{Attributes: al}}, rel.Data...)}
			}
		}
		p.Servers = append(p.Servers, a.toServer(s))
	}
	return p, nil
}

type ports struct {
	total, used int
	assigned    map[int]allocation // populated when the servers did not give all main allocations
}

// ports counts the allocations of a node. The first page tells how many
// there are, and the servers already told which ones they hold: a node
// with thousands of ports costs one request.
func (a *Adapter) ports(ctx context.Context, node, used int, complete bool) (ports, error) {
	path := "/api/application/nodes/" + strconv.Itoa(node) + "/allocations"
	if complete {
		var l list[allocation]
		if err := a.http.GetJSON(ctx, a.baseURL+path+"?page=1&per_page="+strconv.Itoa(perPage), &l); err != nil {
			return ports{}, err
		}
		if pg := l.Meta.Pagination; pg.TotalPages > 1 && pg.Total >= used {
			return ports{total: pg.Total, used: used}, nil
		} else if pg.TotalPages <= 1 {
			out := ports{total: len(l.Data)}
			for _, d := range l.Data {
				if d.Attributes.Assigned {
					out.used++
				}
			}
			return out, nil
		}
	}
	all, err := fetchAll[allocation](ctx, a, path, nil)
	out := ports{total: len(all)}
	if !complete {
		out.assigned = make(map[int]allocation)
	}
	for _, al := range all {
		if al.Assigned {
			out.used++
			if out.assigned != nil {
				out.assigned[al.ID] = al
			}
		}
	}
	return out, err
}

func (a *Adapter) ref(id int) core.SourceRef {
	return core.SourceRef{System: a.system, Instance: a.name, ID: strconv.Itoa(id)}
}

func (a *Adapter) toServer(s server) core.Server {
	out := core.Server{
		Ref:       a.ref(s.ID),
		Name:      s.Name,
		UUID:      s.UUID,
		NodeID:    strconv.Itoa(s.Node),
		Suspended: s.Suspended || (s.Status != nil && *s.Status == "suspended"),
	}
	if s.Status != nil {
		switch *s.Status {
		case "installing", "install_failed":
			out.Installation = *s.Status
		case "reinstall_failed":
			out.Installation = "install_failed"
		}
	}
	if s.ExternalID != nil {
		out.ExternalID = *s.ExternalID
	}
	if l := s.Limits; l != nil {
		out.Size = &core.Size{Memory: max(l.Memory, 0), Disk: max(l.Disk, 0)}
		if al := s.Relationships.Allocations; al != nil {
			out.Size.Ports = len(al.Data)
		}
	}
	if u := s.Relationships.User; u != nil {
		out.OwnerEmail = u.Attributes.Email
	}
	if al := s.Relationships.Allocations; al != nil {
		seen := map[netip.Addr]bool{}
		// The panel gives them in any order: players use the main one.
		if i := slices.IndexFunc(al.Data, func(d item[allocation]) bool { return d.Attributes.ID == s.Allocation }); i > 0 {
			first := al.Data[i]
			al.Data = slices.Insert(slices.Delete(al.Data, i, i+1), 0, first)
		}
		for _, d := range al.Data {
			for _, raw := range []string{d.Attributes.IP, d.Attributes.Alias} {
				if ip, err := netip.ParseAddr(raw); err == nil && !ip.IsUnspecified() && d.Attributes.Port > 0 && d.Attributes.Port < 1<<16 {
					if ep := netip.AddrPortFrom(ip, uint16(d.Attributes.Port)); !slices.Contains(out.Endpoints, ep) {
						out.Endpoints = append(out.Endpoints, ep)
					}
				}
			}
			ip, err := netip.ParseAddr(d.Attributes.IP)
			if err != nil || seen[ip] {
				continue
			}
			seen[ip] = true
			out.IPs = append(out.IPs, ip)
		}
	}
	return out
}

// fetchAll walks every page of a list endpoint.
func fetchAll[T any](ctx context.Context, a *Adapter, path string, q url.Values) ([]T, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", strconv.Itoa(perPage))
	out, err := httpx.Pages(ctx, func(ctx context.Context, n int) ([]T, int, error) {
		q := maps.Clone(q)
		q.Set("page", strconv.Itoa(n))
		var l list[T]
		if err := a.http.GetJSON(ctx, a.baseURL+path+"?"+q.Encode(), &l); err != nil {
			return nil, 0, err
		}
		if err := httpx.Listed(l.Data); err != nil {
			return nil, 0, err
		}
		items := make([]T, len(l.Data))
		for i, d := range l.Data {
			items[i] = d.Attributes
		}
		return items, l.Meta.Pagination.TotalPages, nil
	})
	if errors.Is(err, httpx.ErrTooManyPages) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, err
}
