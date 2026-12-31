package web

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// index gives the pages quick access to an inventory and its drift report.
type index struct {
	inv       *core.Inventory
	drift     *drift.Report
	kinds     map[string]core.Kind // source name -> kind
	customers map[string]core.Customer
	byEmail   map[string][]core.Customer // "system:instance:email"
	services  map[string]core.Service
	servers   map[string]core.Server
	nodes     map[string]core.Node
	linkSvc   map[string]core.Link
	linkSrv   map[string]core.Link
	findings  map[string][]drift.Finding // by any ref the finding names
	who       *viewer                    // whose links to show; nil (API): all
	explain   bool                       // offer "Expliquer" next to the findings
}

// link keeps an address only if the viewer may open it: the name then
// shows as plain text instead of leading to "access denied".
func (ix *index) link(perm, url string) string {
	if ix.who != nil && !ix.who.CanRead(perm) {
		return ""
	}
	return url
}

// newIndex shows what the sources in error said before, but only looks for
// anomalies in what was read.
func newIndex(inv *core.Inventory) *index {
	report := drift.Analyze(inv)
	inv = inv.Known()
	ix := &index{
		inv:       inv,
		drift:     report,
		kinds:     map[string]core.Kind{},
		customers: map[string]core.Customer{},
		byEmail:   map[string][]core.Customer{},
		services:  map[string]core.Service{},
		servers:   map[string]core.Server{},
		nodes:     map[string]core.Node{},
		linkSvc:   map[string]core.Link{},
		linkSrv:   map[string]core.Link{},
		findings:  map[string][]drift.Finding{},
	}
	for _, s := range inv.Sources {
		ix.kinds[s.Name] = s.Kind
	}
	for _, c := range inv.Customers {
		ix.customers[c.Ref.String()] = c
		k := emailKey(c.Ref, c.Email)
		ix.byEmail[k] = append(ix.byEmail[k], c)
	}
	for _, s := range inv.Services {
		ix.services[s.Ref.String()] = s
	}
	for _, s := range inv.Servers {
		ix.servers[s.Ref.String()] = s
	}
	for _, n := range inv.Nodes {
		ix.nodes[n.Ref.String()] = n
	}
	for _, l := range inv.Links {
		ix.linkSvc[l.Service.String()] = l
		ix.linkSrv[l.Server.String()] = l
	}
	for _, f := range ix.drift.Findings {
		seen := map[string]bool{}
		for _, r := range []*core.SourceRef{f.Service, f.Server, f.DNS, f.Node, f.Backup} {
			if r != nil && !seen[r.String()] {
				seen[r.String()] = true
				ix.findings[r.String()] = append(ix.findings[r.String()], f)
			}
		}
	}
	return ix
}

func emailKey(r core.SourceRef, email string) string {
	return r.System + ":" + r.Instance + ":" + strings.ToLower(strings.TrimSpace(email))
}

// customerOf finds the billing customer of a service.
func (ix *index) customerOf(s core.Service) *core.Customer {
	if s.CustomerRef != "" {
		return ix.customerByRef(s.CustomerRef)
	}
	if s.CustomerEmail == "" {
		return nil
	}
	if cs := ix.byEmail[emailKey(s.Ref, s.CustomerEmail)]; len(cs) == 1 {
		return &cs[0]
	}
	return nil
}

func (ix *index) customerByRef(ref string) *core.Customer {
	if c, ok := ix.customers[ref]; ok {
		return &c
	}
	return nil
}

func (ix *index) nodeOf(srv core.Server) *core.Node {
	if srv.NodeID == "" {
		return nil
	}
	ref := core.SourceRef{System: srv.Ref.System, Instance: srv.Ref.Instance, ID: srv.NodeID}
	if n, ok := ix.nodes[ref.String()]; ok {
		return &n
	}
	return nil
}

// worst returns the highest severity among findings, or "".
func worst(fs []drift.Finding) drift.Severity {
	best := drift.Severity("")
	for _, f := range fs {
		if best == "" || sevRank(f.Severity) < sevRank(best) {
			best = f.Severity
		}
	}
	return best
}

func sevRank(s drift.Severity) int {
	switch s {
	case drift.High:
		return 0
	case drift.Medium:
		return 1
	case drift.Low:
		return 2
	}
	return 3
}

// --- rows shared by several pages -----------------------------------------

type serviceRow struct {
	core.Service
	ServerURL  string // "" when the viewer cannot open it
	Customer   *core.Customer
	Server     *core.Server
	Machine    *core.Node // it runs on it directly, without a panel server
	MachineURL string
	VPS        *core.VM // the service is this whole VM
	Link       *core.Link
	Issues     int
	Worst      drift.Severity
}

func (ix *index) serviceRow(s core.Service) serviceRow {
	row := serviceRow{Service: s, Customer: ix.customerOf(s)}
	if l, ok := ix.linkSvc[s.Ref.String()]; ok {
		row.Link = &l
		if srv, ok := ix.servers[l.Server.String()]; ok {
			row.Server = &srv
			row.ServerURL = ix.link(store.PermInfra, "/infra/serveurs/"+refURL(srv.Ref))
		}
	}
	if n, ok := ix.nodes[s.HostRef]; ok {
		row.Machine, row.MachineURL = &n, ix.link(store.PermInfra, "/infra/nodes/"+refURL(n.Ref))
	}
	if v := ix.vps(s.Ref); v != nil {
		row.VPS, row.Machine, row.MachineURL = v, &core.Node{Ref: v.Ref, Name: v.Name}, ix.link(store.PermInfra, "/infra/nodes/"+refURL(v.Ref))
	}
	fs := ix.findings[s.Ref.String()]
	row.Issues, row.Worst = len(fs), worst(fs)
	return row
}

// vps is the VM a service is, nil for the others.
func (ix *index) vps(service core.SourceRef) *core.VM {
	for _, l := range ix.inv.VMLinks {
		if l.Service == service {
			if v, ok := ix.inv.VPS(l.Server.String()); ok {
				return &v
			}
		}
	}
	return nil
}

type serverRow struct {
	core.Server
	ServiceURL string // "" when the viewer cannot open it
	Service    *core.Service
	Link       *core.Link
	Node       *core.Node
	Issues     int
	Worst      drift.Severity
}

func (ix *index) serverRow(s core.Server) serverRow {
	row := serverRow{Server: s, Node: ix.nodeOf(s)}
	if l, ok := ix.linkSrv[s.Ref.String()]; ok {
		row.Link = &l
		if svc, ok := ix.services[l.Service.String()]; ok {
			row.Service = &svc
			row.ServiceURL = ix.link(store.PermCustomers, "/facturation/services/"+refURL(svc.Ref))
		}
	}
	fs := ix.findings[s.Ref.String()]
	row.Issues, row.Worst = len(fs), worst(fs)
	return row
}

// findingRow is a drift finding with readable names for its objects.
type findingRow struct {
	drift.Finding
	ServiceName string
	ServerName  string
	DNSName     string
	NodeName    string
	ServiceURL  string // these are "" when the viewer cannot open them
	ServerURL   string // a VM (rule D10) has no server page
	NodeURL     string
	DNSURL      string
	ExplainURL  string // AI assistant, when it is on
}

func (ix *index) findingRow(f drift.Finding) findingRow {
	row := findingRow{Finding: f}
	if f.Service != nil {
		row.ServiceURL = ix.link(store.PermCustomers, "/facturation/services/"+refURL(*f.Service))
		if s, ok := ix.services[f.Service.String()]; ok {
			row.ServiceName = firstNonEmpty(s.Name, s.Product, f.Service.String())
		}
	}
	if f.Server != nil {
		if s, ok := ix.servers[f.Server.String()]; ok {
			row.ServerName = firstNonEmpty(s.Name, f.Server.String())
			row.ServerURL = ix.link(store.PermInfra, "/infra/serveurs/"+refURL(*f.Server))
		} else {
			for _, vm := range ix.inv.VMs {
				if vm.Ref == *f.Server {
					row.ServerName = firstNonEmpty(vm.Name, vm.Ref.ID)
				}
			}
			row.ServerURL = ix.link(store.PermInfra, "/infra/nodes?q="+url.QueryEscape(f.Server.ID))
		}
	}
	if f.Node != nil {
		row.NodeURL = ix.link(store.PermInfra, "/infra/nodes")
		if n, ok := ix.nodes[f.Node.String()]; ok {
			row.NodeName = firstNonEmpty(n.Name, n.FQDN, f.Node.String())
			row.NodeURL = ix.link(store.PermInfra, "/infra/serveurs?node="+url.QueryEscape(f.Node.String()))
		}
	}
	if f.DNS != nil {
		for _, ip := range ix.inv.IPs {
			if ip.Ref == *f.DNS {
				row.DNSName = firstNonEmpty(ip.Label, ip.Addr.String())
			}
		}
		row.DNSURL = ix.link(store.PermNetwork, "/reseau?q="+url.QueryEscape(row.DNSName))
	}
	row.ExplainURL = ix.explainURL(f)
	return row
}

func (ix *index) findingRows(fs []drift.Finding) []findingRow {
	out := make([]findingRow, len(fs))
	for i, f := range fs {
		out[i] = ix.findingRow(f)
	}
	sort.SliceStable(out, func(i, j int) bool { return sevRank(out[i].Severity) < sevRank(out[j].Severity) })
	return out
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// --- filters and pagination -----------------------------------------------

type option struct {
	Value    string
	Label    string
	Selected bool
}

func options(current string, pairs ...string) []option {
	out := make([]option, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, option{Value: pairs[i], Label: pairs[i+1], Selected: pairs[i] == current})
	}
	return out
}

// sourceOptions lists the sources of one kind ("" = all kinds).
func (ix *index) sourceOptions(current string, kinds ...core.Kind) []option {
	out := []option{{Value: "", Label: "Toutes les sources", Selected: current == ""}}
	for _, s := range ix.inv.Sources {
		keep := len(kinds) == 0
		for _, k := range kinds {
			keep = keep || s.Kind == k
		}
		if keep {
			out = append(out, option{Value: s.Name, Label: s.Name + " · " + systemLabel(s.System), Selected: current == s.Name})
		}
	}
	return out
}

type pager struct {
	Total, Page, Pages, From, To int
	Prev, Next                   string
}

// paginate cuts n items into pages of size and returns the bounds.
func paginate(r *http.Request, n, size int) (pager, int, int) {
	p := pager{Total: n, Pages: (n + size - 1) / size}
	if p.Pages == 0 {
		p.Pages = 1
	}
	p.Page, _ = strconv.Atoi(r.URL.Query().Get("page"))
	if p.Page < 1 {
		p.Page = 1
	}
	if p.Page > p.Pages {
		p.Page = p.Pages
	}
	lo := (p.Page - 1) * size
	hi := min(lo+size, n)
	if n > 0 {
		p.From, p.To = lo+1, hi
	}
	if p.Page > 1 {
		p.Prev = withQuery(r.URL, "page", strconv.Itoa(p.Page-1))
	}
	if p.Page < p.Pages {
		p.Next = withQuery(r.URL, "page", strconv.Itoa(p.Page+1))
	}
	return p, lo, hi
}

// withQuery returns the current path and query with one key replaced.
func withQuery(u *url.URL, key, value string) string {
	q := u.Query()
	if value == "" {
		q.Del(key)
	} else {
		q.Set(key, value)
	}
	if enc := q.Encode(); enc != "" {
		return u.Path + "?" + enc
	}
	return u.Path
}

func contains(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(haystack), needle)
}

// indexCache keeps what every page works out from the latest inventory: with
// the entries typed in the console, then its index and its anomalies. It
// lasts until another inventory is saved or a setting changes.
type indexCache struct {
	mu   sync.Mutex
	read *core.Inventory // as stored; keeping it makes SameAs safe
	st   *settings.State // replaced as a whole by each change
	inv  *core.Inventory
	ix   *index // of inv, once asked for
}

func (c *indexCache) complete(read *core.Inventory, s *Server) *core.Inventory {
	var st *settings.State
	if s.Settings != nil {
		st = s.Settings.State()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.read == nil || c.st != st || !c.read.SameAs(read) {
		c.read, c.st, c.inv, c.ix = read, st, s.withManual(read), nil
	}
	return c.inv
}

// indexOf gives an index of its own to the caller, on maps and lists that
// all share and nobody changes.
func (s *Server) indexOf(inv *core.Inventory) *index {
	c := &s.indexes
	c.mu.Lock()
	defer c.mu.Unlock()
	if inv != c.inv { // an older one, or just replaced
		return newIndex(inv)
	}
	if c.ix == nil {
		c.ix = newIndex(inv)
	}
	ix := *c.ix
	return &ix
}

func (s *Server) latestIndex(ctx context.Context) (*index, error) {
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return nil, err
	}
	return s.indexOf(inv), nil
}
