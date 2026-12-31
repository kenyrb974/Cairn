// Package drift compares billing and panels and reports differences.
// Each rule has a stable code. A rule whose inputs come from a failed or
// missing source is reported as not evaluated instead of guessing.
package drift

import (
	"fmt"
	"net/netip"
	"sort"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

type Severity string

const (
	High   Severity = "high"
	Medium Severity = "medium"
	Low    Severity = "low"
	Info   Severity = "info"
)

type Finding struct {
	Code     string          `json:"code"`
	Severity Severity        `json:"severity"`
	Message  string          `json:"message"`
	Service  *core.SourceRef `json:"service,omitempty"`
	Server   *core.SourceRef `json:"server,omitempty"`
	Link     string          `json:"link,omitempty"` // link method, when relevant
	DNS      *core.SourceRef `json:"dns,omitempty"`
	Node     *core.SourceRef `json:"node,omitempty"`
	Backup   *core.SourceRef `json:"backup,omitempty"`
	Source   string          `json:"source,omitempty"`  // backup source (D13)
	Address  string          `json:"address,omitempty"` // D14, D15
	Disk     string          `json:"disk,omitempty"`    // D16, D17
}

type Skipped struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

type Report struct {
	Findings     []Finding        `json:"findings"`
	NotEvaluated []Skipped        `json:"not_evaluated"`
	Counts       map[Severity]int `json:"counts"`
}

// HasHigh reports whether a high severity finding exists.
func (r *Report) HasHigh() bool { return r.Counts[High] > 0 }

// Rule codes and their descriptions (also used by `cairn drift -rules`).
var Rules = []struct {
	Code     string
	Severity Severity
	Text     string
}{
	{"D01", High, "service active in billing, server suspended in the panel"},
	{"D02", High, "service suspended, expired or cancelled in billing, server still running"},
	{"D03", Medium, "panel server with no billing service"},
	{"D04", Medium, "active billing service with no panel server"},
	{"D05", Medium, "IP of the billing service missing from the linked server allocations"},
	{"D07", Low, "DNS record pointing to an IP of your server ranges that no server uses"},
	{"D08", Info, "probable link only (same owner and name), not usable for actions"},
	{"D09", High, "server external_id and service data.server_id point to different servers"},
	{"D10", High, "panel node hosted on a Proxmox VM or container that is not running"},
	{"D11", Medium, "VM, container or panel server without a good backup newer than the allowed age"},
	{"D12", High, "newest backup of a VM, container or panel server failed"},
	{"D13", Medium, "backup source with no backup newer than its allowed age"},
	{"D14", High, "two servers, services or machines claim the same address of a declared range"},
	{"D15", Medium, "reserved address used by something else than what it is reserved for"},
	{"D16", High, "disk of a hypervisor that reports itself as failing (SMART)"},
	{"D17", Medium, "SSD of a hypervisor that has used 90% of its life or more"},
}

// Analyze runs every rule on an inventory.
func Analyze(inv *core.Inventory) *Report {
	r := &Report{Counts: map[Severity]int{}}

	billingOK, billingFailed, panelOK, panelFailed := sourceState(inv)
	panelSystems := map[string]bool{}
	for _, s := range inv.Sources {
		if s.Kind == core.KindPanel {
			panelSystems[s.System] = true
		}
	}

	services := map[string]core.Service{}
	for _, s := range inv.Services {
		services[s.Ref.String()] = s
	}
	servers := map[string]core.Server{}
	for _, s := range inv.Servers {
		servers[s.Ref.String()] = s
	}
	linkedSvc := map[string]core.Link{}
	linkedSrv := map[string]core.Link{}
	for _, l := range inv.VMLinks {
		linkedSvc[l.Service.String()] = l
	}
	for _, l := range inv.Links {
		linkedSvc[l.Service.String()] = l
		linkedSrv[l.Server.String()] = l
	}

	add := func(code string, sev Severity, msg string, svc, srv *core.SourceRef, link string) {
		r.Findings = append(r.Findings, Finding{Code: code, Severity: sev, Message: msg, Service: svc, Server: srv, Link: link})
	}
	skip := func(code, reason string) { r.NotEvaluated = append(r.NotEvaluated, Skipped{code, reason}) }

	pairsOK := billingOK && panelOK
	// D01, D02, D05, D08: per link. They need both sides.
	if !pairsOK {
		for _, c := range []string{"D01", "D02", "D05", "D08", "D09"} {
			skip(c, "needs at least one billing and one panel source")
		}
	} else {
		for _, l := range inv.Links {
			svc, srv := services[l.Service.String()], servers[l.Server.String()]
			sr, vr := svc.Ref, srv.Ref
			switch {
			case svc.Status == core.StatusActive && srv.Suspended:
				add("D01", High, fmt.Sprintf("service %s is active but server %s is suspended", sr, vr), &sr, &vr, l.Method)
			case isStopped(svc.Status) && !srv.Suspended:
				add("D02", High, fmt.Sprintf("service %s is %s but server %s is not suspended", sr, svc.Status, vr), &sr, &vr, l.Method)
			}
			for _, ip := range svc.IPs {
				if !containsIP(srv, ip.String()) {
					add("D05", Medium, fmt.Sprintf("IP %s of service %s is not allocated to server %s", ip, sr, vr), &sr, &vr, l.Method)
				}
			}
			if !l.Safe() {
				add("D08", Info, fmt.Sprintf("service %s and server %s are only probably linked (same owner and name)", sr, vr), &sr, &vr, l.Method)
			}
		}
		r.d09(inv, add)
	}

	// D03: unlinked servers. Unsafe if a billing source failed.
	switch {
	case !billingOK:
		skip("D03", "no billing source collected")
	case billingFailed:
		skip("D03", "a billing source failed: servers would look orphaned")
	default:
		for _, s := range inv.Servers {
			if _, ok := linkedSrv[s.Ref.String()]; ok {
				continue
			}
			ref := s.Ref
			switch {
			case s.Own == nil:
				add("D03", Medium, fmt.Sprintf("server %s (%q) has no billing service", ref, s.Name), nil, &ref, "")
			case s.Own.Over(inv.CollectedAt):
				add("D03", Medium, fmt.Sprintf("server %s (%q) has no billing service, and was to be kept until %s", ref, s.Name, s.Own.Until.Format(time.DateOnly)), nil, &ref, "")
			}
		}
	}

	// D04: active services of a panel type we read, without a server.
	switch {
	case !panelOK:
		skip("D04", "no panel source collected")
	case panelFailed:
		skip("D04", "a panel source failed: services would look serverless")
	default:
		for _, s := range inv.Services {
			if s.Status != core.StatusActive || !panelSystems[s.PanelType] {
				continue
			}
			if _, ok := linkedSvc[s.Ref.String()]; !ok {
				ref := s.Ref
				add("D04", Medium, fmt.Sprintf("active service %s (%q) has no %s server", ref, s.Name, s.PanelType), &ref, nil, "")
			}
		}
	}

	// D07: DNS records inside the ranges used by panel servers (same /24
	// or /64) that point to an IP no server or service uses. Records
	// outside those ranges (websites, mail...) are not judged.
	networkOK, networkFailed, hasNetwork := false, false, false
	for _, s := range inv.Sources {
		if s.Kind == core.KindNetwork {
			hasNetwork = true
			networkOK = networkOK || s.OK
			networkFailed = networkFailed || !s.OK
		}
	}
	switch {
	case !hasNetwork:
		// No DNS source configured: the rule does not apply.
	case !networkOK:
		skip("D07", "no DNS source collected")
	case !panelOK || panelFailed:
		skip("D07", "needs every panel source to know which IPs are used")
	default:
		used := map[netip.Addr]bool{}
		ranges := map[netip.Prefix]bool{}
		for _, s := range inv.Servers {
			for _, ip := range s.IPs {
				used[ip] = true
				ranges[rangeOf(ip)] = true
			}
		}
		for _, s := range inv.Services {
			for _, ip := range s.IPs {
				used[ip] = true
			}
		}
		for _, rec := range inv.IPs {
			if !used[rec.Addr] && ranges[rangeOf(rec.Addr)] {
				ref := rec.Ref
				add("D07", Low, fmt.Sprintf("DNS %s -> %s: IP in your server ranges but used by no server", rec.Label, rec.Addr), nil, nil, "")
				r.Findings[len(r.Findings)-1].DNS = &ref
			}
		}
		if networkFailed {
			skip("D07", "a DNS source failed: its records were not checked")
		}
	}

	r.d10(inv, add, skip)
	r.backups(inv, skip)
	r.addresses(inv)
	r.disks(inv)

	sort.SliceStable(r.Findings, func(i, j int) bool {
		if rank(r.Findings[i].Severity) != rank(r.Findings[j].Severity) {
			return rank(r.Findings[i].Severity) < rank(r.Findings[j].Severity)
		}
		return r.Findings[i].Code < r.Findings[j].Code
	})
	for _, f := range r.Findings {
		r.Counts[f.Severity]++
	}
	return r
}

// d09: the two ClientXCMS link fields disagree.
func (r *Report) d09(inv *core.Inventory, add func(string, Severity, string, *core.SourceRef, *core.SourceRef, string)) {
	byExternal := map[string][]core.Server{}
	for _, s := range inv.Servers {
		if s.ExternalID != "" {
			byExternal[s.Ref.System+"|"+s.ExternalID] = append(byExternal[s.Ref.System+"|"+s.ExternalID], s)
		}
	}
	for _, svc := range inv.Services {
		if svc.ServerHint == "" || svc.PanelType == "" {
			continue
		}
		cands := byExternal[svc.PanelType+"|"+svc.Ref.ID]
		if len(cands) != 1 {
			continue
		}
		if cands[0].Ref.ID != svc.ServerHint {
			sr, vr := svc.Ref, cands[0].Ref
			add("D09", High, fmt.Sprintf("service %s says server %s, but server %s has external_id %s", sr, svc.ServerHint, vr, svc.Ref.ID), &sr, &vr, core.LinkExternalID)
		}
	}
}

func sourceState(inv *core.Inventory) (billingOK, billingFailed, panelOK, panelFailed bool) {
	for _, s := range inv.Sources {
		switch s.Kind {
		case core.KindBilling:
			billingOK = billingOK || s.OK
			billingFailed = billingFailed || !s.OK
		case core.KindPanel:
			panelOK = panelOK || s.OK
			// An extension in trouble must not hide what the panels say.
			panelFailed = panelFailed || !s.OK && s.System != core.SystemExtension
		}
	}
	return
}

func isStopped(s core.ServiceStatus) bool {
	return s == core.StatusSuspended || s == core.StatusExpired || s == core.StatusCancelled
}

func containsIP(s core.Server, ip string) bool {
	for _, a := range s.IPs {
		if a.String() == ip {
			return true
		}
	}
	return false
}

// d10: a panel node (Wings) whose VM or container, matched by name, is not
// running.
func (r *Report) d10(inv *core.Inventory, add func(string, Severity, string, *core.SourceRef, *core.SourceRef, string), skip func(string, string)) {
	hasHyp, hypFailed := false, false
	for _, s := range inv.Sources {
		if s.Kind == core.KindHypervisor {
			hasHyp = true
			hypFailed = hypFailed || !s.OK
		}
	}
	if !hasHyp {
		return
	}
	panelSystems := map[string]bool{}
	for _, s := range inv.Sources {
		if s.Kind == core.KindPanel {
			panelSystems[s.System] = true
		}
	}
	for _, n := range inv.Nodes {
		if !panelSystems[n.Ref.System] {
			continue
		}
		v, ok := core.NodeVM(n, inv.VMs)
		if !ok || v.Status == "running" {
			continue
		}
		nodeRef, vmRef := n.Ref, v.Ref
		add("D10", High, fmt.Sprintf("panel node %s (%s) runs on %s %s which is %s", nodeRef, n.Name, v.Kind, vmRef, v.Status), nil, &vmRef, "")
		r.Findings[len(r.Findings)-1].Node = &nodeRef
	}
	if hypFailed {
		skip("D10", "a Proxmox source failed: its VMs were not checked")
	}
}

// backups runs D11, D12 and D13. Ages are measured at collection time.
func (r *Report) backups(inv *core.Inventory, skip func(string, string)) {
	var sources []core.SourceInfo
	failed := false
	for _, s := range inv.Sources {
		if s.Kind == core.KindBackup {
			sources = append(sources, s)
			failed = failed || !s.OK
		}
	}
	if len(sources) == 0 {
		return // no backup source configured: the rules do not apply
	}
	now := inv.CollectedAt
	coverage := core.Coverage(inv)
	if failed {
		skip("D11", "a backup source failed: its backups are unknown")
	} else {
		for _, c := range coverage {
			if !c.Stale(now) {
				continue
			}
			t := c.Target
			msg := fmt.Sprintf("%s %s (%q) has no good backup", c.Kind, t, c.Name)
			if c.LastOK != nil {
				msg = fmt.Sprintf("%s %s (%q): newest good backup is %s old (max %s)", c.Kind, t, c.Name, age(now.Sub(c.LastOK.CreatedAt)), age(c.MaxAge))
			}
			r.Findings = append(r.Findings, Finding{Code: "D11", Severity: Medium, Message: msg, Server: &t})
		}
	}
	for _, c := range coverage {
		if c.Last == nil || !c.Last.Failed() {
			continue
		}
		t, b := c.Target, c.Last.Ref
		what := "failed"
		if c.Last.Verified == "failed" {
			what = "failed verification"
		}
		r.Findings = append(r.Findings, Finding{Code: "D12", Severity: High,
			Message: fmt.Sprintf("newest backup of %s %s (%q), %q of %s, %s", c.Kind, t, c.Name, c.Last.Name, c.Last.CreatedAt.Format("2006-01-02 15:04"), what),
			Server:  &t, Backup: &b})
	}
	newest := map[string]time.Time{}
	for _, b := range inv.Backups {
		if b.Status == core.BackupOK && !b.Failed() && b.CreatedAt.After(newest[b.Ref.Instance]) {
			newest[b.Ref.Instance] = b.CreatedAt
		}
	}
	for _, s := range sources {
		if !s.OK {
			skip("D13", fmt.Sprintf("backup source %s failed", s.Name))
			continue
		}
		maxAge := s.MaxAge
		if maxAge <= 0 {
			maxAge = core.DefaultBackupMaxAge
		}
		last, ok := newest[s.Name]
		var msg string
		switch {
		case !ok:
			msg = fmt.Sprintf("backup source %s has no good backup", s.Name)
		case now.Sub(last) > maxAge:
			msg = fmt.Sprintf("backup source %s: newest backup is %s old (max %s)", s.Name, age(now.Sub(last)), age(maxAge))
		default:
			continue
		}
		r.Findings = append(r.Findings, Finding{Code: "D13", Severity: Medium, Message: msg, Source: s.Name})
	}
}

// age prints a duration in days and hours.
func age(d time.Duration) string {
	h := int(d.Round(time.Hour) / time.Hour)
	switch {
	case h < 48:
		return fmt.Sprintf("%dh", h)
	case h%24 == 0:
		return fmt.Sprintf("%dd", h/24)
	default:
		return fmt.Sprintf("%dd%dh", h/24, h%24)
	}
}

// rangeOf groups addresses by /24 (IPv4) or /64 (IPv6).
func rangeOf(ip netip.Addr) netip.Prefix {
	bits := 64
	if ip.Is4() || ip.Is4In6() {
		ip, bits = ip.Unmap(), 24
	}
	p, _ := ip.Prefix(bits)
	return p
}

func rank(s Severity) int {
	switch s {
	case High:
		return 0
	case Medium:
		return 1
	case Low:
		return 2
	}
	return 3
}

// disks runs D16 and D17 on what the hypervisors say of their disks. The
// serial number stays out of the messages, which may leave as alerts.
func (r *Report) disks(inv *core.Inventory) {
	hypervisor := map[string]bool{}
	failed := false
	for _, s := range inv.Sources {
		if s.Kind == core.KindHypervisor {
			hypervisor[s.Name] = true
			failed = failed || !s.OK
		}
	}
	for _, n := range inv.Nodes {
		if !hypervisor[n.Ref.Instance] {
			continue
		}
		if n.Hardware == nil || !n.Hardware.DisksRead {
			failed = true
			continue
		}
		ref := n.Ref
		for _, d := range n.Hardware.Disks {
			what := d.Path
			if d.Model != "" {
				what += " (" + d.Model + ")"
			}
			f := Finding{Node: &ref, Disk: d.Path}
			if d.Health == core.DiskFailing {
				f.Code, f.Severity, f.Message = "D16", High, fmt.Sprintf("disk %s of %s reports itself as failing", what, n.Name)
				r.Findings = append(r.Findings, f)
			}
			if d.WornOut() {
				f.Code, f.Severity, f.Message = "D17", Medium, fmt.Sprintf("SSD %s of %s has used %d%% of its life", what, n.Name, *d.Worn)
				r.Findings = append(r.Findings, f)
			}
		}
	}
	if failed {
		for _, c := range []string{"D16", "D17"} {
			r.NotEvaluated = append(r.NotEvaluated, Skipped{c, "the disks of a hypervisor could not be read"})
		}
	}
}

// addresses runs D14 and D15, on the ranges declared in the console only.
func (r *Report) addresses(inv *core.Inventory) {
	if len(inv.Ranges) == 0 {
		return
	}
	for _, c := range core.NewAddressBook(inv, inv.CollectedAt).Conflicts() {
		f := Finding{Code: "D14", Severity: High, Address: c.Addr.String(), Service: c.A.Service, Server: c.A.Server}
		if c.A.Server == nil {
			f.Node = c.A.Node
		}
		at := f.Address
		if c.Port != 0 {
			at = netip.AddrPortFrom(c.Addr, c.Port).String()
		}
		if c.Reserved {
			f.Code, f.Severity = "D15", Medium
			f.Message = fmt.Sprintf("IP %s is reserved for something else but used by %s", at, c.A)
		} else {
			f.Message = fmt.Sprintf("IP %s is claimed by %s and %s", at, c.A, c.B)
		}
		r.Findings = append(r.Findings, f)
	}
}
