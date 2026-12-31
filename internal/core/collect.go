package core

import (
	"context"
	"fmt"
	"log"
	"runtime/debug"
	"slices"
	"sort"
	"sync"
	"time"
)

// maxReserve is the most Collect keeps of the caller's deadline.
const maxReserve = 10 * time.Second

// Collect runs every collector in parallel and merges the results.
// A source that fails or panics is recorded in Errors and does not stop
// the others. When ctx has a deadline, the sources are cut a little before
// it, so that the caller still has time to save what was read.
func Collect(ctx context.Context, collectors []Collector, mapping Mapping, now func() time.Time) *Inventory {
	type result struct {
		idx int
		p   *Partial
		err error
	}
	results := make([]result, len(collectors))
	cctx, cancel := ctx, context.CancelFunc(func() {})
	if end, ok := ctx.Deadline(); ok {
		cctx, cancel = context.WithDeadline(ctx, end.Add(-min(time.Until(end)/5, maxReserve)))
	}
	defer cancel()
	var wg sync.WaitGroup
	for i, c := range collectors {
		wg.Add(1)
		go func(i int, c Collector) {
			defer wg.Done()
			p, err := collectOne(cctx, c)
			results[i] = result{i, p, err}
		}(i, c)
	}
	wg.Wait()

	inv := &Inventory{CollectedAt: now()}
	for i, c := range collectors {
		r := results[i]
		info := SourceInfo{Name: c.Name(), System: c.System(), Kind: c.Kind(), OK: r.err == nil, Unreachable: Unreachable(r.err)}
		if m, ok := c.(BackupSource); ok {
			info.MaxAge = m.MaxAge()
		}
		if r.err == nil && r.p != nil {
			info.Tickets = r.p.Tickets
		}
		inv.Sources = append(inv.Sources, info)
		if r.err != nil {
			inv.Errors = append(inv.Errors, CollectError{Source: c.Name(), Err: r.err.Error()})
			continue
		}
		if r.p == nil {
			continue
		}
		inv.Customers = append(inv.Customers, r.p.Customers...)
		inv.Services = append(inv.Services, r.p.Services...)
		inv.Servers = append(inv.Servers, r.p.Servers...)
		inv.Nodes = append(inv.Nodes, r.p.Nodes...)
		inv.IPs = append(inv.IPs, r.p.IPs...)
		inv.Records = append(inv.Records, r.p.Records...)
		for _, w := range r.p.Warnings {
			inv.Warnings = append(inv.Warnings, CollectError{Source: c.Name(), Err: w})
		}
		inv.Zones = append(inv.Zones, r.p.Zones...)
		inv.Tunnels = append(inv.Tunnels, r.p.Tunnels...)
		inv.VMs = append(inv.VMs, r.p.VMs...)
		inv.Backups = append(inv.Backups, r.p.Backups...)
		inv.UnreadBackups = append(inv.UnreadBackups, r.p.UnreadBackups...)
	}
	yieldDomains(inv)
	inv.Links, inv.VMLinks = links(inv, mapping)
	LinkBackups(inv)
	return inv
}

// links ties the services to their server or VM.
func links(inv *Inventory, mapping Mapping) (servers, vms []Link) {
	servers, vms = LinkServices(inv.Services, inv.Servers, mapping), LinkVMs(inv, mapping)
	servers = slices.DeleteFunc(servers, func(l Link) bool {
		return slices.ContainsFunc(vms, func(v Link) bool { return v.Service == l.Service })
	})
	// Which servers are free is not known while a billing system is silent: the
	// services of extensions wait for it.
	if slices.ContainsFunc(inv.Sources, func(s SourceInfo) bool { return s.Kind == KindBilling && s.System != SystemExtension && !s.OK }) {
		servers = slices.DeleteFunc(servers, func(l Link) bool { return l.Method == LinkExtension })
	}
	sort.Slice(servers, func(a, b int) bool {
		return servers[a].Service.String() < servers[b].Service.String()
	})
	return servers, vms
}

// yieldDomains drops what extensions say of names an adapter already reads:
// an extension adds domains, it does not redirect those of another source.
func yieldDomains(inv *Inventory) {
	own := func(r SourceRef) bool { return r.System != SystemExtension }
	hostOf := func(r DNSRecord) string {
		if r.Type == "SRV" {
			return afterService(CleanHost(r.Name))
		}
		return CleanHost(r.Name)
	}
	zones, names := map[string]string{}, map[string]string{} // whose it is
	for _, z := range inv.Zones {
		if n := CleanHost(z.Name); own(z.Ref) {
			zones[n] = z.Ref.Instance
		}
	}
	for _, r := range inv.IPs {
		if own(r.Ref) {
			names[CleanHost(r.Label)] = r.Ref.Instance
		}
	}
	for _, r := range inv.Records {
		if own(r.Ref) {
			names[hostOf(r)] = r.Ref.Instance
		}
	}
	for _, t := range inv.Tunnels {
		for _, route := range t.Routes {
			names[CleanHost(route.Hostname)] = t.Ref.Instance
		}
	}
	// Between two extensions, the first of the list keeps a zone.
	for _, z := range inv.Zones {
		if n := CleanHost(z.Name); zones[n] == "" {
			zones[n] = z.Ref.Instance
		}
	}
	dropped := map[string]int{}
	taken := func(ref SourceRef, zone, name string) bool {
		if own(ref) || zones[CleanHost(zone)] == ref.Instance && names[name] == "" {
			return false
		}
		dropped[ref.Instance]++
		return true
	}
	inv.IPs = slices.DeleteFunc(inv.IPs, func(r IPRecord) bool { return taken(r.Ref, r.Zone, CleanHost(r.Label)) })
	inv.Records = slices.DeleteFunc(inv.Records, func(r DNSRecord) bool { return taken(r.Ref, r.Zone, hostOf(r)) })
	inv.Zones = slices.DeleteFunc(inv.Zones, func(z Zone) bool { return !own(z.Ref) && zones[CleanHost(z.Name)] != z.Ref.Instance })
	for _, s := range inv.Sources {
		if n := dropped[s.Name]; n > 0 {
			inv.Warnings = append(inv.Warnings, CollectError{Source: s.Name, Err: fmt.Sprintf("%d enregistrement(s) DNS ignoré(s) : une autre source donne déjà ces noms", n)})
		}
	}
}

// collectOne turns a panic in an adapter into an error of its source.
func collectOne(ctx context.Context, c Collector) (p *Partial, err error) {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("source %s: panic: %v\n%s", c.Name(), v, debug.Stack())
			p, err = nil, fmt.Errorf("internal error in the %s adapter: %v", c.System(), v)
		}
	}()
	return c.Collect(ctx)
}
