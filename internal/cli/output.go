package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/kenyrb974/cairn/internal/core"
)

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printStats(w io.Writer, st core.Stats) {
	tw := tabwriter.NewWriter(w, 0, 2, 3, ' ', 0)
	for _, s := range st.Sources {
		label := fmt.Sprintf("%s (%s)", s.System, s.Source)
		if !s.OK {
			fmt.Fprintf(tw, "%s\tÉCHEC, voir les erreurs plus bas\n", label)
			continue
		}
		var parts []string
		if s.Customers > 0 {
			parts = append(parts, fmt.Sprintf("clients %d", s.Customers))
		}
		if s.Services > 0 {
			parts = append(parts, fmt.Sprintf("services %d (%s)", s.Services, byStatus(s.ServicesByStatus)))
		}
		if s.System == "proxmox" {
			parts = append(parts, fmt.Sprintf("nœuds %d (en ligne %d)", s.Nodes, s.NodesOnline))
			parts = append(parts, fmt.Sprintf("VM %d (en marche %d)", s.VMs, s.VMsRunning))
			parts = append(parts, fmt.Sprintf("conteneurs %d (en marche %d)", s.Containers, s.ContainersRun))
		} else if s.Servers > 0 || s.Nodes > 0 {
			parts = append(parts, fmt.Sprintf("serveurs %d (suspendus %d)", s.Servers, s.ServersSuspended))
			parts = append(parts, fmt.Sprintf("nœuds %d", s.Nodes))
			if s.AllocationsTotal > 0 {
				parts = append(parts, fmt.Sprintf("allocations %d / %d", s.AllocationsUsed, s.AllocationsTotal))
			}
		}
		if s.Zones > 0 || s.DNSRecords > 0 || s.Tunnels > 0 {
			parts = append(parts, fmt.Sprintf("zones %d", s.Zones))
			parts = append(parts, fmt.Sprintf("DNS A/AAAA %d", s.DNSRecords))
			parts = append(parts, fmt.Sprintf("tunnels %d (sains %d)", s.Tunnels, s.TunnelsHealthy))
		}
		if s.Backups > 0 {
			text := fmt.Sprintf("sauvegardes %d", s.Backups)
			if s.BackupBytes > 0 { // not every panel gives it
				text += " (" + humanBytes(s.BackupBytes) + ")"
			}
			parts = append(parts, text)
		}
		fmt.Fprintf(tw, "%s\t%s\n", label, strings.Join(parts, "\t"))
	}
	fmt.Fprintf(tw, "Liens\tsûrs %d\tprobables %d\n", st.LinksSafe, st.LinksProbable)
	tw.Flush()
}

func byStatus(m map[core.ServiceStatus]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, string(k))
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s %d", k, m[core.ServiceStatus(k)])
	}
	return strings.Join(parts, ", ")
}

func printInventory(w io.Writer, inv *core.Inventory) {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVEUR\tNOM\tEXTERNAL_ID\tPROPRIÉTAIRE\tNŒUD\tSUSPENDU\tIP")
	for _, s := range inv.Servers {
		ips := make([]string, len(s.IPs))
		for i, ip := range s.IPs {
			ips[i] = ip.String()
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%v\t%s\n", s.Ref, s.Name, dash(s.ExternalID), dash(s.OwnerEmail), s.NodeID, s.Suspended, strings.Join(ips, ","))
	}
	tw.Flush()
	if len(inv.Nodes) > 0 {
		fmt.Fprintln(w)
		tw = tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NŒUD\tNOM\tFQDN\tALLOCATIONS")
		for _, n := range inv.Nodes {
			ports := "-"
			if n.AllocationsTotal > 0 {
				ports = fmt.Sprintf("%d / %d", n.AllocationsUsed, n.AllocationsTotal)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", n.Ref, n.Name, n.FQDN, ports)
		}
		tw.Flush()
	}
}

func printErrors(w io.Writer, inv *core.Inventory) {
	if len(inv.Errors) == 0 {
		return
	}
	fmt.Fprintln(w, "\nSources en échec (inventaire incomplet) :")
	for _, e := range inv.Errors {
		fmt.Fprintf(w, "  %s : %s\n", e.Source, e.Err)
	}
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
