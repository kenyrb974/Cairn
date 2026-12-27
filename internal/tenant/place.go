package tenant

import (
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Where a service runs: enough to tell that an incident reaches it, and
// nothing that names a machine. The index only holds hashes.

func placeKey(ref string) string { return Hash("place|" + ref)[:16] }

// places are the server of a service and all it needs to run: its node,
// the VM of this node, the host of this VM.
type places struct {
	nodes map[string]core.Node
	vms   map[string]core.VM
	all   []core.VM
}

func newPlaces(inv *core.Inventory) places {
	p := places{nodes: map[string]core.Node{}, vms: map[string]core.VM{}, all: inv.VMs}
	for _, n := range inv.Nodes {
		p.nodes[n.Ref.String()] = n
	}
	for _, v := range inv.VMs {
		p.vms[v.Ref.String()] = v
	}
	return p
}

// of server, nil when none is known, and of the machine typed with the
// service, "" for none.
func (p places) of(server *core.Server, host string) []string {
	var out []string
	add := func(ref string) {
		if k := placeKey(ref); !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	if server != nil {
		add(server.Ref.String())
		if server.NodeID != "" {
			p.climb(core.SourceRef{System: server.Ref.System, Instance: server.Ref.Instance, ID: server.NodeID}.String(), add)
		}
	}
	if host != "" {
		p.climb(host, add)
	}
	return out
}

func (p places) climb(ref string, add func(string)) {
	add(ref)
	vm, ok := p.vms[ref]
	if n, isNode := p.nodes[ref]; !ok && isNode {
		if vm, ok = core.NodeVM(n, p.all); ok {
			add(vm.Ref.String())
		}
	}
	if !ok {
		return
	}
	for _, n := range p.nodes {
		if n.Ref.System == vm.Ref.System && n.Ref.Instance == vm.Ref.Instance && n.Name == vm.NodeName {
			add(n.Ref.String())
		}
	}
}

// Hit lists the services of the view that need one of these machines or
// servers. over is when the trouble ended, nil when it has not: a service
// made since was never concerned.
func (v *View) Hit(refs []string, over *time.Time) []Service {
	if v == nil || len(refs) == 0 {
		return nil
	}
	var out []Service
	for _, s := range v.Services {
		if over != nil && s.since.After(*over) {
			continue
		}
		if slices.ContainsFunc(refs, func(ref string) bool { return slices.Contains(s.places, placeKey(ref)) }) {
			out = append(out, s)
		}
	}
	return out
}
