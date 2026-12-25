package core

// SourceStats holds the counters shown by `cairn stats`.
type SourceStats struct {
	Source           string                `json:"source"`
	System           string                `json:"system"`
	OK               bool                  `json:"ok"`
	Customers        int                   `json:"customers,omitempty"`
	Services         int                   `json:"services,omitempty"`
	ServicesByStatus map[ServiceStatus]int `json:"services_by_status,omitempty"`
	Servers          int                   `json:"servers,omitempty"`
	ServersSuspended int                   `json:"servers_suspended,omitempty"`
	Nodes            int                   `json:"nodes,omitempty"`
	AllocationsUsed  int                   `json:"allocations_used,omitempty"`
	AllocationsTotal int                   `json:"allocations_total,omitempty"`
	Zones            int                   `json:"zones,omitempty"`
	DNSRecords       int                   `json:"dns_records,omitempty"`
	Tunnels          int                   `json:"tunnels,omitempty"`
	TunnelsHealthy   int                   `json:"tunnels_healthy,omitempty"`
	NodesOnline      int                   `json:"nodes_online,omitempty"`
	VMs              int                   `json:"vms,omitempty"`
	VMsRunning       int                   `json:"vms_running,omitempty"`
	Containers       int                   `json:"containers,omitempty"`
	ContainersRun    int                   `json:"containers_running,omitempty"`
	Backups          int                   `json:"backups,omitempty"`
	BackupBytes      int64                 `json:"backup_bytes,omitempty"`
	Tickets          int                   `json:"tickets,omitempty"`
}

type Stats struct {
	Sources       []SourceStats `json:"sources"`
	LinksSafe     int           `json:"links_safe"`
	LinksProbable int           `json:"links_probable"`
}

// ComputeStats derives per-source counters from an inventory.
func ComputeStats(inv *Inventory) Stats {
	idx := make(map[string]*SourceStats)
	var out Stats
	for _, s := range inv.Sources {
		out.Sources = append(out.Sources, SourceStats{Source: s.Name, System: s.System, OK: s.OK, Tickets: s.Tickets})
	}
	for i := range out.Sources {
		idx[out.Sources[i].Source] = &out.Sources[i]
	}
	get := func(r SourceRef) *SourceStats {
		if s, ok := idx[r.Instance]; ok {
			return s
		}
		out.Sources = append(out.Sources, SourceStats{Source: r.Instance, System: r.System, OK: true})
		// re-index after append (slice may move)
		for i := range out.Sources {
			idx[out.Sources[i].Source] = &out.Sources[i]
		}
		return idx[r.Instance]
	}
	for _, c := range inv.Customers {
		get(c.Ref).Customers++
	}
	for _, s := range inv.Services {
		st := get(s.Ref)
		st.Services++
		if st.ServicesByStatus == nil {
			st.ServicesByStatus = map[ServiceStatus]int{}
		}
		st.ServicesByStatus[s.Status]++
	}
	for _, s := range inv.Servers {
		st := get(s.Ref)
		st.Servers++
		if s.Suspended {
			st.ServersSuspended++
		}
	}
	for _, n := range inv.Nodes {
		st := get(n.Ref)
		st.Nodes++
		st.AllocationsUsed += n.AllocationsUsed
		st.AllocationsTotal += n.AllocationsTotal
		if n.Status == "online" {
			st.NodesOnline++
		}
	}
	for _, b := range inv.Backups {
		st := get(b.Ref)
		st.Backups++
		st.BackupBytes += b.Size
	}
	for _, v := range inv.VMs {
		if v.Template {
			continue
		}
		st := get(v.Ref)
		running := v.Status == "running"
		if v.Kind == "lxc" {
			st.Containers++
			if running {
				st.ContainersRun++
			}
		} else {
			st.VMs++
			if running {
				st.VMsRunning++
			}
		}
	}
	for _, z := range inv.Zones {
		get(z.Ref).Zones++
	}
	for _, r := range inv.IPs {
		get(r.Ref).DNSRecords++
	}
	for _, r := range inv.Records {
		get(r.Ref).DNSRecords++
	}
	for _, tu := range inv.Tunnels {
		st := get(tu.Ref)
		st.Tunnels++
		if tu.Status == "healthy" {
			st.TunnelsHealthy++
		}
	}
	for _, l := range inv.Links {
		if l.Safe() {
			out.LinksSafe++
		} else {
			out.LinksProbable++
		}
	}
	return out
}
