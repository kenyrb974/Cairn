package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

const mapPath = "/infra/carte"

// What runs on what: a hypervisor carries VMs, a VM may be a panel node, a
// panel node carries the servers of customers. The link between a node and
// its VM is their name (core.NodeVM), never a guess.

func (ix *index) vm(ref core.SourceRef) (core.VM, bool) {
	if i := slices.IndexFunc(ix.inv.VMs, func(v core.VM) bool { return v.Ref == ref && !v.Template }); i >= 0 {
		return ix.inv.VMs[i], true
	}
	return core.VM{}, false
}

// machine finds a node, or a VM shown as one.
func (ix *index) machine(ref string) (core.Node, bool) {
	if n, ok := ix.nodes[ref]; ok {
		return n, true
	}
	for _, v := range ix.inv.VMs {
		if v.Ref.String() == ref && !v.Template {
			return core.Node{Ref: v.Ref, Name: v.Name}, true
		}
	}
	return core.Node{}, false
}

// depend is one machine of the map, with what is known of it now.
type depend struct {
	Ref       core.SourceRef
	Name      string
	Kind      string // "Hôte", "VM", "Conteneur", "Node de panel" or "Machine"
	State     string // "" when nothing says it
	Tone      string
	Depth     int // on the map
	Servers   int
	Customers int
	Load      bool // short of something, or soon
	Backup    bool // late or failed
	Disk      bool // failing or worn out
	Incidents int  // open
}

func (ix *index) dependOf(n core.Node) depend {
	d := depend{Ref: n.Ref, Name: firstNonEmpty(n.Name, n.FQDN, n.Ref.ID), Kind: "Node de panel"}
	d.Disk = slices.ContainsFunc(ix.findings[n.Ref.String()], func(f drift.Finding) bool { return f.Disk != "" })
	if v, ok := ix.vm(n.Ref); ok {
		d.Kind, d.State, d.Tone = "VM", "Arrêtée", "bad"
		if v.Kind == "lxc" {
			d.Kind = "Conteneur"
		}
		if v.Status == "running" {
			d.State, d.Tone = "En marche", "ok"
		}
		return d
	}
	switch {
	case n.Ref.Manual():
		d.Kind = "Machine"
	case ix.kinds[n.Ref.Instance] == core.KindHypervisor:
		d.Kind, d.State, d.Tone = "Hôte", "Hors ligne", "bad"
		if n.Status == "online" {
			d.State, d.Tone = "En ligne", "ok"
		}
	case n.Maintenance:
		d.State, d.Tone = "En maintenance", "warn"
	}
	return d
}

func (ix *index) hostOf(v core.VM) (core.Node, bool) {
	i := slices.IndexFunc(ix.inv.Nodes, func(n core.Node) bool {
		return n.Ref.System == v.Ref.System && n.Ref.Instance == v.Ref.Instance && n.Name == v.NodeName
	})
	if i < 0 {
		return core.Node{}, false
	}
	return ix.inv.Nodes[i], true
}

// above lists what a machine needs to run, the nearest first.
func (ix *index) above(n core.Node) []depend {
	var out []depend
	v, ok := ix.vm(n.Ref)
	if !ok && ix.kinds[n.Ref.Instance] == core.KindPanel {
		if v, ok = core.NodeVM(n, ix.inv.VMs); ok {
			out = append(out, ix.dependOf(core.Node{Ref: v.Ref, Name: v.Name}))
		}
	}
	if ok {
		if host, found := ix.hostOf(v); found {
			out = append(out, ix.dependOf(host))
		}
	}
	return out
}

// under lists what runs on a machine and carries servers itself.
func (ix *index) under(n core.Node, hit []core.Node) []depend {
	var out []depend
	if _, isVM := ix.vm(n.Ref); !isVM && ix.kinds[n.Ref.Instance] == core.KindHypervisor {
		for _, v := range ix.inv.VMs {
			if v.Ref.Instance == n.Ref.Instance && v.NodeName == n.Name && !v.Template {
				out = append(out, ix.dependOf(core.Node{Ref: v.Ref, Name: v.Name}))
			}
		}
	}
	for _, x := range hit {
		if x.Ref != n.Ref {
			out = append(out, ix.dependOf(x))
		}
	}
	return out
}

// dependencies is the whole map, each machine right after the one it runs
// on. Panel nodes without a known VM come last.
func (ix *index) dependencies() []depend {
	var out []depend
	late := map[string]bool{}
	for _, c := range ix.findCoverage(nil) {
		late[c.Target.String()] = c.State == "failed" || c.State == "stale"
	}
	placed := map[string]bool{}
	add := func(n core.Node, depth int) {
		d, hit := ix.dependOf(n), ix.impact(n)
		d.Depth, d.Servers, d.Customers, d.Backup = depth, hit.Servers, hit.Customers, late[n.Ref.String()]
		out = append(out, d)
		placed[n.Ref.String()] = true
	}
	carried := map[string][]core.Node{} // by VM
	for _, n := range ix.inv.Nodes {
		if ix.kinds[n.Ref.Instance] == core.KindPanel {
			if v, ok := core.NodeVM(n, ix.inv.VMs); ok {
				carried[v.Ref.String()] = append(carried[v.Ref.String()], n)
			}
		}
	}
	addVM := func(v core.VM, depth int) {
		add(core.Node{Ref: v.Ref, Name: v.Name}, depth)
		for _, n := range carried[v.Ref.String()] {
			add(n, depth+1)
		}
	}
	for _, host := range ix.inv.Nodes {
		if ix.kinds[host.Ref.Instance] != core.KindHypervisor {
			continue
		}
		add(host, 0)
		for _, v := range ix.inv.VMs {
			if on, ok := ix.hostOf(v); ok && on.Ref == host.Ref && !v.Template {
				addVM(v, 1)
			}
		}
	}
	for _, v := range ix.inv.VMs {
		if !v.Template && !placed[v.Ref.String()] {
			addVM(v, 0)
		}
	}
	for _, n := range ix.inv.Nodes {
		if !placed[n.Ref.String()] {
			add(n, 0)
		}
	}
	return out
}

// mark adds the load and the open incidents to machines.
func mark(list []depend, watch []metrics.Warning, incidents []noticeRow) {
	for i, d := range list {
		list[i].Load = slices.ContainsFunc(watch, func(w metrics.Warning) bool { return w.Ref == d.Ref })
		for _, n := range incidents {
			if n.Open && slices.Contains(n.Machines, d.Ref.String()) {
				list[i].Incidents++
			}
		}
	}
}

// machineIncidents are the notices about some machines, those in progress
// first. Nothing for an account that may not read them, or when they
// cannot be read: the page is useful without them.
func (s *Server) machineIncidents(r *http.Request, about func(ref string) bool) []noticeRow {
	if !viewerOf(r).CanRead(store.PermStatus) {
		return nil
	}
	b, err := s.board(r.Context())
	if err != nil {
		s.Logf("web: annonces: %v", err)
		return nil
	}
	var open, closed []noticeRow
	for _, n := range b.Notices {
		if !slices.ContainsFunc(n.Machines, about) {
			continue
		}
		if row := b.row(n, s.Now()); row.Open {
			open = append(open, row)
		} else if len(closed) < 10 {
			closed = append(closed, row)
		}
	}
	return append(open, closed...)
}

func (s *Server) dependMap(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	list := ix.dependencies()
	mark(list, s.usageWarnings(r), s.machineIncidents(r, func(string) bool { return true }))
	s.render(w, r, http.StatusOK, "map", view{Title: "Carte des dépendances", Nav: "infrastructure", Snapshot: snap,
		Crumbs: []crumb{{"Machines", "/infra/nodes"}}, Data: list})
}

// machineData is the page of a machine: who it hits, what it runs on, and
// what is known to be wrong around it.
func (s *Server) machineData(r *http.Request, ix *index, n core.Node) impactData {
	d := ix.impact(n)
	d.Above, d.Under = ix.above(n), ix.under(n, d.Nodes)
	refs := map[string]bool{n.Ref.String(): true}
	for _, x := range slices.Concat(d.Above, d.Under) {
		refs[x.Ref.String()] = true
	}
	d.Incidents = s.machineIncidents(r, func(ref string) bool { return refs[ref] })
	watch := s.usageWarnings(r)
	mark(d.Above, watch, d.Incidents)
	mark(d.Under, watch, d.Incidents)
	s.machineNames(r, ix, &d)
	ix.machineBackups(&d)
	d.Watch = warningsOf(watch, metrics.Sample{Ref: n.Ref})
	if d.VM != nil || ix.kinds[n.Ref.Instance] == core.KindHypervisor {
		d.Measured = s.measured(r, n.Ref)
		vm, isVPS := ix.inv.VPS(n.Ref.String())
		d.Restart = isVPS && vm.Restart && viewerOf(r).CanWrite(store.PermInfra)
	}
	return d
}

// machineNames lists the hostnames that stop with a machine, those to check
// first. A name whose address several servers share counts when all of them
// are on it.
func (s *Server) machineNames(r *http.Request, ix *index, d *impactData) {
	on := map[string]bool{d.Node.Ref.String(): true}
	for _, n := range d.Nodes {
		on[n.Ref.String()] = true
	}
	for _, row := range d.Rows {
		on[row.Ref.String()] = true
	}
	carried := func(ref core.SourceRef) bool { return on[ref.String()] }
	rows := s.hostsWhere(r, ix, func(h hostRow) bool {
		if h.Node != nil && carried(*h.Node) || h.Server != nil && carried(*h.Server) {
			return true
		}
		return h.Server == nil && len(h.Candidates) > 0 && !slices.ContainsFunc(h.Candidates, func(c core.SourceRef) bool { return !carried(c) })
	})
	rows = filterHosts(rows, nil)
	d.HostTotal, d.Hosts = len(rows), rows[:min(len(rows), machineNamesMax)]
}

const machineNamesMax = 50

// machineBackups lists the backups of the machine and of the VM it runs on,
// then what is late or failed on it.
func (ix *index) machineBackups(d *impactData) {
	own, on := map[string]bool{d.Node.Ref.String(): true}, map[string]bool{}
	for _, x := range d.Above {
		own[x.Ref.String()] = true
	}
	for _, x := range d.Under {
		on[x.Ref.String()] = true
	}
	for _, row := range d.Rows {
		on[row.Ref.String()] = true
	}
	for _, c := range ix.findCoverage(nil) {
		ref := c.Target.String()
		if !own[ref] && !on[ref] || c.State == "uncovered" {
			continue
		}
		d.Checked++
		if own[ref] || c.State != "ok" {
			d.Backups = append(d.Backups, c)
		}
	}
}

const maxNoticeMachines = 100

// noticeMachines reads the machines of a form or an address: known ones
// only, for an account that may see them.
func (s *Server) noticeMachines(r *http.Request, inv *core.Inventory, refs []string) []option {
	if inv == nil || !viewerOf(r).CanRead(store.PermInfra) {
		return nil
	}
	ix := s.indexOf(inv)
	var out []option
	for _, ref := range refs {
		if n, ok := ix.machine(ref); ok && len(out) < maxNoticeMachines && !slices.ContainsFunc(out, func(o option) bool { return o.Value == ref }) {
			out = append(out, option{Value: ref, Label: firstNonEmpty(n.Name, n.FQDN, n.Ref.ID), Selected: true})
		}
	}
	return out
}

// otherMachines are those that can be added to a notice.
func (s *Server) otherMachines(r *http.Request, inv *core.Inventory, chosen []option) []option {
	if inv == nil || !viewerOf(r).CanRead(store.PermInfra) {
		return nil
	}
	var out []option
	add := func(ref core.SourceRef, name string) {
		o := option{Value: ref.String(), Label: name + " · " + ref.Instance}
		if !slices.ContainsFunc(chosen, func(c option) bool { return c.Value == o.Value }) {
			out = append(out, o)
		}
	}
	for _, n := range inv.Nodes {
		add(n.Ref, firstNonEmpty(n.Name, n.FQDN, n.Ref.ID))
	}
	for _, v := range inv.VMs {
		if !v.Template {
			add(v.Ref, firstNonEmpty(v.Name, v.Ref.ID))
		}
	}
	return out
}

// componentMachines are the machines that some lines of the status page
// measure, by the ids of these lines.
func componentMachines(inv *core.Inventory, list []status.Component, ids []string) []string {
	if inv == nil {
		return nil
	}
	ix := newIndex(inv)
	var out []string
	for _, c := range list {
		if kind, ref, _ := strings.Cut(c.Target, ":"); (kind == "node" || kind == "vm") && slices.Contains(ids, c.ID) && !slices.Contains(out, ref) {
			if _, ok := ix.machine(ref); ok {
				out = append(out, ref)
			}
		}
	}
	return out
}

// componentsOf are the lines of the status page that measure a machine, or
// something that runs on it.
func componentsOf(inv *core.Inventory, list []status.Component, machines []option) []string {
	ix := newIndex(inv)
	targets := map[string]bool{}
	for _, m := range machines {
		n, _ := ix.machine(m.Value)
		targets[m.Value] = true
		for _, d := range ix.under(n, ix.impact(n).Nodes) {
			targets[d.Ref.String()] = true
		}
	}
	var out []string
	for _, c := range list {
		if kind, ref, _ := strings.Cut(c.Target, ":"); (kind == "node" || kind == "vm") && targets[ref] {
			out = append(out, c.ID)
		}
	}
	return out
}
