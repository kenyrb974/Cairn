package core

import "slices"

// LinkVMs ties services to the VM or container each one is: a VPS. Only a
// person says so, with the mapping: a name proves nothing, and a VM is often
// the machine of the hoster. A VM given to two services, or that carries the
// servers of a panel, is nobody's.
//
// These links are kept apart from Links, which lead to panel servers.
func LinkVMs(inv *Inventory, mapping Mapping) []Link {
	free := map[string]VM{}
	for _, v := range RentableVMs(inv) {
		free[v.Ref.String()] = v
	}
	claims := map[string]int{}
	var out []Link
	for _, s := range inv.Services {
		if v, ok := free[mapping[s.Ref.String()]]; ok {
			claims[v.Ref.String()]++
			out = append(out, Link{Service: s.Ref, Server: v.Ref, Method: LinkMapping})
		}
	}
	return slices.DeleteFunc(out, func(l Link) bool { return claims[l.Server.String()] > 1 })
}

// RentableVMs leaves out the templates, and the VMs that carry a panel node.
func RentableVMs(inv *Inventory) []VM {
	carries := map[SourceRef]bool{}
	for _, n := range inv.Nodes {
		if v, ok := NodeVM(n, inv.VMs); ok && n.Ref.System != v.Ref.System {
			carries[v.Ref] = true
		}
	}
	var out []VM
	for _, v := range inv.VMs {
		if !v.Template && !carries[v.Ref] {
			out = append(out, v)
		}
	}
	return out
}

// VPS finds a VM that is the service of a customer.
func (inv *Inventory) VPS(ref string) (VM, bool) {
	if !slices.ContainsFunc(inv.VMLinks, func(l Link) bool { return l.Server.String() == ref }) {
		return VM{}, false
	}
	i := slices.IndexFunc(inv.VMs, func(v VM) bool { return v.Ref.String() == ref })
	if i < 0 {
		return VM{}, false
	}
	return inv.VMs[i], true
}
