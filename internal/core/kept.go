package core

import (
	"fmt"
	"slices"
	"time"
)

// Kept is what the sources in error said the last time they answered, as
// SourceInfo.KeptAt dates it. It is there to be shown (see Known): nothing
// is decided, compared or changed from it.
type Kept struct {
	Customers     []Customer   `json:"customers,omitempty"`
	Services      []Service    `json:"services,omitempty"`
	Servers       []Server     `json:"servers,omitempty"`
	Nodes         []Node       `json:"nodes,omitempty"`
	IPs           []IPRecord   `json:"ips,omitempty"`
	Records       []DNSRecord  `json:"records,omitempty"`
	Zones         []Zone       `json:"zones,omitempty"`
	Tunnels       []Tunnel     `json:"tunnels,omitempty"`
	VMs           []VM         `json:"vms,omitempty"`
	Backups       []Backup     `json:"backups,omitempty"`
	UnreadBackups []BackupHint `json:"unread_backups,omitempty"`
	// Links the inventory would have with all this.
	Links   []Link `json:"links,omitempty"`
	VMLinks []Link `json:"vm_links,omitempty"`
}

const (
	// keepFor is how long the word of a silent source is still shown.
	keepFor = 30 * 24 * time.Hour
	// doubtFor is how long a source that suddenly lists nothing is not
	// believed, when it had doubtFrom things or more.
	doubtFor  = 24 * time.Hour
	doubtFrom = 5
)

// Keep completes inv, just collected, with what prev knew of the sources in
// error. mapping is the one given to Collect.
func Keep(inv, prev *Inventory, mapping Mapping) {
	if prev == nil {
		return
	}
	before := map[string]SourceInfo{}
	for _, s := range prev.Sources {
		before[s.Name] = s
	}
	shown := prev.Known()
	silent := map[string]bool{} // whether prev had it from an older reading
	for i := range inv.Sources {
		s := &inv.Sources[i]
		old, ok := before[s.Name]
		if !ok || old.System != s.System || s.Kind == KindManual {
			continue
		}
		at := old.KeptAt
		if old.OK {
			at = prev.CollectedAt
		}
		if at.IsZero() || inv.CollectedAt.Sub(at) > keepFor {
			continue
		}
		if s.OK {
			n := countOf(shown, s.Name)
			if n < doubtFrom || countOf(inv, s.Name) > 0 || inv.CollectedAt.Sub(at) > doubtFor || s.System == SystemExtension {
				continue
			}
			s.OK = false
			inv.Errors = append(inv.Errors, CollectError{Source: s.Name, Err: fmt.Sprintf(
				"la source répond, mais ne donne plus rien, alors qu'elle donnait %d éléments. Si c'est voulu, Cairn le croira au bout de 24 h", n)})
		}
		s.KeptAt = at
		silent[s.Name] = !old.OK
	}
	if len(silent) == 0 {
		return
	}
	// A source that is no longer believed no longer settles whose server it is.
	inv.Links, inv.VMLinks = links(inv, mapping)
	k := &Kept{}
	older := prev.Kept
	if older == nil {
		older = &Kept{}
	}
	k.Customers = pick(silent, prev.Customers, older.Customers, func(v Customer) string { return v.Ref.Instance })
	k.Services = pick(silent, prev.Services, older.Services, func(v Service) string { return v.Ref.Instance })
	k.Servers = pick(silent, prev.Servers, older.Servers, func(v Server) string { return v.Ref.Instance })
	k.Nodes = pick(silent, prev.Nodes, older.Nodes, func(v Node) string { return v.Ref.Instance })
	k.IPs = pick(silent, prev.IPs, older.IPs, func(v IPRecord) string { return v.Ref.Instance })
	k.Records = pick(silent, prev.Records, older.Records, func(v DNSRecord) string { return v.Ref.Instance })
	k.Zones = pick(silent, prev.Zones, older.Zones, func(v Zone) string { return v.Ref.Instance })
	k.Tunnels = pick(silent, prev.Tunnels, older.Tunnels, func(v Tunnel) string { return v.Ref.Instance })
	k.VMs = pick(silent, prev.VMs, older.VMs, func(v VM) string { return v.Ref.Instance })
	k.Backups = pick(silent, prev.Backups, older.Backups, func(v Backup) string { return v.Ref.Instance })
	k.UnreadBackups = pick(silent, prev.UnreadBackups, older.UnreadBackups, func(v BackupHint) string { return v.Instance })
	inv.Kept = k

	all := inv.Known()
	all.Links, all.VMLinks = links(all, mapping)
	k.Links = without(all.Links, func(l Link) bool { return slices.Contains(inv.Links, l) })
	k.VMLinks = without(all.VMLinks, func(l Link) bool { return slices.Contains(inv.VMLinks, l) })
}

// pick takes, for each silent source, what the previous reading had of it.
func pick[T any](silent map[string]bool, last, older []T, source func(T) string) []T {
	var out []T
	for _, v := range last {
		if was, ok := silent[source(v)]; ok && !was {
			out = append(out, v)
		}
	}
	for _, v := range older {
		if silent[source(v)] {
			out = append(out, v)
		}
	}
	return out
}

func countOf(inv *Inventory, source string) (n int) {
	count := func(r SourceRef) {
		if r.Instance == source {
			n++
		}
	}
	for _, v := range inv.Customers {
		count(v.Ref)
	}
	for _, v := range inv.Services {
		count(v.Ref)
	}
	for _, v := range inv.Servers {
		count(v.Ref)
	}
	for _, v := range inv.Nodes {
		count(v.Ref)
	}
	for _, v := range inv.VMs {
		count(v.Ref)
	}
	for _, v := range inv.Zones {
		count(v.Ref)
	}
	return n
}

// Known is the inventory to show: with what the sources in error said the
// last time they answered. They are still in error in it. The receiver,
// which only holds what was read, is what decisions are made from.
func (inv *Inventory) Known() *Inventory {
	k := inv.Kept
	if k == nil {
		return inv
	}
	if inv.known != nil {
		return inv.known
	}
	out := *inv
	out.Kept = nil
	out.Customers = slices.Concat(inv.Customers, k.Customers)
	out.Services = slices.Concat(inv.Services, k.Services)
	out.Servers = slices.Concat(inv.Servers, k.Servers)
	out.Nodes = slices.Concat(inv.Nodes, k.Nodes)
	out.IPs = slices.Concat(inv.IPs, k.IPs)
	out.Records = slices.Concat(inv.Records, k.Records)
	out.Zones = slices.Concat(inv.Zones, k.Zones)
	out.Tunnels = slices.Concat(inv.Tunnels, k.Tunnels)
	out.VMs = slices.Concat(inv.VMs, k.VMs)
	out.Backups = slices.Concat(inv.Backups, k.Backups)
	out.UnreadBackups = slices.Concat(inv.UnreadBackups, k.UnreadBackups)
	out.Warnings = slices.Clone(inv.Warnings)
	yieldDomains(&out)
	linked := map[string]bool{}
	for _, l := range k.Links {
		linked[l.Service.String()] = true
	}
	out.Links = append(without(inv.Links, func(l Link) bool { return linked[l.Service.String()] }), k.Links...)
	out.VMLinks = slices.Concat(inv.VMLinks, k.VMLinks)
	LinkBackups(&out)
	return &out
}
