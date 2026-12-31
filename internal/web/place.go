package web

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// PlaceMeters wraps the meters that name machines without knowing the
// inventory, so that their measures go to the machines Cairn has.
func (s *Server) PlaceMeters(all map[string]core.Meter) map[string]core.Meter {
	out := map[string]core.Meter{}
	for name, m := range all {
		out[name] = placed{m, s}
	}
	return out
}

type placed struct {
	core.Meter
	s *Server
}

func (p placed) Usage(ctx context.Context) ([]core.Usage, error) {
	list, err := p.Meter.Usage(ctx)
	if err != nil || !slices.ContainsFunc(list, func(u core.Usage) bool { return u.Aliases != nil }) {
		return list, err
	}
	inv, _, err := p.s.loadInventory(ctx)
	if err != nil {
		return nil, err // under their own names, the measures would start other histories
	}
	if inv != nil {
		placeUsage(list, inv)
	}
	return list, nil
}

// StopCause asks the system behind, which the wrapper would hide.
func (p placed) StopCause(ctx context.Context, ref core.SourceRef, from, to time.Time) (core.StopCause, error) {
	if sr, ok := p.Meter.(core.StopReader); ok {
		return sr.StopCause(ctx, ref, from, to)
	}
	return "", core.ErrNotMine
}

// placeUsage gives to the machines of the inventory the measures that name
// them, and to their disks the name Cairn uses. The measures are extra: what
// Proxmox or a panel says of the same machine wins.
func placeUsage(list []core.Usage, inv *core.Inventory) {
	name := map[string]string{} // as its system calls it, to that of Cairn
	taken := map[core.SourceRef]bool{}
	for i := range list {
		u := &list[i]
		if u.Aliases == nil {
			continue
		}
		ref, kind, label, ok := machineCalled(inv, u.Aliases)
		if !ok || taken[ref] {
			continue // two that claim one machine: the second keeps its own name
		}
		taken[ref] = true
		name[u.Name] = label
		u.Ref, u.Kind, u.Name, u.Extra = ref, kind, label, true
	}
	for i := range list {
		if n, ok := name[list[i].Host]; ok && list[i].Kind == core.UsageStorage {
			list[i].Host = n
		}
	}
}

// machineCalled finds the only machine with one of these names or
// addresses. A guest and the panel node on it are one machine with two
// entries: the hypervisor knows more about it.
func machineCalled(inv *core.Inventory, aliases []string) (ref core.SourceRef, kind, name string, ok bool) {
	short := func(s string) string { s, _, _ = strings.Cut(s, "."); return s }
	is := func(names ...string) bool {
		return slices.ContainsFunc(aliases, func(a string) bool {
			return a != "" && a != "localhost" && slices.ContainsFunc(names, func(n string) bool {
				return n != "" && (strings.EqualFold(a, n) || !isIP(a) && !isIP(n) && strings.EqualFold(short(a), short(n)))
			})
		})
	}
	type found struct {
		ref        core.SourceRef
		kind, name string
	}
	var hosts, guests, others []found
	for _, n := range inv.Nodes {
		if !is(n.Name, n.FQDN) {
			continue
		}
		f := found{n.Ref, core.UsageNode, firstNonEmpty(n.Name, n.FQDN, n.Ref.ID)}
		if n.Ref.System == "proxmox" || n.Ref.Manual() {
			hosts = append(hosts, f)
		} else {
			others = append(others, f)
		}
	}
	for _, v := range inv.VMs {
		if v.Template || !is(v.Name) {
			continue
		}
		kind := core.UsageVM
		if v.Kind == "lxc" {
			kind = core.UsageContainer
		}
		guests = append(guests, found{v.Ref, kind, v.Name})
	}
	for _, l := range [][]found{hosts, guests, others} {
		if len(l) == 1 {
			return l[0].ref, l[0].kind, l[0].name, true
		}
		if len(l) > 1 {
			break
		}
	}
	return core.SourceRef{}, "", "", false
}

func isIP(s string) bool { _, err := netip.ParseAddr(s); return err == nil }
