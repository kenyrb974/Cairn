package web

import (
	"net/url"
	"sort"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
)

// Filters shared by the console and the API, so both answer the same
// question the same way. Parameters are the same names in both.

func query(q url.Values) string { return strings.ToLower(strings.TrimSpace(q.Get("q"))) }

// findCustomers: q (name, email, id), source.
func (ix *index) findCustomers(qv url.Values) []core.Customer {
	q, src := query(qv), qv.Get("source")
	var out []core.Customer
	for _, c := range ix.inv.Customers {
		if src != "" && c.Ref.Instance != src {
			continue
		}
		if q != "" && !contains(c.Name+" "+c.Email+" "+c.Ref.ID, q) {
			continue
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// findServices: q, status, link (safe, probable, none, issues), source.
func (ix *index) findServices(qv url.Values) []serviceRow {
	q, status, link, src := query(qv), qv.Get("status"), qv.Get("link"), qv.Get("source")
	var rows []serviceRow
	for _, sv := range ix.inv.Services {
		if src != "" && sv.Ref.Instance != src {
			continue
		}
		if status != "" && string(sv.Status) != status {
			continue
		}
		row := ix.serviceRow(sv)
		if !matchLink(link, row.Link, row.Issues) {
			continue
		}
		if q != "" {
			hay := sv.Name + " " + sv.Product + " " + sv.CustomerEmail + " " + sv.Ref.ID
			if row.Customer != nil {
				hay += " " + row.Customer.Name
			}
			if !contains(hay, q) {
				continue
			}
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if (rows[i].Issues > 0) != (rows[j].Issues > 0) {
			return rows[i].Issues > 0
		}
		return rows[i].Ref.String() < rows[j].Ref.String()
	})
	return rows
}

func matchLink(want string, l *core.Link, issues int) bool {
	switch want {
	case "safe":
		return l != nil && l.Safe()
	case "probable":
		return l != nil && !l.Safe()
	case "none":
		return l == nil
	case "issues":
		return issues > 0
	}
	return true
}

// findServers: q, state (running, suspended), source, node (ref), link.
func (ix *index) findServers(qv url.Values) []serverRow {
	q, state, src, node, link := query(qv), qv.Get("state"), qv.Get("source"), qv.Get("node"), qv.Get("link")
	var rows []serverRow
	for _, sv := range ix.inv.Servers {
		if src != "" && sv.Ref.Instance != src {
			continue
		}
		if state == "running" && sv.Suspended || state == "suspended" && !sv.Suspended || state == "own" && sv.Own == nil {
			continue
		}
		row := ix.serverRow(sv)
		if node != "" && (row.Node == nil || row.Node.Ref.String() != node) {
			continue
		}
		if !matchLink(link, row.Link, row.Issues) {
			continue
		}
		if q != "" && !contains(sv.Name+" "+sv.OwnerEmail+" "+sv.Ref.ID+" "+sv.ExternalID+" "+sv.UUID+" "+joinIPs(sv.IPs), q) {
			continue
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if (rows[i].Issues > 0) != (rows[j].Issues > 0) {
			return rows[i].Issues > 0
		}
		return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name)
	})
	return rows
}

// findVMs: q, state (running, stopped, template), host. Templates only
// show with state=template.
func (ix *index) findVMs(qv url.Values) []core.VM {
	q, state, host := query(qv), qv.Get("state"), qv.Get("host")
	var vms []core.VM
	for _, vm := range ix.inv.VMs {
		if vm.Template != (state == "template") {
			continue
		}
		if state == "running" && vm.Status != "running" || state == "stopped" && vm.Status == "running" {
			continue
		}
		if host != "" && vm.NodeName != host {
			continue
		}
		if q != "" && !contains(vm.Name+" "+vm.Ref.ID, q) {
			continue
		}
		vms = append(vms, vm)
	}
	sort.SliceStable(vms, func(i, j int) bool {
		if (vms[i].Status == "running") != (vms[j].Status == "running") {
			return vms[i].Status != "running"
		}
		return vms[i].Name < vms[j].Name
	})
	return vms
}

// findDNS: q, zone, proxied (yes, no), issues=1.
func (ix *index) findDNS(qv url.Values) []dnsRow {
	q, zone, prox := query(qv), qv.Get("zone"), qv.Get("proxied")
	var rows []dnsRow
	for _, rec := range ix.inv.IPs {
		if zone != "" && rec.Zone != zone {
			continue
		}
		if prox == "yes" && !rec.Proxied || prox == "no" && rec.Proxied {
			continue
		}
		if q != "" && !contains(rec.Label+" "+rec.Addr.String(), q) {
			continue
		}
		fs := ix.findings[rec.Ref.String()]
		if qv.Get("issues") == "1" && len(fs) == 0 {
			continue
		}
		rows = append(rows, dnsRow{IPRecord: rec, Issues: len(fs), Worst: worst(fs)})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if (rows[i].Issues > 0) != (rows[j].Issues > 0) {
			return rows[i].Issues > 0
		}
		return rows[i].Label < rows[j].Label
	})
	return rows
}

type dnsRow struct {
	core.IPRecord
	Issues int
	Worst  drift.Severity
}

// findFindings: q, severity, code.
func (ix *index) findFindings(qv url.Values) []drift.Finding {
	q, sev, code := query(qv), qv.Get("severity"), qv.Get("code")
	var out []drift.Finding
	for _, f := range ix.drift.Findings {
		if sev != "" && string(f.Severity) != sev || code != "" && f.Code != code {
			continue
		}
		if q != "" {
			hay := f.Message
			for _, ref := range []*core.SourceRef{f.Service, f.Server, f.DNS, f.Node} {
				if ref != nil {
					hay += " " + ref.String()
				}
			}
			if !contains(hay, q) {
				continue
			}
		}
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return sevRank(out[i].Severity) < sevRank(out[j].Severity) })
	return out
}
